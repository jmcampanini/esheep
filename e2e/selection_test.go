package e2e

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

type selection struct {
	MatchedHits       int     `json:"matched_hits"`
	MatchedSessions   int     `json:"matched_sessions"`
	NextCursor        *string `json:"next_cursor"`
	OmittedSessions   int     `json:"omitted_sessions"`
	RemainingSessions int     `json:"remaining_sessions"`
	Sessions          []struct {
		ID string `json:"id"`
	} `json:"sessions"`
	Sources []struct {
		MatchedSessions int `json:"matched_sessions"`
	} `json:"sources"`
}

func (s selection) ids() string {
	ids := make([]string, 0, len(s.Sessions))
	for _, entry := range s.Sessions {
		ids = append(ids, entry.ID)
	}
	return strings.Join(ids, " ")
}

func decodeSelection(t *testing.T, result processResult) selection {
	t.Helper()
	assertSuccess(t, result)
	var report selection
	if err := json.Unmarshal([]byte(result.stdout), &report); err != nil {
		t.Fatalf("decode report: %v\n%s", err, result.stdout)
	}
	return report
}

func TestExcludedSessionsLeaveEveryPageAndCount(t *testing.T) {
	home := filepath.Join(workDir, "exclusion", "home")
	environment := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config")}
	for id, stamp := range map[string]string{
		"task-1": "2026-01-05T10:00:00Z", "task-2": "2026-01-04T10:00:00Z", "task-3": "2026-01-03T10:00:00Z", "task-4": "2026-01-02T10:00:00Z",
	} {
		line := `{"type":"user","timestamp":"` + stamp + `","message":{"content":"needle"}}`
		writeSessionTranscript(t, filepath.Join(home, ".claude", "projects", "project", id+".jsonl"), line, line)
	}
	before := snapshotTree(t, home)
	list := func(flags ...string) processResult {
		return runEsheep(t, environment, append([]string{"sessions", "list", "--harness", "claude"}, flags...)...)
	}
	search := func(flags ...string) selection {
		return decodeSelection(t, runEsheep(t, environment, append([]string{"sessions", "search", "needle", "--harness", "claude", "--json"}, flags...)...))
	}

	limited := decodeSelection(t, list("--json", "--exclude-id", "task-1", "--exclude-id", "task-3,task", "--limit", "1"))
	if limited.ids() != "task-2" || limited.MatchedSessions != 2 || limited.OmittedSessions != 1 {
		t.Errorf("limited list = %+v, want task-2 of two sessions", limited)
	}
	unlimited := decodeSelection(t, list("--json", "--exclude-id", "task-2"))
	if unlimited.ids() != "task-1 task-3 task-4" || unlimited.MatchedSessions != 3 || unlimited.OmittedSessions != 0 {
		t.Errorf("unlimited list = %+v, want every session but task-2", unlimited)
	}
	text := list("--exclude-id", "task-1", "--limit", "1")
	assertSuccess(t, text)
	if !strings.HasPrefix(text.stdout, "Showing 1 of 3 sessions; 2 omitted by --limit.\n") || !strings.Contains(text.stdout, "task-2.jsonl") || strings.Contains(text.stdout, "task-1") {
		t.Errorf("text list = %q, want an omission line and task-2 only", text.stdout)
	}

	first := search("--exclude-id", "task-1,task-3", "--limit", "1")
	if first.ids() != "task-2" || first.MatchedSessions != 2 || first.MatchedHits != 4 || first.RemainingSessions != 1 || first.NextCursor == nil ||
		len(first.Sources) != 1 || first.Sources[0].MatchedSessions != 2 {
		t.Fatalf("first page = %+v, want task-2 with one session remaining", first)
	}
	second := search("--exclude-id", "task-1,task-3", "--limit", "1", "--cursor", *first.NextCursor)
	if second.ids() != "task-4" || second.RemainingSessions != 0 || second.NextCursor != nil {
		t.Errorf("second page = %+v, want task-4 last", second)
	}
	both := search("--id", "task-1,task-2", "--exclude-id", "task-1")
	if both.ids() != "task-2" || both.MatchedSessions != 1 || both.MatchedHits != 2 {
		t.Errorf("selected and excluded search = %+v, want task-2 only", both)
	}

	if got := snapshotTree(t, home); got != before {
		t.Error("session commands modified the session store")
	}
}
