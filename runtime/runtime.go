// Package runtime has the orbs and everything done to them. Its HTTP API (api.go) is the
// way in for every client.
package runtime

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

const (
	base   = "nixos-base" // built once; new orbs are copies of it
	prefix = "orb-"
	every  = 5 * time.Second // between two looks at the pool
	keep   = 5 * time.Minute // how it ended, for who waits for the orb
)

// Error is one the caller can do something about.
type Error struct {
	Status  int
	Message string
}

func (e Error) Error() string { return e.Message }

func fail(status int, format string, args ...any) error {
	return Error{status, fmt.Sprintf(format, args...)}
}

// Orb is what the API answers about one.
type Orb struct {
	ID            string     `json:"id" about:"Stays the same when it is renamed. Empty until it exists."`
	Name          string     `json:"name" about:"With the orb- in front."`
	State         string     `json:"state" enum:"running stopped stopping restarting destroying creating updating login failed" about:"login: usable, but not on Tailscale until someone opens url. failed: it couldn't be made, and only this record is left, for 5 minutes."`
	URL           string     `json:"url" about:"To open when the state is login."`
	Error         string     `json:"error" about:"Why making or updating it failed."`
	Uptime        int        `json:"uptime" about:"Seconds since it was seen to start running, or 0 while it doesn't run. It is not known from before the daemon first saw the orb."`
	Priority      string     `json:"priority" enum:"low normal high" about:"How much of the pool it gets beside others."`
	PriorityUntil *time.Time `json:"priority_until,omitempty" about:"When it is normal again. Missing: when someone changes it."`
	PriorityLeft  int        `json:"priority_left" about:"The same in seconds from now, or 0. While the orb is being made: from when it is ready."`
	GCAt          *time.Time `json:"gc_at,omitempty" about:"When it is destroyed. Missing: it isn't marked."`
	GCLeft        int        `json:"gc_left" about:"The same in seconds from now: 1 when it is due, 0 when it isn't marked."`
	Notified      bool       `json:"notified" about:"The desktop showed a notification of how the last job ended, or that it needs a login. False again after 5 minutes, a rename or a new job."`
	Job           string     `json:"job,omitempty" about:"What was last done to it, as the API log calls it. Gone 5 minutes after it ended."`
	Log           []string   `json:"log,omitempty" about:"The output of what is being done to it now."`
}

// job is something slow being done to an orb.
type job struct {
	id              string // in the API log
	begun           time.Time
	state, url, err string
	log             []string
	priority        priority // for when it is made
	left            bool     // there is a machine that isn't finished, as in unfinished.json
	notified        bool
	ended           time.Time
	retry           time.Time // when to try again to remove what is left
	wait            time.Duration
}

type Runtime struct {
	driver     driver.Driver
	mu         sync.Mutex // jobs, shown and held. Never locked while the driver works: that can take long
	jobs       map[string]*job
	held       map[string]*nameLock // see hold
	priorities map[string]priority  // by the machine's ID, as marks: a rename doesn't change that
	marks      map[string]time.Time // when to destroy it, see gc.go
	started    map[string]time.Time // when each running machine was seen to start, by its ID
	ending     map[string]string    // the state of those being stopped or destroyed
	shown      *Pool
	runs       map[string]run // commands that may still end, by ID
	calls      callLog
	places     places
	base       sync.Mutex   // one at a time builds or copies the base
	building   atomic.Bool  // the base is being built
	asked      atomic.Bool  // from BuildBase on, until it is known how that ended
	buildError atomic.Value // why the last build by BuildBase failed: a string
}

func New(d driver.Driver) *Runtime {
	r := &Runtime{driver: d, jobs: map[string]*job{}, held: map[string]*nameLock{}, ending: map[string]string{}, runs: map[string]run{}, calls: callLog{lines: make(chan LogLine, 1000)},
		priorities: readJSON[priority]("priorities.json"), marks: readJSON[time.Time]("gc.json"), started: readJSON[time.Time]("started.json")}
	// Being made when the daemon last stopped, so never finished: Sweep removes them.
	for name := range readUnfinished() {
		if valid.MatchString(name) {
			r.jobs[name] = &job{state: "failed", err: "It was interrupted while being made.", left: true}
		}
	}
	return r
}

// Share keeps sharing the pool.
func (r *Runtime) Share() {
	p := &pool{driver: r.driver, priority: r.priorityOf}
	last := ""
	for ; ; time.Sleep(every) {
		shown, err := p.step()
		if err != nil {
			if err.Error() != last { // not the same line every few seconds
				last = err.Error()
				log.Print("pool: ", err)
			}
			continue
		}
		last = ""
		r.mu.Lock()
		r.shown = shown
		r.mu.Unlock()
		if shown != nil {
			r.noteRunning(p.ids)
		}
	}
}

// noteRunning remembers when each machine that runs was first seen to, and forgets the others.
func (r *Runtime) noteRunning(running map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now, changed := time.Now().Round(0), false
	for _, id := range running {
		if _, known := r.started[id]; !known {
			r.started[id], changed = now, true
		}
	}
	for id := range r.started {
		if !slices.Contains(slices.Collect(maps.Values(running)), id) {
			delete(r.started, id)
			changed = true
		}
	}
	if changed {
		if err := writeJSON("started.json", r.started); err != nil {
			log.Print(err)
		}
	}
}

func (r *Runtime) Pool() *Pool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.shown
}

var valid = regexp.MustCompile(`^orb-[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$`)

// CleanName is the orb's name for what someone typed.
func CleanName(name string) (string, error) {
	name = strings.Join(strings.FieldsFunc(strings.ToLower(name), func(c rune) bool { return c == ' ' || c == '_' }), "-")
	if !strings.HasPrefix(name, prefix) {
		name = prefix + name
	}
	if !valid.MatchString(name) {
		return "", fail(400, "Use small letters, digits and dashes.")
	}
	return name, nil
}

// nameLock is the lock of one name, and how many hold or wait for it.
type nameLock struct {
	sync.Mutex
	users int
}

// hold makes other requests that change these orbs wait until release. A lock is kept only
// while someone uses it, so the locks of orbs that are gone don't pile up.
func (r *Runtime) hold(names ...string) (release func()) {
	slices.Sort(names) // the same order for all, or two could wait for each other
	names = slices.Compact(names)
	var locks []*nameLock
	for _, name := range names {
		r.mu.Lock()
		if r.held[name] == nil {
			r.held[name] = &nameLock{}
		}
		lock := r.held[name]
		lock.users++ // before the wait, so nobody removes it from under us
		r.mu.Unlock()
		lock.Lock()
		locks = append(locks, lock)
	}
	return func() {
		for i, lock := range locks {
			lock.Unlock()
			r.mu.Lock()
			if lock.users--; lock.users == 0 {
				delete(r.held, names[i])
			}
			r.mu.Unlock()
		}
	}
}

func (r *Runtime) List() ([]Orb, error) {
	// The jobs first: one that ends meanwhile must not make its orb seem missing.
	jobs := map[string]job{}
	r.mu.Lock()
	for name, j := range r.jobs {
		jobs[name] = *j
	}
	ending, priorities, marks, started := maps.Clone(r.ending), maps.Clone(r.priorities), maps.Clone(r.marks), maps.Clone(r.started)
	r.mu.Unlock()
	orbs := []Orb{}
	if r.driver.Up() {
		machines, err := r.driver.Machines()
		if err != nil {
			return nil, err
		}
		for _, m := range machines {
			if valid.MatchString(m.Name) {
				state := "stopped"
				if m.Running {
					state = "running"
				}
				orbs = append(orbs, Orb{ID: m.ID, Name: m.Name, State: state})
			}
		}
	}
	for name, j := range jobs {
		i := slices.IndexFunc(orbs, func(o Orb) bool { return o.Name == name })
		if i < 0 {
			if j.state == "" {
				continue // an update's result, for one that is gone
			}
			orbs = append(orbs, Orb{Name: name})
			i = len(orbs) - 1
		}
		if j.state != "" {
			orbs[i].State = j.state
		}
		orbs[i].URL, orbs[i].Error, orbs[i].Notified, orbs[i].Job, orbs[i].Log = j.url, j.err, j.notified, j.id, slices.Clone(j.log)
	}
	now := time.Now()
	for i, o := range orbs {
		if state := ending[o.Name]; state != "" {
			orbs[i].State = state
		}
		p := priorities[o.ID].at(now)
		if o.State == "creating" {
			p = jobs[o.Name].priority.at(now)
		}
		orbs[i].Priority, orbs[i].PriorityLeft = p.Level, p.left(now)
		if !p.Until.IsZero() {
			orbs[i].PriorityUntil = &p.Until
		}
		if at, running := started[o.ID], o.State == "running" || o.State == "login"; running && !at.IsZero() {
			orbs[i].Uptime = int(now.Sub(at).Seconds())
		}
		if at := marks[o.ID]; !at.IsZero() {
			orbs[i].GCAt, orbs[i].GCLeft = &at, secondsTo(at, now)
		}
	}
	slices.SortFunc(orbs, func(a, b Orb) int { return strings.Compare(a.Name, b.Name) })
	return orbs, nil
}

func (r *Runtime) Get(name string) (Orb, error) {
	name, err := CleanName(name)
	if err != nil {
		return Orb{}, err
	}
	orbs, err := r.List()
	if err != nil {
		return Orb{}, err
	}
	for _, o := range orbs {
		if o.Name == name {
			return o, nil
		}
	}
	if !r.driver.Up() { // it may exist
		return Orb{}, fail(503, "%s isn't running, so nobody knows if there is an %s.", r.driver.Name(), name)
	}
	return Orb{}, fail(404, "There is no %s.", name)
}

// ready returns the orb if nothing is being done to it, or only what allowed says.
func (r *Runtime) ready(name string, allowed ...string) (Orb, error) {
	o, err := r.Get(name)
	if err != nil || slices.Contains(append(allowed, "running", "stopped"), o.State) {
		return o, err
	}
	if o.State == "failed" {
		return o, fail(409, "%s couldn't be made. Create it again, or destroy it.", o.Name)
	}
	return o, fail(409, "%s is %s.", o.Name, o.State)
}

// NewOrb is what `create` takes. Clone and move take it too: add an option here, and in
// the CLI's createOptions, and all three have it.
type NewOrb struct{ Name, Pattern, Priority, For string }

// step is more to do for a new orb, after it is made and before it is ready. If it fails, so
// does the orb, and nothing of it is left.
type step func(name string, j *job) error

// Make makes an orb, with the name or with one that the pattern gives. The priority counts
// from when it is ready.
func (r *Runtime) Make(o NewOrb, then step) (Orb, error) {
	if o.Name == "" {
		return r.makeNamed(o, then)
	} else if o.Pattern != "" {
		return Orb{}, fail(400, "Send a name or a pattern, not both.")
	}
	return r.makeOne(o, then)
}

func (r *Runtime) makeOne(o NewOrb, then step) (Orb, error) {
	name, err := CleanName(o.Name)
	if err != nil {
		return Orb{}, err
	}
	p, err := newPriority(o.Priority, o.For)
	if err != nil {
		return Orb{}, err
	}
	defer r.hold(name)()
	if state, left := r.state(name); left {
		if err := r.removeRest(name); err != nil {
			return Orb{}, fail(409, "What is left of %s can't be removed yet: %v", name, err)
		}
	} else if state != "" && state != "failed" {
		return Orb{}, fail(409, "%s already exists.", name)
	}
	// Not List: it misses those of a driver that is off.
	if _, exists, err := r.find(name); err != nil {
		return Orb{}, err
	} else if exists {
		return Orb{}, fail(409, "%s already exists.", name)
	}
	if err := r.roomOnDisk(); err != nil {
		return Orb{}, err
	}
	id := r.background(name, "creating", p, func(name string, j *job) error { return r.create(name, j, then) })
	return Orb{Name: name, Job: id, State: "creating", Priority: p.Level, PriorityLeft: p.left(time.Now())}, nil
}

// Destroy deletes an orb. One that runs is only deleted with force: it is easy to name the
// wrong one.
func (r *Runtime) Destroy(name string, force bool) error {
	name, err := CleanName(name)
	if err != nil {
		return err
	}
	defer r.hold(name)()
	o, err := r.ready(name, "failed", "login")
	if err != nil {
		return err
	}
	if !force && (o.State == "running" || o.State == "login") {
		return fail(409, "%s is running. Stop it first, or delete it anyway: orbs rm -f %s.", name, name)
	}
	return r.destroy(o)
}

// destroy is for who holds the orb.
func (r *Runtime) destroy(o Orb) (err error) {
	name := o.Name
	defer r.end(name, "destroying")()
	if _, left := r.state(name); left {
		err = r.removeRest(name)
	} else if o.State != "failed" {
		r.quietly(name, "tailscale", "logout") // or it stays in the tailnet's list
		err = r.deleteMachine(name, o.ID)
	}
	if err != nil {
		return err
	}
	r.forget(name)
	return errors.Join(r.keepPriority(o.ID, priority{Level: "normal"}), r.mark(o.ID, nil, time.Time{}))
}

// state is that of the orb's job, and whether that left a half-made machine.
func (r *Runtime) state(name string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j := r.jobs[name]; j != nil {
		return j.state, j.state == "failed" && j.left
	}
	return "", false
}

func (r *Runtime) forget(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.jobs, name)
}

func (r *Runtime) Rename(name, new string) (Orb, error) {
	name, err := CleanName(name)
	if err != nil {
		return Orb{}, err
	}
	if new, err = CleanName(new); err != nil {
		return Orb{}, err
	}
	defer r.hold(name, new)()
	o, err := r.ready(name)
	if err != nil || name == new {
		return o, err
	}
	if o.State == "running" && !r.driver.RenamesRunning() {
		return o, fail(409, "Stop %s first: %s can't rename it while it runs.", name, r.driver.Name())
	}
	if _, err := r.Get(new); err == nil {
		return o, fail(409, "%s already exists.", new)
	}
	if err := r.driver.Rename(name, new); err != nil {
		return o, err
	}
	r.forget(name)
	os.Rename(logPath(name), logPath(new))
	r.quietly(new, "tailscale", "set", "--hostname="+new)
	// The file that nix/machine.nix writes at boot, so that SSH sends the new name at once.
	r.quietly(new, "sh", "-c", `echo "SetEnv LC_ORBS_NAME=$1" >/run/orbs-ssh.conf.new && mv /run/orbs-ssh.conf.new /run/orbs-ssh.conf`, "--", new)
	return r.Get(new)
}

func (r *Runtime) Start(name string) (Orb, error) {
	name, err := CleanName(name)
	if err != nil {
		return Orb{}, err
	}
	if err := r.notEnding(name); err != nil {
		return Orb{}, err
	}
	defer r.hold(name)()
	return r.start(name)
}

// end shows a state while an orb is stopped or destroyed, for who holds it.
func (r *Runtime) end(name, state string) (ended func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ending[name] = state
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.ending, name)
	}
}

// notEnding refuses what would start an orb again as soon as it is stopped.
func (r *Runtime) notEnding(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if state := r.ending[name]; state != "" {
		return fail(409, "%s is %s.", name, state)
	}
	return nil
}

// start is Start for who holds the orb.
func (r *Runtime) start(name string) (Orb, error) {
	o, err := r.ready(name, "login")
	if err != nil || o.State != "stopped" {
		return o, err
	}
	if config, err := LoadConfig(); err != nil {
		// Not kept from its work by a typo: it starts with the folders it had.
		note(name, fmt.Sprintf("The shared folders stay as they were: %v", err))
		if err := r.driver.Start(name); err != nil {
			return o, err
		}
	} else if err := r.startShared(name, config, nil); err != nil {
		return o, err
	}
	r.limitNow(name)
	r.applyPrompt(name)
	return r.Get(name)
}

func (r *Runtime) Stop(name string) (Orb, error) {
	name, err := CleanName(name)
	if err != nil {
		return Orb{}, err
	}
	defer r.hold(name)()
	o, err := r.ready(name)
	if err != nil || o.State != "running" {
		return o, err
	}
	ended := r.end(name, "stopping")
	err = r.driver.Stop(name)
	ended()
	if err != nil {
		return o, err
	}
	return r.Get(name)
}

// Restart stops an orb and starts it again, as one step: it keeps its name, priority and
// mark. A stopped orb is started.
func (r *Runtime) Restart(name string) (Orb, error) {
	name, err := CleanName(name)
	if err != nil {
		return Orb{}, err
	}
	if err := r.notEnding(name); err != nil {
		return Orb{}, err
	}
	defer r.hold(name)()
	o, err := r.ready(name)
	if err != nil {
		return o, err
	}
	if o.State == "running" {
		ended := r.end(name, "restarting")
		err := r.driver.Stop(name)
		ended()
		if err != nil {
			return o, err
		}
	}
	return r.start(name)
}

// Update applies the flake as it is now.
func (r *Runtime) Update(name string) (Orb, error) {
	name, err := CleanName(name)
	if err != nil {
		return Orb{}, err
	}
	defer r.hold(name)()
	if o, err := r.ready(name); err != nil {
		return o, err
	}
	o, err := r.start(name)
	if err != nil {
		return o, err
	}
	o.Job = r.background(name, "updating", priority{}, func(name string, j *job) error {
		config, err := LoadConfig()
		if err != nil {
			return err
		}
		b, err := newBuild(config, r.driver.Name())
		if err != nil {
			return err
		}
		if err := r.rebuild(name, name, b, j); err != nil {
			return err
		}
		r.applyPrompt(name)
		return nil
	})
	o.State, o.URL, o.Error, o.Notified, o.Log = "updating", "", "", false, nil
	return o, nil
}

// Attach returns the command that opens a shell in it. The shell outlives the terminal:
// attaching again finds it as it was.
func (r *Runtime) Attach(name string) ([]string, error) {
	name, err := CleanName(name)
	if err != nil {
		return nil, err
	}
	if err := r.notEnding(name); err != nil {
		return nil, err
	}
	defer r.hold(name)()
	o, err := r.start(name)
	if err != nil {
		return nil, err
	}
	config, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	if err := r.copyFiles(o.Name, config); err != nil {
		return nil, err
	}
	gitIdentity(side{r: r, orb: o.Name})
	r.applyPrompt(o.Name)
	if config.Tailscale && o.State != "login" && hasKey() {
		// Tailscale forgets an ephemeral machine that was off for a while.
		go func() {
			if err := r.joinWithKey(o.Name); err != nil {
				log.Printf("%s: %v", o.Name, err)
			}
		}()
	}
	first := `exec "$0"`
	if config.Open != "" {
		first = config.Open + "; " + first
	}
	// ctrl_l: with winch, a program paints nothing on a new terminal of the same size.
	return r.driver.Argv(o.Name, driver.As{TTY: true}, "sh", "-c",
		sayWaiting+`shell=$(getent passwd "$(id -un)" | cut -d: -f7)
exec dtach -A .orbs-shell -r ctrl_l "$shell" -ic "$1" "$shell"`, "--", first), nil
}

// sayWaiting tells a new terminal that a Claude in the orb waits for the user (OSC 7501).
// Claude says it once, to the terminal of that moment, and dtach doesn't repeat it.
const sayWaiting = `for file in .claude/sessions/*.json; do
	grep -q '"status":"waiting"' "$file" 2>/dev/null || continue
	kill -0 "$(sed -nE 's/^\{"pid":([0-9]+).*/\1/p' "$file")" 2>/dev/null || continue
	why=$(sed -nE 's/.*"waitingFor":"([^"]*)".*/\1/p' "$file") kind=question
	case $why in *permission*) kind=permission ;; esac
	printf '\033]7501;state=blocked:kind=%s:app=claude-code:msg=%s\033\\' "$kind" "$(printf %s "${why:-waiting for you}" | base64 | tr -d '\n')"
done
`

// Exec returns the command that runs command in it.
func (r *Runtime) Exec(name string, root bool, command []string) ([]string, error) {
	if len(command) == 0 || command[0] == "" {
		return nil, fail(400, "Which command?")
	}
	if command[0][0] == '-' { // the driver's command would take it for a flag of its own
		return nil, fail(400, "A command can't start with a dash.")
	}
	o, err := r.Start(name)
	if err != nil {
		return nil, err
	}
	return r.driver.Argv(o.Name, driver.As{Root: root}, command...), nil
}

// background does work on an orb, for who holds it. It returns the job's ID.
func (r *Runtime) background(name, state string, p priority, work func(string, *job) error) (id string) {
	j := &job{id: newID(), begun: time.Now(), state: state, priority: p}
	r.mu.Lock()
	r.jobs[name] = j
	r.mu.Unlock()
	record(name, fmt.Sprintf("\n== %s %s", time.Now().Format(time.DateTime), state))
	go func() {
		err := work(name, j)
		current := r.current(name, j)
		result := err
		if !current {
			result = errors.New("destroyed meanwhile")
		}
		r.did(LogLine{Time: j.begun, Operation: map[string]string{"creating": "createEnded", "updating": "updateEnded"}[state], Orb: name, Job: j.id}, result)
		if !current {
			return
		}
		text, failed := "Ready.", "Couldn't be made: "
		if state == "updating" {
			text, failed = "Updated.", "The update failed: "
		}
		if err == nil {
			record(name, "Done.")
		} else {
			note(name, state+" failed: "+err.Error())
			text = failure(name, failed+short(err.Error()))
		}
		sent := notify(name, text) // before anyone can see the new state

		defer r.sweep(name) // after the unlock
		r.mu.Lock()
		defer r.mu.Unlock()
		j.state, j.url, j.notified, j.ended = "", "", sent, time.Now()
		if err == nil {
			j.log = nil
			return
		}
		j.err = failure(name, err.Error())
		if state == "creating" {
			j.state = "failed"
		}
	}()
	return j.id
}

// current says that the job is still the orb's: not when that was destroyed.
func (r *Runtime) current(name string, j *job) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.jobs[name] == j
}

func (r *Runtime) say(name string, j *job, line string) {
	record(name, line)
	if j == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	j.log = append(j.log, line)
}

// Sweep keeps removing what is left of orbs that couldn't be made, and old logs.
func (r *Runtime) Sweep() {
	for cleaned := (time.Time{}); ; time.Sleep(every) {
		r.mu.Lock()
		maps.DeleteFunc(r.jobs, func(_ string, j *job) bool {
			failedUpdate := j.state == "" && j.err != "" // shown until the next one
			return !j.ended.IsZero() && time.Since(j.ended) > keep && !j.left && !failedUpdate
		})
		names := slices.Collect(maps.Keys(r.jobs))
		r.mu.Unlock()
		for _, name := range names {
			r.sweep(name)
		}
		r.endPriorities(time.Now())
		r.watchConfig()
		trimDaemonLog()
		if time.Since(cleaned) > 24*time.Hour {
			removeOldLogs()
			cleaned = time.Now()
		}
	}
}

// sweep removes the machine of an orb that couldn't be made.
func (r *Runtime) sweep(name string) {
	if _, left := r.state(name); !left {
		return // without waiting for who holds it
	}
	defer r.hold(name)()
	r.mu.Lock()
	j := r.jobs[name]
	due := j != nil && j.state == "failed" && j.left && time.Now().After(j.retry) // it may have changed
	r.mu.Unlock()
	if !due || !r.driver.Up() {
		return
	}
	err := r.removeRest(name)
	if err != nil {
		note(name, "couldn't remove what is left of it: "+err.Error())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		j.wait = min(max(2*j.wait, every), 10*time.Minute)
		j.retry = time.Now().Add(j.wait)
	} else if j.ended.IsZero() { // from before the daemon started: nobody waits for it
		delete(r.jobs, name)
	}
}

// errOther says that a machine has the name of ours, but is another.
var errOther = errors.New("it is another machine than the one that was made")

// deleteMachine deletes the machine that has this name and this ID, and nothing else: the
// name alone may have been taken by someone else meanwhile.
func (r *Runtime) deleteMachine(name, id string) error {
	if id == "" {
		note(name, "not deleted: the driver gave it no ID, so it can't be sure that it is ours")
		return fail(409, "%s has no ID from the driver, so orbs doesn't delete it.", name)
	}
	driver.Forget(r.driver) // in the last second, the name may have become another machine's
	m, exists, err := r.find(name)
	if err != nil || !exists {
		return err
	}
	if m.ID != id {
		note(name, "not deleted: it has another ID than the machine that orbs made")
		return errOther
	}
	return r.driver.Delete(name)
}

// removeRest deletes a half-made machine, for who holds the orb. Only the machine that was
// recorded goes: if the name is another's now, ours is gone already.
func (r *Runtime) removeRest(name string) error {
	err := r.deleteMachine(name, readUnfinished()[name])
	if err != nil && !errors.Is(err, errOther) {
		return err
	}
	if err := r.unfinished(name, ""); err != nil {
		return err
	}
	note(name, "removed what was left of it")
	r.did(LogLine{Operation: "orbCleaned", Orb: name}, nil)
	return nil
}

// unfinished says which machine of the orb nobody may use yet, by its ID. "" is none.
func (r *Runtime) unfinished(name, id string) error {
	if err := writeUnfinished(name, id); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if j := r.jobs[name]; j != nil {
		j.left = id != ""
	}
	return nil
}

// readUnfinished has the ID of each half-made machine, by name.
func readUnfinished() map[string]string { return readJSON[string]("unfinished.json") }

var unfinishedFile sync.Mutex

func writeUnfinished(name, id string) error {
	unfinishedFile.Lock()
	defer unfinishedFile.Unlock()
	all := readUnfinished()
	if id == "" {
		delete(all, name)
	} else {
		all[name] = id
	}
	return writeJSON("unfinished.json", all)
}

func writeState(name string, data []byte) error { return WritePrivate(statePath(name), data) }
