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
	Name    string          `json:"name" about:"Letters, digits and dashes. xyz becomes orb-xyz."`
	Command []string        `json:"command" about:"The program and its arguments. No shell reads them."`
	Root    bool            `json:"root" about:"As root, not as the orb's user."`
	Key     string          `json:"key" about:"A key that GET /v1/config lists, or copy.\"SOURCE\"."`
	Value   json.RawMessage `json:"value" about:"Of the setting's type, or as text. null is the default again."`
	Text    *string         `json:"text" about:"At most 64 KB."`
}

type (
	argv struct {
		Argv []string `json:"argv" about:"Run this yourself, with your own terminal or pipes."`
	}
	logText struct {
		Log string `json:"log"`
	}
)

// route is a call of the API. Schema tells the rest of the world about it.
type route struct {
	call, about string
	takes       string // the fields of the body that it reads
	query       string // a parameter: what it is for
	answer      any    // its type
	do          func(r *Runtime, req *http.Request, b body) (any, error)
}

func routes() []route {
	name := func(req *http.Request) string { return req.PathValue("name") }
	return []route{
		{call: "GET /v1/orbs", about: "All orbs.", answer: []Orb{},
			do: func(r *Runtime, _ *http.Request, _ body) (any, error) { return r.List() }},
		{call: "POST /v1/orbs", about: "Make an orb. Answers at once: ask for it until its state isn't creating.", takes: "name", answer: Orb{},
			do: func(r *Runtime, _ *http.Request, b body) (any, error) { return r.Create(b.Name) }},
		{call: "GET /v1/orbs/{name}", about: "One orb.", query: "log: how many lines of its log to leave out, those you have", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				o, err := r.Get(name(req))
				from, _ := strconv.Atoi(req.URL.Query().Get("log"))
				o.Log = o.Log[min(max(from, 0), len(o.Log)):]
				return o, err
			}},
		{call: "PATCH /v1/orbs/{name}", about: "Rename it.", takes: "name", answer: Orb{},
			do: func(r *Runtime, req *http.Request, b body) (any, error) { return r.Rename(name(req), b.Name) }},
		{call: "DELETE /v1/orbs/{name}", about: "Destroy it and everything in it.",
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return nil, r.Destroy(name(req)) }},
		{call: "POST /v1/orbs/{name}/start", about: "Start it.", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return r.Start(name(req)) }},
		{call: "POST /v1/orbs/{name}/stop", about: "Stop it.", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return r.Stop(name(req)) }},
		{call: "POST /v1/orbs/{name}/update", about: "Apply the flake as it is now. Answers at once: ask for it until its state isn't updating.", answer: Orb{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) { return r.Update(name(req)) }},
		{call: "POST /v1/orbs/{name}/attach", about: "The command that opens its shell, for a terminal. Starts it.", answer: argv{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				command, err := r.Attach(name(req))
				return argv{command}, err
			}},
		{call: "POST /v1/orbs/{name}/exec", about: "The command that runs a command in it. Starts it.", takes: "command root?", answer: argv{},
			do: func(r *Runtime, req *http.Request, b body) (any, error) {
				command, err := r.Exec(name(req), b.Root, b.Command)
				return argv{command}, err
			}},
		{call: "GET /v1/orbs/{name}/logs", about: "How it was made and updated, also when it is gone.", answer: logText{},
			do: func(r *Runtime, req *http.Request, _ body) (any, error) {
				text, err := r.Log(name(req))
				return logText{text}, err
			}},
		{call: "GET /v1/pool", about: "The cores and memory that orbs share, a few seconds old at most. null while the driver is off.", answer: &Pool{},
			do: func(r *Runtime, _ *http.Request, _ body) (any, error) { return r.Pool(), nil }},
		{call: "GET /v1/config", about: "The settings in effect, with their types, defaults and ranges.", query: "key: only this one", answer: []Setting{},
			do: func(_ *Runtime, req *http.Request, _ body) (any, error) { return Settings(req.URL.Query().Get("key")) }},
		{call: "PATCH /v1/config", about: "Change a setting. Applies at once, but driver, user and uid when the daemon restarts.", takes: "key value", answer: Setting{},
			do: func(_ *Runtime, _ *http.Request, b body) (any, error) {
				if b.Key == "" || b.Value == nil {
					return nil, fail(400, "Send a key and a value. null is the default again.")
				}
				return SetSetting(b.Key, b.Value)
			}},
		{call: "GET /v1/prompt", about: "The base prompt: what all agents in orbs are told.", answer: Prompt{}, do: getPrompt},
		{call: "PUT /v1/prompt", about: "Set the base prompt.", takes: "text", answer: Prompt{}, do: putPrompt},
		{call: "DELETE /v1/prompt", about: "Back to the base prompt of the machine config.", answer: Prompt{}, do: deletePrompt},
		{call: "GET /v1/prompt/{provider}", about: "What one agent is told after the base prompt.", answer: Prompt{}, do: getPrompt},
		{call: "PUT /v1/prompt/{provider}", about: "Set the prompt of one agent.", takes: "text", answer: Prompt{}, do: putPrompt},
		{call: "DELETE /v1/prompt/{provider}", about: "Remove the prompt of one agent.", answer: Prompt{}, do: deletePrompt},
		{call: "GET /v1/schema", about: "This document.", answer: map[string]any{},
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
