package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// codexAdapter reads Codex and ChatGPT Work rollouts: JSONL files, plain or
// Zstandard-compressed, whose first line is a session_meta header. Subagents
// are identified by the header's source marker or thread_source label. The
// grammar records tool failure in two places: the status of an item_completed
// command or MCP call in paginated history, and the Ok/Err union on
// mcp_tool_call_end results in legacy history. Script results carry no
// failure flag. Titles are not in a rollout; titles holds them. scriptCalls
// also yields the commands and MCP calls a script ran without failing, which
// usually repeat output the script's own result carries.
type codexAdapter struct {
	scriptCalls bool
	titles      *codexTitles
}

// codexTitleIndex is the file under a Codex home that records thread names.
const codexTitleIndex = "session_index.jsonl"

// codexTitles holds the thread names Codex appends to its title index, one
// line per naming. The last line for an ID is that session's current title.
// A nil codexTitles has no titles.
type codexTitles struct {
	byID map[string]string
	once sync.Once
	path string
}

// load reads the index once, however many roots share it. A missing index
// leaves every session untitled; an unreadable one is diagnosed.
func (t *codexTitles) load() []Diagnostic {
	if t == nil {
		return nil
	}
	var diagnostics []Diagnostic
	t.once.Do(func() {
		var err error
		t.byID, err = readCodexTitles(t.path)
		if err != nil {
			diagnostics = []Diagnostic{{Code: codeMetadataRead, Message: err.Error(), Path: t.path}}
		}
	})
	return diagnostics
}

// readCodexTitles returns the current thread name of each ID in the title
// index at path. A missing index names none.
func readCodexTitles(path string) (map[string]string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("title index %q is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	titles := make(map[string]string)
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		var entry struct {
			ID         string  `json:"id"`
			ThreadName *string `json:"thread_name"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.ID != "" && entry.ThreadName != nil {
			titles[entry.ID] = *entry.ThreadName
		}
	}
	return titles, nil
}

func (t *codexTitles) title(id string) string {
	if t == nil {
		return ""
	}
	return t.byID[id]
}

func (a codexAdapter) withScriptCalls() adapter {
	a.scriptCalls = true
	return a
}

type codexEnvelope struct {
	Payload   json.RawMessage `json:"payload"`
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
}

const codexTurnContext = "turn_context"

func mayBeCodexTurnContext(data []byte) bool {
	return bytes.Contains(data, []byte(codexTurnContext)) || bytes.Contains(data, []byte(`\u`))
}

func (a codexAdapter) discover(root string, _ bool) ([]transcript, []Diagnostic) {
	transcripts, diagnostics := walkJSONLTranscripts(root, walkRules{zstd: true})
	return transcripts, append(diagnostics, a.titles.load()...)
}

type codexWorkspace struct {
	WorkspaceRoots []string `json:"workspace_roots"`
}

type codexSessionMeta struct {
	codexOriginMetadata
	Cwd       string `json:"cwd"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
}

func (a codexAdapter) meta(t transcript, ids idFilter) describedSession {
	entry := Session{
		Harness:    HarnessCodex,
		ID:         codexFallbackID(t.path),
		ModifiedAt: t.modTime,
		Origin:     transcriptOrigin(t.subagent),
		Path:       t.path,
		Subagent:   t.subagent,
	}
	eligible := true
	var cwd string
	decoder := newCodexDecoder(a.scriptCalls)
	readFirstLine := false
	err := forEachLine(t.path, func(line int, data []byte) bool {
		readFirstLine = true
		if line > 1 && eligible && !mayBeCodexTurnContext(data) {
			return true
		}
		var envelope codexEnvelope
		if decodeRecord(data, &envelope) != nil {
			return line != 1 || ids.matches(entry.ID)
		}
		if line > 1 {
			if envelope.Type == codexTurnContext {
				var context codexWorkspace
				if decodeRecord(envelope.Payload, &context) == nil {
					entry.Projects = projectPaths(append(entry.Projects, context.WorkspaceRoots...)...)
				}
			}
			if !eligible {
				decoder.decode(envelope, event{line: line}, func(event) bool { eligible = true; return false })
			}
			return true
		}
		if envelope.Type != "session_meta" {
			return ids.matches(entry.ID)
		}
		entry.StartedAt = parseTimestamp(envelope.Timestamp)
		var payload codexSessionMeta
		if decodeRecord(envelope.Payload, &payload) != nil {
			return ids.matches(entry.ID)
		}
		var originator string
		if payload.Originator != nil && json.Unmarshal(payload.Originator, &originator) != nil {
			return ids.matches(entry.ID)
		}
		if payload.ID != "" {
			entry.ID = payload.ID
		}
		cwd = payload.Cwd
		if originator == "codex_work_desktop" {
			entry.Harness = HarnessChatGPTWork
			eligible = false
		}
		entry.Subagent = entry.Subagent || payload.subagent()
		entry.Origin = payload.sessionOrigin(entry.Subagent)
		if entry.StartedAt.IsZero() {
			entry.StartedAt = parseTimestamp(payload.Timestamp)
		}
		return ids.matches(entry.ID)
	})
	if err != nil && !readFirstLine {
		entry.ID = ""
	}
	if len(entry.Projects) == 0 {
		entry.Projects = projectPaths(cwd)
	}
	entry.Title = a.titles.title(entry.ID)
	return describedSession{eligible: eligible && ids.matches(entry.ID), err: err, session: entry}
}

// codexFallbackID derives the session UUID from a rollout filename
// (rollout-<local timestamp>-<uuid>.jsonl, optionally .zst) for headerless
// legacy files.
func codexFallbackID(path string) string {
	stem := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".zst"), ".jsonl")
	rest, found := strings.CutPrefix(stem, "rollout-")
	if timestampWidth := len("2006-01-02T15-04-05-"); found && len(rest) > timestampWidth {
		return rest[timestampWidth:]
	}
	return stem
}

func (a codexAdapter) scan(path string, visit func(event) bool) (int, error) {
	malformed := 0
	decoder := newCodexDecoder(a.scriptCalls)
	err := forEachLine(path, func(line int, data []byte) bool {
		var envelope codexEnvelope
		if decodeRecord(data, &envelope) != nil {
			malformed++
			return true
		}
		base := event{line: line, timestamp: parseTimestamp(envelope.Timestamp)}
		return decoder.decode(envelope, base, visit)
	})
	return malformed, err
}

type codexCall struct {
	name    string
	sandbox *Sandbox
}

func newCodexDecoder(scriptCalls bool) *codexDecoder {
	return &codexDecoder{scriptCalls: scriptCalls, calls: make(map[string]codexCall), policies: make(map[string]string)}
}

func (d *codexDecoder) turnPolicy(id string) string {
	if id == "" {
		return d.policy
	}
	return d.policies[id]
}

// codexDecoder shares event interpretation between inventory eligibility and search.
type codexDecoder struct {
	provenanceUserMessages bool
	scriptCalls            bool
	calls                  map[string]codexCall
	policy                 string
	policies               map[string]string
}

func (d *codexDecoder) decode(envelope codexEnvelope, base event, visit func(event) bool) bool {
	base.kind, base.origin = KindMessage, EventOrigin{Kind: EventOriginUnknown}
	switch envelope.Type {
	case codexTurnContext:
		var turn struct {
			ID     string `json:"turn_id"`
			Policy struct {
				Type string `json:"type"`
			} `json:"sandbox_policy"`
		}
		d.policy = ""
		if json.Unmarshal(envelope.Payload, &turn) == nil {
			d.policy = turn.Policy.Type
		}
		if turn.ID != "" {
			d.policies[turn.ID] = d.policy
		}
	case "response_item":
		provenance, more := d.codexResponseEvents(envelope.Payload, base, visit)
		d.provenanceUserMessages = provenance || d.provenanceUserMessages
		return more
	case "event_msg":
		return d.codexEventMessage(envelope.Payload, base, visit)
	}
	return true
}

type codexResponseItem struct {
	TurnID    string         `json:"turn_id"`
	Arguments recordedString `json:"arguments"`
	CallID    string         `json:"call_id"`
	Content   []struct {
		Text recordedString `json:"text"`
	} `json:"content"`
	Metadata struct {
		ContentItemKinds []string `json:"content_item_kinds"`
	} `json:"internal_chat_message_metadata_passthrough"`
	Input  recordedString          `json:"input"`
	Name   string                  `json:"name"`
	Output textOrBlocks[textBlock] `json:"output"`
	Role   string                  `json:"role"`
	Type   string                  `json:"type"`
}

// codexResponseEvents emits messages and tool calls from the response_item
// stream and reports whether it found provenance-tagged user content and
// whether scanning should continue.
func (d *codexDecoder) codexResponseEvents(raw json.RawMessage, base event, visit func(event) bool) (bool, bool) {
	var payload codexResponseItem
	if decodeRecord(raw, &payload) != nil {
		return false, true
	}
	switch payload.Type {
	case "message":
		parts := make([]recordedString, 0, len(payload.Content))
		for index, item := range payload.Content {
			if payload.Role == "user" && (index >= len(payload.Metadata.ContentItemKinds) || payload.Metadata.ContentItemKinds[index] != "user.text") {
				continue
			}
			if !item.Text.empty() {
				parts = append(parts, item.Text)
			}
		}
		switch payload.Role {
		case "user":
			provenance := len(payload.Metadata.ContentItemKinds) > 0
			if len(parts) != 0 {
				base.role, base.text = RoleUser, textOf(parts...)
				return provenance, visit(base)
			}
			return provenance, true
		case "assistant":
			if len(parts) != 0 {
				base.origin = EventOrigin{Kind: EventOriginAgent}
				base.role, base.text = RoleAssistant, textOf(parts...)
				return false, visit(base)
			}
		}
	case "function_call", "custom_tool_call":
		base.callID, base.kind, base.origin = payload.CallID, KindToolCall, EventOrigin{Kind: EventOriginAgent}
		base.role, base.tool = RoleTool, payload.Name
		input := payload.Arguments
		base.structured = payload.Type == "function_call"
		if input.empty() {
			input, base.structured = payload.Input, false
		}
		base.text = textOf(input)
		base.sandbox = codexSandbox(payload.Name, input, d.turnPolicy(payload.TurnID))
		if payload.CallID != "" {
			d.calls[payload.CallID] = codexCall{name: payload.Name, sandbox: base.sandbox}
		}
		return false, visit(base)
	case "function_call_output", "custom_tool_call_output":
		base.callID, base.kind, base.origin = payload.CallID, KindToolResult, EventOrigin{Kind: EventOriginTool}
		call := d.calls[payload.CallID]
		base.role, base.tool, base.sandbox = RoleTool, call.name, call.sandbox
		base.text, base.textless = flattenText(payload.Output)
		return false, visit(base)
	}
	return false, true
}

type codexEvent struct {
	CallID        string `json:"call_id"`
	TurnID        string `json:"turn_id"`
	CompletedAtMS int64  `json:"completed_at_ms"`
	Invocation    struct {
		Tool string `json:"tool"`
	} `json:"invocation"`
	Item        codexItem       `json:"item"`
	Message     recordedString  `json:"message"`
	Result      json.RawMessage `json:"result"`
	StartedAtMS int64           `json:"started_at_ms"`
	Type        string          `json:"type"`
}

// codexEventMessage emits legacy user messages, the commands and MCP calls
// of item_completed records, and mcp_tool_call_end results with their Ok/Err
// union.
func (d *codexDecoder) codexEventMessage(raw json.RawMessage, base event, visit func(event) bool) bool {
	var payload codexEvent
	if decodeRecord(raw, &payload) != nil {
		return true
	}
	switch payload.Type {
	case "task_started":
		d.policy = d.policies[payload.TurnID]
	case "user_message":
		if !d.provenanceUserMessages && !payload.Message.empty() {
			base.role, base.text = RoleUser, textOf(payload.Message)
			return visit(base)
		}
	case "item_completed":
		if payload.Item.Type == "CommandExecution" {
			base.sandbox = &Sandbox{Policy: d.turnPolicy(payload.TurnID), Execution: SandboxUnknown}
		}
		return codexItemEvents(payload.Item, payload.StartedAtMS, payload.CompletedAtMS, d.scriptCalls, base, visit)
	case "mcp_tool_call_end":
		var result map[string]json.RawMessage
		if json.Unmarshal(payload.Result, &result) != nil {
			return true
		}
		base.role, base.tool, base.text = RoleTool, payload.Invocation.Tool, eventText{value: payload.Result}
		base.callID, base.kind, base.origin = payload.CallID, KindToolResult, EventOrigin{Kind: EventOriginTool}
		base.failed = result["Err"] != nil
		return visit(base)
	}
	return true
}

// codexItem is the completed command or MCP call of an item_completed record.
type codexItem struct {
	AggregatedOutput recordedString  `json:"aggregated_output"`
	Arguments        json.RawMessage `json:"arguments"`
	Command          json.RawMessage `json:"command"`
	Error            *struct {
		Message recordedString `json:"message"`
	} `json:"error"`
	ID     string `json:"id"`
	Result struct {
		Content textOrBlocks[textBlock] `json:"content"`
	} `json:"result"`
	Status string `json:"status"`
	Tool   string `json:"tool"`
	Type   string `json:"type"`
}

// codexItemEvents emits the call and the result of a command or MCP call a
// script ran. One that did not fail usually repeats output the script result
// already carries, so it emits nothing unless scriptCalls is set. The item
// names no script call, so its own id links the two events. The call is
// timed at the recorded start and the result at the recorded completion,
// each falling back to the record's own timestamp.
func codexItemEvents(item codexItem, startedAtMS, completedAtMS int64, scriptCalls bool, base event, visit func(event) bool) bool {
	failed := item.Status == "failed"
	if !failed && !scriptCalls {
		return true
	}
	call, result := base, base
	switch item.Type {
	case "CommandExecution":
		call.text, result.text = eventText{value: item.Command}, textOf(item.AggregatedOutput)
	case "McpToolCall":
		call.text = eventText{value: item.Arguments}
		result.text, result.textless = flattenText(item.Result.Content)
		if item.Error != nil {
			result.text = textOf(item.Error.Message)
		}
	default:
		return true
	}

	call.callID, call.kind, call.origin = item.ID, KindToolCall, EventOrigin{Kind: EventOriginAgent}
	call.role, call.tool, call.structured = RoleTool, item.Tool, true
	if startedAtMS > 0 {
		call.timestamp = time.UnixMilli(startedAtMS).UTC()
	}
	if !visit(call) {
		return false
	}

	if completedAtMS > 0 {
		result.timestamp = time.UnixMilli(completedAtMS).UTC()
	}
	result.callID, result.kind, result.origin = item.ID, KindToolResult, EventOrigin{Kind: EventOriginTool}
	result.role, result.tool, result.failed = RoleTool, item.Tool, failed
	return visit(result)
}

type codexOriginMetadata struct {
	Originator   json.RawMessage `json:"originator"`
	Source       json.RawMessage `json:"source"`
	ThreadSource json.RawMessage `json:"thread_source"`
}

// subagent reports either recorded subagent marker: a source object with a
// subagent member, or the thread_source label.
func (m codexOriginMetadata) subagent() bool {
	var source map[string]json.RawMessage
	_ = json.Unmarshal(m.Source, &source)
	_, marked := source["subagent"]
	var threadSource string
	_ = json.Unmarshal(m.ThreadSource, &threadSource)
	return marked || threadSource == "subagent"
}

func (m codexOriginMetadata) sessionOrigin(subagent bool) Origin {
	origin := transcriptOrigin(subagent)
	origin.Evidence = originEvidence(map[string]json.RawMessage{
		"originator": m.Originator, "source": m.Source, "thread_source": m.ThreadSource,
	})
	if subagent {
		return origin
	}

	var source map[string]json.RawMessage
	_ = json.Unmarshal(m.Source, &source)
	if _, internal := source["internal"]; internal {
		origin.Kind = OriginAgent
		return origin
	}
	var threadSource string
	_ = json.Unmarshal(m.ThreadSource, &threadSource)
	switch threadSource {
	case "user":
		origin.Kind = OriginHuman
	case "automation":
		origin.Kind = OriginAutomation
	case "memory_consolidation":
		origin.Kind = OriginAgent
	}
	return origin
}
