package runtime

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

func (r *Runtime) find(name string) (driver.Machine, bool, error) {
	machines, err := r.driver.Machines()
	i := slices.IndexFunc(machines, func(m driver.Machine) bool { return m.Name == name })
	if err != nil || i < 0 {
		return driver.Machine{}, false, err
	}
	return machines[i], true, nil
}

func (r *Runtime) inside(name string, as driver.As, input []byte, command ...string) (string, error) {
	return driver.RunInput(10*time.Minute, input, r.driver.Argv(name, as, command...)...)
}

// quietly is for what may fail: it's off, or not on Tailscale.
func (r *Runtime) quietly(name string, command ...string) {
	driver.RunInput(10*time.Second, nil, r.driver.Argv(name, driver.As{Root: true}, command...)...)
}

func (r *Runtime) create(name string, j *job, then step) error {
	config, err := LoadConfig()
	if err != nil {
		return err
	}
	if err := r.copyBase(name, config, j); err != nil {
		return err
	}
	// Identities that a copy must not share.
	if err := r.startShared(name, config, j); err != nil {
		return err
	}
	if _, err := r.inside(name, driver.As{Root: true}, nil, "sh", "-c",
		`systemctl stop tailscaled 2>/dev/null
rm -rf /var/lib/tailscale/* /etc/machine-id /etc/ssh/ssh_host_*; systemd-machine-id-setup`); err != nil {
		return err
	}
	if err := errors.Join(r.driver.Stop(name), r.driver.Start(name)); err != nil {
		return err
	}
	r.limitNow(name) // before a key gets in
	if err := r.copyFiles(name, config); err != nil {
		return err
	}
	r.applyPrompt(name)
	if err := r.applyTelemetry(name, config.Telemetry); err != nil { // WatchTelemetry tries again
		note(name, "didn't get the telemetry setting: "+err.Error())
	}
	if m, _, err := r.find(name); err != nil {
		return err
	} else if err := r.keepPriority(m.ID, j.priority); err != nil {
		return err
	}
	if then != nil {
		if err := then(name, j); err != nil {
			return err
		}
	}
	if err := r.unfinished(name, ""); err != nil {
		return err
	}
	if config.Tailscale {
		r.join(name, j)
	}
	r.markNew(name, config)
	return nil
}

// markNew gives a new orb the mark that the setting gc says, so that none is forgotten.
func (r *Runtime) markNew(name string, config Config) {
	if config.GC == "" {
		return
	}
	length, err := duration(config.GC)
	if err != nil {
		log.Print("gc: ", err)
		return
	}
	m, _, err := r.find(name)
	if err == nil {
		err = r.mark(m.ID, nil, time.Now().Add(length))
	}
	if err != nil {
		log.Print("gc: ", err)
		return
	}
	warn(name, length)
}

func (r *Runtime) copyBase(name string, config Config, j *job) error {
	r.base.Lock()
	defer r.base.Unlock()
	if err := r.prepareBase(name, config, j, false); err != nil {
		return err
	}
	r.say(name, j, "Making "+name+"...")
	return r.cloneBase(name)
}

// prepareBase leaves the base stopped and as the flake says now, for who holds r.base. Orb
// and j are who waits for it, if someone does. With force it is applied again when it is current.
func (r *Runtime) prepareBase(orb string, config Config, j *job, force bool) error {
	b, err := newBuild(config, r.driver.Name())
	if err != nil {
		return err
	}
	want := config.For(r.driver.Name())
	if _, _, err := r.driver.Pool(want.CPU, want.Memory); err != nil {
		return err
	}
	machine, exists, err := r.find(base)
	if err != nil {
		return err
	}
	if exists && machine.ID != baseID() {
		return errForeignBase
	}
	stamp, _ := os.ReadFile(statePath("base")) // what it was made from, if that was finished
	if !exists || string(stamp) != b.id || force {
		begun := time.Now()
		err := r.buildBase(orb, b, exists, machine.Running, j)
		line := LogLine{Time: begun, Operation: "baseBuilt"}
		if j != nil {
			line.Orb, line.Job = orb, j.id
		}
		r.did(line, err)
		if err != nil {
			return err
		}
		machine.Running = true
	}
	if machine.Running {
		return r.driver.Stop(base)
	}
	return nil
}

// cloneBase makes the orb's machine. It is recorded as ours, with its ID, only once it is
// there: if the clone fails, the name may be someone else's, and nothing is deleted.
func (r *Runtime) cloneBase(name string) error {
	if _, exists, err := r.find(name); err != nil {
		return err
	} else if exists { // made by someone else meanwhile
		return fmt.Errorf("%s already exists", name)
	}
	if err := r.driver.Clone(base, name); err != nil {
		note(name, "a machine that the failed clone left is not deleted: nothing says it is ours")
		return err
	}
	m, exists, err := r.find(name)
	if err != nil {
		return err
	}
	if !exists || m.ID == "" {
		return fmt.Errorf("the driver gave %s no ID, so orbs can't tell it from another machine", name)
	}
	// From here on it is deleted if anything fails.
	return r.unfinished(name, m.ID)
}

// buildBase makes the base if there is none, and applies b to it. It runs then.
func (r *Runtime) buildBase(orb string, b build, exists, running bool, j *job) error {
	r.building.Store(true)
	defer r.building.Store(false)
	record(base, fmt.Sprintf("\n== %s building", time.Now().Format(time.DateTime)))
	if !exists {
		r.sayBase(orb, j, "Building the base machine. This takes a few minutes, once.")
		if err := writeState("base", nil); err != nil {
			return err
		}
		if err := errors.Join(r.driver.CreateBase(base), r.keepBaseID()); err != nil {
			return err
		}
		running = true
	}
	r.sayBase(orb, j, "Applying the latest config to the base...")
	if err := writeState("base", nil); err != nil {
		return err
	}
	if !running {
		if err := r.driver.Start(base); err != nil {
			return err
		}
	}
	if err := r.rebuild(base, orb, b, j); err != nil {
		r.sayBase(orb, j, "If this keeps failing, delete the machine "+base+" (orbs base rm): the next orb makes it anew.")
		return err
	}
	return writeState("base", []byte(b.id))
}

// sayBase tells what is done to the base: its log has it, and so has the orb that waits.
func (r *Runtime) sayBase(orb string, j *job, line string) {
	record(base, line)
	if j != nil {
		r.say(orb, j, line)
	}
}

// flakeSource is the flake's source on this machine, so private and local ones work too.
// Not from "flake metadata": the path that it names may not be in the store yet.
func flakeSource(flake string) (string, error) {
	out, err := driver.Run("nix", "--extra-experimental-features", "nix-command flakes",
		"flake", "prefetch", "--json", "--refresh", flake)
	if err != nil {
		return "", err
	}
	var found struct{ StorePath string }
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		return "", err
	}
	return found.StorePath, nil
}

// rebuild applies a build to a machine, and tells it to the orb that it is for.
func (r *Runtime) rebuild(machine, name string, b build, j *job) error {
	mode := "switch"
	if machine == base {
		mode = "boot" // nothing runs in it, and a switch can fail between two NixOS versions
	}
	argv := r.driver.Argv(machine, driver.As{Root: true}, "bash", "-c", `set -e
export NIX_CONFIG='experimental-features = nix-command flakes'
rm -rf /run/orbs-flake; mkdir /run/orbs-flake; tar -xf - -C /run/orbs-flake
nixos-rebuild "$2" --flake "path:/run/orbs-flake#$1" </dev/null 2>&1`, "--", b.machine, mode)
	say := r.say
	if machine == base {
		say = func(orb string, j *job, line string) { r.sayBase(orb, j, line) }
	}
	out := &lines{say: func(line string) { say(name, j, line) }}
	flake := reader(b.archive)
	defer flake.Close()
	err := driver.RunStream(out, time.Hour, flake, argv...)
	out.Write([]byte("\n")) // the last one may not end
	if err != nil {
		say(name, j, err.Error())
		return errors.New("nixos-rebuild failed")
	}
	return nil
}

// lines says each line that is written to it.
type lines struct {
	rest []byte
	say  func(string)
}

func (l *lines) Write(data []byte) (int, error) {
	l.rest = append(l.rest, data...)
	for {
		line, rest, ok := bytes.Cut(l.rest, []byte("\n"))
		if !ok {
			return len(data), nil
		}
		l.rest = rest
		if text := strings.TrimSpace(string(line)); text != "" {
			l.say(text)
		}
	}
}

func hasKey() bool {
	_, err := os.Stat(KeyPath())
	return err == nil
}

// join puts it on Tailscale. The key should be an ephemeral one: Tailscale then forgets an
// orb that is gone. Without a key, someone has to open a link: the state is login. The orb
// can be used meanwhile.
func (r *Runtime) join(name string, j *job) {
	if hasKey() {
		if r.joinWithKey(name) == nil {
			return
		}
		r.say(name, j, "The Tailscale key didn't work. They last 90 days at most: `orbs key set` saves a new one.")
	}
	r.quietly(name, "sh", "-c", `systemd-run --collect "$(command -v tailscale)" up --hostname="$1"`, "--", name)
	sent := false
	for try := range 900 {
		var status struct{ BackendState, AuthURL string }
		out, _ := driver.RunInput(10*time.Second, nil,
			r.driver.Argv(name, driver.As{Root: true}, "tailscale", "status", "--json")...)
		json.Unmarshal([]byte(out), &status)
		if status.BackendState == "Running" {
			return
		}
		if !r.current(name, j) {
			return
		}
		if try == 0 {
			sent = notify(name, "Needs its Tailscale link: `orbs shell "+name+"` shows it.")
		}
		r.mu.Lock()
		j.state, j.notified = "login", sent
		if status.AuthURL != "" {
			j.url = status.AuthURL
		}
		r.mu.Unlock()
		time.Sleep(time.Second)
	}
}

func (r *Runtime) joinWithKey(name string) error {
	key, err := os.ReadFile(KeyPath())
	if err != nil {
		return err
	}
	_, err = r.inside(name, driver.As{Root: true}, key, "sh", "-c",
		`umask 077; cat >/run/ts-key; trap 'rm -f /run/ts-key' EXIT
for _ in $(seq 50); do systemctl is-active -q tailscaled && break; sleep 0.2; done
tailscale status >/dev/null 2>&1 || tailscale up --hostname="$1" --auth-key=file:/run/ts-key --timeout=20s`, "--", name)
	if err != nil {
		return errors.New(hide(err.Error()))
	}
	return nil
}

// copyFiles puts in the files of `copy`, and the SSH keys. A copy, not a mount: what an orb
// does to them stays in the orb.
func (r *Runtime) copyFiles(name string, config Config) error {
	files := map[string]string{}
	for source, target := range config.Copy {
		if _, err := os.Stat(expand(source)); err != nil {
			return err
		}
		files[expand(source)] = strings.Trim(strings.TrimPrefix(target, "~"), "/")
	}
	if len(files) > 0 {
		var data bytes.Buffer
		if err := archive(&data, files); err != nil {
			return err
		}
		if _, err := r.inside(name, driver.As{}, data.Bytes(), "sh", "-c", "umask 077; tar -xf - --no-same-owner -C ~"); err != nil {
			return err
		}
	}
	var keys bytes.Buffer
	for _, path := range config.AuthorizedKeys {
		key, err := os.ReadFile(expand(path))
		if err != nil {
			return err
		}
		keys.Write(append(bytes.TrimSpace(key), '\n'))
	}
	if keys.Len() == 0 {
		return nil
	}
	_, err := r.inside(name, driver.As{}, keys.Bytes(), "sh", "-c", `umask 077; mkdir -p ~/.ssh; cd ~/.ssh; touch authorized_keys
while read -r key; do grep -qxF "$key" authorized_keys || echo "$key" >>authorized_keys; done`)
	return err
}

// gitIdentity: commits made in an orb are by whoever they are by here.
func gitIdentity(to side) {
	for _, key := range []string{"user.name", "user.email"} {
		if value, err := driver.Run("git", "config", "--global", key); err == nil {
			to.Run("git", "config", "--global", key, strings.TrimSpace(value))
		}
	}
}

// archive makes a tar of files and folders, each with its path in the archive. Links to
// files become the files, unless they are relative. The folders may be in use: what goes
// away meanwhile, or links to nothing, is left out, as is what has a name in skip.
func archive(w io.Writer, files map[string]string, skip ...string) error {
	out := tar.NewWriter(w)
	// In order of target, so that one inside another always wins.
	for _, source := range slices.SortedFunc(maps.Keys(files), func(a, b string) int { return strings.Compare(files[a], files[b]) }) {
		target := files[source]
		source, err := filepath.EvalSymlinks(source)
		if err != nil {
			return err
		}
		err = filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
			if path != source && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err == nil && slices.Contains(skip, entry.Name()) {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if err != nil || entry.IsDir() {
				return err
			}
			if strings.HasPrefix(entry.Name(), ".syncthing.") || strings.Contains(entry.Name(), ".sync-conflict-") {
				return nil
			}
			inner, err := filepath.Rel(source, path)
			if err != nil {
				return err
			}
			if entry.Type()&fs.ModeSymlink != 0 {
				if link, err := os.Readlink(path); err == nil && !filepath.IsAbs(link) {
					return out.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: filepath.Join(target, inner), Linkname: link})
				}
			}
			info, err := os.Stat(path)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || !info.Mode().IsRegular() {
				return err
			}
			data, err := os.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			header := &tar.Header{Name: filepath.Join(target, inner), Mode: int64(info.Mode().Perm()), Size: int64(len(data)), ModTime: info.ModTime()}
			if err := out.WriteHeader(header); err != nil {
				return err
			}
			_, err = out.Write(data)
			return err
		})
		if err != nil {
			return err
		}
	}
	return out.Close()
}
