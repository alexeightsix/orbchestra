package runtime

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strconv"
)

// Info is what the daemon says of itself.
type Info struct {
	Driver  string `json:"driver" about:"What runs the machines."`
	Up      bool   `json:"up" about:"The driver is running. Without that, nothing about orbs is known."`
	User    string `json:"user" about:"Who you are in an orb."`
	Socket  string `json:"socket" about:"Where this API listens."`
	State   string `json:"state" about:"The folder with the logs and what the daemon keeps."`
	Orbs    int    `json:"orbs" about:"How many there are."`
	Running int    `json:"running" about:"How many of them run."`
}

func (r *Runtime) Info() (Info, error) {
	config, err := LoadConfig()
	if err != nil {
		return Info{}, err
	}
	info := Info{Driver: r.driver.Name(), Up: r.driver.Up(), User: config.User, Socket: SocketPath(), State: statePath("")}
	orbs, err := r.List()
	for _, o := range orbs {
		info.Orbs++
		if o.State == "running" {
			info.Running++
		}
	}
	return info, err
}

// RemoveKey deletes the Tailscale key.
func RemoveKey() error {
	if err := os.Remove(KeyPath()); errors.Is(err, fs.ErrNotExist) {
		return fail(404, "There is no key.")
	} else {
		return err
	}
}

// ChangePool sets the cores and the memory that all orbs share, in the settings of the
// driver that runs. 0 is what suits the host again. Nil is no change.
func (r *Runtime) ChangePool(cores, memory *int) ([]Setting, error) {
	changed := []Setting{}
	for _, c := range []struct {
		key   string
		value *int
	}{{r.driver.Name() + ".cpu", cores}, {r.driver.Name() + ".memory", memory}} {
		if c.value == nil {
			continue
		}
		s, err := SetSetting(c.key, json.RawMessage(strconv.Itoa(*c.value)))
		if err != nil {
			return changed, err
		}
		changed = append(changed, s)
	}
	if len(changed) == 0 {
		return nil, fail(400, "Send cores, memory or both.")
	}
	return changed, nil
}
