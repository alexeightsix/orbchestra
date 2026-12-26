package driver

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// SSHAccess is who may open SSH to a machine over a network. It is the same with every driver:
// the machine that is connected to keeps the others out, with its own firewall. A host can't:
// between machines on Tailscale all it sees is encrypted.
//
//	driver.SSH(d, "orb-a").Enable()                   // whoever has a key
//	driver.SSH(d, "orb-a").Disable()                  // nobody
//	driver.SSH(d, "orb-a").Except(laptop).Disable()   // only the laptop
//	on, err := driver.SSH(d, "orb-a").Enabled()
//
// What goes through the driver, as `orbs ssh` does, always works.
type SSHAccess struct {
	driver Driver
	name   string
	except []netip.Addr
}

// SSH is about the machine called name, which must be running.
func SSH(d Driver, name string) SSHAccess { return SSHAccess{driver: d, name: name} }

// Except names addresses that Disable still lets in.
func (s SSHAccess) Except(addresses ...netip.Addr) SSHAccess {
	s.except = append(append([]netip.Addr(nil), s.except...), addresses...)
	return s
}

// Enable lets in whoever has a key.
func (s SSHAccess) Enable() error { return s.run(sshOpen) }

// Disable keeps out everyone else, and cuts the connections that they have.
func (s SSHAccess) Disable() error {
	addresses := []string{}
	for _, address := range s.except {
		addresses = append(addresses, address.Unmap().WithZone("").String())
	}
	return s.run(sshClose, addresses...)
}

// Enabled says whether SSH is open to all.
func (s SSHAccess) Enabled() (bool, error) {
	out, err := s.command(sshState)
	switch state := strings.TrimSpace(out); {
	case err != nil:
		return false, err
	case state == "open" || state == "closed":
		return state == "open", nil
	default:
		return false, fmt.Errorf("%s: no answer about SSH", s.name)
	}
}

func (s SSHAccess) run(script string, arguments ...string) error {
	_, err := s.command(script, arguments...)
	return err
}

func (s SSHAccess) command(script string, arguments ...string) (string, error) {
	if s.name == "" {
		return "", errors.New("SSH of which machine?")
	}
	argv := append([]string{"sh", "-c", script, "--"}, arguments...)
	return RunInput(20*time.Second, nil, s.driver.Argv(s.name, As{Root: true}, argv...)...)
}

// The rules are in the table mangle, which comes before filter: there Tailscale accepts all
// that comes from the tailnet. A set of rules goes in at once, so there is no moment without.
const (
	sshClose = `set -e
rules() {
  echo '*mangle'
  echo ':orbs-ssh - [0:0]'
  echo '-A orbs-ssh -i lo -j RETURN'
  for a in "$@"; do echo "-A orbs-ssh -s $a -j RETURN"; done
  echo '-A orbs-ssh -j DROP'
  echo COMMIT
}
four= six=
for a in "$@"; do case $a in *:*) six="$six $a" ;; *) four="$four $a" ;; esac; done
rules $four | iptables-restore -w 5 --noflush
rules $six | ip6tables-restore -w 5 --noflush
for t in iptables ip6tables; do
  $t -w 5 -t mangle -C INPUT -p tcp --dport 22 -j orbs-ssh 2>/dev/null ||
    $t -w 5 -t mangle -I INPUT -p tcp --dport 22 -j orbs-ssh
done`
	sshOpen = `set -e
for t in iptables ip6tables; do
  while $t -w 5 -t mangle -C INPUT -p tcp --dport 22 -j orbs-ssh 2>/dev/null; do
    $t -w 5 -t mangle -D INPUT -p tcp --dport 22 -j orbs-ssh
  done
done`
	sshState = `for t in iptables ip6tables; do
  $t -w 5 -t mangle -C INPUT -p tcp --dport 22 -j orbs-ssh 2>/dev/null || { echo open; exit; }
done
echo closed`
)
