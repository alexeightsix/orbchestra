package runtime

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is ~/.config/orbs/config.toml. Its fields are all the settings there are: from
// these and their tags come the defaults, `orbs config ls` and the checks (settings.go).
type Config struct {
	Driver         string            `about:"What runs the machines. The first one installed if not set. Applies when the daemon restarts."`
	Flake          string            `match:"^[^-\\s]\\S*$" about:"The flake with a NixOS configuration for the machines."`
	Module         string            `match:"^((~?/).+)?$" about:"A NixOS module of your own to add to that: a .nix file, or a folder with a default.nix."`
	User           string            `match:"^[a-z_][a-z0-9_-]{0,31}$" about:"Who you are in an orb: orbs.user in the flake. Applies when the daemon restarts."`
	UID            int               `min:"1" max:"60000" about:"The user's number: orbs.uid in the flake. Applies when the daemon restarts."`
	Open           string            `about:"What a new shell runs first."`
	Tailscale      bool              `about:"Puts each orb on your tailnet by its name."`
	AuthorizedKeys []string          `toml:"authorized_keys" about:"Files with the public keys that may log in over SSH."`
	SSHBetweenOrbs bool              `toml:"ssh_between_orbs" about:"Orbs may open SSH to each other. If not, an orb takes it only from this host and from ssh_from."`
	SSHFrom        []string          `toml:"ssh_from" about:"Other machines of yours that may open SSH to an orb while ssh_between_orbs is off: names or addresses."`
	Copy           map[string]string `about:"Files and folders to copy into each orb's home: from here = to there."`
	Share          []string          `about:"Folders of this machine that are live in each orb, read-write: \"/here\", in the orb at the same path, or \"/here:/there\"."`
	GC             string            `match:"^(([0-9]+(\\.[0-9]+)?(s|m|h))+)?$" about:"Every new orb is marked to be deleted after this long, like 6h or 90m. Empty: none is. orbs gc NAME --cancel keeps one."`
	GCIdle         string            `toml:"gc_idle" match:"^(([0-9]+(\\.[0-9]+)?(s|m|h))+)?$" about:"A marked orb is deleted only when no terminal in it was used for this long, so an agent that works is never cut off. 10m if not set."`
	GCConfirm      string            `toml:"gc_confirm" about:"A command, run by sh with ORB set to the name, before a marked orb is deleted. Exit 0 deletes it; anything else keeps it and takes the mark away. It has 2 minutes. Empty: no one is asked."`
	Names          Names
	Log            Log
	Telemetry      Telemetry
	Orbstack       Host
	Incus          Host
}

// Log is for the API log.
type Log struct {
	Size  int `min:"1" max:"1024" about:"MB in a file of the API log: then a new one begins."`
	Files int `min:"1" max:"100" about:"How many of these files stay. The oldest one goes."`
}

// Host is the part of Config that a driver has for itself.
type Host struct {
	Machine string   `match:"^[A-Za-z0-9._-]+$" about:"The NixOS configuration in the flake."`
	CPU     int      `min:"1" max:"1024" zero:"what suits the host" about:"Cores that all orbs share. 0 is what suits the host."`
	Memory  int      `min:"1024" max:"16777216" zero:"what suits the host" about:"MiB of memory that all orbs share. 0 is what suits the host."`
	Disk    int      `min:"1024" max:"1073741824" zero:"what suits the host" about:"MiB of disk that all orbs share. When they use that much, no new one is made until some are deleted. 0 is nine tenths of what there is."`
	BusyApp string   `toml:"busy_app" about:"While this program runs on the host, the orbs get busy_cpu cores."`
	BusyCPU int      `toml:"busy_cpu" min:"1" max:"1024" zero:"no change" about:"Cores that all orbs share while busy_app runs."`
	Share   []string `about:"More folders to share, only with this driver: as share."`
}

func defaults() Config {
	incus := "incus" // for x86_64
	if goruntime.GOARCH == "arm64" {
		incus = "incus-aarch64"
	}
	return Config{
		Flake:          "github:alexeightsix/orbchestra",
		User:           "orb",
		UID:            501,
		AuthorizedKeys: []string{},
		SSHFrom:        []string{},
		Copy:           map[string]string{},
		Share:          []string{},
		Names:          Names{Pattern: "{adjective}-{noun}", Adjectives: []string{}, Nouns: []string{}},
		Log:            Log{Size: 20, Files: 5},
		Orbstack:       Host{Machine: "orbstack", Share: []string{}},
		Incus:          Host{Machine: incus, Share: []string{}},
	}
}

// For returns the settings of a driver.
func (c Config) For(driver string) Host {
	if driver == "incus" {
		return c.Incus
	}
	return c.Orbstack
}

// LoadConfig is called each time, so an edit applies at once.
func LoadConfig() (Config, error) {
	c := defaults()
	_, err := toml.DecodeFile(configPath("config.toml"), &c)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return c, err
}

func configPath(name string) string { return expand("~/.config/orbs/" + name) }

// KeyPath is where `orbs key set` saves the Tailscale key.
func KeyPath() string { return configPath("tailscale-key") }

func statePath(name string) string { return expand("~/.local/state/orbs/" + name) }

// SocketPath is where the API listens.
func SocketPath() string {
	if path := os.Getenv("ORBS_SOCKET"); path != "" {
		return path
	}
	return statePath("api.sock")
}

// WritePrivate replaces a file at once, with one that only its user can read.
func WritePrivate(path string, data []byte) error { return replaceFile(path, data, 0o600) }

func replaceFile(path string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".new-*") // mode 600
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err := errors.Join(err, file.Chmod(mode), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func expand(path string) string {
	if rest, ok := strings.CutPrefix(path, "~"); ok {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, rest)
	}
	return path
}
