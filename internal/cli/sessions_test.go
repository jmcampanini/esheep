package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmcampanini/esheep/internal/config"
	"github.com/jmcampanini/esheep/internal/session"
)

func TestCoworkCommandsUseConfiguredStorageAndSharedOutput(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "cowork")
	for _, name := range []string{"local_main", "local_partial"} {
		directory := filepath.Join(root, "scope", "group", name)
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "audit.jsonl"), []byte(`{"type":"user","message":{"content":"migration plan"}}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "scope", "group", "local_main", "audit.jsonl")
	if err := os.WriteFile(filepath.Dir(path)+".json", []byte(`{"sessionId":"local_main","title":"Migration","isArchived":true,"userSelectedFolders":["/work/api","/work/docs"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func(options config.LoadOptions) (config.LoadResult, error) {
		options.Env = map[string]string{"HOME": base, "XDG_CONFIG_HOME": filepath.Join(base, "config")}
		return config.Load(options)
	}
	operations := commandOperations{sessionList: session.List, sessionSearch: session.Search}

	code, stdout, stderr := runCommandWithOperations(t, load, operations,
		"sessions", "list", "--harness", "claude-cowork", "--claude-cowork-sessions-path", root, "--json")

	if code != 0 || stderr != "" {
		t.Fatalf("list exit = %d, stderr = %q", code, stderr)
	}
	var inventory session.ListReport
	if err := json.Unmarshal([]byte(stdout), &inventory); err != nil {
		t.Fatal(err)
	}
	if !inventory.Complete || len(inventory.Diagnostics) != 0 || len(inventory.Sessions) != 2 {
		t.Fatalf("inventory = %+v", inventory)
	}
	for _, entry := range inventory.Sessions {
		if entry.Harness != session.HarnessClaudeCowork || entry.Projects == nil {
			t.Errorf("session = %+v, want Cowork with a projects array", entry)
		}
	}
	for _, jsonOutput := range []bool{false, true} {
		args := []string{"sessions", "search", "migration", "--harness", "claude-cowork", "--claude-cowork-sessions-path", root, "--project", "DOCS", "--archive-state", "archived"}
		if jsonOutput {
			args = append(args, "--json")
		}

		code, stdout, stderr := runCommandWithOperations(t, load, operations, args...)

		if code != 0 || stderr != "" {
			t.Fatalf("search exit = %d, stderr = %q", code, stderr)
		}
		if !jsonOutput {
			for _, want := range []string{"claude-cowork", "/work/api", "/work/docs", "Migration", "archived", path, ":1"} {
				if !strings.Contains(stdout, want) {
					t.Errorf("search output missing %q: %s", want, stdout)
				}
			}
			continue
		}
		var report session.SearchReport
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatal(err)
		}
		if !report.Complete || len(report.Diagnostics) != 0 || len(report.Sessions) != 1 {
			t.Fatalf("search report = %+v", report)
		}
		entry := report.Sessions[0]
		if !slices.Equal(entry.Projects, []string{"/work/api", "/work/docs"}) || entry.Path != path || !entry.Archived ||
			len(entry.Hits) != 1 || entry.Hits[0].Line != 1 || entry.Hits[0].Role != session.RoleUser {
			t.Errorf("search match = %+v", entry)
		}
	}
}

func TestDisabledCoworkCommandsReportConfigurationWithoutFailing(t *testing.T) {
	base := t.TempDir()
	load := func(options config.LoadOptions) (config.LoadResult, error) {
		options.Env = map[string]string{"HOME": base, "XDG_CONFIG_HOME": filepath.Join(base, "config")}
		return config.Load(options)
	}
	operations := commandOperations{sessionList: session.List, sessionSearch: session.Search}
	for _, command := range [][]string{{"list"}, {"search", "needle"}} {
		for _, jsonOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/json=%t", command[0], jsonOutput), func(t *testing.T) {
				args := append([]string{"sessions"}, command...)
				args = append(args, "--harness", "claude-cowork", "--claude-cowork-sessions-path", "")
				if jsonOutput {
					args = append(args, "--json")
				}

				code, stdout, stderr := runCommandWithOperations(t, load, operations, args...)

				if code != 0 {
					t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
				}
				if !strings.Contains(stderr, "root-disabled") || !strings.Contains(stderr, "[sessions.claude-cowork].path") || strings.Contains(stdout, "root-disabled") {
					t.Errorf("stdout = %q, stderr = %q, want configuration diagnostic only on stderr", stdout, stderr)
				}
				if !jsonOutput {
					return
				}
				var report map[string]json.RawMessage
				if err := json.Unmarshal([]byte(stdout), &report); err != nil {
					t.Fatal(err)
				}
				if _, exists := report["diagnostics"]; exists || string(report["complete"]) != "true" {
					t.Errorf("JSON report = %s, want a complete report without diagnostics", stdout)
				}
			})
		}
	}
}

func sessionLoader(t *testing.T) configLoader {
	t.Helper()
	return func(config.LoadOptions) (config.LoadResult, error) {
		return config.LoadResult{ResolvedSessions: config.ResolvedSessions{
			Claude: "/roots/claude",
			Codex: config.ResolvedCodexSessions{
				ArchivedSessions: "/roots/archive",
				Sessions:         "/roots/codex",
			},
			Pi: "/roots/pi",
		}}, nil
	}
}

func TestSessionsListPassesFilterAndRoots(t *testing.T) {
	var gotFilter session.Filter
	var gotRoots session.Roots
	operations := commandOperations{
		sessionList: func(_ context.Context, roots session.Roots, filter session.Filter) session.ListReport {
			gotFilter = filter
			gotRoots = roots
			return session.ListReport{Complete: true}
		},
	}

	code, _, stderr := runCommandWithOperations(t, sessionLoader(t), operations,
		"sessions", "list", "--harness", "claude,pi", "--project", "esheep", "--since", "7d", "--subagents", "--archive-state", "active",
		"--id", "first,second", "--id", "third", "--exclude-id", "fourth", "--exclude-id", `fifth,"a""b,c"`)

	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if gotRoots.Claude != "/roots/claude" || gotRoots.CodexSessions != "/roots/codex" || gotRoots.Pi != "/roots/pi" || gotRoots.CodexArchivedSessions != "/roots/archive" {
		t.Errorf("roots = %+v", gotRoots)
	}
	if len(gotFilter.Harnesses) != 2 || gotFilter.Harnesses[0] != session.HarnessClaude || gotFilter.Harnesses[1] != session.HarnessPi {
		t.Errorf("harnesses = %v", gotFilter.Harnesses)
	}
	if !gotFilter.IncludeSubagents || gotFilter.Project != "esheep" || gotFilter.ArchiveState != session.ArchiveActive {
		t.Errorf("filter = %+v", gotFilter)
	}
	if !slices.Equal(gotFilter.IDs, []string{"first", "second", "third"}) {
		t.Errorf("IDs = %v, want first, second, third", gotFilter.IDs)
	}
	if !slices.Equal(gotFilter.ExcludeIDs, []string{"fourth", "fifth", `a"b,c`}) {
		t.Errorf("excluded IDs = %q, want fourth, fifth, and a\"b,c", gotFilter.ExcludeIDs)
	}
	want := time.Now().Add(-7 * 24 * time.Hour)
	if gotFilter.Since.IsZero() || gotFilter.Since.Sub(want).Abs() > time.Minute {
		t.Errorf("since = %v, want about %v", gotFilter.Since, want)
	}
}

func TestSessionsSearchPassesQuery(t *testing.T) {
	var gotFilter session.Filter
	var gotQuery session.SearchQuery
	operations := commandOperations{
		sessionSearch: func(_ context.Context, _ session.Roots, filter session.Filter, query session.SearchQuery) session.SearchReport {
			gotFilter = filter
			gotQuery = query
			return session.SearchReport{Complete: true}
		},
	}

	code, _, stderr := runCommandWithOperations(t, sessionLoader(t), operations,
		"sessions", "search", "GOMODCACHE", "--role", "tool", "--tool", "Bash", "--errors", "--script-calls",
		"--id", "first", "--id", "second,third", "--exclude-id", "fourth,fifth")

	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if gotQuery.Pattern == nil || !gotQuery.Pattern.MatchString("gomodcache lives here") {
		t.Errorf("pattern = %v, want case-insensitive match", gotQuery.Pattern)
	}
	if !slices.Equal(gotQuery.Roles, []session.Role{session.RoleTool}) || gotQuery.Tool != "Bash" || !gotQuery.ErrorsOnly || !gotQuery.ScriptCalls || gotQuery.Raw {
		t.Errorf("query = %+v", gotQuery)
	}
	if !slices.Equal(gotFilter.IDs, []string{"first", "second", "third"}) {
		t.Errorf("IDs = %v, want first, second, third", gotFilter.IDs)
	}
	if !slices.Equal(gotFilter.ExcludeIDs, []string{"fourth", "fifth"}) {
		t.Errorf("excluded IDs = %v, want fourth, fifth", gotFilter.ExcludeIDs)
	}
}

func TestSessionsListLimitReportsOmittedSessions(t *testing.T) {
	report := session.ListReport{Complete: true, MatchedSessions: 3, Sessions: []session.Session{
		{Harness: session.HarnessClaude, ID: "newest"}, {Harness: session.HarnessClaude, ID: "middle"}, {Harness: session.HarnessClaude, ID: "oldest"},
	}}
	operations := commandOperations{
		sessionList: func(context.Context, session.Roots, session.Filter) session.ListReport { return report },
	}
	for _, test := range []struct {
		flags   []string
		line    string
		name    string
		omitted int
		want    []string
	}{
		{name: "smaller", flags: []string{"--limit", "1"}, want: []string{"newest"}, omitted: 2, line: "Showing 1 of 3 sessions; 2 omitted. Raise --limit or pass --all for more.\n"},
		{name: "equal", flags: []string{"--limit", "3"}, want: []string{"newest", "middle", "oldest"}},
		{name: "larger", flags: []string{"--limit", "4"}, want: []string{"newest", "middle", "oldest"}},
		{name: "all", flags: []string{"--all"}, want: []string{"newest", "middle", "oldest"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"sessions", "list"}, test.flags...)

			textCode, text, textErr := runCommandWithOperations(t, sessionLoader(t), operations, args...)
			jsonCode, document, jsonErr := runCommandWithOperations(t, sessionLoader(t), operations, append(args, "--json")...)

			if textCode != 0 || textErr != "" || jsonCode != 0 || jsonErr != "" {
				t.Fatalf("exits = %d, %d, stderr = %q, %q", textCode, jsonCode, textErr, jsonErr)
			}
			if !strings.HasPrefix(text, test.line+" HARNESS") || strings.Count(text, "claude") != len(test.want) {
				t.Errorf("text = %q, want %q before a table of %v", text, test.line, test.want)
			}
			var listed struct {
				Matched  *int              `json:"matched_sessions"`
				Omitted  *int              `json:"omitted_sessions"`
				Sessions []session.Session `json:"sessions"`
			}
			if err := json.Unmarshal([]byte(document), &listed); err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, entry := range listed.Sessions {
				ids = append(ids, entry.ID)
			}
			if !slices.Equal(ids, test.want) || listed.Matched == nil || *listed.Matched != 3 || listed.Omitted == nil || *listed.Omitted != test.omitted {
				t.Errorf("JSON = %s, want %v of 3 sessions with %d omitted", document, test.want, test.omitted)
			}
		})
	}
}

func TestSessionsFilterFailuresNameTheFlag(t *testing.T) {
	const timeForms = "is not a day count (7d), duration (36h), local date (2026-01-02), local date-time (2026-01-02T15:04:05), or RFC 3339 instant (2026-01-02T15:04:05Z)"
	for _, test := range []struct {
		args []string
		want string
	}{
		{args: []string{"list", "--limit", "0"}, want: "--limit must be at least 1"},
		{args: []string{"list", "--limit", "-1"}, want: "--limit must be at least 1"},
		{args: []string{"list", "--all", "--limit", "3"}, want: "--all cannot combine with --limit"},
		{args: []string{"list", "--exclude-id", ""}, want: "--exclude-id must not be empty"},
		{args: []string{"search", "x", "--exclude-id", "first\nsecond"}, want: "--exclude-id must not contain line breaks"},
		{args: []string{"search", "x", "--exclude-id", "first,,second"}, want: "--exclude-id must not contain empty IDs"},
		{args: []string{"list", "--exclude-id", `a"b`}, want: "--exclude-id: parse comma-separated IDs: "},
		{args: []string{"list", "--since", "2026-01-02T15:04Z"}, want: `--since: session: time "2026-01-02T15:04Z" ` + timeForms},
		{args: []string{"search", "x", "--until", "noon"}, want: `--until: session: time "noon" ` + timeForms},
		{args: []string{"list", "--since", "2026-01-02T15:04:05Z", "--until", "2026-01-02T16:04:05+01:00"}, want: "--since 2026-01-02T15:04:05Z must be before --until 2026-01-02T16:04:05+01:00"},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			code, stdout, stderr := runCommandWithOperations(t, loadNeverCalled(t), commandOperations{}, append([]string{"sessions"}, test.args...)...)

			if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "esheep: "+test.want) {
				t.Errorf("exit = %d, stdout = %q, stderr = %q; want exit 1 and %q", code, stdout, stderr, test.want)
			}
		})
	}
}

func TestSessionsSearchReturnsOnePageByDefault(t *testing.T) {
	var full session.SearchReport
	for index := range 12 {
		hits := make([]session.Hit, 6)
		full.Sessions = append(full.Sessions, session.Match{
			Session:     session.Session{Harness: session.HarnessClaude, Path: fmt.Sprintf("/claude/%02d.jsonl", index), StartedAt: time.Date(2026, 8, 20, 12-index, 0, 0, 0, time.UTC)},
			Hits:        hits,
			MatchedHits: len(hits),
		})
	}
	full.Complete, full.MatchedSessions, full.MatchedHits = true, 12, 72
	operations := commandOperations{
		sessionSearch: func(context.Context, session.Roots, session.Filter, session.SearchQuery) session.SearchReport {
			return full
		},
	}

	code, stdout, stderr := runCommandWithOperations(t, sessionLoader(t), operations, "sessions", "search", "x", "--json")

	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	var page session.SearchReport
	if err := json.Unmarshal([]byte(stdout), &page); err != nil {
		t.Fatalf("decode page: %v\n%s", err, stdout)
	}
	if len(page.Sessions) != 10 || len(page.Sessions[0].Hits) != 5 || page.Sessions[0].OmittedHits != 1 {
		t.Errorf("page = %d sessions, first with %d hits and %d omitted; want 10 sessions of 5 hits, 1 omitted", len(page.Sessions), len(page.Sessions[0].Hits), page.Sessions[0].OmittedHits)
	}
	if page.MatchedSessions != 12 || page.RemainingSessions != 2 || !page.HasMore || page.NextCursor == nil {
		t.Errorf("page = matched %d, remaining %d, has_more %v, cursor %v; want 12, 2, true, set", page.MatchedSessions, page.RemainingSessions, page.HasMore, page.NextCursor)
	}

	code, stdout, stderr = runCommandWithOperations(t, sessionLoader(t), operations, "sessions", "search", "x", "--json", "--cursor", *page.NextCursor)

	if code != 0 {
		t.Fatalf("cursor exit code = %d, stderr = %q", code, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &page); err != nil {
		t.Fatalf("decode next page: %v\n%s", err, stdout)
	}
	if len(page.Sessions) != 2 || page.Sessions[0].Path != "/claude/10.jsonl" || page.HasMore {
		t.Errorf("next page = %d sessions starting at %q, has_more %v; want 10.jsonl and 11.jsonl, false", len(page.Sessions), page.Sessions[0].Path, page.HasMore)
	}
}

func TestSessionsSearchFullTextReadsTheReturnedHits(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "claude")
	if err := os.MkdirAll(filepath.Join(root, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := `{"type":"user","timestamp":"2026-11-20T10:00:00Z","message":{"role":"user","content":"review the plan"}}
{"type":"assistant","timestamp":"2026-11-20T10:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"Reading it now."}]}}
{"type":"assistant","timestamp":"2026-11-20T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"The plan holds.\nShip it on Friday."}]}}
`
	if err := os.WriteFile(filepath.Join(root, "project", "session.jsonl"), []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func(options config.LoadOptions) (config.LoadResult, error) {
		options.Env = map[string]string{"HOME": base, "XDG_CONFIG_HOME": filepath.Join(base, "config")}
		return config.Load(options)
	}
	operations := commandOperations{sessionSearch: session.Search}
	finalReply := []string{"sessions", "search", ".", "--harness", "claude", "--claude-sessions-path", root, "--role", "assistant", "--hit-limit", "1", "--from-end", "--full-text"}

	code, stdout, stderr := runCommandWithOperations(t, load, operations, finalReply...)

	if code != 0 || stderr != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "\n    The plan holds.\n    Ship it on Friday.\n  1 earlier hit in this session\n") || strings.Contains(stdout, "    Reading it now.") {
		t.Errorf("stdout = %q, want only the final reply's text indented under its hit", stdout)
	}

	code, stdout, stderr = runCommandWithOperations(t, load, operations, append(finalReply, "--max-bytes", "8", "--json")...)

	if code != 0 || stderr != "" {
		t.Fatalf("JSON exit code = %d, stderr = %q", code, stderr)
	}
	var report session.SearchReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Sessions) != 1 || len(report.Sessions[0].Hits) != 1 {
		t.Fatalf("JSON report = %+v, want one session with one hit", report)
	}
	if hit := report.Sessions[0].Hits[0]; hit.Line != 3 || hit.Text != "The plan" || !hit.TextCut || hit.TextBytes != 34 {
		t.Errorf("JSON hit = %+v, want line 3 cut to %q of 34 bytes", hit, "The plan")
	}
}

func TestSessionsSearchFullTextAfterTranscriptChanges(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flags   []string
		rewrite bool
		want    string
		code    int
	}{
		{name: "all after deletion", flags: []string{"--all"}, want: "\n    needle before\n"},
		{name: "all after edit", flags: []string{"--all", "--json"}, rewrite: true, want: "needle before"},
		{name: "raw after deletion", flags: []string{"--all", "--raw"}, want: "\n    " + `{"type":"user","message":{"content":"needle before"}}` + "\n"},
		{name: "page after edit", flags: []string{"--limit", "1", "--json"}, rewrite: true, want: "needle after"},
		{name: "page after deletion", want: "needle before", code: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "session.jsonl")
			write := func(text string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(`{"type":"user","message":{"content":"`+text+`"}}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write("needle before")
			load := func(config.LoadOptions) (config.LoadResult, error) {
				return config.LoadResult{ResolvedSessions: config.ResolvedSessions{Claude: root}}, nil
			}
			operations := commandOperations{sessionSearch: func(ctx context.Context, roots session.Roots, filter session.Filter, query session.SearchQuery) session.SearchReport {
				report := session.Search(ctx, roots, filter, query)
				if tc.rewrite {
					write("needle after")
				} else if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				return report
			}}
			args := append([]string{"sessions", "search", "needle", "--harness", "claude", "--full-text"}, tc.flags...)
			code, stdout, stderr := runCommandWithOperations(t, load, operations, args...)
			if code != tc.code {
				t.Fatalf("want %q and exit %d, got %d, %q, %q", tc.want, tc.code, code, stdout, stderr)
			}
			if slices.Contains(tc.flags, "--json") {
				var report session.SearchReport
				if err := json.Unmarshal([]byte(stdout), &report); err != nil {
					t.Fatal(err)
				}
				if !report.Complete || len(report.Sessions) != 1 || len(report.Sessions[0].Hits) != 1 || report.Sessions[0].Hits[0].Text != tc.want {
					t.Fatalf("want one hit with text %q, got %+v", tc.want, report)
				}
			} else if !strings.Contains(stdout, tc.want) {
				t.Fatalf("want %q in %q", tc.want, stdout)
			}
			if tc.code == 1 {
				if !strings.Contains(stderr, "transcript-read") || strings.Contains(stdout, "\n    needle before\n") {
					t.Errorf("want incomplete with excerpt only, got %d, %q, %q", code, stdout, stderr)
				}
			} else if stderr != "" {
				t.Errorf("unexpected diagnostics: %s", stderr)
			}
		})
	}
}

func TestSessionsUntilDateEndsAtNextLocalMidnight(t *testing.T) {
	var got session.Filter
	operations := commandOperations{
		sessionList: func(_ context.Context, _ session.Roots, filter session.Filter) session.ListReport {
			got = filter
			return session.ListReport{Complete: true}
		},
	}

	code, _, stderr := runCommandWithOperations(t, sessionLoader(t), operations,
		"sessions", "list", "--until", "2026-09-21")

	want := time.Date(2026, 9, 22, 0, 0, 0, 0, time.Local)
	if code != 0 || !got.Until.Equal(want) {
		t.Fatalf("exit = %d, until = %v, stderr = %q; want %v", code, got.Until, stderr, want)
	}
}

func TestSessionsInvalidValuesFailBeforeConfiguration(t *testing.T) {
	tests := []struct {
		args []string
		name string
	}{
		{name: "search without criteria", args: []string{"sessions", "search"}},
		{name: "ID without event criteria", args: []string{"sessions", "search", "--id", "session"}},
		{name: "empty ID", args: []string{"sessions", "list", "--id", ""}},
		{name: "empty repeated ID", args: []string{"sessions", "list", "--id", "session", "--id", ""}},
		{name: "empty comma-separated ID", args: []string{"sessions", "search", "needle", "--id", "session,,other"}},
		{name: "empty trailing ID", args: []string{"sessions", "list", "--id", "session,"}},
		{name: "multiline ID", args: []string{"sessions", "list", "--id", "first\nsecond"}},
		{name: "carriage return in ID", args: []string{"sessions", "search", "needle", "--id", "first\rsecond"}},
		{name: "raw with structural filter", args: []string{"sessions", "search", "x", "--raw", "--tool", "Bash"}},
		{name: "non-tool role with tool filter", args: []string{"sessions", "search", "x", "--role", "user", "--tool", "Bash"}},
		{name: "malformed argument filter", args: []string{"sessions", "search", "--arg", "skill"}},
		{name: "argument filter with errors", args: []string{"sessions", "search", "--arg", "skill=pr-loop", "--errors"}},
		{name: "unknown role", args: []string{"sessions", "search", "x", "--role", "system"}},
		{name: "unknown harness", args: []string{"sessions", "list", "--harness", "emacs"}},
		{name: "reversed period", args: []string{"sessions", "list", "--since", "2026-09-21", "--until", "2026-09-14"}},
		{name: "bad since", args: []string{"sessions", "list", "--since", "yesterday"}},
		{name: "bad pattern", args: []string{"sessions", "search", "(unclosed"}},
		{name: "all with limit", args: []string{"sessions", "search", "x", "--all", "--limit", "3"}},
		{name: "zero hit limit", args: []string{"sessions", "search", "x", "--hit-limit", "0"}},
		{name: "malformed cursor", args: []string{"sessions", "search", "x", "--cursor", "!"}},
		{name: "all from the end", args: []string{"sessions", "search", "x", "--all", "--from-end"}},
		{name: "text cap without text", args: []string{"sessions", "search", "x", "--max-bytes", "900"}},
		{name: "raw with script calls", args: []string{"sessions", "search", "x", "--raw", "--script-calls"}},
		{name: "read without ID", args: []string{"sessions", "read", "--line", "4"}},
		{name: "read empty line", args: []string{"sessions", "read", "--id", "session", "--line", ""}},
		{name: "read path without ID", args: []string{"sessions", "read", "--path", "/roots/claude/p/abc.jsonl"}},
		{name: "read empty path", args: []string{"sessions", "read", "--id", "session", "--path", ""}},
		{name: "read empty role", args: []string{"sessions", "read", "--id", "session", "--role", ""}},
		{name: "search empty role", args: []string{"sessions", "search", "x", "--role", ""}},
		{name: "read zero event cap", args: []string{"sessions", "read", "--id", "session", "--max-event-bytes", "0"}},
		{name: "read all with a cap", args: []string{"sessions", "read", "--id", "session", "--line", "4", "--all", "--max-bytes", "9"}},
		{name: "read zero cap", args: []string{"sessions", "read", "--id", "session", "--line", "4", "--max-bytes", "0"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			load := func(config.LoadOptions) (config.LoadResult, error) {
				calls++
				return config.LoadResult{}, errors.New("configuration was loaded")
			}

			code, stdout, stderr := runCommandWithOperations(t, load, commandOperations{}, test.args...)

			if code != 1 {
				t.Fatalf("exit code = %d, want 1 (stderr %q)", code, stderr)
			}
			if calls != 0 {
				t.Fatalf("configuration loads = %d, want 0", calls)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
		})
	}
}

func TestSessionsListIncompleteExitsNonzero(t *testing.T) {
	operations := commandOperations{
		sessionList: func(context.Context, session.Roots, session.Filter) session.ListReport {
			return session.ListReport{Complete: false}
		},
	}

	code, _, stderr := runCommandWithOperations(t, sessionLoader(t), operations, "sessions", "list")
	if code != 1 || !strings.Contains(stderr, "session inventory is incomplete") {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}

	code, stdout, stderr := runCommandWithOperations(t, sessionLoader(t), operations, "sessions", "list", "--json")
	if code != 1 {
		t.Fatalf("json exit code = %d", code)
	}
	if want := "esheep: session inventory is incomplete\n"; stderr != want {
		t.Fatalf("json stderr = %q, want %q", stderr, want)
	}
	if !strings.Contains(stdout, `"complete":false`) {
		t.Fatalf("json stdout = %q, want complete false", stdout)
	}
}

func TestSessionsSearchWritesHitsGroupedBySession(t *testing.T) {
	report := session.SearchReport{
		Complete: true,
		Sessions: []session.Match{{
			Session: session.Session{
				Harness:   session.HarnessClaude,
				ID:        "abc",
				Path:      "/roots/claude/p/abc.jsonl",
				Projects:  []string{"/Users/u/proj"},
				StartedAt: time.Date(2026, 8, 20, 10, 0, 0, 0, time.Local),
				Title:     "Debug permissions",
			},
			Hits: []session.Hit{
				{Excerpt: "find the GOMODCACHE bug", Line: 2, Role: session.RoleUser, Timestamp: time.Date(2026, 8, 20, 10, 0, 0, 0, time.Local)},
				{Error: true, Excerpt: "permission denied", Kind: session.KindToolResult, Line: 5, Origin: session.EventOrigin{Kind: session.EventOriginTool}, Role: session.RoleTool, Tool: "Bash"},
			},
		}},
	}
	operations := commandOperations{
		sessionSearch: func(context.Context, session.Roots, session.Filter, session.SearchQuery) session.SearchReport {
			return report
		},
	}

	code, stdout, stderr := runCommandWithOperations(t, sessionLoader(t), operations, "sessions", "search", "gomodcache")

	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	for _, want := range []string{
		"claude  2026-08-20 10:00  /Users/u/proj  Debug permissions",
		"/roots/claude/p/abc.jsonl",
		":2",
		"result:Bash",
		"2026-08-20 10:00:00",
		"error  permission denied",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestSessionsReadPassesQueryAndWritesEvents(t *testing.T) {
	var gotQuery session.ReadQuery
	var gotRoots session.Roots
	nextLine := 12
	operations := commandOperations{
		sessionRead: func(_ context.Context, roots session.Roots, query session.ReadQuery) (session.ReadReport, error) {
			gotQuery = query
			gotRoots = roots
			return session.ReadReport{
				Complete:      true,
				Diagnostics:   []session.Diagnostic{{Code: "malformed-lines", Message: "skipped 1 unparseable lines", Path: "/roots/claude/p/abc.jsonl"}},
				Events:        []session.Event{{Kind: session.KindToolResult, Line: 9, Position: 4, Role: session.RoleTool, Text: "permission denied", Tool: "Bash"}},
				NextLine:      &nextLine,
				OmittedEvents: 2,
				Session:       session.Session{Harness: session.HarnessClaude, ID: "abc", Path: "/roots/claude/p/abc.jsonl"},
				TotalEvents:   7,
			}, nil
		},
	}

	code, stdout, stderr := runCommandWithOperations(t, sessionLoader(t), operations,
		"sessions", "read", "--id", "abc", "--line", "4,9-12", "--line", "20", "--context", "2", "--max-bytes", "900", "--max-event-bytes", "60",
		"--role", "user,tool", "--role", "assistant", "--subagents", "--script-calls", "--path", "/roots/claude/p/abc.jsonl")

	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	wantLines := []session.LineRange{{First: 4, Last: 4}, {First: 9, Last: 12}, {First: 20, Last: 20}}
	if wantRoles := []session.Role{session.RoleUser, session.RoleTool, session.RoleAssistant}; !slices.Equal(gotQuery.Roles, wantRoles) {
		t.Errorf("roles = %v, want %v", gotQuery.Roles, wantRoles)
	}
	if gotQuery.ID != "abc" || gotQuery.Path != "/roots/claude/p/abc.jsonl" || gotQuery.Context != 2 || gotQuery.MaxBytes != 900 || gotQuery.MaxEventBytes != 60 || !gotQuery.IncludeSubagents || !gotQuery.ScriptCalls || !slices.Equal(gotQuery.Lines, wantLines) {
		t.Errorf("query = %+v", gotQuery)
	}
	if gotRoots.Claude != "/roots/claude" || gotRoots.Pi != "/roots/pi" {
		t.Errorf("roots = %+v", gotRoots)
	}
	for _, want := range []string{":9  result:Bash", "    permission denied", "2 selected events left out by the size cap", "resume at line 12 (--line 12- reads on to the end)"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if want := "/roots/claude/p/abc.jsonl: malformed-lines: skipped 1 unparseable lines\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}

	code, stdout, _ = runCommandWithOperations(t, sessionLoader(t), operations, "sessions", "read", "--id", "abc", "--json")

	var document session.ReadReport
	if err := json.Unmarshal([]byte(stdout), &document); code != 0 || err != nil {
		t.Fatalf("json exit code = %d, decode error = %v\n%s", code, err, stdout)
	}
	if gotQuery.MaxBytes != 24000 || gotQuery.MaxEventBytes != 0 || len(gotQuery.Lines) != 0 || len(gotQuery.Roles) != 0 {
		t.Errorf("query = %+v, want the whole session and every role under the 24000-byte cap alone", gotQuery)
	}
	if document.TotalEvents != 7 || document.OmittedEvents != 2 || document.NextLine == nil || *document.NextLine != 12 || len(document.Events) != 1 || document.Events[0].Text != "permission denied" {
		t.Errorf("document = %+v", document)
	}
}

func TestSessionsReadIncompleteKeepsEventsAndExitsNonzero(t *testing.T) {
	operations := commandOperations{
		sessionRead: func(context.Context, session.Roots, session.ReadQuery) (session.ReadReport, error) {
			return session.ReadReport{Events: []session.Event{{Line: 1, Position: 1, Role: session.RoleUser, Text: "readable"}}, TotalEvents: 1}, nil
		},
	}

	code, stdout, stderr := runCommandWithOperations(t, sessionLoader(t), operations, "sessions", "read", "--id", "abc", "--line", "1", "--json")

	if code != 1 || !strings.Contains(stdout, `"complete":false`) || !strings.Contains(stdout, `"text":"readable"`) {
		t.Errorf("exit = %d, stdout = %q; want exit 1 with the incomplete report's events", code, stdout)
	}
	if want := "esheep: session read is incomplete\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestSessionsReadPartialKeepsEventsAndCountsMissingLines(t *testing.T) {
	for _, test := range []struct {
		complete bool
		want     string
	}{
		{complete: true, want: "esheep: session read is partial: 1 of 3 --line values selected no event\n"},
		{complete: false, want: "esheep: session read is incomplete and partial: 1 of 3 --line values selected no event\n"},
	} {
		operations := commandOperations{
			sessionRead: func(context.Context, session.Roots, session.ReadQuery) (session.ReadReport, error) {
				return session.ReadReport{
					Complete:     test.complete,
					Events:       []session.Event{{Line: 1, Position: 1, Role: session.RoleUser, Text: "readable"}},
					MissingLines: []session.MissingLines{{Lines: "9", Message: "past the end; the transcript ends at line 1", Reason: session.MissingPastEnd}},
					Partial:      true,
				}, nil
			},
		}

		code, stdout, stderr := runCommandWithOperations(t, sessionLoader(t), operations, "sessions", "read", "--id", "abc", "--line", "1,9", "--line", "1-", "--json")

		if code != 1 || stderr != test.want || !json.Valid([]byte(stdout)) || !strings.Contains(stdout, `"text":"readable"`) {
			t.Errorf("exit = %d, stderr = %q, stdout = %q; want exit 1, %q, and the events", code, stderr, stdout, test.want)
		}
	}
}

func TestSessionsReadFailureKeepsDiagnosticsAndPrintsNoEvents(t *testing.T) {
	operations := commandOperations{
		sessionRead: func(context.Context, session.Roots, session.ReadQuery) (session.ReadReport, error) {
			return session.ReadReport{
				Diagnostics: []session.Diagnostic{{Code: "walk", Message: "permission denied", Path: "/roots/claude"}},
				Events:      []session.Event{{Line: 1, Text: "partial"}},
			}, errors.New("no session has that ID")
		},
	}

	for _, mode := range [][]string{nil, {"--json"}} {
		code, stdout, stderr := runCommandWithOperations(t, sessionLoader(t), operations, append([]string{"sessions", "read", "--id", "abc", "--line", "1"}, mode...)...)

		if code != 1 || stdout != "" {
			t.Errorf("read %v: exit = %d, stdout = %q, want exit 1 and no payload", mode, code, stdout)
		}
		if want := "/roots/claude: walk: permission denied\nesheep: no session has that ID\n"; stderr != want {
			t.Errorf("read %v: stderr = %q, want %q", mode, stderr, want)
		}
	}
}

func TestWorkCommandsUseSharedHomeOverridesAndLabelOutput(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "codex-home")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{"sessions", "archived_sessions"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "archived_sessions", "work.jsonl")
	content := `{"type":"session_meta","payload":{"id":"work","originator":"codex_work_desktop","history_mode":"paginated"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"text":"migration plan"}]}}
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	index := `{"id":"work","thread_name":"Plan the migration","updated_at":"2026-11-20T10:00:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(root, "session_index.jsonl"), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"toml", "environment", "flag"} {
		t.Run(source, func(t *testing.T) {
			env := map[string]string{"HOME": base, "XDG_CONFIG_HOME": filepath.Join(base, "config")}
			configuredRoot := filepath.Join(base, "missing")
			var flags []string
			switch source {
			case "toml":
				configuredRoot = root
			case "environment":
				env["ESHEEP_CODEX_HOME"] = root
			case "flag":
				env["ESHEEP_CODEX_HOME"] = filepath.Join(base, "missing-env")
				flags = []string{"--codex-home", root}
			}
			configPath := filepath.Join(base, source+".toml")
			if err := os.WriteFile(configPath, fmt.Appendf(nil, "[sessions.codex]\nhome = %q\n", configuredRoot), 0o600); err != nil {
				t.Fatal(err)
			}
			load := func(options config.LoadOptions) (config.LoadResult, error) {
				options.Env = env
				return config.Load(options)
			}
			for _, test := range []struct {
				args []string
				json bool
				name string
			}{
				{name: "list", args: []string{"sessions", "list"}},
				{name: "list JSON", args: []string{"sessions", "list", "--json"}, json: true},
				{name: "search", args: []string{"sessions", "search", "migration"}},
				{name: "search JSON", args: []string{"sessions", "search", "migration", "--json"}, json: true},
			} {
				t.Run(test.name, func(t *testing.T) {
					args := append([]string{"--config", configPath, "--harness", "chatgpt-work", "--archive-state", "archived"}, flags...)
					args = append(args, test.args...)

					code, stdout, stderr := runCommandWithOperations(t, load, commandOperations{sessionList: session.List, sessionSearch: session.Search}, args...)

					if code != 0 || stderr != "" {
						t.Fatalf("exit code = %d, stderr = %q", code, stderr)
					}
					if !test.json {
						if !strings.Contains(stdout, "chatgpt-work") || !strings.Contains(stdout, path) || !strings.Contains(stdout, "archived") || !strings.Contains(stdout, "Plan the migration") {
							t.Errorf("stdout = %q, want Work label, indexed title, and canonical path", stdout)
						}
						return
					}
					var report session.SearchReport
					if err := json.Unmarshal([]byte(stdout), &report); err != nil {
						t.Fatal(err)
					}
					if !report.Complete || len(report.Diagnostics) != 0 || len(report.Sessions) != 1 {
						t.Fatalf("JSON report = %+v", report)
					}
					entry := report.Sessions[0]
					if entry.Harness != session.HarnessChatGPTWork || entry.Path != path || entry.ID != "work" || !entry.Archived || entry.Title != "Plan the migration" {
						t.Errorf("JSON session = %+v", entry)
					}
					if strings.HasPrefix(test.name, "search") && (len(entry.Hits) != 1 || entry.Hits[0].Line != 2 || entry.Hits[0].Role != session.RoleAssistant) {
						t.Errorf("JSON hits = %+v, want assistant text on line 2", entry.Hits)
					}
				})
			}
		})
	}
}
