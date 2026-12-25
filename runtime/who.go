package runtime

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// Caller is who made a call, as far as the system and the client say.
type Caller struct {
	User    string   `json:"user,omitempty" about:"Whose program it is."`
	Program string   `json:"program,omitempty" about:"The program at the other end of the socket."`
	PID     int      `json:"pid,omitempty" about:"Its process ID."`
	Parents []string `json:"parents,omitempty" about:"What started that program, and what started that, and so on."`
	Client  string   `json:"client,omitempty" about:"What it calls itself, in the header Orbs-Client. daemon: orbs did it by itself."`
	Address string   `json:"address,omitempty" about:"Where its SSH session comes from. It says so itself, in the header Orbs-From."`
	From    string   `json:"from,omitempty" about:"The machine that has that address, if it is one of the driver's. For a loopback address, the name that its SSH client sends in the header Orbs-Machine."`
	Block   string   `json:"block,omitempty" about:"The Rex pane that it runs in. It says so itself, in the header Orbs-Block."`
}

type process struct {
	parent, uid int
	name        string
	argv        []string // the first two
}

// title is what a person would call the program.
func (p process) title() string {
	if len(p.argv) == 0 || p.argv[0] == "" {
		return p.name
	}
	title := strings.TrimPrefix(filepath.Base(p.argv[0]), "-") // a login shell is -zsh
	if len(p.argv) < 2 || p.argv[1] == "" || p.argv[1][0] == '-' {
		return title
	}
	// A script is more than what runs it.
	switch strings.TrimRight(title, "0123456789.") {
	case "node", "bun", "python", "ruby", "perl", "sh", "bash", "zsh":
		script := p.argv[1]
		if _, module, ok := strings.Cut(script, "/node_modules/"); ok {
			for _, agent := range Providers {
				if strings.Contains(module, agent) {
					return agent
				}
			}
		}
		return filepath.Base(script)
	}
	return title
}

// callerOf asks the system about a process and those above it.
func callerOf(pid int) (c Caller) {
	p, ok := lookUp(pid)
	if pid <= 0 || !ok {
		return c
	}
	c = Caller{Program: p.title(), PID: pid, User: userName(p.uid)}
	for range 15 {
		if pid = p.parent; pid <= 1 {
			break
		}
		if p, ok = lookUp(pid); !ok {
			break
		}
		c.Parents = append(c.Parents, p.title())
	}
	return c
}

var userNames sync.Map // by number

// userName is cached: a lookup reads /etc/passwd, and the callers are few.
func userName(uid int) string {
	if name, ok := userNames.Load(uid); ok {
		return name.(string)
	}
	name := strconv.Itoa(uid)
	if u, err := user.LookupId(name); err == nil {
		name = u.Username
	}
	userNames.Store(uid, name)
	return name
}

// itself is the caller of what the daemon does on its own.
var itself = sync.OnceValue(func() Caller {
	return Caller{User: userName(os.Getuid()), Program: "orbs", PID: os.Getpid(), Client: "daemon"}
})

type callerKey struct{}

// withCaller remembers who is at the other end: it may be gone when the call ends.
func withCaller(ctx context.Context, conn net.Conn) context.Context {
	pid := 0
	if socket, ok := conn.(*net.UnixConn); ok {
		if raw, err := socket.SyscallConn(); err == nil {
			raw.Control(func(fd uintptr) { pid = peerPID(int(fd)) })
		}
	}
	return context.WithValue(ctx, callerKey{}, callerOf(pid))
}

func whoCalls(req *http.Request) Caller {
	c, _ := req.Context().Value(callerKey{}).(Caller)
	c.Client = shorten(req.Header.Get("Orbs-Client"), 100)
	c.Block = shorten(req.Header.Get("Orbs-Block"), 100)
	if address, err := netip.ParseAddr(req.Header.Get("Orbs-From")); err == nil {
		c.Address = address.Unmap().WithZone("").String()
		if machine := req.Header.Get("Orbs-Machine"); address.Unmap().IsLoopback() && valid.MatchString(machine) {
			c.From = machine // an orb that reaches its host through a tunnel looks like the host itself
		}
	}
	return c
}

// places are the machines that addresses belong to.
type places struct {
	mu    sync.Mutex
	known map[string]place
}

type place struct {
	name  string
	until time.Time
}

const (
	foundFor   = time.Minute     // a machine that has the address
	missingFor = 5 * time.Second // none has it yet: it may just have started
)

// where is the name of the machine that has an address. "" also for this computer's own:
// OrbStack makes connections to host.orb.internal look as if they came from here.
func (r *Runtime) where(address string) string {
	ip, err := netip.ParseAddr(address)
	if err != nil || ip.IsLoopback() {
		return ""
	}
	if name, ok := r.places.recall(address); ok {
		return name
	}
	if !r.driver.Up() {
		return ""
	}
	name := r.search(address)
	r.places.remember(address, name)
	return name
}

func (p *places) recall(address string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	known, ok := p.known[address]
	return known.name, ok && time.Now().Before(known.until)
}

func (p *places) remember(address, name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.known) > 1000 || p.known == nil {
		p.known = map[string]place{}
	}
	life := missingFor
	if name != "" {
		life = foundFor
	}
	p.known[address] = place{name, time.Now().Add(life)}
}

// search asks the running machines for their addresses. It takes no lock: it may take seconds.
func (r *Runtime) search(address string) string {
	machines, _ := r.driver.Machines()
	machines = slices.DeleteFunc(machines, func(m driver.Machine) bool { return !m.Running })
	names := make(chan string, len(machines))
	for _, m := range machines {
		go func() {
			out, _ := driver.RunInput(3*time.Second, nil, r.driver.Argv(m.Name, driver.As{}, "ip", "-o", "address")...)
			if !strings.Contains(out, " "+address+"/") {
				m.Name = ""
			}
			names <- m.Name
		}()
	}
	for range machines {
		if name := <-names; name != "" {
			return name
		}
	}
	return ""
}
