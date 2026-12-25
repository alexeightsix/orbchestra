package runtime

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// safeBuffer is read while a stream writes to it.
type safeBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

// waitFor returns when the buffer has the text, or says that it never came.
func waitFor(t *testing.T, b *safeBuffer, text string) {
	t.Helper()
	for range 100 {
		if strings.Contains(b.String(), text) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%q never came, only %q", text, b.String())
}

func TestTextLogStream(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old, now := time.Now().Add(-3*time.Hour).Format(time.DateTime), time.Now().Format(time.DateTime)
	os.MkdirAll(filepath.Dir(logPath("orb-a")), 0o700)
	text := "== " + old + " creating\nbuilding\n" + now + " noted\nswitching\n"
	os.WriteFile(logPath("orb-a"), []byte(text), 0o600)
	log := orbLogFiles("orb-a")
	read := func(f textFilter) string {
		stream, err := log.stream(f)
		var out safeBuffer
		if err == nil {
			err = stream.write(context.Background(), &out, func() {})
		}
		if err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := read(textFilter{}); got != text {
		t.Errorf("all of it: %q", got)
	}
	// What has no time belongs to the line before it.
	if got := read(textFilter{since: time.Now().Add(-time.Hour)}); got != now+" noted\nswitching\n" {
		t.Errorf("since: %q", got)
	}
	if got := read(textFilter{limit: 1}); got != "switching\n" {
		t.Errorf("limit: %q", got)
	}
	if _, err := orbLogFiles("orb-none").stream(textFilter{}); err == nil {
		t.Error("a log that isn't there")
	}

	// Following goes on with what is added, and ends when the client goes.
	ctx, stop := context.WithCancel(context.Background())
	var out safeBuffer
	done := make(chan error)
	stream, _ := log.stream(textFilter{limit: 1, follow: true})
	go func() { done <- stream.write(ctx, &out, func() {}) }()
	waitFor(t, &out, "switching\n")
	record("orb-a", "added")
	waitFor(t, &out, "added\n")
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestAPILogFollow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	r := New(&fake{})
	r.did(LogLine{Operation: "before"}, nil)
	ctx, stop := context.WithCancel(context.Background())
	var out safeBuffer
	done := make(chan error)
	go func() {
		done <- r.followAPILog(logFilter{limit: 100, failed: true}).write(ctx, &out, func() {})
	}()
	waitFor(t, &out, "")
	r.did(LogLine{Operation: "worked"}, nil)
	r.did(LogLine{Operation: "broke"}, os.ErrClosed)
	r.flushLog()
	waitFor(t, &out, `"operation":"broke"`)
	stop()
	<-done
	if strings.Contains(out.String(), "worked") || strings.Contains(out.String(), "before") {
		t.Errorf("only what failed was asked for: %s", out.String())
	}
}

func TestRestartKeepsWhatIsTheOrbs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{machines: []driver.Machine{{ID: "1", Name: "orb-a", Running: true}}, prompted: make(chan string, 10)}
	r := New(f)
	if _, err := r.SetPriority("a", "high", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SetGC("a", "2h"); err != nil {
		t.Fatal(err)
	}
	o, err := r.Restart("a")
	if err != nil || o.State != "running" || o.Priority != "high" || o.GCAt == nil {
		t.Errorf("after a restart: %+v, %v", o, err)
	}
	f.run("orb-a", false)
	if o, err := r.Restart("a"); err != nil || o.State != "running" {
		t.Errorf("a stopped orb is started: %+v, %v", o, err)
	}
}

func TestFilterAndPrune(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{machines: []driver.Machine{{ID: "1", Name: "orb-a", Running: true}, {ID: "2", Name: "orb-b"}, {ID: "3", Name: "orb-c"}}}
	r := New(f)
	found, err := r.Filtered([]string{"state=stopped", "name=-c"})
	if err != nil || len(found) != 1 || found[0].Name != "orb-c" {
		t.Errorf("filtered: %v, %v", found, err)
	}
	if _, err := r.Filtered([]string{"colour=red"}); err == nil {
		t.Error("a filter that doesn't exist")
	}
	if p, err := r.Prune(nil, true); err != nil || len(p.Orbs) != 2 || len(f.machines) != 3 {
		t.Errorf("a dry run deletes nothing: %v, %v", p, err)
	}
	if p, err := r.Prune([]string{"name=-b"}, false); err != nil || len(p.Orbs) != 1 || len(f.machines) != 2 {
		t.Errorf("pruned: %v, %v", p, err)
	}
	if err := r.Destroy("a", false); err == nil || !strings.Contains(err.Error(), "orbs rm -f orb-a") {
		t.Errorf("a running orb needs force: %v", err)
	}
}

func TestSSHTarget(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{machines: []driver.Machine{{ID: "1", Name: "orb-a", Running: true}}, address: "192.168.64.7"}
	target, err := New(f).SSH("a")
	if err != nil || target.Address != "192.168.64.7" || target.User != "orb" || target.HostKey != "ssh-ed25519 AAAAKEY" {
		t.Errorf("%+v, %v", target, err)
	}
	block, _ := SSHConfig()
	if !strings.Contains(block, "User orb") {
		t.Errorf("config: %s", block)
	}
}
