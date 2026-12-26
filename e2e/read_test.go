package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadPartialAndSharedIDWorkflow(t *testing.T) {
	home := filepath.Join(workDir, "read-partial", "home")
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"), "ESHEEP_CLAUDE_COWORK_SESSIONS_PATH": "~/cowork"}
	for _, root := range []string{"cowork", ".pi/agent/sessions", ".codex/sessions", ".codex/archived_sessions"} {
		if err := os.MkdirAll(filepath.Join(home, root), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	projects := filepath.Join(home, ".claude", "projects")
	first := filepath.Join(projects, "a", "shared.jsonl")
	second := filepath.Join(projects, "b", "shared.jsonl")
	outside := filepath.Join(home, "elsewhere", "shared.jsonl")
	writeSessionTranscript(t, first, `{"type":"user","message":{"content":"from a"}}`, `{"type":"mode"}`, `{"type":"user","message":{"content":"last"}}`)
	writeSessionTranscript(t, second, `{"type":"user","message":{"content":"from b"}}`)
	writeSessionTranscript(t, outside, `{"type":"user","message":{"content":"from outside"}}`)
	read := func(args ...string) processResult {
		t.Helper()
		return runEsheep(t, env, append([]string{"sessions", "read", "--id", "shared"}, args...)...)
	}
	fails := func(result processResult, want string) {
		t.Helper()
		if result.exitCode != 1 || result.stdout != "" || !strings.Contains(result.stderr, want) {
			t.Errorf("result = %#v, want exit 1, no stdout, and %q", result, want)
		}
	}

	ambiguous := read("--json")
	fails(ambiguous, "--path")
	assertSnapshot(t, "ambiguous-id", home, ambiguous.stderr)
	fails(read("--path", outside), "is not a discovered transcript with ID \"shared\"; pass one of these: "+first+", "+second+"\n")
	fails(read("--path", ""), "esheep: --path must not be empty\n")
	fails(read("--path", first, "--line", "2,9", "--json"), "no event to return on line 2 (not a decoded event;")
	found := sessionsJSON(t, env, "search", "from b", "--id", "shared")
	if len(found.Sessions) != 1 || found.Sessions[0].Path != second {
		t.Fatalf("search did not disambiguate shared: %+v", found)
	}
	if result := read("--path", found.Sessions[0].Path); result.exitCode != 0 || !strings.Contains(result.stdout, "    from b\n") || strings.Contains(result.stdout, "PARTIAL") {
		t.Errorf("read --path = %#v, want the second transcript's whole session", result)
	}

	partial := read("--path", first, "--line", "9,3,2", "--json")
	const failure = "esheep: session read is partial: 2 of 3 --line values selected no event\n"
	type missing struct{ Lines, Reason, Message string }
	var report struct {
		Complete bool
		Events   []struct {
			Line int
			Text string
		}
		Missing []missing `json:"missing_lines"`
		Partial bool
	}
	if err := json.Unmarshal([]byte(partial.stdout), &report); err != nil {
		t.Fatalf("decode partial read: %v\n%#v", err, partial)
	}
	wantMissing := []missing{
		{"9", "past-end", "past the end; the transcript ends at line 3"},
		{"2", "not-decoded", "not a decoded event; 'sessions search <pattern> --raw --subagents --id <id>' matches such lines"},
	}
	if partial.exitCode != 1 || !strings.HasSuffix(partial.stderr, failure) || !report.Complete || !report.Partial || !reflect.DeepEqual(report.Missing, wantMissing) {
		t.Errorf("partial read = %#v, want exit 1, %q, and missing lines %+v", partial, failure, wantMissing)
	}
	if len(report.Events) != 1 || report.Events[0].Line != 3 || report.Events[0].Text != "last" {
		t.Errorf("events = %+v, want line 3's event", report.Events)
	}
	text := read("--path", first, "--line", "9,3")
	if text.exitCode != 1 || !strings.Contains(text.stdout, "PARTIAL: 1 --line value selected no event:\n  --line 9: past-end: ") || !strings.Contains(text.stdout, "    last\n") {
		t.Errorf("partial text = %#v, want the marking and line 3's event", text)
	}
}

func TestTextSearchPrintsTheIDThatReadTakes(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config")}
	const id = "11111111-1111-4111-8111-111111111111"
	path := filepath.Join(home, ".codex", "sessions", "rollout-2026-08-21T09-00-00-"+id+"_22222222-2222-4222-8222-222222222222.jsonl")
	writeSessionTranscript(t, path,
		`{"type":"session_meta","timestamp":"2026-08-21T09:00:00Z","payload":{"id":"`+id+`","timestamp":"2026-08-21T09:00:00Z","cwd":"/demo","originator":"codex_cli_rs"}}`,
		`{"type":"response_item","timestamp":"2026-08-21T09:00:01Z","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"The copied ID opens this session."}]}}`)

	search := runEsheep(t, env, "sessions", "search", "copied ID")
	assertSuccessWithDiagnostics(t, search, "root-missing")
	var printed []string
	for _, field := range strings.Fields(search.stdout) {
		if value, found := strings.CutPrefix(field, "id="); found {
			printed = append(printed, value)
		}
	}
	if !reflect.DeepEqual(printed, []string{id}) {
		t.Fatalf("search printed the IDs %q, want only %q:\n%s", printed, id, search.stdout)
	}

	read := runEsheep(t, env, "sessions", "read", "--id", printed[0])
	assertSuccessWithDiagnostics(t, read, "root-missing")
	if !strings.Contains(read.stdout, "    The copied ID opens this session.\n") {
		t.Errorf("read --id %s lacks the message search found:\n%s", printed[0], read.stdout)
	}
}
