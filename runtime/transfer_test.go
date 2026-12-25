package runtime

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// homes has orbs that are folders: a command in one runs with its folder as home.
type homes struct {
	fake
	dir string
}

func (h *homes) Argv(name string, _ driver.As, command ...string) []string {
	return append([]string{"env", "HOME=" + filepath.Join(h.dir, name), "sh", "-c", `cd "$HOME" && exec "$@"`, "--"}, command...)
}
func (h *homes) Stop(name string) error {
	for i := range h.machines {
		if h.machines[i].Name == name {
			h.machines[i].Running = false
		}
	}
	return nil
}

func inDir(t *testing.T, dir string, command ...string) string {
	t.Helper()
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@b", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@b")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", command, err, out)
	}
	return string(out)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// running says whether a process works: not paused, and not ended and waiting to be collected.
// Signals arrive a moment after they are sent, so it gives the answer that holds.
func running(pid int, want bool) bool {
	for range 50 {
		data, _ := os.ReadFile(fmt.Sprint("/proc/", pid, "/stat"))
		_, after, _ := strings.Cut(string(data), ") ")
		if works := after != "" && !strings.HasPrefix(after, "T") && !strings.HasPrefix(after, "Z"); works == want {
			return want
		}
		time.Sleep(20 * time.Millisecond)
	}
	return !want
}

// sessionTest is a host with a project, a session and an agent that runs it, and orbs that
// are folders.
type sessionTest struct {
	t       *testing.T
	dir     string
	project string
	r       *Runtime
}

func newSessionTest(t *testing.T, orbs ...string) *sessionTest {
	if _, err := exec.LookPath("dtach"); err != nil {
		t.Skip("dtach is not installed")
	}
	dir := t.TempDir()
	host := filepath.Join(dir, "host")
	t.Setenv("HOME", host)
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	write(t, filepath.Join(dir, "bin", "claude"), "#!/bin/sh\necho \"$@\" >~/claude-ran\n")
	os.Chmod(filepath.Join(dir, "bin", "claude"), 0o755)
	f := &homes{dir: dir}
	for i, name := range orbs {
		os.MkdirAll(filepath.Join(dir, name), 0o755)
		f.machines = append(f.machines, driver.Machine{ID: fmt.Sprint(i), Name: name, Running: true})
	}
	t.Cleanup(func() { // the shells write their history when they end: wait for that
		for range 100 {
			exec.Command("pkill", "-f", `[d]tach -n \.orbs-shell`).Run()
			if exec.Command("pgrep", "-f", `[d]tach -n \.orbs-shell`).Run() != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})

	project := filepath.Join(host, "dev", "app")
	write(t, filepath.Join(project, "kept.txt"), "committed\n")
	write(t, filepath.Join(project, "gone.txt"), "will be deleted\n")
	write(t, filepath.Join(project, ".gitignore"), ".env\nbuilt/\n")
	inDir(t, project, "git", "init", "-q", "-b", "work")
	inDir(t, project, "git", "add", ".")
	inDir(t, project, "git", "commit", "-qm", "first")
	write(t, filepath.Join(project, "kept.txt"), "changed\n")
	write(t, filepath.Join(project, "new.txt"), "not added\n")
	os.Remove(filepath.Join(project, "gone.txt"))
	write(t, filepath.Join(project, ".env"), "SECRET=1\n")
	write(t, filepath.Join(project, "built", "big.o"), "can be built again\n")
	write(t, filepath.Join(host, ".claude/projects/-x/abc.jsonl"), `{"type":"user","cwd":"`+project+"\"}\n")
	write(t, filepath.Join(host, ".claude/projects/-x/abc/results/one.txt"), "a result\n")
	return &sessionTest{t, dir, project, New(f)}
}

// agent starts a program that Claude Code would say runs the session.
func (s *sessionTest) agent() int {
	script := filepath.Join(s.dir, "bin", "claude-working") // ps shows its name
	write(s.t, script, "#!/bin/sh\nsleep 5\n")
	os.Chmod(script, 0o755)
	cmd := exec.Command(script)
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	write(s.t, filepath.Join(s.dir, "host/.claude/sessions/1.json"), fmt.Sprintf(`{"pid":%d,"sessionId":"abc"}`, cmd.Process.Pid))
	return cmd.Process.Pid
}

func (s *sessionTest) handover(move bool) *handover {
	h, err := s.r.handover(Source{}, move)
	if err != nil {
		s.t.Fatal(err)
	}
	return h
}

// checkArrived looks at what an orb got.
func (s *sessionTest) checkArrived(orb, branch string) {
	t := s.t
	copied := filepath.Join(s.dir, orb, "dev", "app")
	for name, want := range map[string]string{"kept.txt": "changed\n", "new.txt": "not added\n", ".git/HEAD": "ref: refs/heads/" + branch + "\n"} {
		if got, _ := os.ReadFile(filepath.Join(copied, name)); string(got) != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{".env", "built", "gone.txt"} {
		if _, err := os.Stat(filepath.Join(copied, name)); err == nil {
			t.Errorf("%s was copied", name)
		}
	}
	if status := inDir(t, copied, "git", "status", "--short"); !strings.Contains(status, "D gone.txt") || !strings.Contains(status, "M kept.txt") {
		t.Errorf("the changes are not the same:\n%s", status)
	}
	// Claude Code keeps the session by the folder that it is in.
	encoded := strings.NewReplacer("/", "-", ".", "-", "_", "-").Replace(copied)
	if _, err := os.Stat(filepath.Join(s.dir, orb, ".claude/projects", encoded, "abc/results/one.txt")); err != nil {
		t.Error(err)
	}
}

func (s *sessionTest) ran(orb string) string {
	ran, _ := os.ReadFile(filepath.Join(s.dir, orb, "claude-ran"))
	return string(ran)
}

// A session of the host goes on in an orb, with its project as it is: not committed changes,
// and not what git ignores. A clone leaves the old agent going; a move ends it.
func TestSessionMoves(t *testing.T) {
	s := newSessionTest(t, "orb-a", "orb-b", "orb-broken")
	write(t, filepath.Join(s.dir, "orb-broken", ".cache"), "a file, so nothing can be received")
	pid := s.agent()

	// One that can't receive: the old agent goes on as it was.
	if err := s.handover(true).receive("orb-broken", &job{}); err == nil || !running(pid, true) {
		t.Fatalf("a failed move must leave the agent going: %v", err)
	}

	if err := s.handover(false).receive("orb-a", &job{}); err != nil {
		t.Fatal(err)
	}
	s.checkArrived("orb-a", "orbs/a")
	if got := s.ran("orb-a"); !strings.Contains(got, "--resume abc --fork-session You now run in the orb orb-a, a copy of the host") {
		t.Errorf("the agent was started as %q", got)
	}
	if !running(pid, true) {
		t.Error("the original of a clone must go on")
	}

	if err := s.handover(true).receive("orb-b", &job{}); err != nil {
		t.Fatal(err)
	}
	s.checkArrived("orb-b", "work")
	if got := s.ran("orb-b"); !strings.Contains(got, "--resume abc You now run in the orb orb-b, moved from the host") {
		t.Errorf("the agent was started as %q", got)
	}
	if running(pid, false) {
		t.Error("the original of a move must end")
	}
}

// On another host, the orbs there do the receiving, over ssh. Here ssh runs the command at once.
func TestSessionMovesToAnotherHost(t *testing.T) {
	s := newSessionTest(t)
	bin := filepath.Join(s.dir, "bin")
	write(t, filepath.Join(bin, "ssh"), "#!/bin/sh\nwhile [ \"$1\" != -- ]; do shift; done\nshift 2\nexec sh -c \"$1\"\n")
	write(t, filepath.Join(bin, "orbs"), `#!/bin/sh
case $1 in
create) mkdir -p "`+s.dir+`/orb-far" && echo "orb-far is ready." ;;
run) shift; home="`+s.dir+`/$1"; shift; cd "$home" && HOME="$home" exec "$@" ;;
esac
`)
	os.Chmod(filepath.Join(bin, "ssh"), 0o755)
	os.Chmod(filepath.Join(bin, "orbs"), 0o755)

	orbs, err := s.r.Transfer(Source{}, "far", NewOrb{}, 1, false)
	if err != nil || len(orbs) != 1 || orbs[0].Name != "orb-far" {
		t.Fatalf("%+v, %v", orbs, err)
	}
	s.checkArrived("orb-far", "orbs/far")
	if got := s.ran("orb-far"); !strings.Contains(got, "a copy of the host") || !strings.Contains(got, "orb-far on far") {
		t.Errorf("the agent was started as %q", got)
	}
	if log := strings.Join(orbs[0].Log, "\n"); !strings.Contains(log, "Left out, because git ignores it: .env") {
		t.Errorf("the answer doesn't say what was left out:\n%s", log)
	}
}

func TestLeftOut(t *testing.T) {
	got := leftOut(".env\x00node_modules/\x00.env.local\x00keys/prod.pem\x00main.o\x00.envrc")
	if want := ".env .env.local keys/prod.pem"; strings.Join(got, " ") != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

func TestNewFolder(t *testing.T) {
	for _, c := range []struct{ oldHome, folder, want string }{
		{"/Users/me", "/Users/me/dev/app", "/home/orb/dev/app"},
		{"/Users/me", "/Users/me/app", "/home/orb/app"},
		{"/Users/me", "/Volumes/work/app", "/home/orb/dev/app"},
		{"/Users/me", "/Users/me", "/home/orb/dev/me"},
	} {
		if got := newFolder(c.oldHome, c.folder, "/home/orb"); got != c.want {
			t.Errorf("%s: got %s, want %s", c.folder, got, c.want)
		}
	}
}

// Nothing is made for an orb that has no session.
func TestNoSession(t *testing.T) {
	s := newSessionTest(t, "orb-empty")
	_, err := s.r.Transfer(Source{From: "orb-empty"}, "", NewOrb{}, 1, false)
	if known, ok := err.(Error); !ok || known.Status != 404 || !strings.Contains(known.Message, "orb-empty has no coding session") {
		t.Errorf("got %v", err)
	}
	if len(s.r.jobs) != 0 {
		t.Error("an orb was made")
	}
	if _, err := s.r.Transfer(Source{From: "orb-empty"}, "", NewOrb{}, 1, true); err == nil {
		t.Error("a move without a session worked")
	}
}
