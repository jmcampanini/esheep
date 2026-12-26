package session

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"testing"
	"time"
)

func TestRequestedIDOutcomes(t *testing.T) {
	base := t.TempDir()
	roots := Roots{
		Claude: filepath.Join(base, "claude"), ClaudeCowork: filepath.Join(base, "cowork"),
		CodexArchivedSessions: filepath.Join(base, "archive"), CodexSessions: filepath.Join(base, "codex"),
	}
	modified := time.Date(2026, 9, 6, 11, 0, 0, 0, time.UTC)
	paths := map[string]string{
		"loud":         filepath.Join(roots.Claude, "a", "loud.jsonl"),
		"quiet":        filepath.Join(roots.Claude, "a", "quiet.jsonl"),
		"child":        filepath.Join(roots.Claude, "a", "loud", "subagents", "child.jsonl"),
		"shared-quiet": filepath.Join(roots.Claude, "b", "shared.jsonl"),
		"shared-child": filepath.Join(roots.Claude, "a", "loud", "subagents", "shared.jsonl"),
		"work":         filepath.Join(roots.CodexSessions, "work.jsonl"),
		"archived":     filepath.Join(roots.CodexArchivedSessions, "archived.jsonl"),
		"cowork":       filepath.Join(roots.ClaudeCowork, "scope", "group", "local_plan", "audit.jsonl"),
		"title-only":   filepath.Join(roots.ClaudeCowork, "scope", "group", "local_empty", "audit.jsonl"),
	}
	const quiet = `{"type":"user","timestamp":"2026-09-06T10:00:00Z","cwd":"/work/api","message":{"content":"hello"}}`
	const needle = `{"type":"user","timestamp":"2026-09-06T10:00:00Z","cwd":"/work/api","message":{"content":"needle"}}`
	for name, line := range map[string]string{
		"loud": needle, "quiet": quiet, "child": needle, "shared-quiet": quiet, "shared-child": needle, "cowork": needle,
		"title-only": `{"type":"user","isMeta":true,"message":{"content":"needle"}}`,
	} {
		writeTranscript(t, paths[name], modified, line)
	}
	writeTranscript(t, paths["work"], modified,
		`{"type":"session_meta","payload":{"id":"work","originator":"codex_work_desktop"}}`,
		`{"type":"event_msg","timestamp":"2026-09-06T10:00:00Z","payload":{"type":"user_message","message":"needle"}}`)
	writeTranscript(t, paths["archived"], modified,
		`{"type":"session_meta","payload":{"id":"archived"}}`,
		`{"type":"event_msg","timestamp":"2026-09-06T10:00:00Z","payload":{"type":"user_message","message":"needle"}}`)
	seen := func(name string, harness Harness, status IDStatus, reason IDReason) RequestedTranscript {
		return RequestedTranscript{Harness: harness, Path: paths[name], Reason: reason, Status: status}
	}
	one := func(id string, transcript RequestedTranscript) []RequestedID {
		return []RequestedID{{ID: id, Status: transcript.Status, Transcripts: []RequestedTranscript{transcript}}}
	}
	unseen := func(id string, status IDStatus, reason IDReason) []RequestedID {
		return []RequestedID{{ID: id, Reason: reason, Status: status, Transcripts: []RequestedTranscript{}}}
	}
	sessionStart := time.Date(2026, 9, 6, 10, 0, 0, 0, time.UTC)

	for _, test := range []struct {
		filter         Filter
		name           string
		list           []RequestedID
		listSearched   int
		search         []RequestedID
		searchSearched int
	}{
		{
			name: "no requested IDs", filter: Filter{Harnesses: []Harness{HarnessClaude}},
			list: []RequestedID{}, listSearched: 3, search: []RequestedID{}, searchSearched: 3,
		},
		{
			name: "matched", filter: Filter{IDs: []string{"loud"}},
			list: one("loud", seen("loud", HarnessClaude, "matched", "")), listSearched: 1,
			search: one("loud", seen("loud", HarnessClaude, "matched", "")), searchSearched: 1,
		},
		{
			name: "searched without a match", filter: Filter{IDs: []string{"quiet"}},
			list: one("quiet", seen("quiet", HarnessClaude, "matched", "")), listSearched: 1,
			search: one("quiet", seen("quiet", HarnessClaude, "no-matching-events", "")), searchSearched: 1,
		},
		{
			name: "no event in the period", filter: Filter{IDs: []string{"loud"}, Since: sessionStart.Add(time.Second)},
			list: one("loud", seen("loud", HarnessClaude, "no-matching-events", "")), listSearched: 1,
			search: one("loud", seen("loud", HarnessClaude, "no-matching-events", "")), searchSearched: 1,
		},
		{
			name: "event in the period", filter: Filter{IDs: []string{"loud"}, Since: sessionStart},
			list: one("loud", seen("loud", HarnessClaude, "matched", "")), listSearched: 1,
			search: one("loud", seen("loud", HarnessClaude, "matched", "")), searchSearched: 1,
		},
		{
			name: "subagent", filter: Filter{IDs: []string{"child"}},
			list:   one("child", seen("child", HarnessClaude, "excluded", "subagent")),
			search: one("child", seen("child", HarnessClaude, "excluded", "subagent")),
		},
		{
			name: "project", filter: Filter{IDs: []string{"loud"}, Project: "elsewhere"},
			list:   one("loud", seen("loud", HarnessClaude, "excluded", "project")),
			search: one("loud", seen("loud", HarnessClaude, "excluded", "project")),
		},
		{
			name: "subagent another filter also excludes", filter: Filter{IDs: []string{"child"}, Project: "elsewhere"},
			list:   one("child", seen("child", HarnessClaude, "excluded", "project")),
			search: one("child", seen("child", HarnessClaude, "excluded", "project")),
		},
		{
			name: "archive state read from a companion", filter: Filter{IDs: []string{"local_plan"}, ArchiveState: ArchiveArchived},
			list:   one("local_plan", seen("cowork", HarnessClaudeCowork, "excluded", "archive-state")),
			search: one("local_plan", seen("cowork", HarnessClaudeCowork, "excluded", "archive-state")),
		},
		{
			name: "archive state narrows the Codex directories", filter: Filter{IDs: []string{"archived"}, ArchiveState: ArchiveActive},
			list: unseen("archived", "not-found", ""), search: unseen("archived", "not-found", ""),
		},
		{
			name: "Work session in the root Codex shares", filter: Filter{IDs: []string{"work"}, Harnesses: []Harness{HarnessCodex}},
			list:   one("work", seen("work", HarnessChatGPTWork, "excluded", "harness")),
			search: one("work", seen("work", HarnessChatGPTWork, "excluded", "harness")),
		},
		{
			name: "no saved conversation", filter: Filter{IDs: []string{"local_empty"}},
			list:   one("local_empty", seen("title-only", HarnessClaudeCowork, "excluded", "no-conversation")),
			search: one("local_empty", seen("title-only", HarnessClaudeCowork, "excluded", "no-conversation")),
		},
		{
			name: "also named by an excluded ID", filter: Filter{IDs: []string{"loud"}, ExcludeIDs: []string{"loud"}},
			list:   one("loud", seen("loud", HarnessClaude, "excluded", "exclude-id")),
			search: one("loud", seen("loud", HarnessClaude, "excluded", "exclude-id")),
		},
		{
			name: "excluded subagent", filter: Filter{IDs: []string{"child"}, ExcludeIDs: []string{"child"}},
			list:   one("child", seen("child", HarnessClaude, "excluded", "exclude-id")),
			search: one("child", seen("child", HarnessClaude, "excluded", "exclude-id")),
		},
		{
			name: "excluded ID read from a header", filter: Filter{IDs: []string{"archived"}, ExcludeIDs: []string{"archived"}},
			list:   one("archived", seen("archived", HarnessCodex, "excluded", "exclude-id")),
			search: one("archived", seen("archived", HarnessCodex, "excluded", "exclude-id")),
		},
		{
			name: "Cowork scope excluded by its component", filter: Filter{IDs: []string{"scope/group/local_plan"}, ExcludeIDs: []string{"local_plan"}},
			list:   one("scope/group/local_plan", seen("cowork", HarnessClaudeCowork, "excluded", "exclude-id")),
			search: one("scope/group/local_plan", seen("cowork", HarnessClaudeCowork, "excluded", "exclude-id")),
		},
		{
			name: "excluded ID no transcript carries", filter: Filter{IDs: []string{"loudest"}, ExcludeIDs: []string{"loudest"}},
			list: unseen("loudest", "not-found", ""), search: unseen("loudest", "not-found", ""),
		},
		{
			name: "not found", filter: Filter{IDs: []string{"loudest"}},
			list: unseen("loudest", "not-found", ""), search: unseen("loudest", "not-found", ""),
		},
		{
			name: "in a file --since skipped", filter: Filter{IDs: []string{"loud"}, Since: modified.Add(25 * time.Hour)},
			list: unseen("loud", "unknown", "since-skipped-transcripts"), search: unseen("loud", "unknown", "since-skipped-transcripts"),
		},
		{
			name: "one ID in two transcripts", filter: Filter{IDs: []string{"shared"}},
			list: []RequestedID{{ID: "shared", Status: "matched", Transcripts: []RequestedTranscript{
				seen("shared-child", HarnessClaude, "excluded", "subagent"), seen("shared-quiet", HarnessClaude, "matched", ""),
			}}}, listSearched: 1,
			search: []RequestedID{{ID: "shared", Status: "no-matching-events", Transcripts: []RequestedTranscript{
				seen("shared-child", HarnessClaude, "excluded", "subagent"), seen("shared-quiet", HarnessClaude, "no-matching-events", ""),
			}}}, searchSearched: 1,
		},
		{
			name: "both Cowork forms and a repeated ID", filter: Filter{IDs: []string{"scope/group/local_plan", "missing", "local_plan", "missing"}},
			list: slices.Concat(one("scope/group/local_plan", seen("cowork", HarnessClaudeCowork, "matched", "")), unseen("missing", "not-found", ""),
				one("local_plan", seen("cowork", HarnessClaudeCowork, "matched", ""))), listSearched: 1,
			search: slices.Concat(one("scope/group/local_plan", seen("cowork", HarnessClaudeCowork, "matched", "")), unseen("missing", "not-found", ""),
				one("local_plan", seen("cowork", HarnessClaudeCowork, "matched", ""))), searchSearched: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			list := List(context.Background(), roots, test.filter)
			search := Search(context.Background(), roots, test.filter, SearchQuery{Pattern: regexp.MustCompile("needle")})

			if !list.Complete || !search.Complete {
				t.Fatalf("complete = %t, %t, want both complete", list.Complete, search.Complete)
			}
			if !reflect.DeepEqual(list.RequestedIDs, test.list) || list.SearchedSessions != test.listSearched {
				t.Errorf("List = %+v with %d searched, want %+v with %d", list.RequestedIDs, list.SearchedSessions, test.list, test.listSearched)
			}
			if !reflect.DeepEqual(search.RequestedIDs, test.search) || search.SearchedSessions != test.searchSearched {
				t.Errorf("Search = %+v with %d searched, want %+v with %d", search.RequestedIDs, search.SearchedSessions, test.search, test.searchSearched)
			}
		})
	}
}

func TestRequestedIDsOnIncompleteScans(t *testing.T) {
	modified := time.Date(2026, 9, 6, 11, 0, 0, 0, time.UTC)
	header := `{"type":"session_meta","payload":{"id":"header-id"}}`
	for _, test := range []struct {
		data   []byte
		id     string
		name   string
		reason IDReason
		since  time.Time
		status IDStatus
	}{
		{name: "failure after the ID was read", data: append(compressTranscript(t, header), "broken"...), id: "header-id", status: "unreadable"},
		{name: "failure before the ID was read", data: []byte("broken"), id: "filename-id", status: "unknown", reason: "incomplete-scan"},
		{name: "another ID", data: []byte("broken"), id: "other", status: "unknown", reason: "incomplete-scan"},
		{name: "another ID after skipping a file", data: []byte("broken"), id: "other", since: modified, status: "unknown", reason: "incomplete-scan"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "filename-id.jsonl.zst")
			writeFile(t, path, modified, test.data)
			writeTranscript(t, filepath.Join(root, "old.jsonl"), modified.Add(-48*time.Hour), `{"type":"session_meta","payload":{"id":"old"}}`)
			filter := Filter{IDs: []string{test.id}, Since: test.since}
			want := RequestedID{ID: test.id, Reason: test.reason, Status: test.status, Transcripts: []RequestedTranscript{}}
			if test.status == "unreadable" {
				want.Transcripts = []RequestedTranscript{{Harness: HarnessCodex, Path: path, Status: "unreadable"}}
			}

			list := List(context.Background(), Roots{CodexSessions: root}, filter)
			search := Search(context.Background(), Roots{CodexSessions: root}, filter, SearchQuery{Pattern: regexp.MustCompile("needle")})

			if list.Complete || !reflect.DeepEqual(list.RequestedIDs, []RequestedID{want}) || list.SearchedSessions != 0 {
				t.Errorf("List = %+v, want incomplete with %+v", list, want)
			}
			if search.Complete || !reflect.DeepEqual(search.RequestedIDs, []RequestedID{want}) || search.SearchedSessions != 0 {
				t.Errorf("Search = %+v, want incomplete with %+v", search, want)
			}
		})
	}
}

// expiringContext is canceled once Err has been consulted a number of times.
type expiringContext struct {
	context.Context
	remaining int
}

func (c *expiringContext) Err() error {
	if c.remaining == 0 {
		return context.Canceled
	}
	c.remaining--
	return nil
}

func TestCancellationNeverClaimsAnAbsenceTheScanDidNotEstablish(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "quiet.jsonl"), time.Date(2026, 9, 6, 11, 0, 0, 0, time.UTC),
		`{"type":"user","timestamp":"2026-09-06T10:00:00Z","message":{"content":"hello"}}`)
	filter := Filter{IDs: []string{"quiet", "absent"}, Until: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)}
	type outcome struct {
		complete  bool
		requested []RequestedID
		searched  int
	}
	for name, scan := range map[string]func(context.Context) outcome{
		"list": func(ctx context.Context) outcome {
			report := List(ctx, Roots{Claude: root}, filter)
			return outcome{report.Complete, report.RequestedIDs, report.SearchedSessions}
		},
		"search": func(ctx context.Context) outcome {
			report := Search(ctx, Roots{Claude: root}, filter, SearchQuery{Pattern: regexp.MustCompile("needle")})
			return outcome{report.Complete, report.RequestedIDs, report.SearchedSessions}
		},
	} {
		t.Run(name, func(t *testing.T) {
			statuses := make(map[IDStatus]bool)
			for checks := 0; ; checks++ {
				got := scan(&expiringContext{Context: context.Background(), remaining: checks})

				quiet, absent := got.requested[0], got.requested[1]
				statuses[quiet.Status] = true
				if (quiet.Status == IDNoMatchingEvents) != (got.searched == 1) {
					t.Errorf("after %d checks: quiet = %+v with %d searched, want no-matching-events only once searched", checks, quiet, got.searched)
				}
				if got.complete {
					if absent.Status != IDNotFound {
						t.Errorf("complete scan: absent = %+v, want not-found", absent)
					}
					break
				}
				if absent.Status != IDUnknown || absent.Reason != ReasonIncompleteScan {
					t.Errorf("after %d checks: absent = %+v, want unknown for an incomplete scan", checks, absent)
				}
			}
			for _, want := range []IDStatus{IDUnknown, IDUnreadable, IDNoMatchingEvents} {
				if !statuses[want] {
					t.Errorf("statuses = %v, want cancellation to pass through %s", statuses, want)
				}
			}
		})
	}
}

func TestFailedTextReadWithdrawsNotFound(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "loud.jsonl")
	writeTranscript(t, path, time.Now(), claudeUserLine(t, "needle"))
	query := SearchQuery{Pattern: regexp.MustCompile("needle")}
	found := Search(context.Background(), Roots{Claude: root}, Filter{IDs: []string{"loud", "absent"}}, query)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	report := found.ReadText(context.Background(), query, 0)

	if report.Complete || report.RequestedIDs[0].Status != IDMatched {
		t.Errorf("report = %+v, want incomplete with the search's match kept", report)
	}
	if absent := report.RequestedIDs[1]; absent.Status != IDUnknown || absent.Reason != ReasonIncompleteScan {
		t.Errorf("absent = %+v, want unknown for an incomplete report", absent)
	}
	if absent := found.RequestedIDs[1]; absent.Status != IDNotFound || absent.Reason != "" {
		t.Errorf("ReadText changed its receiver: %+v", absent)
	}
}
