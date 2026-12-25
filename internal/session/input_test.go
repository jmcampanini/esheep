package session

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func toolQuery(t *testing.T, request RequestQuery) SearchQuery {
	t.Helper()
	_, query, err := ResolveSearch(RequestFilter{ArchiveState: "all"}, request)
	if err != nil {
		t.Fatalf("ResolveSearch(%+v): %v", request, err)
	}
	return query
}

// claudeCallLine records one tool call whose input is the given JSON.
func claudeCallLine(tool, input string) string {
	return `{"type":"assistant","timestamp":"2026-11-20T10:00:05Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"` + tool + `","input":` + input + `}]}}`
}

func hitLines(report SearchReport) []int {
	var lines []int
	for _, match := range report.Sessions {
		for _, hit := range match.Hits {
			lines = append(lines, hit.Line)
		}
	}
	return lines
}

func TestSearchDecodesToolInputAcrossGrammars(t *testing.T) {
	const codexHeader = `{"type":"session_meta","payload":{"id":"calls"}}`
	const workHeader = `{"type":"session_meta","payload":{"id":"calls","originator":"codex_work_desktop"}}`
	const functionCall = `{"type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"c","arguments":"{\"command\":[\"bash\",\"-lc\",\"cd /work\\ngit status\"]}"}}`
	for _, test := range []struct {
		name  string
		file  string
		roots func(root string) Roots
		lines []string
		arg   string
	}{
		{
			name: "claude", file: "project/calls.jsonl", arg: "command=cd /work\ngit status",
			roots: func(root string) Roots { return Roots{Claude: root} },
			lines: []string{claudeCallLine("Bash", `{"command":"cd /work\ngit status"}`)},
		},
		{
			name: "cowork", file: "scope/group/local_calls/audit.jsonl", arg: "command=cd /work\ngit status",
			roots: func(root string) Roots { return Roots{ClaudeCowork: root} },
			lines: []string{claudeCallLine("Bash", `{"command":"cd /work\ngit status"}`)},
		},
		{
			name: "codex function call", file: "calls.jsonl", arg: "command[2]=cd /work\ngit status",
			roots: func(root string) Roots { return Roots{CodexSessions: root} },
			lines: []string{codexHeader, functionCall},
		},
		{
			name: "chatgpt work function call", file: "calls.jsonl", arg: "command[2]=cd /work\ngit status",
			roots: func(root string) Roots { return Roots{CodexSessions: root} },
			lines: []string{workHeader, functionCall},
		},
		{
			name: "codex command", file: "calls.jsonl", arg: "[2]=cd /work\ngit status",
			roots: func(root string) Roots { return Roots{CodexSessions: root} },
			lines: []string{codexHeader, `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"c","command":["bash","-lc","cd /work\ngit status"],"status":"completed","aggregated_output":"clean"}}}`},
		},
		{
			name: "codex command string", file: "calls.jsonl",
			roots: func(root string) Roots { return Roots{CodexSessions: root} },
			lines: []string{codexHeader, `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","id":"c","command":"cd /work\ngit status","status":"completed","aggregated_output":"clean"}}}`},
		},
		{
			name: "codex MCP call", file: "calls.jsonl", arg: "script=cd /work\ngit status",
			roots: func(root string) Roots { return Roots{CodexSessions: root} },
			lines: []string{codexHeader, `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"c","tool":"run","arguments":{"script":"cd /work\ngit status"},"status":"completed","result":{"content":[{"type":"text","text":"clean"}]}}}}`},
		},
		{
			name: "pi", file: "project/calls.jsonl", arg: "command=cd /work\ngit status",
			roots: func(root string) Roots { return Roots{Pi: root} },
			lines: []string{`{"type":"session","id":"calls"}`, `{"type":"message","message":{"role":"assistant","content":[{"type":"toolCall","id":"c","name":"bash","arguments":{"command":"cd /work\ngit status"}}]}}`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			writeTranscript(t, filepath.Join(root, filepath.FromSlash(test.file)), time.Now(), test.lines...)
			for _, request := range []RequestQuery{
				{Pattern: `\bgit status`, ScriptCalls: true},
				{Pattern: `(?m)^GIT status$`, ScriptCalls: true},
				{Args: []string{test.arg}, ScriptCalls: true},
			} {
				if request.Args != nil && test.arg == "" {
					continue
				}
				report := Search(t.Context(), test.roots(root), Filter{}, toolQuery(t, request))

				if !report.Complete || report.MatchedHits != 1 || len(report.Sessions) != 1 {
					t.Fatalf("search %+v = %+v, want one hit", request, report)
				}
				hit := report.Sessions[0].Hits[0]
				if hit.Kind != KindToolCall || hit.Line != len(test.lines) {
					t.Errorf("search %+v hit = %+v, want the call on line %d", request, hit, len(test.lines))
				}
				if request.Pattern != "" && hit.Excerpt != "cd /work git status" {
					t.Errorf("excerpt = %q, want the decoded command", hit.Excerpt)
				}
			}
		})
	}
}

func TestPatternMatchesOneNameOrValueAtATime(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "project", "session.jsonl"), time.Now(),
		claudeCallLine("Deploy", `{"target_env":"staging","steps":[{"label":"say \"go\" caf\u00e9"},["deep needle"]],"count":1.50,"force":true,"note":null}`),
		claudeCallLine("Status", `{}`))
	for _, test := range []struct {
		pattern string
		excerpt string
	}{
		{pattern: `^target_ENV$`, excerpt: "target_env"},
		{pattern: `^staging$`, excerpt: "staging"},
		{pattern: `^label$`, excerpt: "label"},
		{pattern: `say "go" café`, excerpt: `say "go" café`},
		{pattern: `needle`, excerpt: "deep needle"},
		{pattern: `^1\.50$`, excerpt: "1.50"},
		{pattern: `^true$`, excerpt: "true"},
		{pattern: `staging|target|needle`, excerpt: "staging"},
		{pattern: `.`, excerpt: "staging"},
		{pattern: `target_env.*staging`},
		{pattern: `staging.*needle`},
		{pattern: `null`},
		{pattern: `[{:]`},
	} {
		t.Run(test.pattern, func(t *testing.T) {
			report := Search(t.Context(), Roots{Claude: root}, Filter{}, toolQuery(t, RequestQuery{Pattern: test.pattern}))

			if test.excerpt == "" {
				if report.MatchedHits != 0 {
					t.Errorf("hits = %+v, want none", report.Sessions)
				}
				return
			}
			if report.MatchedHits != 1 {
				t.Fatalf("matched hits = %d, want 1", report.MatchedHits)
			}
			if got := report.Sessions[0].Hits[0].Excerpt; got != test.excerpt {
				t.Errorf("excerpt = %q, want %q", got, test.excerpt)
			}
		})
	}
}

func TestExcerptWindowsTheMatchedValue(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "project", "session.jsonl"), time.Now(),
		claudeCallLine("Bash", `{"description":"check","command":"`+strings.Repeat("true\\n", 100)+`git status\n`+strings.Repeat("true\\n", 100)+`"}`))

	report := Search(t.Context(), Roots{Claude: root}, Filter{}, toolQuery(t, RequestQuery{Pattern: `\bgit status`}))

	if report.MatchedHits != 1 {
		t.Fatalf("matched hits = %d, want 1", report.MatchedHits)
	}
	want := "…" + strings.Repeat("true ", 8) + "git status" + strings.Repeat(" true", 22) + "…"
	if got := report.Sessions[0].Hits[0].Excerpt; got != want {
		t.Errorf("excerpt = %q, want %q", got, want)
	}
}

func TestArgSelectsCallsByExactScalar(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "project", "session.jsonl"), time.Now(),
		claudeCallLine("Skill", `{"skill":"pr-loop","args":"a=b"}`),
		claudeCallLine("Skill", `{"skill":"PR-loop","args":""}`),
		claudeCallLine("Launch", `{"skill":"pr-loop","args":"other"}`),
		claudeCallLine("Bash", `{"command":"echo '{\"skill\":\"pr-loop\"}'"}`),
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"{\"skill\":\"pr-loop\"}"}]}}`,
		claudeCallLine("Batch", `{"count":3,"items":[{"name":"first"},{"name":"second"}],"a.b":{"c":true},"0":"zero","say \"hi\"\\":"x"}`),
		claudeCallLine("Batch", `{"count":"3","items":{"0":{"name":"first"}},"a":{"b":{"c":true}},"note":null}`),
		claudeCallLine("Batch", `{"count":3.0,"nested":{"skill":"pr-loop"}}`))
	for _, test := range []struct {
		name  string
		query RequestQuery
		want  []int
	}{
		{name: "exact and case-sensitive", query: RequestQuery{Args: []string{"skill=pr-loop"}}, want: []int{1, 3}},
		{name: "not a substring", query: RequestQuery{Args: []string{"skill=pr"}}},
		{name: "with a tool", query: RequestQuery{Args: []string{"skill=pr-loop"}, Tool: "Skill"}, want: []int{1}},
		{name: "with the tool role", query: RequestQuery{Args: []string{"skill=PR-loop"}, Roles: []string{"tool"}}, want: []int{2}},
		{name: "repeats hold on one call", query: RequestQuery{Args: []string{"skill=pr-loop", "args=other"}}, want: []int{3}},
		{name: "repeats held by different calls", query: RequestQuery{Args: []string{"skill=PR-loop", "args=other"}}},
		{name: "repeats of one path", query: RequestQuery{Args: []string{"skill=pr-loop", "skill=PR-loop"}}},
		{name: "with a pattern on the same call", query: RequestQuery{Args: []string{"skill=pr-loop"}, Pattern: "^other$"}, want: []int{3}},
		{name: "with a pattern only another call matches", query: RequestQuery{Args: []string{"skill=PR-loop"}, Pattern: "^other$"}},
		{name: "value containing an equals sign", query: RequestQuery{Args: []string{"args=a=b"}}, want: []int{1}},
		{name: "empty value", query: RequestQuery{Args: []string{"args="}}, want: []int{2}},
		{name: "number and string alike", query: RequestQuery{Args: []string{"count=3"}}, want: []int{6, 7}},
		{name: "number as recorded", query: RequestQuery{Args: []string{"count=3.0"}}, want: []int{8}},
		{name: "array index", query: RequestQuery{Args: []string{"items[0].name=first"}}, want: []int{6}},
		{name: "second array index", query: RequestQuery{Args: []string{"items[1].name=second"}}, want: []int{6}},
		{name: "digits are a key", query: RequestQuery{Args: []string{"items.0.name=first"}}, want: []int{7}},
		{name: "digits are a root key", query: RequestQuery{Args: []string{"0=zero"}}, want: []int{6}},
		{name: "quoted key", query: RequestQuery{Args: []string{`"a.b".c=true`}}, want: []int{6}},
		{name: "escaped quoted key", query: RequestQuery{Args: []string{`"say \"hi\"\\"=x`}}, want: []int{6}},
		{name: "dotted keys", query: RequestQuery{Args: []string{"a.b.c=true"}}, want: []int{7}},
		{name: "nested path", query: RequestQuery{Args: []string{"nested.skill=pr-loop"}}, want: []int{8}},
		{name: "missing path", query: RequestQuery{Args: []string{"missing="}}},
		{name: "null", query: RequestQuery{Args: []string{"note=null"}}},
		{name: "object", query: RequestQuery{Args: []string{`nested={"skill":"pr-loop"}`}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := Search(t.Context(), Roots{Claude: root}, Filter{}, toolQuery(t, test.query))

			if got := hitLines(report); !slices.Equal(got, test.want) {
				t.Errorf("hits on lines %v, want %v", got, test.want)
			}
		})
	}
}

func TestPlainTextInputIsNotParsedAsJSON(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "calls.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"calls"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"{\"skill\":\"pr-loop\",\"cmd\":\"cd /work\\ngit status\"}"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"const call = {\"skill\":\"pr-loop\"}\ngit()"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"skill\":\"pr-loop\",\"cmd\":\"cut"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"skill\":\"pr-loop\"}"}}`)
	for _, test := range []struct {
		name  string
		query RequestQuery
		want  []int
	}{
		{name: "argument filter", query: RequestQuery{Args: []string{"skill=pr-loop"}}, want: []int{5}},
		{name: "pattern across a script's text", query: RequestQuery{Pattern: `"skill":"pr-loop"`}, want: []int{2, 3, 4}},
		{name: "pattern after a script's own newline", query: RequestQuery{Pattern: `\bgit`}, want: []int{3}},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := Search(t.Context(), Roots{CodexSessions: root}, Filter{}, toolQuery(t, test.query))

			if got := hitLines(report); !slices.Equal(got, test.want) {
				t.Errorf("hits on lines %v, want %v", got, test.want)
			}
		})
	}
}

func TestFullTextKeepsStructuredInputIntact(t *testing.T) {
	root := t.TempDir()
	want := `{"command":"cd /work\ngit status","mode":"fast"}`
	for _, name := range []string{"a", "b"} {
		writeTranscript(t, filepath.Join(root, "project", name+".jsonl"), time.Now(),
			claudeCallLine("Bash", `{ "command": "cd /work\ngit status", "mode": "fast" }`),
			claudeCallLine("Bash", `{"command":"git status","mode":"slow"}`),
			claudeCallLine("Bash", `{"command":"git log","mode":"fast"}`),
			claudeCallLine("Bash", `{ "command": "cd /work\ngit status", "mode": "fast" }`))
	}
	roots := Roots{Claude: root}
	for _, test := range []struct {
		name    string
		request RequestQuery
		excerpt string
	}{
		{name: "pattern", request: RequestQuery{Pattern: `(?m)/work$`}, excerpt: "cd /work git status"},
		{name: "argument", request: RequestQuery{Args: []string{"command=cd /work\ngit status"}}, excerpt: want},
		{name: "both", request: RequestQuery{Args: []string{"mode=fast"}, Pattern: `\bgit status`}, excerpt: "cd /work git status"},
	} {
		t.Run(test.name, func(t *testing.T) {
			query := toolQuery(t, test.request)

			first := searchPageText(roots, query, Page{HitLimit: 1, Limit: 1}, 0)
			if !first.Complete || first.MatchedSessions != 2 || first.MatchedHits != 4 || len(first.Sessions) != 1 || !first.HasMore {
				t.Fatalf("first page = %+v, want one of two sessions and four hits in all", first)
			}
			cursor, err := ParseCursor(*first.NextCursor)
			if err != nil {
				t.Fatal(err)
			}
			second := searchPageText(roots, query, Page{After: cursor, FromEnd: true, HitLimit: 1, Limit: 1}, 0)
			query.CaptureText = &TextCapture{}
			all := Search(t.Context(), roots, Filter{}, query)

			if second.HasMore || len(second.Sessions) != 1 || second.Sessions[0].Path == first.Sessions[0].Path {
				t.Fatalf("second page = %+v, want the other session last", second)
			}
			for _, page := range []SearchReport{first, second} {
				if match := page.Sessions[0]; match.MatchedHits != 2 || match.OmittedHits != 1 {
					t.Errorf("page matched %d hits and omitted %d, want 2 and 1", match.MatchedHits, match.OmittedHits)
				}
			}
			for _, expected := range []struct {
				name   string
				report SearchReport
				lines  []int
			}{
				{name: "first page", report: first, lines: []int{1}},
				{name: "second page from the end", report: second, lines: []int{4}},
				{name: "all", report: all, lines: []int{1, 4, 1, 4}},
			} {
				if got := hitLines(expected.report); !expected.report.Complete || !slices.Equal(got, expected.lines) {
					t.Errorf("%s hits on lines %v, want %v", expected.name, got, expected.lines)
				}
				for _, match := range expected.report.Sessions {
					for _, hit := range match.Hits {
						if hit.Text != want || hit.Excerpt != test.excerpt {
							t.Errorf("%s hit = text %q, excerpt %q; want %q and %q", expected.name, hit.Text, hit.Excerpt, want, test.excerpt)
						}
					}
				}
			}
		})
	}
}
