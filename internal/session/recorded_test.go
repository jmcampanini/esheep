package session

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func TestRecordedStringDecodes(t *testing.T) {
	for _, test := range []struct{ recorded, want string }{
		{``, ""},
		{`""`, ""},
		{`"plain"`, "plain"},
		{`"\"\\\/\b\f\n\r\t\u0000\u00e9 plain text after \ud83d\ude80"`, "\"\\/\b\f\n\r\t\x00é plain text after 🚀"},
		{`"\ud83d|\ud83d\u0041"`, "\ufffd|\ufffdA"},
		{"\"a\xff\xe6\x97b\"", "a\ufffd\ufffd\ufffdb"},
	} {
		if got := recordedString(test.recorded).String(); got != test.want {
			t.Errorf("%s decodes to %q, want %q", test.recorded, got, test.want)
		}
	}
}

func TestRecordedNeedleRulesOutEvents(t *testing.T) {
	text := func(blocks ...string) event {
		var e event
		for _, block := range blocks {
			e.text.blocks = append(e.text.blocks, recordedString(block))
		}
		return e
	}
	input := func(value string) event {
		return event{structured: true, text: eventText{value: json.RawMessage(value)}}
	}
	arguments := func(recorded string) event { return event{structured: true, text: textOf(recordedString(recorded))} }
	for _, test := range []struct {
		name     string
		pattern  string
		event    event
		ruledOut bool
	}{
		{"absent word", "retry", text(`"a \"plain\"\n\tstring \\ here"`), true},
		{"present word", "retry", text(`"please Retry"`), false},
		{"no text", "retry", event{}, true},
		{"word in a later block", "retry", text(`"one"`, `"retry"`), false},
		{"absent from every block", "retry", text(`"re"`, `"try"`), true},
		{"match across blocks", `one\stwo`, text(`"one"`, `"two"`), false},
		{"letter as an escape", "retry", text(`"\u0072etry"`), false},
		{"unrelated escape", "retry", text(`"\u001b[0m"`), false},
		{"slash as an escape", "src/main", text(`"src\/main"`), false},
		{"slash as is", "src/main", text(`"src/main"`), false},
		{"other path", "src/main", text(`"src/other"`), true},
		{"quote", `say "hi"`, text(`"say \"hi\""`), false},
		{"quote in a branch", `say ("hi"|'yo')`, text(`"say \"hi\""`), false},
		{"backslash", `dir\\file`, text(`"dir\\file"`), false},
		{"newline", `one\ntwo`, text(`"one\ntwo"`), false},
		{"tab in a class", `one[\t|]two`, text(`"one\ttwo"`), false},
		{"nothing but a quote", `"`, text(`"plain"`), false},
		{"nothing required", "[a-z]+", text(`"123"`), false},
		{"anchored word", "^retry", text(`"plain"`), true},
		{"digits", "404", text(`"plain"`), true},
		{"folded spellings", "risk", text("\"RI\u017f\u212a\""), false},
		{"invalid UTF-8", "retry", text("\"\xff\xe2\x84\""), true},
		{"input scalar", "retry", input(`{ "command" : "retry" }`), false},
		{"input name", "retry", input(`{"retry":null}`), false},
		{"input number", "1.50", input(`[1.50]`), false},
		{"absent from input", "retry", input(`{"command":["ls","-la"], "limit" : 3}`), true},
		{"nested argument", "retry", arguments(`"{\"command\":\"retry\"}"`), false},
		{"nested argument with quotes", `say "hi"`, arguments(`"{\"command\":\"say \\\"hi\\\"\"}"`), false},
		{"nested escape", "retry", arguments(`"{\"command\":\"\\u0072etry\"}"`), false},
		{"nested escape whose backslash is an escape", "retry", arguments(`"{\"command\":\"\u005cu0072etry\"}"`), false},
		{"nested escape whose letter is an escape", "retry", arguments(`"{\"command\":\"\\\u00750072etry\"}"`), false},
		{"nested slash", "src/main", arguments(`"{\"path\":\"src\\/main\"}"`), false},
		{"absent from a nested argument", "retry", arguments(`"{\"command\":\"echo \\\"hi\\\"\\n\"}"`), true},
		{"value matched as compacted text", ":true", event{text: eventText{value: json.RawMessage(`{"Ok": true}`)}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			query := searchQuery(regexp.MustCompile("(?i)" + test.pattern))
			if got := query.recordedNeedle.rulesOut(test.event); got != test.ruledOut {
				t.Errorf("rulesOut = %v, want %v", got, test.ruledOut)
			}
			checkRecordedNeedle(t, query, test.event)
		})
	}
}

// searchQuery returns a query as Search completes it.
func searchQuery(pattern *regexp.Regexp) SearchQuery {
	return SearchQuery{Pattern: pattern, needle: newNeedle(pattern), recordedNeedle: newRecordedNeedle(pattern)}
}

// checkRecordedNeedle compares a query that may leave the event's text
// undecoded with one that always decodes it.
func checkRecordedNeedle(t *testing.T, query SearchQuery, e event) (matched bool) {
	t.Helper()
	for _, args := range [][]ArgFilter{nil, {{path: []inputStep{{key: "command"}}, value: "git"}}} {
		query.Args = args
		gotHit, gotText, got := matchEvent(e, query)
		wantHit, wantText, want := matchEvent(e, SearchQuery{Args: args, Pattern: query.Pattern})
		if got != want || gotText != wantText || !reflect.DeepEqual(gotHit, wantHit) {
			t.Fatalf("pattern %q, arguments %v, on %q:\n got %v %+v\nwant %v %+v", query.Pattern, args, e.text, got, gotHit, want, wantHit)
		}
		matched = matched || want
	}
	return matched
}

// visitRecordEvents interprets one record under every grammar.
func visitRecordEvents(data []byte, visit func(event) bool) {
	var claude claudeEnvelope
	if decodeRecord(data, &claude) == nil {
		claude.events(data, event{}, make(claudeCalls), visit)
	}
	var codex codexEnvelope
	if decodeRecord(data, &codex) == nil {
		newCodexDecoder(true).decode(codex, event{}, visit)
	}
	var pi piEnvelope
	if decodeRecord(data, &pi) == nil && pi.Type == "message" {
		piMessageEvents(pi.Message.value, event{}, visit)
	}
}

// A jsonSpeller writes strings in the many ways that JSON allows. A plain one
// escapes only what it must, as most harnesses do.
type jsonSpeller struct {
	*rand.Rand
	plain bool
}

func (s jsonSpeller) quote(text string) string {
	var b strings.Builder
	b.WriteByte('"')
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		short := strings.IndexRune("\"\\/\b\f\n\r\t", r)
		odd := !s.plain && s.IntN(12) == 0
		switch {
		case r == utf8.RuneError:
			b.WriteString(text[:size])
		case short >= 0 && !odd && (r != '/' || !s.plain && s.IntN(3) == 0):
			b.WriteString(`\` + `"\/bfnrt`[short:short+1])
		case odd || r < ' ':
			format := []string{`\u%04x`, `\u%04X`}[s.IntN(2)]
			for _, unit := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, format, unit)
			}
		default:
			b.WriteString(text[:size])
		}
		text = text[size:]
	}
	b.WriteByte('"')
	return b.String()
}

func (s jsonSpeller) text() string {
	pieces := []string{
		"git", "Git", "risk", "Key", "timeout", "src/main.go", "naïve", "123", "true", "=", " ", " ", " ", "\n", "\t", "\r", "\x01", "\x1b[0m", "\x7f",
		`"`, `\`, `/`, "é", "\u212a", "\u017f", "🚀", "\u2028", "\ufffd", "\xff", "<b>", "&&", ":", ",", "{", "}", "[", `\u0067it`, `\/`, `\n`,
	}
	var b strings.Builder
	for range s.IntN(9) {
		b.WriteString(pieces[s.IntN(len(pieces))])
	}
	return b.String()
}

func (s jsonSpeller) string() string { return s.quote(s.text()) }

func (s jsonSpeller) space() string { return []string{"", "", "", " ", "\t"}[s.IntN(5)] }

func (s jsonSpeller) value() string {
	scalar := func() string {
		return s.space() + []string{s.string(), s.string(), s.quote("git"), "true", "null", "1.50", "-2E+3"}[s.IntN(7)] + s.space()
	}
	return "{" + s.space() + s.quote("command") + s.space() + ":" + scalar() + "," + s.string() + ":[" + scalar() + "," + scalar() + "]}"
}

func (s jsonSpeller) textBlocks() string {
	return `[{"type":"text","text":` + s.string() + `},{"type":"image"},{"type":"text","text":` + s.string() + `}]`
}

// Every way that an adapter builds the text of an event.
var recordedEventShapes = []struct {
	name          string
	build         func(s jsonSpeller) string
	alwaysDecoded bool
}{
	{name: "claude prompt", build: func(s jsonSpeller) string { return `{"type":"user","message":{"content":` + s.string() + `}}` }},
	{name: "claude text", build: func(s jsonSpeller) string {
		return `{"type":"assistant","message":{"content":` + s.textBlocks() + `}}`
	}},
	{name: "claude call", build: func(s jsonSpeller) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":` + s.value() + `}]}}`
	}},
	{name: "claude result", build: func(s jsonSpeller) string {
		return `{"type":"user","message":{"content":[{"type":"tool_result","content":` + s.string() + `},{"type":"tool_result","content":` + s.textBlocks() + `}]}}`
	}},
	{name: "codex message", build: func(s jsonSpeller) string {
		return `{"type":"response_item","payload":{"type":"message","role":"assistant","content":` + s.textBlocks() + `}}`
	}},
	{name: "codex call", build: func(s jsonSpeller) string {
		return `{"type":"response_item","payload":{"type":"function_call","name":"shell","arguments":` + s.quote(s.value()) + `}}`
	}},
	{name: "codex call with malformed arguments", build: func(s jsonSpeller) string {
		return `{"type":"response_item","payload":{"type":"function_call","name":"shell","arguments":` + s.quote("{"+s.text()) + `}}`
	}},
	{name: "codex script", build: func(s jsonSpeller) string {
		return `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":` + s.string() + `}}`
	}},
	{name: "codex output", build: func(s jsonSpeller) string {
		return `{"type":"response_item","payload":{"type":"function_call_output","output":` + []string{s.string(), s.textBlocks()}[s.IntN(2)] + `}}`
	}},
	{name: "codex prompt", build: func(s jsonSpeller) string {
		return `{"type":"event_msg","payload":{"type":"user_message","message":` + s.string() + `}}`
	}},
	{name: "codex command", build: func(s jsonSpeller) string {
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":[` + s.string() + `,` + s.space() + s.string() + `],"aggregated_output":` + s.string() + `}}}`
	}},
	{name: "codex MCP call", build: func(s jsonSpeller) string {
		failure := []string{`null`, `{"message":` + s.string() + `}`}[s.IntN(2)]
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","arguments":` + s.value() + `,"result":{"content":` + s.textBlocks() + `},"error":` + failure + `}}}`
	}},
	{name: "codex MCP result", alwaysDecoded: true, build: func(s jsonSpeller) string {
		return `{"type":"event_msg","payload":{"type":"mcp_tool_call_end","result":{` + s.space() + `"Ok"` + s.space() + `:` + s.space() + s.value() + `}}}`
	}},
	{name: "pi message", build: func(s jsonSpeller) string {
		return `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":` + s.string() + `},{"type":"toolCall","arguments":` + s.value() + `}]}}`
	}},
	{name: "pi result", build: func(s jsonSpeller) string {
		return `{"type":"message","message":{"role":"toolResult","content":` + s.textBlocks() + `}}`
	}},
}

func TestRecordedNeedleKeepsEveryMatch(t *testing.T) {
	var queries []SearchQuery
	for _, source := range []string{
		"git", "risk", "key", "ss", "timeout|git", "src/main", "/", `"`, `\\`, `\\u0067`, `git"`, `"git`, `git\\`, "git\n", `git\sgit`, `git[\s"]*key`, `[/"]git`, `git("|:)`, "naïve", "é", "🚀",
		"\u2028", `\x{fffd}`, `\x1b\[0m`, "\x7f", "<b>", "&&", "123", "^git", `\bgit\b`, "git$", `\Agit\z`, "true", ":true", `":`, `,"`, `[a-z]+`, "1.50", "git.*key", "(?s)git.*key", "absent",
	} {
		queries = append(queries, searchQuery(regexp.MustCompile("(?i)"+source)))
	}
	for seed, shape := range recordedEventShapes {
		t.Run(shape.name, func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(uint64(seed), 7))
			events, matches, ruledOut := 0, 0, 0
			for range 100 {
				speller := jsonSpeller{Rand: random, plain: random.IntN(2) == 0}
				visitRecordEvents([]byte(shape.build(speller)), func(e event) bool {
					events++
					// Pieces of the text itself match across any two characters.
					text := []rune(e.text.String())
					tried := slices.Clip(queries)
					for range 4 {
						from := random.IntN(len(text) + 1)
						piece := string(text[from:min(len(text), from+1+random.IntN(8))])
						tried = append(tried, searchQuery(regexp.MustCompile("(?i)"+regexp.QuoteMeta(piece))))
					}
					for _, query := range tried {
						if checkRecordedNeedle(t, query, e) {
							matches++
						}
						if query.recordedNeedle.rulesOut(e) {
							ruledOut++
						}
					}
					return true
				})
			}
			if events < 50 || matches < events || (ruledOut < events) != shape.alwaysDecoded {
				t.Errorf("%d events gave %d matches and %d ruled out", events, matches, ruledOut)
			}
		})
	}
}

func FuzzRecordedNeedleKeepsEveryMatch(f *testing.F) {
	for seed, shape := range recordedEventShapes {
		for _, plain := range []bool{false, true} {
			speller := jsonSpeller{Rand: rand.New(rand.NewPCG(uint64(seed), 8)), plain: plain}
			f.Add("(?i)git|key", []byte(shape.build(speller)))
			f.Add(`src/m|"\s*:`, []byte(shape.build(speller)))
		}
	}
	f.Fuzz(func(t *testing.T, source string, record []byte) {
		pattern, err := regexp.Compile(source)
		if err != nil {
			t.Skip()
		}
		query := searchQuery(pattern)
		visitRecordEvents(record, func(e event) bool {
			checkRecordedNeedle(t, query, e)
			return true
		})
	})
}
