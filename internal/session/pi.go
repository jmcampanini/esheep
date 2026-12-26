package session

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
)

// piAdapter reads Pi transcripts: one JSONL file per session under a
// per-project directory, with a versioned header line. A subagent transcript
// is marked by a sibling ".meta" sidecar; scratch output lives in "artifacts"
// directories that hold no transcripts.
type piAdapter struct{}

func (piAdapter) discover(root string, _ bool) ([]transcript, []Diagnostic) {
	return walkJSONLTranscripts(root, walkRules{
		isSubagent: func(path string) bool {
			return fileExists(path + ".meta")
		},
		skipDir: func(_ string, entry fs.DirEntry) bool {
			return entry.Name() == "artifacts"
		},
	})
}

// piMetaLimit bounds the title prescan; session_info records land early.
const piMetaLimit = 512

type piMetaRecord struct {
	Cwd       string `json:"cwd"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
}

func (piAdapter) meta(t transcript, ids idFilter) describedSession {
	entry := Session{Harness: HarnessPi, ModifiedAt: t.modTime, Origin: transcriptOrigin(t.subagent), Path: t.path, Subagent: t.subagent}
	err := forEachLine(t.path, func(line int, data []byte) bool {
		var record piMetaRecord
		if decodeRecord(data, &record) != nil {
			return line < piMetaLimit
		}
		switch record.Type {
		case "session":
			entry.ID = record.ID
			entry.Projects = projectPaths(record.Cwd)
			entry.StartedAt = parseTimestamp(record.Timestamp)
		case "session_info":
			if entry.Title == "" {
				entry.Title = record.Name
			}
		}
		return line < piMetaLimit && (entry.ID == "" || len(entry.Projects) == 0 || entry.StartedAt.IsZero() || entry.Title == "")
	})
	if err != nil {
		return describedSession{eligible: true, err: err, session: entry}
	}
	if entry.ID == "" {
		entry.ID = filepath.Base(t.path)
	}
	return describedSession{eligible: ids.matches(entry.ID), session: entry}
}

type piEnvelope struct {
	Message   messageField[piMessage] `json:"message"`
	Timestamp string                  `json:"timestamp"`
	Type      string                  `json:"type"`
}

func (piAdapter) scan(path string, visit func(event) bool) (int, error) {
	malformed := 0
	err := forEachLine(path, func(line int, data []byte) bool {
		var envelope piEnvelope
		if decodeRecord(data, &envelope) != nil {
			malformed++
			return true
		}
		if envelope.Type != "message" {
			return true
		}
		return piMessageEvents(envelope.Message.value, event{line: line, timestamp: parseTimestamp(envelope.Timestamp)}, visit)
	})
	return malformed, err
}

type piMessage struct {
	Content []struct {
		Arguments json.RawMessage `json:"arguments"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Text      recordedString  `json:"text"`
		Type      string          `json:"type"`
	} `json:"content"`
	IsError    *bool  `json:"isError"`
	Role       string `json:"role"`
	ToolCallID string `json:"toolCallId"`
	ToolName   string `json:"toolName"`
}

func piMessageEvents(message piMessage, base event, visit func(event) bool) bool {
	base.kind, base.origin = KindMessage, EventOrigin{Kind: EventOriginUnknown}
	switch message.Role {
	case "user", "assistant":
		role := RoleUser
		if message.Role == "assistant" {
			role = RoleAssistant
			base.origin = EventOrigin{Kind: EventOriginAgent}
		}
		for _, block := range message.Content {
			switch block.Type {
			case "text":
				if !block.Text.empty() {
					e := base
					e.role, e.text = role, textOf(block.Text)
					if !visit(e) {
						return false
					}
				}
			case "toolCall":
				e := base
				e.callID, e.kind, e.origin = block.ID, KindToolCall, EventOrigin{Kind: EventOriginAgent}
				e.role, e.tool, e.text, e.structured = RoleTool, block.Name, eventText{value: block.Arguments}, true
				if !visit(e) {
					return false
				}
			}
		}
	case "toolResult":
		parts := make([]recordedString, 0, len(message.Content))
		for _, block := range message.Content {
			if !block.Text.empty() {
				parts = append(parts, block.Text)
			} else if block.Type != "text" {
				base.textless = appendDistinctType(base.textless, block.Type)
			}
		}
		base.role, base.tool, base.text = RoleTool, message.ToolName, textOf(parts...)
		base.callID, base.kind, base.origin = message.ToolCallID, KindToolResult, EventOrigin{Kind: EventOriginTool}
		base.failed = message.IsError != nil && *message.IsError
		return visit(base)
	}
	return true
}
