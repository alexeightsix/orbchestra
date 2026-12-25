package main

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
	"github.com/alexeightsix/orbchestra/runtime"
)

const usage = `Orbchestra: disposable NixOS machines for coding agents

usage: orbs [COMMAND]

  (no command)       all of this on one screen, in a terminal
  create [NAME]      make an orb (NAME is xyz or orb-xyz). Without a name it gets one, and only
                     that is printed; --pattern "bug-{noun}" says what kind.
                     --priority low|high [--for 30m] as below
  shell NAME         open its shell, waiting for it if it is being made
  run NAME CMD...    run a command in it
  clone NAME [NEW]   another orb goes on with the newest coding session of NAME, from the same
                     point: its conversation, and its project folder with git history,
                     branch and changes. NAME keeps working. Takes what create takes, and
                     --session ID, --folder DIR, --agent claude|codex, --count N,
                     --to HOST: the orb is made on that host by its orbs, over ssh
  move NAME [NEW]    the same, but the agent in NAME ends and NAME stops
  clone|move --from-host [NEW]
                     the session of Claude Code or Codex in this folder, from this computer
  list [--json]      the orbs
  start | stop NAME
  rename NAME NEW
  update NAME        apply the flake and module as they are now
  destroy NAME       delete it and everything in it
  gc NAME            destroy it in an hour, or --in 30m; --cancel keeps it
  priority NAME [low|normal|high]
                     its part of the pool beside others; --for 30m: then normal again
  wait NAME          until it can be used
  logs NAME          what was done to it, also when it is gone
  logs --api         who did what: every call of the API, and what the daemon did by itself.
                     -f goes on; --all has reads too; --failed, --orb NAME, --by WHO, --since 2h
  top                what each one uses and may use, live
  config             all settings; also: config get KEY, set KEY VALUE, unset KEY
  prompt             what agents in orbs are told; also: prompt show | edit | set FILE | reset,
                     and --for claude, codex or opencode for what only that one is told
  key                save a Tailscale key, so orbs join and leave by themselves
  api METHOD PATH [JSON]
  schema             the API, as an OpenAPI document
  guide              how a coding agent makes and uses orbs
  serve              the daemon that all of these ask`

// The API's description is docs/openapi.json. Run `go generate ./...` after changing a route.
//
//go:generate sh -c "go run . schema >docs/openapi.json"

//go:embed guide.md
var guide string

//go:embed nix/prompt.md
var defaultPrompt string

func main() {
	if err := run(os.Args[1:]); err != nil {
		var code exitCode
		if errors.As(err, &code) {
			os.Exit(int(code))
		}
		fmt.Fprintln(os.Stderr, "orbs:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	command, args := append(args, "")[0], args[min(1, len(args)):]
	clientName = strings.TrimSpace("orbs " + cmp.Or(command, "ui"))
	options := map[string]string{}
	for _, name := range map[string][]string{
		"create": createOptions, "clone": slices.Concat(createOptions, sessionOptions, []string{"--count"}), "move": slices.Concat(createOptions, sessionOptions),
		"priority": {"--for"}, "gc": {"--in"}, "logs": {"--orb", "--by", "--since"}}[command] {
		if i := slices.Index(args, name); i >= 0 {
			if i+1 == len(args) || args[i+1] == "" {
				return errors.New(usage)
			}
			options[name] = args[i+1]
			args = slices.Concat(args[:i], args[i+2:])
		}
	}
	if command == "logs" && slices.Contains(args, "--api") {
		return apiLog(args, options)
	}
	if command == "logs" && len(options) > 0 {
		return errors.New(usage)
	}
	fromHost := command == "clone" || command == "move"
	if fromHost = fromHost && slices.Contains(args, "--from-host"); fromHost {
		args = slices.DeleteFunc(args, func(arg string) bool { return arg == "--from-host" })
	}
	takes := map[string]int{"shell": 1, "start": 1, "stop": 1, "rename": 2, "update": 1, "destroy": 1, "wait": 1, "logs": 1}
	if n, ok := takes[command]; ok && len(args) != n || command == "run" && len(args) < 2 || command == "api" && len(args) < 2 {
		return errors.New(usage)
	}
	var path string
	if len(args) > 0 {
		path = "/v1/orbs/" + url.PathEscape(args[0])
	}
	switch command {
	case "":
		if isTerminal(os.Stdin) && isTerminal(os.Stdout) {
			return fullScreen(false)
		}
	case "serve":
		return serve()
	case "guide":
		fmt.Print(guide)
		return nil
	case "list":
		return list(slices.Contains(args, "--json"))
	case "create":
		if len(args) > 1 {
			break
		}
		name := strings.Join(args, "")
		if len(args) == 1 && name == "" {
			return errors.New("the name is empty")
		}
		var made runtime.Orb
		if err := call("POST", "/v1/orbs", newOrbBody(name, options), &made); err != nil {
			return err
		}
		return finish(made, name != "")
	case "clone", "move":
		return transfer(command, fromHost, args, options)
	case "gc":
		if len(args) == 2 && args[1] == "--cancel" && options["--in"] == "" {
			return change("DELETE", path+"/gc", nil, func(o runtime.Orb) string { return o.Name + " stays." })
		} else if len(args) == 1 {
			return change("POST", path+"/gc", map[string]string{"in": options["--in"]}, func(o runtime.Orb) string {
				return fmt.Sprintf("%s is deleted in%s. Keep it: orbs gc %s --cancel", o.Name, timed("", o.GCLeft), o.Name)
			})
		}
	case "priority":
		if len(args) == 2 {
			return change("POST", path+"/priority", map[string]string{"priority": args[1], "for": options["--for"]},
				func(o runtime.Orb) string { return "Priority of " + o.Name + ": " + timed(o.Priority, o.PriorityLeft) })
		} else if len(args) == 1 && options["--for"] == "" {
			var orb runtime.Orb
			err := call("GET", path, nil, &orb)
			if err == nil {
				fmt.Println(timed(orb.Priority, orb.PriorityLeft))
			}
			return err
		}
	case "wait":
		orb, err := follow(os.Stdout, path, "running", "stopped", "login")
		if unusable(orb) {
			return err
		}
		fmt.Println(orb.State)
		return nil
	case "shell":
		return shell(path)
	case "run":
		return runIn(path+"/exec", args[1:])
	case "start":
		return change("POST", path+"/start", nil, func(o runtime.Orb) string { return "Started " + o.Name + "." })
	case "stop":
		return change("POST", path+"/stop", nil, func(o runtime.Orb) string { return "Stopped " + o.Name + "." })
	case "update":
		if err := call("POST", path+"/update", nil, nil); err != nil {
			return err
		}
		orb, err := follow(os.Stdout, path, "running", "stopped")
		if err == nil {
			fmt.Println("Updated " + orb.Name + ".")
		}
		return err
	case "rename":
		return change("PATCH", path, map[string]string{"name": args[1]}, func(o runtime.Orb) string { return "Renamed it to " + o.Name + "." })
	case "destroy":
		name, err := runtime.CleanName(args[0])
		if err == nil {
			err = change("DELETE", path, nil, func(runtime.Orb) string { return "Deleted " + name + "." })
		}
		return err
	case "config":
		return config(args)
	case "prompt":
		return basePrompt(args)
	case "schema":
		text, err := runtime.SchemaText()
		fmt.Print(string(text))
		return err
	case "logs":
		var answer struct{ Log string }
		err := call("GET", path+"/logs", nil, &answer)
		fmt.Print(answer.Log)
		return err
	case "top":
		return fullScreen(true)
	case "key":
		return key()
	case "api":
		var body any
		if len(args) > 2 {
			body = json.RawMessage(args[2])
		}
		var answer json.RawMessage
		err := call(args[0], args[1], body, &answer)
		if err == nil {
			fmt.Println(string(answer))
		}
		return err
	}
	return errors.New(usage)
}

// createOptions are what create takes, and so do clone and move: the same flags, in the
// same body. A new one is added here and in runtime.NewOrb.
var createOptions = []string{"--pattern", "--priority", "--for"}

// sessionOptions say which session clone and move take.
var sessionOptions = []string{"--session", "--folder", "--agent", "--to"}

func newOrbBody(name string, options map[string]string) map[string]any {
	return map[string]any{"name": name, "pattern": options["--pattern"], "priority": options["--priority"], "for": options["--for"]}
}

// finish shows the progress of a new orb, and says its name when it is ready. An orb that got
// its name from us says only that, for scripts.
func finish(made runtime.Orb, named bool) error {
	progress := os.Stdout
	if !named {
		progress = os.Stderr
	}
	if _, err := follow(progress, "/v1/orbs/"+made.Name, "running", "stopped", "login"); err != nil {
		return err
	}
	if named {
		fmt.Println(made.Name + " is ready.")
	} else {
		fmt.Println(made.Name)
	}
	return nil
}

// transfer is clone and move. The session is in an orb, or on this computer: the one of the
// folder that this runs in.
func transfer(command string, fromHost bool, args []string, options map[string]string) error {
	var from string
	if !fromHost && len(args) > 0 {
		from, args = args[0], args[1:]
	} else if !fromHost {
		return errors.New(usage)
	}
	if len(args) > 1 {
		return errors.New(usage)
	}
	name := strings.Join(args, "")
	body := newOrbBody(name, options)
	body["from"], body["session"], body["agent"], body["folder"], body["to"] = from, options["--session"], options["--agent"], options["--folder"], options["--to"]
	if fromHost {
		folder, err := filepath.Abs(options["--folder"]) // without one, the folder that this runs in
		if err != nil {
			return err
		}
		body["folder"] = folder
	}
	if count := options["--count"]; count != "" {
		n, err := strconv.Atoi(count)
		if err != nil || n < 1 {
			return fmt.Errorf("--count is a number, like 3, not %q", count)
		}
		body["count"] = n
	}
	var made []runtime.Orb
	if err := call("POST", "/v1/sessions/"+command, body, &made); err != nil {
		return err
	}
	for _, orb := range made {
		if options["--to"] != "" { // it is on that host: there is nothing to follow here
			fmt.Println(strings.Join(append(orb.Log, orb.Name+" on "+options["--to"]+" is ready."), "\n"))
		} else if err := finish(orb, name != ""); err != nil {
			return err
		}
	}
	return nil
}

func serve() error {
	runtime.DefaultPrompt = defaultPrompt
	config, err := runtime.LoadConfig()
	if err != nil {
		return err
	}
	d, err := driver.New(config.Driver, driver.User{Name: config.User, ID: config.UID})
	if err != nil {
		return err
	}
	log.Printf("%s, on %s", d.Name(), runtime.SocketPath())
	return runtime.New(driver.Cache(d)).Serve()
}

// clientName is what the API log calls this command.
var clientName = "orbs"

var client = http.Client{Transport: &http.Transport{
	DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", runtime.SocketPath())
	},
}}

func call(method, path string, body, answer any) error {
	var data io.Reader
	if body != nil {
		text, err := json.Marshal(body)
		if err != nil {
			return err
		}
		data = bytes.NewReader(text)
	}
	req, err := http.NewRequest(method, "http://orbs"+path, data)
	if err != nil {
		return err
	}
	req.Header.Set("Orbs-Client", cmp.Or(os.Getenv("ORBS_CLIENT"), clientName)) // a program that runs orbs can name itself
	from, _, _ := strings.Cut(os.Getenv("SSH_CONNECTION"), " ")
	machine := "" // a loopback address says nothing about it, so the orb's SSH client tells (nix/machine.nix)
	if address, err := netip.ParseAddr(from); err == nil && address.IsLoopback() {
		machine = os.Getenv("LC_ORBS_NAME")
	}
	for name, value := range map[string]string{"Orbs-From": from, "Orbs-Machine": machine, "Orbs-Block": os.Getenv("REX_BLOCK")} {
		if value != "" && plain(value) == value {
			req.Header.Set(name, value)
		}
	}
	res, err := client.Do(req)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return errors.New("the daemon isn't running: start `orbs serve`")
	} else if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		var failed struct{ Error string }
		if json.NewDecoder(res.Body).Decode(&failed) != nil || failed.Error == "" {
			failed.Error = res.Status
		}
		return errors.New(failed.Error)
	}
	if answer == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(answer)
}

// change does something to an orb and says that it is done.
func change(method, path string, body any, done func(runtime.Orb) string) error {
	var orb runtime.Orb
	err := call(method, path, body, &orb)
	if err == nil {
		fmt.Println(done(orb))
	}
	return err
}

func setting(key string, value any) error {
	var s runtime.Setting
	if err := call("PATCH", "/v1/config", map[string]any{"key": key, "value": value}, &s); err != nil {
		return err
	}
	text, err := json.Marshal(s.Value)
	if err == nil {
		fmt.Printf("%s is %s now.\n", s.Key, text)
	}
	return err
}

func config(args []string) error {
	asJSON := false
	if n := len(args); n > 0 && args[n-1] == "--json" && args[0] != "set" {
		args, asJSON = args[:n-1], true
	}
	do := append(args, "")[0]
	switch {
	case do == "set" && len(args) == 3:
		return setting(args[1], args[2])
	case do == "unset" && len(args) == 2:
		return setting(args[1], nil)
	case !(do == "" || do == "get" && len(args) == 2):
		return errors.New(usage)
	}
	path := "/v1/config"
	if do == "get" {
		path += "?key=" + url.QueryEscape(args[1])
	}
	var all []runtime.Setting
	if err := call("GET", path, nil, &all); err != nil {
		return err
	}
	if do == "get" {
		if asJSON {
			return json.NewEncoder(os.Stdout).Encode(all[0])
		}
		if text, ok := all[0].Value.(string); ok {
			fmt.Println(text)
			return nil
		}
		return json.NewEncoder(os.Stdout).Encode(all[0].Value)
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(all)
	}
	for _, s := range all {
		if s.Type == "table" { // its lines follow
			continue
		}
		value, err := json.Marshal(s.Value)
		if err != nil {
			return err
		}
		if fmt.Printf("%-20s %s", s.Key, value); !s.Set {
			fmt.Print("  (default)")
		}
		fmt.Println()
	}
	return nil
}

func basePrompt(args []string) error {
	path := "/v1/prompt"
	if i := slices.Index(args, "--for"); i >= 0 && i+1 < len(args) {
		path += "/" + url.PathEscape(args[i+1])
		args = slices.Delete(args, i, i+2)
	}
	do := strings.Join(args[:min(1, len(args))], "")
	if want, ok := map[string]int{"": 0, "show": 1, "edit": 1, "reset": 1, "set": 2}[do]; !ok || len(args) != want {
		return errors.New(usage)
	}
	var now runtime.Prompt
	if err := call("GET", path, nil, &now); err != nil {
		return err
	}
	text := []byte(now.Text)
	var err error
	switch do {
	case "", "show":
		for _, p := range now.Providers {
			if p.Set && do == "" {
				fmt.Fprintf(os.Stderr, "%s has its own after this: orbs prompt show --for %s\n", p.Name, p.Name)
			}
		}
		if now.Default && now.Text != "" {
			fmt.Fprintln(os.Stderr, "Not set, so orbs use the one of their machine config. Unless you changed it there:")
		} else if now.Default {
			fmt.Fprintln(os.Stderr, "Not set.")
			return nil
		}
		fmt.Println(strings.TrimRight(now.Text, "\n"))
		return nil
	case "reset":
		err = call("DELETE", path, nil, nil)
	case "set":
		if args[1] == "-" {
			text, err = io.ReadAll(os.Stdin)
		} else {
			text, err = os.ReadFile(args[1])
		}
		if err == nil {
			err = call("PUT", path, map[string]string{"text": string(text)}, nil)
		}
	case "edit":
		var file string
		if file, text, err = edited(text); err != nil {
			return err
		}
		if string(text) == now.Text {
			os.Remove(file)
			fmt.Println("Nothing changed.")
			return nil
		}
		if err = call("PUT", path, map[string]string{"text": string(text)}, nil); err != nil {
			return fmt.Errorf("%w\nWhat you wrote is in %s", err, file)
		}
		os.Remove(file)
	}
	if err == nil {
		fmt.Println("Saved. Running orbs get it now, others when they start. Agents that already run keep the old one until they are restarted.")
	}
	return err
}

// edited is the text after the user's editor, and the file that it is in.
func edited(text []byte) (path string, after []byte, err error) {
	file, err := os.CreateTemp("", "orbs-prompt-*.md")
	if err != nil {
		return "", nil, err
	}
	_, err = file.Write(text)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", nil, err
	}
	editor := cmp.Or(os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi")
	command := exec.Command("sh", "-c", editor+` "$1"`, "sh", file.Name()) // it may have flags
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	interrupts := make(chan os.Signal, 1) // Ctrl+C is for the editor
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	if err := command.Run(); err != nil {
		return "", nil, fmt.Errorf("%s: %w. Nothing was saved; the text is in %s", editor, err, file.Name())
	}
	after, err = os.ReadFile(file.Name())
	return file.Name(), after, err
}

// timed is a word with the time that is left, in short: high 25m.
func timed(what string, seconds int) string {
	switch {
	case seconds == 0:
		return what
	case seconds <= 90*60:
		return fmt.Sprintf("%s %dm", what, (seconds+59)/60)
	}
	return fmt.Sprintf("%s %dh", what, (seconds+1800)/3600)
}

// marked says when an orb is destroyed, if it is marked.
func marked(o runtime.Orb) string {
	if o.GCLeft == 0 {
		return ""
	}
	return timed("gc", o.GCLeft)
}

func list(asJSON bool) error {
	orbs := []runtime.Orb{}
	if err := call("GET", "/v1/orbs", nil, &orbs); err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(orbs)
	}
	for _, o := range orbs {
		fmt.Println(strings.TrimRight(fmt.Sprintf("%-30s %-10s %-10s %s", o.Name, o.State, timed(o.Priority, o.PriorityLeft), marked(o)), " "))
	}
	return nil
}

// follow shows the progress until the orb is in one of the states.
func follow(progress io.Writer, path string, until ...string) (orb runtime.Orb, err error) {
	for seen := 0; ; time.Sleep(300 * time.Millisecond) {
		orb = runtime.Orb{}
		if err := call("GET", fmt.Sprintf("%s?log=%d", path, seen), nil, &orb); err != nil {
			return orb, err
		}
		for _, line := range orb.Log {
			fmt.Fprintln(progress, line)
		}
		seen += len(orb.Log)
		if orb.Error != "" {
			return orb, errors.New(orb.Error)
		}
		if slices.Contains(until, orb.State) {
			return orb, nil
		}
	}
}

// unusable says that follow's error is about the orb itself, not about a failed update of it.
func unusable(orb runtime.Orb) bool { return orb.State == "" || orb.State == "failed" }

func shell(path string) error {
	orb, err := follow(os.Stdout, path, "running", "stopped", "login")
	if unusable(orb) {
		return err
	}
	interrupted, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	for shown := false; orb.State == "login" && interrupted.Err() == nil; time.Sleep(300 * time.Millisecond) {
		if orb.URL != "" && !shown {
			fmt.Printf("\nTo put it on Tailscale, open %s\nCtrl+C skips this.\n", orb.URL)
			shown = true
		}
		if err := call("GET", path, nil, &orb); err != nil {
			return err
		}
	}
	stop()
	return become(path+"/attach", nil)
}

// exitCode is that of the command that ran in an orb. It has said itself what was wrong.
type exitCode int

func (c exitCode) Error() string { return fmt.Sprint("exit status ", int(c)) }

// runIn runs a command in an orb and tells the API log how it ended.
func runIn(path string, command []string) error {
	var answer struct {
		ID   string
		Argv []string
	}
	if err := call("POST", path, map[string]any{"command": command}, &answer); err != nil {
		return err
	}
	run := exec.Command(answer.Argv[0], answer.Argv[1:]...)
	run.Stdin, run.Stdout, run.Stderr = os.Stdin, os.Stdout, os.Stderr
	signals := make(chan os.Signal, 10)
	signal.Notify(signals, os.Interrupt, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
	err := run.Start()
	if err != nil {
		call("POST", path+"/"+answer.ID, map[string]int{"code": 127}, nil) // it never ran, and the log should not wait for it
		return err
	}
	go func() {
		for s := range signals {
			// Ctrl+C in a terminal goes to both.
			if s == syscall.SIGTERM || s == syscall.SIGHUP || !isTerminal(os.Stdin) {
				run.Process.Signal(s)
			}
		}
	}()
	err = run.Wait()
	code := run.ProcessState.ExitCode()
	if status, ok := run.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		code = 128 + int(status.Signal())
	}
	call("POST", path+"/"+answer.ID, map[string]int{"code": code}, nil) // without the daemon it isn't logged
	if code != 0 {
		return exitCode(code)
	}
	return err
}

// apiLog prints the API log for people. A program reads GET /v1/logs/api, or the file.
func apiLog(args []string, options map[string]string) error {
	query, follow := url.Values{}, false
	for _, arg := range args {
		switch arg {
		case "--api":
		case "-f":
			follow = true
		case "--all", "--failed":
			query.Set(arg[2:], "true")
		default:
			return errors.New(usage)
		}
	}
	for name, value := range options {
		query.Set(name[2:], value)
	}
	if options["--since"] != "" {
		query.Set("limit", "10000")
	}
	key := func(l runtime.LogLine) string {
		return fmt.Sprint(l.Time.UnixNano(), l.Operation, l.Path, l.Orb, l.Job, l.By.PID)
	}
	seen := map[string]bool{}
	for {
		var lines []runtime.LogLine
		if err := call("GET", "/v1/logs/api?"+query.Encode(), nil, &lines); err != nil {
			return err
		}
		now := map[string]bool{}
		for _, l := range lines {
			if now[key(l)] = true; !seen[key(l)] {
				fmt.Println(logLine(l))
			}
		}
		if !follow {
			return nil
		}
		seen = now
		query.Set("limit", "1000")
		query.Set("since", "1m") // what is new since the last look is newer
		time.Sleep(time.Second)
	}
}

func logLine(l runtime.LogLine) string {
	result := "ok"
	if l.Code != nil {
		result = fmt.Sprint("exit ", *l.Code)
	} else if l.Status >= 400 {
		result = fmt.Sprint(l.Status)
	} else if l.Error != "" {
		result = "failed"
	}
	took := (time.Duration(l.MS) * time.Millisecond).String()
	parts := []string{l.Time.Local().Format(time.DateTime), fmt.Sprintf("%-8s", result), fmt.Sprintf("%-8s", took), cmp.Or(l.Operation, l.Method+" "+l.Path)}
	add := func(text string) { parts = append(parts, text) }
	if l.Orb != "" {
		add(l.Orb)
	}
	if l.Setting != "" {
		add(l.Setting)
		if l.Status != 0 {
			before, _ := json.Marshal(l.Old)
			after, _ := json.Marshal(l.New)
			add(fmt.Sprintf("%s -> %s", before, after))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(l.Params)) {
		add(name + "=" + l.Params[name])
	}
	if len(l.Command) > 0 {
		add(": " + shellWords(l.Command))
	}
	if l.Error != "" {
		add("(" + l.Error + ")")
	}
	who := cmp.Or(l.By.Client, l.By.Program, "someone")
	if l.By.Client != "" && l.By.Program != "" && !strings.HasPrefix(l.By.Client, l.By.Program) && l.By.Client != "daemon" {
		who = l.By.Program + " (" + who + ")"
	}
	add("- " + strings.Join(append([]string{who}, l.By.Parents...), " < "))
	if l.By.Address != "" {
		add("from " + cmp.Or(l.By.From, l.By.Address))
	}
	return plain(strings.Join(parts, " "))
}

// shellWords is a command as someone would type it.
func shellWords(command []string) string {
	words := make([]string, len(command))
	for i, word := range command {
		if words[i] = word; word == "" || strings.ContainsAny(word, " \t\n\"'\\$&|;<>()*?#`") {
			words[i] = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}

// become replaces this process with the command that the API answers.
func become(path string, body any) error {
	var answer struct{ Argv []string }
	if err := call("POST", path, body, &answer); err != nil {
		return err
	}
	command, err := exec.LookPath(answer.Argv[0])
	if err != nil {
		return err
	}
	return syscall.Exec(command, answer.Argv, os.Environ())
}

func key() error {
	const page = "https://login.tailscale.com/admin/settings/keys"
	fmt.Printf("On %s: Generate auth key, turn on Reusable and Ephemeral, then Generate key.\n", page)
	for _, open := range []string{"open", "xdg-open"} {
		if exec.Command(open, page).Start() == nil { // it may last as long as the browser
			break
		}
	}
	for {
		fmt.Print("Paste it here and press Enter (it stays hidden): ")
		line, err := readHidden()
		fmt.Println()
		if err != nil {
			return err
		}
		if found := regexp.MustCompile(`tskey-auth-[A-Za-z0-9-]+`).FindString(line); found != "" {
			if err := call("PUT", "/v1/key", map[string]string{"tailscale_key": found}, nil); err != nil {
				return err
			}
			fmt.Println("Saved.")
			return nil
		}
		fmt.Println("That isn't a Tailscale auth key: it starts with tskey-auth-. Try again.")
	}
}

// readHidden reads a line without showing it. The terminal is put right however it ends.
func readHidden() (string, error) {
	stty := func(flag string) {
		command := exec.Command("stty", flag)
		command.Stdin = os.Stdin
		command.Run()
	}
	interrupted, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	stty("-echo")
	defer stty("echo")
	var line string
	var err error
	done := make(chan struct{})
	go func() {
		line, err = readLine()
		close(done)
	}()
	select {
	case <-done:
		return line, err
	case <-interrupted.Done():
		return "", errors.New("interrupted")
	}
}

func readLine() (string, error) {
	var line strings.Builder
	for b := make([]byte, 1); ; {
		if _, err := os.Stdin.Read(b); err == io.EOF && line.Len() > 0 {
			return line.String(), nil
		} else if err != nil {
			return "", err
		}
		if b[0] == '\n' {
			return line.String(), nil
		}
		line.Write(b)
	}
}
