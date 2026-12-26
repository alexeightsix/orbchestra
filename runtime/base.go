package runtime

import (
	"os"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// Base is the machine that all orbs are copied from.
type Base struct {
	Name      string     `json:"name" about:"The name of its machine in the driver."`
	State     string     `json:"state" about:"missing, stopped, running or building. missing: the next orb makes it. It runs only while it is built or changed."`
	ID        string     `json:"id" about:"Of its machine. Empty while it is missing."`
	BuiltFrom string     `json:"built_from" about:"The flake, its configuration and the module that it was last built from. Empty if that never finished."`
	BuiltAt   *time.Time `json:"built_at,omitempty" about:"When that finished."`
	Error     string     `json:"error" about:"Why the last build failed. Empty after one that worked."`
}

// Base says what the base is now.
func (r *Runtime) Base() (Base, error) {
	if !r.driver.Up() {
		return Base{}, fail(503, "%s isn't running, so nobody knows if there is a base.", r.driver.Name())
	}
	b := Base{Name: base, State: "missing"}
	if m, exists, err := r.find(base); err != nil {
		return b, err
	} else if exists {
		b.ID, b.State = m.ID, "stopped"
		if m.Running {
			b.State = "running"
		}
	}
	if r.building.Load() || r.asked.Load() {
		b.State = "building"
	}
	b.Error, _ = r.buildError.Load().(string)
	if stamp, err := os.ReadFile(statePath("base")); err == nil {
		b.BuiltFrom = string(stamp)
	}
	if info, err := os.Stat(statePath("base")); err == nil && b.BuiltFrom != "" {
		at := info.ModTime()
		b.BuiltAt = &at
	}
	return b, nil
}

// BuildBase builds it, or applies the flake and the module as they are now. Answers at once.
func (r *Runtime) BuildBase(force bool) (Base, error) {
	if r.building.Load() {
		return Base{}, fail(409, "The base is being built already.")
	}
	config, err := LoadConfig()
	if err != nil {
		return Base{}, err
	}
	if !r.asked.CompareAndSwap(false, true) {
		return Base{}, fail(409, "The base is being built already.")
	}
	go func() {
		defer r.asked.Store(false) // after the error is there to read
		r.base.Lock()
		defer r.base.Unlock()
		reason := ""
		if err := r.prepareBase(base, config, nil, force); err != nil {
			reason = err.Error()
			note(base, "failed: "+reason)
		}
		r.buildError.Store(reason)
	}()
	b, err := r.Base()
	b.State = "building"
	return b, err
}

// DeleteBase deletes it: the next orb makes it anew.
func (r *Runtime) DeleteBase() error {
	if !r.driver.Up() {
		return fail(503, "%s isn't running, so nobody knows if there is a base.", r.driver.Name())
	}
	r.base.Lock() // not while an orb is copied from it
	defer r.base.Unlock()
	if m, exists, err := r.find(base); err != nil {
		return err
	} else if !exists {
		return fail(404, "There is no base: the next orb makes it.")
	} else if m.ID == "" || m.ID != baseID() {
		return errForeignBase
	}
	if err := r.deleteMachine(base, baseID()); err != nil {
		return err
	}
	if err := os.Remove(statePath("base")); err != nil && !os.IsNotExist(err) {
		return err
	}
	record(base, time.Now().Format(time.DateTime)+" deleted")
	return nil
}

// errForeignBase is for a machine with the name of the base that orbs has no record of making.
var errForeignBase = fail(409, "There is a machine %s that orbs didn't make, so it is neither used nor deleted. Rename or delete it yourself.", base)

// baseID is the ID of the machine that was made as the base, or "".
func baseID() string {
	id, _ := os.ReadFile(statePath("base-id"))
	return string(id)
}

// keepBaseID records the base that was just made, also when that failed halfway: there was
// none before, so what is there now is ours.
func (r *Runtime) keepBaseID() error {
	driver.Forget(r.driver)
	m, exists, err := r.find(base)
	if err != nil || !exists {
		return err
	}
	return writeState("base-id", []byte(m.ID))
}
