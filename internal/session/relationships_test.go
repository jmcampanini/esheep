package session

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestCoworkRelationshipsRetainEachChildScope(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "s", "g", "local_test", "audit.jsonl")
	var records []string
	for _, parent := range []string{"", "child-a", "child-b"} {
		records = append(records,
			fmt.Sprintf(`{"type":"assistant","parent_tool_use_id":%q,"message":{"content":[{"type":"tool_use","id":"same","name":"shell","input":{"command":"needle"}}]}}`, parent),
			fmt.Sprintf(`{"type":"user","parent_tool_use_id":%q,"message":{"content":"needle child prompt"}}`, parent))
	}
	for _, parent := range []string{"child-b", "child-a", ""} {
		records = append(records, fmt.Sprintf(`{"type":"user","parent_tool_use_id":%q,"message":{"content":[{"type":"tool_result","tool_use_id":"same","content":"needle output"}]}}`, parent))
	}
	writeTranscript(t, path, time.Now(), records...)

	for _, children := range []bool{false, true} {
		report := Search(context.Background(), Roots{ClaudeCowork: root}, Filter{IncludeSubagents: children}, SearchQuery{Pattern: regexp.MustCompile("needle")})
		want := 3
		if children {
			want = 9
		}
		if len(report.Sessions) != 1 || len(report.Sessions[0].Hits) != want {
			t.Fatalf("Search(subagents=%t) = %+v, want %d hits", children, report, want)
		}
		calls := make(map[string]int)
		results := make(map[string]int)
		for _, hit := range report.Sessions[0].Hits {
			expectedParent := map[int]string{3: "child-a", 4: "child-a", 5: "child-b", 6: "child-b", 7: "child-b", 8: "child-a"}[hit.Line]
			if hit.ParentCallID != expectedParent {
				t.Errorf("hit = %+v, want scope %q", hit, expectedParent)
			}
			switch hit.Kind {
			case KindToolCall:
				calls[hit.ParentCallID+"/"+hit.CallID]++
			case KindToolResult:
				results[hit.ParentCallID+"/"+hit.CallID]++
			}
		}
		for key, count := range calls {
			if count != 1 || results[key] != 1 {
				t.Errorf("scope/call %q = %d calls, %d results, want one each", key, count, results[key])
			}
		}
	}
}

func TestCodexMCPResultsAndRawHits(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "events.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"test","thread_source":"automation"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"mcp__shell","call_id":"a","arguments":"needle"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"a","output":"needle output"}}`,
		`{"type":"event_msg","payload":{"type":"mcp_tool_call_end","call_id":"a","invocation":{"tool":"shell"},"result":{"Err":"needle error"}}}`)
	roots := Roots{CodexSessions: root}

	decoded := Search(context.Background(), roots, Filter{}, SearchQuery{Pattern: regexp.MustCompile("needle")})
	if len(decoded.Sessions) != 1 || len(decoded.Sessions[0].Hits) != 3 {
		t.Fatalf("Search() = %+v", decoded)
	}
	for _, hit := range decoded.Sessions[0].Hits {
		if hit.CallID != "a" {
			t.Errorf("hit = %+v, want shared call ID", hit)
		}
	}
	last := decoded.Sessions[0].Hits[2]
	if last.Kind != KindToolResult || last.Origin.Kind != EventOriginTool || !last.Error {
		t.Errorf("MCP result = %+v, want failed tool result", last)
	}

	raw := Search(context.Background(), roots, Filter{}, SearchQuery{Pattern: regexp.MustCompile("needle"), Raw: true})
	if len(raw.Sessions) != 1 || len(raw.Sessions[0].Hits) != 3 {
		t.Fatalf("raw Search() = %+v", raw)
	}
	for _, hit := range raw.Sessions[0].Hits {
		if hit.Kind != KindRaw || hit.Role != RoleRaw || hit.Origin.Kind != EventOriginUnknown || hit.CallID != "" || hit.ParentCallID != "" {
			t.Errorf("raw hit = %+v, want undecoded origin and relationship", hit)
		}
	}
}

func TestCodexFailedItemsBecomeACallAndAFailedResult(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "items.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"items","history_mode":"paginated"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","call_id":"script","name":"exec","input":"run the checks"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"exec-1","command":["bash","-lc","go test"],"status":"completed","exit_code":0,"aggregated_output":"ok"}}}`,
		`{"timestamp":"2026-11-08T06:35:43Z","type":"event_msg","payload":{"type":"item_completed","started_at_ms":1794119739000,"item":{"type":"CommandExecution","id":"exec-2","command":["bash","-lc","go vet"],"status":"failed","exit_code":1,"aggregated_output":"vet: unreachable code"}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"exec-3","server":"db","tool":"query","arguments":{"sql":"drop"},"status":"failed","error":{"message":"rejected by review"}}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"exec-4","server":"db","tool":"query","arguments":{"sql":"select"},"status":"failed","result":{"content":[{"type":"text","text":"connection refused"}],"isError":true}}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"exec-5","server":"db","tool":"query","arguments":{"sql":"select"},"status":"completed","result":{"content":[{"type":"text","text":"one row"}],"isError":false}}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"FileChange","id":"exec-6","status":"failed","stderr":"patch rejected"}}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"script","output":"Script completed\nvet: unreachable code"}}`)
	roots := Roots{CodexSessions: root}

	report, err := Peek(context.Background(), roots, PeekQuery{ID: "items", Lines: []LineRange{{1, 9}}})
	failures := Search(context.Background(), roots, Filter{}, SearchQuery{ErrorsOnly: true})

	if err != nil {
		t.Fatalf("Peek() error = %v", err)
	}
	want := []Event{
		{Kind: KindToolCall, Line: 2, Text: "run the checks", CallID: "script", Tool: "exec"},
		{Kind: KindToolCall, Line: 4, Text: `["bash","-lc","go vet"]`, CallID: "exec-2"},
		{Kind: KindToolResult, Line: 4, Text: "vet: unreachable code", CallID: "exec-2", Error: true},
		{Kind: KindToolCall, Line: 5, Text: `{"sql":"drop"}`, CallID: "exec-3", Tool: "query"},
		{Kind: KindToolResult, Line: 5, Text: "rejected by review", CallID: "exec-3", Tool: "query", Error: true},
		{Kind: KindToolCall, Line: 6, Text: `{"sql":"select"}`, CallID: "exec-4", Tool: "query"},
		{Kind: KindToolResult, Line: 6, Text: "connection refused", CallID: "exec-4", Tool: "query", Error: true},
		{Kind: KindToolResult, Line: 9, Text: "Script completed\nvet: unreachable code", CallID: "script", Tool: "exec"},
	}
	if len(report.Events) != len(want) {
		t.Fatalf("Peek() = %+v, want %d events", report.Events, len(want))
	}
	for index, got := range report.Events {
		expected := want[index]
		if got.Kind != expected.Kind || got.Line != expected.Line || got.Text != expected.Text || got.CallID != expected.CallID ||
			got.Tool != expected.Tool || got.Error != expected.Error || got.Role != RoleTool {
			t.Errorf("event %d = %+v, want %+v", index, got, expected)
		}
	}
	call, result := report.Events[1], report.Events[2]
	if call.Origin.Kind != EventOriginAgent || result.Origin.Kind != EventOriginTool {
		t.Errorf("origins = %q and %q, want agent call and tool result", call.Origin.Kind, result.Origin.Kind)
	}
	started, completed := time.Date(2026, 11, 8, 6, 35, 39, 0, time.UTC), time.Date(2026, 11, 8, 6, 35, 43, 0, time.UTC)
	if !call.Timestamp.Equal(started) || !result.Timestamp.Equal(completed) {
		t.Errorf("timestamps = %v and %v, want the recorded start %v and completion %v", call.Timestamp, result.Timestamp, started, completed)
	}

	if len(failures.Sessions) != 1 || len(failures.Sessions[0].Hits) != 3 {
		t.Fatalf("Search(errors) = %+v, want one session with three hits", failures.Sessions)
	}
	for index, hit := range failures.Sessions[0].Hits {
		if hit.Kind != KindToolResult || !hit.Error || hit.Line != index+4 {
			t.Errorf("error hit %d = %+v, want the failed result on line %d", index, hit, index+4)
		}
	}
}

func TestCodexScriptCallsThatDidNotFailAreReturnedOnRequest(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "items.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"items","history_mode":"paginated"}}`,
		`{"timestamp":"2026-11-08T06:35:38Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"script","name":"exec","input":"run the checks"}}`,
		`{"timestamp":"2026-11-08T06:35:44Z","type":"event_msg","payload":{"type":"item_completed","started_at_ms":1794119739000,"completed_at_ms":1794119743000,"item":{"type":"CommandExecution","id":"exec-1","command":["bash","-lc","go test"],"status":"completed","exit_code":0,"aggregated_output":"ok all packages"}}}`,
		`{"timestamp":"2026-11-08T06:35:44Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"exec-2","server":"db","tool":"query","arguments":{"sql":"select"},"status":"completed","result":{"content":[{"type":"text","text":"one row"}],"isError":false}}}}`,
		`{"timestamp":"2026-11-08T06:35:45Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"script","output":"ok all packages"}}`)
	roots := Roots{CodexSessions: root}
	lines := []LineRange{{1, 5}}
	output := SearchQuery{Pattern: regexp.MustCompile("ok all packages")}

	withheld, err := Peek(context.Background(), roots, PeekQuery{ID: "items", Lines: lines})
	if err != nil {
		t.Fatalf("Peek() error = %v", err)
	}
	returned, err := Peek(context.Background(), roots, PeekQuery{ID: "items", Lines: lines, ScriptCalls: true})
	if err != nil {
		t.Fatalf("Peek(script calls) error = %v", err)
	}
	_, lineErr := Peek(context.Background(), roots, PeekQuery{ID: "items", Lines: []LineRange{{3, 3}}})
	_, headerErr := Peek(context.Background(), roots, PeekQuery{ID: "items", Lines: []LineRange{{1, 1}}, ScriptCalls: true})
	scriptOnly := Search(context.Background(), roots, Filter{}, output)
	output.ScriptCalls = true
	both := Search(context.Background(), roots, Filter{}, output)

	if withheld.TotalEvents != 2 || len(withheld.Events) != 2 || withheld.Events[0].Line != 2 || withheld.Events[1].Line != 5 {
		t.Errorf("Peek() = %d events of %d: %+v; want only the script's call and result", len(withheld.Events), withheld.TotalEvents, withheld.Events)
	}
	want := []Event{
		{Kind: KindToolCall, Line: 2, Text: "run the checks", CallID: "script", Tool: "exec"},
		{Kind: KindToolCall, Line: 3, Text: `["bash","-lc","go test"]`, CallID: "exec-1"},
		{Kind: KindToolResult, Line: 3, Text: "ok all packages", CallID: "exec-1"},
		{Kind: KindToolCall, Line: 4, Text: `{"sql":"select"}`, CallID: "exec-2", Tool: "query"},
		{Kind: KindToolResult, Line: 4, Text: "one row", CallID: "exec-2", Tool: "query"},
		{Kind: KindToolResult, Line: 5, Text: "ok all packages", CallID: "script", Tool: "exec"},
	}
	if returned.TotalEvents != len(want) || len(returned.Events) != len(want) {
		t.Fatalf("Peek(script calls) = %d events of %d: %+v; want %d", len(returned.Events), returned.TotalEvents, returned.Events, len(want))
	}
	for index, got := range returned.Events {
		expected := want[index]
		if got.Kind != expected.Kind || got.Line != expected.Line || got.Text != expected.Text || got.CallID != expected.CallID || got.Tool != expected.Tool || got.Error {
			t.Errorf("event %d = %+v, want %+v", index, got, expected)
		}
	}
	started, completed := time.Date(2026, 11, 8, 6, 35, 39, 0, time.UTC), time.Date(2026, 11, 8, 6, 35, 43, 0, time.UTC)
	if call, result := returned.Events[1], returned.Events[2]; !call.Timestamp.Equal(started) || !result.Timestamp.Equal(completed) {
		t.Errorf("command timestamps = %v and %v, want the recorded start %v and completion %v", call.Timestamp, result.Timestamp, started, completed)
	}
	if lineErr == nil || !strings.HasSuffix(lineErr.Error(), "on line 3 (a script's call; add --script-calls)") {
		t.Errorf("Peek(line 3) error = %v, want it to name only --script-calls", lineErr)
	}
	if headerErr == nil || strings.Contains(headerErr.Error(), "--script-calls") {
		t.Errorf("Peek(line 1, script calls) error = %v, want a failure that leaves out the flag already passed", headerErr)
	}
	if len(scriptOnly.Sessions) != 1 || len(scriptOnly.Sessions[0].Hits) != 1 || scriptOnly.Sessions[0].Hits[0].Line != 5 {
		t.Errorf("Search() = %+v, want the output found once, in the script's result", scriptOnly.Sessions)
	}
	if len(both.Sessions) != 1 || len(both.Sessions[0].Hits) != 2 || both.Sessions[0].Hits[0].Line != 3 || both.Sessions[0].Hits[1].Line != 5 {
		t.Errorf("Search(script calls) = %+v, want the output found in the command's result and the script's", both.Sessions)
	}
}

func TestWorkSessionHoldingOnlyAScriptCallIsReadOnRequest(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "work.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"work","originator":"codex_work_desktop","history_mode":"paginated"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"exec-1","command":["bash","-lc","go test"],"status":"completed","aggregated_output":"ok all packages"}}}`)
	roots := Roots{CodexSessions: root}
	output := SearchQuery{Pattern: regexp.MustCompile("ok all packages")}

	unrequested := Search(context.Background(), roots, Filter{}, output)
	output.ScriptCalls = true
	requested := Search(context.Background(), roots, Filter{}, output)
	peeked, err := Peek(context.Background(), roots, PeekQuery{ID: "work", Lines: []LineRange{{2, 2}}, ScriptCalls: true})

	if len(unrequested.Sessions) != 0 {
		t.Errorf("Search() = %+v, want no session", unrequested.Sessions)
	}
	if len(requested.Sessions) != 1 || requested.Sessions[0].Harness != HarnessChatGPTWork || len(requested.Sessions[0].Hits) != 1 || requested.Sessions[0].Hits[0].Line != 2 {
		t.Errorf("Search(script calls) = %+v, want the Work session with the command's result on line 2", requested.Sessions)
	}
	if err != nil || len(peeked.Events) != 2 || peeked.Events[1].Text != "ok all packages" {
		t.Errorf("Peek(script calls) = %+v, error %v; want the command's call and result", peeked.Events, err)
	}
}

func TestInjectedContentDoesNotQualifySessionsOrPeriods(t *testing.T) {
	for _, harness := range []Harness{HarnessChatGPTWork, HarnessClaudeCowork} {
		t.Run(string(harness), func(t *testing.T) {
			root := t.TempDir()
			path, roots := filepath.Join(root, "session.jsonl"), Roots{CodexSessions: root}
			records := []string{
				`{"type":"session_meta","payload":{"originator":"codex_work_desktop"}}`,
				`{"type":"response_item","timestamp":"2026-09-01T12:00:00Z","payload":{"type":"message","role":"user","content":[{"text":"injected"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["harness.context"]}}}`,
			}
			if harness == HarnessClaudeCowork {
				path, roots = filepath.Join(root, "s", "g", "local_test", "audit.jsonl"), Roots{ClaudeCowork: root}
				records = []string{
					`{"type":"user","timestamp":"2026-09-01T12:00:00Z","isMeta":true,"origin":{"kind":"coordinator"},"message":{"content":"injected"}}`,
					`{"type":"user","timestamp":"2026-09-01T12:00:00Z","isSynthetic":true,"message":{"content":"injected"}}`,
				}
			}
			writeTranscript(t, path, time.Now(), records...)

			for _, filter := range []Filter{{}, {Since: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)}} {
				list := List(context.Background(), roots, filter)
				search := Search(context.Background(), roots, filter, SearchQuery{Pattern: regexp.MustCompile("injected")})
				if !list.Complete || !search.Complete || len(list.Sessions) != 0 || len(search.Sessions) != 0 {
					t.Errorf("injected-only list=%+v search=%+v, want complete empty reports", list, search)
				}
			}
		})
	}
}
