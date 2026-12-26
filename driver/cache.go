package driver

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// answerFor is how long an answer of Up and Machines is used again. A UI asks every second and
// the Rex plugin every two, and each question starts a program: they share one answer.
const answerFor = time.Second

// Cache returns d, except that Up and Machines are asked only once in answerFor, however many ask.
// What the daemon changes through d is seen at once: those calls drop the answers.
func Cache(d Driver) Driver {
	c := &cached{Driver: d}
	if resizer, ok := d.(Resizer); ok {
		return cachedResizer{c, resizer}
	}
	return c
}

type cachedResizer struct {
	*cached
	Resizer
}

type cached struct {
	Driver
	mu      sync.Mutex // held while asking, so that those who come meanwhile get the answer too
	changes atomic.Int64
	up      answer[bool]
	list    answer[[]Machine]
}

// answer is what was asked last, and when, and how many changes there were by then.
type answer[T any] struct {
	value   T
	at      time.Time
	changes int64
}

// get asks only if the answer is old, or something changed since.
func (a *answer[T]) get(changes *atomic.Int64, ask func() (T, error)) (T, error) {
	before := changes.Load() // not after: a change while asking makes the answer old
	if a.changes == before && time.Since(a.at) < answerFor {
		return a.value, nil
	}
	value, err := ask()
	if err == nil {
		*a = answer[T]{value, time.Now(), before}
	}
	return value, err
}

func (c *cached) Up() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	up, _ := c.up.get(&c.changes, func() (bool, error) { return c.Driver.Up(), nil })
	return up
}

func (c *cached) Machines() ([]Machine, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	machines, err := c.list.get(&c.changes, c.Driver.Machines)
	return slices.Clone(machines), err // callers may change it
}

// Disk is 0 of 0 for a driver that can't tell.
func (c *cached) Disk() (used, total int, err error) {
	if teller, ok := c.Driver.(Disker); ok {
		return teller.Disk()
	}
	return 0, 0, nil
}

// Forget makes the next answers of a cached driver new ones, for what must not go by an old one.
func Forget(d Driver) {
	if c, ok := d.(interface{ changed(error) error }); ok {
		c.changed(nil)
	}
}

// changed is for after a call that may have changed what Up and Machines say.
func (c *cached) changed(err error) error {
	c.changes.Add(1)
	return err
}

func (c *cached) CreateBase(name string) error    { return c.changed(c.Driver.CreateBase(name)) }
func (c *cached) Clone(source, name string) error { return c.changed(c.Driver.Clone(source, name)) }
func (c *cached) Start(name string) error         { return c.changed(c.Driver.Start(name)) }
func (c *cached) Stop(name string) error          { return c.changed(c.Driver.Stop(name)) }
func (c *cached) Delete(name string) error        { return c.changed(c.Driver.Delete(name)) }
func (c *cached) Rename(old, new string) error    { return c.changed(c.Driver.Rename(old, new)) }
