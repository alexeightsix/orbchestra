package runtime

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// Unless ssh_between_orbs is on, an orb takes SSH only from this host and from the machines in
// ssh_from. It goes by who is let in, not by who is kept out: an orb can call itself anything.

// again is how often the rules go in once more: an orb may have restarted by itself.
const again = time.Minute

// sshFrom are the addresses that every orb takes SSH from.
func sshFrom(config Config) []netip.Addr {
	var all []netip.Addr
	local, _ := net.InterfaceAddrs()
	for _, a := range local {
		if prefix, err := netip.ParsePrefix(a.String()); err == nil {
			all = append(all, prefix.Addr())
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, name := range config.SSHFrom {
		// A name that isn't known now is let in when it is.
		found, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", name)
		all = append(all, found...)
	}
	for i, a := range all {
		all[i] = a.Unmap().WithZone("")
	}
	all = slices.DeleteFunc(all, func(a netip.Addr) bool { return a.IsLoopback() || a.IsLinkLocalUnicast() })
	slices.SortFunc(all, netip.Addr.Compare)
	return slices.Compact(all)
}

// limitSSH does in a running orb what the settings say.
func (r *Runtime) limitSSH(name string, config Config, from []netip.Addr) error {
	if config.SSHBetweenOrbs {
		return driver.SSH(r.driver, name).Enable()
	}
	return driver.SSH(r.driver, name).Except(from...).Disable()
}

// limitNow is for an orb that just started. If it fails, WatchSSH tries again.
func (r *Runtime) limitNow(name string) {
	config, err := LoadConfig()
	if err == nil {
		err = r.limitSSH(name, config, sshFrom(config))
	}
	if err != nil {
		log.Printf("%s: SSH from other orbs is not limited yet: %v", name, err)
	}
}

// WatchSSH keeps it so in all orbs, also when the settings or an address change.
func (r *Runtime) WatchSSH() {
	done, failed := map[string]limited{}, map[string]string{}
	for ; ; time.Sleep(every) {
		r.limitAll(done, failed)
	}
}

type limited struct {
	rules string
	at    time.Time
}

func (r *Runtime) limitAll(done map[string]limited, failed map[string]string) {
	config, err := LoadConfig()
	if err != nil || !r.driver.Up() {
		return // being edited, or nothing runs
	}
	machines, err := r.driver.Machines()
	if err != nil {
		return
	}
	from := sshFrom(config)
	rules := fmt.Sprint(config.SSHBetweenOrbs, from)
	running := map[string]bool{}
	for _, m := range machines {
		if !m.Running || !valid.MatchString(m.Name) {
			continue
		}
		running[m.ID] = true
		if last := done[m.ID]; last.rules == rules && time.Since(last.at) < again {
			continue
		}
		if err := r.limitSSH(m.Name, config, from); err != nil {
			if failed[m.ID] != err.Error() { // not the same line every few seconds
				failed[m.ID] = err.Error()
				log.Printf("%s: SSH from other orbs is not limited: %v", m.Name, err)
			}
			continue
		}
		delete(failed, m.ID)
		done[m.ID] = limited{rules, time.Now()}
	}
	for id := range done {
		if !running[id] {
			delete(done, id)
		}
	}
}
