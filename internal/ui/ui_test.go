package ui

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jmcampanini/esheep/internal/session"
)

func TestHumanOutputRemovesTerminalControlsFromTranscriptData(t *testing.T) {
	t.Parallel()
	report := session.ListReport{
		Complete: true,
		Sessions: []session.Session{{
			Harness: session.HarnessClaude,
			ID:      "demo\rsession",
			Path:    "/roots/claude/p/demo.jsonl",
			Title:   "safe\x1b[31m\nnext\u202espoof",
		}},
	}
	var output bytes.Buffer

	if err := WriteSessionList(&output, report, false); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(output.String(), '\x1b') || strings.ContainsRune(output.String(), '\r') || strings.ContainsRune(output.String(), '\u202e') {
		t.Fatalf("output contains terminal controls: %q", output.String())
	}
	if !strings.Contains(output.String(), "TITLE") || !strings.Contains(output.String(), "safe [31m next") {
		t.Fatalf("output = %q", output.String())
	}
}

func TestSearchDisplaysKindsOriginsAndRelationships(t *testing.T) {
	report := session.SearchReport{Sessions: []session.Match{{
		Session: session.Session{Harness: session.HarnessCodex, ID: "demo\r\u202esession", Path: "/events.jsonl", Origin: session.Origin{Kind: session.OriginAutomation, Evidence: map[string]string{"thread_source": "automation\n\x1b[31m", "source": "exec"}}},
		Hits: []session.Hit{
			{Kind: session.KindToolCall, Role: session.RoleTool, Tool: "shell", CallID: "id\r\u202e", Origin: session.EventOrigin{Kind: session.EventOriginAgent}, Excerpt: "command"},
			{Kind: session.KindToolResult, Role: session.RoleTool, ParentCallID: "parent\x1b", Origin: session.EventOrigin{Kind: session.EventOriginTool}, Excerpt: "output"},
			{Kind: session.KindMessage, Role: session.RoleUser, Origin: session.EventOrigin{Kind: session.EventOriginHarness, Evidence: map[string]string{"origin.kind\n": "task-notification\t"}}, Excerpt: "notice"},
		},
	}}}
	var output bytes.Buffer

	if err := WriteSessionSearch(&output, report, false); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"codex  id=demo session  ", "origin=automation source=exec thread_source=automation", "call:shell", "result:?", "origin=agent call_id=id", "origin=tool parent_call_id=parent", "origin=harness origin.kind=task-notification"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("output missing %q:\n%s", want, output.String())
		}
	}
	for _, control := range []rune{'\r', '\x1b', '\u202e', '\t'} {
		if strings.ContainsRune(output.String(), control) {
			t.Errorf("output contains control %U: %q", control, output.String())
		}
	}
}

func TestReadTextKeepsEventLinesAndReportsWhatIsNotShown(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 8, 20, 10, 0, 5, 0, time.Local)
	nextLine := 31
	report := session.ReadReport{
		Session:       session.Session{Harness: session.HarnessClaude, ID: "abc", Path: "/roots/claude/p/abc.jsonl", Projects: []string{"/proj"}, StartedAt: at, Origin: session.Origin{Kind: session.OriginUnknown}},
		TotalEvents:   9,
		OmittedEvents: 1,
		NextLine:      &nextLine,
		Events: []session.Event{
			{Kind: session.KindToolCall, Line: 12, Position: 3, Role: session.RoleTool, Tool: "Bash", CallID: "toolu_1", Origin: session.EventOrigin{Kind: session.EventOriginAgent}, Timestamp: at, Text: `{"command":"make"}`},
			{Kind: session.KindToolResult, Line: 13, Position: 4, Role: session.RoleTool, Tool: "Bash", CallID: "toolu_1", Origin: session.EventOrigin{Kind: session.EventOriginTool}, Error: true, Text: "func main() {\n\treturn\x1b[31m\r\n}\n"},
			{Kind: session.KindToolResult, Line: 20, Position: 7, Role: session.RoleTool, Origin: session.EventOrigin{Kind: session.EventOriginTool}, OmittedContent: []string{"image", "tool_reference"}},
			{Kind: session.KindMessage, Line: 21, Position: 8, Role: session.RoleUser, Origin: session.EventOrigin{Kind: session.EventOriginUnknown}, Text: "long", TextCut: true, TextBytes: 4000},
		},
	}
	var output bytes.Buffer

	if err := WriteSessionRead(&output, report); err != nil {
		t.Fatal(err)
	}

	want := strings.Join([]string{
		"claude  id=abc  2026-08-20 10:00  /proj  active  origin=unknown",
		"/roots/claude/p/abc.jsonl",
		"Showing 4 of 9 events.",
		"",
		"  (2 events not shown)",
		":12  call:Bash  2026-08-20 10:00:05  origin=agent call_id=toolu_1",
		`    {"command":"make"}`,
		":13  result:Bash  -  origin=tool call_id=toolu_1  error",
		"    func main() {",
		"    \treturn [31m",
		"    }",
		"",
		"  (2 events not shown)",
		":20  result:?  -  origin=tool omitted_content=image,tool_reference",
		":21  user  -  origin=unknown",
		"    long",
		"    (text cut: 4 of 4000 bytes shown)",
		"  (1 event not shown)",
		"",
		"1 selected event left out by the size cap; raise --max-bytes, resume at line 31 (--line 31- reads on to the end), or pass --all.",
		"",
	}, "\n")
	if output.String() != want {
		t.Errorf("WriteSessionRead() =\n%s\nwant\n%s", output.String(), want)
	}
}

func TestPartialReadNamesMissingLinesBeforeTheEvents(t *testing.T) {
	t.Parallel()
	report := session.ReadReport{
		Complete: true,
		Events:   []session.Event{{Kind: session.KindMessage, Line: 1, Position: 1, Role: session.RoleUser, Origin: session.EventOrigin{Kind: session.EventOriginUnknown}, Text: "hello"}},
		MissingLines: []session.MissingLines{
			{Lines: "9-", Message: "past the end; the transcript ends at line 3", Reason: session.MissingPastEnd},
			{Lines: "2", Message: "only events of other roles;\x1b add --role tool", Reason: session.MissingNeedsRole},
		},
		Partial:     true,
		Session:     session.Session{Harness: session.HarnessPi, Path: "/pi/a.jsonl"},
		TotalEvents: 1,
	}
	var text, encoded bytes.Buffer

	if err := WriteSessionRead(&text, report); err != nil {
		t.Fatal(err)
	}
	if err := WriteSessionReadJSON(&encoded, report); err != nil {
		t.Fatal(err)
	}

	const want = "\n/pi/a.jsonl\nShowing 1 of 1 event.\nPARTIAL: 2 --line values selected no event:\n" +
		"  --line 9-: past-end: past the end; the transcript ends at line 3\n" +
		"  --line 2: needs-role: only events of other roles; add --role tool\n" +
		"\n:1  user  -  origin=unknown\n    hello\n"
	if !strings.HasSuffix(text.String(), want) {
		t.Errorf("text =\n%s\nwant it to end\n%s", text.String(), want)
	}
	const missing = `"missing_lines":[{"lines":"9-","message":"past the end; the transcript ends at line 3","reason":"past-end"},{"lines":"2",`
	if !strings.Contains(encoded.String(), missing) || !strings.Contains(encoded.String(), `"partial":true`) {
		t.Errorf("JSON = %s, want partial with %s", encoded.String(), missing)
	}
}

func TestSearchTextPrintsAHitsTextUnderItsLine(t *testing.T) {
	t.Parallel()
	report := session.SearchReport{Sessions: []session.Match{{
		Session: session.Session{Harness: session.HarnessClaude, Path: "/claude/a.jsonl"},
		Hits: []session.Hit{
			{Excerpt: "first line second…", Kind: session.KindMessage, Line: 4, Role: session.RoleUser, Text: "first line\nsecond\x1b[31m", TextBytes: 90, TextCut: true},
			{Excerpt: "no text read", Kind: session.KindMessage, Line: 9, Role: session.RoleAssistant},
		},
	}}}
	var output bytes.Buffer

	if err := WriteSessionSearch(&output, report, false); err != nil {
		t.Fatal(err)
	}

	want := "first line second…\n    first line\n    second [31m\n    (text cut: 22 of 90 bytes shown)\n  :9 "
	if !strings.Contains(output.String(), want) {
		t.Errorf("output lacks the first hit's text between the two hit lines:\n%s", output.String())
	}
	if !strings.HasSuffix(output.String(), "no text read\n") {
		t.Errorf("output prints text for a hit that carries none:\n%s", output.String())
	}
}

func TestSearchTextSummarizesThePageFirst(t *testing.T) {
	t.Parallel()
	cursor := "CURSOR"
	report := session.SearchReport{
		HasMore:           true,
		MatchedHits:       9,
		MatchedSessions:   4,
		NextCursor:        &cursor,
		RemainingSessions: 3,
		SearchedSessions:  12,
		Sessions: []session.Match{{
			Session:     session.Session{Harness: session.HarnessClaude, Path: "/claude/a.jsonl"},
			Hits:        []session.Hit{{Excerpt: "first", Line: 1}},
			MatchedHits: 4,
			OmittedHits: 3,
		}},
		Sources: []session.Source{
			{Harness: session.HarnessClaude, MatchedSessions: 3, Path: "/claude", Status: session.SourceSearched},
			{Harness: session.HarnessClaudeCowork, Status: session.SourceDisabled},
			{Harness: session.HarnessCodex, Path: "/codex/archived", Status: session.SourceMissing},
			{Harness: session.HarnessCodex, MatchedSessions: 1, Path: "/codex/sessions", Status: session.SourceSearched},
		},
	}
	var output bytes.Buffer

	if err := WriteSessionSearch(&output, report, false); err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(output.String(), "\n")
	wantFirst := []string{
		"Matched 4 of 12 searched sessions and 9 hits; showing 1 session and 1 hit.",
		"Sources: claude 3, codex 1, claude-cowork disabled, codex missing /codex/archived.",
		"3 more sessions; next page: --cursor CURSOR",
		"",
	}
	if len(lines) < len(wantFirst) || !reflect.DeepEqual(lines[:len(wantFirst)], wantFirst) {
		t.Fatalf("output begins %q, want %q", lines, wantFirst)
	}
	if !strings.Contains(output.String(), "  3 more hits in this session\n") {
		t.Errorf("output lacks the omitted-hit line:\n%s", output.String())
	}
}

func requestedIDs() []session.RequestedID {
	return []session.RequestedID{
		{ID: "loud", Status: session.IDMatched, Transcripts: []session.RequestedTranscript{{Harness: session.HarnessClaude, Path: "/claude/loud.jsonl", Status: session.IDMatched}}},
		{ID: "gone\x1b[31m", Status: session.IDNotFound, Transcripts: []session.RequestedTranscript{}},
		{ID: "missed", Reason: session.ReasonIncompleteScan, Status: session.IDUnknown, Transcripts: []session.RequestedTranscript{}},
		{ID: "old", Reason: session.ReasonSinceSkippedTranscripts, Status: session.IDUnknown, Transcripts: []session.RequestedTranscript{}},
		{ID: "shared", Status: session.IDNoMatchingEvents, Transcripts: []session.RequestedTranscript{
			{Harness: session.HarnessClaude, Path: "/claude/a.jsonl", Reason: session.ReasonSubagent, Status: session.IDExcluded},
			{Harness: session.HarnessClaude, Path: "/claude/b\r.jsonl", Status: session.IDNoMatchingEvents},
		}},
		{ID: "left", Status: session.IDExcluded, Transcripts: []session.RequestedTranscript{
			{Harness: session.HarnessClaudeCowork, Path: "/cowork/a", Reason: session.ReasonArchiveState, Status: session.IDExcluded},
			{Harness: session.HarnessClaudeCowork, Path: "/cowork/b", Reason: session.ReasonNoConversation, Status: session.IDExcluded},
		}},
		{ID: "locked", Status: session.IDUnreadable, Transcripts: []session.RequestedTranscript{{Harness: session.HarnessPi, Path: "/pi/locked.jsonl", Status: session.IDUnreadable}}},
	}
}

func requestedIDLines(matched, noEvents string) string {
	return strings.Join([]string{
		`ID "loud": matched: /claude/loud.jsonl ` + matched + ".",
		`ID "gone\x1b[31m": not-found: no transcript under the searched roots carries this ID.`,
		`ID "missed": unknown: not seen, but may exist because the scan is incomplete.`,
		`ID "old": unknown: not seen, but may exist in a transcript --since skipped by modification time (omit --since to check those).`,
		`ID "shared": no-matching-events: /claude/a.jsonl is a subagent session (pass --subagents to include it); /claude/b .jsonl was searched and ` + noEvents + ".",
		`ID "left": excluded: /cowork/a was left out by --archive-state; /cowork/b has no saved conversation event.`,
		`ID "locked": unreadable: /pi/locked.jsonl carries this ID but was not read in full.`,
		"",
	}, "\n")
}

func TestListTextAccountsForRequestedIDsAfterTheTable(t *testing.T) {
	t.Parallel()
	report := session.ListReport{MatchedSessions: 1, RequestedIDs: requestedIDs(), SearchedSessions: 3, Sessions: []session.Session{{Harness: session.HarnessClaude, ID: "loud", Path: "/claude/loud.jsonl"}}}
	var output bytes.Buffer

	if err := WriteSessionList(&output, report, false); err != nil {
		t.Fatal(err)
	}

	want := "  -\n\n" + requestedIDLines("passed every filter", "has no event in the period") + "Matched 1 of 3 searched sessions.\n"
	if !strings.HasSuffix(output.String(), want) {
		t.Errorf("output =\n%s\nwant it to end\n%s", output.String(), want)
	}
}

func TestEmptyListTextReportsWhatItCovered(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer

	if err := WriteSessionList(&output, session.ListReport{Complete: true}, false); err != nil {
		t.Fatal(err)
	}

	if want := " HARNESS  ID  STARTED  ARCHIVE STATE  ORIGIN  PROJECTS  TITLE\n\nMatched 0 of 0 searched sessions.\n"; output.String() != want {
		t.Errorf("output = %q, want %q", output.String(), want)
	}
}

func TestSearchTextAccountsForRequestedIDsAfterTheSummary(t *testing.T) {
	t.Parallel()
	report := session.SearchReport{RequestedIDs: requestedIDs(), SearchedSessions: 1}
	var output bytes.Buffer

	if err := WriteSessionSearch(&output, report, false); err != nil {
		t.Fatal(err)
	}

	want := "Matched 0 of 1 searched session and 0 hits; showing 0 sessions and 0 hits.\nSources: none.\n" + requestedIDLines("has a matching event", "has no matching event")
	if output.String() != want {
		t.Errorf("output =\n%s\nwant\n%s", output.String(), want)
	}
}

func TestJSONReportsRequestedIDs(t *testing.T) {
	t.Parallel()
	ids := []session.RequestedID{
		{ID: "gone", Status: session.IDNotFound, Transcripts: []session.RequestedTranscript{}},
		{ID: "old", Reason: session.ReasonSinceSkippedTranscripts, Status: session.IDUnknown, Transcripts: []session.RequestedTranscript{}},
		{ID: "child", Status: session.IDExcluded, Transcripts: []session.RequestedTranscript{{Harness: session.HarnessPi, Path: "/pi/child.jsonl", Reason: session.ReasonSubagent, Status: session.IDExcluded}}},
		{ID: "quiet", Status: session.IDNoMatchingEvents, Transcripts: []session.RequestedTranscript{{Harness: session.HarnessPi, Path: "/pi/quiet.jsonl", Status: session.IDNoMatchingEvents}}},
	}
	const want = `"requested_ids":[{"id":"gone","status":"not-found","transcripts":[]},` +
		`{"id":"old","reason":"since-skipped-transcripts","status":"unknown","transcripts":[]},` +
		`{"id":"child","status":"excluded","transcripts":[{"harness":"pi","path":"/pi/child.jsonl","reason":"subagent","status":"excluded"}]},` +
		`{"id":"quiet","status":"no-matching-events","transcripts":[{"harness":"pi","path":"/pi/quiet.jsonl","status":"no-matching-events"}]}],` +
		`"searched_sessions":1,`
	var list, search bytes.Buffer

	if err := WriteSessionListJSON(&list, session.ListReport{RequestedIDs: ids, SearchedSessions: 1}); err != nil {
		t.Fatal(err)
	}
	if err := WriteSessionSearchJSON(&search, session.SearchReport{RequestedIDs: ids, SearchedSessions: 1}); err != nil {
		t.Fatal(err)
	}

	for name, output := range map[string]string{"list": list.String(), "search": search.String()} {
		if !strings.Contains(output, want) {
			t.Errorf("%s JSON = %s, want it to contain %s", name, output, want)
		}
	}
}

func TestWriteSessionListRendersPlaceholdersAndTimes(t *testing.T) {
	t.Parallel()
	report := session.ListReport{
		Complete: true,
		Sessions: []session.Session{
			{
				Harness:   session.HarnessClaude,
				ID:        "abc",
				Path:      "/roots/claude/p/abc.jsonl",
				Projects:  []string{"/Users/u/proj"},
				StartedAt: time.Date(2026, 8, 20, 10, 0, 0, 0, time.Local),
				Title:     "Debug permissions",
			},
			{
				Harness:    session.HarnessCodex,
				ID:         "header-def",
				ModifiedAt: time.Date(2026, 8, 25, 9, 30, 0, 0, time.Local),
				Path:       "/roots/codex/rollout-def.jsonl",
			},
		},
	}
	var output bytes.Buffer

	if err := WriteSessionList(&output, report, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"HARNESS", "2026-08-20 10:00", "Debug permissions", "2026-08-25 09:30"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("output missing %q:\n%s", want, output.String())
		}
	}
	codexRow := ""
	for _, line := range strings.Split(output.String(), "\n") {
		if strings.Contains(line, "codex") {
			codexRow = line
		}
	}
	if !strings.Contains(codexRow, "-") {
		t.Errorf("codex row = %q, want dash placeholders for absent metadata", codexRow)
	}
	if fields := strings.Fields(codexRow); len(fields) < 2 || fields[1] != "header-def" {
		t.Errorf("codex row = %q, want the session ID from its header", codexRow)
	}
}

func TestListTextShowsPathsOnlyForSharedIDs(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 8, 20, 10, 0, 0, 0, time.Local)
	unknown := session.Origin{Kind: session.OriginUnknown}
	shared := session.Session{Harness: session.HarnessPi, ID: "twin", Origin: unknown, Path: "/pi/twin.jsonl", StartedAt: at, Title: "One"}
	alone := session.Session{Harness: session.HarnessPi, ID: "solo", Origin: unknown, Path: "/pi/solo.jsonl", StartedAt: at, Title: "Two"}
	const count = "\nMatched 0 of 0 searched sessions.\n"
	for _, test := range []struct {
		name     string
		sessions []session.Session
		want     string
	}{
		{name: "a listed session shares its ID", sessions: []session.Session{shared, alone}, want: "" +
			" HARNESS  ID    STARTED           ARCHIVE STATE  ORIGIN   PROJECTS  TITLE  PATH\n" +
			" pi       twin  2026-08-20 10:00  active         unknown  -         One    /pi/twin.jsonl\n" +
			" pi       solo  2026-08-20 10:00  active         unknown  -         Two    -\n" + count},
		{name: "only an unlisted session shares its ID", sessions: []session.Session{alone}, want: "" +
			" HARNESS  ID    STARTED           ARCHIVE STATE  ORIGIN   PROJECTS  TITLE\n" +
			" pi       solo  2026-08-20 10:00  active         unknown  -         Two\n" + count},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var output bytes.Buffer

			if err := WriteSessionList(&output, session.ListReport{Sessions: test.sessions, SharedIDs: session.SharedIDs{"twin": {}}}, false); err != nil {
				t.Fatal(err)
			}

			if output.String() != test.want {
				t.Errorf("output =\n%s\nwant\n%s", output.String(), test.want)
			}
		})
	}
}

func TestTablePadsOnlyBetweenColumns(t *testing.T) {
	t.Parallel()
	headers := []string{"NAME", "PATH"}
	rows := [][]string{{"東京駅", "/a  b  "}, {"x", "/longer/path"}}
	for _, test := range []struct {
		color  bool
		header string
	}{
		{false, " NAME    PATH\n"},
		{true, " \x1b[1;38;5;63mNAME\x1b[m    \x1b[1;38;5;63mPATH\x1b[m\n"},
	} {
		var output bytes.Buffer
		if err := writeTable(&output, headers, rows, test.color); err != nil {
			t.Fatal(err)
		}
		want := test.header + " 東京駅  /a  b  \n x       /longer/path\n"
		if got := output.String(); got != want {
			t.Errorf("color=%t: table = %q, want %q", test.color, got, want)
		}
	}
}

func TestJSONWritersEmitCompactDocumentsOffTerminal(t *testing.T) {
	t.Parallel()
	sessionDiagnostics := []session.Diagnostic{{Code: "walk", Message: "permission denied"}}
	for _, test := range []struct {
		name  string
		want  string
		write func(*bytes.Buffer) error
	}{
		{name: "sessions list", want: `{"complete":false,"matched_sessions":0,"omitted_sessions":0,"period":{"since":null,"until":null},"requested_ids":[],"searched_sessions":0,"sessions":[]}`, write: func(output *bytes.Buffer) error {
			return WriteSessionListJSON(output, session.ListReport{Diagnostics: sessionDiagnostics})
		}},
		{name: "sessions search", want: `{"complete":false,"has_more":false,"matched_hits":0,"matched_sessions":0,"next_cursor":null,"period":{"since":null,"until":null},"remaining_sessions":0,"requested_ids":[],"searched_sessions":0,"sessions":[],"sources":[]}`, write: func(output *bytes.Buffer) error {
			return WriteSessionSearchJSON(output, session.SearchReport{Diagnostics: sessionDiagnostics})
		}},
		{name: "sessions read", want: `{"complete":false,"events":[],"missing_lines":[],"next_line":null,"omitted_events":0,"partial":false,"session":{"archived":false,"harness":"pi","id":"abc","modified_at":"0001-01-01T00:00:00Z","origin":{"kind":""},"path":"/t.jsonl","projects":null,"subagent":false,"title":"  雪  <x>&\t\"a\"\n "},"total_events":0}`, write: func(output *bytes.Buffer) error {
			return WriteSessionReadJSON(output, session.ReadReport{Diagnostics: sessionDiagnostics, Session: session.Session{Harness: session.HarnessPi, ID: "abc", Path: "/t.jsonl", Title: "  雪  <x>&\t\"a\"\n "}})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var output bytes.Buffer

			if err := test.write(&output); err != nil {
				t.Fatal(err)
			}

			if got, want := output.String(), test.want+"\n"; got != want {
				t.Errorf("JSON = %q, want %q", got, want)
			}
		})
	}
}

func TestSearchJSONPreservesRawTextAndEvidenceOrder(t *testing.T) {
	t.Parallel()
	report := session.SearchReport{Sessions: []session.Match{{
		Session: session.Session{Origin: session.Origin{Evidence: map[string]string{"z": "last", "a": "first"}}},
		Hits: []session.Hit{{
			Kind:      session.KindRaw,
			Text:      "<&>\xff\x00\n\"\u2028\u2029",
			Timestamp: time.Time{}.In(time.FixedZone("", 24*60*60)),
		}},
	}}}
	var output bytes.Buffer
	if err := WriteSessionSearchJSON(&output, report); err != nil {
		t.Fatal(err)
	}
	const document = `{"complete":false,"has_more":false,"matched_hits":0,"matched_sessions":0,"next_cursor":null,` +
		`"period":{"since":null,"until":null},"remaining_sessions":0,"requested_ids":[],"searched_sessions":0,"sessions":[` +
		`{"archived":false,"harness":"","id":"","modified_at":"0001-01-01T00:00:00Z",` +
		`"origin":{"evidence":{"a":"first","z":"last"},"kind":""},"path":"","projects":null,"subagent":false,` +
		`"hits":[{"excerpt":"","kind":"raw","line":0,"origin":{"kind":""},"role":"","text":"<&>�\u0000\n\"\u2028\u2029"}],` +
		`"matched_hits":0,"omitted_hits":0}],"sources":[]}`
	if got, want := output.String(), document+"\n"; got != want {
		t.Errorf("JSON = %q, want %q", got, want)
	}
}

func TestSearchJSONRejectsInvalidTimesBeforeWriting(t *testing.T) {
	t.Parallel()
	year := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	zone := time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("", 24*60*60))
	const yearError = "json: error calling MarshalJSON for type *time.Time: year outside of range [0,9999]"
	const zoneError = "json: error calling MarshalJSON for type *time.Time: timezone hour outside of range [0,23]"
	for _, test := range []struct {
		name   string
		period session.Period
		last   session.Match
		want   string
	}{
		{name: "since", period: session.Period{Since: &year}, want: yearError},
		{name: "until", period: session.Period{Until: &zone}, want: zoneError},
		{name: "modified", last: session.Match{Session: session.Session{ModifiedAt: year}}, want: yearError},
		{name: "started", last: session.Match{Session: session.Session{StartedAt: zone}}, want: zoneError},
		{name: "hit", last: session.Match{Hits: []session.Hit{{}, {Timestamp: year}}}, want: yearError},
		{name: "first invalid hit", last: session.Match{Hits: []session.Hit{{Timestamp: zone}, {Timestamp: year}}}, want: zoneError},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := session.SearchReport{Period: test.period, Sessions: []session.Match{
				{Hits: []session.Hit{{Text: strings.Repeat("x", 128<<10)}}},
				test.last,
			}}
			var output bytes.Buffer
			err := WriteSessionSearchJSON(&output, report)
			if err == nil || err.Error() != test.want || output.Len() != 0 {
				t.Fatalf("wrote %d bytes, error = %v, want no output and %q", output.Len(), err, test.want)
			}
		})
	}
}

type searchJSONSink struct {
	writes int
	failAt int
}

func (w *searchJSONSink) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		return len(p) / 2, io.ErrClosedPipe
	}
	return len(p), nil
}

func TestSearchJSONStreamsLargeSessionsAndStopsOnWriteError(t *testing.T) {
	t.Parallel()
	hits := make([]session.Hit, 256)
	for i := range hits {
		hits[i] = session.Hit{Line: i + 1, Text: strings.Repeat("a", i), Timestamp: time.Unix(int64(i), 0).UTC()}
	}
	report := session.SearchReport{Sessions: []session.Match{{Hits: hits}}}
	var output searchJSONSink
	if err := WriteSessionSearchJSON(&output, report); err != nil {
		t.Fatal(err)
	}
	if output.writes < 2 {
		t.Fatal("large session was buffered in full")
	}
	for i := 1; i <= output.writes; i++ {
		sink := searchJSONSink{failAt: i}
		err := WriteSessionSearchJSON(&sink, report)
		if !errors.Is(err, io.ErrClosedPipe) || err.Error() != io.ErrClosedPipe.Error() || sink.writes != i {
			t.Errorf("failure on write %d: got %d writes and %v, want the original output error", i, sink.writes, err)
		}
	}
}

func TestWriteSessionDiagnosticsNamesHarness(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer

	err := WriteSessionDiagnostics(&output, []session.Diagnostic{{
		Code:    "root-missing",
		Harness: session.HarnessPi,
		Message: "session root does not exist; harness skipped",
		Path:    "/roots/pi",
	}})

	if err != nil {
		t.Fatal(err)
	}
	if got := output.String(); got != "/roots/pi [pi]: root-missing: session root does not exist; harness skipped\n" {
		t.Fatalf("output = %q", got)
	}
}
