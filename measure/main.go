//go:build measure

// Command measure is the daemon with a fake driver and pprof, to measure its memory. It is
// built only with -tags measure, and is not part of orbs. See measure/run.sh.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"

	orbs "github.com/alexeightsix/orbchestra/runtime"

	"github.com/alexeightsix/orbchestra/driver"
)

// fake has N running machines. Its usage script prints what the real one does.
type fake struct {
	driver.Driver
	machines []driver.Machine
	asked    atomic.Int64
	started  atomic.Int64
}

func (f *fake) Name() string                     { return "fake" }
func (f *fake) Up() bool                         { return true }
func (f *fake) WholeCores() bool                 { return true }
func (f *fake) RenamesRunning() bool             { return true }
func (f *fake) Pool(int, int) (int, int, error)  { return 4, 8192, nil }
func (f *fake) Limit(string, float64, int) error { return nil }
func (f *fake) Machines() ([]driver.Machine, error) {
	f.asked.Add(1)
	return f.machines, nil
}
func (f *fake) Argv(string, driver.As, ...string) []string {
	f.started.Add(1)
	return []string{"sh", "-c", `cut -d' ' -f1 /proc/uptime; echo 1000; echo 100000000; echo 1000; echo 4; echo 4; echo 2000000`}
}

func main() {
	count := flag.Int("orbs", 6, "running orbs")
	flag.Parse()
	f := &fake{}
	for i := range *count {
		f.machines = append(f.machines, driver.Machine{ID: "id-" + strconv.Itoa(i), Name: "orb-t" + strconv.Itoa(i), Running: true})
	}
	go serveStats(f)
	log.Fatal(orbs.New(driver.Cache(f)).Serve())
}

// serveStats answers on a port of the loopback with the numbers, and pprof.
func serveStats(f *fake) {
	http.HandleFunc("/stats", func(w http.ResponseWriter, _ *http.Request) {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		rss, private, anon := memory("/proc/self/smaps_rollup")
		stat := fields("/proc/self/stat")
		json.NewEncoder(w).Encode(map[string]any{
			"rss_kb": rss, "private_kb": private, "anon_kb": anon,
			"heap_inuse_kb": m.HeapInuse >> 10, "heap_sys_kb": m.HeapSys >> 10, "heap_released_kb": m.HeapReleased >> 10,
			"stack_kb": m.StackInuse >> 10, "sys_kb": m.Sys >> 10, "goroutines": runtime.NumGoroutine(), "gc": m.NumGC,
			"cpu_seconds":  (num(stat[utime]) + num(stat[utime+1])) / 100,
			"driver_lists": f.asked.Load(), "children_started": f.started.Load(),
		})
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("MEASURE_PORT_FILE"), []byte(listener.Addr().String()), 0o600); err != nil {
		log.Fatal(err)
	}
	log.Print(http.Serve(listener, nil))
}

// utime is the place of the user time in what fields returns: they begin at field 3 of proc(5).
const utime = 11

// fields are those of a /proc/PID/stat line after the name in brackets.
func fields(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	_, after, _ := strings.Cut(string(data), ") ")
	return strings.Fields(after)
}

func num(s string) float64 { n, _ := strconv.ParseFloat(s, 64); return n }

// memory is the resident, the private and the anonymous memory of a process, in KiB. The
// anonymous is the heap and the stacks: what the program holds, without the files it maps.
func memory(path string) (rss, private, anon int) {
	data, _ := os.ReadFile(path)
	for line := range strings.Lines(string(data)) {
		var name string
		var kb int
		fmt.Sscanf(line, "%s %d", &name, &kb)
		switch name {
		case "Rss:":
			rss = kb
		case "Anonymous:":
			anon = kb
		case "Private_Clean:", "Private_Dirty:":
			private += kb
		}
	}
	return
}
