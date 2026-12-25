package runtime

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexeightsix/orbchestra/driver"
)

// folders are the folders that config.toml shares with the orbs of a driver, as it takes
// them. What can't be shared now is left out, and skipped says why.
func folders(config Config, driverName string) (found []driver.Folder, skipped []string) {
	taken := map[string]bool{}
	for _, entry := range append(slices.Clone(config.Share), config.For(driverName).Share...) {
		source, target, _ := strings.Cut(entry, ":")
		source = filepath.Clean(expand(source))
		if target == "" {
			target = source // as Docker and OrbStack do it
		} else if rest, ok := strings.CutPrefix(target, "~"); ok {
			target = "/home/" + config.User + rest
		}
		target = path.Clean(target)
		switch _, err := os.Stat(source); {
		case !filepath.IsAbs(source) || !path.IsAbs(target) || target == "/" || strings.Contains(entry, ","):
			skipped = append(skipped, fmt.Sprintf("Not shared: %q. Share a path that starts with ~/ or /: \"/here\", or \"/here:/there\" for another place in the orb.", entry))
		case taken[target]:
			skipped = append(skipped, fmt.Sprintf("Not shared: %q. Something else is in the orb at %s.", entry, target))
		case err != nil:
			skipped = append(skipped, fmt.Sprintf("Not shared now: %s isn't there.", source))
		default:
			taken[target] = true
			found = append(found, driver.Folder{Source: source, Target: target})
		}
	}
	return found, skipped
}

// startShared starts a stopped orb with the folders that config.toml shares now. If it
// doesn't start with them, it starts without them: an orb is still of use.
func (r *Runtime) startShared(name string, config Config, j *job) error {
	say := func(line string) {
		if j == nil {
			note(name, line)
		} else {
			r.say(name, j, line)
		}
	}
	found, skipped := folders(config, r.driver.Name())
	for _, why := range skipped {
		say(why)
	}
	if err := r.driver.Share(name, found); err != nil {
		return err
	}
	err := r.driver.Start(name)
	if err == nil || len(found) == 0 {
		return err
	}
	say("It didn't start with the shared folders, so it starts without them. " + err.Error())
	r.driver.Stop(name) // in case it got that far
	if err := r.driver.Share(name, nil); err != nil {
		return err
	}
	return r.driver.Start(name)
}
