package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/alexeightsix/orbchestra/runtime"
)

// Everything here is a client of the API, like any other.

// clientName is what the API log calls this command.
var clientName = "orbs"

var client = http.Client{Transport: &http.Transport{
	DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", runtime.SocketPath())
	},
}}

// open sends a request and returns the answer, for the caller to read and close. An answer
// that says no becomes an error.
func open(method, path string, body any) (*http.Response, error) {
	return openUntil(context.Background(), method, path, body)
}

// openUntil is open for an answer that has no end of its own: it ends with ctx.
func openUntil(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var data io.Reader
	if body != nil {
		text, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		data = bytes.NewReader(text)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://orbs"+path, data)
	if err != nil {
		return nil, err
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
		return nil, errors.New("the daemon isn't running: start `orbs system serve`")
	} else if err != nil {
		return nil, err
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		var failed struct{ Error string }
		if json.NewDecoder(res.Body).Decode(&failed) != nil || failed.Error == "" {
			failed.Error = res.Status
		}
		return nil, errors.New(failed.Error)
	}
	return res, nil
}

// call sends a request and decodes the JSON that answers it, if the caller wants it.
func call(method, path string, body, answer any) error {
	res, err := open(method, path, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if answer == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(answer)
}

// copyTo writes what a request answers as it comes: a log, perhaps one that is followed.
func copyTo(w io.Writer, path string) error {
	res, err := open("GET", path, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(w, res.Body)
	return err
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

// usable are the states of an orb that can be worked in.
var usable = []string{"running", "stopped", "login"}

// unusable says that follow's error is about the orb itself, not about a failed update of it.
func unusable(orb runtime.Orb) bool { return orb.State == "" || orb.State == "failed" }

// exitCode is that of the command that ran in an orb, or what orbs itself exits with when
// it has said what was wrong already.
type exitCode int

func (c exitCode) Error() string { return fmt.Sprint("exit status ", int(c)) }

// The exit codes of a command that runs another, as Docker's: 125 is for orbs itself.
const (
	failedItself  = 125
	notExecutable = 126
	notFound      = 127
)

// runChild runs a command with this one's input and output, and returns how it ended. A
// signal that a terminal sends to both is left to the command.
func runChild(argv []string) (code int, err error) {
	run := exec.Command(argv[0], argv[1:]...)
	run.Stdin, run.Stdout, run.Stderr = os.Stdin, os.Stdout, os.Stderr
	return finishChild(run)
}

func finishChild(run *exec.Cmd) (int, error) {
	signals := make(chan os.Signal, 10)
	signal.Notify(signals, os.Interrupt, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	if err := run.Start(); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return notExecutable, err
		}
		return notFound, err // it never ran
	}
	go func() {
		for s := range signals {
			// Ctrl+C in a terminal goes to both.
			if s == syscall.SIGTERM || s == syscall.SIGHUP || !isTerminal(os.Stdin) {
				run.Process.Signal(s)
			}
		}
	}()
	err := run.Wait()
	code := run.ProcessState.ExitCode()
	if status, ok := run.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		code = 128 + int(status.Signal())
	}
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		err = nil // the code says it
	}
	return code, err
}

// runInOrb asks for the command that runs something in an orb (route is exec or cp), runs
// it, and tells the API log how it ended. It returns that command's exit code.
func runInOrb(name, route string, body map[string]any, run func(argv []string) (int, error)) (int, error) {
	var answer struct {
		ID   string
		Argv []string
	}
	if err := call("POST", orbPath(name)+"/"+route, body, &answer); err != nil {
		return failedItself, err
	}
	code, err := run(answer.Argv)
	call("POST", orbPath(name)+"/exec/"+answer.ID, map[string]int{"code": code}, nil) // without the daemon it isn't logged
	return code, err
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
