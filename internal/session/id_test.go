package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIDFilterPreservesMatchingSessions(t *testing.T) {
	base := t.TempDir()
	roots := Roots{
		Claude: filepath.Join(base, "claude"), ClaudeCowork: filepath.Join(base, "cowork"),
		CodexArchivedSessions: filepath.Join(base, "archive"), CodexSessions: filepath.Join(base, "codex"),
		Pi: filepath.Join(base, "pi"),
	}
	started := time.Date(2026, 9, 6, 10, 0, 0, 0, time.UTC)
	modified := started.Add(time.Hour)
	paths := map[string]string{
		"claude":      filepath.Join(roots.Claude, "project", "Shared.jsonl"),
		"child":       filepath.Join(roots.Claude, "project", "parent", "subagents", "Shared.jsonl"),
		"codex":       filepath.Join(roots.CodexSessions, "filename-id.jsonl"),
		"work":        filepath.Join(roots.CodexArchivedSessions, "work.jsonl"),
		"pi":          filepath.Join(roots.Pi, "pi.jsonl"),
		"cowork-a":    filepath.Join(roots.ClaudeCowork, "scope-a", "group", "local_Shared", "audit.jsonl"),
		"cowork-b":    filepath.Join(roots.ClaudeCowork, "scope-b", "group", "local_Shared", "audit.jsonl"),
		"fallback":    filepath.Join(roots.CodexSessions, "fallback.jsonl"),
		"pi-fallback": filepath.Join(roots.Pi, "pi-fallback.jsonl"),
	}
	claudeMessage := `{"type":"user","timestamp":"2026-09-06T10:00:00Z","cwd":"/project","message":{"content":"needle"}}`
	for _, name := range []string{"claude", "child", "cowork-a", "cowork-b"} {
		writeTranscript(t, paths[name], modified, claudeMessage, `{"type":"ai-title","aiTitle":"Session title"}`)
	}
	for _, name := range []string{"codex", "work"} {
		originator := "cli"
		if name == "work" {
			originator = "codex_work_desktop"
		}
		writeTranscript(t, paths[name], modified,
			fmt.Sprintf(`{"type":"session_meta","payload":{"id":"Shared","timestamp":"2026-09-06T10:00:00Z","cwd":"/project","originator":%q}}`, originator),
			`{"type":"event_msg","payload":{"type":"user_message","message":"needle"}}`,
			strings.Repeat("{}\n", 600)+`{"type":"turn_context","payload":{"workspace_roots":["/project","/late-project"]}}`)
	}
	writeTranscript(t, paths["pi"], modified,
		`{"type":"session","id":"Shared","timestamp":"2026-09-06T10:00:00Z","cwd":"/project"}`,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"needle"}]}}`,
		strings.Repeat("{}\n", 50)+`{"type":"session_info","name":"Late title"}`)
	writeTranscript(t, paths["fallback"], modified, `{"type":"event_msg","payload":{"type":"user_message","message":"needle"}}`)
	writeTranscript(t, paths["pi-fallback"], modified, `{"type":"message","message":{"role":"user","content":[{"type":"text","text":"needle"}]}}`)
	writeTranscript(t, filepath.Join(roots.CodexSessions, "empty-work.jsonl"), modified,
		`{"type":"session_meta","payload":{"id":"Empty","originator":"codex_work_desktop"}}`,
		`{"type":"session_info","payload":{"title":"needle"}}`)
	writeTranscript(t, filepath.Join(roots.ClaudeCowork, "scope", "group", "local_Empty", "audit.jsonl"), modified,
		`{"type":"user","isMeta":true,"message":{"content":"needle"}}`)
	query := SearchQuery{Pattern: regexp.MustCompile("needle"), Roles: []Role{RoleUser}}
	all := List(context.Background(), roots, Filter{IncludeSubagents: true})
	allHits := Search(context.Background(), roots, Filter{IncludeSubagents: true}, query)
	if !all.Complete || len(all.Diagnostics) != 0 || len(all.Sessions) != len(paths) ||
		!allHits.Complete || len(allHits.Diagnostics) != 0 || len(allHits.Sessions) != len(paths) {
		t.Fatalf("fixture inventory = %+v, search = %+v", all, allHits)
	}
	wantShared := SharedIDs{"Shared": {}, "local_Shared": {}}
	if !reflect.DeepEqual(all.SharedIDs, wantShared) || !reflect.DeepEqual(allHits.SharedIDs, wantShared) {
		t.Errorf("shared IDs = %v in List and %v in Search, want %v", all.SharedIDs, allHits.SharedIDs, wantShared)
	}

	for _, test := range []struct {
		filter    Filter
		name      string
		subagents int
		undated   int
		want      []string
	}{
		{name: "union and repeated IDs", filter: Filter{IDs: []string{"Shared", "local_Shared", "Shared"}}, want: []string{"claude", "codex", "work", "pi", "cowork-a", "cowork-b"}, subagents: 1},
		{name: "case sensitive", filter: Filter{IDs: []string{"shared"}}},
		{name: "no prefixes", filter: Filter{IDs: []string{"Shar"}}},
		{name: "no substrings", filter: Filter{IDs: []string{"hared"}}},
		{name: "header overrides filename", filter: Filter{IDs: []string{"filename-id"}}},
		{name: "Codex filename fallback", filter: Filter{IDs: []string{"fallback"}}, want: []string{"fallback"}},
		{name: "Pi filename fallback", filter: Filter{IDs: []string{"pi-fallback.jsonl"}}, want: []string{"pi-fallback"}},
		{name: "Cowork short ID", filter: Filter{IDs: []string{"local_Shared"}}, want: []string{"cowork-a", "cowork-b"}},
		{name: "Cowork scoped ID", filter: Filter{IDs: []string{"scope-a/group/local_Shared"}}, want: []string{"cowork-a"}},
		{name: "Cowork scoped and short overlap", filter: Filter{IDs: []string{"scope-a/group/local_Shared", "local_Shared"}}, want: []string{"cowork-a", "cowork-b"}},
		{name: "Work and Cowork eligibility", filter: Filter{IDs: []string{"Empty", "local_Empty"}}},
		{name: "harness intersection", filter: Filter{Harnesses: []Harness{HarnessPi}, IDs: []string{"Shared"}}, want: []string{"pi"}},
		{name: "archive intersection", filter: Filter{ArchiveState: ArchiveArchived, IDs: []string{"Shared"}}, want: []string{"work"}},
		{name: "late project intersection", filter: Filter{IDs: []string{"Shared"}, Project: "LATE-PROJECT"}, want: []string{"codex", "work"}},
		{name: "since intersection", filter: Filter{IDs: []string{"Shared"}, Since: modified.Add(time.Second)}, subagents: 1, undated: 3},
		{name: "just past the clock skew margin", filter: Filter{IDs: []string{"Shared"}, Since: modified.Add(24*time.Hour + time.Nanosecond)}},
		{name: "until intersection", filter: Filter{IDs: []string{"Shared"}, Until: started.Add(-time.Second)}, subagents: 1, undated: 3},
		{name: "subagents on request", filter: Filter{IDs: []string{"Shared"}, IncludeSubagents: true}, want: []string{"claude", "child", "codex", "work", "pi"}},
		{name: "exclusion", filter: Filter{ExcludeIDs: []string{"Shared", "fallback"}}, want: []string{"cowork-a", "cowork-b", "pi-fallback"}},
		{name: "exclusion covers subagents", filter: Filter{ExcludeIDs: []string{"Shared"}, IncludeSubagents: true}, want: []string{"cowork-a", "cowork-b", "fallback", "pi-fallback"}},
		{name: "exclusion is exact", filter: Filter{ExcludeIDs: []string{"Shar", "hared", "shared", "filename-id"}}, want: []string{"claude", "codex", "work", "pi", "cowork-a", "cowork-b", "fallback", "pi-fallback"}},
		{name: "exclusion by Cowork short ID", filter: Filter{ExcludeIDs: []string{"local_Shared"}, Harnesses: []Harness{HarnessClaudeCowork}}},
		{name: "exclusion by Cowork scoped ID", filter: Filter{ExcludeIDs: []string{"scope-a/group/local_Shared"}, IDs: []string{"local_Shared"}}, want: []string{"cowork-b"}},
		{name: "exclusion by Cowork short ID wins over scoped ID", filter: Filter{ExcludeIDs: []string{"local_Shared"}, IDs: []string{"scope-a/group/local_Shared"}}},
		{name: "exclusion wins over selection", filter: Filter{ExcludeIDs: []string{"Shared"}, IDs: []string{"Shared", "fallback"}}, want: []string{"fallback"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var wantedPaths []string
			for _, name := range test.want {
				wantedPaths = append(wantedPaths, paths[name])
			}
			var wantSessions []Session
			for _, entry := range all.Sessions {
				if slices.Contains(wantedPaths, entry.Path) {
					wantSessions = append(wantSessions, entry)
				}
			}
			var wantHits []Match
			for _, entry := range allHits.Sessions {
				if slices.Contains(wantedPaths, entry.Path) {
					wantHits = append(wantHits, entry)
				}
			}

			list := List(context.Background(), roots, test.filter)
			search := Search(context.Background(), roots, test.filter, query)

			if !list.Complete || !reflect.DeepEqual(list.Sessions, wantSessions) {
				t.Errorf("List = %+v, want sessions %+v", list, wantSessions)
			}
			if !search.Complete || !reflect.DeepEqual(search.Sessions, wantHits) {
				t.Errorf("Search = %+v, want matches %+v", search, wantHits)
			}
			for _, diagnostics := range [][]Diagnostic{list.Diagnostics, search.Diagnostics} {
				codes := make(map[string]int)
				for _, diagnostic := range diagnostics {
					codes[diagnostic.Code]++
					if diagnostic.Code == codeSubagentExcluded && diagnostic.Path != paths["child"] {
						t.Errorf("diagnostic = %+v, want it to name the subagent transcript", diagnostic)
					}
				}
				if len(diagnostics) != test.subagents+test.undated || codes[codeSubagentExcluded] != test.subagents || codes[codeUndatedEvents] != test.undated {
					t.Errorf("diagnostics = %+v, want %d subagent-excluded and %d undated-events", diagnostics, test.subagents, test.undated)
				}
			}
		})
	}
}

func TestIDFilterSkipsUnrelatedCoworkCompanions(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "scope", "group", "local_broken", "audit.jsonl")
	writeTranscript(t, path, time.Date(2026, 9, 6, 10, 0, 0, 0, time.UTC), `{"type":"user","message":{"content":"needle"}}`)
	if err := os.Mkdir(filepath.Dir(path)+".json", 0o700); err != nil {
		t.Fatal(err)
	}

	unrelated := List(context.Background(), Roots{ClaudeCowork: root}, Filter{IDs: []string{"local_other"}})
	excluded := List(context.Background(), Roots{ClaudeCowork: root}, Filter{ExcludeIDs: []string{"local_broken"}})
	matching := List(context.Background(), Roots{ClaudeCowork: root}, Filter{IDs: []string{"local_broken"}})

	if !excluded.Complete || len(excluded.Diagnostics) != 0 || len(excluded.Sessions) != 0 {
		t.Errorf("excluding lookup = %+v, want complete empty result without companion diagnostics", excluded)
	}
	if !unrelated.Complete || len(unrelated.Diagnostics) != 0 || len(unrelated.Sessions) != 0 {
		t.Errorf("unrelated lookup = %+v, want complete empty result without companion diagnostics", unrelated)
	}
	if matching.Complete || len(matching.Diagnostics) != 1 || matching.Diagnostics[0].Code != codeMetadataRead || len(matching.Sessions) != 1 {
		t.Errorf("matching lookup = %+v, want readable session and incomplete companion diagnostic", matching)
	}
}

func TestIDFilterReportsRequiredReadFailures(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission failures require an unprivileged user")
	}
	root := t.TempDir()
	path := filepath.Join(root, "unreadable.jsonl")
	writeTranscript(t, path, time.Date(2026, 9, 6, 10, 0, 0, 0, time.UTC), `{"type":"session_meta","payload":{"id":"header-id"}}`)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })

	for _, test := range []struct {
		complete bool
		id       string
		name     string
		roots    Roots
	}{
		{name: "unrelated Claude path", roots: Roots{Claude: root}, id: "other", complete: true},
		{name: "matching Claude path", roots: Roots{Claude: root}, id: "unreadable"},
		{name: "Codex requires header", roots: Roots{CodexSessions: root}, id: "other"},
		{name: "Pi requires metadata", roots: Roots{Pi: root}, id: "other"},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := List(context.Background(), test.roots, Filter{IDs: []string{test.id}})

			if report.Complete != test.complete || len(report.Sessions) != 0 {
				t.Errorf("List = %+v, want complete %v and no sessions", report, test.complete)
			}
			if test.complete && len(report.Diagnostics) != 0 {
				t.Errorf("diagnostics = %+v, want none for excluded path", report.Diagnostics)
			}
			if !test.complete && (len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != codeTranscriptRead) {
				t.Errorf("diagnostics = %+v, want required transcript read failure", report.Diagnostics)
			}
		})
	}
}

func TestIDFilterDiagnosesMatchesLeftOutAsSubagents(t *testing.T) {
	base := t.TempDir()
	roots := Roots{Claude: filepath.Join(base, "claude"), CodexSessions: filepath.Join(base, "codex"), Pi: filepath.Join(base, "pi")}
	paths := map[string]string{
		"main":      filepath.Join(roots.Claude, "project", "main.jsonl"),
		"delegated": filepath.Join(roots.Claude, "project", "delegated.jsonl"),
		"agent-abc": filepath.Join(roots.Claude, "project", "main", "subagents", "agent-abc.jsonl"),
		"labeled":   filepath.Join(roots.CodexSessions, "rollout.jsonl"),
		"scout":     filepath.Join(roots.Pi, "project", "scout.jsonl"),
	}
	writeTranscript(t, paths["main"], time.Now(), claudeUserLine(t, "find the needle"))
	writeTranscript(t, paths["delegated"], time.Now(), claudeUserLine(t, "Act as the review sub-agent for this task.\n\nFind the needle."))
	writeTranscript(t, paths["agent-abc"], time.Now(), claudeUserLine(t, "find the needle"))
	writeTranscript(t, paths["labeled"], time.Now(),
		`{"type":"session_meta","payload":{"id":"labeled","cwd":"/work","thread_source":"subagent"}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"find the needle"}}`)
	writeTranscript(t, paths["scout"], time.Now(),
		`{"type":"session","id":"scout","timestamp":"2026-11-20T10:00:00Z","cwd":"/work"}`,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"find the needle"}]}}`)
	if err := os.WriteFile(paths["scout"]+".meta", []byte(`{"agent":"scout"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	query := SearchQuery{Pattern: regexp.MustCompile("needle")}

	for _, id := range []string{"delegated", "agent-abc", "labeled", "scout"} {
		t.Run(id, func(t *testing.T) {
			list := List(context.Background(), roots, Filter{IDs: []string{id}})
			search := Search(context.Background(), roots, Filter{IDs: []string{id}}, query)
			included := List(context.Background(), roots, Filter{IDs: []string{id}, IncludeSubagents: true})

			if !list.Complete || len(list.Sessions) != 0 || !search.Complete || len(search.Sessions) != 0 {
				t.Errorf("List = %+v, Search = %+v; want complete reports without the subagent session", list, search)
			}
			for _, diagnostics := range [][]Diagnostic{list.Diagnostics, search.Diagnostics} {
				if len(diagnostics) != 1 || diagnostics[0].Code != "subagent-excluded" || diagnostics[0].Path != paths[id] ||
					!strings.Contains(diagnostics[0].Message, strconv.Quote(id)) || !strings.Contains(diagnostics[0].Message, "--subagents") {
					t.Errorf("diagnostics = %+v, want one subagent-excluded diagnostic naming %q, its transcript, and --subagents", diagnostics, id)
				}
			}
			if len(included.Sessions) != 1 || included.Sessions[0].Path != paths[id] || len(included.Diagnostics) != 0 {
				t.Errorf("List(subagents) = %+v with diagnostics %+v, want the session and no diagnostic", included.Sessions, included.Diagnostics)
			}
		})
	}

	for _, test := range []struct {
		filter Filter
		name   string
		want   int
	}{
		{name: "a main session", filter: Filter{IDs: []string{"main"}}, want: 1},
		{name: "no ID filter", filter: Filter{}, want: 1},
		{name: "another filter excludes the subagent", filter: Filter{IDs: []string{"delegated"}, Project: "elsewhere"}},
		{name: "an unknown ID", filter: Filter{IDs: []string{"missing"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			list := List(context.Background(), roots, test.filter)

			if len(list.Sessions) != test.want || len(list.Diagnostics) != 0 {
				t.Errorf("List = %+v with diagnostics %+v, want %d sessions and no diagnostic", list.Sessions, list.Diagnostics, test.want)
			}
		})
	}
}

func TestIDFilterFindsAMainSessionAlsoLinkedBeneathSubagents(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "z", "main.jsonl")
	linked := filepath.Join(root, "a", "subagents", "agent-x.jsonl")
	writeTranscript(t, main, time.Now(), claudeUserLine(t, "find the needle"))
	if err := os.MkdirAll(filepath.Dir(linked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(main, linked); err != nil {
		t.Fatal(err)
	}
	roots := Roots{Claude: root}

	unfiltered := List(context.Background(), roots, Filter{})
	byID := List(context.Background(), roots, Filter{IDs: []string{"main"}})

	if len(unfiltered.Sessions) != 1 || unfiltered.Sessions[0].Path != main {
		t.Fatalf("List = %+v, want the main session", unfiltered.Sessions)
	}
	if !reflect.DeepEqual(byID.Sessions, unfiltered.Sessions) || len(byID.Diagnostics) != 0 {
		t.Errorf("List(ID) = %+v with diagnostics %+v, want the session the unfiltered list returns", byID.Sessions, byID.Diagnostics)
	}
}
