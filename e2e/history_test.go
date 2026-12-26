package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

func history(t *testing.T) map[string]string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(home, os.DirFS("testdata/home")); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC)
	err = filepath.WalkDir(home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		return os.Chtimes(path, stamp, stamp)
	})
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotTree(t, home)
	t.Cleanup(func() {
		if snapshotTree(t, home) != before {
			t.Error("esheep modified the session history")
		}
	})
	return map[string]string{
		"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"), "TZ": "UTC", "NO_COLOR": "1",
		"ESHEEP_CLAUDE_SESSIONS_PATH": "~/claude", "ESHEEP_CLAUDE_COWORK_SESSIONS_PATH": "~/cowork",
		"ESHEEP_CODEX_HOME": "~/codex", "ESHEEP_PI_SESSIONS_PATH": "~/pi",
	}
}

type event struct {
	Line             int
	Role, Kind, Text string
	CallID           string `json:"call_id"`
	ParentCallID     string `json:"parent_call_id"`
	Error            bool
}

type session struct {
	ID, Harness, Path string
	Archived          bool
	Hits              []event
}

type sessionReport struct {
	Complete    bool
	Sessions    []session
	Session     session
	Events      []event
	MatchedHits int     `json:"matched_hits"`
	HasMore     bool    `json:"has_more"`
	NextCursor  *string `json:"next_cursor"`
}

func sessionsJSON(t *testing.T, env map[string]string, args ...string) sessionReport {
	t.Helper()
	command := append([]string{"sessions"}, args...)
	result := runEsheep(t, env, append(command, "--json")...)
	assertSuccess(t, result)
	var got sessionReport
	if err := json.Unmarshal([]byte(result.stdout), &got); err != nil || !got.Complete {
		t.Fatalf("sessions %q: expected a complete JSON report, got %s (%v)", args, result.stdout, err)
	}
	return got
}

func TestRecoverConversation(t *testing.T) {
	env := history(t)
	for _, tc := range []struct {
		harness, id, path string
		line              int
	}{
		{"claude", "example", "claude/demo/example.jsonl", 2},
		{"codex", "build", "codex/archived_sessions/build.jsonl", 3},
		{"chatgpt-work", "work", "codex/sessions/work.jsonl", 3},
		{"pi", "review", "pi/demo/review.jsonl", 3},
		{"claude-cowork", "team/group/local_review", "cowork/team/group/local_review/audit.jsonl", 2},
	} {
		t.Run(tc.harness, func(t *testing.T) {
			inventory := sessionsJSON(t, env, "list", "--harness", tc.harness)
			if len(inventory.Sessions) != 1 {
				t.Fatalf("list: want one session, got %+v", inventory.Sessions)
			}
			listed := inventory.Sessions[0]
			if listed.Harness != tc.harness || listed.ID != tc.id || listed.Path != filepath.Join(env["HOME"], tc.path) || listed.Archived != (tc.harness == "codex") {
				t.Fatalf("list: got %+v, want %+v", listed, tc)
			}
			found := sessionsJSON(t, env, "search", "search tests", "--id", listed.ID, "--role", "assistant")
			if len(found.Sessions) != 1 || len(found.Sessions[0].Hits) != 1 {
				t.Fatalf("search: want one hit, got %+v", found)
			}
			match := found.Sessions[0]
			hit := match.Hits[0]
			if match.ID != listed.ID || match.Path != listed.Path || hit.Line != tc.line || hit.Role != "assistant" {
				t.Fatalf("search: got %+v, want %s line %d", match, listed.Path, tc.line)
			}
			read := sessionsJSON(t, env, "read", "--id", match.ID, "--path", match.Path, "--line", strconv.Itoa(hit.Line), "--context", "1")
			want := []event{
				{Line: tc.line - 1, Kind: "message", Role: "user", Text: "Which tests failed?"},
				{Line: tc.line, Kind: "message", Role: "assistant", Text: "The search tests failed."},
				{Line: tc.line + 1, Kind: "message", Role: "user", Text: "Run them again."},
			}
			if read.Session.Path != listed.Path || read.Session.ID != listed.ID || !slices.Equal(read.Events, want) {
				t.Errorf("read: got %+v, want %s with %+v", read, listed.Path, want)
			}
		})
	}
}

func TestInvestigateFailedCommand(t *testing.T) {
	env := history(t)
	failures := sessionsJSON(t, env, "search", "--errors", "--full-text")
	if len(failures.Sessions) != 1 || len(failures.Sessions[0].Hits) != 1 {
		t.Fatalf("want one failed command, got %+v", failures)
	}
	match := failures.Sessions[0]
	hit := match.Hits[0]
	failure := event{Line: 6, Role: "tool", Kind: "tool_result", CallID: "retry", Text: "search: missing index", Error: true}
	if match.ID != "build" || hit != failure {
		t.Fatalf("got %+v, want build failure %+v", match, failure)
	}
	read := sessionsJSON(t, env, "read", "--id", match.ID, "--line", strconv.Itoa(hit.Line), "--context", "1")
	want := []event{
		{Line: 4, Kind: "message", Role: "user", Text: "Run them again."},
		{Line: 6, Kind: "tool_call", Role: "tool", CallID: "retry", Text: `["make","test"]`},
		failure,
	}
	if !slices.Equal(read.Events, want) {
		t.Errorf("read: got %+v, want %+v", read.Events, want)
	}
}

func TestExportActivity(t *testing.T) {
	env := history(t)
	args := []string{"search", "search tests", "--role", "assistant", "--since", "2026-08-20T10:01:01Z", "--until", "2026-08-20T10:04:01Z", "--full-text"}
	want := []string{"review", "work", "build"}
	check := func(page sessionReport, ids ...string) {
		t.Helper()
		if page.MatchedHits != len(want) || len(page.Sessions) != len(ids) {
			t.Fatalf("want %d total hits and sessions %v, got %+v", len(want), ids, page)
		}
		for i, entry := range page.Sessions {
			if entry.ID != ids[i] || len(entry.Hits) != 1 || entry.Hits[0].Line != 3 || entry.Hits[0].Text != "The search tests failed." {
				t.Fatalf("want %s with the full reply on line 3, got %+v", ids[i], entry)
			}
		}
	}
	check(sessionsJSON(t, env, append(args, "--all")...), want...)
	flags := []string{"--limit", "1"}
	for i, id := range want {
		page := sessionsJSON(t, env, append(args, flags...)...)
		check(page, id)
		if i == len(want)-1 {
			if page.HasMore || page.NextCursor != nil {
				t.Errorf("unexpected continuation: %+v", page)
			}
			break
		}
		if !page.HasMore || page.NextCursor == nil || *page.NextCursor == "" {
			t.Fatalf("missing continuation: %+v", page)
		}
		flags = []string{"--limit", "1", "--cursor", *page.NextCursor}
	}
}

func TestFollowCoworkChildHit(t *testing.T) {
	env := history(t)
	search := sessionsJSON(t, env, "search", "search tests", "--harness", "claude-cowork", "--subagents")
	if len(search.Sessions) != 1 || len(search.Sessions[0].Hits) != 2 {
		t.Fatalf("want main and child results, got %+v", search)
	}
	match := search.Sessions[0]
	child := match.Hits[1]
	if child.Line != 4 || child.ParentCallID != "worker" {
		t.Fatalf("want worker hit at line 4, got %+v", child)
	}
	read := sessionsJSON(t, env, "read", "--id", match.ID, "--line", strconv.Itoa(child.Line), "--subagents")
	if len(read.Events) != 1 || read.Events[0].ParentCallID != child.ParentCallID || read.Events[0].Text != "The search tests failed in a child." {
		t.Fatalf("wrong child response: %+v", read)
	}
}
