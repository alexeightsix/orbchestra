package main

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/alexeightsix/orbchestra/runtime"
)

var ours = regexp.MustCompile("\x1b\\[[0-9]*m")

// Whatever the size and the text from elsewhere, a frame fits and only has our own colours.
func TestDraw(t *testing.T) {
	pool := &runtime.Pool{Cores: 10, Memory: 49152, Machines: map[string]runtime.Usage{}}
	orbs := []runtime.Orb{
		{Name: "orb-bad", State: "failed", Error: "no\x1b]0;title\x07 \x1b[2Jspace\r\n\u009b31m 漢字漢字漢字漢字漢字漢字漢字漢字"},
		{Name: "orb-link", State: "login", URL: "https://login.example/a/1"},
		{Name: "orb-new", State: "creating", Log: []string{"10%\r50%\x1b[K building 🚀"}},
	}
	for i := range 30 {
		name := fmt.Sprintf("orb-%02d", i)
		orbs = append(orbs, runtime.Orb{Name: name, State: "running"})
		pool.Machines[name] = runtime.Usage{Cores: 1.5, Memory: 2048, MaxCores: 4, MaxMemory: 8192}
	}
	settings := &settingsPage{all: []runtime.Setting{{Key: "copy.\"~/\x1b[2J漢\"", Type: "string", Value: "漢\x1b[2J", Set: true}}}
	for _, u := range []*ui{
		{}, {loaded: true}, {loaded: true, err: "the daemon isn't running"},
		{loaded: true, readOnly: true, orbs: orbs, pool: pool},
		{loaded: true, orbs: orbs, pool: pool},
		{loaded: true, orbs: orbs, pool: pool, at: len(orbs) - 1, message: strings.Repeat("wide 漢 ", 99), bad: true},
		{loaded: true, orbs: orbs, pool: pool, prompt: &prompt{label: "New: ", text: []rune(strings.Repeat("漢a", 60)), at: 100}},
		{loaded: true, orbs: orbs, pool: pool, confirm: &confirm{question: "Destroy it? y/N"}},
		{loaded: true, page: &page{title: "Log", orb: "orb-bad", end: true, lines: plainLines(strings.Repeat("a \x1b[31m漢字 long line\n", 50))}},
		{loaded: true, settings: settings},
	} {
		for _, u.width = range []int{1, 2, 5, 20, 45, 80, 100, 250} {
			for _, u.height = range []int{1, 2, 3, 6, 30} {
				lines := u.draw()
				if len(lines) > u.height {
					t.Fatalf("%d lines in %d", len(lines), u.height)
				}
				for _, line := range lines {
					line = ours.ReplaceAllString(line, "")
					if plain(line) != line || textWidth(line) >= max(u.width, 2) {
						t.Fatalf("%dx%d: %q", u.width, u.height, line)
					}
				}
			}
		}
	}

	u := &ui{loaded: true, noColor: true, orbs: orbs, pool: pool, at: len(orbs) - 1, width: 100, height: 12}
	screen := strings.Join(u.draw(), "\n")
	for _, want := range []string{"▸ ", "orb-29", "45.0/10", "▒", "enter", "quit"} {
		if !strings.Contains(screen, want) {
			t.Errorf("no %q in\n%s", want, screen)
		}
	}
	if regexp.MustCompile("\x1b\\[[39][0-9]m").MatchString(screen) {
		t.Error("colours with NO_COLOR")
	}
	u.loadedOrbs(nil, nil, errors.New("gone"))
	u.loadedOrbs(orbs, pool, nil)
	if strings.Contains(strings.Join(u.draw(), "\n"), "gone") {
		t.Error("an old error is still shown")
	}
}

func TestParseKeys(t *testing.T) {
	for _, c := range []struct {
		in    string
		final bool
		keys  []string
		rest  string
	}{
		{"j\x1b[A\x1bOB\r\x03", false, []string{"j", "up", "down", "enter", "ctrl+c"}, ""},
		{"\x1b", false, nil, "\x1b"},
		{"\x1b", true, []string{"esc"}, ""},
		{"\x1b\x1b[A", false, []string{"esc", "up"}, ""},
		{"é\xe6", false, []string{"é"}, "\xe6"},
		{"\x1b[200~dy\r\x1b[201~n", false, []string{pasted + "dy\r", "n"}, ""},
		{"\x1b[200~dy", false, nil, "\x1b[200~dy"},
		{"\x1bd\x1b[1;5A", false, nil, ""},
	} {
		keys, rest := parseKeys([]byte(c.in), c.final)
		if !reflect.DeepEqual(keys, c.keys) || string(rest) != c.rest {
			t.Errorf("%q: %q, %q", c.in, keys, rest)
		}
	}
}
