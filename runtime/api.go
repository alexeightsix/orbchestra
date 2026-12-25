package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/alexeightsix/orbs/driver"
)

type body struct {
	Name     string          `json:"name" about:"Letters, digits and dashes. xyz becomes orb-xyz."`
	Pattern  string          `json:"pattern" about:"Instead of a name, for this orb: like the setting names.pattern."`
	Priority string          `json:"priority" enum:"low normal high" about:"How much of the pool it gets beside others. A new orb is normal if left out."`
	For      string          `json:"for" format:"go-duration" about:"How long the priority lasts, like 30m or 2h; then it is normal again. For low and high. Left out: until it is changed."`
	In       string          `json:"in" format:"go-duration" about:"After how long, like 30m or 2h. Left out: 1h."`
	Command  []string        `json:"command" about:"The program and its arguments. No shell reads them, and the program can't start with a dash."`
	Root     bool            `json:"root" about:"As root, not as the orb's user."`
	Key      string          `json:"key" about:"A key that GET /v1/config lists, or copy.\"SOURCE\"."`
	Value    json.RawMessage `json:"value" about:"Of the setting's type, or as text. null is the default again."`
	Text     *string         `json:"text" about:"At most 64 KB."`
}

type (
	argv struct {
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
	query       string // a parameter: what it is for
	answer      any    // its type
	do          func(r *Runtime, req *http.Request, b body) (any, error)
}

func routes() []route {
	name := func(req *http.Request) string { return req.PathValue("name") }
	return []route{
		{id: "listOrbs", call: "GET /v1/orbs", cli: "orbs list --json", about: "All orbs, by name. Only those being made while the driver is off: GET /v1/pool is null then.", answer: []Orb{},
			do: func(r *Runtime, _ *http.Request, _ body) (any, error) { return r.List() }},
		{id: "createOrb", call: "POST /v1/orbs", cli: "orbs create NAME", about: "Make an orb. Without a name it gets one from the setting names.pattern. Answers at once: ask for it until its state isn't creating.", takes: "name? pattern? priority? for?", answer: Orb{},
			do: func(r *Runtime, _ *http.Request, b body) (any, error) {
				if b.Name == "" {
					return r.CreateNamed(b.Pattern, b.Priority, b.For)
				} else if b.Pattern != "" {
					return nil, fail(400, "Send a name or a pattern, not both.")
				}
				return r.Create(b.Name, b.Priority, b.For)
			}},
		{id: "suggestName", call: "GET /v1/name", about: "A free name, as an orb made without one gets. It isn't kept for you.", query: "pattern: instead of names.pattern", answer: newName{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				name, err := r.NewName(req.URL.Query().Get("pattern"))
				return newName{name}, err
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
		{id: "deleteOrbLater", call: "POST /v1/orbs/{name}/gc", cli: "orbs gc NAME --in 1h", about: "Mark it: it is destroyed after a while, but not while its shell is open. Marking it again replaces the time.", takes: "in?", answer: Orb{},
			do: func(r *Runtime, req *http.Request, b body) (any, error) { return r.SetGC(name(req), b.In) }},
		{id: "keepOrb", call: "DELETE /v1/orbs/{name}/gc", cli: "orbs gc NAME --cancel", about: "Take the mark away.", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return r.CancelGC(name(req)) }},
		{id: "attachOrb", call: "POST /v1/orbs/{name}/attach", cli: "orbs shell NAME", about: "The command that opens its shell, for a terminal. Starts it.", answer: argv{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				command, err := r.Attach(name(req))
				return argv{command}, err
			}},
		{id: "runInOrb", call: "POST /v1/orbs/{name}/exec", cli: "orbs run NAME CMD...", about: "The command that runs a command in it. Starts the orb, but not the command: run argv yourself, so its output is yours.", takes: "command root?", answer: argv{},
			do: func(r *Runtime, req *http.Request, b body) (any, error) {
				command, err := r.Exec(name(req), b.Root, b.Command)
				return argv{command}, err
			}},
		{id: "orbLog", call: "GET /v1/orbs/{name}/logs", cli: "orbs logs NAME", about: "How it was made and updated, also when it is gone. Answered at once and whole: it doesn't follow the log.", answer: logText{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				text, err := r.Log(name(req))
				return logText{text}, err
			}},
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
			var b body
			if req.ContentLength != 0 {
				if err := json.NewDecoder(req.Body).Decode(&b); err != nil {
					answer(w, 400, problem{"Send a JSON object: " + err.Error()})
					return
				}
			}
			value, err := route.do(r, req, b)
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
	return mux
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
	go r.Share()
	go r.Sweep()
	go r.Collect()

	server := http.Server{Handler: r.Handler()}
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
	return nil
}
