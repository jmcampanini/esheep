package session

import (
	"encoding/json/jsontext"
	"strings"
	"testing"
)

type syntheticRecord struct {
	name   string
	data   string
	decode func(data []byte) error
}

func decodeAs[T any](data []byte) error {
	var record T
	return decodeRecord(data, &record)
}

func decodeCodexAs[T any](data []byte) error {
	var envelope codexEnvelope
	if err := decodeRecord(data, &envelope); err != nil {
		return err
	}
	return decodeAs[T](envelope.Payload)
}

func quoteJSON(text string) string {
	quoted, err := jsontext.AppendQuote(nil, text)
	if err != nil {
		panic(err)
	}
	return string(quoted)
}

func repeatTo(text string, size int) string {
	return strings.Repeat(text, size/len(text)+1)[:size]
}

const (
	syntheticProse   = "The parser reads one record at a time and reports what it finds. Each step is small, and every step is checked before the next one starts.\n\n"
	syntheticCode    = "func (p *parser) next(kind string) error {\n\tif p.kind != \"end\" && kind == \"value\" {\n\t\treturn fmt.Errorf(\"unexpected %q at C:\\\\data\", kind)\n\t}\n\treturn nil\n}\n"
	syntheticConsole = "\x1b[32mok\x1b[0m  \tpackage/one\t0.31s\r\n\x1b[31mFAIL\x1b[0m\tpackage/two\t1.02s\r\n"
	syntheticUnicode = "日本語のテキストと絵文字 🚀 をまとめて読む。Größe – naïve “quotes” … done.\n"
	syntheticBase64  = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg"
)

const claudeEnvelopeTail = `,"uuid":"0b6f4a52-8a0f-4c0e-9f51-3f2f6f1f9a10","timestamp":"2026-11-20T10:00:05.123Z","userType":"external","entrypoint":"cli","cwd":"/home/example/project","sessionId":"5f0c1f7e-2f57-4c11-8d2e-7f0d5f3f2b11","version":"2.1.0","gitBranch":"main"}`

const claudeUsage = `"stop_reason":"tool_use","stop_sequence":null,"stop_details":null,"usage":{"input_tokens":3,"cache_creation_input_tokens":1874,"cache_read_input_tokens":48211,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":1874},"output_tokens":412,"service_tier":"standard","server_tool_use":{"web_search_requests":0,"web_fetch_requests":0}}`

func claudeAssistantRecord(blocks string) string {
	return `{"parentUuid":"7d2d3a51-0e8c-4b7f-a1f9-0c1f4d1b7a22","isSidechain":false,"message":{"model":"claude-example","id":"msg_01ABCDEFGHJKLMNPQRSTUVWX","type":"message","role":"assistant","content":[` +
		blocks + `],` + claudeUsage + `},"requestId":"req_011ABCDEFGHJKLMNPQRSTUVW","type":"assistant"` + claudeEnvelopeTail
}

func claudeUserRecord(content, extra string) string {
	return `{"parentUuid":"7d2d3a51-0e8c-4b7f-a1f9-0c1f4d1b7a22","isSidechain":false,"promptId":"b3a0f5c4-2f0c-4a53-9d51-6f2f6f1f9a10","type":"user","message":{"role":"user","content":` +
		content + `}` + extra + claudeEnvelopeTail
}

func claudeToolResult(output string) string {
	return claudeUserRecord(`[{"tool_use_id":"toolu_01ABCDEFGHJKLMNPQRSTUVWX","type":"tool_result","content":`+quoteJSON(output)+`,"is_error":false}]`,
		`,"toolUseResult":{"stdout":`+quoteJSON(output)+`,"stderr":"","interrupted":false,"isImage":false,"noOutputExpected":false}`)
}

func codexRecord(kind, payload string) string {
	return `{"timestamp":"2026-11-20T10:00:05.123Z","type":"` + kind + `","payload":` + payload + `}`
}

func piRecord(message string) string {
	return `{"type":"message","id":"a1b2c3d4","parentId":"d4c3b2a1","timestamp":"2026-11-20T10:00:05.123Z","message":` + message + `}`
}

func syntheticRecords() []syntheticRecord {
	hunk := `{"oldStart":12,"oldLines":7,"newStart":12,"newLines":9,"lines":[" func main() {","-\treturn","+\tif err != nil {","+\t\treturn","+\t}"," }"]}`
	deep := strings.Repeat(`{"children":[{"id":17,"visible":true},`, 200) + `null` + strings.Repeat(`]}`, 200)
	edit := `{"replace_all":false,"file_path":"/home/example/project/parser.go","old_string":` + quoteJSON(repeatTo(syntheticCode, 700)) + `,"new_string":` + quoteJSON(repeatTo(syntheticCode, 1100)) + `}`
	toolUse := `{"type":"tool_use","id":"toolu_01ABCDEFGHJKLMNPQRSTUVWX","name":"Edit","input":` + edit + `,"caller":{"type":"direct"}}`
	text := `{"type":"text","text":` + quoteJSON(repeatTo(syntheticProse, 900)) + `}`
	codexMetadata := `"internal_chat_message_metadata_passthrough":{"turn_id":"019a-turn","content_item_kinds":["user.text"]}`
	return []syntheticRecord{
		{"claude/bookkeeping", `{"type":"last-prompt","lastPrompt":"continue","sessionId":"5f0c1f7e-2f57-4c11-8d2e-7f0d5f3f2b11"}`, decodeAs[claudeEnvelope]},
		{"claude/prompt", claudeUserRecord(quoteJSON(repeatTo(syntheticProse, 400)), `,"origin":{"kind":"human"},"promptSource":"typed","permissionMode":"default"`), decodeAs[claudeEnvelope]},
		{"claude/text", claudeAssistantRecord(text), decodeAs[claudeEnvelope]},
		{"claude/tool_use", claudeAssistantRecord(toolUse), decodeAs[claudeEnvelope]},
		{"claude/tool_result", claudeToolResult(repeatTo(syntheticCode, 4000)), decodeAs[claudeEnvelope]},
		{"claude/tool_result_blocks", claudeUserRecord(`[{"tool_use_id":"toolu_01","type":"tool_result","content":[{"type":"text","text":`+quoteJSON(repeatTo(syntheticProse, 3000))+`},{"type":"image"}]}]`, ""), decodeAs[claudeEnvelope]},
		{"claude/structured_patch", claudeUserRecord(`[{"tool_use_id":"toolu_01","type":"tool_result","content":"updated"}]`, `,"toolUseResult":{"structuredPatch":[`+strings.Repeat(hunk+",", 40)+hunk+`]}`), decodeAs[claudeEnvelope]},
		{"claude/deeply_nested", claudeUserRecord(`"ok"`, `,"toolUseResult":`+deep), decodeAs[claudeEnvelope]},
		{"claude/mistyped_message", claudeUserRecord(`[{"type":"text","text":`+quoteJSON(repeatTo(syntheticProse, 2000))+`},{"type":7}]`, ""), decodeAs[claudeEnvelope]},
		{"claude/large_console_1MB", claudeToolResult(repeatTo(syntheticConsole, 400_000)), decodeAs[claudeEnvelope]},
		{"claude/large_code_1MB", claudeToolResult(repeatTo(syntheticCode, 450_000)), decodeAs[claudeEnvelope]},
		{"claude/large_unicode_256KB", claudeUserRecord(quoteJSON(strings.Repeat(syntheticUnicode, 256_000/len(syntheticUnicode))), ""), decodeAs[claudeEnvelope]},
		{"claude/large_image_512KB", claudeUserRecord(`[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"`+repeatTo(syntheticBase64, 512_000)+`"}}]`, ""), decodeAs[claudeEnvelope]},
		{"claude/metadata", claudeAssistantRecord(toolUse), decodeAs[claudeMetaRecord]},
		{"claude/repeated_content", `{"type":"assistant","message":{"content":[` + text + `],"content":[` + toolUse + `]}}`, decodeAs[claudeRepeatedContent]},
		{"cowork/tool_use", strings.TrimSuffix(claudeAssistantRecord(toolUse), "}") + `,"parent_tool_use_id":null,"_audit_timestamp":"2026-11-20T10:00:05.200Z"}`, decodeAs[coworkEnvelope]},
		{"codex/token_count", codexRecord("event_msg", `{"type":"token_count","info":{"total_token_usage":{"input_tokens":184032,"cached_input_tokens":160128,"output_tokens":4125,"reasoning_output_tokens":1920,"total_tokens":188157},"last_token_usage":{"input_tokens":21034,"cached_input_tokens":20352,"output_tokens":310,"reasoning_output_tokens":128,"total_tokens":21344},"model_context_window":272000},"rate_limits":{"primary":{"used_percent":12.0,"window_minutes":300,"resets_at":1795000000},"secondary":null}}`), decodeCodexAs[codexEvent]},
		{"codex/message", codexRecord("response_item", `{"type":"message","role":"user","content":[{"type":"input_text","text":`+quoteJSON(repeatTo(syntheticProse, 1200))+`}],`+codexMetadata+`}`), decodeCodexAs[codexResponseItem]},
		{"codex/reasoning", codexRecord("response_item", `{"type":"reasoning","summary":[],"content":null,"encrypted_content":"`+repeatTo(syntheticBase64, 1600)+`"}`), decodeCodexAs[codexResponseItem]},
		{"codex/function_call", codexRecord("response_item", `{"type":"function_call","name":"exec_command","arguments":`+quoteJSON(`{"cmd":`+quoteJSON(repeatTo(syntheticCode, 300))+`,"workdir":"/home/example/project","yield_time_ms":1000}`)+`,"call_id":"call_ABCDEFGHIJKLMNOPQRSTUVWX"}`), decodeCodexAs[codexResponseItem]},
		{"codex/function_output", codexRecord("response_item", `{"type":"function_call_output","call_id":"call_ABCDEFGHIJKLMNOPQRSTUVWX","output":`+quoteJSON(repeatTo(syntheticCode, 6000))+`}`), decodeCodexAs[codexResponseItem]},
		{"codex/item_completed", codexRecord("event_msg", `{"type":"item_completed","turn_id":"019a-turn","started_at_ms":1795000000000,"completed_at_ms":1795000001000,"item":{"type":"CommandExecution","id":"exec-1","command":["/bin/sh","-c","make test"],"status":"failed","aggregated_output":`+quoteJSON(repeatTo(syntheticConsole, 3000))+`,"exit_code":1}}`), decodeCodexAs[codexEvent]},
		{"codex/session_meta", codexRecord("session_meta", `{"id":"019a5f0c-1f7e-7f57-8c11-8d2e7f0d5f3f","timestamp":"2026-11-20T10:00:00.000Z","cwd":"/home/example/project","originator":"codex_cli_rs","cli_version":"0.150.0","source":"cli","thread_source":"user","base_instructions":{"text":`+quoteJSON(repeatTo(syntheticProse, 16000))+`}}`), decodeCodexAs[codexSessionMeta]},
		{"codex/turn_context", codexRecord("turn_context", `{"turn_id":"019a-turn","cwd":"/home/example/project","workspace_roots":["/home/example/project","/home/example/library"],"approval_policy":"on-request","sandbox_policy":{"type":"workspace-write","network_access":false},"model":"example","effort":"high"}`), decodeCodexAs[codexWorkspace]},
		{"pi/tool_call", piRecord(`{"role":"assistant","content":[{"type":"text","text":"Editing the parser."},{"type":"toolCall","id":"toolu_01","name":"edit","arguments":` + edit + `}],"provider":"example","model":"example","usage":{"input":3,"output":412,"cacheRead":48211,"cost":{"input":0.000015,"output":0.0103,"total":0.0244}},"stopReason":"toolUse"}`), decodeAs[piEnvelope]},
		{"pi/tool_result", piRecord(`{"role":"toolResult","toolCallId":"toolu_01","toolName":"bash","content":[{"type":"text","text":` + quoteJSON(repeatTo(syntheticConsole, 2500)) + `}],"isError":true}`), decodeAs[piEnvelope]},
		{"pi/metadata", piRecord(`{"role":"user","content":[` + text + `]}`), decodeAs[piMetaRecord]},
	}
}

func BenchmarkDecodeRecord(b *testing.B) {
	for _, record := range syntheticRecords() {
		b.Run(record.name, func(b *testing.B) {
			data := []byte(record.data)
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				if err := record.decode(data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
