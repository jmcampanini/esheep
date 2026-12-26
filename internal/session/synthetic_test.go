package session

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
)

// A recordShape is one kind of transcript record. The kinds, their shares, and
// their sizes follow a survey of recorded sessions, and every value is made up.
type recordShape struct {
	harness string
	name    string
	decode  func(data []byte) error
	// perMille is how many of a thousand records in the harness's transcripts
	// have this shape. Shapes that only stress the decoder have none.
	perMille int
	// sizes holds the median, 90th, and 99th percentile record sizes. A shape
	// whose size hardly varies has one.
	sizes []int
	// build returns a record of about size bytes.
	build func(g syntheticSource, size int) string
}

var errUnfit = errors.New("record does not fit its destination")

func decodeAs[T any](data []byte) error {
	index := recordIndexes.Get().(*jsonIndex)
	defer recordIndexes.Put(index)
	var record T
	if !index.parse(data).decode(&record) {
		return errUnfit
	}
	return nil
}

func decodeCodexAs[T any](data []byte) error {
	index := recordIndexes.Get().(*jsonIndex)
	defer recordIndexes.Put(index)
	var envelope codexEnvelope
	var payload T
	if !index.parse(data).decode(&envelope) || !envelope.Payload.decode(&payload) {
		return errUnfit
	}
	return nil
}

func quoteJSON(text string) string {
	quoted, err := jsontext.AppendQuote(nil, text)
	if err != nil {
		panic(err)
	}
	return string(quoted)
}

type syntheticSource struct {
	*rand.Rand
}

func newSyntheticSource(seed uint64) syntheticSource {
	return syntheticSource{rand.New(rand.NewPCG(seed, 2026))}
}

// code returns a quoted string of about size bytes that needs an escape every
// 30 bytes or so, like source code and command output.
func (g syntheticSource) code(size int) string {
	return g.quoted(size, 1, g.IntN(5) == 0)
}

// prose returns a quoted string of about size bytes that needs an escape every
// 100 bytes or so, like messages and instructions.
func (g syntheticSource) prose(size int) string {
	return g.quoted(size, 3, g.IntN(3) == 0)
}

// quoted writes runs of words between escaped characters. Most runs are only a
// few bytes, because escapes cluster, and a few are long.
func (g syntheticSource) quoted(size, stretch int, unicode bool) string {
	const words = "the parser reads each record in order and reports what it finds when a value does not fit its field so later steps can skip it safely "
	var text strings.Builder
	for escaped := 0; text.Len()+escaped < size-2; escaped++ {
		shortest := []int{0, 0, 1, 2, 4, 4, 8, 16, 16, 32, 64, 128}[g.IntN(12)]
		for run := min(stretch*(shortest+g.IntN(shortest+1)), size-2-text.Len()-escaped); run > 0; {
			from := g.IntN(len(words))
			chunk := words[from:min(len(words), from+run)]
			text.WriteString(chunk)
			run -= len(chunk)
			if unicode && g.IntN(6) == 0 {
				text.WriteString([]string{"—", "’", "é", "│", "✓", "日本", "🚀"}[g.IntN(7)])
			}
		}
		text.WriteByte("\"\"\"\"\n\n\n\n\t\t\\"[g.IntN(11)])
	}
	return quoteJSON(text.String())
}

func (g syntheticSource) token(size int) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	token := make([]byte, max(0, size))
	for i := range token {
		token[i] = alphabet[g.IntN(len(alphabet))]
	}
	return string(token)
}

func (g syntheticSource) uuid() string {
	return fmt.Sprintf("%08x-%04x-4%03x-a%03x-%012x", g.Uint32(), g.IntN(1<<16), g.IntN(1<<12), g.IntN(1<<12), g.Int64N(1<<48))
}

func (g syntheticSource) timestamp() string {
	return fmt.Sprintf("2026-11-20T%02d:%02d:%02d.%03dZ", g.IntN(24), g.IntN(60), g.IntN(60), g.IntN(1000))
}

func (g syntheticSource) claudeEnvelope() string {
	return `"uuid":"` + g.uuid() + `","timestamp":"` + g.timestamp() + `","userType":"external","entrypoint":"cli","cwd":"/home/example/code/project","sessionId":"5f0c1f7e-2f57-4c11-8d2e-7f0d5f3f2b11","version":"2.1.0","gitBranch":"main"`
}

func (g syntheticSource) claudeAssistant(blocks string) string {
	return `{"parentUuid":"` + g.uuid() + `","isSidechain":false,"message":{"model":"claude-example","id":"msg_` + g.token(24) + `","type":"message","role":"assistant","content":[` + blocks +
		`],"container":null,"stop_reason":"tool_use","stop_sequence":null,"stop_details":null,"usage":{"input_tokens":3,"cache_creation_input_tokens":` + fmt.Sprint(g.IntN(5000)) + `,"cache_read_input_tokens":` + fmt.Sprint(g.IntN(200000)) +
		`,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":1874},"output_tokens":` + fmt.Sprint(g.IntN(2000)) + `,"service_tier":"standard","server_tool_use":{"web_search_requests":0,"web_fetch_requests":0},"iterations":[{"input_tokens":3,"output_tokens":412,"type":"message"}],"speed":"standard"},"diagnostics":null,"context_management":{"applied_edits":[]}},"toolInputStreamMs":812,"apiBlockIndex":1,"requestRef":"req_` +
		g.token(24) + `","requestedModel":"claude-example","promptCacheRequested":true,"type":"assistant","effort":"high",` + g.claudeEnvelope() + `}`
}

func (g syntheticSource) claudeUser(content, extra string) string {
	return `{"parentUuid":"` + g.uuid() + `","isSidechain":false,"promptId":"` + g.uuid() + `","type":"user","message":{"role":"user","content":` + content + `},` + extra + g.claudeEnvelope() + `}`
}

func (g syntheticSource) claudeToolUse(size int) string {
	input := `{"command":` + g.code(size-1350) + `,"description":` + g.prose(60) + `}`
	return `{"type":"tool_use","id":"toolu_` + g.token(24) + `","name":"Bash","input":` + input + `,"caller":{"type":"direct"}}`
}

// claudeToolResult holds its output twice, once in the message and once beside
// it, as recorded results do.
func (g syntheticSource) claudeToolResult(size int) string {
	output := g.code((size - 900) / 2)
	return g.claudeUser(`[{"tool_use_id":"toolu_`+g.token(24)+`","type":"tool_result","content":`+output+`,"is_error":false}]`,
		`"toolUseResult":{"stdout":`+output+`,"stderr":"","interrupted":false,"isImage":false,"noOutputExpected":false},"sourceToolAssistantUUID":"`+g.uuid()+`","toolResultScreened":true,"sandboxed":true,`)
}

// claudeImage holds a screenshot in the message and, when beside is set, again
// beside it.
func (g syntheticSource) claudeImage(size int, beside bool) string {
	image, extra := g.token(size-750), ""
	if beside {
		image = image[:(size-1000)/2]
		extra = `"toolUseResult":{"type":"image","file":{"base64":"` + image + `","type":"image/png","originalSize":412000,"dimensions":{"originalWidth":2400,"originalHeight":1500,"displayWidth":1200,"displayHeight":750}}},`
	}
	return g.claudeUser(`[{"tool_use_id":"toolu_`+g.token(24)+`","type":"tool_result","content":[{"type":"image","source":{"type":"base64","data":"`+image+`","media_type":"image/png"}}]}]`, extra)
}

func (g syntheticSource) schema(size int) string {
	var tools []string
	for length := 0; length < size; {
		tool := `{"name":"tool_` + g.token(8) + `","description":` + g.prose(900) + `,"input_schema":{"type":"object","properties":{"path":{"type":"string","description":` + g.prose(80) + `},"limit":{"type":"integer","minimum":0,"maximum":2000},"all":{"type":"boolean","default":false}},"required":["path"],"additionalProperties":false}}`
		tools, length = append(tools, tool), length+len(tool)+1
	}
	return `[` + strings.Join(tools, ",") + `]`
}

func (g syntheticSource) codex(kind, payload string) string {
	return `{"timestamp":"` + g.timestamp() + `","ordinal":` + fmt.Sprint(g.IntN(5000)) + `,"type":"` + kind + `","payload":` + payload + `}`
}

const codexPassthrough = `"internal_chat_message_metadata_passthrough":{"turn_id":"019a5f0c-1f7e-7f57-8c11-8d2e7f0d5f3f","content_item_kinds":["user.text"]}`

func (g syntheticSource) codexMessage(role, block, text string) string {
	return g.codex("response_item", `{"type":"message","id":"msg_`+g.token(24)+`","role":"`+role+`","content":[{"type":"`+block+`","text":`+text+`}],`+codexPassthrough+`}`)
}

func (g syntheticSource) codexItem(item string) string {
	return g.codex("event_msg", `{"type":"item_completed","thread_id":"`+g.uuid()+`","turn_id":"`+g.uuid()+`","item":`+item+`,"started_at_ms":1795000000000,"completed_at_ms":1795000001000}`)
}

func (g syntheticSource) codexOutput(block string) string {
	return g.codex("response_item", `{"type":"custom_tool_call_output","id":"ctco_`+g.token(24)+`","call_id":"call_`+g.token(24)+`","output":[{"type":"input_text","text":"Script completed\nOutput:\n"},`+block+`],`+codexPassthrough+`}`)
}

func (g syntheticSource) tokenUsage() string {
	return fmt.Sprintf(`{"input_tokens":%d,"cached_input_tokens":%d,"cache_write_input_tokens":0,"output_tokens":%d,"reasoning_output_tokens":%d,"total_tokens":%d}`, g.IntN(300000), g.IntN(200000), g.IntN(9000), g.IntN(4000), g.IntN(310000))
}

func (g syntheticSource) pi(message string) string {
	return `{"type":"message","id":"` + g.token(8) + `","parentId":"` + g.token(8) + `","timestamp":"` + g.timestamp() + `","message":` + message + `}`
}

func (g syntheticSource) piAssistant(blocks string) string {
	return g.pi(`{"role":"assistant","content":[` + blocks + `],"api":"example-messages","provider":"example","model":"example","usage":{"input":3,"output":412,"cacheRead":48211,"cacheWrite":1874,"totalTokens":50500,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"toolUse","timestamp":1795000000000}`)
}

func (g syntheticSource) piToolCall(size int) string {
	return `{"type":"toolCall","id":"toolu_` + g.token(24) + `","name":"bash","arguments":{"command":` + g.code(size) + `}}`
}

func (g syntheticSource) piToolResult(size int) string {
	return g.pi(`{"role":"toolResult","toolCallId":"toolu_` + g.token(24) + `","toolName":"bash","content":[{"type":"text","text":` + g.code(size-290) + `}],"isError":false,"durationMs":41,"timestamp":1795000000000}`)
}

var claudeShapes = []recordShape{
	{"claude", "last_prompt", decodeAs[claudeEnvelope], 50, []int{342}, func(g syntheticSource, size int) string {
		return `{"type":"last-prompt","lastPrompt":` + g.prose(size-140) + `,"leafUuid":"` + g.uuid() + `","sessionId":"` + g.uuid() + `"}`
	}},
	{"claude", "marker", decodeAs[claudeEnvelope], 160, []int{82}, func(g syntheticSource, _ int) string {
		return `{"type":"mode","mode":"normal","sessionId":"` + g.uuid() + `"}`
	}},
	{"claude", "prompt", decodeAs[claudeEnvelope], 21, []int{951, 5083, 24386}, func(g syntheticSource, size int) string {
		return g.claudeUser(g.prose(size-525), `"origin":{"kind":"human"},"promptSource":"typed","turnOrigin":"human","permissionMode":"default",`)
	}},
	{"claude", "text", decodeAs[claudeEnvelope], 20, []int{1667, 5040, 12024}, func(g syntheticSource, size int) string {
		return g.claudeAssistant(`{"type":"text","text":` + g.prose(size-1180) + `}`)
	}},
	{"claude", "thinking", decodeAs[claudeEnvelope], 93, []int{3711, 9819, 38539}, func(g syntheticSource, size int) string {
		return g.claudeAssistant(`{"type":"thinking","thinking":"","signature":"` + g.token(size-1200) + `"}`)
	}},
	{"claude", "tool_use", decodeAs[claudeEnvelope], 160, []int{1893, 3710, 13341}, func(g syntheticSource, size int) string {
		return g.claudeAssistant(g.claudeToolUse(size))
	}},
	{"claude", "call_started", decodeAs[claudeEnvelope], 17, []int{729, 3616, 15110}, func(g syntheticSource, size int) string {
		return `{"type":"call-started","sessionId":"` + g.uuid() + `","toolUseId":"toolu_` + g.token(24) + `","name":"Bash","input":{"command":` + g.code(size-370) + `,"description":` + g.prose(60) + `},"promptUuid":"` + g.uuid() + `","lastRowUuid":"` + g.uuid() + `","timestamp":"` + g.timestamp() + `"}`
	}},
	{"claude", "tool_result", decodeAs[claudeEnvelope], 90, []int{4503, 24394, 52450}, syntheticSource.claudeToolResult},
	{"claude", "subagent_result", decodeAs[claudeEnvelope], 48, []int{4082, 24182, 55729}, func(g syntheticSource, size int) string {
		return g.claudeUser(`[{"tool_use_id":"toolu_`+g.token(24)+`","type":"tool_result","content":`+g.code(size-650)+`,"is_error":false}]`, `"agentId":"a`+g.token(16)+`",`)
	}},
	{"claude", "image_result", decodeAs[claudeEnvelope], 6, []int{550035, 1108866, 1338326}, func(g syntheticSource, size int) string {
		return g.claudeImage(size, true)
	}},
	{"claude", "subagent_image", decodeAs[claudeEnvelope], 4, []int{237329, 514673, 650982}, func(g syntheticSource, size int) string {
		return g.claudeImage(size, false)
	}},
	{"claude", "attachment", decodeAs[claudeEnvelope], 93, []int{2388, 16379, 48329}, func(g syntheticSource, size int) string {
		return `{"parentUuid":"` + g.uuid() + `","isSidechain":false,"attachment":{"type":"reminder","content":` + g.prose((size-600)/2) + `},"type":"attachment","rendered":` + g.prose((size-600)/2) + `,"renderedRole":"user",` + g.claudeEnvelope() + `}`
	}},
	{"claude", "request", decodeAs[claudeEnvelope], 128, []int{1395}, func(g syntheticSource, size int) string {
		return `{"type":"api-request","sessionId":"` + g.uuid() + `","id":"` + g.uuid() + `","timestamp":"` + g.timestamp() + `","version":"2.1.0","querySource":"main","shapeHash":"` + g.token(64) + `","params":{"model":"claude-example","max_tokens":64000,"thinking":{"type":"adaptive"},"stream":true},"keep":[0,412],"tail":["` + g.token(64) + `","` + g.token(64) + `"],"cacheControl":{"type":"ephemeral","ttl":"1h"},"requestDigest":"` + g.token(size-750) + `","thread":null,"echoWireToolInputs":false}`
	}},
	{"claude", "request_message", decodeAs[claudeEnvelope], 41, []int{3677, 23701, 950824}, func(g syntheticSource, size int) string {
		return `{"type":"api-request-blob","sessionId":"` + g.uuid() + `","hash":"` + g.token(64) + `","message":{"role":"user","content":[{"type":"text","text":` + g.prose(size-290) + `}],"output_config":{"effort":"high"}},"agentId":"a` + g.token(16) + `"}`
	}},
	{"claude", "request_shape", decodeAs[claudeEnvelope], 7, []int{33894}, func(g syntheticSource, size int) string {
		return `{"type":"api-request-shape","sessionId":"` + g.uuid() + `","shapeHash":"` + g.token(64) + `","timestamp":"` + g.timestamp() + `","version":"2.1.0","shape":{"tools":` + g.schema(size-250) + `}}`
	}},
	{"claude", "queue_operation", decodeAs[claudeEnvelope], 29, []int{398, 3961, 11826}, func(g syntheticSource, size int) string {
		return `{"type":"queue-operation","operation":"enqueue","timestamp":"` + g.timestamp() + `","sessionId":"` + g.uuid() + `","content":` + g.prose(size-160) + `}`
	}},
	{"claude", "metadata", decodeAs[claudeMetaRecord], 0, []int{4503}, syntheticSource.claudeToolResult},
	{"claude", "result_blocks", decodeAs[claudeEnvelope], 0, []int{3000}, func(g syntheticSource, size int) string {
		return g.claudeUser(`[{"tool_use_id":"toolu_1","type":"tool_result","content":[{"type":"text","text":`+g.code(size-700)+`},{"type":"image"}]}]`, "")
	}},
	{"claude", "patch", decodeAs[claudeEnvelope], 0, []int{8000}, func(g syntheticSource, size int) string {
		var lines []string
		for range (size - 500) / 42 {
			lines = append(lines, g.code(g.IntN(80)))
		}
		return g.claudeUser(`[{"tool_use_id":"toolu_1","type":"tool_result","content":"updated"}]`, `"toolUseResult":{"structuredPatch":[{"oldStart":12,"oldLines":7,"newStart":12,"newLines":9,"lines":[`+strings.Join(lines, ",")+`]}]},`)
	}},
	{"claude", "deeply_nested", decodeAs[claudeEnvelope], 0, []int{8000}, func(g syntheticSource, size int) string {
		levels := size / 45
		return g.claudeUser(`"ok"`, `"toolUseResult":`+strings.Repeat(`{"children":[{"id":17,"visible":true},`, levels)+`null`+strings.Repeat(`]}`, levels)+`,`)
	}},
	{"claude", "mistyped_block", decodeAs[claudeEnvelope], 0, []int{3000}, func(g syntheticSource, size int) string {
		return g.claudeUser(`[{"type":"text","text":`+g.prose(size-700)+`},{"type":7}]`, "")
	}},
	{"claude", "repeated_content", decodeAs[claudeEnvelope], 0, []int{3000}, func(g syntheticSource, size int) string {
		return `{"type":"assistant","message":{"content":[{"type":"text","text":` + g.prose(size/2) + `}],"content":[` + g.claudeToolUse(size/2+1050) + `]}}`
	}},
	{"claude", "large_result", decodeAs[claudeEnvelope], 0, []int{1 << 20}, syntheticSource.claudeToolResult},
	{"claude", "large_unicode", decodeAs[claudeEnvelope], 0, []int{1 << 18}, func(g syntheticSource, size int) string {
		return g.claudeUser(quoteJSON(strings.Repeat("日本語のテキストと絵文字 🚀 をまとめて読む。Größe – naïve “quotes” … done.\n", size/107)), "")
	}},
}

var codexShapes = []recordShape{
	{"codex", "message", decodeCodexAs[codexResponseItem], 35, []int{6330, 18595, 80766}, func(g syntheticSource, size int) string {
		return g.codexMessage("user", "input_text", g.code(size-400))
	}},
	{"codex", "instructions", decodeCodexAs[codexResponseItem], 45, []int{2231, 18884, 28556}, func(g syntheticSource, size int) string {
		return g.codexMessage("developer", "input_text", g.prose(size-400))
	}},
	{"codex", "reply", decodeCodexAs[codexResponseItem], 42, []int{1069, 1674, 7399}, func(g syntheticSource, size int) string {
		return g.codexMessage("assistant", "output_text", g.prose(size-400))
	}},
	{"codex", "command_item", decodeCodexAs[codexEvent], 124, []int{2526, 13435, 43205}, func(g syntheticSource, size int) string {
		return g.codexItem(`{"type":"CommandExecution","id":"exec-` + g.uuid() + `","command":["/bin/sh","-c",` + g.code(120) + `],"cwd":"/home/example/code/project","status":"failed","aggregated_output":` + g.code(size-680) + `,"exit_code":1,"duration":{"secs":0,"nanos":412000000}}`)
	}},
	{"codex", "tool_item", decodeCodexAs[codexEvent], 10, []int{4436, 51856, 84998}, func(g syntheticSource, size int) string {
		return g.codexItem(`{"type":"McpToolCall","id":"exec-` + g.uuid() + `","server":"example","tool":"lookup","arguments":{"query":"parser"},"status":"completed","result":{"content":[{"type":"text","text":` + g.code(size-520) + `}]}}`)
	}},
	{"codex", "user_item", decodeCodexAs[codexEvent], 21, []int{3954, 8791, 31486}, func(g syntheticSource, size int) string {
		return g.codexItem(`{"type":"UserMessage","id":"` + g.uuid() + `","content":[{"type":"text","text":` + g.code(size-400) + `,"text_elements":[]}]}`)
	}},
	{"codex", "agent_item", decodeCodexAs[codexEvent], 40, []int{693, 1167, 6875}, func(g syntheticSource, size int) string {
		return g.codexItem(`{"type":"AgentMessage","id":"msg_` + g.token(24) + `","content":[{"type":"Text","text":` + g.prose(size-400) + `}],"phase":"commentary"}`)
	}},
	{"codex", "reasoning_item", decodeCodexAs[codexEvent], 66, []int{395}, func(g syntheticSource, _ int) string {
		return g.codexItem(`{"type":"Reasoning","id":"rs_` + g.token(24) + `","summary_text":[],"raw_content":[],"status":"completed"}`)
	}},
	{"codex", "custom_output", decodeCodexAs[codexResponseItem], 71, []int{3547, 24010, 42941}, func(g syntheticSource, size int) string {
		return g.codexOutput(`{"type":"input_text","text":` + g.code(size-450) + `}`)
	}},
	{"codex", "image_output", decodeCodexAs[codexResponseItem], 1, []int{306614, 1171344, 2418265}, func(g syntheticSource, size int) string {
		return g.codexOutput(`{"type":"input_image","image_url":"data:image/png;base64,` + g.token(size-480) + `"}`)
	}},
	{"codex", "custom_call", decodeCodexAs[codexResponseItem], 74, []int{880, 1674, 4843}, func(g syntheticSource, size int) string {
		return g.codex("response_item", `{"type":"custom_tool_call","id":"ctc_`+g.token(24)+`","status":"completed","call_id":"call_`+g.token(24)+`","name":"exec","input":`+g.code(size-400)+`,`+codexPassthrough+`}`)
	}},
	{"codex", "function_call", decodeCodexAs[codexResponseItem], 8, []int{785}, func(g syntheticSource, size int) string {
		return g.codex("response_item", `{"type":"function_call","name":"exec_command","arguments":`+quoteJSON(`{"cmd":`+g.code(size-330)+`,"workdir":"/home/example/code/project","yield_time_ms":1000}`)+`,"call_id":"call_`+g.token(24)+`"}`)
	}},
	{"codex", "reasoning", decodeCodexAs[codexResponseItem], 70, []int{4800, 7082, 11399}, func(g syntheticSource, size int) string {
		return g.codex("response_item", `{"type":"reasoning","id":"rs_`+g.token(24)+`","summary":[],"encrypted_content":"`+g.token(size-350)+`",`+codexPassthrough+`}`)
	}},
	{"codex", "token_count", decodeCodexAs[codexEvent], 104, []int{856}, func(g syntheticSource, _ int) string {
		return g.codex("event_msg", `{"type":"token_count","info":{"total_token_usage":`+g.tokenUsage()+`,"last_token_usage":`+g.tokenUsage()+`,"model_context_window":272000},"rate_limits":{"limit_id":"example","limit_name":null,"primary":{"used_percent":12.0,"window_minutes":300,"resets_at":1795000000},"secondary":{"used_percent":41.0,"window_minutes":10080,"resets_at":1795400000},"credits":{"has_credits":false,"unlimited":false,"balance":null},"plan_type":"example","rate_limit_reached_type":null}}`)
	}},
	{"codex", "token_usage", decodeAs[codexEnvelope], 104, []int{894}, func(g syntheticSource, _ int) string {
		return g.codex("token_usage_record", `{"thread_id":"`+g.uuid()+`","turn_id":"`+g.uuid()+`","session_id":"`+g.uuid()+`","root_turn_id":"`+g.uuid()+`","response_id":"resp_`+g.token(48)+`","usage":`+g.tokenUsage()+`,"turn_token_usage":`+g.tokenUsage()+`,"thread_token_usage":`+g.tokenUsage()+`,"model":"example"}`)
	}},
	{"codex", "turn_context", decodeCodexAs[codexWorkspace], 29, []int{3824}, func(g syntheticSource, size int) string {
		return g.codex("turn_context", `{"turn_id":"`+g.uuid()+`","cwd":"/home/example/code/project","workspace_roots":["/home/example/code/project","/home/example/code/library"],"approval_policy":"on-request","sandbox_policy":{"type":"workspace-write","network_access":false},"permission_profile":{"entries":[`+strings.TrimSuffix(strings.Repeat(`{"path":"/home/example/code/project","access":"write","recursive":true},`, (size-450)/72), ",")+`]},"model":"example","effort":"high","summary":"auto"}`)
	}},
	{"codex", "world_state", decodeAs[codexEnvelope], 16, []int{506, 13582, 17204}, func(g syntheticSource, size int) string {
		return g.codex("world_state", `{"full":true,"state":{"instructions":`+g.prose(size-175)+`,"environment":{"shell":"sh","timezone":"UTC"}}}`)
	}},
	{"codex", "settings", decodeCodexAs[codexEvent], 32, []int{2414, 3720, 3880}, func(g syntheticSource, size int) string {
		return g.codex("event_msg", `{"type":"thread_settings_applied","thread_id":"`+g.uuid()+`","thread_settings":{"model":"example","model_provider_id":"example","service_tier":null,"approval_policy":"on-request","cwd":"/home/example/code/project","permission_profile":{"type":"managed","file_system":{"entries":[`+strings.TrimSuffix(strings.Repeat(`{"path":"/home/example/code/project","access":"write","recursive":true},`, max(1, (size-520)/72)), ",")+`]},"network":"restricted"},"reasoning_effort":"high","collaboration_mode":{"mode":"default","settings":{"model":"example"}}}}`)
	}},
	{"codex", "task_started", decodeCodexAs[codexEvent], 29, []int{541}, func(g syntheticSource, _ int) string {
		return g.codex("event_msg", `{"type":"task_started","turn_id":"`+g.uuid()+`","root_turn_id":"`+g.uuid()+`","started_at":1795000000,"model_context_window":272000,"collaboration_mode_kind":"default","trace_id":"`+g.token(32)+`","workspace_roots":["/home/example/code/project","/home/example/code/library"],"permission_profile":{"type":"managed","network":"restricted"}}`)
	}},
	{"codex", "task_complete", decodeCodexAs[codexEvent], 28, []int{592, 1973, 8313}, func(g syntheticSource, size int) string {
		return g.codex("event_msg", `{"type":"task_complete","turn_id":"`+g.uuid()+`","root_turn_id":"`+g.uuid()+`","last_agent_message":`+g.prose(size-320)+`,"started_at":1795000000,"completed_at":1795000060,"duration_ms":60412,"time_to_first_token_ms":2140}`)
	}},
	{"codex", "tools", decodeCodexAs[codexResponseItem], 6, []int{28728, 35164, 35351}, func(g syntheticSource, size int) string {
		return g.codex("response_item", `{"type":"additional_tools","id":"at_`+g.token(24)+`","role":"developer","tools":`+g.schema(size-600)+`}`)
	}},
	{"codex", "session_meta", decodeCodexAs[codexSessionMeta], 6, []int{19671, 28479, 28896}, func(g syntheticSource, size int) string {
		return g.codex("session_meta", `{"session_id":"`+g.uuid()+`","id":"`+g.uuid()+`","timestamp":"`+g.timestamp()+`","cwd":"/home/example/code/project","originator":"codex_cli_rs","cli_version":"0.150.0","source":"cli","thread_source":"user","model_provider":"example","base_instructions":{"text":`+g.prose(size-500)+`}}`)
	}},
}

var piShapes = []recordShape{
	{"pi", "session", decodeAs[piEnvelope], 119, []int{271}, func(g syntheticSource, _ int) string {
		return `{"type":"session","version":3,"id":"` + g.uuid() + `","timestamp":"` + g.timestamp() + `","cwd":"/home/example/code/project","parentSession":"/home/example/.pi/agent/sessions/project/` + g.uuid() + `.jsonl"}`
	}},
	{"pi", "model_change", decodeAs[piEnvelope], 64, []int{146}, func(g syntheticSource, _ int) string {
		return `{"type":"model_change","id":"` + g.token(8) + `","parentId":"` + g.token(8) + `","timestamp":"` + g.timestamp() + `","provider":"example","modelId":"example"}`
	}},
	{"pi", "tool_result", decodeAs[piEnvelope], 324, []int{485, 3180, 27868}, syntheticSource.piToolResult},
	{"pi", "system", decodeAs[piEnvelope], 17, []int{14052, 41527, 41829}, func(g syntheticSource, size int) string {
		return g.pi(`{"role":"system","content":` + g.prose(size-190) + `,"timestamp":1795000000000}`)
	}},
	{"pi", "tool_call", decodeAs[piEnvelope], 177, []int{551, 1151, 1839}, func(g syntheticSource, size int) string {
		return g.piAssistant(g.piToolCall(size - 530))
	}},
	{"pi", "thinking_call", decodeAs[piEnvelope], 45, []int{4541, 7834, 13363}, func(g syntheticSource, size int) string {
		return g.piAssistant(`{"type":"thinking","thinking":` + g.prose(size/3) + `,"thinkingSignature":"` + g.token(size/3) + `"},` + g.piToolCall(size/3-580))
	}},
	{"pi", "text", decodeAs[piEnvelope], 42, []int{984, 2055, 5894}, func(g syntheticSource, size int) string {
		return g.piAssistant(`{"type":"text","text":` + g.prose(size-460) + `}`)
	}},
	{"pi", "prompt", decodeAs[piEnvelope], 156, []int{352, 963, 5839}, func(g syntheticSource, size int) string {
		return g.pi(`{"role":"user","content":[{"type":"text","text":` + g.prose(size-170) + `}],"timestamp":1795000000000}`)
	}},
	{"pi", "custom", decodeAs[piEnvelope], 51, []int{303, 844, 1133}, func(g syntheticSource, size int) string {
		return `{"type":"custom","customType":"example-state","data":{"enabled":true,"scope":"session","count":` + fmt.Sprint(g.IntN(1000)) + `,"digest":"` + g.token(size-210) + `"},"id":"` + g.token(8) + `","parentId":"` + g.token(8) + `","timestamp":"` + g.timestamp() + `"}`
	}},
	{"pi", "metadata", decodeAs[piMetaRecord], 0, []int{3180}, syntheticSource.piToolResult},
}

// coworkShapes are the Claude conversation shapes as an audit log records them.
func coworkShapes() []recordShape {
	var shapes []recordShape
	for _, shape := range claudeShapes {
		switch shape.name {
		case "prompt", "text", "thinking", "tool_use", "tool_result":
			build := shape.build
			shape.harness, shape.decode = "cowork", decodeAs[coworkEnvelope]
			shape.build = func(g syntheticSource, size int) string {
				return strings.TrimSuffix(build(g, size-90), "}") + `,"parent_tool_use_id":null,"_audit_timestamp":"` + g.timestamp() + `"}`
			}
			shapes = append(shapes, shape)
		}
	}
	return shapes
}

func recordShapes() []recordShape {
	return slices.Concat(claudeShapes, coworkShapes(), codexShapes, piShapes)
}

// syntheticTranscript returns records that occur, vary in size, and follow each
// other as they do in one harness's transcripts.
func syntheticTranscript(harness string, seed uint64) []string {
	const recordsPerMille = 2
	g := newSyntheticSource(seed)
	var records []string
	for _, shape := range recordShapes() {
		if shape.harness != harness {
			continue
		}
		for range shape.perMille * recordsPerMille {
			records = append(records, shape.build(g, shape.drawSize(g)))
		}
	}
	g.Shuffle(len(records), func(i, j int) { records[i], records[j] = records[j], records[i] })
	return records
}

func (s recordShape) drawSize(g syntheticSource) int {
	if len(s.sizes) == 1 {
		return s.sizes[0]
	}
	median, high, top := s.sizes[0], s.sizes[1], s.sizes[2]
	switch rank := g.Float64(); {
	case rank < .5:
		return median/2 + g.IntN(median/2+1)
	case rank < .9:
		return sizeBetween(median, high, (rank-.5)/.4)
	default:
		return sizeBetween(high, top, (rank-.9)/.1)
	}
}

// sizeBetween grows geometrically from low to high, because few records come
// near the largest size.
func sizeBetween(low, high int, share float64) int {
	return int(float64(low) * math.Pow(float64(high)/float64(low), share))
}
