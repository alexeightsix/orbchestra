package runtime

import (
	"fmt"
	"strings"
)

// orbFilter says which orbs filters ask for. A filter is KEY=VALUE; an orb must match all.
func orbFilter(filters []string) (func(Orb) bool, error) {
	var matches []func(Orb) bool
	for _, filter := range filters {
		key, value, ok := strings.Cut(filter, "=")
		if !ok || value == "" {
			return nil, fail(400, "A filter is KEY=VALUE, such as state=running.")
		}
		switch key {
		case "state":
			matches = append(matches, func(o Orb) bool { return o.State == value })
		case "name":
			matches = append(matches, func(o Orb) bool { return strings.Contains(o.Name, strings.ToLower(value)) })
		case "priority":
			matches = append(matches, func(o Orb) bool { return o.Priority == value })
		case "marked":
			matches = append(matches, func(o Orb) bool { return (o.GCAt != nil) == (value == "true") })
		default:
			return nil, fail(400, "There is no filter %q: use state, name, priority or marked.", key)
		}
	}
	return func(o Orb) bool {
		for _, matches := range matches {
			if !matches(o) {
				return false
			}
		}
		return true
	}, nil
}

// Filtered are the orbs that filters ask for.
func (r *Runtime) Filtered(filters []string) ([]Orb, error) {
	matches, err := orbFilter(filters)
	if err != nil {
		return nil, err
	}
	all, err := r.List()
	if err != nil {
		return nil, err
	}
	found := []Orb{}
	for _, o := range all {
		if matches(o) {
			found = append(found, o)
		}
	}
	return found, nil
}

// Pruned says which orbs were deleted, or with a dry run would be.
type Pruned struct {
	Orbs []string `json:"orbs" about:"Their names."`
}

// Prune deletes the orbs that are stopped, and match the filters too.
func (r *Runtime) Prune(filters []string, dryRun bool) (Pruned, error) {
	found, err := r.Filtered(append([]string{"state=stopped"}, filters...))
	if err != nil {
		return Pruned{}, err
	}
	pruned := Pruned{Orbs: []string{}}
	for _, o := range found {
		if !dryRun {
			if err := r.Destroy(o.Name, false); err != nil {
				return pruned, fmt.Errorf("%s: %w (deleted before: %s)", o.Name, err, strings.Join(pruned.Orbs, " "))
			}
		}
		pruned.Orbs = append(pruned.Orbs, o.Name)
	}
	return pruned, nil
}
