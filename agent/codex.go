package agent

import (
	"encoding/json"
	"path"
	"strconv"
	"strings"
)

// Codex keeps a session in ~/.codex/sessions/YEAR/MONTH/DAY/rollout-TIME-ID.jsonl. Its first
// line says the folder. Codex finds a session by its ID, so the file goes to the same place
// whatever the folder is.
type Codex struct{}

func (Codex) Name() string { return "codex" }

func (Codex) Sessions(place Place) ([]Session, error) {
	out, err := place.Run("sh", "-c", `cd ~/.codex/sessions 2>/dev/null || exit 0
ls -t -- */*/*/rollout-*.jsonl 2>/dev/null | while read -r file; do
  printf '%s\t%s\n' "$file" "$(head -n 1 -- "$file")"
done`)
	if err != nil {
		return nil, err
	}
	var sessions []Session
	for line := range strings.Lines(out) {
		file, first, _ := strings.Cut(strings.TrimSpace(line), "\t")
		var meta struct{ Payload struct{ ID, CWD string } }
		if json.Unmarshal([]byte(first), &meta) != nil || meta.Payload.ID == "" || meta.Payload.CWD == "" {
			continue
		}
		sessions = append(sessions, Session{"codex", meta.Payload.ID, meta.Payload.CWD, ".codex/sessions/" + file})
	}
	return sessions, nil
}

func (Codex) Files(s Session) []string { return []string{path.Base(s.File)} }

func (Codex) FilesFolder(s Session, _ string) string { return path.Dir(s.File) }

// Processes are found by the ID in their command, which is there only if it was resumed.
func (Codex) Processes(place Place, s Session) ([]int, error) {
	out, err := place.Run("ps", "-axo", "pid=,command=")
	if err != nil {
		return nil, err
	}
	var pids []int
	for line := range strings.Lines(out) {
		words := strings.Fields(line)
		if len(words) < 2 || !strings.HasPrefix(path.Base(words[1]), "codex") || !strings.Contains(line, s.ID) {
			continue
		}
		if pid, err := strconv.Atoi(words[0]); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func (Codex) Resume(s Session, fork bool) []string {
	if fork {
		return []string{"codex", "fork", s.ID}
	}
	return []string{"codex", "resume", s.ID}
}
