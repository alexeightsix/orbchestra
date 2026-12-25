package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alexeightsix/orbchestra/runtime"
)

// ui is a client of the API like any other. Only the main loop touches it: what takes time
// runs beside it and sends back what to do with the result.
type ui struct {
	term     *terminal
	readOnly bool // `orbs stats -f`
	noColor  bool
	width    int
	height   int
	after    chan func()
	look     chan struct{} // now, not in a second
	quitting bool

	loaded bool
	err    string // why there is no list
	orbs   []runtime.Orb
	pool   *runtime.Pool
	at     int // the selected orb
	top    int // the first one shown

	// At most one of these is open, over the list or the settings.
	prompt  *prompt
	confirm *confirm
	opening string // the orb whose shell is being opened
	message string
	bad     bool // the message is an error

	page     *page
	settings *settingsPage
}

type prompt struct {
	label, verb string
	text        []rune
	hint        string // what an empty text means
	at          int
	sending     bool
	// send returns what to do in the main loop when it went well.
	send func(text string) (func(), error)
}

type confirm struct {
	question string
	yes      func()
}

// page is text to scroll: the help or a log.
type page struct {
	title string
	orb   string // whose log it is
	lines []string
	top   int
	end   bool // stay at the end as it grows
}

type settingsPage struct {
	all     []runtime.Setting
	at, top int
	err     string
}

// Two digits are a colour, one is not.
const (
	bold, dim, reverse                    = "1", "2", "7"
	red, green, yellow, cyan, grey string = "31", "32", "33", "36", "90"
)

type span struct{ style, text string }

// render is the only way to the screen for text from elsewhere.
func (u *ui) render(width int, spans ...span) string {
	var line strings.Builder
	for _, s := range spans {
		text := short(plain(s.text), width)
		width -= textWidth(text)
		if text == "" {
			continue
		}
		if s.style == "" || u.noColor && len(s.style) == 2 {
			line.WriteString(text)
		} else {
			line.WriteString("\033[" + s.style + "m" + text + "\033[0m")
		}
	}
	return line.String()
}

// fullScreen is the UI, or the part of it that only shows.
func fullScreen(readOnly bool) error {
	t, err := openTerminal()
	if err != nil {
		return err
	}
	defer t.leave() // also when it panics
	u := &ui{term: t, readOnly: readOnly, noColor: os.Getenv("NO_COLOR") != "",
		after: make(chan func()), look: make(chan struct{}, 1)}
	u.width, u.height = t.size()
	t.start(u.watch)
	for !u.quitting {
		t.show(u.draw())
		select {
		case key := <-t.keys:
			u.key(key)
		case then := <-u.after:
			then()
		case <-t.resized:
			u.width, u.height = t.size()
			t.shown = ""
		case <-t.quit:
			return nil
		case p := <-t.failed:
			panic(p)
		}
	}
	return nil
}

// watch keeps asking for the orbs and the pool.
func (u *ui) watch() {
	for {
		var orbs []runtime.Orb
		var pool *runtime.Pool
		err := call("GET", "/v1/orbs", nil, &orbs)
		if err == nil {
			err = call("GET", "/v1/pool", nil, &pool)
		}
		u.after <- func() { u.loadedOrbs(orbs, pool, err) }
		select {
		case <-u.look:
		case <-time.After(time.Second):
		}
	}
}

func (u *ui) loadedOrbs(orbs []runtime.Orb, pool *runtime.Pool, err error) {
	selected := u.selected().Name
	u.loaded, u.err, u.orbs, u.pool = true, "", orbs, pool
	if err != nil {
		u.err = err.Error()
	}
	if len(orbs) > 0 { // keep the place while the daemon is away
		u.selectOrb(selected)
	}
	if u.page != nil && u.page.orb != "" {
		u.loadLog(u.page)
	}
	if u.settings != nil {
		u.loadSettings()
	}
}

func (u *ui) lookNow() {
	select {
	case u.look <- struct{}{}:
	default:
	}
}

func (u *ui) selected() runtime.Orb {
	if u.at < len(u.orbs) {
		return u.orbs[u.at]
	}
	return runtime.Orb{}
}

func (u *ui) selectOrb(name string) {
	if i := slices.IndexFunc(u.orbs, func(o runtime.Orb) bool { return o.Name == name }); i >= 0 {
		u.at = i
	}
	u.at = min(max(u.at, 0), max(len(u.orbs)-1, 0))
}

// background runs work beside the main loop, and what it returns in it.
func (u *ui) background(work func() func()) {
	u.term.start(func() { u.after <- work() })
}

func (u *ui) say(message string)  { u.message, u.bad = message, false }
func (u *ui) fail(message string) { u.message, u.bad = message, true }

// act asks the API for something, says so meanwhile, and shows what went wrong.
func (u *ui) act(doing, method, path string) {
	u.say(doing)
	u.background(func() func() {
		err := call(method, path, nil, nil)
		return func() {
			if err != nil {
				u.fail(err.Error())
			} else if u.message == doing {
				u.message = ""
			}
			u.lookNow()
		}
	})
	u.lookNow()
}

// change is for what is quick: it only says what went wrong.
func (u *ui) change(method, path string, body any) {
	u.background(func() func() {
		err := call(method, path, body, nil)
		return func() {
			if err != nil {
				u.fail(err.Error())
			}
			u.lookNow()
		}
	})
}

func orbPath(name string) string { return "/v1/orbs/" + url.PathEscape(name) }

func (u *ui) key(key string) {
	if key == "ctrl+c" {
		u.quitting = true
		return
	}
	if u.prompt != nil {
		u.promptKey(key)
		return
	}
	if strings.HasPrefix(key, pasted) {
		return // it isn't meant as keys
	}
	if u.opening != "" {
		switch key {
		case "q":
			u.quitting = true
		case "esc":
			u.opening, u.message = "", ""
		}
		return
	}
	u.message = ""
	if c := u.confirm; c != nil {
		u.confirm = nil
		if key == "y" || key == "Y" {
			c.yes()
		}
		return
	}
	switch {
	case u.page != nil:
		u.pageKey(key)
	case u.settings != nil:
		u.settingsKey(key)
	default:
		u.listKey(key)
	}
}

// moved is where a key takes the selection or the page; it stays where it was for others.
func moved(key string, at, rows, last int) int {
	switch key {
	case "up", "k":
		at--
	case "down", "j":
		at++
	case "pgup":
		at -= max(rows-1, 1)
	case "pgdn", " ":
		at += max(rows-1, 1)
	case "home", "g":
		at = 0
	case "end", "G":
		at = last
	}
	return max(min(at, last), 0)
}

func (u *ui) listKey(key string) {
	if u.readOnly {
		if key == "q" || key == "esc" {
			u.quitting = true
		}
		u.top = moved(key, u.top, u.height, len(u.orbs)) // drawList knows the end
		return
	}
	u.at = moved(key, u.at, u.height-4, len(u.orbs)-1)
	o := u.selected()
	switch key {
	case "q":
		u.quitting = true
	case "?":
		u.page = &page{title: "Help", lines: strings.Split(help, "\n")}
	case "c":
		u.settings = &settingsPage{}
		u.loadSettings()
	case "p":
		u.ask("Prompt of base, "+strings.Join(runtime.Providers, ", ")+": ", "edit", "base", func(which string) (func(), error) {
			args := []string{"prompt", "edit"}
			if which != "base" {
				args = append(args, "--for", which)
				if err := call("GET", "/v1/prompt/"+url.PathEscape(which), nil, nil); err != nil {
					return nil, err
				}
			}
			return func() { u.lendTo(args) }, nil
		})
	case "n":
		u.ask("New orb, name: ", "create", "", func(name string) (func(), error) {
			var made runtime.Orb
			err := call("POST", "/v1/orbs", map[string]string{"name": name}, &made)
			return func() { u.include(made, "") }, err
		})
		p := u.prompt
		u.background(func() func() {
			var free struct{ Name string }
			err := call("GET", "/v1/name", nil, &free)
			return func() {
				if err == nil { // without it, an empty name gets one too
					p.hint = free.Name
				}
			}
		})
	}
	if o.Name == "" {
		return
	}
	switch key {
	case "enter":
		u.open(o.Name)
	case "r":
		u.ask("Rename "+o.Name+" to: ", "rename", o.Name, func(name string) (func(), error) {
			var renamed runtime.Orb
			err := call("PATCH", orbPath(o.Name), map[string]string{"name": name}, &renamed)
			return func() { u.include(renamed, o.Name) }, err
		})
	case "s":
		if o.State == "running" {
			u.act("Stopping "+o.Name+"…", "POST", orbPath(o.Name)+"/stop")
		} else {
			u.act("Starting "+o.Name+"…", "POST", orbPath(o.Name)+"/start")
		}
	case "P":
		next := map[string]string{"normal": "high", "high": "low", "low": "normal"}[o.Priority]
		u.change("POST", orbPath(o.Name)+"/priority", map[string]string{"priority": next})
	case "m":
		if o.GCLeft > 0 {
			u.change("DELETE", orbPath(o.Name)+"/gc", nil)
		} else {
			u.change("POST", orbPath(o.Name)+"/gc", nil)
		}
	case "u":
		u.act("Updating "+o.Name+"…", "POST", orbPath(o.Name)+"/update")
	case "l":
		u.page = &page{title: "Log of " + o.Name, orb: o.Name, end: true}
		u.loadLog(u.page)
	case "d":
		u.confirm = &confirm{"Destroy " + o.Name + " and everything in it? y/N", func() {
			u.act("Destroying "+o.Name+"…", "DELETE", orbPath(o.Name)+"?force=true")
		}}
	}
}

// include selects a new or renamed orb at once, before the next look finds it.
func (u *ui) include(o runtime.Orb, instead string) {
	u.orbs = slices.DeleteFunc(u.orbs, func(old runtime.Orb) bool { return old.Name == instead || old.Name == o.Name })
	u.orbs = append(u.orbs, o)
	slices.SortFunc(u.orbs, func(a, b runtime.Orb) int { return strings.Compare(a.Name, b.Name) })
	u.selectOrb(o.Name)
	u.lookNow()
}

// open gives the terminal to the orb's shell, or runs the program in ORBS_OPEN, which has
// its own place for that, with the orb's name.
func (u *ui) open(name string) {
	doing := "Opening " + name + "…"
	u.say(doing)
	if program := os.Getenv("ORBS_OPEN"); program != "" {
		u.background(func() func() {
			var output bytes.Buffer
			command := exec.Command(program, name)
			command.Stderr = &output
			command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // it may outlive this terminal
			err := command.Run()
			return func() {
				if err == nil {
					if u.message == doing {
						u.message = ""
					}
					return
				}
				reason := strings.Join(plainLines(output.String()), " ")
				if reason == "" {
					reason = err.Error()
				}
				u.fail("Opening " + name + " failed: " + reason)
			}
		})
		return
	}
	u.opening = name
	u.background(func() func() {
		var answer struct{ Argv []string }
		err := call("POST", orbPath(name)+"/attach", nil, &answer)
		if err == nil && len(answer.Argv) == 0 {
			err = fmt.Errorf("the daemon gave no command to open %s", name)
		}
		return func() {
			if u.opening != name {
				return // given up
			}
			u.opening, u.message = "", ""
			if err != nil {
				u.fail(err.Error())
				return
			}
			began := time.Now()
			err := u.term.lend(answer.Argv)
			u.width, u.height = u.term.size()
			if err != nil && time.Since(began) < 3*time.Second { // later it is what the last command ended with
				u.fail("The shell of " + name + " ended at once: " + err.Error())
			}
			u.lookNow()
		}
	})
}

// lendTo gives the terminal to another command of orbs.
func (u *ui) lendTo(args []string) {
	self, err := os.Executable()
	if err == nil {
		// What went wrong would be gone with the screen.
		script := `"$0" "$@" || { echo "Press Enter."; read -r _; }`
		err = u.term.lend(append([]string{"sh", "-c", script, self}, args...))
		u.width, u.height = u.term.size()
	}
	if err != nil {
		u.fail(err.Error())
	}
}

func (u *ui) ask(label, verb, text string, send func(string) (func(), error)) {
	u.prompt = &prompt{label: label, verb: verb, text: []rune(text), at: len([]rune(text)), send: send}
}

func (u *ui) promptKey(key string) {
	p := u.prompt
	if key == "esc" {
		u.prompt, u.message = nil, ""
		return
	}
	if p.sending {
		return
	}
	u.message = ""
	switch key {
	case "enter":
		p.sending = true
		text := cmp.Or(string(p.text), p.hint)
		u.background(func() func() {
			then, err := p.send(text)
			return func() {
				p.sending = false
				if u.prompt != p {
					u.lookNow()
					return
				}
				if err != nil {
					u.fail(err.Error())
					return
				}
				u.prompt = nil
				then()
			}
		})
	case "left":
		p.at = max(p.at-1, 0)
	case "right":
		p.at = min(p.at+1, len(p.text))
	case "home":
		p.at = 0
	case "end":
		p.at = len(p.text)
	case "ctrl+u":
		p.text, p.at = p.text[p.at:], 0
	case "backspace":
		if p.at > 0 {
			p.at--
			p.text = slices.Delete(p.text, p.at, p.at+1)
		}
	case "delete":
		if p.at < len(p.text) {
			p.text = slices.Delete(p.text, p.at, p.at+1)
		}
	case "up", "down", "pgup", "pgdn":
	default:
		if text, ok := strings.CutPrefix(key, pasted); ok {
			key = strings.TrimSpace(plain(text))
		}
		p.text = slices.Insert(p.text, p.at, []rune(key)...)
		p.at += len([]rune(key))
	}
}

func (u *ui) loadLog(p *page) {
	u.background(func() func() {
		var log strings.Builder
		err := copyTo(&log, orbPath(p.orb)+"/logs")
		lines := plainLines(log.String())
		return func() {
			if err != nil {
				u.fail(err.Error())
				return
			}
			p.lines = lines
		}
	})
}

func (u *ui) pageKey(key string) {
	switch p := u.page; key {
	case "q", "esc", "l", "?":
		u.page = nil
	default:
		rows, all := u.height-3, len(p.wrapped(u.width-1))
		p.top = moved(key, p.top, rows, max(all-rows, 0))
		p.end = p.orb != "" && p.top >= all-rows
	}
}

func (p *page) wrapped(width int) (lines []string) {
	for _, line := range p.lines {
		lines = append(lines, wrap(line, width)...)
	}
	return lines
}

func (u *ui) loadSettings() {
	u.background(func() func() {
		var all []runtime.Setting
		err := call("GET", "/v1/config", nil, &all)
		return func() {
			s := u.settings
			if s == nil {
				return
			}
			key := s.selected().Key
			if s.err = ""; err != nil {
				s.err = err.Error()
			}
			s.all = all
			s.selectKey(key)
		}
	})
}

func (s *settingsPage) selected() runtime.Setting {
	if s.at < len(s.all) {
		return s.all[s.at]
	}
	return runtime.Setting{}
}

func (s *settingsPage) selectKey(key string) {
	if i := slices.IndexFunc(s.all, func(s runtime.Setting) bool { return s.Key == key }); i >= 0 {
		s.at = i
	}
	if len(s.all) > 0 {
		s.at = min(s.at, len(s.all)-1)
	}
}

func (u *ui) settingsKey(key string) {
	page := u.settings
	page.at = moved(key, page.at, u.height-6, len(page.all)-1)
	s := page.selected()
	switch key {
	case "q", "esc", "c":
		u.settings = nil
	case "enter":
		switch s.Type {
		case "":
		case "bool":
			on, _ := s.Value.(bool)
			u.set(s.Key, !on)
		case "table":
			u.ask(s.Key+", add: ", "next", "", func(name string) (func(), error) {
				if name == "" {
					return nil, fmt.Errorf("type what to add to %s", s.Key)
				}
				return func() { u.edit(s.Key+"."+strconv.Quote(name), "", nil) }, nil
			})
		default:
			u.edit(s.Key, valueText(s.Value), s.Choices)
		}
	case "x":
		if s.Type == "table" {
			u.say("Remove its lines below, one by one.")
		} else if s.Type != "" {
			u.set(s.Key, nil)
		}
	}
}

func (u *ui) edit(key, value string, choices []string) {
	label := key
	if len(choices) > 0 {
		label += " (" + strings.Join(choices, ", ") + ")"
	}
	u.ask(label+": ", "save", value, func(text string) (func(), error) {
		err := patch(key, text)
		return func() { u.loadSettings() }, err
	})
}

func patch(key string, value any) error {
	return call("PATCH", "/v1/config", map[string]any{"key": key, "value": value}, nil)
}

func (u *ui) set(key string, value any) {
	u.background(func() func() {
		err := patch(key, value)
		return func() {
			if err != nil {
				u.fail(err.Error())
			}
			u.loadSettings()
		}
	})
}

// valueText is a setting's value as it can be typed.
func valueText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	var text bytes.Buffer
	encoder := json.NewEncoder(&text)
	encoder.SetEscapeHTML(false)
	encoder.Encode(value)
	return strings.TrimSpace(text.String())
}

const help = `up down j k      select an orb
Enter            open its shell; it goes on when you leave it
n                new orb
r                rename
s                start or stop
u                update: apply the flake as it is now
l                its log
d                destroy it and everything in it, after a question
m                mark it, or not: it is destroyed in an hour (orbs gc)
P                its priority: high, low, normal ("orbs priority --for" can give it an end)
c                settings
p                the prompt that agents in orbs get, in your editor
q Ctrl+C         quit

CPU and memory: solid is in use, light may still be taken, dots are for others.
A state with ! means that what was last done to the orb failed.
In a log: up, down, PgUp, PgDn, g and G to move, Esc to go back.`

// draw is the whole screen. The last column stays empty: clearing the rest of a line
// would take the character in it.
func (u *ui) draw() (lines []string) {
	width, height := max(u.width-1, 1), max(u.height, 1)
	switch {
	case u.page != nil:
		lines = u.drawPage(width, height)
	case u.settings != nil:
		lines = u.drawSettings(width, height)
	default:
		lines = u.drawList(width, height)
	}
	return lines[max(len(lines)-height, 0):] // when it is too short, the end matters most
}

func (u *ui) drawPage(width, height int) []string {
	p := u.page
	foot := u.footer(width, height)
	all, rows := p.wrapped(width), max(height-2-len(foot), 0)
	if p.end {
		p.top = len(all)
	}
	p.top = min(p.top, max(len(all)-rows, 0))
	lines := []string{u.render(width, span{bold, p.title}), ""}
	for _, line := range all[p.top:min(p.top+rows, len(all))] {
		lines = append(lines, u.render(width, span{"", line}))
	}
	return append(fill(lines, height-len(foot)), foot...)
}

func (u *ui) drawSettings(width, height int) []string {
	p := u.settings
	lines := []string{u.render(width, span{bold, "Settings"}), ""}
	if p.err != "" {
		for _, line := range wrap(plain(p.err), width) {
			lines = append(lines, u.render(width, span{red, line}))
		}
	}
	key := 0
	for _, s := range p.all {
		key = max(key, textWidth(plain(s.Key)))
	}
	key = min(key, width/2)
	foot := u.footer(width, height)
	rows := max(height-len(lines)-len(foot), 0)
	p.top = scrolled(p.top, p.at, rows, len(p.all))
	for i, s := range p.all[p.top:min(p.top+rows, len(p.all))] {
		mark, style := "  ", ""
		if p.top+i == p.at {
			mark, style = "▸ ", reverse
		}
		value, note := valueText(s.Value), ""
		if value == "" {
			value = "(empty)"
		}
		if !s.Set {
			note = "  default"
		}
		room := max(width-2-key-2-textWidth(note), 0)
		lines = append(lines, u.render(width, span{bold, mark}, span{style, pad(plain(s.Key), key)},
			span{"", "  " + short(plain(value), room)}, span{dim, note}))
	}
	return append(fill(lines, height-len(foot)), foot...)
}

func fill(lines []string, height int) []string {
	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines
}

// footer is what was asked or happened, or more about what is selected, and the keys.
func (u *ui) footer(width, height int) []string {
	var lines []string
	add := func(style, text string) {
		found := wrap(plain(text), width)
		if most := max(height/3, 1); len(found) > most {
			found = append(found[:most-1], short(strings.Join(found[most-1:], " "), width-1))
		}
		for _, line := range found {
			lines = append(lines, u.render(width, span{style, line}))
		}
	}
	if u.message != "" && u.bad {
		add(red, u.message)
	} else if u.message != "" {
		add(yellow, u.message)
	}
	o := u.selected()
	switch {
	case u.prompt != nil:
		lines = append(lines, u.drawPrompt(width))
	case u.confirm != nil:
		add(bold, u.confirm.question)
	case u.message != "" || u.page != nil:
	case u.settings != nil:
		s := u.settings.selected()
		about := s.Description
		if s.Set && valueText(s.Default) != "" && s.Type != "table" {
			about += " Default: " + valueText(s.Default)
		}
		add(dim, about)
	case o.State == "failed":
		add(red, o.Name+" failed: "+o.Error+" (l shows the log)")
	case o.Error != "":
		add(red, o.Name+": "+o.Error+" (l shows the log)")
	case o.State == "login" && o.URL != "":
		add(cyan, "To put "+o.Name+" on Tailscale, open "+o.URL)
	case progress(o) != "":
		add(yellow, o.Name+": "+progress(o))
	}
	if height > 8 {
		lines = append([]string{""}, lines...)
	}
	return append(lines, u.keyLine(width))
}

func (u *ui) drawPrompt(width int) string {
	p := u.prompt
	label := short(plain(p.label), width*2/3)
	// Only the part around the cursor when it is too long.
	from := 0
	for textWidth(string(p.text[from:p.at])) > max(width-textWidth(label)-1, 0) {
		from++
	}
	under, rest := " ", ""
	if p.at < len(p.text) {
		under, rest = string(p.text[p.at]), string(p.text[p.at+1:])
	}
	if hint := []rune(p.hint); len(p.text) == 0 && len(hint) > 0 {
		return u.render(width, span{bold, label}, span{reverse, string(hint[0])}, span{dim, string(hint[1:])})
	}
	return u.render(width, span{bold, label}, span{"", string(p.text[from:p.at])}, span{reverse, under}, span{"", rest})
}

func (u *ui) keyLine(width int) string {
	var keys, last [][2]string
	switch {
	case u.prompt != nil && u.prompt.sending:
		last = [][2]string{{"esc", "don't wait"}}
	case u.prompt != nil:
		last = [][2]string{{"enter", u.prompt.verb}, {"esc", "cancel"}}
	case u.confirm != nil:
		last = [][2]string{{"y", "yes"}, {"any other key", "no"}}
	case u.opening != "":
		last = [][2]string{{"esc", "cancel"}}
	case u.page != nil:
		keys, last = [][2]string{{"↑↓ PgUp PgDn g G", "move"}}, [][2]string{{"esc", "back"}}
	case u.settings != nil:
		enter := "edit"
		switch u.settings.selected().Type {
		case "table":
			enter = "add"
		case "bool":
			enter = "switch"
		}
		keys, last = [][2]string{{"enter", enter}, {"x", "back to the default"}}, [][2]string{{"esc", "back"}}
	default:
		keys, last = [][2]string{{"n", "new"}}, [][2]string{{"?", "help"}, {"q", "quit"}}
		if o := u.selected(); o.Name != "" {
			s := "start"
			if o.State == "running" {
				s = "stop"
			}
			keys = [][2]string{{"enter", "shell"}, {"n", "new"}, {"d", "destroy"}, {"s", s}, {"l", "log"}, {"r", "rename"}, {"u", "update"}, {"P", "priority"}, {"m", "gc"}}
		}
		keys = append(keys, [2]string{"c", "settings"}, [2]string{"p", "prompt"})
	}
	size := func(keys [][2]string) (n int) {
		for _, k := range keys {
			n += textWidth(k[0]+k[1]) + 3
		}
		return n - 2
	}
	for len(keys) > 0 && size(append(slices.Clone(keys), last...)) > width {
		keys = keys[:len(keys)-1] // the help has all
	}
	var line []span
	for i, k := range append(slices.Clone(keys), last...) {
		if i > 0 {
			line = append(line, span{"", "  "})
		}
		line = append(line, span{bold, k[0]}, span{dim, " " + k[1]})
	}
	return u.render(width, line...)
}
