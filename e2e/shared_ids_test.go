package e2e

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTextShowsThePathOfASessionThatSharesItsID(t *testing.T) {
	home := filepath.Join(workDir, "shared-id-paths", "home")
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"), "ESHEEP_CLAUDE_COWORK_SESSIONS_PATH": "~/cowork"}
	for _, root := range []string{"cowork", ".pi/agent/sessions", ".codex/sessions", ".codex/archived_sessions"} {
		if err := os.MkdirAll(filepath.Join(home, root), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	projects := filepath.Join(home, ".claude", "projects")
	first := filepath.Join(projects, "a", "shared.jsonl")
	second := filepath.Join(projects, "b", "shared.jsonl")
	alone := filepath.Join(projects, "a", "alone.jsonl")
	writeSessionTranscript(t, first, `{"type":"user","timestamp":"2026-01-03T10:00:00Z","cwd":"/work/a","message":{"content":"from a"}}`)
	writeSessionTranscript(t, second, `{"type":"user","timestamp":"2026-01-02T10:00:00Z","cwd":"/work/b","message":{"content":"from b"}}`)
	writeSessionTranscript(t, alone, `{"type":"user","timestamp":"2026-01-01T10:00:00Z","cwd":"/work/c","message":{"content":"from c"}}`)

	for _, test := range []struct {
		name string
		args []string
		want []string
	}{
		{name: "list everything", args: []string{"list"}, want: []string{first, second}},
		{name: "list with the other past the limit", args: []string{"list", "--limit", "1"}, want: []string{first}},
		{name: "list with the other filtered out", args: []string{"list", "--project", "/work/b"}, want: []string{second}},
		{name: "list with the other outside the period", args: []string{"list", "--until", "2026-01-02T12:00:00Z"}, want: []string{second}},
		{name: "list a session with its own ID", args: []string{"list", "--project", "/work/c"}},
		{name: "search everything", args: []string{"search", "from"}, want: []string{first, second}},
		{name: "search with the other on the next page", args: []string{"search", "from", "--limit", "1"}, want: []string{first}},
		{name: "search with the other filtered out", args: []string{"search", "from", "--project", "/work/b"}, want: []string{second}},
		{name: "search with no match in the other", args: []string{"search", "from b"}, want: []string{second}},
		{name: "search a session with its own ID", args: []string{"search", "from c"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := runEsheep(t, env, append(append([]string{"sessions"}, test.args...), "--harness", "claude")...)
			assertSuccess(t, text)
			var printed []string
			for line := range strings.Lines(text.stdout) {
				if start := strings.Index(line, projects); start >= 0 {
					printed = append(printed, strings.TrimSuffix(line[start:], "\n"))
				}
			}
			if !reflect.DeepEqual(printed, test.want) {
				t.Errorf("printed paths %q, want %q:\n%s", printed, test.want, text.stdout)
			}
			for _, path := range printed {
				assertSuccess(t, runEsheep(t, env, "sessions", "read", "--id", "shared", "--path", path))
			}
		})
	}
}
