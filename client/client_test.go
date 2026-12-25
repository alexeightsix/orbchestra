package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alexeightsix/orbchestra/client"
	"github.com/alexeightsix/orbchestra/client/api"
	"github.com/alexeightsix/orbchestra/driver"
	"github.com/alexeightsix/orbchestra/runtime"
)

// openapi.json is what the routes say now, and every call in it has its method here.
func TestUpToDate(t *testing.T) {
	saved, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	now, err := json.MarshalIndent(runtime.Schema(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(saved)) != string(now) {
		t.Error("the API changed: run `go generate ./...`")
	}

	// Without case: apiLog becomes APILog.
	calls, _ := os.ReadFile("calls.go")
	byHand, _ := os.ReadFile("client.go")
	var spec struct {
		Paths map[string]map[string]struct{ OperationID string }
	}
	if err := json.Unmarshal(saved, &spec); err != nil {
		t.Fatal(err)
	}
	code := strings.ToLower(string(calls) + string(byHand))
	for path, methods := range spec.Paths {
		for method, call := range methods {
			if !strings.Contains(code, strings.ToLower("calls."+call.OperationID+"WithResponse(")) {
				t.Errorf("%s %s (%s) has no method in calls.go", method, path, call.OperationID)
			}
		}
	}
}

// machines is a driver that only remembers what it was asked to do.
type machines struct {
	driver.Driver
	all  []driver.Machine
	echo string
}

func (m *machines) Name() string                        { return "fake" }
func (m *machines) Up() bool                            { return true }
func (m *machines) RenamesRunning() bool                { return true }
func (m *machines) WholeCores() bool                    { return true }
func (m *machines) Limit(string, float64, int) error    { return nil }
func (m *machines) Pool(int, int) (int, int, error)     { return 4, 8192, nil }
func (m *machines) Machines() ([]driver.Machine, error) { return slices.Clone(m.all), nil }
func (m *machines) Start(name string) error             { m.find(name).Running = true; return nil }
func (m *machines) Stop(name string) error              { m.find(name).Running = false; return nil }
func (m *machines) Rename(old, new string) error        { m.find(old).Name = new; return nil }
func (m *machines) Delete(name string) error {
	m.all = slices.DeleteFunc(m.all, func(one driver.Machine) bool { return one.Name == name })
	return nil
}
func (m *machines) Argv(_ string, as driver.As, command ...string) []string {
	if as.Root {
		command = append([]string{"root:"}, command...)
	}
	return append([]string{m.echo}, command...)
}
func (m *machines) find(name string) *driver.Machine {
	return &m.all[slices.IndexFunc(m.all, func(one driver.Machine) bool { return one.Name == name })]
}

// connect serves the real API on a socket, with one orb, and connects to it.
func connect(t *testing.T) *client.Client {
	echo, err := exec.LookPath("echo")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "")                    // so nothing on this computer is asked or notified
	folder, err := os.MkdirTemp("", "orbs") // t.TempDir is too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(folder) })
	t.Setenv("ORBS_SOCKET", filepath.Join(folder, "s"))
	listener, err := net.Listen("unix", os.Getenv("ORBS_SOCKET"))
	if err != nil {
		t.Fatal(err)
	}
	handler := runtime.New(&machines{echo: echo, all: []driver.Machine{{ID: "1", Name: "orb-one", Running: true}}}).Handler()
	server := http.Server{Handler: handler}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return client.New()
}

func TestOrb(t *testing.T) {
	ctx, orbs := t.Context(), connect(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	expect := func(what string, ok bool) {
		t.Helper()
		if !ok {
			t.Error("not so: " + what)
		}
	}

	all, err := orbs.List(ctx)
	must(err)
	expect("one orb is listed", len(all) == 1 && all[0].Name == "orb-one")
	orb, err := orbs.Get(ctx, "one")
	must(err)
	must(orb.Wait(ctx))

	must(orb.Stop(ctx))
	expect("it is stopped", orb.State == api.Stopped)
	must(orb.Start(ctx))
	expect("it runs", orb.State == api.Running)
	must(orb.Rename(ctx, "two"))
	expect("it has the new name", orb.Name == "orb-two" && orb.ID == "1")

	output, err := orb.Run(ctx, "say", "$HOME; no shell")
	must(err)
	expect("arguments arrive as they are", output == "say $HOME; no shell\n")
	command, err := orb.RootCommand(ctx, "whoami")
	must(err)
	expect("root is asked for", slices.Equal(command.Args[1:], []string{"root:", "whoami"}))
	command, err = orb.ShellCommand(ctx)
	must(err)
	expect("the shell is kept by dtach", strings.Contains(strings.Join(command.Args, " "), "dtach"))
	must(orb.StartInShell(ctx, "claude", "Fix it"))

	log, err := orbs.APILog(ctx, api.APILogParams{Orb: "two", Limit: 1000})
	must(err)
	expect("the log says how the command ended, and who ran it", slices.ContainsFunc(log, func(line api.LogLine) bool {
		return line.Operation == "runEnded" && line.By.Client == "go-sdk" && slices.Contains(line.Command, "say")
	}))

	must(orb.SetPriority(ctx, "high", time.Hour))
	expect("high for an hour", orb.Priority == "high" && orb.PriorityLeft > 3590 && time.Until(orb.PriorityUntil) > 59*time.Minute)
	must(orb.SetPriority(ctx, "low", 0))
	expect("low without an end", orb.Priority == "low" && orb.PriorityUntil.IsZero())
	must(orb.DeleteIn(ctx, 2*time.Hour))
	expect("marked for in two hours", time.Until(orb.GCAt) > 119*time.Minute)
	must(orb.Keep(ctx))
	expect("no longer marked", orb.GCAt.IsZero())

	must(orb.Delete(ctx))
	err = orb.Refresh(ctx)
	expect("it is gone", client.IsNotFound(err) && strings.Contains(err.Error(), "orb-two"))
}

func TestErrors(t *testing.T) {
	ctx, orbs := t.Context(), connect(t)
	var refused *client.Error
	if _, err := orbs.Create(ctx, "one"); !errors.As(err, &refused) || refused.Status != 409 || !strings.Contains(refused.Reason, "already exists") {
		t.Errorf("the name is taken: %v", err)
	}
	if _, err := orbs.Create(ctx, "../a"); !errors.As(err, &refused) || refused.Status != 400 {
		t.Errorf("the name is wrong: %v", err)
	}
	// There is no Nix in this test, so no orb can be made.
	if orb, err := orbs.Create(ctx, "three"); err == nil || orb.State != api.Failed || !strings.Contains(err.Error(), "nix") {
		t.Errorf("made %+v, %v", orb, err)
	}
	if text, err := orbs.Log(ctx, "three"); err != nil || !strings.Contains(text, "creating failed") {
		t.Errorf("the log is %q, %v", text, err)
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	if _, err := orbs.List(stopped); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	if _, err := client.NewAt("/nowhere").List(ctx); !errors.Is(err, client.ErrNotRunning) {
		t.Errorf("no daemon: %v", err)
	}
}

func TestSettings(t *testing.T) {
	ctx, orbs := t.Context(), connect(t)
	if name, err := orbs.SuggestName(ctx, "test-{number}"); err != nil || name != "orb-test-1" {
		t.Errorf("suggested %q, %v", name, err)
	}
	if pool, err := orbs.Pool(ctx); err != nil || pool != nil { // nobody measured it here
		t.Errorf("the pool is %+v, %v", pool, err)
	}
	if setting, err := orbs.ChangeSetting(ctx, "open", "claude"); err != nil || setting.Value != "claude" || !setting.Set {
		t.Errorf("set %+v, %v", setting, err)
	}
	if setting, err := orbs.ChangeSetting(ctx, "open", nil); err != nil || setting.Set {
		t.Errorf("unset %+v, %v", setting, err)
	}
	settings, err := orbs.Settings(ctx)
	if err != nil || !slices.ContainsFunc(settings, func(s api.Setting) bool { return s.Key == "orbstack.cpu" && s.Type == api.Int }) {
		t.Errorf("settings %+v, %v", settings, err)
	}
	if err := orbs.SaveTailscaleKey(ctx, "not a key"); err == nil {
		t.Error("took a wrong Tailscale key")
	}
	if err := orbs.SaveTailscaleKey(ctx, "tskey-auth-test-only"); err != nil {
		t.Error(err)
	}
	if schema, err := orbs.Schema(ctx); err != nil || schema["openapi"] == nil {
		t.Errorf("schema: %v", err)
	}

	if err := errors.Join(orbs.SetPrompt(ctx, "Be brief."), orbs.SetAgentPrompt(ctx, "claude", "")); err != nil {
		t.Fatal(err)
	}
	if prompt, err := orbs.Prompt(ctx); err != nil || prompt.Text != "Be brief." {
		t.Errorf("prompt %+v, %v", prompt, err)
	}
	if prompt, err := orbs.AgentPrompt(ctx, "claude"); err != nil || prompt.Text != "" || prompt.Default {
		t.Errorf("prompt of claude %+v, %v", prompt, err)
	}
	if err := errors.Join(orbs.ResetPrompt(ctx), orbs.ResetAgentPrompt(ctx, "claude")); err != nil {
		t.Error(err)
	}
	if prompt, err := orbs.AgentPrompt(ctx, "claude"); err != nil || !prompt.Default {
		t.Errorf("reset prompt %+v, %v", prompt, err)
	}
}
