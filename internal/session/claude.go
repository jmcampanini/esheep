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
	AiTitle     string `json:"aiTitle"`
	CustomTitle string `json:"customTitle"`
	Cwd         string `json:"cwd"`
	Timestamp   string `json:"timestamp"`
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
	err := forEachLine(t.path, func(line int, data []byte) bool {
		var record claudeMetaRecord
		if decodeRecord(data, &record) != nil {
			return line < claudeMetaLimit
		}
		if len(entry.Projects) == 0 {
			entry.Projects = projectPaths(record.Cwd)
		}
		if entry.StartedAt.IsZero() {
			entry.StartedAt = parseTimestamp(record.Timestamp)
		}
		if entry.Title == "" {
			entry.Title = record.CustomTitle
		}
		if aiTitle == "" {
			aiTitle = record.AiTitle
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
	CommandTextBlocks json.RawMessage             `json:"commandTextBlocks"`
	IsCompactSummary  json.RawMessage             `json:"isCompactSummary"`
	Sandboxed         json.RawMessage             `json:"sandboxed"`
	IsMeta            bool                        `json:"isMeta"`
	Message           messageField[claudeMessage] `json:"message"`
	Timestamp         string                      `json:"timestamp"`
	Type              string                      `json:"type"`
}

func (claudeAdapter) scan(path string, visit func(event) bool) (int, error) {
	malformed := 0
	calls := make(claudeCalls)
	err := forEachLine(path, func(line int, data []byte) bool {
		var envelope claudeEnvelope
		if decodeRecord(data, &envelope) != nil {
			malformed++
			return true
		}
		base := event{line: line, timestamp: parseTimestamp(envelope.Timestamp)}
		return envelope.events(data, base, calls, visit)
	})
	return malformed, err
}

func (e *claudeEnvelope) events(data []byte, base event, calls claudeCalls, visit func(event) bool) bool {
	if string(e.IsCompactSummary) == "true" {
		return true
	}
	message := &e.Message.value
	switch e.Type {
	case "user":
		base.origin = e.eventOrigin()
		return claudeUserEvents(message.Content, e.IsMeta, e.CommandTextBlocks, e.Sandboxed, base, calls, visit)
	case "assistant":
		return claudeAssistantEvents(message.assistantItems(data), base, calls, visit)
	}
	return true
}

type claudeMessage struct {
	Content textOrBlocks[claudeContentItem] `json:"content"`
}

type claudeRepeatedContent struct {
	Message messageField[struct {
		Content []claudeContentItem `json:"content"`
	}] `json:"message"`
}

func (m *claudeMessage) assistantItems(data []byte) []claudeContentItem {
	if m.Content.occurrences <= 1 {
		return m.Content.blocks
	}
	var envelope claudeRepeatedContent
	if decodeRecord(data, &envelope) != nil {
		return nil
	}
	return envelope.Message.value.Content
}

type claudeContentItem struct {
	Content   textOrBlocks[textBlock] `json:"content"`
	ID        string                  `json:"id"`
	Input     json.RawMessage         `json:"input"`
	IsError   *bool                   `json:"is_error"`
	Name      string                  `json:"name"`
	Text      recordedString          `json:"text"`
	ToolUseID string                  `json:"tool_use_id"`
	Type      string                  `json:"type"`
}

// claudeUserEvents emits user text and tool results. A user record's content
// is either the typed prompt string or an array mixing text and tool_result
// blocks; isMeta marks injected text the human never wrote, apart from the
// blocks commandTextBlocks attributes to them.
func claudeUserEvents(content textOrBlocks[claudeContentItem], isMeta bool, commandTextBlocks, sandboxed json.RawMessage, base event, calls claudeCalls, visit func(event) bool) bool {
	base.kind = KindMessage
	if !isMeta && !content.text.empty() {
		base.role, base.text = RoleUser, textOf(content.text)
		return visit(base)
	}
	items := content.blocks
	// The flag belongs to the envelope, so multiple results are ambiguous.
	if sandboxed != nil {
		results := 0
		for _, item := range items {
			if item.Type == "tool_result" {
				results++
			}
		}
		if results != 1 {
			sandboxed = nil
		}
	}
	userTexts := len(items)
	if isMeta {
		userTexts = claudeOwnTextBlocks(commandTextBlocks, items)
	}
	for _, item := range items {
		switch item.Type {
		case "text":
			userTexts--
			if userTexts >= 0 && !item.Text.empty() {
				e := base
				e.role, e.text = RoleUser, textOf(item.Text)
				if !visit(e) {
					return false
				}
			}
		case "tool_result":
			e := base
			e.callID, e.kind, e.origin = item.ToolUseID, KindToolResult, EventOrigin{Kind: EventOriginTool}
			e.role, e.tool = RoleTool, calls[item.ToolUseID].name
			e.sandbox = calls.resultSandbox(item.ToolUseID, sandboxed)
			e.text, e.textless = flattenText(item.Content)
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
		if item.Type == "text" {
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
		switch item.Type {
		case "text":
			if !item.Text.empty() {
				e := base
				e.role, e.text = RoleAssistant, textOf(item.Text)
				if !visit(e) {
					return false
				}
			}
		case "tool_use":
			e := base
			if item.Name == "Bash" {
				e.sandbox = claudeSandbox(item.Input)
			}
			if item.ID != "" {
				calls[item.ID] = claudeCall{name: item.Name, sandbox: e.sandbox}
			}
			e.callID, e.kind = item.ID, KindToolCall
			e.role, e.tool, e.text, e.structured = RoleTool, item.Name, eventText{value: item.Input}, true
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
