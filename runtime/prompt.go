package runtime

import (
	"archive/tar"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alexeightsix/orbchestra/driver"
)

// The base prompt is what every agent in an orb is told. A provider's prompt comes after it
// for that agent only. The files on the host are copied to the orbs, where orbs-prompt gives
// them to the agents. Without a file, an orb has what its own config says.

const promptSize = 64 << 10

// Providers are the agents that can have a prompt of their own: those of nix/prompt.nix.
var Providers = []string{"claude", "codex", "opencode"}

// DefaultPrompt is the base that machines have unless their config says otherwise. main
// sets it.
var DefaultPrompt string

// Prompt is what the API answers about one.
type Prompt struct {
	Text      string     `json:"text" about:"What is in effect. Empty if there is none."`
	Default   bool       `json:"default" about:"It isn't set: orbs have what their machine config says."`
	Providers []Provider `json:"providers,omitempty" about:"Who can have a prompt of its own, after the base. Only with the base."`
}

type Provider struct {
	Name string `json:"name" about:"claude, codex or opencode."`
	Set  bool   `json:"set" about:"It has a prompt of its own."`
}

// promptPath is the file of a provider's prompt, or of the base for "".
func promptPath(provider string) (string, error) {
	if provider == "" {
		return configPath("prompt.md"), nil
	}
	if !slices.Contains(Providers, provider) { // so it is never a path either
		return "", fail(400, "There is no provider %q, only %s.", provider, strings.Join(Providers, ", "))
	}
	return configPath("prompts/" + provider + ".md"), nil
}

func GetPrompt(provider string) (Prompt, error) {
	path, err := promptPath(provider)
	if err != nil {
		return Prompt{}, err
	}
	p := Prompt{}
	text, err := os.ReadFile(path)
	if p.Text = string(text); errors.Is(err, fs.ErrNotExist) {
		p.Default = true
	} else if err != nil {
		return p, err
	} else if err := promptFits(p.Text); err != nil {
		return p, err
	}
	if provider == "" {
		if p.Default {
			p.Text = DefaultPrompt
		}
		for _, name := range Providers {
			path, _ := promptPath(name)
			_, err := os.Stat(path)
			p.Providers = append(p.Providers, Provider{name, err == nil})
		}
	}
	return p, nil
}

func promptFits(text string) error {
	if len(text) > promptSize {
		return fail(400, "A prompt may be at most %d KB.", promptSize>>10)
	}
	return nil
}

func (r *Runtime) SetPrompt(provider, text string) (Prompt, error) {
	path, err := promptPath(provider)
	if err != nil {
		return Prompt{}, err
	}
	if err := promptFits(text); err != nil {
		return Prompt{}, err
	}
	writing.Lock()
	defer writing.Unlock()
	if err := rewrite(path, []byte(text)); err != nil {
		return Prompt{}, err
	}
	go r.applyPrompts()
	return GetPrompt(provider)
}

// ResetPrompt removes the file; if that is a link, not what it leads to.
func (r *Runtime) ResetPrompt(provider string) (Prompt, error) {
	path, err := promptPath(provider)
	if err != nil {
		return Prompt{}, err
	}
	writing.Lock()
	defer writing.Unlock()
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Prompt{}, err
	}
	go r.applyPrompts()
	return GetPrompt(provider)
}

// applyPrompts gives the prompts to the orbs that run now. Others get them when they start.
func (r *Runtime) applyPrompts() {
	orbs, _ := r.List()
	var all sync.WaitGroup
	for _, o := range orbs {
		if o.State != "running" && o.State != "login" {
			continue
		}
		all.Go(func() {
			defer r.hold(o.Name)()
			if now, err := r.ready(o.Name, "login"); err == nil && now.State != "stopped" {
				r.applyPrompt(o.Name)
			}
		})
	}
	all.Wait()
}

const promptScript = `set -e; umask 022; mkdir -p /var/lib/orbs; cd /var/lib/orbs
rm -rf .new; mkdir .new; tar -xf - -C .new
if [ ! -e .new/prompt.md ] && [ ! -e .new/prompt.d ] && [ ! -e prompt.md ] && [ ! -e prompt.d ]; then
  rm -r .new; exit # it has none and gets none
fi
rm -rf prompt.md prompt.d
for f in prompt.md prompt.d; do if [ -e .new/$f ]; then mv .new/$f .; fi; done
rm -rf .new
command -v orbs-prompt >/dev/null || { echo "it has no orbs-prompt yet: update it" >&2; exit 1; }
orbs-prompt`

// applyPrompt gives an orb the prompts as they are now, for who holds it. An orb is of use
// without them, so a failure is only logged.
func (r *Runtime) applyPrompt(name string) {
	var data bytes.Buffer
	err := promptArchive(&data)
	if err == nil {
		_, err = driver.RunInput(10*time.Second, data.Bytes(),
			r.driver.Argv(name, driver.As{Root: true}, "sh", "-c", promptScript)...)
	}
	if err != nil {
		note(name, "didn't get the prompt: "+err.Error())
	}
}

func promptArchive(data *bytes.Buffer) error {
	out := tar.NewWriter(data)
	for _, provider := range append([]string{""}, Providers...) {
		p, err := GetPrompt(provider)
		if err != nil {
			return err
		}
		if p.Default {
			continue
		}
		name := "prompt.md"
		if provider != "" {
			name = "prompt.d/" + provider + ".md"
		}
		if err := out.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(p.Text))}); err != nil {
			return err
		}
		if _, err := out.Write([]byte(p.Text)); err != nil {
			return err
		}
	}
	return out.Close()
}
