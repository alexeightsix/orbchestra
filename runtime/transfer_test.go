package runtime

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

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

// stopped says whether a process is paused.
func stopped(pid int) bool {
	data, _ := os.ReadFile(fmt.Sprint("/proc/", pid, "/stat"))
	_, after, _ := strings.Cut(string(data), ") ")
	return strings.HasPrefix(after, "T")
}

// A session of the host goes on in an orb, with its project as it is: not committed changes,
// and not what git ignores. A clone leaves the old agent going; a move ends it.
func TestSessionMoves(t *testing.T) {
	if _, err := exec.LookPath("dtach"); err != nil {
		t.Skip("dtach is not installed")
	}
	dir := t.TempDir()
	host := filepath.Join(dir, "host")
	t.Setenv("HOME", host)
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	write(t, filepath.Join(dir, "bin", "claude"), "#!/bin/sh\necho \"$@\" >~/claude-ran\n")
	os.Chmod(filepath.Join(dir, "bin", "claude"), 0o755)
	for _, name := range []string{"orb-a", "orb-b", "orb-broken"} {
		os.MkdirAll(filepath.Join(dir, name), 0o755)
		t.Cleanup(func() { exec.Command("pkill", "-f", "dtach -n .orbs-shell").Run() })
	}
	write(t, filepath.Join(dir, "orb-broken", ".cache"), "a file, so nothing can be received")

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

	f := &homes{fake: fake{machines: []driver.Machine{
		{ID: "1", Name: "orb-a", Running: true}, {ID: "2", Name: "orb-b", Running: true}, {ID: "3", Name: "orb-broken", Running: true}}}, dir: dir}
	r := New(f)
	agent := func() int { // what runs the session, as Claude Code says it
		cmd := exec.Command("sh", "-c", "exec -a claude sleep 100")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		write(t, filepath.Join(host, ".claude/sessions/1.json"), fmt.Sprintf(`{"pid":%d,"sessionId":"abc"}`, cmd.Process.Pid))
		return cmd.Process.Pid
	}
	receive := func(move bool, orb string) (*handover, error) {
		h, err := r.handover(Source{}, move)
		if err != nil {
			t.Fatal(err)
		}
		return h, h.receive(orb, &job{})
	}

	// One that can't receive: the old agent goes on as it was.
	pid := agent()
	if _, err := receive(true, "orb-broken"); err == nil || stopped(pid) || syscall.Kill(pid, 0) != nil {
		t.Fatalf("a failed move must leave the agent going: %v", err)
	}

	// A clone.
	if _, err := receive(false, "orb-a"); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(dir, "orb-a", "dev", "app")
	for name, want := range map[string]string{"kept.txt": "changed\n", "new.txt": "not added\n", ".git/HEAD": "ref: refs/heads/orbs/a\n"} {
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
	if _, err := os.Stat(filepath.Join(dir, "orb-a", ".claude/projects", encoded, "abc/results/one.txt")); err != nil {
		t.Error(err)
	}
	if ran, _ := os.ReadFile(filepath.Join(dir, "orb-a", "claude-ran")); !strings.Contains(string(ran), "--resume abc --fork-session You now run in the orb orb-a, a copy of the host") {
		t.Errorf("the agent was started as %q", ran)
	}
	if stopped(pid) || syscall.Kill(pid, 0) != nil {
		t.Error("the original of a clone must go on")
	}

	// A move.
	if _, err := receive(true, "orb-b"); err != nil {
		t.Fatal(err)
	}
	if ran, _ := os.ReadFile(filepath.Join(dir, "orb-b", "claude-ran")); !strings.Contains(string(ran), "--resume abc You now run in the orb orb-b, moved from the host") {
		t.Errorf("the agent was started as %q", ran)
	}
	if got := inDir(t, filepath.Join(dir, "orb-b", "dev", "app"), "git", "branch", "--show-current"); got != "work\n" {
		t.Errorf("a move stays on its branch, not %q", got)
	}
	if syscall.Kill(pid, syscall.Signal(0)) == nil && !stopped(pid) {
		// ended, and not yet gone: a zombie is not running
		if data, _ := os.ReadFile(fmt.Sprint("/proc/", pid, "/stat")); !strings.Contains(string(data), ") Z") {
			t.Error("the original of a move must end")
		}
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
