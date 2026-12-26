package runtime

import (
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// The orbs share a part of the disk. Close to its end there are warnings, where people look
// anyway. At its end there is a notification, and no new orb is made until some are deleted.

// Disk is what the API answers about it.
type Disk struct {
	Used    int    `json:"used" about:"MiB on the disk: all orbs, what they are copied from, and what else the driver keeps there."`
	Limit   int    `json:"limit" about:"MiB. From here on no new orb is made. 0 if the driver can't tell what is used."`
	Full    bool   `json:"full" about:"The limit is reached."`
	Warning string `json:"warning" about:"Says so when most of it is used, or all."`
}

const (
	diskEvery = time.Minute // between two looks
	diskWarn  = 0.8         // of the limit
	diskOwn   = 0.9         // of what there is, for a limit that isn't set
)

// diskNow looks how much is used, of the limit that the settings give.
func diskNow(d driver.Driver, limit int) (Disk, error) {
	teller, ok := d.(driver.Disker)
	if !ok {
		return Disk{}, nil
	}
	used, total, err := teller.Disk()
	if err != nil || total == 0 {
		return Disk{}, err
	}
	if own := int(float64(total) * diskOwn); limit == 0 || limit > own {
		limit = own // a set limit that is more than there is would never be reached
	}
	disk := Disk{Used: used, Limit: limit, Full: used >= limit}
	size := fmt.Sprintf("The orbs use %d of %d GB of disk", used>>10, limit>>10)
	switch {
	case disk.Full:
		disk.Warning = size + ". No new one is made until some are deleted."
	case float64(used) >= diskWarn*float64(limit):
		disk.Warning = size + ". When that is full, no new one is made until some are deleted."
	}
	return disk, nil
}

// roomOnDisk is an error if there is none for another orb. If nobody can tell, there is.
func (r *Runtime) roomOnDisk() error {
	config, err := LoadConfig()
	if err != nil {
		return err
	}
	disk, err := diskNow(r.driver, config.For(r.driver.Name()).Disk)
	if err != nil {
		log.Print("disk: ", err)
		return nil
	}
	if !disk.Full {
		return nil
	}
	// Not 409, which is about the name: makeNamed would try another.
	return fail(507, "%s%s Delete one now with `orbs rm --force NAME`, or raise the setting %s.disk.",
		disk.Warning, r.nextToGo(), r.driver.Name())
}

// nextToGo says which marked orb is deleted first.
func (r *Runtime) nextToGo() string {
	machines, err := r.driver.Machines()
	if err != nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	machines = slices.DeleteFunc(machines, func(m driver.Machine) bool { return !valid.MatchString(m.Name) || r.marks[m.ID].IsZero() })
	if len(machines) == 0 {
		return ""
	}
	first := slices.MinFunc(machines, func(a, b driver.Machine) int { return r.marks[a.ID].Compare(r.marks[b.ID]) })
	return fmt.Sprintf(" The first to go is %s, on %s.", first.Name, r.marks[first.ID].Local().Format("2 January at 15:04"))
}

// tellFull notifies once when the disk gets full, and again only after there was some room.
func tellFull(told bool, disk Disk) bool {
	if disk.Full && !told {
		log.Print("disk: ", disk.Warning)
		notify("Orbs: the disk is full", disk.Warning)
		return true
	}
	return told && float64(disk.Used) >= 0.95*float64(disk.Limit)
}
