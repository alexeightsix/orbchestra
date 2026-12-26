package runtime

import (
	"context"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// An orb that someone marked is destroyed at the time of its mark. Nothing else ever is.

// idleFor is how long no terminal of an orb may have been used before it is deleted: the
// setting gc_idle, 10 minutes if there is none.
func idleFor() time.Duration {
	if c, err := LoadConfig(); err == nil && c.GCIdle != "" {
		if d, err := duration(c.GCIdle); err == nil {
			return d
		}
	}
	return 10 * time.Minute
}

const (
	markFor = time.Hour       // if nobody says how long
	asleep  = time.Minute     // without a look for so long, a mark may have ended unseen
	grace   = 5 * time.Minute // for one that did
)

// SetGC marks an orb, or changes its mark. in is a duration.
func (r *Runtime) SetGC(name, in string) (Orb, error) {
	length := markFor
	if in != "" {
		var err error
		if length, err = duration(in); err != nil {
			return Orb{}, err
		}
	}
	o, err := r.changeMark(name, time.Now().Add(length))
	if err == nil {
		warn(o.Name, length)
	}
	return o, err
}

// CancelGC takes the mark away.
func (r *Runtime) CancelGC(name string) (Orb, error) { return r.changeMark(name, time.Time{}) }

func (r *Runtime) changeMark(name string, at time.Time) (Orb, error) {
	name, err := CleanName(name)
	if err != nil {
		return Orb{}, err
	}
	defer r.hold(name)()
	o, err := r.ready(name, "login", "updating")
	if err != nil {
		return o, err
	}
	if err := r.mark(o.ID, nil, at); err != nil {
		return o, err
	}
	return r.Get(name)
}

// mark sets the time of a machine's mark, or removes that if at is zero. With old it does so
// only if the mark is still that one.
func (r *Runtime) mark(id string, old *time.Time, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if old != nil && !r.marks[id].Equal(*old) {
		return nil
	}
	if at.IsZero() {
		delete(r.marks, id)
	} else {
		r.marks[id] = at.Round(0) // the wall clock, which goes on while the computer sleeps
	}
	return writeJSON("gc.json", r.marks)
}

func warn(name string, left time.Duration) {
	text := left.String()
	for _, zero := range []string{"m0s", "h0m"} {
		if strings.HasSuffix(text, zero) {
			text = text[:len(text)-2]
		}
	}
	record(name, fmt.Sprintf("%s marked: deleted in %s", time.Now().Format(time.DateTime), text))
}

// Collect keeps destroying the orbs whose time has come.
func (r *Runtime) Collect() {
	last := time.Time{}
	for ; ; time.Sleep(every) {
		if !r.driver.Up() {
			continue
		}
		if err := r.collect(time.Now(), last); err != nil {
			log.Print("gc: ", err)
			continue
		}
		last = time.Now()
	}
}

// collect is one look; last is when the one before was.
func (r *Runtime) collect(now, last time.Time) error {
	now = now.Round(0)
	r.mu.Lock()
	marks := maps.Clone(r.marks)
	r.mu.Unlock()
	maps.DeleteFunc(marks, func(_ string, at time.Time) bool { return now.Before(at) })
	if len(marks) == 0 {
		return nil
	}
	machines, err := r.driver.Machines()
	if err != nil {
		return err
	}
	// The daemon, the driver or the computer was off: nobody could see it coming.
	unseen := now.Sub(last.Round(0)) > asleep
	for id, at := range marks {
		i := slices.IndexFunc(machines, func(m driver.Machine) bool { return m.ID == id })
		switch {
		case i < 0 || !valid.MatchString(machines[i].Name): // gone, or no longer an orb
			err = r.mark(id, &at, time.Time{})
		case unseen:
			if err = r.mark(id, &at, now.Add(grace)); err == nil {
				warn(machines[i].Name, grace)
				r.did(LogLine{Operation: "orbMarkMoved", Orb: machines[i].Name, Params: map[string]string{"in": grace.String()}}, nil)
			}
		default:
			err = r.collectOne(id, machines[i].Name, at, now)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) collectOne(id, name string, at, now time.Time) error {
	idle := idleFor()
	defer r.hold(name)()
	r.mu.Lock()
	changed := !r.marks[id].Equal(at)
	r.mu.Unlock()
	if changed {
		return nil
	}
	o, err := r.ready(name, "login")
	if err != nil || o.ID != id || o.State != "stopped" && r.attached(name, idle) {
		return nil // the next look tries again
	}
	if kept := r.confirmGC(name); kept != "" {
		note(name, "kept: "+kept)
		return r.mark(id, &at, time.Time{})
	}
	begun := time.Now()
	err = r.destroy(o)
	r.did(LogLine{Time: begun, Operation: "orbCollected", Orb: name}, err)
	if err != nil {
		note(name, "couldn't delete it: "+err.Error())
		return r.mark(id, &at, now.Add(grace))
	}
	note(name, "deleted, because it was marked")
	return nil
}

// An open shell alone says little: Rex keeps a tab for each orb. So this looks at when something
// was last typed or shown in any terminal of the orb, SSH too. An agent that works draws all the
// time, so one that does is never deleted under its feet.
func attachedScript(idle time.Duration) string {
	minutes := strconv.FormatFloat(idle.Minutes(), 'f', 3, 64)
	return "found=$(find /dev/pts -name '[0-9]*' '(' -amin -" + minutes + " -o -mmin -" + minutes + " ')') || exit 1\n" +
		"if [ -n \"$found\" ]; then echo yes; else echo no; fi"
}

// attached says whether someone or something may be working in the orb: also when it doesn't
// answer.
func (r *Runtime) attached(name string, idle time.Duration) bool {
	out, err := driver.RunInput(10*time.Second, nil, r.driver.Argv(name, driver.As{}, "sh", "-c", attachedScript(idle))...)
	return err != nil || strings.TrimSpace(out) != "no"
}

// confirmGC asks the owner, through the command of gc_confirm, before an orb is deleted. It
// answers why the orb stays, or "" if it may go. Without the setting nobody is asked.
func (r *Runtime) confirmGC(name string) string {
	c, err := LoadConfig()
	if err != nil || strings.TrimSpace(c.GCConfirm) == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", c.GCConfirm) // the daemon's own PATH has no sh
	cmd.Env = append(os.Environ(), "ORB="+name)
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "nobody answered within 2 minutes"
		}
		return "the owner said no, or gc_confirm failed: " + err.Error()
	}
	return ""
}
