package runtime

import (
	"log"
	"os"
	"os/exec"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

var notifyFailed sync.Once

// notify shows a notification on the desktop, and says whether there was one to show it on.
var notify = func(name, text string) bool {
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
