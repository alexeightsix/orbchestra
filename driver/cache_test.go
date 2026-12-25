package driver

import "testing"

type counting struct {
	Driver
	asked int
}

func (c *counting) Machines() ([]Machine, error) {
	c.asked++
	return []Machine{{Name: "orb-a"}}, nil
}
func (c *counting) Stop(string) error { return nil }

func TestCache(t *testing.T) {
	d := &counting{}
	cache := Cache(d)
	expect := func(step string, asked int) {
		t.Helper()
		if cache.Machines(); d.asked != asked {
			t.Errorf("%s: asked %d times, want %d", step, d.asked, asked)
		}
	}
	expect("first", 1)
	expect("right after", 1)
	cache.Stop("orb-a")
	expect("after a change", 2)
	Forget(cache)
	expect("after Forget", 3)
}
