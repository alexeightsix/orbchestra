package driver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"time"
)

// Incus, on Linux: the same kind of machine as OrbStack's, straight on the host.
type Incus struct{ User User }

func (Incus) Name() string         { return "incus" }
func (Incus) Installed() bool      { return installed("incus") }
func (Incus) WholeCores() bool     { return false }
func (Incus) RenamesRunning() bool { return false }

func (Incus) Up() bool {
	_, err := RunInput(10*time.Second, nil, "incus", "query", "/1.0")
	return err == nil
}

func (Incus) Machines() ([]Machine, error) {
	out, err := RunInput(time.Minute, nil, "incus", "list", "-f", "json")
	if err != nil {
		return nil, err
	}
	var found []struct {
		Name, Status string
		Config       map[string]string
	}
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		return nil, err
	}
	var machines []Machine
	for _, m := range found {
		machines = append(machines, Machine{m.Config["volatile.uuid"], m.Name, m.Status == "Running"})
	}
	return machines, nil
}

func (Incus) CreateBase(name string) error {
	// Nesting is what Docker and Nix's sandbox need in it.
	if err := run("incus", "launch", "images:nixos/26.11", name, "-c", "security.nesting=true"); err != nil {
		return err
	}
	return ready(name)
}

func (Incus) Clone(source, name string) error {
	return run("incus", "copy", source, name, "--instance-only")
}

func (Incus) Start(name string) error {
	if err := run("incus", "start", name); err != nil {
		return err
	}
	return ready(name)
}

// ready waits until it is on the network. Incus itself doesn't wait for the boot.
func ready(name string) error {
	const systemctl = "/run/current-system/sw/bin/systemctl"
	var err error
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if _, err = RunInput(30*time.Second, nil, "incus", "exec", name, "-T", "--",
			systemctl, "start", "network-online.target"); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%s didn't start: %w", name, err)
}

func (Incus) Stop(name string) error {
	if run("incus", "stop", "--timeout", "60", name) == nil {
		return nil
	}
	return run("incus", "stop", "--force", name)
}

func (Incus) Delete(name string) error     { return run("incus", "delete", "--force", name) }
func (Incus) Rename(old, new string) error { return run("incus", "rename", old, new) }

func (i Incus) Argv(name string, as As, command ...string) []string {
	tty, user, home := "-T", i.User.Name, i.User.Home()
	if as.TTY {
		tty = "-t"
	}
	if as.Root {
		user, home = "root", "/root"
	}
	path := "/run/wrappers/bin:" + home + "/.nix-profile/bin:/etc/profiles/per-user/" + user +
		"/bin:/run/current-system/sw/bin:/usr/bin:/bin"
	argv := []string{"incus", "exec", name, tty, "--env", "PATH=" + path, "--env", "HOME=" + home, "--env", "USER=" + user}
	if as.Root {
		argv = append(argv, "--cwd", "/", "--")
	} else {
		// Not with --user, which leaves out the user's other groups, such as docker.
		argv = append(argv, "--cwd", home, "--", "setpriv",
			"--reuid", strconv.Itoa(i.User.ID), "--regid", "100", "--init-groups")
	}
	return append(argv, command...)
}

func (Incus) Limit(name string, cores float64, mib int) error {
	memory := ""
	if mib > 0 {
		memory = fmt.Sprintf("%dMiB", mib)
	}
	return run("incus", "config", "set", name,
		fmt.Sprintf("limits.cpu.allowance=%dms/100ms", int(cores*100)), "limits.memory="+memory)
}

// Pool has nothing to resize: the limits do it. By default the host keeps some for itself.
func (Incus) Pool(cores, mib int) (int, int, error) {
	if cores == 0 {
		cores = max(1, runtime.NumCPU()-1)
	}
	if mib == 0 {
		file, err := os.Open("/proc/meminfo")
		if err != nil {
			return 0, 0, err
		}
		defer file.Close()
		for s := bufio.NewScanner(file); s.Scan(); {
			var kib int
			if n, _ := fmt.Sscanf(s.Text(), "MemTotal: %d kB", &kib); n == 1 {
				mib = kib / 1024 * 3 / 4
			}
		}
	}
	return cores, mib, nil
}
