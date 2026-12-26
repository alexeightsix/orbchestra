package runtime

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

func TestLimits(t *testing.T) {
	cores := func(used ...float64) (got []float64) {
		m := map[string]use{}
		for i, c := range used {
			m[string(rune('a'+i))] = use{cores: c, mib: 500}
		}
		out := limits(m, nil, 4, 8192, true, false)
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
	attached string // yes or no
	address  string
	size     []string // cores, KiB in a page, pages
	cloning  func(name string) error
	shared   map[string][]driver.Folder
	refuse   bool // to start with shared folders
	disk     int  // MiB in use, of 102400
}

func (f *fake) Disk() (int, int, error) { return f.disk, 102400, nil }

func TestDisk(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	told := 0
	old := notify
	notify = func(string, string) bool { told++; return true }
	defer func() { notify = old }()
	f, was := &fake{}, false
	for _, c := range []struct {
		used, limit        int // the setting
		warns, full, tells bool
	}{
		{70000, 0, false, false, false}, // the limit is 92160 by itself
		{74000, 0, true, false, false},
		{92160, 0, true, true, true},
		{92000, 0, true, false, false},
		{92160, 0, true, true, false}, // there was no real room meanwhile
		{50000, 0, false, false, false},
		{92160, 0, true, true, true},
		{50000, 40960, true, true, false},
		{92160, 999999, true, true, false}, // more than there is
	} {
		f.disk = c.used
		disk, err := diskNow(driver.Cache(f), c.limit)
		before := told
		was = tellFull(was, disk)
		if err != nil || (disk.Warning != "") != c.warns || disk.Full != c.full || (told > before) != c.tells {
			t.Errorf("%+v: got %+v, told %v, %v", c, disk, told > before, err)
		}
	}
	f.disk = 95000
	f.machines = []driver.Machine{{ID: "1", Name: "orb-late"}, {ID: "2", Name: "orb-soon"}, {ID: "3", Name: "other"}}
	if disk, err := diskNow(driver.Cache(struct{ driver.Driver }{f}), 0); err != nil || disk != (Disk{}) {
		t.Errorf("a driver that can't tell: %+v, %v", disk, err)
	}
	r := New(driver.Cache(f))
	r.marks = map[string]time.Time{"1": time.Now().Add(9 * time.Hour), "2": time.Now().Add(time.Hour), "3": time.Now()}
	for _, o := range []NewOrb{{Name: "x"}, {}} {
		_, err := r.Make(o, nil)
		var known Error
		if !errors.As(err, &known) || known.Status != 507 || !strings.Contains(err.Error(), "orb-soon") {
			t.Errorf("a new orb on a full disk: %v", err)
		}
	}
}

func TestTelemetryFor(t *testing.T) {
	if got := telemetryFor(Telemetry{Prompts: true}, "orb-x"); got != "" {
		t.Errorf("without an endpoint: %s", got)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(telemetryFor(Telemetry{Endpoint: "http://server:4318/"}, "orb-x")), &got); err != nil ||
		got["endpoint"] != "http://server:4318" || got["prompts"] != false || got["orb"] != "orb-x" || got["host"] == "" {
		t.Errorf("got %v, %v", got, err)
	}
}

func (f *fake) run(name string, running bool) error {
	for i := range f.machines {
		if f.machines[i].Name == name {
			f.machines[i].Running = running
		}
	}
	return nil
}

func (f *fake) Name() string                        { return "fake" }
func (f *fake) Up() bool                            { return true }
func (f *fake) RenamesRunning() bool                { return true }
func (f *fake) Machines() ([]driver.Machine, error) { return f.machines, nil }
func (f *fake) Delete(name string) error {
	f.machines = slices.DeleteFunc(f.machines, func(m driver.Machine) bool { return m.Name == name })
	return nil
}
func (f *fake) Start(name string) error {
	if f.refuse && len(f.shared[name]) > 0 {
		return errors.New("no idmap")
	}
	return f.run(name, true)
}
func (f *fake) Share(name string, folders []driver.Folder) error {
	if f.shared == nil {
		f.shared = map[string][]driver.Folder{}
	}
	f.shared[name] = folders
	return nil
}
func (f *fake) Stop(name string) error          { return f.run(name, false) }
func (f *fake) Clone(_, name string) error      { return f.cloning(name) }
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
	if command[0] == "cat" && command[1] == "/etc/ssh/ssh_host_ed25519_key.pub" {
		return []string{"echo", "ssh-ed25519 AAAAKEY root@orb"}
	}
	if command[0] == "ip" {
		return []string{"echo", "2: eth0    inet " + f.address + "/24 brd"}
	}
	if strings.HasPrefix(command[len(command)-1], "found=$(find /dev/pts") {
		return []string{"echo", f.attached}
	}
	if command[len(command)-1] == usageScript {
		return append([]string{"echo", "3", "100", "0", "2147483648", "0"}, f.size...) // 2 threads beside grep, 2 GiB in use
	}
	return append([]string{"echo"}, command...)
}

// Only orbs are limited, but what the others use is taken.
func TestPoolOfOthers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{machines: []driver.Machine{{ID: "1", Name: "orb-a", Running: true}, {ID: "2", Name: "mine", Running: true}}}
	normal := func(string) priority { return priority{Level: "normal"} }
	shown, err := (&pool{driver: f, priority: normal}).step()
	if err != nil || !reflect.DeepEqual(f.limited, []string{"orb-a"}) || len(shown.Machines) != 1 {
		t.Fatalf("limited %v, shown %+v, %v", f.limited, shown, err)
	}
	if got, want := shown.Machines["orb-a"].MaxMemory, (8192-spare-2048)/256*256; got != want {
		t.Errorf("it may use %d MiB, want %d", got, want)
	}
	if got := shown.Machines["orb-a"].Load; got != 2 {
		t.Errorf("its load is %v, want 2", got)
	}

	// The settings ask for 4 cores and 8 GiB, but the driver was not restarted yet.
	f.size = []string{"2", "4", "1048576"}
	shown, err = (&pool{driver: f, priority: normal}).step()
	if err != nil || shown.Cores != 2 || shown.Memory != 4096 || shown.Configured != (Size{4, 8192}) || shown.Others.Memory != 2048 || shown.Free.Memory != 0 {
		t.Errorf("shared %+v, %v", shown, err)
	}
	// Lowered: also one orb alone is held to it.
	f.machines, f.size = f.machines[:1], []string{"8", "4", "4194304"}
	if shown, err = (&pool{driver: f, priority: normal}).step(); err != nil || shown.Machines["orb-a"].MaxMemory != (8192-spare)/256*256 {
		t.Errorf("shared %+v, %v", shown, err)
	}
}

// What is left of an orb that couldn't be made goes. Nothing else does.
func TestSweep(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	writeUnfinished("orb-half", "1")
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

// Only a machine with the recorded name and ID is deleted, in each place that deletes.
func TestDeleteOnlyOurs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{machines: []driver.Machine{{ID: "9", Name: "orb-half"}, {ID: "", Name: "orb-blank"}, {ID: "2", Name: "orb-a"}}}
	r := New(f)
	left := func() string {
		var names []string
		for _, m := range f.machines {
			names = append(names, m.Name)
		}
		return strings.Join(names, " ")
	}
	// Failed create: the name belongs to another machine now.
	writeUnfinished("orb-half", "1")
	if err := r.removeRest("orb-half"); err != nil || left() != "orb-half orb-blank orb-a" || len(readUnfinished()) > 0 {
		t.Errorf("left %s, unfinished %v, %v", left(), readUnfinished(), err)
	}
	// The same ID goes.
	writeUnfinished("orb-half", "9")
	if err := r.removeRest("orb-half"); err != nil || left() != "orb-blank orb-a" {
		t.Errorf("left %s, %v", left(), err)
	}
	// Destroy, and so gc: a machine without an ID is not deleted, and the log says so.
	if err := r.Destroy("blank", true); err == nil || left() != "orb-blank orb-a" {
		t.Errorf("a machine without ID: %v, left %s", err, left())
	}
	if err := r.Destroy("a", true); err != nil || left() != "orb-blank" {
		t.Errorf("left %s, %v", left(), err)
	}
}

// A clone that fails because the name is taken deletes and records nothing.
func TestCloneNameTaken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{}
	r := New(f)
	for _, c := range []struct {
		made      driver.Machine
		err       error
		recorded  string
		wantError bool
	}{
		{driver.Machine{ID: "7", Name: "orb-a"}, errors.New("exists"), "", true}, // someone else's
		{driver.Machine{ID: "", Name: "orb-a"}, nil, "", true},                   // no ID to record
		{driver.Machine{ID: "5", Name: "orb-a"}, nil, "5", false},
	} {
		f.machines = nil
		f.cloning = func(name string) error { f.machines = []driver.Machine{c.made}; return c.err }
		err := r.cloneBase("orb-a")
		if (err != nil) != c.wantError || readUnfinished()["orb-a"] != c.recorded {
			t.Errorf("%+v: %v, recorded %v", c.made, err, readUnfinished())
		}
		r.unfinished("orb-a", "")
		if r.removeRest("orb-a"); len(f.machines) != 1 && c.recorded == "" {
			t.Errorf("%+v: deleted", c.made)
		}
	}
	f.cloning = func(string) error { return nil }
	f.machines = []driver.Machine{{ID: "1", Name: "orb-a"}}
	if err := r.cloneBase("orb-a"); err == nil || len(readUnfinished()) > 0 {
		t.Errorf("made over an existing one: %v", err)
	}
}

// The lock of an orb is gone with its last user.
func TestHoldFrees(t *testing.T) {
	r := New(&fake{})
	release := r.hold("orb-a", "orb-b")
	release()
	if len(r.held) != 0 {
		t.Errorf("%d locks kept", len(r.held))
	}
}

// One that the list misses, because the driver is off, exists.
func TestCreateWhileOff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	r := New(&off{fake{machines: []driver.Machine{{ID: "1", Name: "orb-a"}}}})
	if _, err := r.Make(NewOrb{Name: "a"}, nil); err == nil {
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
		{"POST", "/v1/orbs/b-b/exec", `{"command":["ls"]}`, 200, `"argv":["echo","ls"]}`},
		{"POST", "/v1/orbs/b-b/exec", `{"command":["-u","root","ls"]}`, 400, "dash"},
		{"DELETE", "/v1/orbs/b-b", "", 409, "orbs rm -f orb-b-b"}, // it runs
		{"DELETE", "/v1/orbs/b-b?force=true", "", 200, "null"},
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
		{"telemetry.endpoint", `"http://a.b:1/x"`, "\"a\"\n", "\"a\"\n\n[telemetry]\nendpoint = \"http://a.b:1/x\"\n"},
		{"telemetry.endpoint", `"server:4318"`, "", ""},
		{"telemetry.endpoint", `"http://a'b"`, "", ""}, // it goes into a shell and a TOML file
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
	sent := reader(first.archive)
	defer sent.Close()
	in := tar.NewReader(sent)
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

// Orbs that all want everything settle on parts by weight, which fit in the pool.
func TestWeights(t *testing.T) {
	for _, c := range []struct {
		cores   int
		weights []float64
		busy    []bool
		want    []float64
	}{
		{4, []float64{4, 2}, []bool{true, true}, []float64{3, 1}},
		{4, []float64{1, 2}, []bool{true, true}, []float64{1, 3}},
		{10, []float64{4, 2, 1}, []bool{true, true, true}, []float64{6, 3, 1}},
		{12, []float64{4, 2, 2}, []bool{true, true, true}, []float64{6, 3, 3}},
		{12, []float64{4, 2}, []bool{false, true}, []float64{8, 12}}, // idle: its part waits for it
		{12, []float64{4, 2}, []bool{true, false}, []float64{12, 4}},
		{4, []float64{1}, []bool{true}, []float64{4}},
	} {
		// Each begins with the same, as the kernel shares.
		used, weight := map[string]use{}, map[string]float64{}
		names := []string{"a", "b", "c"}[:len(c.weights)]
		for i, name := range names {
			weight[name] = c.weights[i]
			used[name] = use{cores: 0, mib: 1000}
			if c.busy[i] {
				used[name] = use{cores: float64(c.cores) / float64(len(names)), mib: 1000}
			}
		}
		var out map[string]limit
		for range 10 {
			out = limits(used, weight, c.cores, 8192, true, false)
			all := 0.0
			for i, name := range names {
				if c.busy[i] {
					all += out[name].cores
				}
			}
			for i, name := range names {
				if c.busy[i] {
					used[name] = use{cores: out[name].cores * min(1, float64(c.cores)/all), mib: 1000}
				}
			}
		}
		sum := 0.0
		for i, name := range names {
			if out[name].cores != c.want[i] {
				t.Errorf("%v of %d: %s has %v, want %v", c.weights, c.cores, name, out[name].cores, c.want[i])
			}
			if c.busy[i] {
				sum += out[name].cores
			}
			if m := out[name].mib; m != 0 && (m < 1000+spare/2 || m > 8192) {
				t.Errorf("%v: %s has %d MiB", c.weights, name, m)
			}
		}
		if sum > float64(c.cores) {
			t.Errorf("%v: %v cores of %d", c.weights, sum, c.cores)
		}
	}
	out := limits(map[string]use{"a": {mib: 1000}, "b": {mib: 1000}}, map[string]float64{"a": 4}, 4, 8192, true, false)
	if out["a"].mib <= out["b"].mib {
		t.Errorf("memory: %v", out)
	}
}

func TestPriorityEnds(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, bad := range [][2]string{{"top", ""}, {"high", "0s"}, {"high", "-1m"}, {"high", "soon"}, {"normal", "1h"}, {"", "1h"}} {
		if _, err := newPriority(bad[0], bad[1]); err == nil {
			t.Errorf("took %q for %q", bad[0], bad[1])
		}
	}
	p, err := newPriority("high", "30m")
	if err != nil {
		t.Fatal(err)
	}
	if err := New(&fake{}).keepPriority("1", p); err != nil {
		t.Fatal(err)
	}
	kept, now := New(&fake{}).priorities["1"], time.Now() // as after a restart of the daemon
	if got := kept.at(now.Add(29 * time.Minute)); got.Level != "high" {
		t.Errorf("before its end: %+v", got)
	}
	if got := kept.at(now.Add(31 * time.Minute)); got.Level != "normal" || got.left(now) != 0 {
		t.Errorf("after its end: %+v", got)
	}
}

func TestNames(t *testing.T) {
	for _, a := range adjectives {
		for _, n := range nouns {
			if name := a + "-" + n; !valid.MatchString(prefix+name) || len(name) > 16 {
				t.Errorf("%s is no good", name)
			}
		}
	}
	day := time.Date(2026, 3, 9, 0, 0, 0, 0, time.Local)
	own := Names{Adjectives: []string{"red"}, Nouns: []string{"fox", "owl"}}
	for _, c := range []struct{ pattern, taken, want string }{
		{"{adjective}-{noun}", "orb-red-fox", "orb-red-owl"},
		{"orb-{noun}", "orb-owl", "orb-fox"}, // not orb-orb-
		{"agent-{number}", "orb-agent-1 orb-agent-2 orb-agent-4", "orb-agent-3"},
		{"{date}-{number}", "", "orb-0309-1"},
		{"{noun}", "orb-fox orb-owl", ""},
		{"fix", "", ""},
		{"{date}", "", ""},
		{"{animal}-{noun}", "", ""},
		{"-{noun}", "", ""},
		{"{noun", "", ""},
		{strings.Repeat("x", 40) + "-{noun}", "", ""},
	} {
		own.Pattern = c.pattern
		got, err := own.pick(func(name string) bool { return slices.Contains(strings.Fields(c.taken), name) }, day)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%s: got %q, %v, want %q", c.pattern, got, err, c.want)
		}
	}
	own = Names{Pattern: "{noun}", Nouns: []string{"fox", "Bad word"}}
	if err := own.check(); err == nil || !strings.Contains(err.Error(), "Bad word") {
		t.Errorf("a bad word: %v", err)
	}
}

// Only what is marked goes, at its time, and not under someone's hands.
func TestCollect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var told []string
	old := notify
	notify = func(_, text string) bool { told = append(told, text); return true }
	defer func() { notify = old }()
	f := &fake{attached: "yes", machines: []driver.Machine{{ID: "1", Name: "orb-a", Running: true}, {ID: "2", Name: "orb-b"}, {ID: "3", Name: "orb-c"}}}
	r := New(f)
	look := func(want string, now, last time.Time) {
		t.Helper()
		if err := r.collect(now, last); err != nil {
			t.Fatal(err)
		}
		var left []string
		for _, m := range f.machines {
			left = append(left, m.Name)
		}
		if got := strings.Join(left, " "); got != want {
			t.Errorf("left %q, want %q", got, want)
		}
	}
	for _, name := range []string{"a", "b"} {
		if _, err := r.SetGC(name, ""); err != nil {
			t.Fatal(err)
		}
	}
	r.CancelGC("b")
	r.Rename("a", "new")
	now := time.Now()
	look("orb-new orb-b orb-c", now.Add(59*time.Minute), now.Add(59*time.Minute))
	due := now.Add(61 * time.Minute)
	look("orb-new orb-b orb-c", due, due) // someone works in it
	f.attached = "no"
	r = New(f)
	look("orb-new orb-b orb-c", due, time.Time{}) // the daemon was off
	look("orb-new orb-b orb-c", due.Add(4*time.Minute), due.Add(4*time.Minute))
	look("orb-b orb-c", due.Add(6*time.Minute), due.Add(6*time.Minute))
	// A mark, a moved mark and a deletion are logged, but never sent to the host as a notice.
	if len(told) > 0 || len(r.marks) > 0 {
		t.Errorf("told %q, marks %v", told, r.marks)
	}
}

func TestAPILog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := notify
	notify = func(_, _ string) bool { return false }
	defer func() { notify = old }()
	f := &fake{address: "10.0.0.7", machines: []driver.Machine{{ID: "1", Name: "orb-a", Running: true}}}
	r := New(f)
	send := func(method, path, body string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Orbs-From", "10.0.0.7")
		r.Handler().ServeHTTP(httptest.NewRecorder(), req)
	}
	send("GET", "/v1/orbs", "")
	send("POST", "/v1/orbs/a/exec", `{"command": ["env", "GITHUB_TOKEN=hush1 hush2", "curl", "--token", "hush3", "-H", "Authorization: Bearer hush4", "x"]}`)
	send("PUT", "/v1/key", `{"tailscale_key": "tskey-auth-hush5"}`)
	send("PUT", "/v1/prompt", `{"text": "hush6"}`)
	send("PATCH", "/v1/config", `{"key": "open", "value": "PASSWORD=hush7 claude"}`)
	id := r.background("orb-a", "updating", priority{}, func(string, *job) error { return nil })
	// Also until the job is over: it still uses notify.
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if state, _ := r.state("orb-a"); len(r.calls.lines) >= 6 && state == "" {
			break
		}
	}
	lines, err := r.APILog(logFilter{limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var operations []string
	for _, l := range lines {
		operations = append(operations, l.Operation)
		if l.By.Client != "daemon" && l.By.From != "orb-a" {
			t.Errorf("%s is from %q", l.Operation, l.By.From)
		}
	}
	if want := []string{"runInOrb", "saveTailscaleKey", "setPrompt", "changeSetting", "updateEnded"}; !reflect.DeepEqual(operations, want) {
		t.Errorf("logged %v, want %v", operations, want)
	} else if lines[4].Job != id || lines[3].New != "PASSWORD="+masked+" claude" {
		t.Errorf("logged %+v", lines[3:])
	}
	text, _ := os.ReadFile(statePath(callsFile))
	if strings.Contains(string(text), "hush") {
		t.Errorf("a secret in %s", text)
	}
	if info, err := os.Stat(statePath(callsFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", info, err)
	}
	if lines, _ = r.APILog(logFilter{limit: 1, all: true}); len(lines) != 1 {
		t.Errorf("%d lines", len(lines))
	}
	for text, want := range map[string]string{
		"make test && git push":                "make test && git push",
		`sh -c "TOKEN='a b' x"`:                `sh -c "TOKEN=(hidden) x"`,
		"curl https://me:pw@host/x?api_key=ab": "curl https://(hidden)@host/x?api_key=(hidden)",
		`curl -d '{"password": "p q"}'`:        `curl -d '{"password": (hidden)}'`,
		"x --db-password=abc --verbose":        "x --db-password=(hidden) --verbose",
		"echo ghp_abcdefghijklmnopqrstuvwxyz":  "echo (hidden)",
	} {
		if got := mask(text); got != want {
			t.Errorf("mask(%s) = %s, want %s", text, got, want)
		}
	}
}

// Files of the API log don't grow, and there are no more than wanted.
func TestRotate(t *testing.T) {
	path := t.TempDir() + "/log"
	for i := range 6 {
		os.WriteFile(path, []byte{byte('0' + i)}, 0o600)
		if err := rotate(path, 3); err != nil {
			t.Fatal(err)
		}
	}
	one, _ := os.ReadFile(path + ".1")
	two, _ := os.ReadFile(path + ".2")
	if _, err := os.Stat(path + ".3"); string(one) != "5" || string(two) != "4" || err == nil {
		t.Errorf("kept %s, %s, %v", one, two, err)
	}
}

func TestMachineNameOnlyForLoopback(t *testing.T) {
	for address, want := range map[string]string{"127.0.0.1": "orb-a", "::1": "orb-a", "10.0.0.7": ""} {
		req := httptest.NewRequest("GET", "/v1/orbs", nil)
		req.Header.Set("Orbs-From", address)
		req.Header.Set("Orbs-Machine", "orb-a")
		if got := whoCalls(req).From; got != want {
			t.Errorf("from %s: %q, want %q", address, got, want)
		}
	}
	req := httptest.NewRequest("GET", "/v1/orbs", nil)
	req.Header.Set("Orbs-From", "127.0.0.1")
	req.Header.Set("Orbs-Machine", "not a name")
	if got := whoCalls(req).From; got != "" {
		t.Errorf("a bad name was taken: %q", got)
	}
}

// docs/openapi.json is what the site serves and what people make their clients from.
func TestSpecIsUpToDate(t *testing.T) {
	want, err := SchemaText()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../docs/openapi.json")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("docs/openapi.json is behind the routes: run `go generate ./...`")
	}
}

func TestEachLineBackwards(t *testing.T) {
	var lines []string
	for i := range 3000 { // longer than a block, and with lines that cross its edges
		lines = append(lines, strings.Repeat("x", i%97)+strconv.Itoa(i))
	}
	path := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var got []string
	eachLineBackwards(file, func(line []byte) bool {
		got = append(got, strings.TrimSpace(string(line)))
		return true
	})
	slices.Reverse(got)
	if !slices.Equal(got, lines) {
		t.Errorf("read %d lines, want %d, and the same", len(got), len(lines))
	}
}

// The base is deleted by its ID too: its name alone may be someone else's machine.
func TestDeleteBaseOnlyOurs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{machines: []driver.Machine{{ID: "theirs", Name: base}}}
	r := New(f)
	if err := r.DeleteBase(); !errors.Is(err, errForeignBase) || len(f.machines) != 1 {
		t.Fatalf("a base without a record: %v, %d machines left", err, len(f.machines))
	}
	writeState("base-id", []byte("theirs"))
	if err := r.DeleteBase(); err != nil || len(f.machines) != 0 {
		t.Fatalf("our base: %v, %d machines left", err, len(f.machines))
	}
}

// The folders in share are checked, and those of the driver come after the others.
func TestFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.Mkdir(home+"/src", 0o700)
	c := defaults()
	c.User = "me"
	c.Share = []string{"~/src", "/", "/gone", "rel", "/a,b", home + ":~/host", home + "/src:/mnt/x/../src"}
	c.Incus.Share = []string{home + ":/mnt/src", home + ":/data"}
	c.Orbstack.Share = []string{"/orbstack-only"}
	found, skipped := folders(c, "incus")
	want := []driver.Folder{{Source: home + "/src", Target: home + "/src"}, {Source: home, Target: "/home/me/host"},
		{Source: home + "/src", Target: "/mnt/src"}, {Source: home, Target: "/data"}}
	if !reflect.DeepEqual(found, want) {
		t.Errorf("shared %v, want %v", found, want)
	}
	for i, s := range []string{`"/"`, "/gone isn't there", `"rel"`, `"/a,b"`, "in the orb at /mnt/src"} {
		if i >= len(skipped) || !strings.Contains(skipped[i], s) {
			t.Errorf("skipped %q, want %q at %d", skipped, s, i)
			break
		}
	}
}

// An orb starts with what is shared now, and without it if it won't start with it.
func TestStartShared(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.Mkdir(home+"/src", 0o700)
	if err := WritePrivate(configPath("config.toml"), []byte(`share = ["~/src:/mnt/src", "/gone"]`)); err != nil {
		t.Fatal(err)
	}
	f := &fake{prompted: make(chan string, 9), machines: []driver.Machine{{ID: "1", Name: "orb-a"}, {ID: "2", Name: "orb-b"}}}
	r := New(f)
	if o, err := r.Start("a"); err != nil || o.State != "running" {
		t.Fatal(o, err)
	}
	if want := []driver.Folder{{Source: home + "/src", Target: "/mnt/src"}}; !reflect.DeepEqual(f.shared["orb-a"], want) {
		t.Errorf("shared %v, want %v", f.shared["orb-a"], want)
	}
	if log, _ := r.Log("a"); !strings.Contains(log, "/gone isn't there") {
		t.Errorf("the log has %q", log)
	}
	f.refuse = true
	if o, err := r.Start("b"); err != nil || o.State != "running" || len(f.shared["orb-b"]) != 0 {
		t.Fatal(o, err, f.shared["orb-b"])
	}
	if log, _ := r.Log("b"); !strings.Contains(log, "starts without them. no idmap") {
		t.Errorf("the log has %q", log)
	}
}

func TestConfirmGC(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	r := New(&fake{})
	if got := r.confirmGC("orb-x"); got != "" {
		t.Errorf("without the setting nobody is asked, but: %q", got)
	}
	write := func(command string) {
		os.MkdirAll(home+"/.config/orbs", 0o700)
		os.WriteFile(home+"/.config/orbs/config.toml", []byte("gc_confirm = '"+command+"'\n"), 0o600)
	}
	write(`test "$ORB" = orb-x`) // exit 0: it may go
	if got := r.confirmGC("orb-x"); got != "" {
		t.Errorf("a yes should delete, but: %q", got)
	}
	if got := r.confirmGC("orb-y"); got == "" {
		t.Error("a no should keep the orb")
	}
	write(`exit 3`)
	if got := r.confirmGC("orb-x"); got == "" {
		t.Error("a failed command should keep the orb")
	}
}
