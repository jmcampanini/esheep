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
	Payload   jsonValue `json:"payload"`
	Timestamp jsonText  `json:"timestamp"`
	Type      jsonText  `json:"type"`
}

func (a codexAdapter) discover(root string, _ bool) ([]transcript, []Diagnostic) {
	transcripts, diagnostics := walkJSONLTranscripts(root, walkRules{zstd: true})
	return transcripts, append(diagnostics, a.titles.load()...)
}

type codexWorkspace struct {
	WorkspaceRoots []jsonText `json:"workspace_roots"`
}

type codexSessionMeta struct {
	codexOriginMetadata
	Cwd       jsonText `json:"cwd"`
	ID        jsonText `json:"id"`
	Timestamp jsonText `json:"timestamp"`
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
	err := forEachRecord(t.path, func(line int, record jsonValue) bool {
		readFirstLine = true
		var envelope codexEnvelope
		if !record.decode(&envelope) {
			return line != 1 || ids.matches(entry.ID)
		}
		if line > 1 {
			if envelope.Type.String() == "turn_context" {
				paths := entry.Projects
				for _, root := range decodeNested[codexWorkspace](envelope.Payload).WorkspaceRoots {
					paths = append(paths, root.String())
				}
				entry.Projects = projectPaths(paths...)
			}
			if !eligible {
				decoder.decode(envelope, event{line: line}, func(event) bool { eligible = true; return false })
			}
			return true
		}
		if envelope.Type.String() != "session_meta" {
			return ids.matches(entry.ID)
		}
		entry.StartedAt = parseTimestamp(envelope.Timestamp)
		var payload codexSessionMeta
		if !envelope.Payload.decode(&payload) {
			return ids.matches(entry.ID)
		}
		var originator string
		if payload.Originator != nil && json.Unmarshal(payload.Originator, &originator) != nil {
			return ids.matches(entry.ID)
		}
		if !payload.ID.empty() {
			entry.ID = payload.ID.String()
		}
		cwd = payload.Cwd.String()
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
	err := forEachRecord(path, func(line int, record jsonValue) bool {
		var envelope codexEnvelope
		if !record.decode(&envelope) {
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
	switch envelope.Type.String() {
	case "turn_context":
		var turn struct {
			ID     string `json:"turn_id"`
			Policy struct {
				Type string `json:"type"`
			} `json:"sandbox_policy"`
		}
		d.policy = ""
		if json.Unmarshal(envelope.Payload.raw(), &turn) == nil {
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
	TurnID    jsonText `json:"turn_id"`
	Arguments jsonText `json:"arguments"`
	CallID    jsonText `json:"call_id"`
	Content   []struct {
		Text jsonText `json:"text"`
	} `json:"content"`
	Metadata struct {
		ContentItemKinds []jsonText `json:"content_item_kinds"`
	} `json:"internal_chat_message_metadata_passthrough"`
	Input  jsonText  `json:"input"`
	Name   jsonText  `json:"name"`
	Output jsonValue `json:"output"`
	Role   jsonText  `json:"role"`
	Type   jsonText  `json:"type"`
}

// codexResponseEvents emits messages and tool calls from the response_item
// stream and reports whether it found provenance-tagged user content and
// whether scanning should continue.
func (d *codexDecoder) codexResponseEvents(item jsonValue, base event, visit func(event) bool) (bool, bool) {
	var payload codexResponseItem
	if !item.decode(&payload) {
		return false, true
	}
	switch kind := payload.Type.String(); kind {
	case "message":
		role := payload.Role.String()
		if role != "user" && role != "assistant" {
			return false, true
		}
		kinds := payload.Metadata.ContentItemKinds
		parts := make([]jsonText, 0, len(payload.Content))
		for index, item := range payload.Content {
			if role == "user" && (index >= len(kinds) || kinds[index].String() != "user.text") {
				continue
			}
			if !item.Text.empty() {
				parts = append(parts, item.Text)
			}
		}
		provenance := role == "user" && len(kinds) > 0
		if len(parts) == 0 {
			return provenance, true
		}
		base.role, base.recorded = RoleUser, joinText(parts)
		if role == "assistant" {
			base.origin, base.role = EventOrigin{Kind: EventOriginAgent}, RoleAssistant
		}
		return provenance, visit(base)
	case "function_call", "custom_tool_call":
		base.callID, base.kind, base.origin = payload.CallID.String(), KindToolCall, EventOrigin{Kind: EventOriginAgent}
		base.role, base.tool = RoleTool, payload.Name.String()
		input := payload.Arguments
		base.structured = kind == "function_call"
		if input.empty() {
			input, base.structured = payload.Input, false
		}
		base.recorded = input
		base.sandbox = codexSandbox(base.tool, input, d.turnPolicy(payload.TurnID.String()))
		if base.callID != "" {
			d.calls[base.callID] = codexCall{name: base.tool, sandbox: base.sandbox}
		}
		return false, visit(base)
	case "function_call_output", "custom_tool_call_output":
		base.callID, base.kind, base.origin = payload.CallID.String(), KindToolResult, EventOrigin{Kind: EventOriginTool}
		call := d.calls[base.callID]
		base.role, base.tool, base.sandbox = RoleTool, call.name, call.sandbox
		base.recorded, base.textless = flattenText(payload.Output)
		return false, visit(base)
	}
	return false, true
}

type codexEvent struct {
	CallID        jsonText `json:"call_id"`
	TurnID        jsonText `json:"turn_id"`
	CompletedAtMS int64    `json:"completed_at_ms"`
	Invocation    struct {
		Tool jsonText `json:"tool"`
	} `json:"invocation"`
	Item        codexItem `json:"item"`
	Message     jsonText  `json:"message"`
	Result      jsonValue `json:"result"`
	StartedAtMS int64     `json:"started_at_ms"`
	Type        jsonText  `json:"type"`
}

// codexEventMessage emits legacy user messages, the commands and MCP calls
// of item_completed records, and mcp_tool_call_end results with their Ok/Err
// union.
func (d *codexDecoder) codexEventMessage(message jsonValue, base event, visit func(event) bool) bool {
	var payload codexEvent
	if !message.decode(&payload) {
		return true
	}
	switch payload.Type.String() {
	case "task_started":
		d.policy = d.policies[payload.TurnID.String()]
	case "user_message":
		if !d.provenanceUserMessages && !payload.Message.empty() {
			base.role, base.recorded = RoleUser, payload.Message
			return visit(base)
		}
	case "item_completed":
		if payload.Item.Type.String() == "CommandExecution" {
			base.sandbox = &Sandbox{Policy: d.turnPolicy(payload.TurnID.String()), Execution: SandboxUnknown}
		}
		return codexItemEvents(payload.Item, payload.StartedAtMS, payload.CompletedAtMS, d.scriptCalls, base, visit)
	case "mcp_tool_call_end":
		var result map[string]json.RawMessage
		if json.Unmarshal(payload.Result.raw(), &result) != nil {
			return true
		}
		base.role, base.tool, base.recorded = RoleTool, payload.Invocation.Tool.String(), jsonLine(payload.Result)
		base.callID, base.kind, base.origin = payload.CallID.String(), KindToolResult, EventOrigin{Kind: EventOriginTool}
		base.failed = result["Err"] != nil
		return visit(base)
	}
	return true
}

// codexItem is the completed command or MCP call of an item_completed record.
type codexItem struct {
	AggregatedOutput jsonText  `json:"aggregated_output"`
	Arguments        jsonValue `json:"arguments"`
	Command          jsonValue `json:"command"`
	Error            *struct {
		Message jsonText `json:"message"`
	} `json:"error"`
	ID     jsonText `json:"id"`
	Result struct {
		Content jsonValue `json:"content"`
	} `json:"result"`
	Status jsonText `json:"status"`
	Tool   jsonText `json:"tool"`
	Type   jsonText `json:"type"`
}

// codexItemEvents emits the call and the result of a command or MCP call a
// script ran. One that did not fail usually repeats output the script result
// already carries, so it emits nothing unless scriptCalls is set. The item
// names no script call, so its own id links the two events. The call is
// timed at the recorded start and the result at the recorded completion,
// each falling back to the record's own timestamp.
func codexItemEvents(item codexItem, startedAtMS, completedAtMS int64, scriptCalls bool, base event, visit func(event) bool) bool {
	failed := item.Status.String() == "failed"
	if !failed && !scriptCalls {
		return true
	}
	call, result := base, base
	switch item.Type.String() {
	case "CommandExecution":
		call.recorded, result.recorded = jsonLine(item.Command), item.AggregatedOutput
	case "McpToolCall":
		call.recorded = jsonLine(item.Arguments)
		result.recorded, result.textless = flattenText(item.Result.Content)
		if item.Error != nil {
			result.recorded = item.Error.Message
		}
	default:
		return true
	}

	id, tool := item.ID.String(), item.Tool.String()
	call.callID, call.kind, call.origin = id, KindToolCall, EventOrigin{Kind: EventOriginAgent}
	call.role, call.tool, call.structured = RoleTool, tool, true
	if startedAtMS > 0 {
		call.timestamp = time.UnixMilli(startedAtMS).UTC()
	}
	if !visit(call) {
		return false
	}

	if completedAtMS > 0 {
		result.timestamp = time.UnixMilli(completedAtMS).UTC()
	}
	result.callID, result.kind, result.origin = id, KindToolResult, EventOrigin{Kind: EventOriginTool}
	result.role, result.tool, result.failed = RoleTool, tool, failed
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
