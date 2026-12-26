package runtime

import (
	"fmt"
	"log"
	"math"
	"os"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// The pool is shared between the orbs: every few seconds each one's limits are set to what
// all other machines leave free.
//
// CPU: together they get busy_cpu cores while the program busy_app runs on the host, cpu
// otherwise. Memory: a machine that takes too much runs out by itself, instead of taking
// the others down.

const spare = 512 // MiB that no machine is offered

type use struct{ cores, mib, load float64 }

type limit struct {
	cores float64
	mib   int // 0 is no limit
}

// limits shares the pool. If that is smaller than what is really there, one machine alone
// has a memory limit too.
//
// A limit is the most that a machine may take, so together they can be more than the pool.
// Beside busy ones each has a part by its weight, and what they don't use on top. An orb with
// more weight could never grow into its part if others were given all that it doesn't use yet:
// so a core of that is kept for it.
func limits(used map[string]use, weight map[string]float64, cores, mib int, whole, smaller bool) map[string]limit {
	weightOf := func(name string) float64 {
		if w := weight[name]; w > 0 {
			return w
		}
		return weights["normal"]
	}
	isBusy := func(u use) bool { return u.cores > 0.5 }
	busy, most, sum := 0.0, 0.0, use{}
	for name, u := range used {
		if isBusy(u) {
			busy += weightOf(name)
		}
		most = max(most, weightOf(name))
		sum.mib += u.mib
	}
	free := math.Max(float64(mib)-spare-sum.mib, spare)
	out := map[string]limit{}
	for name, u := range used {
		w, sharing := weightOf(name), busy
		if !isBusy(u) {
			sharing += w // an idle one gets its share when it wakes
		}
		left := float64(cores)
		for other, o := range used {
			if other == name {
				continue
			}
			taken := o.cores
			if theirs := weightOf(other); theirs > w && isBusy(o) {
				taken = max(taken, min(taken+1, float64(cores)*theirs/sharing))
			}
			left -= taken
		}
		c := math.Min(math.Max(float64(cores)*w/sharing, left), float64(cores))
		if whole {
			c = math.Max(1, math.Floor(c+0.25))
		} else {
			c = math.Max(0.5, math.Round(c*10)/10)
		}
		m := 0
		if len(used) > 1 || smaller {
			m = int(u.mib+math.Max(free*w/most, spare)) / 256 * 256
		}
		out[name] = limit{c, m}
	}
	return out
}

// Pool is what the API answers about it.
type Pool struct {
	Cores    int              `json:"cores" about:"What is shared now."`
	Memory   int              `json:"memory" about:"What is shared now, in MiB, as all memory here."`
	Busy     string           `json:"busy" about:"busy_app while it is open: there are fewer cores then."`
	Machines map[string]Usage `json:"machines" about:"The orbs that run, and the machine they are copied from while it runs."`

	Configured Size   `json:"configured" about:"What the settings ask for, or what suits the host."`
	Actual     Size   `json:"actual" about:"What the machines really have around them: OrbStack's size, or the host's. 0 while unknown."`
	Waiting    string `json:"waiting" about:"The change that waits for a restart of the driver, and how to do that."`
	Host       Size   `json:"host" about:"What this computer has."`
	Others     Amount `json:"others" about:"What machines use that are not orbs."`
	Free       Amount `json:"free" about:"What nothing uses now."`
	BusyApp    string `json:"busy_app" about:"The program that makes the pool smaller while it is open."`
	BusyCPU    int    `json:"busy_cpu" about:"The cores that are shared then."`
	Disk       Disk   `json:"disk" about:"The disk space that orbs share, a minute old at most."`
}

type Size struct {
	Cores  int `json:"cores" about:"Whole cores."`
	Memory int `json:"memory" about:"MiB."`
}

type Amount struct {
	Cores  float64 `json:"cores" about:"Cores in use, on average since the last look."`
	Memory int     `json:"memory" about:"MiB."`
}

type Usage struct {
	Cores        float64 `json:"cores" about:"What it uses, on average since the last look."`
	Memory       int     `json:"memory" about:"What it uses, in MiB."`
	Load         float64 `json:"load" about:"Threads that run or wait for a core or a disk, on average over a minute: more than max_cores is too much work."`
	MaxCores     float64 `json:"max_cores" about:"The most it may use now."`
	MaxMemory    int     `json:"max_memory" about:"The most it may use now, in MiB."`
	Priority     string  `json:"priority" enum:"low normal high" about:"How much of the pool it gets beside others."`
	PriorityLeft int     `json:"priority_left" about:"Seconds until it is normal again, or 0 without an end."`
}

// hostSize is what this computer has.
var hostSize = sync.OnceValue(func() Size {
	size := Size{Cores: goruntime.NumCPU()}
	if goruntime.GOOS == "darwin" {
		out, _ := driver.Run("/usr/sbin/sysctl", "-n", "hw.memsize")
		n, _ := strconv.Atoi(strings.TrimSpace(out))
		size.Memory = n >> 20
	} else if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		fmt.Sscanf(string(data), "MemTotal: %d kB", &size.Memory)
		size.Memory >>= 10
	}
	return size
})

type counters struct {
	up, cpu float64
	use     use
}

type pool struct {
	driver   driver.Driver
	last     map[string]counters // by the machine's ID
	current  map[string]limit
	actual   Size
	ids      map[string]string // by name
	priority func(id string) priority
	disk     Disk
	looked   time.Time // at the disk
	told     bool      // that it is full
}

// The first is what of the machine's threads run or wait: its /proc/loadavg is about all
// machines together. grep counts itself.
//
// The last three are not the machine's own: the cores, the KiB in a page and the pages of the
// kernel that all machines share. /proc/meminfo may only show the machine's limits.
const usageScript = `grep -hsE "^State:.[RD]" /proc/[0-9]*/task/*/status | wc -l
cut -d' ' -f1 /proc/uptime; awk '/^usage_usec/{print $2}' /sys/fs/cgroup/cpu.stat
cat /sys/fs/cgroup/memory.current; awk '/^inactive_file/{print $2}' /sys/fs/cgroup/memory.stat
awk -F, '{for (i = 1; i <= NF; i++) {split($i, a, "-"); n += a[2] == "" ? 1 : a[2] - a[1] + 1}; print n}' /sys/devices/system/cpu/present
awk '/KernelPageSize/{print $2; exit}' /proc/self/smaps; awk '/managed/{n += $2} END{print n}' /proc/zoneinfo`

// usage is what each running machine used since the last look.
func (p *pool) usage() (map[string]use, error) {
	machines, err := p.driver.Machines()
	if err != nil {
		return nil, err
	}
	p.actual, p.ids = Size{}, map[string]string{}
	used, seen := map[string]use{}, map[string]counters{}
	for _, m := range machines {
		if !m.Running {
			continue
		}
		p.ids[m.Name] = m.ID
		var busy, up, cpu, memory, cache float64
		argv := p.driver.Argv(m.Name, driver.As{Root: true}, "sh", "-c", usageScript)
		out, err := driver.RunInput(10*time.Second, nil, argv...)
		var cores, page, pages int
		n, _ := fmt.Sscan(out, &busy, &up, &cpu, &memory, &cache, &cores, &page, &pages)
		if n == 8 {
			p.actual = Size{cores, page * pages >> 10}
		}
		if err != nil || n < 5 {
			// Starting, stopping, or too busy to answer: what it had is still taken.
			if old, ok := p.last[m.ID]; ok {
				used[m.Name], seen[m.ID] = old.use, old
			}
			continue
		}
		u := use{mib: math.Max(0, memory-cache) / (1 << 20), load: math.Max(0, busy-1)}
		if old, ok := p.last[m.ID]; ok && up > old.up {
			before := math.Exp(-(up - old.up) / 60)
			u.load = old.use.load*before + u.load*(1-before)
			u.cores = math.Max(0, cpu-old.cpu) / 1e6 / (up - old.up)
		}
		used[m.Name], seen[m.ID] = u, counters{up, cpu, u}
	}
	p.last = seen
	return used, nil
}

// ours says whether orbs made the machine.
func ours(name string) bool { return name == base || strings.HasPrefix(name, prefix) }

func (p *pool) step() (*Pool, error) {
	if !p.driver.Up() {
		p.last, p.current = nil, nil
		return nil, nil
	}
	config, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	want := config.For(p.driver.Name())
	// Each time: a change applies at once, or is there for the driver's next restart.
	cores, mib, err := p.driver.Pool(want.CPU, want.Memory)
	if err != nil {
		return nil, err
	}
	used, err := p.usage()
	if err != nil {
		return nil, err
	}
	shown := &Pool{Machines: map[string]Usage{}, Configured: Size{cores, mib}, Actual: p.actual, Host: hostSize(),
		BusyApp: want.BusyApp, BusyCPU: want.BusyCPU}
	if time.Since(p.looked) >= diskEvery {
		p.looked = time.Now()
		if disk, err := diskNow(p.driver, want.Disk); err != nil {
			log.Print("disk: ", err)
		} else {
			p.disk, p.told = disk, tellFull(p.told, disk)
		}
	}
	shown.Disk = p.disk
	smaller := false
	// Only what is really there can be shared. The kernel keeps some memory for itself, so a
	// bit less than configured is the same.
	if a := p.actual; a.Cores > 0 {
		less := mib > a.Memory+a.Memory/10
		smaller = mib < a.Memory-a.Memory/10
		if resizer, ok := p.driver.(driver.Resizer); ok && (cores != a.Cores || less || smaller) {
			shown.Waiting = fmt.Sprintf("%s has %d cores and %d MiB. It gets %d and %d when it restarts: %s.",
				p.driver.Name(), a.Cores, a.Memory, cores, mib, resizer.Resize())
		}
		cores = min(cores, a.Cores)
		if less {
			mib = a.Memory
		}
	}
	if want.BusyApp != "" && want.BusyCPU > 0 {
		if _, err := driver.Run("pgrep", "-x", want.BusyApp); err == nil {
			cores, shown.Busy = min(cores, want.BusyCPU), want.BusyApp
		}
	}
	shown.Cores, shown.Memory = cores, mib
	free, others := use{cores: float64(cores), mib: float64(mib)}, use{}
	for name, u := range used {
		free.cores -= u.cores
		free.mib -= u.mib
		if !ours(name) {
			others.cores += u.cores
			others.mib += u.mib
		}
	}
	amount := func(u use) Amount { return Amount{math.Round(max(u.cores, 0)*100) / 100, int(max(u.mib, 0))} }
	shown.Free, shown.Others = amount(free), amount(others)
	priorities, weight := map[string]priority{}, map[string]float64{}
	for name := range used {
		if ours(name) {
			priorities[name] = p.priority(p.ids[name])
			weight[name] = weights[priorities[name].Level]
		}
	}
	now := map[string]limit{}
	for name, l := range limits(used, weight, cores, mib, p.driver.WholeCores(), smaller) {
		if !ours(name) {
			continue // not made by orbs: it only counts as taken
		}
		old, ok := p.current[name]
		if ok && l.mib != 0 && old.mib != 0 && max(l.mib-old.mib, old.mib-l.mib) <= 256 &&
			float64(old.mib) >= used[name].mib+spare {
			l.mib = old.mib // not worth a change
		}
		if !ok || l != old {
			if p.driver.Limit(name, l.cores, l.mib) != nil {
				continue // gone, or tried again next time
			}
		}
		now[name] = l
		most := l.mib
		if most == 0 {
			most = mib
		}
		shown.Machines[name] = Usage{Cores: math.Round(used[name].cores*100) / 100, Memory: int(used[name].mib),
			Load: math.Round(used[name].load*100) / 100, MaxCores: l.cores, MaxMemory: most,
			Priority: priorities[name].Level, PriorityLeft: priorities[name].left(time.Now())}
	}
	p.current = now
	return shown, nil
}
