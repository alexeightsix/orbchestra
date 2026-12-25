package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexeightsix/orbchestra/agent"
	"github.com/alexeightsix/orbchestra/driver"
)

// Moving or cloning a coding session means: make a new orb, pause the agent, pack its session
// and its project folder, put that in the new orb, check that it is the same, and go on there.
// Only then is the old agent ended, if it is a move. If anything fails, the old agent goes on
// as if nothing happened, and the new orb is removed.

// Transfer makes count new orbs, in each of which the session goes on. A move ends the agent
// where it was, and stops its orb. What can be known before anything is made is checked first.
func (r *Runtime) Transfer(src Source, host string, o NewOrb, count int, move bool) ([]Orb, error) {
	count = max(count, 1)
	if move && count > 1 {
		return nil, fail(400, "A move makes one orb.")
	}
	if o.Name != "" && count > 1 {
		return nil, fail(400, "A name is for one orb: give a pattern for several.")
	}
	if _, err := newPriority(o.Priority, o.For); err != nil {
		return nil, err
	}
	h, err := r.handover(src, move)
	if err != nil {
		return nil, err
	}
	defer h.release()
	var orbs []Orb
	for range count {
		h.hold()
		made, err := h.makeOrb(host, o)
		if err != nil {
			h.release()
			return orbs, err
		}
		orbs = append(orbs, made)
	}
	return orbs, nil
}

func (r *Runtime) handover(src Source, move bool) (*handover, error) {
	from, err := r.sourcePlace(src.From)
	if err != nil {
		return nil, err
	}
	a, session, err := r.choose(src, from)
	if err != nil {
		return nil, err
	}
	if _, err := from.Run("test", "-d", session.Folder+"/.git"); err != nil {
		return nil, fail(400, "The session %s of %s worked in %s, which has no git repository there. Without one nothing says what to leave out.", session.ID, from.name, session.Folder)
	}
	return &handover{r: r, from: from, agent: a, session: session, move: move, users: 1}, nil
}

// makeOrb makes an orb for the session: here, where its job goes on after this returns, or
// on a host, where this waits for all of it.
func (h *handover) makeOrb(host string, o NewOrb) (Orb, error) {
	if host == "" {
		return h.r.Make(o, h.receive)
	}
	defer h.release()
	return h.makeOn(host, o)
}

// handover is one session that goes on in new orbs.
type handover struct {
	r       *Runtime
	from    side
	agent   agent.Agent
	session agent.Session
	move    bool

	mu     sync.Mutex // the packing, and the number of users
	users  int        // who still needs the packed files
	packed *packed
	err    error
	paused []int // the old agent, until a move is done
}

// packed is the session and the project, in files of this computer.
type packed struct {
	dir     string
	session file
	project file
	leftOut []string
	oldHome string
}

// file is a tar of one part, and what its checksum must be where it arrives.
type file struct {
	name string // session or project
	path string
	sum  string
}

func (h *handover) hold() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.users++
}

// release deletes the packed files when nobody needs them any more.
func (h *handover) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.users--; h.users == 0 && h.packed != nil {
		os.RemoveAll(h.packed.dir)
	}
}

// receive is the step that gives a new orb the session.
func (h *handover) receive(name string, j *job) error {
	defer h.release()
	return h.carry(side{r: h.r, orb: name, name: name}, func(line string) { h.r.say(name, j, line) })
}

// carry packs the session, puts it in the orb, and for a move ends the old agent. If it
// fails, the old agent goes on.
func (h *handover) carry(to side, say func(string)) (err error) {
	defer func() {
		if err != nil {
			h.resume()
		}
	}()
	packed, err := h.pack(say)
	if err != nil {
		return err
	}
	if err := h.put(to, packed, say); err != nil {
		return err
	}
	if h.move {
		h.end(say)
	}
	return nil
}

// makeOn makes an orb on another host, with the `orbs` there, and gives it the session. The
// orb is removed if that fails. What was done is in the orb's log, since it has no job here.
func (h *handover) makeOn(host string, o NewOrb) (orb Orb, err error) {
	out, err := driver.RunInput(time.Hour, nil, ssh(host, createCommand(o)...)...)
	if err != nil {
		return Orb{}, err
	}
	// The name is the first word of the last line: "orb-x is ready.", or only the name.
	last := out[strings.LastIndex(strings.TrimSpace(out), "\n")+1:]
	name := strings.Fields(last)
	if len(name) == 0 {
		return Orb{}, fmt.Errorf("`orbs create` on %s said nothing", host)
	}
	to := side{r: h.r, orb: name[0], name: name[0] + " on " + host, via: host}
	var log []string
	err = h.carry(to, func(line string) { log = append(log, line) })
	if err != nil {
		_, undo := driver.Run(ssh(host, "orbs", "destroy", to.orb)...)
		return Orb{}, errors.Join(err, undo)
	}
	return Orb{Name: to.orb, State: "running", Log: log}, nil
}

// createCommand is `orbs create` with what NewOrb says.
func createCommand(o NewOrb) []string {
	command := []string{"orbs", "create"}
	if o.Name != "" {
		command = append(command, o.Name)
	}
	for flag, value := range map[string]string{"--pattern": o.Pattern, "--priority": o.Priority, "--for": o.For} {
		if value != "" {
			command = append(command, flag, value)
		}
	}
	return command
}

// pack does it once, for all new orbs.
func (h *handover) pack(say func(string)) (*packed, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.packed == nil && h.err == nil {
		h.packed, h.err = h.packNow(say)
	}
	return h.packed, h.err
}

func (h *handover) packNow(say func(string)) (p *packed, err error) {
	dir, err := os.MkdirTemp("", "orbs-session-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	p = &packed{dir: dir}
	if p.oldHome, err = h.from.home(); err != nil {
		return nil, err
	}
	if err = h.pause(say); err != nil {
		return nil, err
	}
	if !h.move {
		defer h.resume() // a clone: the original goes on as soon as its files are copied
	}
	ignored, err := h.from.Run("sh", "-c", `cd "$1" && git ls-files -z --others --ignored --exclude-standard --directory`, "--", h.session.Folder)
	if err != nil {
		return nil, err
	}
	p.leftOut = leftOut(ignored)

	say("Packing the session and the project folder " + h.session.Folder + "...")
	names := append([]string{"sh", "-c", packSession, "--", filepath.Dir(h.session.File)}, h.agent.Files(h.session)...)
	if p.session, err = h.save(dir, "session", names); err != nil {
		return nil, err
	}
	p.project, err = h.save(dir, "project", []string{"bash", "-c", packProject, "--", h.session.Folder})
	return p, err
}

const packSession = `export COPYFILE_DISABLE=1
cd "$HOME/$1" || exit 1
shift
tar -cf - $(for name; do [ -e "$name" ] && echo "$name"; done)`

// Git says what the project is: its files that are tracked, and those that are not but are
// not ignored either, and all of .git. A file that was deleted and not yet committed is not
// there to copy.
const packProject = `export COPYFILE_DISABLE=1
cd "$1" || exit 1
{
  git ls-files -z --cached --others --exclude-standard | while IFS= read -r -d '' name; do
    if [ -e "$name" ] || [ -L "$name" ]; then printf '%s\0' "$name"; fi
  done
  printf '.git\0'
} | tar -cf - --null -T -`

// save runs a command that makes a tar, and keeps it with its checksum.
func (h *handover) save(dir, name string, command []string) (file, error) {
	path := filepath.Join(dir, name+".tar")
	out, err := os.Create(path)
	if err != nil {
		return file{}, err
	}
	sum := sha256.New()
	err = driver.RunStream(io.MultiWriter(out, sum), time.Hour, nil, h.from.argv(command...)...)
	return file{name, path, hex.EncodeToString(sum.Sum(nil))}, errors.Join(err, out.Close())
}

// pause stops the agent where it is, so that it never runs in two places and does not
// change what is copied.
func (h *handover) pause(say func(string)) error {
	pids, err := h.agent.Processes(h.from, h.session)
	if err != nil || len(pids) == 0 {
		return err
	}
	if err := h.signal("STOP", pids); err != nil {
		return err
	}
	h.paused = pids
	say(fmt.Sprintf("Paused %s in %s while its files are copied.", h.agent.Name(), h.from.name))
	return nil
}

func (h *handover) signal(name string, pids []int) error {
	command := []string{"kill", "-" + name}
	for _, pid := range pids {
		command = append(command, strconv.Itoa(pid))
	}
	_, err := h.from.Run(command...)
	return err
}

// resume lets the paused agent go on.
func (h *handover) resume() {
	if h.paused != nil {
		h.signal("CONT", h.paused)
		h.paused = nil
	}
}

// end is for a move that worked: the old agent ends, and so does the orb that it was in.
func (h *handover) end(say func(string)) {
	if h.paused != nil {
		h.signal("TERM", h.paused) // it acts on that when it goes on
		h.resume()
		say(fmt.Sprintf("Ended %s in %s.", h.agent.Name(), h.from.name))
	}
	if h.from.orb == "" {
		return
	}
	if _, err := h.r.Stop(h.from.orb); err != nil {
		say(fmt.Sprintf("Couldn't stop %s: %v", h.from.orb, err))
		return
	}
	say("Stopped " + h.from.orb + ". It is not deleted.")
}

// put gives the new orb the session and the project, and the agent goes on there.
func (h *handover) put(to side, p *packed, say func(string)) error {
	home, err := to.home()
	if err != nil {
		return err
	}
	folder := newFolder(p.oldHome, h.session.Folder, home)
	say("Copying to " + to.name + "...")
	for _, part := range []file{p.session, p.project} {
		if err := send(to, part); err != nil {
			return err
		}
	}
	say("Both parts arrived with the same checksums.")
	if len(p.leftOut) > 0 {
		say("Left out, because git ignores it: " + strings.Join(p.leftOut, ", "))
	}
	if _, err := to.Run("sh", "-c", unpackSession, "--", h.agent.FilesFolder(h.session, folder)); err != nil {
		return err
	}
	if _, err := to.Run("sh", "-c", unpackProject, "--", folder); err != nil {
		return err
	}
	gitIdentity(to)
	command := h.agent.Resume(h.session, !h.move)
	if !h.move {
		branch := "orbs/" + strings.TrimPrefix(to.orb, prefix)
		if _, err := to.Run("git", "-C", folder, "checkout", "-b", branch); err != nil {
			return err
		}
		command = append(command, h.told(to.name, folder, branch))
	} else {
		command = append(command, h.told(to.name, folder, ""))
	}
	return h.start(to, folder, command, say)
}

// send puts a tar in the orb, and checks that it is the same there.
func send(to side, part file) error {
	in, err := os.Open(part.path)
	if err != nil {
		return err
	}
	defer in.Close()
	var out strings.Builder
	err = driver.RunStream(&out, time.Hour, in, to.argv("sh", "-c", receiveTar, "--", part.name)...)
	if err != nil {
		return err
	}
	if got := strings.Fields(out.String()); len(got) == 0 || got[0] != part.sum {
		return fmt.Errorf("the %s arrived changed: its checksum is %q there, and %s here", part.name, out.String(), part.sum)
	}
	return nil
}

const receiveTar = `umask 077
mkdir -p ~/.cache/orbs
cat >~/.cache/orbs/"$1".tar && sha256sum <~/.cache/orbs/"$1".tar`

const unpackSession = `mkdir -p "$HOME/$1" && tar -xf ~/.cache/orbs/session.tar -C "$HOME/$1" --no-same-owner && rm ~/.cache/orbs/session.tar`

// The project goes into a folder that is not there yet: nothing is overwritten.
const unpackProject = `if [ -e "$1" ]; then echo "$1 is there already" >&2; exit 1; fi
mkdir -p "$1" && tar -xf ~/.cache/orbs/project.tar -C "$1" --no-same-owner && rm ~/.cache/orbs/project.tar`

// told is what the agent is told when it begins.
func (h *handover) told(orb, folder, branch string) string {
	if h.move {
		return fmt.Sprintf("You now run in the orb %s, moved from %s; the project is in %s and everything else is as it was.", orb, h.from.name, folder)
	}
	return fmt.Sprintf("You now run in the orb %s, a copy of %s that goes on by itself; the project is in %s, on the new git branch %s, and everything else is as it was.", orb, h.from.name, folder, branch)
}

// start begins the agent in the orb's shell, which is the one that its tab shows: the shell
// is a dtach session that `orbs shell` finds again. Nothing shows it yet, so it has no size,
// and an agent takes that for 80x24. A tab of just that size would then change nothing, and
// stay empty: so it begins with another size.
func (h *handover) start(to side, folder string, command []string, say func(string)) error {
	_, err := to.Run(append([]string{"sh", "-c", startAgent, "--", folder}, command...)...)
	if err != nil {
		return err
	}
	say("Started " + h.agent.Name() + " in the shell of " + to.name + ".")
	return nil
}

const startAgent = `folder=$1
shift
shell=$(getent passwd "$(id -un)" | cut -d: -f7)
cd ~ && dtach -n .orbs-shell -r winch "$shell" -ic 'stty rows 50 cols 200; cd "$1" || exit 1; shift; "$@"; exec "$0"' "$shell" "$folder" "$@"
sleep 1
[ -S .orbs-shell ]`
