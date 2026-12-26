package runtime

import (
	"encoding/json"

	"log"
	"os"
	"strings"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// The agents in the orbs can send what they use to an OpenTelemetry receiver. The daemon only
// writes down where that is, with the names of the orb and of this host. orbs-telemetry in the
// machine (nix/telemetry.nix) sets up the agents with it.

// Telemetry is where the agents send what they use.
type Telemetry struct {
	Endpoint string `match:"^(https?://[^\\s\"'\\\\]+)?$" about:"An OpenTelemetry receiver (OTLP over HTTP), such as http://server:4318. The agents in all orbs send it their tokens, cost and models, from their next start on. Empty: nothing is sent."`
	Prompts  bool   `about:"Sends what you write to the agents and what they answer too."`
}

const telemetryScript = `set -e; umask 022; file=/var/lib/orbs/telemetry.json; new=$(cat)
if [ -z "$new" ] && [ ! -e $file ]; then exit; fi # it has none and gets none
mkdir -p /var/lib/orbs
if [ -z "$new" ]; then rm $file; else printf %s "$new" >$file.new; mv $file.new $file; fi
command -v orbs-telemetry >/dev/null || { echo "it has no orbs-telemetry yet: update it" >&2; exit 1; }
orbs-telemetry`

// telemetryFor is what an orb is told: nothing if it is off.
func telemetryFor(t Telemetry, name string) string {
	if t.Endpoint == "" {
		return ""
	}
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	data, _ := json.Marshal(map[string]any{
		"endpoint": strings.TrimRight(t.Endpoint, "/"), "prompts": t.Prompts, "orb": name, "host": host})
	return string(data)
}

func (r *Runtime) applyTelemetry(name string, t Telemetry) error {
	_, err := driver.RunInput(10*time.Second, []byte(telemetryFor(t, name)),
		r.driver.Argv(name, driver.As{Root: true}, "sh", "-c", telemetryScript)...)
	return err
}

// WatchTelemetry keeps it so in all orbs that run, also after a change or a rename.
func (r *Runtime) WatchTelemetry() {
	done, failed := map[string]string{}, map[string]string{}
	for ; ; time.Sleep(every) {
		r.telemetryAll(done, failed)
	}
}

// telemetryAll is one look. Both maps are by the machine's ID: what it was told last, and
// what went wrong with that.
func (r *Runtime) telemetryAll(done, failed map[string]string) {
	config, err := LoadConfig()
	if err != nil || !r.driver.Up() {
		return // being edited, or nothing runs
	}
	machines, err := r.driver.Machines()
	if err != nil {
		return
	}
	for _, m := range machines {
		if !m.Running || !valid.MatchString(m.Name) {
			continue
		}
		want := telemetryFor(config.Telemetry, m.Name)
		if last, told := done[m.ID]; told && last == want {
			continue
		}
		if err := r.applyTelemetry(m.Name, config.Telemetry); err != nil {
			if failed[m.ID] != err.Error() { // not the same line every few seconds
				failed[m.ID] = err.Error()
				log.Printf("%s: the telemetry setting is not in it: %v", m.Name, err)
			}
			if strings.Contains(err.Error(), "no orbs-telemetry") {
				done[m.ID] = want // it won't have it by itself: an update applies it too
			}
			continue
		}
		delete(failed, m.ID)
		done[m.ID] = want
	}
}
