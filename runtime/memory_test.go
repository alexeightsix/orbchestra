package runtime

import (
	"net/http/httptest"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/alexeightsix/orbchestra/driver"
)

// heap is what the program holds after a collection, in bytes.
func heap() uint64 {
	var m goruntime.MemStats
	goruntime.GC()
	goruntime.ReadMemStats(&m)
	return m.HeapInuse
}

// A daemon that is asked for years must stay as big as after a day: many calls, as a UI and
// the Rex plugin make them, may not make it grow. For the memory of the whole process, with the
// fake driver, see measure/run.sh.
func TestNoGrowth(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{size: []string{"4", "4", "2097152"}}
	for i := range 10 {
		f.machines = append(f.machines, driver.Machine{ID: strconv.Itoa(i), Name: "orb-" + strconv.Itoa(i), Running: true})
	}
	r := New(driver.Cache(f))
	p := &pool{driver: r.driver, priority: r.priorityOf}
	go r.writeLog()
	handler := r.Handler()
	calls := func(n int) {
		for range n {
			for _, path := range []string{"/v1/orbs", "/v1/pool", "/v1/orbs/orb-3", "/v1/logs/api?all=true", "/v1/config"} {
				req := httptest.NewRequest("GET", path, strings.NewReader(""))
				req.RemoteAddr = "10.0.0.7:1"
				handler.ServeHTTP(httptest.NewRecorder(), req)
			}
		}
		for range n / 25 { // it is slow: it starts a program for each machine
			if _, err := p.step(); err != nil {
				t.Fatal(err)
			}
		}
	}
	calls(100) // caches fill, and the log has something to read
	goroutines, before := goruntime.NumGoroutine(), heap()
	calls(500)
	if now := goruntime.NumGoroutine(); now > goroutines+5 { // some are just ending
		t.Errorf("%d goroutines after %d before", now, goroutines)
	}
	if grown := int64(heap()) - int64(before); grown > 1<<20 {
		t.Errorf("the heap grew by %d KiB in 2500 calls, from %d KiB", grown>>10, before>>10)
	}
}

// What the daemon holds when nothing happens: with its 6 orbs it was 2 MB, and a leap of
// several MB means that something now keeps what it used to forget.
func TestIdleHeap(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := &fake{size: []string{"4", "4", "2097152"}}
	for i := range 6 {
		f.machines = append(f.machines, driver.Machine{ID: strconv.Itoa(i), Name: "orb-" + strconv.Itoa(i), Running: true})
	}
	r := New(driver.Cache(f))
	p := &pool{driver: r.driver, priority: r.priorityOf}
	for range 20 {
		if _, err := p.step(); err != nil {
			t.Fatal(err)
		}
	}
	if held := heap(); held > 6<<20 {
		t.Errorf("the idle heap is %d KiB, it should be near 2000", held>>10)
	}
}
