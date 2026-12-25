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
// [Orb.Run], [Orb.Command] and [Orb.ShellCommand] do not work that way: they start a program
// of the computer that has the orbs.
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

	"github.com/alexeightsix/orbs/client/api"
)

// This file has what the API's description can't say: the socket, errors, waiting for an orb
// and running a command in it. The calls themselves are in calls.go.

// Client is a connection to the daemon.
type Client struct {
	calls *api.ClientWithResponses
}

// Orb is one machine, as it was at the last call. [Orb.Refresh] asks again.
type Orb struct {
	api.Orb
	client *Client
}

// New connects to the daemon of this user, or to the socket in ORBS_SOCKET.
func New() *Client {
	socket := os.Getenv("ORBS_SOCKET")
	if socket == "" {
		home, _ := os.UserHomeDir()
		socket = filepath.Join(home, ".local/state/orbs/api.sock")
	}
	return NewAt(socket)
}

// NewAt connects to the daemon that has this socket.
func NewAt(socket string) *Client {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "unix", socket)
	}
	connection := &connection{http.Client{Transport: &http.Transport{DialContext: dial}}}
	// The only error is about a wrong address, and this one is right. Any host name will do.
	calls, _ := api.NewClientWithResponses("http://orbs", api.WithHTTPClient(connection))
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

type connection struct{ http http.Client }

// Do sends a request, and turns an answer that says no into an [Error].
func (c *connection) Do(request *http.Request) (*http.Response, error) {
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
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// Run runs a program in the orb, as its user in the home folder, and returns what it prints.
// No shell reads the arguments. A stopped orb is started.
func (orb *Orb) Run(ctx context.Context, program string, arguments ...string) (string, error) {
	command, err := orb.Command(ctx, program, arguments...)
	if err != nil {
		return "", err
	}
	var problems bytes.Buffer
	command.Stderr = &problems
	output, err := command.Output()
	if err != nil {
		return string(output), fmt.Errorf("%s in %s: %w: %s", program, orb.Name, err, bytes.TrimSpace(problems.Bytes()))
	}
	return string(output), nil
}

// Command is [Orb.Run] for a program whose input or output you want to connect yourself, for
// example to read it while it runs. Start the command that it returns.
func (orb *Orb) Command(ctx context.Context, program string, arguments ...string) (*exec.Cmd, error) {
	return orb.command(ctx, api.RunInOrbJSONRequestBody{Command: append([]string{program}, arguments...)})
}

// RootCommand is [Orb.Command] as root.
func (orb *Orb) RootCommand(ctx context.Context, program string, arguments ...string) (*exec.Cmd, error) {
	return orb.command(ctx, api.RunInOrbJSONRequestBody{Command: append([]string{program}, arguments...), Root: true})
}

func (orb *Orb) command(ctx context.Context, body api.RunInOrbJSONRequestBody) (*exec.Cmd, error) {
	answer, err := orb.client.calls.RunInOrbWithResponse(ctx, orb.Name, body)
	if err != nil {
		return nil, err
	}
	return localCommand(ctx, answer.JSON200.Argv), nil
}

// localCommand is a program of this computer that reaches into the orb.
func localCommand(ctx context.Context, words []string) *exec.Cmd {
	return exec.CommandContext(ctx, words[0], words[1:]...)
}
