package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRequestedIDsWorkflow(t *testing.T) {
	home := filepath.Join(workDir, "requested-ids", "home")
	env := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config")}
	project := filepath.Join(home, ".claude", "projects", "project")
	quiet := filepath.Join(project, "quiet.jsonl")
	child := filepath.Join(project, "quiet", "subagents", "child.jsonl")
	writeSessionTranscript(t, quiet, `{"type":"user","timestamp":"2026-11-02T05:00:00Z","message":{"content":"hello"}}`)
	writeSessionTranscript(t, child, `{"type":"user","timestamp":"2026-11-02T05:00:00Z","message":{"content":"retry"}}`)
	type transcript struct{ Harness, Path, Status, Reason string }
	type requested struct {
		ID, Status, Reason string
		Transcripts        []transcript
	}
	run := func(t *testing.T, wantExit int, args ...string) ([]requested, int, string) {
		t.Helper()
		args = append([]string{"sessions"}, args...)
		result := runEsheep(t, env, append(args, "--harness", "claude", "--json")...)
		var report struct {
			RequestedIDs     []requested       `json:"requested_ids"`
			SearchedSessions int               `json:"searched_sessions"`
			Sessions         []json.RawMessage `json:"sessions"`
		}
		if err := json.Unmarshal([]byte(result.stdout), &report); err != nil {
			t.Fatalf("%v: %v\n%#v", args, err, result)
		}
		if result.exitCode != wantExit || report.Sessions == nil || len(report.Sessions) != 0 {
			t.Fatalf("%v = %#v, want exit %d and no sessions", args, result, wantExit)
		}
		text := runEsheep(t, env, append(args, "--harness", "claude")...)
		if text.exitCode != wantExit || text.stderr != result.stderr {
			t.Errorf("%v in text = %#v, want exit %d and the stderr JSON mode had", args, text, wantExit)
		}
		return report.RequestedIDs, report.SearchedSessions, text.stdout
	}

	for _, test := range []struct {
		args     []string
		line     string
		name     string
		searched int
		want     requested
	}{
		{
			name: "list never saw the ID", args: []string{"list", "--id", "absent"},
			want: requested{ID: "absent", Status: "not-found", Transcripts: []transcript{}},
			line: "ID \"absent\": not-found: no transcript under the searched roots carries this ID.\nMatched 0 of 0 searched sessions.\n",
		},
		{
			name: "search never saw the ID", args: []string{"search", "retry", "--id", "absent"},
			want: requested{ID: "absent", Status: "not-found", Transcripts: []transcript{}},
			line: "ID \"absent\": not-found: no transcript under the searched roots carries this ID.\n",
		},
		{
			name: "list left out a subagent", args: []string{"list", "--id", "child"},
			want: requested{ID: "child", Status: "excluded", Transcripts: []transcript{{"claude", child, "excluded", "subagent"}}},
			line: "ID \"child\": excluded: " + child + " is a subagent session (pass --subagents to include it).\n",
		},
		{
			name: "search left out a subagent", args: []string{"search", "retry", "--id", "child"},
			want: requested{ID: "child", Status: "excluded", Transcripts: []transcript{{"claude", child, "excluded", "subagent"}}},
			line: "ID \"child\": excluded: " + child + " is a subagent session (pass --subagents to include it).\n",
		},
		{
			name: "list found no event in the period", args: []string{"list", "--id", "quiet", "--until", "2026-10-01"}, searched: 1,
			want: requested{ID: "quiet", Status: "no-matching-events", Transcripts: []transcript{{"claude", quiet, "no-matching-events", ""}}},
			line: "ID \"quiet\": no-matching-events: " + quiet + " was searched and has no event in the period.\nMatched 0 of 1 searched session.\n",
		},
		{
			name: "search found no match", args: []string{"search", "retry", "--id", "quiet"}, searched: 1,
			want: requested{ID: "quiet", Status: "no-matching-events", Transcripts: []transcript{{"claude", quiet, "no-matching-events", ""}}},
			line: "Matched 0 of 1 searched session and 0 hits; showing 0 sessions and 0 hits.\nSources: claude 0.\nID \"quiet\": no-matching-events: " + quiet + " was searched and has no matching event.\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ids, searched, text := run(t, 0, test.args...)

			if !reflect.DeepEqual(ids, []requested{test.want}) || searched != test.searched {
				t.Errorf("requested_ids = %+v with %d searched, want %+v with %d", ids, searched, test.want, test.searched)
			}
			if !strings.Contains(text, test.line) {
				t.Errorf("text = %q, want %q", text, test.line)
			}
		})
	}

	t.Run("incomplete scan", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permission failures require an unprivileged user")
		}
		locked := filepath.Join(project, "locked")
		if err := os.Mkdir(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		for _, args := range [][]string{{"list", "--id", "absent"}, {"search", "retry", "--id", "absent"}} {
			ids, _, text := run(t, 1, args...)

			if want := []requested{{ID: "absent", Status: "unknown", Reason: "incomplete-scan", Transcripts: []transcript{}}}; !reflect.DeepEqual(ids, want) {
				t.Errorf("%v requested_ids = %+v, want %+v", args, ids, want)
			}
			if want := "ID \"absent\": unknown: not seen, but may exist because the scan is incomplete.\n"; !strings.Contains(text, want) {
				t.Errorf("%v text = %q, want %q", args, text, want)
			}
		}
	})
}
