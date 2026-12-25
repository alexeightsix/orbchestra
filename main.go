package main

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
	"github.com/alexeightsix/orbchestra/runtime"
)

// The API's description is docs/openapi.json. Run `go generate ./...` after changing a route.
//
//go:generate sh -c "go run . system schema >docs/openapi.json"

//go:embed guide.md
var guide string

//go:embed nix/prompt.md
var defaultPrompt string

func main() {
	root := newRoot()
	cmd, err := root.ExecuteC()
	if err == nil {
		return
	}
	var code exitCode
	if errors.As(err, &code) {
		os.Exit(int(code))
	}
	fmt.Fprintln(os.Stderr, "orbs:", err)
	if cmd.Annotations[passesExitCode] != "" {
		os.Exit(failedItself)
	}
	os.Exit(1)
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

func saveKey() error {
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

// editedText is the text after the user's editor, and the file that it is in.
func editedText(text, pattern string) (path string, after []byte, err error) {
	file, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", nil, err
	}
	_, err = file.WriteString(text)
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
