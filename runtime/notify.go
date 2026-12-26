package runtime

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/alexeightsix/orbchestra/driver"
)

var notifyFailed sync.Once

// notify shows a notification on the desktop, and says whether there was one to show it on.
var notify = func(name, text string) bool {
	if tellTab(name, text) {
		return true
	}
	var argv []string
	if goruntime.GOOS == "darwin" {
		// The text is an argument: in the script it could be code.
		argv = []string{"osascript", "-e", "on run argv", "-e",
			"display notification (item 2 of argv) with title (item 1 of argv)", "-e", "end run", name, text}
	} else {
		if _, err := exec.LookPath("notify-send"); err != nil || os.Getenv("DISPLAY")+os.Getenv("WAYLAND_DISPLAY") == "" {
			return false
		}
		argv = []string{"notify-send", "--app-name=orbs", "--", name, text}
	}
	if _, err := driver.RunInput(5*time.Second, nil, argv...); err != nil {
		notifyFailed.Do(func() { log.Print("no notifications: ", err) })
		return false
	}
	return true
}

// tellTab lets the orb's tab in Rex show it, so that a click goes to the tab. rex/tab wrote
// down its terminal; that is still the one if something there is about the orb.
func tellTab(name, text string) bool {
	data, err := os.ReadFile(statePath("tabs/" + name))
	tty := strings.TrimSpace(string(data))
	if err != nil || !terminal.MatchString(tty) {
		return false
	}
	running, err := driver.RunInput(5*time.Second, nil, "ps", "-o", "command=", "-t", strings.TrimPrefix(tty, "/dev/"))
	if err != nil || !slices.Contains(strings.Fields(strings.ReplaceAll(running, "'", " ")), name) {
		return false
	}
	file, err := os.OpenFile(tty, os.O_WRONLY|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	_, err = fmt.Fprintf(file, "\x1b]777;notify;%s;%s\x1b\\", name, text)
	return err == nil
}

var terminal = regexp.MustCompile(`^/dev/(ttys|pts/)[0-9]+$`)

// failure is what a client is told: the reason, and where to read more.
func failure(name, reason string) string {
	return strings.TrimRight(hide(reason), ". \n") + ". See `orbs logs " + name + "`"
}

// short makes a reason fit in a notification.
func short(reason string) string {
	text := []rune(strings.Join(strings.Fields(hide(reason)), " "))
	if len(text) > 100 {
		text = append(text[:100], '…')
	}
	return string(text)
}
