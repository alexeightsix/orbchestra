package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
	"github.com/alexeightsix/orbchestra/runtime"
)

// fake is a driver with machines in a list. What runs in an orb runs here, except what the
// daemon runs by itself.
type fake struct {
	driver.Driver
	machines []driver.Machine
}

func (f *fake) Name() string                        { return "orbstack" }
func (f *fake) Up() bool                            { return true }
func (f *fake) RenamesRunning() bool                { return true }
func (f *fake) WholeCores() bool                    { return true }
func (f *fake) Machines() ([]driver.Machine, error) { return slices.Clone(f.machines), nil }
func (f *fake) Pool(int, int) (int, int, error)     { return 4, 8192, nil }
func (f *fake) Limit(string, float64, int) error    { return nil }
func (f *fake) Share(string, []driver.Folder) error { return nil }

func (f *fake) change(name string, change func(*driver.Machine)) error {
	i := slices.IndexFunc(f.machines, func(m driver.Machine) bool { return m.Name == name })
	if i < 0 {
		return errors.New("there is no " + name)
	}
	change(&f.machines[i])
	return nil
}

func (f *fake) Start(name string) error {
	return f.change(name, func(m *driver.Machine) { m.Running = true })
}
func (f *fake) Stop(name string) error {
	return f.change(name, func(m *driver.Machine) { m.Running = false })
}
func (f *fake) Rename(old, new string) error {
	return f.change(old, func(m *driver.Machine) { m.Name = new })
}
func (f *fake) Delete(name string) error {
	f.machines = slices.DeleteFunc(f.machines, func(m driver.Machine) bool { return m.Name == name })
	return nil
}

func (f *fake) Argv(_ string, _ driver.As, command ...string) []string {
	switch {
	case command[0] == "ip":
		return []string{"echo", "2: eth0    inet 192.168.64.5/24 brd 192.168.64.255 scope global eth0"}
	case command[0] == "cat" && strings.Contains(command[1], "ssh_host"):
		return []string{"echo", "ssh-ed25519 AAAATESTKEY root@orb"}
	case command[0] == "sh" && !(len(command) == 5 && strings.Contains(command[2], "tar -")): // the daemon's own scripts
		return []string{"echo"}
	}
	return command
}

// daemon runs the API with a fake driver, on a socket of its own, and returns the driver.
func daemon(t *testing.T, machines ...driver.Machine) *fake {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	socket := filepath.Join(t.TempDir(), "api.sock")
	t.Setenv("ORBS_SOCKET", socket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{machines: machines}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { runtime.New(f).Answer(ctx, listener); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return f
}

// orbs runs a command, and returns what it prints.
func orbs(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	in, err := os.CreateTemp(t.TempDir(), "in")
	if err != nil {
		t.Fatal(err)
	}
	in.WriteString(input)
	in.Seek(0, io.SeekStart)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, stdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = in, writer
	defer func() { os.Stdin, os.Stdout = stdin, stdout }()
	printed := make(chan string)
	go func() { text, _ := io.ReadAll(reader); printed <- string(text) }()
	root := newRoot()
	root.SetArgs(args)
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	said, err := capture(&os.Stderr, func() error { return root.Execute() })
	writer.Close()
	if err != nil && said != "" { // what the command said of it
		err = fmt.Errorf("%s%w", said, err)
	}
	return <-printed, err
}

// capture returns what is written to a standard stream while do runs.
func capture(stream **os.File, do func() error) (string, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return "", err
	}
	before := *stream
	*stream = writer
	said := make(chan string)
	go func() { text, _ := io.ReadAll(reader); said <- string(text) }()
	err = do()
	*stream = before
	writer.Close()
	return <-said, err
}

func mustOrbs(t *testing.T, args ...string) string {
	t.Helper()
	out, err := orbs(t, "", args...)
	if err != nil {
		t.Fatalf("orbs %v: %v", args, err)
	}
	return out
}

func running(name, id string) driver.Machine {
	return driver.Machine{ID: id, Name: name, Running: true}
}

// What is typed is checked before anything is asked of the daemon: that is not running here.
func TestParsing(t *testing.T) {
	t.Setenv("ORBS_SOCKET", filepath.Join(t.TempDir(), "none.sock"))
	for _, c := range []struct{ args, want string }{
		{"rm", `"orbs rm" requires at least 1 argument`},
		{"rm a b -f", ""}, // flags after the names too
		{"rm --forse a", "Did you mean --force?"},
		{"ls extra", `"orbs ls" accepts no arguments`},
		{"lss", `Did you mean "ls"?`},
		{"base lss", `"orbs base": unknown command "lss"`},
		{"exec a", `"orbs exec" requires at least 2 arguments`},
		{"exec a ls -l -x", ""}, // after the name, the flags are the command's
		{"run --rm ls -l", ""},
		{"exec -z a ls", "unknown shorthand flag"},
		{"rename a", `"orbs rename" requires exactly 2 arguments`},
		{"logs", "requires 1 argument: NAME, or --list"},
		{"cp a b", "one of SRC and DEST is in an orb"},
		{"gc a --cancel --in 2h", "don't go together"},
		{"priority a --for 1h", "goes with a level"},
		{"events --filter x=1", "a filter is orb=NAME"},
		{"stats -f a", "leave out the names"},
		{"move", "requires NAME, or --from-host"},
		{"completion nu", `there is no completion for "nu"`},
	} {
		_, err := orbs(t, "", strings.Fields(c.args)...)
		switch {
		case c.want == "" && err != nil && !strings.Contains(err.Error(), "daemon isn't running"), c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("orbs %s: %v, want %q", c.args, err, c.want)
		}
	}
}

func TestListing(t *testing.T) {
	daemon(t, running("orb-a", "1"), driver.Machine{ID: "2", Name: "orb-b"})
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"ls", "-q"}, "orb-a\norb-b\n"},
		{[]string{"ls", "--filter", "state=stopped", "-q"}, "orb-b\n"},
		{[]string{"ls", "--filter", "name=a", "--format", "{{.name}} {{.state}}"}, "orb-a running\n"},
		{[]string{"ls", "--format", "json", "--filter", "state=stopped"}, `"name":"orb-b"`},
		{[]string{"ls"}, "NAME    STATUS    PRIORITY   DELETES\norb-a   Up        normal\norb-b   Stopped   normal\n"},
	} {
		if got := mustOrbs(t, c.args...); !strings.Contains(got, c.want) {
			t.Errorf("orbs %v: got %q, want %q", c.args, got, c.want)
		}
	}
	if _, err := orbs(t, "", "ls", "--filter", "colour=red"); err == nil || !strings.Contains(err.Error(), "no filter") {
		t.Errorf("a filter that doesn't exist: %v", err)
	}
	if got := mustOrbs(t, "inspect", "a", "b"); !strings.HasPrefix(got, "[\n  {") || !strings.Contains(got, `"name": "orb-b"`) {
		t.Errorf("inspect: %s", got)
	}
}

func TestVerbs(t *testing.T) {
	f := daemon(t, running("orb-a", "1"), driver.Machine{ID: "2", Name: "orb-b"}, driver.Machine{ID: "3", Name: "orb-c"})
	if _, err := orbs(t, "", "rm", "a"); err == nil || !strings.Contains(err.Error(), "orbs rm -f orb-a") {
		t.Errorf("a running orb is refused with the way to do it: %v", err)
	}
	for _, c := range []struct{ args, want string }{
		{"stop a", "orb-a\n"},
		{"restart a b", "orb-a\norb-b\n"},
		{"rename c d", "orb-d\n"},
		{"priority d high --for 30m", "orb-d\n"},
		{"priority d", "high\n"},
		{"gc d --in 2h", "orb-d\n"},
		{"gc d --cancel", "orb-d\n"},
		{"rm -f b", "orb-b\n"},
	} {
		if got := mustOrbs(t, strings.Fields(c.args)...); got != c.want {
			t.Errorf("orbs %s: got %q, want %q", c.args, got, c.want)
		}
	}
	if got := mustOrbs(t, "ls", "-q"); got != "orb-a\norb-d\n" || !f.machines[0].Running {
		t.Errorf("left %q, orb-a running: %v", got, f.machines[0].Running) // it was restarted
	}
	// Several at once: those that fail don't stop the others, and the status says so.
	out, err := orbs(t, "", "rm", "x", "a", "d")
	var code exitCode
	if !errors.As(err, &code) || code != 1 || out != "orb-d\n" {
		t.Errorf("rm x a d: %q, %v (a runs, x isn't there)", out, err)
	}
}

func TestPrune(t *testing.T) {
	daemon(t, running("orb-a", "1"), driver.Machine{ID: "2", Name: "orb-b"})
	if out, err := orbs(t, "n\n", "prune"); err == nil || out != "" {
		t.Errorf("answered no: %q, %v", out, err)
	}
	if got := mustOrbs(t, "ls", "-q"); got != "orb-a\norb-b\n" {
		t.Errorf("deleted without a yes: %q", got)
	}
	if out, err := orbs(t, "y\n", "prune"); err != nil || out != "orb-b\n" {
		t.Errorf("answered yes: %q, %v", out, err)
	}
}

func TestExecAndCopy(t *testing.T) {
	daemon(t, running("orb-a", "1"))
	if got := mustOrbs(t, "exec", "a", "echo", "-n", "hi"); got != "hi" {
		t.Errorf("exec: %q", got)
	}
	_, err := orbs(t, "", "exec", "a", "bash", "-c", "exit 7")
	var code exitCode
	if !errors.As(err, &code) || code != 7 {
		t.Errorf("the command's own exit status: %v", err)
	}
	// Here and "in the orb" are two folders of this computer.
	from, to := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(from, "a.txt"), []byte("one"), 0o600)
	mustOrbs(t, "cp", from, "a:"+to)
	if data, err := os.ReadFile(filepath.Join(to, filepath.Base(from), "a.txt")); err != nil || string(data) != "one" {
		t.Errorf("copied in: %q, %v", data, err)
	}
	out := t.TempDir()
	mustOrbs(t, "cp", "a:"+to+"/"+filepath.Base(from), out)
	if data, err := os.ReadFile(filepath.Join(out, filepath.Base(from), "a.txt")); err != nil || string(data) != "one" {
		t.Errorf("copied out: %q, %v", data, err)
	}
}

func TestLogsAndEvents(t *testing.T) {
	daemon(t, running("orb-a", "1"))
	logs := filepath.Join(os.Getenv("HOME"), ".local/state/orbs/logs")
	os.MkdirAll(logs, 0o700)
	old := time.Now().Add(-3 * time.Hour).Format(time.DateTime)
	now := time.Now().Format(time.DateTime)
	os.WriteFile(filepath.Join(logs, "orb-a.log"), []byte("== "+old+" creating\nbuilding\n== "+now+" updating\nswitching\n"), 0o600)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"logs", "a"}, "== " + old + " creating\nbuilding\n== " + now + " updating\nswitching\n"},
		{[]string{"logs", "a", "--since", "1h"}, "== " + now + " updating\nswitching\n"},
		{[]string{"logs", "a", "-n", "1"}, "switching\n"},
	} {
		if got := mustOrbs(t, c.args...); got != c.want {
			t.Errorf("orbs %v: got %q, want %q", c.args, got, c.want)
		}
	}
	if got := mustOrbs(t, "logs", "--list", "-q"); got != "orb-a\n" {
		t.Errorf("the list of logs: %q", got)
	}
	mustOrbs(t, "stop", "a")
	if got := mustOrbs(t, "events", "--filter", "orb=a"); !strings.Contains(got, "stopOrb") || !strings.Contains(got, "orbs stop") {
		t.Errorf("events: %q", got)
	}
}

func TestSettingsAndBase(t *testing.T) {
	daemon(t, running("orb-a", "1"), driver.Machine{ID: "5", Name: "nixos-base"})
	mustOrbs(t, "pool", "set", "--cores", "3")
	if got := mustOrbs(t, "config", "get", "orbstack.cpu"); got != "3\n" {
		t.Errorf("the pool's cores: %q", got)
	}
	mustOrbs(t, "config", "unset", "orbstack.cpu")
	if got := mustOrbs(t, "base", "ls", "-q"); got != "nixos-base\n" {
		t.Errorf("base ls: %q", got)
	}
	os.WriteFile(filepath.Join(os.Getenv("HOME"), ".local/state/orbs/base-id"), []byte("5"), 0o600) // as if orbs made it
	// Without a flake it fails. What matters: it ends, though the log that it follows doesn't.
	built := make(chan error, 1)
	go func() { _, err := orbs(t, "", "base", "build", "--force"); built <- err }()
	select {
	case err := <-built:
		if err == nil {
			t.Error("base build without a flake worked")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("base build doesn't end")
	}
	if got := mustOrbs(t, "base", "rm"); got != "nixos-base\n" {
		t.Errorf("base rm: %q", got)
	}
	if got := mustOrbs(t, "base", "ls", "-q"); got != "" {
		t.Errorf("base ls after rm: %q", got)
	}
	mustOrbs(t, "prompt", "set", "-", "--agent", "claude")
	if got := mustOrbs(t, "prompt", "ls", "-q"); !strings.Contains(got, "claude") {
		t.Errorf("prompt ls: %q", got)
	}
}

func TestSSH(t *testing.T) {
	daemon(t, running("orb-a", "1"))
	if got := mustOrbs(t, "ssh", "--known-hosts", "orb-a"); got != "orb-a ssh-ed25519 AAAATESTKEY\n" {
		t.Errorf("known hosts: %q", got)
	}
	if got := mustOrbs(t, "ssh", "--config"); !strings.Contains(got, "Host orb-*") || !strings.Contains(got, `KnownHostsCommand /bin/sh -c "orbs ssh --known-hosts %H"`) {
		t.Errorf("config: %q", got)
	}
	target := runtime.SSHTarget{Name: "orb-a", User: "orb", HostKey: "ssh-ed25519 K"}
	got := sshArgv("/bin/orbs", target, "/tmp/k", []string{"-L", "80:x:80"}, []string{"ls", "-l"})
	want := []string{"ssh", "-o", "UserKnownHostsFile=/tmp/k", "-o", "GlobalKnownHostsFile=/dev/null", "-o", "StrictHostKeyChecking=yes",
		"-o", `ProxyCommand=/bin/orbs exec --root orb-a sh -c 'exec "$(command -v sshd)" -i'`, "-L", "80:x:80", "orb@orb-a", "ls", "-l"}
	if !slices.Equal(got, want) {
		t.Errorf("ssh argv %v", got)
	}
	if target.HostKey = ""; !slices.Contains(sshArgv("/bin/orbs", target, "/tmp/k", nil, nil), "StrictHostKeyChecking=accept-new") {
		t.Error("without a key from the daemon, a new one is accepted")
	}
}
