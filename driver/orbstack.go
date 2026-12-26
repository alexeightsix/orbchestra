package driver

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// OrbStack, on the Mac. All machines run in one virtual machine, the pool.
type OrbStack struct{ User User }

func (OrbStack) Name() string         { return "orbstack" }
func (OrbStack) Installed() bool      { return installed("orb") }
func (OrbStack) WholeCores() bool     { return true }
func (OrbStack) RenamesRunning() bool { return true }

func (OrbStack) Up() bool {
	out, _ := RunInput(10*time.Second, nil, "orb", "status")
	return strings.TrimSpace(out) == "Running"
}

func (OrbStack) Machines() ([]Machine, error) {
	out, err := RunInput(time.Minute, nil, "orb", "list", "-f", "json")
	if err != nil {
		return nil, err
	}
	var found []struct{ ID, Name, State string }
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		return nil, err
	}
	var machines []Machine
	for _, m := range found {
		machines = append(machines, Machine{m.ID, m.Name, m.State == "running"})
	}
	return machines, nil
}

func (o OrbStack) CreateBase(name string) error {
	// Isolated: no access to the Mac's files or commands.
	return run("orb", "create", "--isolated", "--user", o.User.Name, "nixos", name)
}

func (OrbStack) Clone(source, name string) error { return run("orb", "clone", source, name) }
func (OrbStack) Start(name string) error         { return run("orb", "start", name) }
func (OrbStack) Stop(name string) error          { return run("orb", "stop", name) }
func (OrbStack) Delete(name string) error        { return run("orb", "delete", "--force", name) }
func (OrbStack) Rename(old, new string) error    { return run("orb", "rename", old, new) }

func (o OrbStack) Argv(name string, as As, command ...string) []string {
	user, home := o.User.Name, o.User.Home()
	if as.Root {
		user, home = "root", "/"
	}
	// Without "run", a command named like one of orb's own (delete, stop) could be taken for it.
	return append([]string{"orb", "run", "-m", name, "-u", user, "-w", home}, command...)
}

func (OrbStack) Limit(name string, cores float64, mib int) error {
	for key, value := range map[string]int{"cpu": int(cores), "memory_mib": mib} {
		if _, err := RunInput(10*time.Second, nil, "orb", "config", "set", "machine."+name+"."+key, strconv.Itoa(value)); err != nil {
			return err
		}
	}
	return nil
}

// Share uses the selective mounts of an isolated machine: the folder of the Mac, by virtiofs,
// with its files as the machine user's. A source that is gone would stop it from starting.
func (OrbStack) Share(name string, folders []Folder) error {
	key := "machine." + name + ".mounts"
	if _, err := RunInput(10*time.Second, nil, "orb", "config", "set", key, ""); err != nil {
		return err
	}
	for _, f := range folders {
		if _, err := RunInput(10*time.Second, nil, "orb", "config", "add", key, f.Source+":"+f.Target); err != nil {
			return err
		}
	}
	return nil
}

func (OrbStack) Resize() string {
	return "`orb stop`, then `orb start`, which also stops the other machines and Docker containers in it"
}

func (o OrbStack) Pool(cores, mib int) (int, int, error) {
	out, err := RunInput(time.Minute, nil, "orb", "config", "show")
	if err != nil {
		return 0, 0, err
	}
	now := map[string]int{}
	for line := range strings.Lines(out) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), ": "); ok {
			now[key], _ = strconv.Atoi(value)
		}
	}
	changed := false
	for key, want := range map[string]*int{"cpu": &cores, "memory_mib": &mib} {
		if *want == 0 {
			*want = now[key]
		} else if *want != now[key] {
			changed = true
			if err := run("orb", "config", "set", key, strconv.Itoa(*want)); err != nil {
				return 0, 0, err
			}
		}
	}
	if cores <= 0 || mib <= 0 {
		return 0, 0, errors.New("orb config show doesn't say how big OrbStack is")
	}
	if changed {
		// Not done here: it would also stop Docker's containers and the other machines.
		log.Print("OrbStack takes its new size when it restarts: ", o.Resize())
	}
	return cores, mib, nil
}

// Disk is about the file that all machines, and Docker, are in. It grows and shrinks with them,
// as far as the Mac's disk has room.
func (OrbStack) Disk() (used, total int, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, 0, err
	}
	image := filepath.Join(home, "Library/Group Containers/HUAQ24HBR6.dev.orbstack/data/data.img.raw")
	var file syscall.Stat_t
	var disk syscall.Statfs_t
	if err := errors.Join(syscall.Stat(image, &file), syscall.Statfs(filepath.Dir(image), &disk)); err != nil {
		return 0, 0, err
	}
	used = int(file.Blocks * 512 >> 20) // its size is only the most it could be
	return used, used + int(disk.Bavail*uint64(disk.Bsize)>>20), nil
}
