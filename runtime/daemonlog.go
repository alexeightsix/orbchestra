package runtime

import (
	"io"
	"log"
	"os"
	"path/filepath"
)

// KeepDaemonLog makes what the daemon logs go to logs/daemon.log as well as to where it goes,
// so that GET /v1/logs/daemon has it on every system. Where whatever started the daemon
// already writes its output to that file, nothing is added.
func KeepDaemonLog() {
	path := logPath("daemon")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		log.Print(err)
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Print(err)
		return
	}
	ours, _ := file.Stat()
	theirs, _ := os.Stderr.Stat()
	if os.SameFile(ours, theirs) {
		file.Close()
		return
	}
	log.SetOutput(io.MultiWriter(os.Stderr, file)) // the file stays open as long as the daemon runs
}
