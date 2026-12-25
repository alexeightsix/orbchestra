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
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/alexeightsix/orbs/driver"
	"github.com/alexeightsix/orbs/runtime"
)

const usage = `usage: orbs [COMMAND]

  (no command)       all of this on one screen, in a terminal
  create NAME        make an orb (NAME is xyz or orb-xyz)
  shell NAME         open its shell, waiting for it if it is being made
  run NAME CMD...    run a command in it
  list [--json]      the orbs
  start | stop NAME
  rename NAME NEW
  update NAME        apply the flake as it is now
  destroy NAME       delete it and everything in it
  wait NAME          until it can be used
  logs NAME          what was done to it, also when it is gone
  top                what each one uses and may use, live
  config             all settings; also: config get KEY, set KEY VALUE, unset KEY
  prompt             what agents in orbs are told; also: prompt show | edit | set FILE | reset,
                     and --for claude, codex or opencode for what only that one is told
  key                save a Tailscale key, so orbs join and leave by themselves
  api METHOD PATH [JSON]
  schema             the API, as an OpenAPI document
  guide              how a coding agent makes and uses orbs
  serve              the daemon that all of these ask`

//go:embed guide.md
var guide string

//go:embed nix/prompt.md
var defaultPrompt string

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "orbs:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	command, args := append(args, "")[0], args[min(1, len(args)):]
	takes := map[string]int{"create": 1, "shell": 1, "start": 1, "stop": 1, "rename": 2, "update": 1, "destroy": 1, "wait": 1, "logs": 1}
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
		if err := call("POST", "/v1/orbs", map[string]string{"name": args[0]}, nil); err != nil {
			return err
		}
		_, err := follow(path, "running", "stopped", "login")
		return err
	case "wait":
		orb, err := follow(path, "running", "stopped", "login")
		if unusable(orb) {
			return err
		}
		fmt.Println(orb.State)
		return nil
	case "shell":
		return shell(path)
	case "run":
		return become(path+"/exec", map[string]any{"command": args[1:]})
	case "start", "stop":
		return call("POST", path+"/"+command, nil, nil)
	case "update":
		if err := call("POST", path+"/update", nil, nil); err != nil {
			return err
		}
		_, err := follow(path, "running", "stopped")
		return err
	case "rename":
		return call("PATCH", path, map[string]string{"name": args[1]}, nil)
	case "destroy":
		return call("DELETE", path, nil, nil)
	case "config":
		return config(args)
	case "prompt":
		return basePrompt(args)
	case "schema":
		text, err := json.MarshalIndent(runtime.Schema(), "", "  ")
		if err == nil {
			fmt.Println(string(text))
		}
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
	return runtime.New(d).Serve()
}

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

func config(args []string) error {
	asJSON := false
	if n := len(args); n > 0 && args[n-1] == "--json" && args[0] != "set" {
		args, asJSON = args[:n-1], true
	}
	do := append(args, "")[0]
	switch {
	case do == "set" && len(args) == 3:
		return call("PATCH", "/v1/config", map[string]string{"key": args[1], "value": args[2]}, nil)
	case do == "unset" && len(args) == 2:
		return call("PATCH", "/v1/config", map[string]any{"key": args[1], "value": nil}, nil)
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

func list(asJSON bool) error {
	orbs := []runtime.Orb{}
	if err := call("GET", "/v1/orbs", nil, &orbs); err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(orbs)
	}
	for _, o := range orbs {
		fmt.Printf("%-30s %s\n", o.Name, o.State)
	}
	return nil
}

// follow shows the progress until the orb is in one of the states.
func follow(path string, until ...string) (orb runtime.Orb, err error) {
	for seen := 0; ; time.Sleep(300 * time.Millisecond) {
		orb = runtime.Orb{}
		if err := call("GET", fmt.Sprintf("%s?log=%d", path, seen), nil, &orb); err != nil {
			return orb, err
		}
		for _, line := range orb.Log {
			fmt.Println(line)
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
	orb, err := follow(path, "running", "stopped", "login")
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
			if err := runtime.WritePrivate(runtime.KeyPath(), []byte(found)); err != nil {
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
