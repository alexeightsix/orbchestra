package runtime

import (
	"archive/tar"
	"bytes"
	"io"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alexeightsix/orbs/driver"
)

func TestLimits(t *testing.T) {
	cores := func(used ...float64) (got []float64) {
		m := map[string]use{}
		for i, c := range used {
			m[string(rune('a'+i))] = use{c, 500}
		}
		out := limits(m, 4, 8192, true, false)
		for i := range used {
			got = append(got, out[string(rune('a'+i))].cores)
		}
		return got
	}
	for _, c := range []struct{ used, want []float64 }{
		{[]float64{0}, []float64{4}},
		{[]float64{4, 0}, []float64{4, 2}}, // the others finished: it gets everything
		{[]float64{4, 4}, []float64{2, 2}}, // another one starts
		{[]float64{2, 2}, []float64{2, 2}}, // and it stays that way
		{[]float64{1, 1, 1, 1, 1}, []float64{1, 1, 1, 1, 1}},
	} {
		if got := cores(c.used...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("using %v: got %v, want %v", c.used, got, c.want)
		}
	}
}

// fake has machines and does nothing else.
type fake struct {
	driver.Driver
	machines []driver.Machine
	limited  []string
	prompted chan string
	size     []string // cores, KiB in a page, pages
}

func (f *fake) Name() string                        { return "fake" }
func (f *fake) Up() bool                            { return true }
func (f *fake) RenamesRunning() bool                { return true }
func (f *fake) Machines() ([]driver.Machine, error) { return f.machines, nil }
func (f *fake) Delete(name string) error {
	f.machines = slices.DeleteFunc(f.machines, func(m driver.Machine) bool { return m.Name == name })
	return nil
}
func (f *fake) Rename(_, new string) error      { f.machines[0].Name = new; return nil }
func (f *fake) WholeCores() bool                { return true }
func (f *fake) Pool(int, int) (int, int, error) { return 4, 8192, nil }
func (f *fake) Limit(name string, _ float64, _ int) error {
	f.limited = append(f.limited, name)
	return nil
}
func (f *fake) Argv(name string, _ driver.As, command ...string) []string {
	if command[len(command)-1] == promptScript {
		f.prompted <- name
	}
	if command[len(command)-1] == usageScript {
		return append([]string{"echo", "100", "0", "2147483648", "0"}, f.size...) // 2 GiB in use
	}
	return append([]string{"echo"}, command...)
}

// Only orbs are limited, but what the others use is taken.
func TestPoolOfOthers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{machines: []driver.Machine{{ID: "1", Name: "orb-a", Running: true}, {ID: "2", Name: "mine", Running: true}}}
	shown, err := (&pool{driver: f}).step()
	if err != nil || !reflect.DeepEqual(f.limited, []string{"orb-a"}) || len(shown.Machines) != 1 {
		t.Fatalf("limited %v, shown %+v, %v", f.limited, shown, err)
	}
	if got, want := shown.Machines["orb-a"].MaxMemory, (8192-spare-2048)/256*256; got != want {
		t.Errorf("it may use %d MiB, want %d", got, want)
	}

	// The settings ask for 4 cores and 8 GiB, but the driver was not restarted yet.
	f.size = []string{"2", "4", "1048576"}
	shown, err = (&pool{driver: f}).step()
	if err != nil || shown.Cores != 2 || shown.Memory != 4096 || shown.Configured != (Size{4, 8192}) || shown.Others.Memory != 2048 || shown.Free.Memory != 0 {
		t.Errorf("shared %+v, %v", shown, err)
	}
	// Lowered: also one orb alone is held to it.
	f.machines, f.size = f.machines[:1], []string{"8", "4", "4194304"}
	if shown, err = (&pool{driver: f}).step(); err != nil || shown.Machines["orb-a"].MaxMemory != (8192-spare)/256*256 {
		t.Errorf("shared %+v, %v", shown, err)
	}
}

// What is left of an orb that couldn't be made goes. Nothing else does.
func TestSweep(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	writeUnfinished("orb-half", true)
	f := &fake{machines: []driver.Machine{{ID: "1", Name: "orb-half", Running: true}, {ID: "2", Name: "orb-a", Running: true}, {ID: "3", Name: "orb-b"}}}
	r := New(f)
	r.jobs["orb-b"] = &job{err: "the update failed"}
	r.jobs["orb-c"] = &job{state: "failed", ended: time.Now()}
	for name := range maps.Clone(r.jobs) {
		r.sweep(name)
	}
	orbs, _ := r.List()
	var got []string
	for _, o := range orbs {
		got = append(got, o.Name+" "+o.State)
	}
	if want := []string{"orb-a running", "orb-b stopped", "orb-c failed"}; !reflect.DeepEqual(got, want) || len(readUnfinished()) > 0 {
		t.Errorf("got %v, want %v; unfinished: %v", got, want, readUnfinished())
	}
	record("orb-a", "up with tskey-auth-abc-DEF, or open https://login.tailscale.com/a/123")
	if text, _ := r.Log("a"); text != "up with (hidden), or open (hidden)\n" {
		t.Errorf("logged %q", text)
	}
}

// One that the list misses, because the driver is off, exists.
func TestCreateWhileOff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	r := New(&off{fake{machines: []driver.Machine{{ID: "1", Name: "orb-a"}}}})
	if _, err := r.Create("a"); err == nil {
		t.Error("orb-a was made again")
	}
}

type off struct{ fake }

func (*off) Up() bool { return false }

func TestAPI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	handler := New(&fake{machines: []driver.Machine{{ID: "1", Name: "orb-a", Running: true}, {ID: "2", Name: "mine"}}}).Handler()
	for _, c := range []struct {
		method, path, body string
		status             int
		want               string
	}{
		{"GET", "/v1/orbs", "", 200, `[{"id":"1","name":"orb-a","state":"running"`},
		{"GET", "/v1/orbs/mine", "", 404, "There is no orb-mine."},
		{"POST", "/v1/orbs", `{"name":"a"}`, 409, "already exists"},
		{"POST", "/v1/orbs", `{"name":"../a"}`, 400, "small letters"},
		{"PATCH", "/v1/orbs/a", `{"name":"B b"}`, 200, `"name":"orb-b-b"`},
		{"POST", "/v1/orbs/b-b/exec", `{"command":["ls"]}`, 200, `{"argv":["echo","ls"]}`},
		{"POST", "/v1/orbs/b-b/exec", `{"command":["-u","root","ls"]}`, 400, "dash"},
		{"DELETE", "/v1/orbs/b-b", "", 200, "null"},
		{"GET", "/v1/orbs", "", 200, "[]"},
		{"GET", "/v1/orbs/b-b/logs", "", 404, "no log"},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(c.method, c.path, strings.NewReader(c.body)))
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s %s: got %d %s, want %d %s", c.method, c.path, w.Code, w.Body, c.status, c.want)
		}
	}
}

func TestSetSetting(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const before = "# mine\nopen = \"a # b\" # why\nauthorized_keys = [\n  \"x\", # one\n]\n\n# places\n[copy]\n\"~/a\" = \"a\"\n"
	path := configPath("config.toml")
	if err := WritePrivate(path, []byte(before)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ key, value, old, new string }{ // new is what old becomes
		{"open", `"c \" # d"`, `"a # b"`, `"c \" # d"`},
		{"tailscale", `"true"`, "]\n\n", "]\ntailscale = true\n\n"},
		{"orbstack.cpu", `4`, "\"a\"\n", "\"a\"\n\n[orbstack]\ncpu = 4\n"},
		{`copy."~/b c"`, `"b"`, "\"~/a\" = \"a\"\n", "\"~/a\" = \"a\"\n\"~/b c\" = \"b\"\n"},
		{"copy.~/a", `null`, "\"~/a\" = \"a\"\n", ""},
		{"orbstack.cpu", `"many"`, "", ""}, // these are refused
		{"orbstack.memory", `8`, "", ""},
		{"flake", `"-x"`, "", ""},
		{"nope", `1`, "", ""},
		{"authorized_keys", `["y"]`, "", ""},
	} {
		if err := WritePrivate(path, []byte(before)); err != nil {
			t.Fatal(err)
		}
		_, err := SetSetting(c.key, []byte(c.value))
		got, _ := os.ReadFile(path)
		if want := strings.Replace(before, c.old, c.new, 1); string(got) != want || (err != nil) != (c.old == "") {
			t.Errorf("%s = %s: %v, got\n%s", c.key, c.value, err, got)
		}
	}
}

// Orbs that run get a new prompt, and a prompt.md that is a link stays one.
func TestPrompt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	real := t.TempDir() + "/prompt.md"
	os.WriteFile(real, []byte("old"), 0o644)
	os.MkdirAll(configPath(""), 0o700)
	if err := os.Symlink(real, configPath("prompt.md")); err != nil {
		t.Fatal(err)
	}
	f := &fake{prompted: make(chan string, 9), machines: []driver.Machine{
		{ID: "1", Name: "orb-a", Running: true}, {ID: "2", Name: "orb-b"}, {ID: "3", Name: "mine", Running: true}}}
	r := New(f)
	for _, c := range []struct{ provider, text string }{{"", strings.Repeat("x", promptSize+1)}, {"../x", "x"}} {
		if _, err := r.SetPrompt(c.provider, c.text); err == nil {
			t.Errorf("took %d bytes for %q", len(c.text), c.provider)
		}
	}
	for _, provider := range []string{"", "codex"} {
		if p, err := r.SetPrompt(provider, "new"); err != nil || p.Text != "new" || p.Default {
			t.Fatal(p, err)
		}
		if got := <-f.prompted; got != "orb-a" {
			t.Errorf("%s got the prompt", got)
		}
	}
	if text, _ := os.ReadFile(real); string(text) != "new" {
		t.Errorf("the file has %q", text)
	}
	if p, err := r.ResetPrompt(""); err != nil || !p.Default || !slices.Contains(p.Providers, Provider{"codex", true}) {
		t.Error(p, err)
	}
	if got := <-f.prompted; got != "orb-a" || len(f.prompted) > 0 {
		t.Errorf("%s got the default", got)
	}
}

func TestModule(t *testing.T) {
	flake, module := t.TempDir(), t.TempDir()
	write := func(path, text string) {
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(flake+"/flake.nix", "{}")
	write(module+"/tools/a.nix", "1")
	for _, bad := range []string{module, module + "/none.nix"} {
		if _, err := pack(flake, "m", bad); err == nil {
			t.Error("took " + bad)
		}
	}
	write(module+"/default.nix", "{ imports = [ ./tools/a.nix ]; }")
	first, err := pack(flake, "m", module)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	in := tar.NewReader(bytes.NewReader(first.data))
	for header, err := in.Next(); err == nil; header, err = in.Next() {
		text, _ := io.ReadAll(in)
		got[header.Name] = string(text)
	}
	want := map[string]string{"flake.nix": wrapper, "machine": "m", "flake/flake.nix": "{}",
		"module/default.nix": "{ imports = [ ./tools/a.nix ]; }", "module/tools/a.nix": "1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sent %q", got)
	}
	write(module+"/.git/index", "x")
	os.Chtimes(module+"/default.nix", time.Now(), time.Now().Add(time.Hour))
	if same, _ := pack(flake, "m", module); same.id != first.id {
		t.Error("the same content is another build")
	}
	write(module+"/tools/a.nix", "2")
	if other, _ := pack(flake, "m", module); other.id == first.id {
		t.Error("other content is the same build")
	}
}
