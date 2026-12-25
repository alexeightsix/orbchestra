package runtime

import (
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/alexeightsix/orbchestra/agent"
	"github.com/alexeightsix/orbchestra/driver"
)

// Source says which coding session goes on in a new orb.
type Source struct {
	From    string // an orb. Empty: the host
	Session string // Empty: the newest
	Folder  string
	Agent   string
}

// side is where a session is read from, or where it goes: the host, or an orb, which may be
// on another host: then `orbs` there runs the commands, over ssh.
type side struct {
	r    *Runtime
	orb  string // empty for the host
	name string // for people
	via  string // the other host, for ssh
}

func (r *Runtime) host() side { return side{r: r, name: "the host"} }

// orbPlace is for an orb that runs.
func (r *Runtime) orbPlace(name string) (side, error) {
	o, err := r.Get(name)
	if err != nil {
		return side{}, err
	}
	if o.State != "running" {
		return side{}, fail(409, "%s is %s: start it first.", o.Name, o.State)
	}
	return side{r: r, orb: o.Name, name: o.Name}, nil
}

func (r *Runtime) sourcePlace(from string) (side, error) {
	if from == "" {
		return r.host(), nil
	}
	return r.orbPlace(from)
}

func (p side) argv(command ...string) []string {
	if p.via != "" {
		return ssh(p.via, append([]string{"orbs", "exec", p.orb}, command...)...)
	}
	if p.orb == "" {
		return append([]string{"sh", "-c", `cd "$HOME" && exec "$@"`, "--"}, command...)
	}
	return p.r.driver.Argv(p.orb, driver.As{}, command...)
}

// Run runs a command in the home folder.
func (p side) Run(command ...string) (string, error) {
	return driver.Run(p.argv(command...)...)
}

func (p side) home() (string, error) {
	return p.Run("sh", "-c", `printf %s "$HOME"`)
}

// Sessions are the coding sessions that an orb or the host has, newest first for each agent.
// A folder says where they worked: below the home folder if it is not absolute.
func (r *Runtime) Sessions(from, folder, agentName string) ([]agent.Session, error) {
	where, err := r.sourcePlace(from)
	if err != nil {
		return nil, err
	}
	if folder, err = where.absolute(folder); err != nil {
		return nil, err
	}
	var found []agent.Session
	for _, a := range agent.Agents {
		if agentName != "" && agentName != a.Name() {
			continue
		}
		sessions, err := a.Sessions(where)
		if err != nil {
			return nil, err
		}
		found = append(found, slices.DeleteFunc(sessions, func(s agent.Session) bool {
			return folder != "" && s.Folder != folder
		})...)
	}
	return found, nil
}

// absolute is the path that someone means: ~/app and app are in the home folder.
func (p side) absolute(folder string) (string, error) {
	if folder == "" {
		return "", nil
	}
	if path.IsAbs(folder) {
		return path.Clean(folder), nil
	}
	home, err := p.home()
	return path.Join(home, strings.TrimPrefix(folder, "~")), err
}

// newest is the session that was used last, of what Sessions returns.
func (p side) newest(sessions []agent.Session) (agent.Session, error) {
	var first []agent.Session // the newest of each agent
	for _, s := range sessions {
		if !slices.ContainsFunc(first, func(f agent.Session) bool { return f.Agent == s.Agent }) {
			first = append(first, s)
		}
	}
	if len(first) == 1 {
		return first[0], nil
	}
	files := make([]string, len(first))
	for i, s := range first {
		files[i] = s.File
	}
	out, err := p.Run(append([]string{"ls", "-t"}, files...)...)
	if err != nil {
		return agent.Session{}, err
	}
	i := slices.IndexFunc(first, func(s agent.Session) bool { return strings.HasPrefix(out, s.File+"\n") })
	return first[max(i, 0)], nil
}

// choose is the session that the source asks for.
func (r *Runtime) choose(src Source, where side) (agent.Agent, agent.Session, error) {
	sessions, err := r.Sessions(src.From, src.Folder, src.Agent)
	if err != nil {
		return nil, agent.Session{}, err
	}
	if src.Session != "" {
		sessions = slices.DeleteFunc(sessions, func(s agent.Session) bool { return s.ID != src.Session })
	}
	if len(sessions) == 0 {
		return nil, agent.Session{}, fail(404, "%s has no coding session%s.", where.name, asked(src))
	}
	session, err := where.newest(sessions)
	if err != nil {
		return nil, agent.Session{}, err
	}
	a, err := agent.Find(session.Agent)
	return a, session, err
}

func asked(src Source) string {
	var parts []string
	if src.Session != "" {
		parts = append(parts, " with the ID "+src.Session)
	}
	if src.Folder != "" {
		parts = append(parts, " in the folder "+src.Folder)
	}
	if src.Agent != "" {
		parts = append(parts, " of "+src.Agent)
	}
	return strings.Join(parts, "")
}

// secretLike is a name that someone may miss in a copy, though git ignores it.
var secretLike = regexp.MustCompile(`(?i)^\.env(\..+)?$|\.(pem|key|p12|pfx)$|secret|credential|^\.(npmrc|netrc|pypirc)$|^id_(rsa|ed25519|ecdsa)`)

// leftOut are the files that git ignores and that look like secrets, so they are not copied.
func leftOut(ignored string) []string {
	var names []string
	for name := range strings.SplitSeq(ignored, "\x00") {
		if secretLike.MatchString(path.Base(strings.TrimSuffix(name, "/"))) {
			names = append(names, name)
		}
	}
	return names
}

// newFolder is where the project goes: the same side below the home folder, or ~/dev/NAME if
// it was not in the home folder.
func newFolder(oldHome, folder, home string) string {
	inside, err := filepath.Rel(oldHome, folder)
	if err != nil || inside == "." || strings.HasPrefix(inside, "..") {
		return path.Join(home, "dev", path.Base(folder))
	}
	return path.Join(home, filepath.ToSlash(inside))
}

// ssh is the command that runs another command on a host. The host's shell reads it, so each
// word is quoted. No password is asked: the key has to work.
func ssh(host string, command ...string) []string {
	words := make([]string, len(command))
	for i, word := range command {
		words[i] = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
	}
	return []string{"ssh", "-o", "BatchMode=yes", "--", host, strings.Join(words, " ")}
}
