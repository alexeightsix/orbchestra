// Package client makes and uses orbs, disposable NixOS machines, from a Go program.
//
//	orbs := client.New()
//	orb, err := orbs.Create(ctx, "eng-123") // returns when it can be used
//	output, err := orb.Run(ctx, "uname", "-a")
//	err = orb.Delete(ctx)
//
// It talks to the daemon, `orbs serve`, on the same computer. For one on another computer,
// forward its socket, and give the path to [NewAt]:
//
//	ssh -N -L /tmp/orbs.sock:/home/you/.local/state/orbs/api.sock host
//
// Commands in an orb only run from the computer that has the orbs: [Orb.Run] and the like
// start a program there.
//
// Package api, below this one, is generated from the API's description, openapi.json.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/alexeightsix/orbchestra/client/api"
)

// This file has what the API's description can't say: the socket, errors, waiting for an orb
// and running a command in it. The calls themselves are in calls.go.

// Client asks the daemon.
type Client struct {
	calls *api.ClientWithResponses
}

// Orb is one machine, as it was at the last call. [Orb.Refresh] asks again.
type Orb struct {
	api.Orb
	client *Client
}

// New returns a client of this user's daemon, or of the one whose socket is in ORBS_SOCKET.
func New() *Client {
	socket := os.Getenv("ORBS_SOCKET")
	if socket == "" {
		home, _ := os.UserHomeDir()
		socket = filepath.Join(home, ".local/state/orbs/api.sock")
	}
	return NewAt(socket)
}

// NewAt returns a client of the daemon that has this socket.
func NewAt(socket string) *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "unix", socket)
	}
	checked := &checkedClient{http.Client{Transport: &http.Transport{DialContext: dial}}}
	// The only error is about a wrong address, and this one is right. Any host name will do.
	calls, _ := api.NewClientWithResponses("http://orbs", api.WithHTTPClient(checked))
	return &Client{calls}
}

// Error is an answer of the daemon that says no.
type Error struct {
	Status int    // 400: the request, 404: no such orb, 409: not in its present state, 500: anything else
	Reason string // for people
}

func (e *Error) Error() string { return e.Reason }

// IsNotFound says that the error is about an orb that doesn't exist.
func IsNotFound(err error) bool {
	var refused *Error
	return errors.As(err, &refused) && refused.Status == http.StatusNotFound
}

// ErrNotRunning says that no daemon listens on the socket.
var ErrNotRunning = errors.New("the daemon isn't running: start `orbs serve`")

// checkedClient turns answers that say no into an [Error], for all calls.
type checkedClient struct{ http http.Client }

// Do sends a request.
func (c *checkedClient) Do(request *http.Request) (*http.Response, error) {
	request.Header.Set("Orbs-Client", "go-sdk") // for the API log
	response, err := c.http.Do(request)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil, ErrNotRunning
	}
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 400 {
		return response, nil
	}
	defer response.Body.Close()
	var problem api.Problem
	if json.NewDecoder(response.Body).Decode(&problem) != nil || problem.Error == "" {
		problem.Error = response.Status
	}
	return nil, &Error{response.StatusCode, problem.Error}
}

// Wait returns when the orb can be used. If it couldn't be made or updated, the error is why.
func (orb *Orb) Wait(ctx context.Context) error {
	for {
		if err := orb.Refresh(ctx); err != nil {
			return err
		}
		if orb.Error != "" {
			return fmt.Errorf("%s: %s", orb.Name, orb.Error)
		}
		if orb.State != api.Creating && orb.State != api.Updating {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Run runs a program in the orb, as its user in the home folder, and returns what it prints.
// No shell reads the arguments. A stopped orb is started.
func (orb *Orb) Run(ctx context.Context, program string, arguments ...string) (string, error) {
	command, id, err := orb.command(ctx, api.RunInOrbJSONRequestBody{Command: append([]string{program}, arguments...)})
	if err != nil {
		return "", err
	}
	var problems bytes.Buffer
	command.Stderr = &problems
	output, err := command.Output()
	if command.ProcessState != nil { // it was started
		orb.reportEnd(ctx, id, command.ProcessState.ExitCode())
	}
	if err != nil {
		return string(output), fmt.Errorf("%s in %s: %w: %s", program, orb.Name, err, bytes.TrimSpace(problems.Bytes()))
	}
	return string(output), nil
}

// reportEnd is for the daemon's API log, which can't see how a command ended. If it fails, only
// that line is missing.
func (orb *Orb) reportEnd(ctx context.Context, id string, exitCode int) {
	ctx = context.WithoutCancel(ctx) // a command that was canceled has ended too
	orb.client.calls.EndRunWithResponse(ctx, orb.Name, id, api.EndRunJSONRequestBody{Code: exitCode})
}

// Command is [Orb.Run] for a program whose input or output you want to connect yourself, for
// example to read it while it runs. Start the command that it returns. The API log shows that
// it was asked for, not how it ended.
func (orb *Orb) Command(ctx context.Context, program string, arguments ...string) (*exec.Cmd, error) {
	command, _, err := orb.command(ctx, api.RunInOrbJSONRequestBody{Command: append([]string{program}, arguments...)})
	return command, err
}

// RootCommand is [Orb.Command] as root.
func (orb *Orb) RootCommand(ctx context.Context, program string, arguments ...string) (*exec.Cmd, error) {
	command, _, err := orb.command(ctx, api.RunInOrbJSONRequestBody{Command: append([]string{program}, arguments...), Root: true})
	return command, err
}

// command also returns the ID that reportEnd needs.
func (orb *Orb) command(ctx context.Context, body api.RunInOrbJSONRequestBody) (*exec.Cmd, string, error) {
	answer, err := orb.client.calls.RunInOrbWithResponse(ctx, orb.Name, body)
	if err != nil {
		return nil, "", err
	}
	return localCommand(ctx, answer.JSON200.Argv), answer.JSON200.ID, nil
}

// StartInShell starts a program, such as a coding agent, in the orb's shell and returns while
// it runs. `orbs shell` then shows it, and gives the shell when it ends. It fails if someone
// opened the shell before.
func (orb *Orb) StartInShell(ctx context.Context, program string, arguments ...string) error {
	script := []string{"-c", startInShell, "sh", program}
	if _, err := orb.Run(ctx, "sh", append(script, arguments...)...); err != nil {
		return err
	}
	return orb.setGitName(ctx)
}

// startInShell is for sh, with the program and its arguments as "$@". dtach keeps a terminal
// open without a window; .orbs-shell is the one that `orbs shell` shows. In it the user's own
// shell runs "$@", and then becomes a normal shell. No shell reads what is in the arguments.
const startInShell = `if dtach -p .orbs-shell </dev/null >/dev/null 2>&1; then
	echo "its shell is already open" >&2
	exit 1
fi
rm -f .orbs-shell # left by an orb that was stopped
shell=$(getent passwd "$(id -un)" | cut -d: -f7)
exec dtach -n .orbs-shell -r winch "$shell" -ic '"$@"; exec "$0"' "$shell" "$@"`

// setGitName makes commits in the orb the owner's. The daemon does that when it is asked how to
// open the shell. After the program has started, because someone else could open the shell first.
func (orb *Orb) setGitName(ctx context.Context) error {
	_, err := orb.ShellCommand(ctx)
	return err
}

// WillBeDeleted says that [Orb.DeleteIn] was called, and [Orb.Keep] was not. GCAt is when.
func (orb *Orb) WillBeDeleted() bool { return !orb.GCAt.IsZero() }

// localCommand makes a command from the daemon's answer: a program of this computer, such as
// `orb` or `incus`, that reaches into the orb.
func localCommand(ctx context.Context, words []string) *exec.Cmd {
	return exec.CommandContext(ctx, words[0], words[1:]...)
}
