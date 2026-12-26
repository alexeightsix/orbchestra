// Package driver is what runs the machines. A driver is one type with the methods of
// Driver; list it in Drivers, and the daemon, the API and every client work with it. Its
// settings are the table of its name in config.toml.
package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Drivers are tried in this order when the config names none.
var Drivers = []struct {
	Name string
	New  func(User) Driver
}{
	{"orbstack", func(u User) Driver { return OrbStack{u} }},
	{"incus", func(u User) Driver { return Incus{u} }},
}

// User is who a shell in a machine belongs to.
type User struct {
	Name string
	ID   int
}

func (u User) Home() string { return "/home/" + u.Name }

type Machine struct {
	ID      string // stays the same when the machine is renamed
	Name    string
	Running bool
}

type Driver interface {
	Name() string
	Installed() bool
	// Up says whether it is running. It must not start it.
	Up() bool
	Machines() ([]Machine, error)
	// CreateBase makes a plain NixOS machine, running, ready for nixos-rebuild.
	CreateBase(name string) error
	// Clone makes a stopped copy of a stopped machine.
	Clone(source, name string) error
	Start(name string) error
	Stop(name string) error
	Delete(name string) error
	Rename(old, new string) error
	// RenamesRunning says whether Rename works on a running machine.
	RenamesRunning() bool
	// Argv is the command that runs command in the machine.
	Argv(name string, as As, command ...string) []string
	// Limit changes a running machine's limits. 0 MiB is no limit.
	Limit(name string, cores float64, mib int) error
	// WholeCores says that Limit only takes those.
	WholeCores() bool
	// Pool makes room for that much in total, where 0 is what suits the host, and
	// returns what there is.
	Pool(cores, mib int) (int, int, error)
	// Share sets the host folders that a stopped machine has, read-write, from its next
	// start, in place of those it had. The sources exist. In it, the host user's files are
	// the machine user's.
	Share(name string, folders []Folder) error
}

// Folder is a folder of the host, live in a machine at Target.
type Folder struct{ Source, Target string }

// Resizer is a driver whose pool is a machine of its own: Pool sets the size that it has
// after its next restart, which Resize says how to do.
type Resizer interface{ Resize() string }

// Disker is a driver that can tell the disk space, in MiB: what its machines take, and what
// they could take together. Without it, or with a total
// of 0, orbs sets no limit.
type Disker interface {
	Disk() (used, total int, err error)
}

type As struct{ Root, TTY bool }

// New returns the driver called name, or the first that is installed.
func New(name string, user User) (Driver, error) {
	var names []string
	for _, d := range Drivers {
		if driver := d.New(user); name == d.Name || name == "" && driver.Installed() {
			return driver, nil
		}
		names = append(names, d.Name)
	}
	if name != "" {
		return nil, fmt.Errorf("there is no driver %q, only %s", name, strings.Join(names, ", "))
	}
	return nil, fmt.Errorf("nothing here runs orbs: install %s", strings.Join(names, " or "))
}

// Run returns what the command prints, with an error that says why it failed.
func Run(argv ...string) (string, error) { return RunInput(10*time.Minute, nil, argv...) }

func RunInput(timeout time.Duration, input []byte, argv ...string) (string, error) {
	var out bytes.Buffer
	err := RunTo(&out, timeout, input, argv...)
	return out.String(), err
}

var (
	stopping, stop = context.WithCancel(context.Background())
	running        sync.RWMutex // read-locked by each command
)

// StopCommands ends the commands that run now, for when the daemon stops. No others start.
func StopCommands() {
	stop()
	running.Lock()
}

// RunTo writes what the command prints to out, as it comes.
func RunTo(out io.Writer, timeout time.Duration, input []byte, argv ...string) error {
	if input == nil {
		return RunStream(out, timeout, nil, argv...)
	}
	return RunStream(out, timeout, bytes.NewReader(input), argv...)
}

// RunStream is RunTo for input that is too big to hold in memory.
func RunStream(out io.Writer, timeout time.Duration, input io.Reader, argv ...string) error {
	running.RLock()
	defer running.RUnlock()
	ctx, cancel := context.WithTimeout(stopping, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.WaitDelay = time.Second
	cmd.Stdin = input
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	err := cmd.Run()
	if err == nil || errors.Is(err, exec.ErrWaitDelay) { // it worked, and left something running
		return nil
	}
	reason := err.Error()
	if ctx.Err() == context.DeadlineExceeded {
		reason = fmt.Sprintf("not done after %s", timeout)
	} else if text := bytes.TrimSpace(stderr.Bytes()); len(text) > 0 {
		reason = string(text)
	}
	return fmt.Errorf("%s: %s", strings.Join(argv[:min(3, len(argv))], " "), reason)
}

func run(argv ...string) error {
	_, err := Run(argv...)
	return err
}

func installed(command string) bool {
	_, err := exec.LookPath(command)
	return err == nil
}
