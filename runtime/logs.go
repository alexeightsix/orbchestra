package runtime

import (
	"bytes"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Each orb has a log of what was done to it, which is still there when the orb is gone.

const (
	logSize = 1 << 20             // then only the newer half stays
	logAge  = 30 * 24 * time.Hour // since the last line
)

var logs sync.Mutex

func logPath(name string) string { return statePath("logs/" + name + ".log") }

// secret is a Tailscale key, or a link that adds a machine to someone's tailnet.
var secret = regexp.MustCompile(`tskey-[\w-]+|https?://\S+/(a|register)/\S+`)

func hide(text string) string { return secret.ReplaceAllString(text, "(hidden)") }

// record adds a line to an orb's log.
func record(name, line string) {
	logs.Lock()
	defer logs.Unlock()
	if err := appendLog(logPath(name), hide(line)+"\n"); err != nil {
		log.Print(err)
	}
}

func appendLog(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	info, statErr := file.Stat()
	if err := errors.Join(err, statErr, file.Close()); err != nil || info.Size() <= logSize {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	_, newer, _ := bytes.Cut(data[len(data)-logSize/2:], []byte("\n"))
	return WritePrivate(path, newer)
}

// note is for both the orb's log and the daemon's.
func note(name, line string) {
	log.Printf("%s: %s", name, hide(line))
	record(name, time.Now().Format(time.DateTime)+" "+line)
}

// Log is what was done to an orb, also to one that is gone.
func (r *Runtime) Log(name string) (string, error) {
	name, err := CleanName(name)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(logPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fail(404, "There is no log of %s.", name)
	}
	return strings.ToValidUTF8(string(data), "?"), err
}

func removeOldLogs() {
	paths, _ := filepath.Glob(logPath(prefix + "*"))
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > logAge {
			os.Remove(path)
		}
	}
}
