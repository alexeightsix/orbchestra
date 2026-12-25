package main

// What no generator knows about Orbchestra: its socket, its errors, waiting for an orb, and
// running a command in it. main.go uses the orbs through these.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Orbs is the generated client, with a few calls that are easier to use.
type Orbs struct{ *ClientWithResponses }

func connectToOrbs() *Orbs {
	socket := os.Getenv("ORBS_SOCKET")
	if socket == "" {
		home, _ := os.UserHomeDir()
		socket = filepath.Join(home, ".local/state/orbs/api.sock")
	}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}
	socketClient := http.Client{Transport: &http.Transport{DialContext: dial}}
	// The only error is about a wrong address, and this one is right. Any host name will do.
	client, _ := NewClientWithResponses("http://orbs", WithHTTPClient(&failingClient{socketClient}))
	return &Orbs{client}
}

// failingClient turns every answer that says no into an error.
type failingClient struct{ http.Client }

type refusal struct {
	status int
	reason string
}

func (r *refusal) Error() string { return r.reason }

func isNotFound(err error) bool {
	refused, ok := err.(*refusal)
	return ok && refused.status == http.StatusNotFound
}

func (c *failingClient) Do(request *http.Request) (*http.Response, error) {
	request.Header.Set("Orbs-Client", "linear-example") // for the API log
	response, err := c.Client.Do(request)
	if err != nil || response.StatusCode < 400 {
		return response, err
	}
	defer response.Body.Close()
	var problem Problem
	if json.NewDecoder(response.Body).Decode(&problem) != nil || problem.Error == "" {
		problem.Error = response.Status
	}
	return nil, &refusal{response.StatusCode, problem.Error}
}

func (orbs *Orbs) get(ctx context.Context, name string) (*Orb, error) {
	answer, err := orbs.GetOrbWithResponse(ctx, name, nil)
	if err != nil {
		return nil, err
	}
	return answer.JSON200, nil
}

// create returns when the orb can be used.
func (orbs *Orbs) create(ctx context.Context, name string) (*Orb, error) {
	if _, err := orbs.CreateOrbWithResponse(ctx, CreateOrbJSONRequestBody{Name: &name}); err != nil {
		return nil, err
	}
	for {
		orb, err := orbs.get(ctx, name)
		if err != nil {
			return nil, err
		}
		if orb.Error != "" {
			return nil, fmt.Errorf("%s: %s", name, orb.Error)
		}
		if orb.State != Creating && orb.State != Updating {
			return orb, nil
		}
		time.Sleep(time.Second)
	}
}

func (orbs *Orbs) deleteIn(ctx context.Context, name string, wait time.Duration) error {
	after := wait.String()
	_, err := orbs.DeleteOrbLaterWithResponse(ctx, name, DeleteOrbLaterJSONRequestBody{In: &after})
	return err
}

func (orbs *Orbs) keep(ctx context.Context, name string) error {
	_, err := orbs.KeepOrbWithResponse(ctx, name)
	return err
}

// startInShell starts a program in the orb's shell, and returns while it runs. `orbs shell`
// shows it.
func (orbs *Orbs) startInShell(ctx context.Context, name, program, task string) error {
	if err := orbs.run(ctx, name, "sh", "-c", startInShell, "sh", program, task); err != nil {
		return err
	}
	// The daemon makes commits in the orb the owner's when it is asked how to open the shell.
	_, err := orbs.AttachOrbWithResponse(ctx, name)
	return err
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

// run runs a program in the orb, as its user in the home folder. The daemon only says which
// command to run: it runs here, and the daemon is told how it ended, for the API log.
func (orbs *Orbs) run(ctx context.Context, name string, words ...string) error {
	answer, err := orbs.RunInOrbWithResponse(ctx, name, RunInOrbJSONRequestBody{Command: words})
	if err != nil {
		return err
	}
	argv := answer.JSON200.Argv
	command := exec.CommandContext(ctx, argv[0], argv[1:]...)
	runErr := command.Run()
	if command.ProcessState != nil && answer.JSON200.Id != nil { // it was started
		orbs.EndRunWithResponse(context.WithoutCancel(ctx), name, *answer.JSON200.Id, EndRunJSONRequestBody{Code: command.ProcessState.ExitCode()})
	}
	return runErr
}
