package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/alexeightsix/orbchestra/runtime"
)

// The list of orbs, with what each one uses and may use: all of `orbs stats -f`, and the main
// screen of the UI.

func (u *ui) drawList(width, height int) []string {
	name := 4
	for _, o := range u.orbs {
		name = max(name, textWidth(plain(o.Name)))
	}
	name = min(name, max(10, width/3))
	const state = 10
	marks := 0 // only there if an orb has one
	for _, o := range u.orbs {
		if text := marksOf(o); text != "" {
			marks = max(marks, len(text)+1)
		}
	}
	bars := (width - 2 - name - 2 - state - 1 - marks - 38) / 2
	if bars = min(bars, 30); bars < 4 {
		bars = 0 // only the numbers
	}

	var head []string
	if u.pool != nil {
		var all runtime.Usage
		for _, m := range u.pool.Machines {
			all.Cores += m.Cores
			all.Memory += m.Memory
			all.Load += m.Load
		}
		all.MaxCores, all.MaxMemory = float64(u.pool.Cores), u.pool.Memory
		count := fmt.Sprintf("%d orbs", len(u.orbs))
		if len(u.orbs) == 1 {
			count = "1 orb"
		}
		line := []span{{bold, "  " + pad("Pool", name) + "  "}, {"", pad(count, state) + " " + pad("", marks)}}
		note := ""
		if u.pool.Busy != "" {
			note = "  Fewer cores while " + u.pool.Busy + " is open"
		}
		if u.pool.Disk.Warning != "" {
			note = "  " + u.pool.Disk.Warning
		}
		head = []string{u.render(width, append(line, usageOf(all, u.pool, bars)...)...), u.render(width, span{dim, note})}
	}

	var foot []string
	if !u.readOnly {
		foot = u.footer(width, height)
	}
	if u.err != "" {
		for _, line := range wrap(plain(u.err), width) {
			head = append(head, u.render(width, span{red, line}))
		}
	} else if len(u.orbs) == 0 && u.loaded {
		text := "No orbs yet."
		if !u.readOnly {
			text = "No orbs yet. Press n to make one."
		}
		head = append(head, u.render(width, span{"", text}))
	}
	if height-len(foot)-len(head) < 1 && len(u.orbs) > 0 {
		head = nil
	}

	rows := max(height-len(foot)-len(head), 0)
	if u.readOnly {
		u.top = min(max(u.top, 0), max(len(u.orbs)-rows, 0))
	} else {
		u.top = scrolled(u.top, u.at, rows, len(u.orbs))
	}
	end := min(u.top+rows, len(u.orbs))
	if rows < len(u.orbs) && len(head) == 2 && u.pool.Busy == "" && u.pool.Disk.Warning == "" {
		head[1] = u.render(width, span{dim, fmt.Sprintf("  %d to %d of %d", u.top+1, end, len(u.orbs))})
	}
	lines := head
	for i, o := range u.orbs[u.top:end] {
		mark, style := "  ", ""
		if !u.readOnly && u.top+i == u.at {
			mark, style = "▸ ", reverse
		}
		text := o.State
		if o.Error != "" && o.State != "failed" {
			text += "!" // what was last done to it failed
		}
		line := []span{{bold, mark}, {style, pad(plain(o.Name), name)}, {"", "  "}, {stateStyle(o), pad(plain(text), state)}, {"", " "}, {yellow, pad(marksOf(o), marks)}}
		if about := progress(o); about != "" {
			line = append(line, span{stateStyle(o), about})
		} else if u.pool != nil {
			if m, ok := u.pool.Machines[o.Name]; ok {
				line = append(line, usageOf(m, u.pool, bars)...)
			}
		}
		lines = append(lines, u.render(width, line...))
	}
	for len(lines) < height-len(foot) {
		lines = append(lines, "")
	}
	return append(lines, foot...)
}

// marksOf is an orb's priority, if that isn't normal, and when it is destroyed.
func marksOf(o runtime.Orb) string {
	text := marked(o)
	if o.Priority != "normal" {
		text = strings.TrimSpace(timed(o.Priority, o.PriorityLeft) + " " + text)
	}
	return text
}

// progress is what there is to say about an orb that isn't simply running or stopped.
func progress(o runtime.Orb) string {
	switch {
	case o.State == "failed":
		return o.Error
	case o.State == "login" && o.URL != "":
		return "open " + o.URL
	case o.State != "running" && o.State != "stopped" && len(o.Log) > 0:
		lines := plainLines(o.Log[len(o.Log)-1])
		return lines[len(lines)-1]
	}
	return ""
}

func stateStyle(o runtime.Orb) string {
	switch {
	case o.State == "failed" || o.Error != "":
		return red
	case o.State == "running":
		return green
	case o.State == "stopped":
		return dim
	case o.State == "login":
		return cyan
	}
	return yellow
}

func usageOf(m runtime.Usage, pool *runtime.Pool, bars int) []span {
	const gb = 1024
	line := bar(m.Cores, m.MaxCores, float64(pool.Cores), bars)
	line = append(line, span{"", fmt.Sprintf("%4.1f/%-4g  ", m.Cores, m.MaxCores)})
	line = append(line, bar(float64(m.Memory), float64(m.MaxMemory), float64(pool.Memory), bars)...)
	return append(line, span{"", fmt.Sprintf("%4.1f/%.1f GB  load %.1f", float64(m.Memory)/gb, float64(m.MaxMemory)/gb, m.Load)})
}

// bar is solid for what is in use and light for what may still be taken.
func bar(used, limit, total float64, width int) []span {
	if width == 0 || total <= 0 {
		return nil
	}
	a := min(width, max(0, int(math.Round(used/total*float64(width)))))
	b := min(width, max(a, int(math.Round(limit/total*float64(width)))))
	return []span{{cyan, strings.Repeat("█", a)},
		{grey, strings.Repeat("▒", b-a) + strings.Repeat("·", width-b)}, {"", " "}}
}

// scrolled moves the first row shown as little as is needed to show the selected one.
func scrolled(top, selected, rows, all int) int {
	top = min(top, max(all-rows, 0), selected)
	return max(top, selected-max(rows, 1)+1, 0)
}
