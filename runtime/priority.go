package runtime

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"maps"
	"os"
	"time"
)

// weights are how much of the pool an orb gets beside others.
var weights = map[string]float64{"low": 1, "normal": 2, "high": 4}

// priority is one that an orb was given. "" is normal.
type priority struct {
	Level string    `json:"level"`
	Until time.Time `json:"until"` // zero: until it is changed

	length time.Duration // of one that starts when the orb is ready
}

// newPriority checks what someone asks for. "" is normal, and no end.
func newPriority(level, length string) (p priority, err error) {
	if level == "" {
		level = "normal"
	}
	if weights[level] == 0 {
		return p, fail(400, "The priority must be low, normal or high.")
	}
	if p.Level = level; length == "" {
		return p, nil
	}
	if level == "normal" {
		return p, fail(400, "Normal has no end: a duration goes with low or high.")
	}
	p.length, err = duration(length)
	return p, err
}

func duration(text string) (time.Duration, error) {
	d, err := time.ParseDuration(text)
	if err != nil || d <= 0 {
		return 0, fail(400, "%q is not a duration, like 30m or 2h.", text)
	}
	return d, nil
}

// from starts its time. Round leaves only the wall clock, which goes on while the computer
// sleeps.
func (p priority) from(now time.Time) priority {
	if p.length > 0 {
		p.Until, p.length = now.Add(p.length).Round(0), 0
	}
	return p
}

// at is what it is at a time: normal when it is over.
func (p priority) at(now time.Time) priority {
	if p.Level == "" || !p.Until.IsZero() && !now.Round(0).Before(p.Until) {
		return priority{Level: "normal"}
	}
	return p
}

// left is in whole seconds, 0 without an end.
func (p priority) left(now time.Time) int {
	if p.length > 0 {
		return max(1, int(p.length.Seconds()))
	}
	return secondsTo(p.Until, now)
}

func secondsTo(at, now time.Time) int {
	if at.IsZero() {
		return 0
	}
	return max(1, int(at.Sub(now.Round(0)).Seconds()))
}

// readJSON reads what is kept by machine.
func readJSON[T any](name string) map[string]T {
	all := map[string]T{}
	data, err := os.ReadFile(statePath(name))
	if err == nil {
		err = json.Unmarshal(data, &all)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Print(err)
	}
	return all
}

func writeJSON(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return writeState(name, data)
}

// priorityOf is by the machine's ID, which a rename doesn't change.
func (r *Runtime) priorityOf(id string) priority {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.priorities[id].at(time.Now())
}

func (r *Runtime) keepPriority(id string, p priority) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	delete(r.priorities, id)
	if p.Level != "normal" {
		r.priorities[id] = p.from(now)
	}
	return writeJSON("priorities.json", r.priorities)
}

// endPriorities forgets those that are over.
func (r *Runtime) endPriorities(now time.Time) {
	r.mu.Lock()
	over := maps.Clone(r.priorities)
	r.mu.Unlock()
	maps.DeleteFunc(over, func(_ string, p priority) bool { return p.at(now).Level != "normal" })
	if len(over) == 0 || !r.driver.Up() {
		return
	}
	machines, err := r.driver.Machines()
	if err != nil {
		return
	}
	for id, p := range over {
		same, err := r.endPriority(id, p)
		if !same {
			continue
		}
		for _, m := range machines {
			if m.ID == id {
				r.did(LogLine{Operation: "priorityEnded", Orb: m.Name, Params: map[string]string{"priority": p.Level}}, err)
			}
		}
	}
}

// endPriority forgets one, unless it was changed meanwhile. same says that it was forgotten,
// or that this failed, in err.
func (r *Runtime) endPriority(id string, p priority) (same bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.priorities[id] != p {
		return false, nil
	}
	delete(r.priorities, id)
	return true, writeJSON("priorities.json", r.priorities)
}

// SetPriority replaces the orb's priority, and its end.
func (r *Runtime) SetPriority(name, level, length string) (Orb, error) {
	name, err := CleanName(name)
	if err != nil {
		return Orb{}, err
	}
	if level == "" {
		return Orb{}, fail(400, "The priority must be low, normal or high.")
	}
	p, err := newPriority(level, length)
	if err != nil {
		return Orb{}, err
	}
	defer r.hold(name)()
	o, err := r.ready(name, "login", "updating")
	if err != nil {
		return o, err
	}
	if err := r.keepPriority(o.ID, p); err != nil {
		return o, err
	}
	return r.Get(name)
}
