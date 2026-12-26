package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func eventTexts(events []Event) []string {
	texts := make([]string, 0, len(events))
	for _, e := range events {
		texts = append(texts, e.Text)
	}
	return texts
}

func eventPositions(events []Event) []int {
	positions := make([]int, 0, len(events))
	for _, e := range events {
		positions = append(positions, e.Position)
	}
	return positions
}

func TestReadReturnsCompleteTextOfEveryEvent(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "-proj", "session.jsonl")
	reply := "Retry temporary failures up to three times. " + strings.Repeat("Back off between attempts. ", 12) + "Do not retry authentication failures."
	command := `cat <<'EOF' > notes.md\n` + strings.Repeat(`a line of notes\n`, 20) + `EOF\ngh pr edit 7 --body-file notes.md`
	writeTranscript(t, path, time.Now(),
		`{"type":"user","timestamp":"2026-08-20T10:00:00Z","message":{"content":"Which failures should we retry?"}}`,
		`{"type":"assistant","timestamp":"2026-08-20T10:00:05Z","message":{"content":[{"type":"text","text":"`+reply+`"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"`+command+`"}}]}}`,
		`{"type":"user","timestamp":"2026-08-20T10:00:09Z","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"first line\nsecond line"}],"is_error":true}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_2","content":[{"type":"image","source":{}}]}]}}`,
	)

	report, err := Read(context.Background(), Roots{Claude: root}, ReadQuery{ID: "session", Lines: []LineRange{{1, 4}}})

	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	want := []Event{
		{Kind: KindMessage, Line: 1, Position: 1, Role: RoleUser, Text: "Which failures should we retry?"},
		{Kind: KindMessage, Line: 2, Position: 2, Role: RoleAssistant, Text: reply},
		{Kind: KindToolCall, Line: 2, Position: 3, Role: RoleTool, Text: `{"command":"` + command + `"}`, CallID: "toolu_1", Tool: "Bash"},
		{Kind: KindToolResult, Line: 3, Position: 4, Role: RoleTool, Text: "first line\nsecond line", CallID: "toolu_1", Tool: "Bash", Error: true},
		{Kind: KindToolResult, Line: 4, Position: 5, Role: RoleTool, Text: "", CallID: "toolu_2", OmittedContent: []string{"image"}},
	}
	if len(report.Events) != len(want) || report.TotalEvents != len(want) {
		t.Fatalf("Read() = %d events of %d, want %d of %d", len(report.Events), report.TotalEvents, len(want), len(want))
	}
	for index, got := range report.Events {
		expected := want[index]
		if got.Kind != expected.Kind || got.Line != expected.Line || got.Position != expected.Position || got.Role != expected.Role ||
			got.Text != expected.Text || got.CallID != expected.CallID || got.Tool != expected.Tool || got.Error != expected.Error ||
			!slices.Equal(got.OmittedContent, expected.OmittedContent) || got.TextCut {
			t.Errorf("event %d = %+v, want %+v", index, got, expected)
		}
	}
	if started := report.Events[0].Timestamp; !started.Equal(time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)) || !report.Events[4].Timestamp.IsZero() {
		t.Errorf("timestamps = %v and %v, want the recorded time and none", started, report.Events[4].Timestamp)
	}
	if report.Events[0].Origin.Kind != EventOriginUnknown || report.Events[2].Origin.Kind != EventOriginAgent || report.Events[3].Origin.Kind != EventOriginTool {
		t.Errorf("origins = %+v", report.Events)
	}
}

func TestReadKeepsClaudeToolEventsAcrossBufferRefills(t *testing.T) {
	root := t.TempDir()
	first := strings.Repeat("a", 80*1024)
	second := strings.Repeat("b", 80*1024)
	writeTranscript(t, filepath.Join(root, "session.jsonl"), time.Now(),
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call","name":"Read","input":{"path":"one"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call","content":[{"type":"image"},{"text":"`+first+`"}]}]}}`,
		`{"type":"user","message":{"content":"`+second+`"}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call","content":"done"}]}}`,
	)

	report, err := Read(t.Context(), Roots{Claude: root}, ReadQuery{ID: "session", Lines: []LineRange{{1, 4}}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(eventTexts(report.Events), []string{`{"path":"one"}`, first, second, "done"}) {
		t.Fatal("decoded tool input or message text changed after reading later lines")
	}
	if got := report.Events[1].OmittedContent; !slices.Equal(got, []string{"image"}) {
		t.Errorf("omitted content = %q, want image", got)
	}
	if result := report.Events[3]; result.CallID != "call" || result.Tool != "Read" {
		t.Errorf("last result = %+v, want the call from the first line", result)
	}
}

func TestReadClaudeMalformedContent(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "session.jsonl"), time.Now(),
		`{"type":"user","timestamp":42,"message":{"content":"bad envelope"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Bash"},{"type":"text","text":false}]}}`,
		`{"type":"user","message":{"content":[{"type":"text","text":"discard this too"},42]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":[{"text":"partial"},{"text":{"nested":[]}}],"is_error":true,"tool_use_id":"a"},{"type":"text","text":"after"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"image"},{"text":null,"type":"image"},{"text":"one"},{"type":"file","text":""},{"type":"audio"},{"text":"two"}]}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":[{"text":42},]}]}}`,
	)

	report, err := Read(t.Context(), Roots{Claude: root}, ReadQuery{ID: "session", Lines: []LineRange{{1, 6}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Diagnostics) != 1 || report.Diagnostics[0].Message != "skipped 2 unparseable lines" {
		t.Fatalf("diagnostics = %+v, want only the bad envelope and invalid JSON", report.Diagnostics)
	}
	if got := eventTexts(report.Events); !slices.Equal(got, []string{"", "after", "one\ntwo"}) {
		t.Fatalf("texts = %q", got)
	}
	if result := report.Events[0]; result.Kind != KindToolResult || !result.Error || result.CallID != "a" || result.Tool != "" {
		t.Errorf("result = %+v, want failed result without a call from the discarded message", result)
	}
	if got := report.Events[2].OmittedContent; !slices.Equal(got, []string{"image", "audio"}) {
		t.Errorf("omitted content = %q", got)
	}
}

func TestReadClaudeRepeatedFields(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "session.jsonl"), time.Now(),
		`{"type":"user","message":{"content":"discarded"},"message":{}}`,
		`{"type":"user","message":{"content":[{"type":"text","text":"first"}],"content":[{"text":"no type"}]}}`,
		`{"message":{"content":[{"type":"text","text":"first"}],"CONTENT":[{"text":"merged"}]},"type":"assistant"}`,
		`{"type":"assistant","message":{"content":42,"content":[{"type":"text","text":"invalid array"}]}}`,
		`{"type":"user","message":{"content":42,"content":[{"type":"tool_result","content":"discarded","content":[{"text":"last"}]}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"stale"}]},"message":{"content":[{"type":"text"}],"content":[{"type":"text"},{"type":"text","text":"latest"}]}}`,
	)

	report, err := Read(t.Context(), Roots{Claude: root}, ReadQuery{ID: "session", Lines: []LineRange{{1, 6}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Diagnostics) != 0 || !slices.Equal(eventTexts(report.Events), []string{"merged", "last", "latest"}) {
		t.Fatalf("events = %+v, diagnostics = %+v", report.Events, report.Diagnostics)
	}
}

func TestReadClaudeInjectedText(t *testing.T) {
	const (
		skill  = `{"type":"text","text":"demo skill body"}`
		typed  = `{"type":"text","text":"tidy the parser /demo-skill"}`
		mixed  = `[` + typed + `,` + skill + `]`
		prompt = "tidy the parser /demo-skill"
	)
	for _, test := range []struct {
		content string
		fields  string
		name    string
		want    []string
	}{
		{name: "command prompt", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":2}`, content: mixed, want: []string{prompt}},
		{name: "image between text", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":2}`, content: `[` + typed + `,{"type":"image","source":{}},` + skill + `]`, want: []string{prompt}},
		{name: "two user blocks", fields: `"isMeta":true,"commandTextBlocks":{"own":2,"all":3}`, content: `[` + typed + `,{"type":"text","text":"keep the tests"},` + skill + `]`, want: []string{prompt, "keep the tests"}},
		{name: "empty user block", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":2}`, content: `[{"type":"text","text":""},` + skill + `]`},
		{name: "tool result beside text", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":2}`, content: `[{"type":"tool_result","tool_use_id":"call","content":"tool output"},` + typed + `,` + skill + `]`, want: []string{"tool output", prompt}},
		{name: "no user blocks", fields: `"isMeta":true,"commandTextBlocks":{"own":0,"all":2}`, content: mixed},
		{name: "no marker", fields: `"isMeta":true`, content: mixed},
		{name: "null marker", fields: `"isMeta":true,"commandTextBlocks":null`, content: mixed},
		{name: "array marker", fields: `"isMeta":true,"commandTextBlocks":[1,2]`, content: mixed},
		{name: "number marker", fields: `"isMeta":true,"commandTextBlocks":1`, content: mixed},
		{name: "all above text blocks", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":3}`, content: mixed},
		{name: "all counts the image", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":3}`, content: `[` + typed + `,{"type":"image","source":{}},` + skill + `]`},
		{name: "all below text blocks", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":1}`, content: mixed},
		{name: "own above all", fields: `"isMeta":true,"commandTextBlocks":{"own":3,"all":2}`, content: mixed},
		{name: "negative own", fields: `"isMeta":true,"commandTextBlocks":{"own":-1,"all":2}`, content: mixed},
		{name: "fractional own", fields: `"isMeta":true,"commandTextBlocks":{"own":1.5,"all":2}`, content: mixed},
		{name: "fractional all", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":2.5}`, content: mixed},
		{name: "string own", fields: `"isMeta":true,"commandTextBlocks":{"own":"1","all":2}`, content: mixed},
		{name: "string all", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":"2"}`, content: mixed},
		{name: "missing own", fields: `"isMeta":true,"commandTextBlocks":{"all":2}`, content: mixed},
		{name: "missing all", fields: `"isMeta":true,"commandTextBlocks":{"own":1}`, content: mixed},
		{name: "string content", fields: `"isMeta":true,"commandTextBlocks":{"own":1,"all":1}`, content: `"tidy the parser /demo-skill"`},
		{name: "marker without isMeta", fields: `"commandTextBlocks":{"own":1,"all":2}`, content: mixed, want: []string{prompt, "demo skill body"}},
		{name: "compact summary", fields: `"isCompactSummary":true`, content: `"summary of earlier work"`},
		{name: "compact summary blocks", fields: `"isCompactSummary":true`, content: mixed},
		{name: "false compact summary", fields: `"isCompactSummary":false`, content: `"ordinary prompt"`, want: []string{"ordinary prompt"}},
		{name: "string compact summary", fields: `"isCompactSummary":"true"`, content: `"ordinary prompt"`, want: []string{"ordinary prompt"}},
		{name: "summary wording without the flag", fields: `"isMeta":false`, content: `"This session is being continued from a previous conversation"`, want: []string{"This session is being continued from a previous conversation"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			writeTranscript(t, filepath.Join(root, "session.jsonl"), time.Now(),
				`{"type":"user","timestamp":"2026-11-20T10:00:00Z","origin":{"kind":"human"},`+test.fields+`,"message":{"role":"user","content":`+test.content+`}}`,
				`{"type":"assistant","message":{"content":[{"type":"text","text":"reply"}]}}`,
			)

			report, err := Read(t.Context(), Roots{Claude: root}, ReadQuery{ID: "session", Lines: []LineRange{{1, 2}}})
			if err != nil {
				t.Fatal(err)
			}
			if got := eventTexts(report.Events); len(report.Diagnostics) != 0 || !slices.Equal(got, append(test.want, "reply")) {
				t.Fatalf("texts = %q, diagnostics = %+v, want %q before the reply", got, report.Diagnostics, test.want)
			}
			for _, e := range report.Events[:len(test.want)] {
				if e.Text == "tool output" {
					if e.Kind != KindToolResult || e.Role != RoleTool || e.CallID != "call" {
						t.Errorf("event = %+v, want the tool result", e)
					}
					continue
				}
				if e.Kind != KindMessage || e.Role != RoleUser || e.Line != 1 || e.Origin.Kind != EventOriginHuman || !e.Timestamp.Equal(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)) {
					t.Errorf("event = %+v, want a user message with the record's line, origin, and time", e)
				}
			}
		})
	}
}

func TestReadSelectsLinesWithEventContext(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "-proj", "session.jsonl")
	writeTranscript(t, path, time.Now(),
		`{"type":"user","message":{"content":"one"}}`,
		`{"type":"mode","mode":"normal"}`,
		`{"type":"user","message":{"content":"two"}}`,
		`{"type":"user","message":{"content":"three"}}`,
		`this line is not json`,
		`{"type":"user","message":{"content":"four"}}`,
		`{"type":"user","message":{"content":"five"}}`,
		`{"type":"user","message":{"content":"six"}}`,
	)

	for _, test := range []struct {
		context   int
		lines     []LineRange
		name      string
		positions []int
		texts     []string
	}{
		{name: "context counts events across undecoded lines", lines: []LineRange{{4, 4}}, context: 1, texts: []string{"two", "three", "four"}, positions: []int{2, 3, 4}},
		{name: "range with gaps inside", lines: []LineRange{{2, 5}}, texts: []string{"two", "three"}, positions: []int{2, 3}},
		{name: "open range reads to the end", lines: []LineRange{{5, LastLine}}, context: 1, texts: []string{"three", "four", "five", "six"}, positions: []int{3, 4, 5, 6}},
		{name: "no lines read the whole session", texts: []string{"one", "two", "three", "four", "five", "six"}, positions: []int{1, 2, 3, 4, 5, 6}},
		{name: "separate lines keep their gap", lines: []LineRange{{8, 8}, {1, 1}}, texts: []string{"one", "six"}, positions: []int{1, 6}},
		{name: "overlapping context returns each event once", lines: []LineRange{{3, 4}, {7, 7}}, context: 1, texts: []string{"one", "two", "three", "four", "five", "six"}, positions: []int{1, 2, 3, 4, 5, 6}},
		{name: "context stops at the transcript ends", lines: []LineRange{{1, 1}}, context: 9, texts: []string{"one", "two", "three", "four", "five", "six"}, positions: []int{1, 2, 3, 4, 5, 6}},
	} {
		t.Run(test.name, func(t *testing.T) {
			report, err := Read(context.Background(), Roots{Claude: root}, ReadQuery{Context: test.context, ID: "session", Lines: test.lines})

			if err != nil {
				t.Fatalf("Read() error = %v", err)
			}
			if got := eventTexts(report.Events); !slices.Equal(got, test.texts) {
				t.Errorf("texts = %q, want %q", got, test.texts)
			}
			if report.OmittedEvents != 0 || report.NextLine != nil {
				t.Errorf("omitted = %d, next line = %v, want nothing left out without a cap", report.OmittedEvents, report.NextLine)
			}
			if got := eventPositions(report.Events); !slices.Equal(got, test.positions) {
				t.Errorf("positions = %v, want %v", got, test.positions)
			}
			if report.TotalEvents != 6 {
				t.Errorf("TotalEvents = %d, want 6", report.TotalEvents)
			}
			if len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != codeMalformedLines || report.Diagnostics[0].Path != path {
				t.Errorf("diagnostics = %+v, want one malformed-lines diagnostic", report.Diagnostics)
			}
		})
	}
}

func TestReadFailsWhenNoSelectedLineReturnsAnEvent(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "-proj", "session.jsonl")
	writeTranscript(t, path, time.Now(),
		`{"type":"user","message":{"content":"one"}}`,
		`{"type":"mode","mode":"normal"}`,
		`this line is not json`,
	)

	for _, test := range []struct {
		lines []LineRange
		name  string
		want  string
	}{
		{name: "undecoded line", lines: []LineRange{{2, 2}}, want: "on line 2 (not a decoded event; 'sessions search <pattern> --raw --subagents --id <id>' matches such lines)"},
		{name: "unparseable line", lines: []LineRange{{3, 3}}, want: "on line 3 (not a decoded event; 'sessions search <pattern> --raw --subagents --id <id>' matches such lines)"},
		{name: "undecoded lines up to the end", lines: []LineRange{{2, 9}}, want: "on line 2-9 (not a decoded event, and the transcript ends at line 3; 'sessions search <pattern> --raw --subagents --id <id>' matches such lines)"},
		{name: "past the end", lines: []LineRange{{4, 9}}, want: "on line 4-9 (past the end; the transcript ends at line 3)"},
		{name: "open range past the end", lines: []LineRange{{4, LastLine}}, want: "on line 4- (past the end; the transcript ends at line 3)"},
		{name: "open range over undecoded lines", lines: []LineRange{{2, LastLine}}, want: "on line 2- (not a decoded event, and the transcript ends at line 3; 'sessions search <pattern> --raw --subagents --id <id>' matches such lines)"},
		{name: "several values that all select nothing", lines: []LineRange{{2, 3}, {7, 7}}, want: "on line 2-3 (not a decoded event; 'sessions search <pattern> --raw --subagents --id <id>' matches such lines), 7 (past the end; the transcript ends at line 3)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			report, err := Read(context.Background(), Roots{Claude: root}, ReadQuery{Context: 2, ID: "session", Lines: test.lines})

			if err == nil || !strings.HasSuffix(err.Error(), test.want) {
				t.Fatalf("Read() error = %v, want ending %q", err, test.want)
			}
			if len(report.Events) != 0 || report.Partial {
				t.Errorf("events = %+v, partial = %t, want none beside a failure", report.Events, report.Partial)
			}
		})
	}
}

func TestReadResolvesOneSessionByID(t *testing.T) {
	roots := fixtureRoots(t)
	every := []LineRange{{1, 99}}

	claude, err := Read(context.Background(), roots, ReadQuery{ID: "11111111-aaaa-bbbb-cccc-222222222222", Lines: every})
	if err != nil {
		t.Fatalf("Read(claude) error = %v", err)
	}
	if !claude.Complete || claude.Session.Harness != HarnessClaude || claude.Session.Title != "Debug permissions" || len(claude.Events) != 5 {
		t.Errorf("Read(claude) = %+v, complete %t, with %d events; want the titled Claude session, complete, and 5 events", claude.Session, claude.Complete, len(claude.Events))
	}

	child, err := Read(context.Background(), roots, ReadQuery{ID: "agent-abc", Lines: every})
	if err != nil {
		t.Fatalf("Read(subagent transcript) error = %v", err)
	}
	if !child.Session.Subagent || !slices.Equal(eventTexts(child.Events), []string{"subagent prompt about GOMODCACHE"}) {
		t.Errorf("Read(subagent transcript) = %+v, %q", child.Session, eventTexts(child.Events))
	}

	rollout, err := Read(context.Background(), roots, ReadQuery{ID: "33333333-dddd-eeee-ffff-444444444444", Lines: []LineRange{{9, 9}}})
	if err != nil {
		t.Fatalf("Read(codex) error = %v", err)
	}
	if rollout.Session.Harness != HarnessCodex || !slices.Equal(eventTexts(rollout.Events), []string{"Wall time: 2 seconds\nOutput:\nFAIL"}) {
		t.Errorf("Read(codex) = %+v, %q", rollout.Session, eventTexts(rollout.Events))
	}
}

func TestReadRejectsIDsThatDoNotNameOneSession(t *testing.T) {
	roots := fixtureRoots(t)
	first := filepath.Join(roots.Claude, "-Users-u-proj", "11111111-aaaa-bbbb-cccc-222222222222.jsonl")
	second := filepath.Join(roots.Claude, "-Users-u-copy", "11111111-aaaa-bbbb-cccc-222222222222.jsonl")
	writeTranscript(t, second, time.Now(), `{"type":"user","message":{"content":"copied"}}`)

	absent, err := Read(context.Background(), roots, ReadQuery{ID: "11111111-aaaa", Lines: []LineRange{{1, 1}}})
	if err == nil || err.Error() != `no session has ID "11111111-aaaa"; 'sessions list --subagents --all' prints the IDs` || len(absent.Events) != 0 {
		t.Errorf("Read(ID prefix) = %d events, error %v; want a no-session failure", len(absent.Events), err)
	}

	shared, err := Read(context.Background(), roots, ReadQuery{ID: "11111111-aaaa-bbbb-cccc-222222222222", Lines: []LineRange{{1, 1}}})
	if err == nil || !strings.Contains(err.Error(), "names 2 transcripts, so read cannot choose one; pass --path with one of these: "+second+", "+first) || len(shared.Events) != 0 {
		t.Errorf("Read(shared ID) = %d events, error %v; want a failure naming both transcripts", len(shared.Events), err)
	}
}

func TestReadReturnsTheLinesThatExistBesideMissingOnes(t *testing.T) {
	base := t.TempDir()
	roots := Roots{ClaudeCowork: filepath.Join(base, "cowork"), CodexSessions: filepath.Join(base, "codex")}
	writeTranscript(t, filepath.Join(roots.ClaudeCowork, "scope", "group", "local_main", "audit.jsonl"), time.Now(),
		`{"type":"user","message":{"content":"one"}}`,
		`{"type":"user","message":{"content":"two"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"reply"}]}}`,
		`{"type":"user","parent_tool_use_id":"call","message":{"content":"child prompt"}}`,
		`{"type":"assistant","parent_tool_use_id":"call","message":{"content":[{"type":"text","text":"child reply"}]}}`,
		`{"type":"mode"}`,
		`{"type":"user","message":{"content":"three"}}`,
		`{"type":"mode"}`,
	)
	writeTranscript(t, filepath.Join(roots.CodexSessions, "items.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"items"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"exec-1","command":["true"],"status":"completed","aggregated_output":"ok"}}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","call_id":"script","name":"exec","input":"run"}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"thanks"}}`,
	)
	const raw = "'sessions search <pattern> --raw --subagents --id <id>' matches such lines"

	for _, test := range []struct {
		missing []MissingLines
		name    string
		query   ReadQuery
		texts   []string
		valid   []LineRange
	}{
		{
			name:  "Cowork reasons keep the order given",
			query: ReadQuery{Context: 1, ID: "local_main", Lines: []LineRange{{20, LastLine}, {7, 7}, {3, 3}, {6, 6}, {4, 5}, {1, 1}, {5, 5}, {8, 9}, {6, 6}}, Roles: []Role{RoleUser}},
			valid: []LineRange{{7, 7}, {1, 1}},
			texts: []string{"one", "two", "three"},
			missing: []MissingLines{
				{Lines: "20-", Reason: "past-end", Message: "past the end; the transcript ends at line 8"},
				{Lines: "3", Reason: "needs-role", Message: "only events of other roles; add --role assistant"},
				{Lines: "6", Reason: "not-decoded", Message: "not a decoded event; " + raw},
				{Lines: "4-5", Reason: "needs-subagents", Message: "child activity; add --subagents"},
				{Lines: "5", Reason: "needs-subagents-and-role", Message: "child activity of other roles; add --subagents and --role assistant"},
				{Lines: "8-9", Reason: "not-decoded-and-past-end", Message: "not a decoded event, and the transcript ends at line 8; " + raw},
				{Lines: "6", Reason: "not-decoded", Message: "not a decoded event; " + raw},
			},
		},
		{
			name:    "script's call",
			query:   ReadQuery{ID: "items", Lines: []LineRange{{2, 2}, {3, 4}}},
			valid:   []LineRange{{3, 4}},
			texts:   []string{"run", "thanks"},
			missing: []MissingLines{{Lines: "2", Reason: "needs-script-calls", Message: "a script's call; add --script-calls"}},
		},
		{
			name:    "script's call of another role",
			query:   ReadQuery{ID: "items", Lines: []LineRange{{2, 2}, {4, 4}}, Roles: []Role{RoleUser}},
			valid:   []LineRange{{4, 4}},
			texts:   []string{"thanks"},
			missing: []MissingLines{{Lines: "2", Reason: "needs-script-calls-and-role", Message: "a script's call of another role; add --script-calls and --role tool"}},
		},
		{
			name:    "capped",
			query:   ReadQuery{ID: "local_main", Lines: []LineRange{{1, 3}, {99, 99}}, MaxBytes: 1},
			valid:   []LineRange{{1, 3}},
			texts:   []string{"one"},
			missing: []MissingLines{{Lines: "99", Reason: "past-end", Message: "past the end; the transcript ends at line 8"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := readEvents(t, roots, test.query)
			alone := test.query
			alone.Lines = test.valid
			want := readEvents(t, roots, alone)

			if !slices.Equal(eventTexts(got.Events), test.texts) {
				t.Errorf("texts = %q, want %q", eventTexts(got.Events), test.texts)
			}
			if !got.Partial || !slices.Equal(got.MissingLines, test.missing) {
				t.Errorf("partial = %t, missing = %+v, want %+v", got.Partial, got.MissingLines, test.missing)
			}
			if want.Partial || len(want.MissingLines) != 0 {
				t.Errorf("valid lines alone: partial = %t, missing = %+v, want neither", want.Partial, want.MissingLines)
			}
			want.Partial, want.MissingLines = got.Partial, got.MissingLines
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Read() = %+v, want what the valid lines alone return: %+v", got, want)
			}
		})
	}
}

func TestReadPathSelectsAmongDiscoveredTranscripts(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "claude")
	first := filepath.Join(root, "a", "shared.jsonl")
	second := filepath.Join(root, "b", "shared.jsonl")
	only := filepath.Join(root, "a", "only.jsonl")
	outside := filepath.Join(base, "elsewhere", "shared.jsonl")
	for path, text := range map[string]string{first: "from a", second: "from b", only: "from only", outside: "from outside"} {
		writeTranscript(t, path, time.Now(), claudeUserLine(t, text))
	}
	alias := filepath.Join(base, "alias.jsonl")
	if err := os.Symlink(first, alias); err != nil {
		t.Fatal(err)
	}
	oneOf := " is not a discovered transcript with ID \"shared\"; pass one of these: " + first + ", " + second

	for _, test := range []struct {
		id, name, path, text, want string
	}{
		{name: "first of two", id: "shared", path: first, text: "from a"},
		{name: "second of two", id: "shared", path: second, text: "from b"},
		{name: "the only one", id: "only", path: only, text: "from only"},
		{name: "readable file outside the roots", id: "shared", path: outside, want: oneOf},
		{name: "file that does not exist", id: "shared", path: outside + ".gone", want: oneOf},
		{name: "symlink to a candidate", id: "shared", path: alias, want: oneOf},
		{name: "another spelling of a candidate", id: "shared", path: root + "/./a/shared.jsonl", want: oneOf},
		{name: "discovered transcript with another ID", id: "shared", path: only, want: oneOf},
		{name: "unique ID with another path", id: "only", path: first, want: ` is not a discovered transcript with ID "only"; pass one of these: ` + only},
		{name: "ID that names none", id: "absent", path: first, want: ` is not a discovered transcript with ID "absent"; no discovered transcript has that ID`},
	} {
		t.Run(test.name, func(t *testing.T) {
			report, err := Read(t.Context(), Roots{Claude: root}, ReadQuery{ID: test.id, Path: test.path})

			if test.want == "" {
				if err != nil || report.Session.Path != test.path || !slices.Equal(eventTexts(report.Events), []string{test.text}) {
					t.Errorf("Read() = %q from %q, error %v; want %q from %q", eventTexts(report.Events), report.Session.Path, err, test.text, test.path)
				}
				return
			}
			if err == nil || err.Error() != "--path "+strconv.Quote(test.path)+test.want || len(report.Events) != 0 || report.Session.Path != "" {
				t.Errorf("Read() = %+v, error %v; want no session and %q", report, err, test.want)
			}
		})
	}
}

func TestReadSaysWhatTheScanSawOfAnIDItCannotRead(t *testing.T) {
	root := t.TempDir()
	empty := filepath.Join(root, "empty.jsonl")
	broken := filepath.Join(root, "broken.jsonl.zst")
	writeTranscript(t, empty, time.Now(),
		`{"type":"session_meta","payload":{"id":"empty","originator":"codex_work_desktop"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"exec-1","command":["true"],"status":"completed","aggregated_output":"ok"}}}`)
	roots := Roots{CodexSessions: root}
	const incomplete = "; the scan was incomplete, so a transcript it missed may have the ID"
	check := func(name string, query ReadQuery, want string) {
		t.Helper()
		if report, err := Read(t.Context(), roots, query); err == nil || err.Error() != want || len(report.Events) != 0 {
			t.Errorf("%s: %d events, error %v; want %q", name, len(report.Events), err, want)
		}
	}

	const noConversation = "has no saved conversation event; --script-calls also reads the calls its scripts ran"
	check("no conversation", ReadQuery{ID: "empty"}, `ID "empty" names no session that can be read: `+empty+" ("+noConversation+")")
	check("no conversation at the path", ReadQuery{ID: "empty", Path: empty}, "transcript "+strconv.Quote(empty)+` carries ID "empty" but `+noConversation)
	if report, err := Read(t.Context(), roots, ReadQuery{ID: "empty", ScriptCalls: true}); err != nil || len(report.Events) == 0 {
		t.Errorf("Read(script calls) = %d events, error %v; want the calls the failure pointed at", len(report.Events), err)
	}

	writeFile(t, broken, time.Now(), append(compressTranscript(t, `{"type":"session_meta","payload":{"id":"broken"}}`), "damage"...))
	check("unreadable", ReadQuery{ID: "broken"}, `ID "broken" names no session that can be read: `+broken+" (could not be read)"+incomplete)
	check("unreadable at the path", ReadQuery{ID: "broken", Path: broken}, "transcript "+strconv.Quote(broken)+` carries ID "broken" but could not be read`)

	writeFile(t, broken, time.Now(), []byte("damage"))
	check("incomplete scan", ReadQuery{ID: "absent"}, `ID "absent" was not seen, but the scan was incomplete, so it may exist; the diagnostics name what could not be read`)
	check("incomplete scan with a path", ReadQuery{ID: "absent", Path: broken}, "the scan was incomplete, so it could not confirm that --path "+strconv.Quote(broken)+` has ID "absent"; the diagnostics name what could not be read`)
}

func TestReadIsIncompleteWhenATranscriptThatCouldCarryTheIDIsUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission failures require an unprivileged user")
	}
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "-proj", "session.jsonl"), time.Now(), `{"type":"user","message":{"content":"readable"}}`)
	unreadable := filepath.Join(root, "-copy", "session.jsonl")
	writeTranscript(t, unreadable, time.Now(), `{"type":"user","message":{"content":"unreadable"}}`)
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })

	report, err := Read(context.Background(), Roots{Claude: root}, ReadQuery{ID: "session", Lines: []LineRange{{1, 1}}})

	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if report.Complete || !slices.Equal(eventTexts(report.Events), []string{"readable"}) {
		t.Errorf("Read() complete = %t, texts = %q; want an incomplete report of the readable session", report.Complete, eventTexts(report.Events))
	}
	if len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != codeTranscriptRead || report.Diagnostics[0].Path != unreadable {
		t.Errorf("diagnostics = %+v, want one transcript-read diagnostic for the unreadable transcript", report.Diagnostics)
	}
}

func TestReadCountsButWithholdsCoworkChildActivity(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "scope", "group", "local_main", "audit.jsonl"), time.Now(),
		`{"type":"user","message":{"content":"primary prompt"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call","name":"Agent","input":{"prompt":"delegate"}}]}}`,
		`{"type":"user","parent_tool_use_id":"call","message":{"content":"child prompt"}}`,
		`{"type":"assistant","parent_tool_use_id":"call","message":{"content":[{"type":"text","text":"child reply"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call","content":"child returned"}]}}`,
	)
	roots := Roots{ClaudeCowork: root}

	primary, err := Read(context.Background(), roots, ReadQuery{ID: "local_main", Lines: []LineRange{{1, 5}}})
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if got := eventPositions(primary.Events); !slices.Equal(got, []int{1, 2, 5}) || primary.TotalEvents != 5 {
		t.Errorf("primary positions = %v of %d, want 1, 2, 5 of 5", got, primary.TotalEvents)
	}

	if _, err := Read(context.Background(), roots, ReadQuery{ID: "local_main", Lines: []LineRange{{3, 3}}}); err == nil || !strings.HasSuffix(err.Error(), "on line 3 (child activity; add --subagents)") {
		t.Errorf("Read(child line) error = %v, want a failure naming only --subagents", err)
	}

	children, err := Read(context.Background(), roots, ReadQuery{ID: "scope/group/local_main", IncludeSubagents: true, Lines: []LineRange{{3, 4}}})
	if err != nil {
		t.Fatalf("Read(subagents) error = %v", err)
	}
	if got := eventTexts(children.Events); !slices.Equal(got, []string{"child prompt", "child reply"}) || children.Events[0].ParentCallID != "call" {
		t.Errorf("child events = %q with parent %q, want both child events under call", got, children.Events[0].ParentCallID)
	}
}

func TestReadNamesToolResultContentWithoutText(t *testing.T) {
	base := t.TempDir()
	roots := Roots{Claude: filepath.Join(base, "claude"), CodexSessions: filepath.Join(base, "codex"), Pi: filepath.Join(base, "pi")}
	writeTranscript(t, filepath.Join(roots.Claude, "-proj", "session.jsonl"), time.Now(),
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":[{"type":"tool_reference","tool_name":"x"},{"type":"text","text":"caption"},{"type":"image"},{"type":"tool_reference","tool_name":"y"}]}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":[{"type":"text","text":""}]}]}}`,
	)
	writeTranscript(t, filepath.Join(roots.CodexSessions, "rollout-2026-08-25T09-00-00-33333333-dddd-eeee-ffff-444444444444.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"33333333-dddd-eeee-ffff-444444444444"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c","output":[{"type":"input_text","text":"Script completed"},{"type":"input_image","image_url":"data:"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":[{"type":"image"},{"text":false}]}}`,
	)
	writeTranscript(t, filepath.Join(roots.Pi, "--proj--", "session.jsonl"), time.Now(),
		`{"type":"session","id":"pi-session"}`,
		`{"type":"message","message":{"role":"toolResult","toolCallId":"d","toolName":"read","content":[{"type":"image","data":"","mimeType":"image/png"}]}}`,
		`{"type":"message","message":{"role":"toolResult","toolCallId":"d","content":[{"type":"image"},{"text":false}]}}`,
	)

	for _, test := range []struct {
		id      string
		omitted [][]string
		texts   []string
	}{
		{id: "session", texts: []string{"caption", ""}, omitted: [][]string{{"tool_reference", "image"}, nil}},
		{id: "33333333-dddd-eeee-ffff-444444444444", texts: []string{"Script completed", ""}, omitted: [][]string{{"input_image"}, nil}},
		{id: "pi-session", texts: []string{""}, omitted: [][]string{{"image"}}},
	} {
		report, err := Read(context.Background(), roots, ReadQuery{ID: test.id, Lines: []LineRange{{1, 3}}})

		if err != nil {
			t.Fatalf("Read(%q) error = %v", test.id, err)
		}
		if len(report.Diagnostics) != 0 {
			t.Errorf("Read(%q) diagnostics = %+v, want no malformed lines", test.id, report.Diagnostics)
		}
		if got := eventTexts(report.Events); !slices.Equal(got, test.texts) {
			t.Fatalf("Read(%q) texts = %q, want %q", test.id, got, test.texts)
		}
		for index, e := range report.Events {
			if !slices.Equal(e.OmittedContent, test.omitted[index]) {
				t.Errorf("Read(%q) event %d omitted content = %q, want %q", test.id, index, e.OmittedContent, test.omitted[index])
			}
		}
	}
}

func TestReadCapAdmitsSelectedLinesThenNearestContext(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "-proj", "session.jsonl"), time.Now(),
		`{"type":"user","message":{"content":"aaaa"}}`,
		`{"type":"user","message":{"content":"`+strings.Repeat("b", 100)+`"}}`,
		`{"type":"user","message":{"content":"cc"}}`,
		`{"type":"user","message":{"content":"dddddd"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"h`+strings.Repeat("é", 30)+`"},{"type":"tool_use","id":"t","name":"Bash","input":{"key":"`+strings.Repeat("v", 60)+`"}}]}}`,
	)
	read := func(maxBytes, context int, lines ...LineRange) ReadReport {
		t.Helper()
		report, err := Read(t.Context(), Roots{Claude: root}, ReadQuery{Context: context, ID: "session", Lines: lines, MaxBytes: maxBytes})
		if err != nil {
			t.Fatalf("Read() error = %v", err)
		}
		return report
	}
	encoded := func(events ...Event) int {
		t.Helper()
		total := 0
		for _, e := range events {
			data, err := json.Marshal(e)
			if err != nil {
				t.Fatalf("Marshal(%+v): %v", e, err)
			}
			total += len(data)
		}
		return total
	}
	whole := read(0, 0, LineRange{1, 5}).Events
	if len(whole) != 6 {
		t.Fatalf("uncapped read = %d events, want 6", len(whole))
	}
	a, b, c, d, hello, call := whole[0], whole[1], whole[2], whole[3], whole[4], whole[5]
	line := func(n int) *int { return &n }

	for _, test := range []struct {
		context   int
		lines     []LineRange
		maxBytes  int
		name      string
		nextLine  *int
		omitted   int
		positions []int
	}{
		{name: "admits whole lines up to the cap", lines: []LineRange{{1, 5}}, maxBytes: encoded(a, b, c), positions: []int{1, 2, 3}, omitted: 3, nextLine: line(4)},
		{name: "resumes at the next line", lines: []LineRange{{4, 5}}, maxBytes: encoded(d, hello, call), positions: []int{4, 5, 6}},
		{name: "keeps a shared line together", lines: []LineRange{{4, 5}}, maxBytes: encoded(d, hello), positions: []int{4}, omitted: 2, nextLine: line(5)},
		{name: "admits nearest context that fits", lines: []LineRange{{3, 3}}, context: 2, maxBytes: encoded(c, b), positions: []int{2, 3}, omitted: 3},
		{name: "stops context at the first event that does not fit", lines: []LineRange{{3, 3}}, context: 2, maxBytes: encoded(c, b) - 1, positions: []int{3}, omitted: 4},
		{name: "gives context nothing when a selected line is left out", lines: []LineRange{{1, 1}, {4, 4}}, context: 1, maxBytes: encoded(a, d) - 1, positions: []int{1}, omitted: 4, nextLine: line(4)},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := read(test.maxBytes, test.context, test.lines...)

			if got := eventPositions(report.Events); !slices.Equal(got, test.positions) {
				t.Fatalf("positions = %v, want %v", got, test.positions)
			}
			for _, e := range report.Events {
				if e.TextCut || e.TextBytes != 0 || e.Text != whole[e.Position-1].Text {
					t.Errorf("event at position %d = %q cut %t, want its whole text", e.Position, e.Text, e.TextCut)
				}
			}
			if report.OmittedEvents != test.omitted {
				t.Errorf("OmittedEvents = %d, want %d", report.OmittedEvents, test.omitted)
			}
			if (report.NextLine == nil) != (test.nextLine == nil) || (report.NextLine != nil && *report.NextLine != *test.nextLine) {
				t.Errorf("NextLine = %v, want %v", report.NextLine, test.nextLine)
			}
		})
	}

	t.Run("cuts the first line to the cap", func(t *testing.T) {
		maxBytes := encoded(b) - 10
		report := read(maxBytes, 0, LineRange{2, 3})

		if len(report.Events) != 1 || report.OmittedEvents != 1 || report.NextLine == nil || *report.NextLine != 3 {
			t.Fatalf("report = %d events, %d omitted, next line %v; want the cut event alone and line 3 next", len(report.Events), report.OmittedEvents, report.NextLine)
		}
		cut := report.Events[0]
		if !cut.TextCut || cut.TextBytes != 100 || cut.Text == "" || !strings.HasPrefix(b.Text, cut.Text) || encoded(cut) != maxBytes {
			t.Errorf("cut event = %q, cut %t of %d bytes, encoded in %d; want a prefix of the 100 bytes filling the %d-byte cap", cut.Text, cut.TextCut, cut.TextBytes, encoded(cut), maxBytes)
		}
	})

	t.Run("cuts a shared first line across its events", func(t *testing.T) {
		maxBytes := encoded(hello, call) - 20
		report := read(maxBytes, 0, LineRange{5, 5})

		if len(report.Events) != 2 || report.OmittedEvents != 0 || report.NextLine != nil {
			t.Fatalf("report = %d events, %d omitted, next line %v; want both events of the line", len(report.Events), report.OmittedEvents, report.NextLine)
		}
		first, second := report.Events[0], report.Events[1]
		if first.TextCut || first.Text != hello.Text || !second.TextCut || second.TextBytes != len(call.Text) || !strings.HasPrefix(call.Text, second.Text) || encoded(first, second) != maxBytes {
			t.Errorf("events = %+v and %+v in %d bytes; want the first whole and the second cut to fill %d", first, second, encoded(first, second), maxBytes)
		}
	})

	t.Run("leaves room for the later events of a shared first line", func(t *testing.T) {
		maxBytes := encoded(hello, call) - 50
		report := read(maxBytes, 0, LineRange{5, 5})

		if len(report.Events) != 2 || !report.Events[0].TextCut || !report.Events[1].TextCut {
			t.Fatalf("events = %+v, want both events of the line with their text cut", report.Events)
		}
		if got := encoded(report.Events...); got > maxBytes {
			t.Errorf("events encode in %d bytes, over the %d-byte cap that cutting their text can meet", got, maxBytes)
		}
	})

	t.Run("cuts text at a character boundary", func(t *testing.T) {
		kept, emptied := hello, call
		kept.Text, kept.TextBytes, kept.TextCut = "h", len(hello.Text), true
		emptied.Text, emptied.TextBytes, emptied.TextCut = "", len(call.Text), true
		report := read(encoded(kept, emptied)+1, 0, LineRange{5, 5})

		if got := eventTexts(report.Events); !slices.Equal(got, []string{"h", "{"}) {
			t.Errorf("texts = %q, want the first cut before its two-byte character, leaving the spare byte to the second", got)
		}
	})

	t.Run("keeps an event whole when cutting cannot shrink it", func(t *testing.T) {
		report := read(1, 0, LineRange{3, 3})

		if got := eventTexts(report.Events); !slices.Equal(got, []string{"cc"}) || report.Events[0].TextCut {
			t.Errorf("texts = %q, cut %t; want the short event whole", got, report.Events[0].TextCut)
		}
	})
}

func readEvents(t *testing.T, roots Roots, query ReadQuery) ReadReport {
	t.Helper()
	report, err := Read(t.Context(), roots, query)
	if err != nil {
		t.Fatalf("Read(%+v) error = %v", query, err)
	}
	return report
}

func TestReadWholeSessionWithoutEventsSucceeds(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "session.jsonl"), time.Now(), `{"type":"mode","mode":"normal"}`)

	report := readEvents(t, Roots{Claude: root}, ReadQuery{ID: "session", MaxBytes: DefaultReadBytes})

	if len(report.Events) != 0 || report.TotalEvents != 0 || report.OmittedEvents != 0 || report.NextLine != nil || !report.Complete {
		t.Errorf("Read() = %+v, want a complete report without events", report)
	}
}

func TestReadResumesACappedWholeSessionThroughNextLine(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "session.jsonl"), time.Now(),
		`{"type":"user","message":{"content":"one"}}`,
		`{"type":"mode","mode":"normal"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"two"},{"type":"tool_use","id":"t","name":"Bash","input":{}}]}}`,
		`{"type":"user","message":{"content":"`+strings.Repeat("three ", 200)+`"}}`,
		`{"type":"user","message":{"content":"four"}}`,
	)
	query := ReadQuery{ID: "session", MaxBytes: 400}

	var pages [][]int
	for range 5 {
		report := readEvents(t, Roots{Claude: root}, query)
		pages = append(pages, eventPositions(report.Events))
		if report.NextLine == nil {
			break
		}
		query.Lines = []LineRange{{*report.NextLine, LastLine}}
	}

	if want := [][]int{{1, 2, 3}, {4}, {5}}; !slices.EqualFunc(pages, want, slices.Equal[[]int]) {
		t.Errorf("pages = %v, want %v", pages, want)
	}
}

func TestReadAppliesRolesBeforeLinesContextAndCap(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "session.jsonl"), time.Now(),
		`{"type":"user","message":{"content":"ask"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"plan"},{"type":"tool_use","id":"a","name":"Bash","input":{"command":"`+strings.Repeat("x", 2000)+`"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"output"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"answer"}]}}`,
		`{"type":"user","message":{"content":"thanks"}}`,
	)
	roots := Roots{Claude: root}

	for _, test := range []struct {
		name      string
		positions []int
		query     ReadQuery
	}{
		{name: "one role", query: ReadQuery{Roles: []Role{RoleTool}}, positions: []int{3, 4}},
		{name: "union in transcript order", query: ReadQuery{Roles: []Role{RoleAssistant, RoleUser}}, positions: []int{1, 2, 5, 6}},
		{name: "a line's other events are left out", query: ReadQuery{Lines: []LineRange{{2, 2}}, Roles: []Role{RoleAssistant}}, positions: []int{2}},
		{name: "context counts selected roles", query: ReadQuery{Context: 1, Lines: []LineRange{{4, 4}}, Roles: []Role{RoleAssistant, RoleUser}}, positions: []int{2, 5, 6}},
		{name: "other roles use no cap", query: ReadQuery{MaxBytes: 700, Roles: []Role{RoleAssistant, RoleUser}}, positions: []int{1, 2, 5, 6}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.query.ID = "session"
			report := readEvents(t, roots, test.query)

			if got := eventPositions(report.Events); !slices.Equal(got, test.positions) {
				t.Errorf("positions = %v, want %v", got, test.positions)
			}
			if report.TotalEvents != 6 || report.OmittedEvents != 0 || report.NextLine != nil {
				t.Errorf("report = %d events in total, %d omitted, next line %v; want 6 and nothing left out", report.TotalEvents, report.OmittedEvents, report.NextLine)
			}
		})
	}
}

func TestReadSaysWhichFlagsSelectALineOfOtherRoles(t *testing.T) {
	base := t.TempDir()
	roots := Roots{ClaudeCowork: filepath.Join(base, "cowork"), CodexSessions: filepath.Join(base, "codex")}
	writeTranscript(t, filepath.Join(roots.ClaudeCowork, "scope", "group", "local_main", "audit.jsonl"), time.Now(),
		`{"type":"user","message":{"content":"prompt"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"plan"},{"type":"tool_use","id":"call","name":"Agent","input":{}}]}}`,
		`{"type":"user","parent_tool_use_id":"call","message":{"content":"child prompt"}}`,
		`{"type":"mode"}`,
	)
	writeTranscript(t, filepath.Join(roots.CodexSessions, "items.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"items"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"exec-1","command":["true"],"status":"completed","aggregated_output":"ok"}}}`,
	)

	for _, test := range []struct {
		id    string
		lines LineRange
		name  string
		roles []Role
		want  string
	}{
		{name: "one other role", id: "local_main", lines: LineRange{1, 1}, roles: []Role{RoleAssistant, RoleTool}, want: "on line 1 (only events of other roles; add --role user)"},
		{name: "several other roles", id: "local_main", lines: LineRange{2, 2}, roles: []Role{RoleUser}, want: "on line 2 (only events of other roles; add --role assistant,tool)"},
		{name: "child activity of a selected role comes first", id: "local_main", lines: LineRange{2, 3}, roles: []Role{RoleUser}, want: "on line 2-3 (child activity; add --subagents)"},
		{name: "child activity of another role", id: "local_main", lines: LineRange{3, 3}, roles: []Role{RoleTool}, want: "on line 3 (child activity of other roles; add --subagents and --role user)"},
		{name: "undecoded line", id: "local_main", lines: LineRange{4, 4}, roles: []Role{RoleTool}, want: "on line 4 (not a decoded event; 'sessions search <pattern> --raw --subagents --id <id>' matches such lines)"},
		{name: "script's call", id: "items", lines: LineRange{2, 2}, roles: []Role{RoleTool}, want: "on line 2 (a script's call; add --script-calls)"},
		{name: "script's call of another role", id: "items", lines: LineRange{2, 2}, roles: []Role{RoleUser}, want: "on line 2 (a script's call of another role; add --script-calls and --role tool)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			report, err := Read(t.Context(), roots, ReadQuery{ID: test.id, Lines: []LineRange{test.lines}, Roles: test.roles})

			if err == nil || !strings.HasSuffix(err.Error(), test.want) || len(report.Events) != 0 {
				t.Errorf("Read() = %d events, error %v; want no events and an error ending %q", len(report.Events), err, test.want)
			}
		})
	}
}

func TestReadCutsEachEventBeforeTheTotalCap(t *testing.T) {
	root := t.TempDir()
	long := "a" + strings.Repeat("é", 1000)
	writeTranscript(t, filepath.Join(root, "session.jsonl"), time.Now(),
		`{"type":"user","message":{"content":"`+long+`"}}`,
		`{"type":"user","message":{"content":"short"}}`,
		`{"type":"user","message":{"content":"`+long+`"}}`,
	)
	type result struct {
		bytes int
		cut   bool
		text  string
	}
	cut := result{text: "aé", cut: true, bytes: 2001}
	short := result{text: "short"}

	for _, test := range []struct {
		name  string
		query ReadQuery
		want  []result
	}{
		{name: "later events fit under the total cap", query: ReadQuery{MaxBytes: 600, MaxEventBytes: 4}, want: []result{cut, {text: "shor", cut: true, bytes: 5}, cut}},
		{name: "text at the limit stays whole", query: ReadQuery{MaxEventBytes: 5}, want: []result{{text: "aéé", cut: true, bytes: 2001}, short, {text: "aéé", cut: true, bytes: 2001}}},
		{name: "a limit before a two-byte character stops there", query: ReadQuery{Lines: []LineRange{{2, 3}}, MaxEventBytes: 1}, want: []result{{text: "s", cut: true, bytes: 5}, {text: "a", cut: true, bytes: 2001}}},
		{name: "the total cap cuts further and keeps the recorded size", query: ReadQuery{MaxBytes: 1, MaxEventBytes: 500}, want: []result{{text: "", cut: true, bytes: 2001}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.query.ID = "session"
			var got []result
			for _, e := range readEvents(t, Roots{Claude: root}, test.query).Events {
				got = append(got, result{bytes: e.TextBytes, cut: e.TextCut, text: e.Text})
			}

			if !slices.Equal(got, test.want) {
				t.Errorf("events = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestParseLineRange(t *testing.T) {
	for value, want := range map[string]LineRange{"12": {12, 12}, "12-20": {12, 20}, "7-7": {7, 7}, "12-": {12, LastLine}} {
		got, err := ParseLineRange(value)
		if err != nil || got != want {
			t.Errorf("ParseLineRange(%q) = %v, %v, want %v", value, got, err, want)
		}
	}
	for _, value := range []string{"", "0", "-3", "5-2", "-", "0-", "1-2-3", "3--", "x", " 4", "4.5"} {
		if got, err := ParseLineRange(value); err == nil {
			t.Errorf("ParseLineRange(%q) = %v, want an error", value, got)
		}
	}
}
