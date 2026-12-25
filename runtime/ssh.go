package runtime

import (
	"strings"

	"github.com/alexeightsix/orbchestra/driver"
)

// SSH goes through the driver, as `orbs exec` does: SSHServer runs in the orb, as root, and
// speaks SSH on its input and output. So it needs no open port, no address and no Tailscale.
const SSHServer = `exec "$(command -v sshd)" -i`

// SSHTarget is what a client needs to open SSH to an orb.
type SSHTarget struct {
	Name    string `json:"name" about:"With the orb- in front."`
	User    string `json:"user" about:"Who you are in an orb: the setting user."`
	HostKey string `json:"host_key" about:"Its public SSH key, as the daemon read it in the orb: type and key, as in a known_hosts file. Empty if the orb has none yet."`
}

// SSH starts the orb, and says who to be there and what key it has.
func (r *Runtime) SSH(name string) (SSHTarget, error) {
	o, err := r.Start(name)
	if err != nil {
		return SSHTarget{}, err
	}
	config, err := LoadConfig()
	if err != nil {
		return SSHTarget{}, err
	}
	return SSHTarget{Name: o.Name, User: config.User, HostKey: r.hostKey(o.Name)}, nil
}

// hostKey reads the key from the orb, so that it is the orb's own and not what anyone said.
func (r *Runtime) hostKey(name string) string {
	out, err := r.inside(name, driver.As{}, nil, "cat", "/etc/ssh/ssh_host_ed25519_key.pub")
	fields := strings.Fields(out)
	if err != nil || len(fields) < 2 {
		return ""
	}
	return fields[0] + " " + fields[1]
}

// SSHConfig is the block for ~/.ssh/config that makes ssh, scp, rsync and editors reach all
// orbs by name, with the host key that the daemon read in the orb. ssh wants a full path for
// that command, and sh finds orbs wherever it is.
func SSHConfig() (string, error) {
	config, err := LoadConfig()
	if err != nil {
		return "", err
	}
	return `Host orb-*
  User ` + config.User + `
  UserKnownHostsFile /dev/null
  GlobalKnownHostsFile /dev/null
  KnownHostsCommand /bin/sh -c "orbs ssh --known-hosts %H"
  ProxyCommand orbs exec --root %n sh -c '` + SSHServer + `'
`, nil
}

// Files copied in and out go through tar, which both sides have.

const (
	// $1 is the folder that things are put in, made if it isn't there.
	unpackScript = `p=$1; case $p in "~"*) p=$HOME${p#"~"};; esac; mkdir -p -- "$p" && tar -xf - --no-same-owner -C "$p"`
	// $1 is the file or folder to take out.
	packScript = `p=$1; case $p in "~"*) p=$HOME${p#"~"};; esac; cd -- "$(dirname -- "$p")" && tar -cf - -- "$(basename -- "$p")"`
)

// Copy returns the command that unpacks a tar from its input into the folder path, or with
// out that packs the file or folder path into a tar. Starts the orb, not the command.
func (r *Runtime) Copy(name, path string, out bool) (id string, command []string, err error) {
	script := unpackScript
	if out {
		script = packScript
	}
	if path == "" && !out {
		path = "." // the home folder
	} else if path == "" {
		return "", nil, fail(400, "Which path?")
	}
	words := []string{"sh", "-c", script, "--", path}
	command, err = r.Exec(name, false, words)
	if err != nil {
		return "", nil, err
	}
	orb, err := CleanName(name)
	return r.keepRun(orb, words), command, err
}
