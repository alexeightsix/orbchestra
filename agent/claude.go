package agent

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"
)

// Claude is Claude Code. It keeps a session in ~/.claude/projects/FOLDER/ID.jsonl, where
// FOLDER is the project's path with every character that is not a letter or digit as a dash,
// and what belongs to it (subagents, long results) in ID/ beside it. Each line of the file
// says its folder, but only the name of the folder it is in finds the session again. So a
// session goes on in another folder if its file is put in the folder for that.
type Claude struct{}

func (Claude) Name() string { return "claude" }

func (Claude) Sessions(place Place) ([]Session, error) {
	out, err := place.Run("sh", "-c", `cd ~/.claude/projects 2>/dev/null || exit 0
ls -t -- */*.jsonl 2>/dev/null | while read -r file; do
  printf '%s\t%s\n' "$file" "$(grep -m1 -o '"cwd":"[^"]*"' -- "$file")"
done`)
	if err != nil {
		return nil, err
	}
	var sessions []Session
	for line := range strings.Lines(out) {
		file, cwd, _ := strings.Cut(strings.TrimSpace(line), "\t")
		var found struct{ CWD string }
		if json.Unmarshal([]byte("{"+cwd+"}"), &found) != nil || found.CWD == "" {
			continue // it never got as far as saying where it worked
		}
		sessions = append(sessions, Session{"claude", strings.TrimSuffix(path.Base(file), ".jsonl"), found.CWD, ".claude/projects/" + file})
	}
	return sessions, nil
}

func (Claude) Files(s Session) []string { return []string{s.ID + ".jsonl", s.ID} }

var notAlphanumeric = regexp.MustCompile(`[^A-Za-z0-9]`)

func (Claude) FilesFolder(_ Session, folder string) string {
	return ".claude/projects/" + notAlphanumeric.ReplaceAllString(folder, "-")
}

func (Claude) Processes(place Place, s Session) ([]int, error) {
	out, err := place.Run("sh", "-c", `cat ~/.claude/sessions/*.json 2>/dev/null; true`)
	if err != nil {
		return nil, err
	}
	var pids []int
	for decoder := json.NewDecoder(strings.NewReader(out)); ; {
		var running struct {
			PID       int
			SessionID string
		}
		if decoder.Decode(&running) != nil {
			break
		}
		if running.SessionID == s.ID {
			pids = append(pids, running.PID)
		}
	}
	return alive(place, pids, "claude")
}

func (Claude) Resume(s Session, fork bool) []string {
	command := []string{"claude", "--resume", s.ID}
	if fork {
		command = append(command, "--fork-session")
	}
	return command
}
