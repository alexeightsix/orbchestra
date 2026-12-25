package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The text logs (of an orb, of the base, of the daemon) are read as a stream: a line at a time,
// never the whole file. The API log's lines are sent as they are written.

const pollEvery = 500 * time.Millisecond // between two looks at a log that is followed

// streamed is what a route returns when it answers with a stream in place of JSON.
type streamed struct {
	contentType string
	write       func(ctx context.Context, w io.Writer, flush func()) error
}

// textFilter says which lines of a text log someone wants.
type textFilter struct {
	since  time.Time
	limit  int // the last so many lines, or 0 for all
	follow bool
}

func newTextFilter(query func(string) string) (f textFilter, err error) {
	if text := query("limit"); text != "" {
		if f.limit, err = strconv.Atoi(text); err != nil || f.limit < 1 || f.limit > 10000 {
			return f, fail(400, "limit must be from 1 to 10000.")
		}
	}
	if f.since, err = parseSince(query("since")); err != nil {
		return f, err
	}
	f.follow, err = parseFlag(query, "follow")
	return f, err
}

func parseFlag(query func(string) string, name string) (bool, error) {
	text := query(name)
	if text == "" {
		return false, nil
	}
	set, err := strconv.ParseBool(text)
	if err != nil {
		return false, fail(400, "%s must be true or false.", name)
	}
	return set, nil
}

// lineTime is the time that a line of a text log begins with, in either of the two ways that
// the logs of orbs and of the daemon write it.
func lineTime(line string) (time.Time, bool) {
	line = strings.TrimPrefix(line, "== ") // a job's first line
	if len(line) < len(time.DateTime) {
		return time.Time{}, false
	}
	text := strings.Replace(line[:len(time.DateTime)], "/", "-", 2)
	at, err := time.ParseInLocation(time.DateTime, text, time.Local)
	return at, err == nil
}

// A line without a time belongs to the last one that has it, such as the output of a build
// that a "creating" line began. Only that is how since can tell.
type sinceReader struct {
	since time.Time
	wants bool
}

func (s *sinceReader) wanted(line string) bool {
	if at, ok := lineTime(line); ok {
		s.wants = !at.Before(s.since)
	} else if s.since.IsZero() {
		s.wants = true
	}
	return s.wants
}

// textLog is a log that is kept in one file, or in a file and the older ones that were
// rotated out of it, the oldest first.
type textLog struct {
	name  string // for people
	paths []string
}

func orbLogFiles(name string) textLog { return textLog{name, []string{logPath(name)}} }

func (l textLog) current() string { return l.paths[len(l.paths)-1] }

// exists says whether there is anything to read.
func (l textLog) exists() bool {
	for _, path := range l.paths {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// stream answers a request for the log: what is in it, and with follow what is added.
func (l textLog) stream(f textFilter) (streamed, error) {
	if !l.exists() {
		return streamed{}, fail(404, "There is no log of %s.", l.name)
	}
	return streamed{"text/plain; charset=utf-8", func(ctx context.Context, w io.Writer, flush func()) error {
		offset, err := l.send(w, f)
		if err != nil || !f.follow {
			return err
		}
		flush()
		return l.follow(ctx, w, flush, offset)
	}}, nil
}

// send writes the lines that f wants. It returns how far the newest file was read.
func (l textLog) send(w io.Writer, f textFilter) (offset int64, err error) {
	var last []string // for a limit: only these are held
	out := func(line string) error {
		if f.limit == 0 {
			_, err := io.WriteString(w, line+"\n")
			return err
		}
		if last = append(last, line); len(last) > f.limit {
			last = last[1:]
		}
		return nil
	}
	since := &sinceReader{since: f.since}
	for _, path := range l.paths {
		file, err := os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return 0, err
		}
		offset, err = scanLines(file, since, out)
		file.Close()
		if err != nil {
			return 0, err
		}
	}
	for _, line := range last {
		if _, err := io.WriteString(w, line+"\n"); err != nil {
			return 0, err
		}
	}
	return offset, nil
}

// scanLines gives each wanted line to out, and returns where it stopped.
func scanLines(r io.Reader, since *sinceReader, out func(string) error) (int64, error) {
	var read int64
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, 1<<20)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		advance, token, err := bufio.ScanLines(data, atEOF)
		read += int64(advance)
		return advance, token, err
	})
	for scanner.Scan() {
		line := strings.ToValidUTF8(scanner.Text(), "?")
		if since.wanted(line) {
			if err := out(line); err != nil {
				return read, err
			}
		}
	}
	return read, scanner.Err()
}

// follow writes what is added to the newest file after offset, until the client goes. The
// file is opened each time: when it grows too long, a new one takes its place.
func (l textLog) follow(ctx context.Context, w io.Writer, flush func(), offset int64) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pollEvery):
		}
		file, err := os.Open(l.current())
		if err != nil {
			continue
		}
		info, err := file.Stat()
		if err == nil && info.Size() < offset {
			offset = info.Size() // cut to its newer half: those lines were sent already
		}
		if _, err = file.Seek(offset, io.SeekStart); err == nil && info.Size() > offset {
			var read int64
			read, err = scanLines(file, &sinceReader{}, func(line string) error {
				_, err := io.WriteString(w, line+"\n")
				return err
			})
			offset += read
			flush()
		}
		file.Close()
		if err != nil {
			return err
		}
	}
}

// watchers are those that follow the API log.
type watchers struct {
	mu    sync.Mutex
	lines map[chan LogLine]struct{}
}

func (w *watchers) add() chan LogLine {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lines == nil {
		w.lines = map[chan LogLine]struct{}{}
	}
	lines := make(chan LogLine, 1000)
	w.lines[lines] = struct{}{}
	return lines
}

func (w *watchers) remove(lines chan LogLine) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.lines, lines)
}

// send gives the line to each. One that can't keep up misses it.
func (w *watchers) send(l LogLine) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for lines := range w.lines {
		select {
		case lines <- l:
		default:
		}
	}
}

func (f logFilter) wantsLive(l LogLine) bool {
	return f.wants(l) && (f.all || !l.read || l.failed())
}

// followAPILog sends the newest lines, then each new one that f wants, as one JSON object a line.
func (r *Runtime) followAPILog(f logFilter) streamed {
	return streamed{"application/x-ndjson", func(ctx context.Context, w io.Writer, flush func()) error {
		r.flushLog()
		r.calls.writing.Lock() // no line is written between what is read and what is waited for
		found, err := r.newestLines(f)
		live := r.calls.watchers.add()
		r.calls.writing.Unlock()
		defer r.calls.watchers.remove(live)
		if err != nil {
			return err
		}
		out := json.NewEncoder(w)
		for _, l := range found {
			if err := out.Encode(l); err != nil {
				return err
			}
		}
		flush()
		for {
			select {
			case <-ctx.Done():
				return nil
			case l := <-live:
				if !f.wantsLive(l) {
					continue
				}
				if err := out.Encode(l); err != nil {
					return err
				}
				flush()
			}
		}
	}}
}

// LogFile says what is in the folder of logs.
type LogFile struct {
	Name    string    `json:"name" about:"What the log is called: an orb, nixos-base, daemon or api."`
	Kind    string    `json:"kind" enum:"orb base daemon api" about:"Whose log it is."`
	Size    int64     `json:"size" about:"In bytes, with the older files of the log."`
	Updated time.Time `json:"updated" about:"When the last line was added."`
	Gone    bool      `json:"gone" about:"An orb that doesn't exist any more: only its log is kept, for 30 days after the last line."`
}

// LogFiles are the logs that there are, also those of orbs that are gone.
func (r *Runtime) LogFiles() ([]LogFile, error) {
	orbs, err := r.List()
	if err != nil {
		return nil, err
	}
	exists := map[string]bool{}
	for _, o := range orbs {
		exists[o.Name] = true
	}
	all := []LogFile{}
	for _, c := range []struct{ name, kind string }{{"daemon", "daemon"}, {"api", "api"}, {base, "base"}} {
		if file := logFile(c.name, c.kind); !file.Updated.IsZero() {
			all = append(all, file)
		}
	}
	paths, _ := filepath.Glob(logPath(prefix + "*"))
	for _, path := range paths {
		name := strings.TrimSuffix(filepath.Base(path), ".log")
		file := logFile(name, "orb")
		file.Gone = !exists[name]
		all = append(all, file)
	}
	return all, nil
}

// logFile is the size and time of a log, with the files that were rotated out of it.
func logFile(name, kind string) (file LogFile) {
	file = LogFile{Name: name, Kind: kind}
	for _, path := range logFiles(name, kind).paths {
		if info, err := os.Stat(path); err == nil {
			file.Size += info.Size()
			file.Updated = info.ModTime()
		}
	}
	return file
}

// logFiles are the files of a log, by its kind.
func logFiles(name, kind string) textLog {
	switch kind {
	case "daemon":
		return textLog{name, []string{logPath("daemon") + ".1", logPath("daemon")}}
	case "api":
		return textLog{name, rotated(statePath(callsFile))}
	}
	return orbLogFiles(name)
}

// rotated is a file and the older ones that were rotated out of it, the oldest first.
func rotated(path string) []string {
	files := []string{path}
	for i := 1; ; i++ {
		if _, err := os.Stat(numbered(path, i)); err != nil {
			return files
		}
		files = append([]string{numbered(path, i)}, files...)
	}
}
