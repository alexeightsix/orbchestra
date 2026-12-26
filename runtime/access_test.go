package runtime

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/alexeightsix/orbchestra/driver"
)

// ssher notes the scripts for SSH that it gets.
type ssher struct {
	fake
	got []string
}

func (f *ssher) Argv(name string, as driver.As, command ...string) []string {
	kind := "open"
	if strings.Contains(command[2], "DROP") {
		kind = "close " + strings.Join(command[4:], " ")
	}
	f.got = append(f.got, name+" "+kind)
	return []string{"true"}
}

func TestSSHBetweenOrbs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &ssher{fake: fake{machines: []driver.Machine{
		{ID: "1", Name: "orb-a", Running: true}, {ID: "2", Name: "orb-off"}, {ID: "3", Name: "mine", Running: true}}}}
	r, done, failed := New(f), map[string]limited{}, map[string]string{}
	set := func(key, value string) {
		t.Helper()
		if _, err := SetSetting(key, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	look := func() []string { f.got = nil; r.limitAll(done, failed); return f.got }

	// Off if nothing is set, in the orbs that run and in no other machine.
	if got := look(); len(got) != 1 || !strings.HasPrefix(got[0], "orb-a close") {
		t.Fatalf("by default: %q", got)
	}
	if got := look(); len(got) != 0 {
		t.Errorf("again, with nothing new: %q", got)
	}
	set("ssh_from", `["203.0.113.7"]`)
	if got := look(); len(got) != 1 || !slices.Contains(strings.Fields(got[0]), "203.0.113.7") {
		t.Errorf("with ssh_from: %q", got)
	}
	set("ssh_between_orbs", "true")
	if got := look(); !slices.Equal(got, []string{"orb-a open"}) {
		t.Errorf("on: %q", got)
	}
	set("ssh_between_orbs", "null")
	if got := look(); len(got) != 1 || !strings.HasPrefix(got[0], "orb-a close") {
		t.Errorf("off again: %q", got)
	}
}

// Except makes a new one: two orbs don't get each other's addresses.
func TestSSHExcept(t *testing.T) {
	f := &ssher{}
	one, two := netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("::ffff:203.0.113.2")
	base := driver.SSH(f, "orb-a").Except(one)
	base.Except(two).Disable()
	base.Disable()
	if want := []string{"orb-a close 203.0.113.1 203.0.113.2", "orb-a close 203.0.113.1"}; !slices.Equal(f.got, want) {
		t.Errorf("got %q", f.got)
	}
}
