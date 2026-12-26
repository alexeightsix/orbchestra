package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The API log says who did what, when, and how it ended. Reads that went well are in a file
// of their own: there is one every second while a UI is open, and they would push out the rest.

const (
	callsFile = "logs/api.log"
	readsFile = "logs/api-reads.log"
)

// LogLine is a line of the API log: a call, how something ended that a call began, or what
// the daemon did by itself.
type LogLine struct {
	Time      time.Time         `json:"time" about:"When it began."`
	MS        int64             `json:"ms" about:"How long it took, in milliseconds."`
	Operation string            `json:"operation,omitempty" about:"The operationId of the call. Others: createEnded, updateEnded and runEnded for how a job ended, and what the daemon did by itself: baseBuilt, orbCleaned, orbCollected, orbMarkMoved, priorityEnded, settingEdited."`
	Method    string            `json:"method,omitempty" about:"Of the call."`
	Path      string            `json:"path,omitempty" about:"Of the call."`
	Orb       string            `json:"orb,omitempty" about:"The orb that it was about."`
	Status    int               `json:"status,omitempty" about:"The HTTP status of the answer."`
	Error     string            `json:"error,omitempty" about:"Why it failed."`
	Params    map[string]string `json:"params,omitempty" about:"What was asked for. Of a prompt only its length and SHA-256."`
	Command   []string          `json:"command,omitempty" about:"What was run in the orb. What looks like a secret is hidden."`
	Code      *int              `json:"code,omitempty" about:"The exit status of that, as its client said."`
	Setting   string            `json:"setting,omitempty" about:"The setting that was changed."`
	Old       any               `json:"old,omitempty" about:"Its value before."`
	New       any               `json:"new,omitempty" about:"Its value after, or what was refused."`
	Job       string            `json:"job,omitempty" about:"The same in the line of a call and in the one that says how it ended."`
	By        Caller            `json:"by" about:"Who did it."`

	read bool
}

func (l LogLine) end() time.Time { return l.Time.Add(time.Duration(l.MS) * time.Millisecond) }

func (l LogLine) failed() bool {
	return l.Status >= 400 || l.Error != "" || l.Code != nil && *l.Code != 0
}

// callLog takes lines without making anyone wait for the disk.
type callLog struct {
	lines    chan LogLine
	writing  sync.Mutex
	watchers watchers // those that follow the log
}

// did logs a step of the daemon's own.
func (r *Runtime) did(l LogLine, err error) {
	if l.Time.IsZero() {
		l.Time = time.Now()
	}
	l.MS = time.Since(l.Time).Milliseconds()
	if err != nil {
		l.Error = err.Error()
	}
	l.By = itself()
	r.log(l)
}

func (r *Runtime) log(l LogLine) {
	select {
	case r.calls.lines <- l:
	default:
		log.Print("the API log can't keep up: a line is lost")
	}
}

// writeLog is what the lines are waiting for.
func (r *Runtime) writeLog() {
	for l := range r.calls.lines {
		r.calls.writing.Lock()
		r.writeLine(l)
		r.calls.writing.Unlock()
	}
}

// flushLog writes what is waiting.
func (r *Runtime) flushLog() {
	r.calls.writing.Lock()
	defer r.calls.writing.Unlock()
	for range len(r.calls.lines) {
		select {
		case l := <-r.calls.lines:
			r.writeLine(l)
		default:
			return
		}
	}
}

func (r *Runtime) writeLine(l LogLine) {
	if l.By.From == "" {
		l.By.From = r.where(l.By.Address)
	}
	l.Path, l.Error = shorten(mask(l.Path), 500), shorten(mask(l.Error), 2000)
	l.Command, l.Old, l.New = maskCommand(l.Command), maskAny(l.Old), maskAny(l.New)
	l.By.Client, l.Setting = mask(l.By.Client), mask(l.Setting)
	for name, text := range l.Params {
		l.Params[name] = shorten(mask(text), 500)
	}
	data, err := json.Marshal(l)
	if err == nil {
		file := callsFile
		if l.read && !l.failed() {
			file = readsFile
		}
		err = appendRotated(statePath(file), append(data, '\n'))
	}
	if err != nil {
		log.Print("API log: ", err)
		return
	}
	r.calls.watchers.send(l)
}

func appendRotated(path string, line []byte) error {
	// The smallest size that the settings allow is 1 MB: below that they needn't be read.
	if info, err := os.Stat(path); err == nil && info.Size()+int64(len(line)) > 1<<20 {
		config, err := LoadConfig()
		if err != nil {
			config = defaults() // a mistake in the file must not stop the log
		}
		if info.Size()+int64(len(line)) > int64(config.Log.Size)<<20 {
			if err := rotate(path, config.Log.Files); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(line)
	return errors.Join(err, file.Close())
}

// rotate makes path.1 of path, path.2 of that and so on, so that with a new one there are
// as many as files says.
func rotate(path string, files int) error {
	for i := files - 1; i < 1000; i++ { // there may be more, from before a change of the setting
		if os.Remove(numbered(path, max(i, 1))) != nil && i >= files {
			break
		}
	}
	if files == 1 {
		return os.Remove(path)
	}
	for i := files - 2; i >= 0; i-- {
		if err := os.Rename(numbered(path, i), numbered(path, i+1)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func numbered(path string, i int) string {
	if i == 0 {
		return path
	}
	return path + "." + strconv.Itoa(i)
}

// logFilter says which lines of the API log someone wants.
type logFilter struct {
	limit       int
	orb, by     string
	since       time.Time
	all, failed bool // also reads that went well; only what failed
}

func newLogFilter(query func(string) string) (f logFilter, err error) {
	f = logFilter{limit: 100, by: strings.ToLower(query("by"))}
	if text := query("limit"); text != "" {
		if f.limit, err = strconv.Atoi(text); err != nil || f.limit < 1 || f.limit > 10000 {
			return f, fail(400, "limit must be from 1 to 10000.")
		}
	}
	for name, into := range map[string]*bool{"all": &f.all, "failed": &f.failed} {
		if text := query(name); text != "" {
			if *into, err = strconv.ParseBool(text); err != nil {
				return f, fail(400, "%s must be true or false.", name)
			}
		}
	}
	if text := query("orb"); text != "" {
		if f.orb, err = CleanName(text); err != nil {
			return f, err
		}
	}
	f.since, err = parseSince(query("since"))
	return f, err
}

// parseSince is a time as in RFC 3339, or how long ago, like 2h. Nothing is the zero time.
func parseSince(text string) (time.Time, error) {
	if text == "" {
		return time.Time{}, nil
	}
	if at, err := time.Parse(time.RFC3339, text); err == nil {
		return at, nil
	}
	length, err := duration(text)
	if err != nil {
		return time.Time{}, fail(400, "since must be a time, like 2026-01-31T18:00:00Z, or how long ago, like 2h.")
	}
	return time.Now().Add(-length), nil
}

func (f logFilter) wants(l LogLine) bool {
	if f.orb != "" && l.Orb != f.orb || f.failed && !l.failed() {
		return false
	}
	who := append([]string{l.By.User, l.By.Program, l.By.Client, l.By.Address, l.By.From, l.By.Block}, l.By.Parents...)
	return f.by == "" || slices.ContainsFunc(who, func(s string) bool { return strings.Contains(strings.ToLower(s), f.by) })
}

// APILog is the newest lines that f wants, the newest last.
func (r *Runtime) APILog(f logFilter) ([]LogLine, error) {
	r.flushLog()
	r.calls.writing.Lock() // no rotation meanwhile
	defer r.calls.writing.Unlock()
	return r.newestLines(f)
}

// newestLines is APILog for who holds the lock.
func (r *Runtime) newestLines(f logFilter) ([]LogLine, error) {
	found, err := newest(statePath(callsFile), f)
	if err == nil && f.all && !f.failed {
		var reads []LogLine
		reads, err = newest(statePath(readsFile), f)
		found = append(found, reads...)
	}
	slices.SortStableFunc(found, func(a, b LogLine) int { return a.end().Compare(b.end()) })
	return found[max(len(found)-f.limit, 0):], err
}

func newest(path string, f logFilter) ([]LogLine, error) {
	found := []LogLine{}
	for i := 0; ; i++ {
		file, err := os.Open(numbered(path, i))
		if errors.Is(err, fs.ErrNotExist) {
			return found, nil
		} else if err != nil {
			return found, err
		}
		done := false
		err = eachLineBackwards(file, func(line []byte) bool {
			var l LogLine
			if json.Unmarshal(line, &l) != nil {
				return true
			}
			// Lines are in the order in which things ended, give or take a moment.
			if l.end().Before(f.since.Add(-time.Minute)) {
				done = true
			} else if f.wants(l) && !l.end().Before(f.since) {
				found = append(found, l)
				done = len(found) == f.limit
			}
			return !done
		})
		if err = errors.Join(err, file.Close()); err != nil || done {
			return found, err
		}
	}
}

// eachLineBackwards calls each with the lines of the file, the last one first, until it says
// false. It reads a block at a time: the log may be many MB, and a few lines are wanted.
func eachLineBackwards(file *os.File, each func(line []byte) bool) error {
	const block = 64 << 10
	info, err := file.Stat()
	if err != nil {
		return err
	}
	var start []byte // the part of a line that an earlier block has the rest of
	buffer := make([]byte, block)
	for end := info.Size(); end > 0; {
		from := max(end-block, 0)
		chunk := buffer[:end-from]
		if _, err := file.ReadAt(chunk, from); err != nil {
			return err
		}
		data := append(chunk, start...) // the buffer has room: start is part of the next line
		for {
			cut := bytes.LastIndexByte(bytes.TrimRight(data, "\n"), '\n')
			if cut < 0 {
				break
			}
			if !each(data[cut+1:]) {
				return nil
			}
			data = data[:cut+1]
		}
		start, end = bytes.Clone(data), from
	}
	if len(start) > 0 {
		each(start)
	}
	return nil
}

// recorder sees what a call is answered, and is told what else to log about it.
type recorder struct {
	http.ResponseWriter
	line LogLine
	skip bool // it is logged as something else
}

func (w *recorder) WriteHeader(status int) {
	w.line.Status = status
	w.ResponseWriter.WriteHeader(status)
}

// Flush sends what is written so far, for the answers that are streams.
func (w *recorder) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *recorder) Write(data []byte) (int, error) {
	if w.line.Status == 0 {
		w.line.Status = 200
	}
	if w.line.Status >= 400 && w.line.Error == "" { // of an unknown path
		w.line.Error = strings.TrimSpace(string(data))
	}
	return w.ResponseWriter.Write(data)
}

// logged logs every call.
func (r *Runtime) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rec := &recorder{ResponseWriter: w, line: LogLine{Time: time.Now(), Method: req.Method, Path: req.URL.Path, By: whoCalls(req), read: req.Method == "GET"}}
		defer func() {
			rec.line.MS = time.Since(rec.line.Time).Milliseconds()
			if !rec.skip {
				r.log(rec.line)
			}
		}()
		next.ServeHTTP(rec, req)
	})
}

// newID joins the lines about one thing.
func newID() string { return fmt.Sprintf("%016x", rand.Uint64()) }

// run is a command whose client may still say how it ended.
type run struct {
	orb     string
	command []string
	begun   time.Time
}

// keepRun returns the ID to end it with.
func (r *Runtime) keepRun(orb string, command []string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.runs) >= 1000 { // not every client says so
		oldest := ""
		for id, run := range r.runs {
			if oldest == "" || run.begun.Before(r.runs[oldest].begun) {
				oldest = id
			}
		}
		delete(r.runs, oldest)
	}
	id := newID()
	r.runs[id] = run{orb, command, time.Now()}
	return id
}

// EndRun logs how a command ended that Exec answered.
func (r *Runtime) EndRun(name, id string, code int, by Caller) error {
	name, err := CleanName(name)
	if err != nil {
		return err
	}
	r.mu.Lock()
	run, ok := r.runs[id]
	if ok = ok && run.orb == name; ok {
		delete(r.runs, id)
	}
	r.mu.Unlock()
	if !ok {
		return fail(404, "There is no such run in %s that hasn't ended.", name)
	}
	r.log(LogLine{Time: run.begun, MS: time.Since(run.begun).Milliseconds(), Operation: "runEnded",
		Orb: name, Command: run.command, Code: &code, Job: id, By: by})
	return nil
}

// trimDaemonLog moves the daemon's own output to daemon.log.1 when it is long. What started
// the daemon holds the file, so that stays and is emptied.
func trimDaemonLog() {
	const most = 5 << 20
	path := statePath("logs/daemon.log")
	info, err := os.Stat(path)
	if err != nil || info.Size() < most {
		return
	}
	if err = copyFile(path, path+".1"); err == nil {
		err = os.Truncate(path, 0)
	}
	if err != nil {
		log.Print(err)
	}
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// RunCaptured runs a command in an orb as the daemon, which has the rights to the driver, and
// answers what it printed and how it ended.
func (r *Runtime) RunCaptured(orbName string, root bool, command []string, seconds int) (captured, error) {
	argv, err := r.Exec(orbName, root, command)
	if err != nil {
		return captured{}, err
	}
	if seconds <= 0 {
		seconds = 30
	}
	seconds = min(seconds, 120)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	var out, errs bytes.Buffer
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &out, &errs, time.Second
	err = cmd.Run()
	c := captured{Stdout: out.String(), Stderr: errs.String(), TimedOut: ctx.Err() == context.DeadlineExceeded}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		c.Code = exit.ExitCode()
	default:
		c.Code = -1
		if !c.TimedOut {
			c.Stderr += err.Error()
		}
	}
	return c, nil
}
