package runtime

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Only a Claude that runs and waits is told to a new terminal.
func TestSayWaiting(t *testing.T) {
	home := t.TempDir()
	sessions := filepath.Join(home, ".claude/sessions")
	say := func() string {
		c := exec.Command("sh", "-c", sayWaiting)
		c.Dir = home
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return string(out)
	}
	if got := say(); got != "" {
		t.Fatalf("without Claude: %q", got)
	}
	os.MkdirAll(sessions, 0o700)
	write := func(name string, pid int, rest string) {
		os.WriteFile(filepath.Join(sessions, name), fmt.Appendf(nil, `{"pid":%d,"name":"a",%s}`, pid, rest), 0o600)
	}
	write("busy.json", os.Getpid(), `"status":"busy"`)
	write("gone.json", 1<<30, `"status":"waiting","waitingFor":"permission prompt"`)
	if got := say(); got != "" {
		t.Fatalf("nothing waits: %q", got)
	}
	write("waits.json", os.Getpid(), `"status":"waiting","waitingFor":"permission prompt"`)
	if got, want := say(), "\x1b]7501;state=blocked:kind=permission:app=claude-code:msg=cGVybWlzc2lvbiBwcm9tcHQ=\x1b\\"; got != want {
		t.Fatalf("%q", got)
	}
}
