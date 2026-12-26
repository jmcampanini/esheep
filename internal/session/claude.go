package session

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// claudeAdapter reads Claude Code transcripts: one JSONL file per session
// under a per-project directory, with subagent transcripts anywhere beneath
// a "subagents" directory. The grammar has no header line; session metadata
// repeats on conversational records, and one assistant API response spans
// several lines (one per content block).
type claudeAdapter struct{}

func (claudeAdapter) discover(root string, includeSubagents bool) ([]transcript, []Diagnostic) {
	return walkJSONLTranscripts(root, walkRules{
		isSubagent: func(path string) bool {
			return slices.Contains(strings.Split(filepath.Dir(path), string(filepath.Separator)), "subagents")
		},
		skipDir: func(_ string, entry fs.DirEntry) bool {
			return !includeSubagents && entry.Name() == "subagents"
		},
	})
}

// claudeMetaLimit bounds the metadata prescan. Bookkeeping records cluster at
// the top of a transcript; the first conversational record carries cwd and
// timestamp, and a first title usually lands early.
const claudeMetaLimit = 512

// claudeTitleTail bounds the read for a session's current title. The harness
// writes the custom-title record again as a session grows, so the latest copy
// sits near the end of the file.
const claudeTitleTail = 64 * 1024

type claudeMetaRecord struct {
	AiTitle     jsonText `json:"aiTitle"`
	CustomTitle jsonText `json:"customTitle"`
	Cwd         jsonText `json:"cwd"`
	Timestamp   jsonText `json:"timestamp"`
}

func (claudeAdapter) meta(t transcript, ids idFilter) describedSession {
	entry := Session{
		Harness:    HarnessClaude,
		ID:         strings.TrimSuffix(filepath.Base(t.path), ".jsonl"),
		ModifiedAt: t.modTime,
		Origin:     transcriptOrigin(t.subagent),
		Path:       t.path,
		Subagent:   t.subagent,
	}
	if !ids.matches(entry.ID) {
		return describedSession{session: entry}
	}

	var aiTitle string
	err := forEachRecord(t.path, func(line int, data jsonValue) bool {
		var record claudeMetaRecord
		if !data.decode(&record) {
			return line < claudeMetaLimit
		}
		if len(entry.Projects) == 0 {
			entry.Projects = projectPaths(record.Cwd.String())
		}
		if entry.StartedAt.IsZero() {
			entry.StartedAt = parseTimestamp(record.Timestamp)
		}
		if entry.Title == "" {
			entry.Title = record.CustomTitle.String()
		}
		if aiTitle == "" {
			aiTitle = record.AiTitle.String()
		}
		return line < claudeMetaLimit && (len(entry.Projects) == 0 || entry.StartedAt.IsZero() || entry.Title == "")
	})
	if err != nil {
		return describedSession{eligible: true, err: err, session: entry}
	}
	latest, err := claudeLatestTitle(t.path)
	entry.Title = cmp.Or(latest, entry.Title, aiTitle)
	return describedSession{eligible: true, err: err, session: entry}
}

// claudeLatestTitle returns the last custom title recorded in the tail of a
// transcript, or "" when the tail holds none.
func claudeLatestTitle(path string) (string, error) {
	tail, err := readTail(path, claudeTitleTail)
	if err != nil {
		return "", err
	}
	lines := bytes.Split(tail, []byte("\n"))
	for _, line := range slices.Backward(lines) {
		var record struct {
			CustomTitle string `json:"customTitle"`
		}
		if bytes.Contains(line, []byte(`"customTitle"`)) && json.Unmarshal(line, &record) == nil && record.CustomTitle != "" {
			return record.CustomTitle, nil
		}
	}
	return "", nil
}

type claudeEnvelope struct {
	claudeOriginMetadata
	CommandTextBlocks json.RawMessage `json:"commandTextBlocks"`
	IsCompactSummary  json.RawMessage `json:"isCompactSummary"`
	Sandboxed         json.RawMessage `json:"sandboxed"`
	IsMeta            bool            `json:"isMeta"`
	Message           jsonValue       `json:"message"`
	Timestamp         jsonText        `json:"timestamp"`
	Type              jsonText        `json:"type"`
}

func (claudeAdapter) scan(path string, visit func(event) bool) (int, error) {
	malformed := 0
	calls := make(claudeCalls)
	err := forEachRecord(path, func(line int, record jsonValue) bool {
		var envelope claudeEnvelope
		if !record.decode(&envelope) {
			malformed++
			return true
		}
		base := event{line: line, timestamp: parseTimestamp(envelope.Timestamp)}
		return envelope.events(base, calls, visit)
	})
	return malformed, err
}

func (e *claudeEnvelope) events(base event, calls claudeCalls, visit func(event) bool) bool {
	if string(e.IsCompactSummary) == "true" {
		return true
	}
	switch e.Type.String() {
	case "user":
		return claudeUserEvents(e, base, calls, visit)
	case "assistant":
		message := decodeNested[claudeAssistantMessage](e.Message)
		return claudeAssistantEvents(message.Content, base, calls, visit)
	}
	return true
}

type claudeUserMessage struct {
	Content jsonValue `json:"content"`
}

type claudeAssistantMessage struct {
	Content []claudeContentItem `json:"content"`
}

type claudeContentItem struct {
	Content   jsonValue `json:"content"`
	ID        jsonText  `json:"id"`
	Input     jsonValue `json:"input"`
	IsError   *bool     `json:"is_error"`
	Name      jsonText  `json:"name"`
	Text      jsonText  `json:"text"`
	ToolUseID jsonText  `json:"tool_use_id"`
	Type      jsonText  `json:"type"`
}

// claudeUserEvents emits user text and tool results. A user record's content
// is either the typed prompt string or an array mixing text and tool_result
// blocks; isMeta marks injected text the human never wrote, apart from the
// blocks commandTextBlocks attributes to them.
func claudeUserEvents(envelope *claudeEnvelope, base event, calls claudeCalls, visit func(event) bool) bool {
	base.kind = KindMessage
	content := decodeNested[claudeUserMessage](envelope.Message).Content
	if text := content.asText(); !envelope.IsMeta && !text.empty() {
		base.origin, base.role, base.recorded = envelope.eventOrigin(), RoleUser, text
		return visit(base)
	}
	items := decodeNested[[]claudeContentItem](content)
	sandboxed := envelope.Sandboxed
	// The flag belongs to the envelope, so multiple results are ambiguous.
	if sandboxed != nil {
		results := 0
		for _, item := range items {
			if item.Type.String() == "tool_result" {
				results++
			}
		}
		if results != 1 {
			sandboxed = nil
		}
	}
	userTexts := len(items)
	if envelope.IsMeta {
		userTexts = claudeOwnTextBlocks(envelope.CommandTextBlocks, items)
	}
	var origin *EventOrigin
	for _, item := range items {
		switch item.Type.String() {
		case "text":
			userTexts--
			if userTexts >= 0 && !item.Text.empty() {
				if origin == nil {
					origin = new(envelope.eventOrigin())
				}
				e := base
				e.origin, e.role, e.recorded = *origin, RoleUser, item.Text
				if !visit(e) {
					return false
				}
			}
		case "tool_result":
			e := base
			e.callID, e.kind, e.origin = item.ToolUseID.String(), KindToolResult, EventOrigin{Kind: EventOriginTool}
			e.role, e.tool = RoleTool, calls[e.callID].name
			e.sandbox = calls.resultSandbox(e.callID, sandboxed)
			e.recorded, e.textless = flattenText(item.Content)
			e.failed = item.IsError != nil && *item.IsError
			if !visit(e) {
				return false
			}
		}
	}
	return true
}

// claudeOwnTextBlocks returns how many leading text blocks of an isMeta record
// the user wrote, or 0 unless the marker's counts fit the record.
func claudeOwnTextBlocks(marker json.RawMessage, items []claudeContentItem) int {
	var counts struct {
		All *int `json:"all"`
		Own *int `json:"own"`
	}
	if json.Unmarshal(marker, &counts) != nil || counts.All == nil || counts.Own == nil {
		return 0
	}
	texts := 0
	for _, item := range items {
		if item.Type.String() == "text" {
			texts++
		}
	}
	if *counts.All != texts || *counts.Own < 0 || *counts.Own > texts {
		return 0
	}
	return *counts.Own
}

func claudeAssistantEvents(items []claudeContentItem, base event, calls claudeCalls, visit func(event) bool) bool {
	base.kind = KindMessage
	base.origin = EventOrigin{Kind: EventOriginAgent}
	for _, item := range items {
		switch item.Type.String() {
		case "text":
			if !item.Text.empty() {
				e := base
				e.role, e.recorded = RoleAssistant, item.Text
				if !visit(e) {
					return false
				}
			}
		case "tool_use":
			e := base
			e.callID, e.kind, e.role, e.tool = item.ID.String(), KindToolCall, RoleTool, item.Name.String()
			if e.tool == "Bash" {
				e.sandbox = claudeSandbox(item.Input)
			}
			if e.callID != "" {
				calls[e.callID] = claudeCall{name: e.tool, sandbox: e.sandbox}
			}
			e.recorded, e.structured = jsonLine(item.Input), true
			if !visit(e) {
				return false
			}
		}
	}
	return true
}

type claudeOriginMetadata struct {
	Origin       json.RawMessage `json:"origin"`
	PromptSource json.RawMessage `json:"promptSource"`
	TurnOrigin   json.RawMessage `json:"turnOrigin"`
}

func (m claudeOriginMetadata) eventOrigin() EventOrigin {
	var origin map[string]json.RawMessage
	_ = json.Unmarshal(m.Origin, &origin)
	evidence := make(map[string]string)
	if value, ok := scalarEvidence(origin["kind"]); ok {
		evidence["origin.kind"] = value
	}
	appendOriginEvidence(evidence, "promptSource", m.PromptSource, 0)
	appendOriginEvidence(evidence, "turnOrigin", m.TurnOrigin, 0)

	var kind, turn string
	_ = json.Unmarshal(origin["kind"], &kind)
	_ = json.Unmarshal(m.TurnOrigin, &turn)
	mapped := claudeRecordedOrigin(kind)
	turnMapped := EventOriginUnknown
	switch turn {
	case "human":
		turnMapped = EventOriginHuman
	case "peer":
		turnMapped = EventOriginAgent
	case "task_notification":
		turnMapped = EventOriginHarness
	}
	if len(m.Origin) == 0 || bytes.Equal(bytes.TrimSpace(m.Origin), []byte("null")) {
		mapped = turnMapped
	} else if turn != "" && turnMapped != mapped {
		mapped = EventOriginUnknown
	}
	return EventOrigin{Evidence: evidence, Kind: mapped}
}

func claudeRecordedOrigin(kind string) EventOriginKind {
	switch kind {
	case "human":
		return EventOriginHuman
	case "task-notification":
		return EventOriginHarness
	case "peer", "coordinator":
		return EventOriginAgent
	default:
		return EventOriginUnknown
	}
}
