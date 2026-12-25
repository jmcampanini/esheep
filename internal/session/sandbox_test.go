package session

import (
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"
)

func TestClaudeSandboxUsesCallIDsAcrossInterleavedResults(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "project", "claude.jsonl")
	writeTranscript(t, path, time.Now(),
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"first","input":{"command":"write"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"retry","input":{"command":"write","dangerouslyDisableSandbox":true}}]}}`,
		`{"type":"user","sandboxed":false,"message":{"content":[{"type":"tool_result","tool_use_id":"retry","content":"ok"}]}}`,
		`{"type":"user","sandboxed":true,"sandboxViolations":[],"message":{"content":[{"type":"tool_result","tool_use_id":"first","content":"denied","is_error":true}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"missing","input":{"command":"next"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"missing","content":"sandboxed: false"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","id":"unrelated","input":{"dangerouslyDisableSandbox":true}}]}}`)
	roots := Roots{Claude: root}
	for _, tc := range []struct {
		query     SearchQuery
		line      int
		execution SandboxExecution
		requested bool
	}{
		{SearchQuery{Sandbox: SandboxInside}, 1, SandboxInside, false},
		{SearchQuery{Sandbox: SandboxOutside, EscalationRequested: true, Pattern: regexp.MustCompile("write")}, 2, SandboxOutside, true},
		{SearchQuery{Sandbox: SandboxInside, ErrorsOnly: true}, 4, SandboxInside, false},
		{SearchQuery{Sandbox: SandboxUnknown}, 5, SandboxUnknown, false},
		{SearchQuery{EscalationRequested: true}, 2, SandboxOutside, true},
	} {
		report := searchPageText(roots, tc.query, Page{HitLimit: 1}, 0)
		if !report.Complete || report.MatchedHits != 1 || len(report.Sessions) != 1 {
			t.Fatalf("search %+v: %+v", tc.query, report)
		}
		h := report.Sessions[0].Hits[0]
		if h.Line != tc.line || h.Text == "" || h.Sandbox == nil || h.Sandbox.Policy != "" || h.Sandbox.Execution != tc.execution || h.Sandbox.EscalationRequested == nil || *h.Sandbox.EscalationRequested != tc.requested {
			t.Errorf("search %+v: hit %+v sandbox %+v", tc.query, h, h.Sandbox)
		}
	}

	query := SearchQuery{Sandbox: SandboxInside}
	page := Search(t.Context(), roots, Filter{}, query)
	writeTranscript(t, path, time.Now(), `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"first","input":{"command":"write"}}]}}`)
	if report := page.ReadText(t.Context(), query, 0); report.Complete || report.Sessions[0].Hits[0].Text != "" {
		t.Errorf("removed result must invalidate the execution match: %+v", report)
	}
}

func TestCodexSandboxKeepsScriptRequestsSeparateFromCommands(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "codex.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"codex"}}`,
		`{"type":"turn_context","payload":{"turn_id":"a","sandbox_policy":{"type":"workspace-write"}}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"script","input":"text(await tools.exec_command({cmd:'write',sandbox_permissions:'require_escalated'}))"}}`,
		`{"type":"turn_context","payload":{"turn_id":"b","sandbox_policy":{"type":"read-only"}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"b","item":{"type":"CommandExecution","id":"other","command":["other"],"status":"failed","aggregated_output":"Command denied by sandbox"}}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"a","item":{"type":"CommandExecution","id":"write","command":["write"],"status":"completed"}}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"script","output":"ok"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"direct","arguments":"{\"cmd\":\"write\",\"sandbox_permissions\":\"require_escalated\"}"}}`,
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"c"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"plain","arguments":"{\"command\":[\"ls\"]}"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"direct","output":"done"}}`)
	roots := Roots{CodexSessions: root}
	report, err := Peek(t.Context(), roots, PeekQuery{ID: "codex", Lines: []LineRange{{1, 11}}, ScriptCalls: true})
	if err != nil || len(report.Events) != 9 {
		t.Fatalf("peek: %+v, %v", report, err)
	}
	for _, e := range report.Events {
		policy := map[string]string{"script": "workspace-write", "write": "workspace-write", "other": "read-only", "direct": "read-only"}[e.CallID]
		s := e.Sandbox
		if s == nil || s.Execution != SandboxUnknown || s.Policy != policy {
			t.Fatalf("event %d: sandbox %+v", e.Line, s)
		}
		if e.CallID == "write" || e.CallID == "other" {
			if s.EscalationRequested != nil {
				t.Errorf("command inherited request: %+v", s)
			}
		} else if s.EscalationRequested == nil || *s.EscalationRequested != (e.CallID != "plain") {
			t.Errorf("call %s: %+v", e.CallID, s)
		}
	}
	search := Search(t.Context(), roots, Filter{}, SearchQuery{Sandbox: SandboxUnknown, EscalationRequested: true, ScriptCalls: true})
	var lines []int
	for _, match := range search.Sessions {
		for _, hit := range match.Hits {
			lines = append(lines, hit.Line)
		}
	}
	if !slices.Equal(lines, []int{3, 8}) {
		t.Errorf("escalations on lines %v", lines)
	}
}

func TestScriptSandboxOnlyReadsCommandArguments(t *testing.T) {
	for _, script := range []string{
		`// tools.exec_command({sandbox_permissions:'require_escalated'})`,
		`text("tools.exec_command({sandbox_permissions:'require_escalated'})")`,
		`tools.other({sandbox_permissions:'require_escalated'})`,
		`const tools = {}; tools.exec_command({sandbox_permissions:'require_escalated'})`,
		`if (false) tools.exec_command({sandbox_permissions:'require_escalated'})`,
		`false && tools.exec_command({sandbox_permissions:'require_escalated'})`,
		`tools.exec_command({`,
	} {
		if s := scriptSandbox(script, ""); s != nil {
			t.Errorf("unexpected sandbox for %s: %+v", script, s)
		}
	}
	for _, tc := range []struct {
		input   string
		request *bool
	}{
		{`await tools.exec_command({cmd:"echo sandbox_permissions:'require_escalated'"})`, new(false)},
		{`await tools.exec_command(opts)`, nil},
		{`if ((await tools.exec_command({cmd:'test', sandbox_permissions:'require_escalated'})).exit_code) text('failed')`, new(true)},
		{`try { await tools.exec_command({cmd:'test', sandbox_permissions:'require_escalated'}) } catch {}`, new(true)},
		{`await tools.exec_command({cmd:'test', sandbox_permissions:'require_escalated'}) || fallback()`, new(true)},
		{"await tools.exec_command({cmd:'test', sandbox_permissions:`require_escalated`})", new(true)},
		{"await tools.exec_command({cmd:'test', sandbox_permissions:`require_${mode}`})", nil},
		{"await tools.exec_command({cmd:'test', sandbox_permissions:tag`require_escalated`})", nil},
		{`await tools.exec_command({cmd:'test', sandbox_permissions: policy})`, nil},
		{`await tools.exec_command({cmd:'test', sandbox_permissions:"require_escalated", ...opts})`, nil},
		{`await tools.exec_command({cmd:'test'}); await tools.exec_command({"sandbox_permissions":"require_escalated",cmd:'write'})`, new(true)},
	} {
		s := scriptSandbox(tc.input, "")
		if s == nil || (s.EscalationRequested == nil) != (tc.request == nil) || (tc.request != nil && *s.EscalationRequested != *tc.request) {
			t.Errorf("%s: sandbox %+v", tc.input, s)
		}
	}
}

func TestClaudeSandboxConflictingResults(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "project", "conflict.jsonl"), time.Now(),
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"a","input":{"command":"write"}}]}}`,
		`{"type":"user","sandboxed":true,"message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"first"}]}}`,
		`{"type":"user","sandboxed":false,"message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"second"}]}}`,
		`{"type":"user","sandboxed":false,"message":{"content":[{"type":"tool_result","tool_use_id":"a"},{"type":"tool_result","tool_use_id":"b"}]}}`)
	report, err := Peek(t.Context(), Roots{Claude: root}, PeekQuery{ID: "conflict", Lines: []LineRange{{1, 4}}})
	if err != nil || len(report.Events) != 5 {
		t.Fatalf("peek: %+v, %v", report, err)
	}
	for i, want := range []SandboxExecution{SandboxUnknown, SandboxInside, SandboxOutside, SandboxUnknown} {
		if got := report.Events[i].Sandbox; got == nil || got.Execution != want {
			t.Errorf("event %d: sandbox %+v, want %s", i, got, want)
		}
	}
	if report.Events[4].Sandbox != nil {
		t.Errorf("ambiguous flag leaked to unrelated result")
	}

	for _, execution := range []SandboxExecution{SandboxUnknown, SandboxInside, SandboxOutside} {
		search := Search(t.Context(), Roots{Claude: root}, Filter{}, SearchQuery{Sandbox: execution, CaptureText: &TextCapture{}})
		if execution == SandboxUnknown {
			if len(search.Sessions) != 1 || search.MatchedHits != 1 || search.Sessions[0].Hits[0].Text != `{"command":"write"}` {
				t.Errorf("want the call text after conflicting results, got %+v", search)
			}
		} else if search.MatchedHits != 0 {
			t.Errorf("conflicting results matched %s: %+v", execution, search)
		}
	}
}

func TestCaptureTextUsesLateEvidenceWithinEachCoworkScope(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "s", "g", "local_test", "audit.jsonl")
	writeTranscript(t, path, time.Now(),
		`{"type":"assistant","timestamp":"2026-08-20T12:00:00Z","message":{"content":[{"type":"tool_use","name":"Bash","id":"a","input":{"command":"main"}}]}}`,
		`{"type":"assistant","timestamp":"2026-08-20T12:00:00Z","parent_tool_use_id":"child","message":{"content":[{"type":"tool_use","name":"Bash","id":"a","input":{"command":"child"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"undated","input":{"command":"undated"}}]}}`,
		`{"type":"user","sandboxed":true,"message":{"content":[{"type":"tool_result","tool_use_id":"a"}]}}`,
		`{"type":"user","sandboxed":false,"message":{"content":[{"type":"tool_result","tool_use_id":"undated"}]}}`,
		`{"type":"user","sandboxed":false,"parent_tool_use_id":"child","message":{"content":[{"type":"tool_result","tool_use_id":"a"}]}}`)
	query := SearchQuery{Sandbox: SandboxOutside, CaptureText: &TextCapture{}}
	for _, children := range []bool{false, true} {
		filter := Filter{IncludeSubagents: children, Since: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)}
		report := Search(t.Context(), Roots{ClaudeCowork: root}, filter, query)
		if !report.Complete || len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != codeUndatedEvents {
			t.Errorf("want an undated event diagnostic, got %+v", report)
		}
		if !children {
			if report.MatchedHits != 0 {
				t.Errorf("unexpected matches without children: %+v", report)
			}
			continue
		}
		if len(report.Sessions) != 1 || report.MatchedHits != 1 {
			t.Fatalf("want just the child call, got %+v", report)
		}
		h := report.Sessions[0].Hits[0]
		if h.ParentCallID != "child" || h.CallID != "a" || h.Line != 2 || h.Text != `{"command":"child"}` || h.Sandbox == nil || h.Sandbox.Execution != SandboxOutside {
			t.Errorf("wrong child call: %+v", h)
		}
	}
}
