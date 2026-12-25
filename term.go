package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

// terminal is the screen while a full-screen view has it.
type terminal struct {
	saved   string     // what stty has to put back
	shown   string     // the last frame
	reading sync.Mutex // held by who may read the keyboard
	keys    chan string
	quit    chan os.Signal
	resized chan os.Signal
	failed  chan any // a panic elsewhere, for the main loop, which puts the screen right
}

// start runs work beside the main loop.
func (t *terminal) start(work func()) {
	go func() {
		defer func() {
			if p := recover(); p != nil {
				t.failed <- p
			}
		}()
		work()
	}()
}

func stty(file *os.File, args ...string) (string, error) {
	command := exec.Command("stty", args...)
	command.Stdin = file
	out, err := command.Output()
	return strings.TrimSpace(string(out)), err
}

func isTerminal(file *os.File) bool {
	_, err := stty(file, "-g")
	return err == nil
}

func openTerminal() (*terminal, error) {
	saved, err := stty(os.Stdin, "-g")
	if err != nil || !isTerminal(os.Stdout) {
		return nil, errors.New("this needs a terminal")
	}
	t := &terminal{saved: saved, keys: make(chan string), failed: make(chan any),
		quit: make(chan os.Signal, 4), resized: make(chan os.Signal, 1)}
	signal.Notify(t.quit, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	signal.Notify(t.resized, syscall.SIGWINCH)
	if err := t.enter(); err != nil {
		t.leave()
		return nil, err
	}
	t.start(t.read)
	return t, nil
}

func (t *terminal) enter() error {
	t.shown = ""
	// A read ends after 0.1s without a key, so the keyboard can be handed to another program.
	if _, err := stty(os.Stdin, "raw", "-echo", "min", "0", "time", "1"); err != nil {
		return err
	}
	// The other screen, no cursor, no wrapping, and pasted text marked as such.
	fmt.Print("\033[?1049h\033[?25l\033[?7l\033[?2004h")
	return nil
}

func (t *terminal) leave() {
	fmt.Print("\033[0m\033[?2004l\033[?7h\033[?25h\033[?1049l")
	stty(os.Stdin, t.saved)
}

func (t *terminal) size() (width, height int) {
	out, _ := stty(os.Stdin, "size")
	if fmt.Sscan(out, &height, &width); width < 1 || height < 1 {
		return 80, 24
	}
	return width, height
}

// show draws only when something changed, so text on the screen can be selected.
func (t *terminal) show(lines []string) {
	var frame strings.Builder
	for i, line := range lines {
		fmt.Fprintf(&frame, "\033[%d;1H%s\033[K", i+1, line)
	}
	if text := frame.String() + "\033[J"; text != t.shown {
		t.shown = text
		fmt.Print(text)
	}
}

// lend gives the terminal to a program until that ends. A signal to quit ends it too.
func (t *terminal) lend(argv []string) error {
	t.reading.Lock()
	defer t.reading.Unlock()
	t.leave()
	command := exec.Command(argv[0], argv[1:]...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := command.Start()
	if err == nil {
		ended := make(chan error, 1)
		go func() { ended <- command.Wait() }()
		var quit os.Signal
		for running := true; running; {
			select {
			case err = <-ended:
				running = false
			case s := <-t.quit:
				if s != os.Interrupt && s != syscall.SIGQUIT { // those are for the program
					quit = s
					command.Process.Signal(s)
					time.AfterFunc(2*time.Second, func() { command.Process.Kill() })
				}
			}
		}
		for len(t.quit) > 0 { // Ctrl+C reached both
			if s := <-t.quit; s != os.Interrupt && s != syscall.SIGQUIT {
				quit = s
			}
		}
		if quit != nil {
			t.quit <- quit
		}
	}
	takeForeground()
	// It may have left these on: the mouse, other key codes.
	const tidy = "\033[?1000l\033[?1002l\033[?1003l\033[?1006l\033[?1004l\033[?1l\033[=0u"
	fmt.Print(tidy)
	if failed := t.enter(); failed != nil {
		return failed
	}
	fmt.Print(tidy)
	return err
}

// takeForeground makes the terminal ours again: a shell that was killed keeps it, and then
// using it would suspend this program.
func takeForeground() {
	signal.Ignore(syscall.SIGTTOU)
	defer signal.Reset(syscall.SIGTTOU)
	group := int32(syscall.Getpgrp())
	syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), syscall.TIOCSPGRP, uintptr(unsafe.Pointer(&group)))
}

func (t *terminal) read() {
	var waiting []byte
	buffer := make([]byte, 1024)
	for {
		t.reading.Lock()
		began := time.Now()
		n, _ := syscall.Read(int(os.Stdin.Fd()), buffer)
		t.reading.Unlock()
		if n <= 0 && time.Since(began) < 50*time.Millisecond {
			time.Sleep(50 * time.Millisecond) // the terminal is gone: a signal follows
		}
		if string(waiting) == "\x1b" && n > 0 && buffer[0] != '[' && buffer[0] != 'O' {
			t.keys <- "esc" // and quickly another key; with Alt they come together
			waiting = nil
		}
		var keys []string
		keys, waiting = parseKeys(append(waiting, buffer[:max(n, 0)]...), n <= 0)
		for _, key := range keys {
			t.keys <- key
		}
	}
}

const pasted = "paste:" // then the text

var named = map[string]string{
	"\r": "enter", "\n": "enter", "\x7f": "backspace", "\b": "backspace",
	"\x03": "ctrl+c", "\x15": "ctrl+u", "\x01": "home", "\x05": "end",
}

var sequence = regexp.MustCompile(`^\x1b(?:\[([0-?]*[ -/]*[@-~])|O([ -~]))`)

var namedSequences = map[string]string{
	"A": "up", "B": "down", "C": "right", "D": "left", "H": "home", "F": "end",
	"1~": "home", "7~": "home", "4~": "end", "8~": "end", "3~": "delete", "5~": "pgup", "6~": "pgdn",
}

// parseKeys splits what the terminal sent. An unfinished end is returned as rest, unless
// nothing followed it (final): an escape byte alone is then the Escape key.
func parseKeys(data []byte, final bool) (keys []string, rest []byte) {
	for len(data) > 0 {
		if text, ok := strings.CutPrefix(string(data), "\x1b[200~"); ok {
			body, next, ended := strings.Cut(text, "\x1b[201~")
			if !ended && !final {
				return keys, data
			}
			keys, data = append(keys, pasted+body), []byte(next)
			continue
		}
		if m := sequence.FindSubmatch(data); m != nil {
			if key := namedSequences[string(m[1])+string(m[2])]; key != "" {
				keys = append(keys, key)
			}
			data = data[len(m[0]):]
			continue
		}
		if data[0] == '\x1b' {
			unfinished := len(data) == 1 || data[1] == '[' || data[1] == 'O'
			switch {
			case unfinished && !final:
				return keys, data
			case len(data) == 1 || data[1] == '\x1b':
				keys, data = append(keys, "esc"), data[1:]
				continue
			case unfinished:
				return keys, nil
			}
			_, n := utf8.DecodeRune(data[1:]) // with Alt: no key here has that
			data = data[1+n:]
			continue
		}
		if !utf8.FullRune(data) && !final {
			return keys, data
		}
		r, n := utf8.DecodeRune(data)
		if key := named[string(data[:n])]; key != "" {
			keys = append(keys, key)
		} else if unicode.IsPrint(r) && r != utf8.RuneError {
			keys = append(keys, string(r))
		}
		data = data[n:]
	}
	return keys, nil
}

var escapes = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b[\]PX^_][^\x07\x1b\n]*(?:\x07|\x1b\\)|\x1b[ -/]*[0-~]`)

// plain is text without anything that a terminal would obey.
func plain(text string) string {
	text = escapes.ReplaceAllString(text, "")
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.In(r, unicode.Cc, unicode.Cf):
			return -1
		}
		return r
	}, text)
}

// plainLines is the same for more than one line. Of a line that was drawn over itself, as
// progress is, only the last state stays.
func plainLines(text string) []string {
	lines := strings.Split(strings.TrimRight(text, "\r\n\t "), "\n")
	for i, line := range lines {
		line = strings.TrimRight(line, "\r")
		lines[i] = plain(line[strings.LastIndex(line, "\r")+1:])
	}
	return lines
}

// wide are the characters that take two columns.
var wide = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x1100, 0x115f, 1}, {0x231a, 0x231b, 1}, {0x23e9, 0x23ec, 1}, {0x25fd, 0x25fe, 1},
		{0x2614, 0x2615, 1}, {0x26a1, 0x26a1, 1}, {0x26d4, 0x26d4, 1}, {0x2705, 0x2705, 1},
		{0x270a, 0x270b, 1}, {0x2728, 0x2728, 1}, {0x274c, 0x274c, 1}, {0x274e, 0x274e, 1},
		{0x2753, 0x2755, 1}, {0x2757, 0x2757, 1}, {0x2795, 0x2797, 1}, {0x2b50, 0x2b50, 1},
		{0x2e80, 0x303e, 1}, {0x3041, 0xa4cf, 1}, {0xa960, 0xa97f, 1}, {0xac00, 0xd7a3, 1},
		{0xf900, 0xfaff, 1}, {0xfe30, 0xfe6f, 1}, {0xff00, 0xff60, 1}, {0xffe0, 0xffe6, 1},
	},
	R32: []unicode.Range32{
		{0x1f300, 0x1f64f, 1}, {0x1f680, 0x1f6ff, 1}, {0x1f7e0, 0x1f7eb, 1},
		{0x1f900, 0x1f9ff, 1}, {0x1fa70, 0x1faff, 1}, {0x20000, 0x3fffd, 1},
	},
}

func runeWidth(r rune) int {
	switch {
	case unicode.In(r, unicode.Mn, unicode.Me):
		return 0
	case unicode.Is(wide, r):
		return 2
	}
	return 1
}

func textWidth(text string) (n int) {
	for _, r := range text {
		n += runeWidth(r)
	}
	return n
}

// cut returns the start of text that fits, and the rest.
func cut(text string, width int) (string, string) {
	for i, r := range text {
		if width -= runeWidth(r); width < 0 {
			return text[:i], text[i:]
		}
	}
	return text, ""
}

// short is text in at most width columns, with a mark if some is missing.
func short(text string, width int) string {
	if width < 1 {
		return ""
	}
	if textWidth(text) > width {
		text, _ = cut(text, width-1)
		text += "…"
	}
	return text
}

// pad is short, filled up to width.
func pad(text string, width int) string {
	text = short(text, width)
	return text + strings.Repeat(" ", max(width-textWidth(text), 0))
}

// wrap breaks text into lines, at spaces where it can.
func wrap(text string, width int) (lines []string) {
	width = max(width, 2)
	for textWidth(text) > width {
		line, rest := cut(text, width)
		if i := strings.LastIndex(line, " "); i > 0 && rest[0] != ' ' {
			line, rest = line[:i], line[i:]+rest
		}
		lines, text = append(lines, line), strings.TrimPrefix(rest, " ")
	}
	return append(lines, text)
}
