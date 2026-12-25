package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alexeightsix/orbchestra/agent"
	"github.com/alexeightsix/orbchestra/driver"
)

type body struct {
	Name         string          `json:"name" about:"Letters, digits and dashes. xyz becomes orb-xyz."`
	Pattern      string          `json:"pattern" about:"Instead of a name, for this orb: like the setting names.pattern."`
	Priority     string          `json:"priority" enum:"low normal high" about:"How much of the pool it gets beside others. A new orb is normal if left out."`
	For          string          `json:"for" format:"go-duration" about:"How long the priority lasts, like 30m or 2h; then it is normal again. For low and high. Left out: until it is changed."`
	In           string          `json:"in" format:"go-duration" about:"After how long, like 30m or 2h. Left out: 1h."`
	Command      []string        `json:"command" about:"The program and its arguments. No shell reads them, and the program can't start with a dash."`
	Root         bool            `json:"root" about:"As root, not as the orb's user."`
	Key          string          `json:"key" about:"A key that GET /v1/config lists, or copy.\"SOURCE\"."`
	Value        json.RawMessage `json:"value" about:"Of the setting's type, or as text. null is the default again."`
	Code         *int            `json:"code" about:"Its exit status."`
	TailscaleKey string          `json:"tailscale_key" about:"It starts with tskey-auth-."`
	Text         *string         `json:"text" about:"At most 64 KB."`
	From         string          `json:"from" about:"An orb. Left out: the host computer, where the daemon runs."`
	Session      string          `json:"session" about:"The ID of the session. Left out: the newest."`
	Folder       string          `json:"folder" about:"The project folder of the session. In an orb, below its home folder unless it starts with /."`
	Agent        string          `json:"agent" enum:"claude codex" about:"Only sessions of this agent."`
	Count        int             `json:"count" about:"How many orbs. Left out: 1."`
	To           string          `json:"to" about:"Another host: a name for ssh, whose own orbs makes the new orbs. The call then answers when they are ready, and their log is in the answer."`
}

// newOrb is what the call says about the new orb: for create, clone and move.
func (b body) newOrb() NewOrb { return NewOrb{b.Name, b.Pattern, b.Priority, b.For} }

// source is the session that a call wants.
func (b body) source() Source { return Source{b.From, b.Session, b.Folder, b.Agent} }

type (
	argv struct {
		ID   string   `json:"id,omitempty" about:"Of a command, to say later how it ended: POST /v1/orbs/{name}/exec/{id}."`
		Argv []string `json:"argv" about:"Run this yourself, with your own terminal or pipes."`
	}
	newName struct {
		Name string `json:"name" about:"With the orb- in front."`
	}
	logText struct {
		Log string `json:"log" about:"All of it, as text. At most 1 MB: then the older half goes."`
	}
)

// route is a call of the API. Schema tells the rest of the world about it.
type route struct {
	id          string // for programs that are made from the schema
	call, about string
	cli         string // the command that does the same
	takes       string // the fields of the body that it reads
	query       string // the parameters, one a line: what it is for
	answer      any    // its type
	do          func(r *Runtime, req *http.Request, b body) (any, error)
}

// newOrbFields are what `create` takes. Clone and move take them too.
const newOrbFields = "name? pattern? priority? for?"

// sessionFields are what says which session, and from where.
const sessionFields = newOrbFields + " from? session? folder? agent? to?"

func routes() []route {
	name := func(req *http.Request) string { return req.PathValue("name") }
	return []route{
		{id: "listOrbs", call: "GET /v1/orbs", cli: "orbs list --json", about: "All orbs, by name. Only those being made while the driver is off: GET /v1/pool is null then.", answer: []Orb{},
			do: func(r *Runtime, _ *http.Request, _ body) (any, error) { return r.List() }},
		{id: "createOrb", call: "POST /v1/orbs", cli: "orbs create NAME", about: "Make an orb. Without a name it gets one from the setting names.pattern. Answers at once: ask for it until its state isn't creating.", takes: newOrbFields, answer: Orb{},
			do: func(r *Runtime, _ *http.Request, b body) (any, error) { return r.Make(b.newOrb(), nil) }},
		{id: "suggestName", call: "GET /v1/name", about: "A free name, as an orb made without one gets. It isn't kept for you.", query: "pattern: instead of names.pattern", answer: newName{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				name, err := r.NewName(req.URL.Query().Get("pattern"))
				return newName{name}, err
			}},
		{id: "listSessions", call: "GET /v1/sessions", cli: "orbs api GET /v1/sessions", about: "The coding sessions that can be moved or cloned, those of Claude Code and Codex. Newest first for each agent.", query: "orb: of this orb. Left out: of the host\nfolder: only those in this project folder. In an orb, below its home folder unless it starts with /\nagent: only those of this agent (claude or codex)", answer: []agent.Session{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				query := req.URL.Query()
				return r.Sessions(query.Get("orb"), query.Get("folder"), query.Get("agent"))
			}},
		{id: "cloneSession", call: "POST /v1/sessions/clone", cli: "orbs clone NAME [NEW]", about: "Make new orbs in which a coding session goes on: its conversation, and its project folder with git history, branch and changes that are not committed. The original goes on by itself, paused only while its files are copied. Each copy is a new conversation and has a git branch of its own. What git ignores is left out; the job's log names those that look like secrets, such as .env. Answers at once: ask for each orb until its state isn't creating, unless `to` is given.", takes: sessionFields + " count?", answer: []Orb{},
			do: func(r *Runtime, _ *http.Request, b body) (any, error) {
				return r.Transfer(b.source(), b.To, b.newOrb(), b.Count, false)
			}},
		{id: "moveSession", call: "POST /v1/sessions/move", cli: "orbs move NAME [NEW]", about: "Like cloning, but for one orb, and the agent where it was is ended, and its orb is stopped, not deleted. Only when everything has arrived and its checksums are the same. If it fails, the original goes on as if nothing had happened.", takes: sessionFields, answer: []Orb{},
			do: func(r *Runtime, _ *http.Request, b body) (any, error) {
				return r.Transfer(b.source(), b.To, b.newOrb(), 1, true)
			}},
		{id: "getOrb", call: "GET /v1/orbs/{name}", about: "One orb, with the output of what is being done to it.", query: "log: how many lines of its log to leave out, those you have", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				o, err := r.Get(name(req))
				from, _ := strconv.Atoi(req.URL.Query().Get("log"))
				o.Log = o.Log[min(max(from, 0), len(o.Log)):]
				return o, err
			}},
		{id: "renameOrb", call: "PATCH /v1/orbs/{name}", cli: "orbs rename NAME NEW", about: "Rename it.", takes: "name", answer: Orb{},
			do: func(r *Runtime, req *http.Request, b body) (any, error) { return r.Rename(name(req), b.Name) }},
		{id: "deleteOrb", call: "DELETE /v1/orbs/{name}", cli: "orbs destroy NAME", about: "Destroy it and everything in it.",
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return nil, r.Destroy(name(req)) }},
		{id: "startOrb", call: "POST /v1/orbs/{name}/start", cli: "orbs start NAME", about: "Start it.", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return r.Start(name(req)) }},
		{id: "stopOrb", call: "POST /v1/orbs/{name}/stop", cli: "orbs stop NAME", about: "Stop it.", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return r.Stop(name(req)) }},
		{id: "updateOrb", call: "POST /v1/orbs/{name}/update", cli: "orbs update NAME", about: "Apply the flake and the module as they are now. Answers at once: ask for it until its state isn't updating.", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return r.Update(name(req)) }},
		{id: "setPriority", call: "POST /v1/orbs/{name}/priority", cli: "orbs priority NAME high --for 30m", about: "Set its priority in the pool. Replaces the last one with its end, and applies in a few seconds.", takes: "priority for?", answer: Orb{},
			do: func(r *Runtime, req *http.Request, b body) (any, error) {
				return r.SetPriority(name(req), b.Priority, b.For)
			}},
		{id: "deleteOrbLater", call: "POST /v1/orbs/{name}/gc", cli: "orbs gc NAME --in 1h", about: "Mark it: it is destroyed after a while, but not within 10 minutes after someone used a terminal in it. Marking it again replaces the time.", takes: "in?", answer: Orb{},
			do: func(r *Runtime, req *http.Request, b body) (any, error) { return r.SetGC(name(req), b.In) }},
		{id: "keepOrb", call: "DELETE /v1/orbs/{name}/gc", cli: "orbs gc NAME --cancel", about: "Take the mark away.", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return r.CancelGC(name(req)) }},
		{id: "attachOrb", call: "POST /v1/orbs/{name}/attach", cli: "orbs shell NAME", about: "The command that opens its shell, for a terminal. Starts it.", answer: argv{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				command, err := r.Attach(name(req))
				return argv{Argv: command}, err
			}},
		{id: "runInOrb", call: "POST /v1/orbs/{name}/exec", cli: "orbs run NAME CMD...", about: "The command that runs a command in it. Starts the orb, but not the command: run argv yourself, so its output is yours.", takes: "command root?", answer: argv{},
			do: func(r *Runtime, req *http.Request, b body) (any, error) {
				command, err := r.Exec(name(req), b.Root, b.Command)
				if err != nil {
					return nil, err
				}
				orb, err := CleanName(name(req))
				return argv{r.keepRun(orb, b.Command), command}, err
			}},
		{id: "endRun", call: "POST /v1/orbs/{name}/exec/{id}", about: "Say how a command ended, for the API log. Only its client knows. Nothing else depends on it.", takes: "code",
			do: func(r *Runtime, req *http.Request, b body) (any, error) {
				if b.Code == nil {
					return nil, fail(400, "Send a code.")
				}
				return nil, r.EndRun(name(req), req.PathValue("id"), *b.Code, whoCalls(req))
			}},
		{id: "orbLog", call: "GET /v1/orbs/{name}/logs", cli: "orbs logs NAME", about: "How it was made and updated, also when it is gone. Answered at once and whole: it doesn't follow the log.", answer: logText{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				text, err := r.Log(name(req))
				return logText{text}, err
			}},
		{id: "apiLog", call: "GET /v1/logs/api", cli: "orbs logs --api", about: "Who did what, when, and how it ended. The newest lines, the newest last. Secrets, prompts and the Tailscale key are never in it.",
			query: "limit: at most so many lines, 100 if left out and 10000 at most\norb: only about this orb\nby: only of callers whose user, program, parents, client, machine, address or pane has this in its name\nsince: only what ended after this: a time as in RFC 3339, or how long ago, like 2h\nfailed: only what failed\nall: also reads that went well", answer: []LogLine{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				filter, err := newLogFilter(req.URL.Query().Get)
				if err != nil {
					return nil, err
				}
				return r.APILog(filter)
			}},
		{id: "saveTailscaleKey", call: "PUT /v1/key", cli: "orbs key", about: "Save a Tailscale auth key, so orbs join the tailnet by themselves. It can't be read back.", takes: "tailscale_key",
			do: func(_ *Runtime, _ *http.Request, b body) (any, error) { return nil, saveKey(b.TailscaleKey) }},
		{id: "getPool", call: "GET /v1/pool", about: "The cores and memory that orbs share, a few seconds old at most. null while the driver is off.", answer: &Pool{},
			do: func(r *Runtime, _ *http.Request, _ body) (any, error) { return r.Pool(), nil }},
		{id: "listSettings", call: "GET /v1/config", cli: "orbs config --json", about: "The settings in effect, with their types, defaults and ranges.", query: "key: only this one", answer: []Setting{},
			do: func(_ *Runtime, req *http.Request, _ body) (any, error) { return Settings(req.URL.Query().Get("key")) }},
		{id: "changeSetting", call: "PATCH /v1/config", cli: "orbs config set KEY VALUE", about: "Change a setting. Applies at once, but driver, user and uid when the daemon restarts.", takes: "key value", answer: Setting{},
			do: func(_ *Runtime, _ *http.Request, b body) (any, error) {
				if b.Key == "" || b.Value == nil {
					return nil, fail(400, "Send a key and a value. null is the default again.")
				}
				return SetSetting(b.Key, b.Value)
			}},
		{id: "getPrompt", call: "GET /v1/prompt", cli: "orbs prompt show", about: "The base prompt: what all agents in orbs are told.", answer: Prompt{}, do: getPrompt},
		{id: "setPrompt", call: "PUT /v1/prompt", cli: "orbs prompt set FILE", about: "Set the base prompt.", takes: "text", answer: Prompt{}, do: putPrompt},
		{id: "resetPrompt", call: "DELETE /v1/prompt", cli: "orbs prompt reset", about: "Back to the base prompt of the machine config.", answer: Prompt{}, do: deletePrompt},
		{id: "getAgentPrompt", call: "GET /v1/prompt/{provider}", cli: "orbs prompt show --for PROVIDER", about: "What one agent is told after the base prompt.", answer: Prompt{}, do: getPrompt},
		{id: "setAgentPrompt", call: "PUT /v1/prompt/{provider}", cli: "orbs prompt set FILE --for PROVIDER", about: "Set the prompt of one agent.", takes: "text", answer: Prompt{}, do: putPrompt},
		{id: "resetAgentPrompt", call: "DELETE /v1/prompt/{provider}", cli: "orbs prompt reset --for PROVIDER", about: "Remove the prompt of one agent.", answer: Prompt{}, do: deletePrompt},
		{id: "getSchema", call: "GET /v1/schema", cli: "orbs schema", about: "This document.", answer: map[string]any{},
			do: func(*Runtime, *http.Request, body) (any, error) { return Schema(), nil }},
	}
}

func getPrompt(_ *Runtime, req *http.Request, _ body) (any, error) {
	return GetPrompt(req.PathValue("provider"))
}

func putPrompt(r *Runtime, req *http.Request, b body) (any, error) {
	if b.Text == nil {
		return nil, fail(400, "Send a text.")
	}
	return r.SetPrompt(req.PathValue("provider"), *b.Text)
}

func deletePrompt(r *Runtime, req *http.Request, _ body) (any, error) {
	return r.ResetPrompt(req.PathValue("provider"))
}

// Handler is the API.
func (r *Runtime) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, route := range routes() {
		mux.HandleFunc(route.call, func(w http.ResponseWriter, req *http.Request) {
			line := &w.(*recorder).line
			line.Operation = route.id
			if name, err := CleanName(req.PathValue("name")); err == nil && req.PathValue("name") != "" {
				line.Orb = name
			}
			var b body
			if req.ContentLength != 0 {
				if err := json.NewDecoder(req.Body).Decode(&b); err != nil {
					answer(w, 400, problem{"Send a JSON object: " + err.Error()})
					return
				}
			}
			line.Params, line.Command = paramsOf(route, req, b), b.Command
			value, err := route.do(r, req, b)
			describe(line, value, b, err)
			w.(*recorder).skip = route.id == "endRun" && err == nil // it wrote a better line
			var known Error
			switch {
			case errors.As(err, &known):
				answer(w, known.Status, problem{known.Message})
			case err != nil:
				answer(w, 500, problem{err.Error()})
			default:
				answer(w, 200, value)
			}
		})
	}
	return r.logged(mux)
}

// paramsOf is what a call was sent, for the log.
func paramsOf(route route, req *http.Request, b body) map[string]string {
	params := map[string]string{}
	for name := range strings.FieldsSeq(strings.ReplaceAll(route.takes, "?", "")) {
		switch name {
		case "command", "key", "value", "tailscale_key": // in fields of their own, or never logged
			continue
		}
		for i := range reflect.TypeFor[body]().NumField() {
			if reflect.TypeFor[body]().Field(i).Tag.Get("json") != name {
				continue
			}
			switch v := reflect.ValueOf(b).Field(i).Interface().(type) {
			case string:
				if v != "" {
					params[name] = v
				}
			case bool:
				if v {
					params[name] = "true"
				}
			case int:
				if v != 0 {
					params[name] = strconv.Itoa(v)
				}
			}
		}
	}
	if b.Text != nil && strings.Contains(route.takes, "text") {
		params["length"] = strconv.Itoa(len(*b.Text))
		params["sha256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(*b.Text)))
	}
	if provider := req.PathValue("provider"); provider != "" {
		params["provider"] = provider
	}
	for name, values := range req.URL.Query() {
		params[shorten(name, 100)] = strings.Join(values, ",")
	}
	return params
}

// describe adds what the answer tells.
func describe(line *LogLine, value any, b body, err error) {
	switch v := value.(type) {
	case Orb:
		if v.Name != "" {
			line.Orb = v.Name
		}
		if line.Operation == "createOrb" || line.Operation == "updateOrb" {
			line.Job = v.Job
		}
	case []Orb:
		if len(v) > 0 {
			line.Orb, line.Job = v[0].Name, v[0].Job // each orb has its own job
		}
	case argv:
		line.Job = v.ID
	case Setting:
		line.Setting, line.Old, line.New = v.path.String(), v.old, v.Value
		if err != nil {
			line.New = nil
			json.Unmarshal(b.Value, &line.New)
		}
		if line.Setting == "" {
			line.Setting = shorten(b.Key, 100)
		}
	}
	if err != nil {
		line.Error = err.Error()
	}
}

func saveKey(key string) error {
	if !regexp.MustCompile(`^tskey-auth-[A-Za-z0-9-]+$`).MatchString(key) {
		return fail(400, "That isn't a Tailscale auth key: it starts with tskey-auth-.")
	}
	return WritePrivate(KeyPath(), []byte(key))
}

func answer(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

// Serve answers on a socket that only its user can open.
func (r *Runtime) Serve() error {
	path := SocketPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("the daemon is already running")
	}
	os.Remove(path)
	syscall.Umask(0o077)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	// What the daemon keeps is about 2 MB, and its garbage lives for a moment. A collection
	// at 25% growth instead of 100% saves 2 MB of memory, for 0.1% of a core.
	debug.SetGCPercent(25)
	go r.writeLog()
	go r.Share()
	go r.Sweep()
	go r.Collect()

	server := http.Server{Handler: r.Handler(), ConnContext: withCaller}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	stopped, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-failed:
		return err
	case <-stopped.Done():
	}
	// What is short may finish. An orb being made is in unfinished.json for the next start.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server.Shutdown(ctx)
	driver.StopCommands()
	r.flushLog()
	return nil
}
