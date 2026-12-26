package session

import (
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
	Cwd       jsonText `json:"cwd"`
	ID        jsonText `json:"id"`
	Name      jsonText `json:"name"`
	Timestamp jsonText `json:"timestamp"`
	Type      jsonText `json:"type"`
}

func (piAdapter) meta(t transcript, ids idFilter) describedSession {
	entry := Session{Harness: HarnessPi, ModifiedAt: t.modTime, Origin: transcriptOrigin(t.subagent), Path: t.path, Subagent: t.subagent}
	err := forEachRecord(t.path, func(line int, data jsonValue) bool {
		var record piMetaRecord
		if !data.decode(&record) {
			return line < piMetaLimit
		}
		switch record.Type.String() {
		case "session":
			entry.ID = record.ID.String()
			entry.Projects = projectPaths(record.Cwd.String())
			entry.StartedAt = parseTimestamp(record.Timestamp)
		case "session_info":
			if entry.Title == "" {
				entry.Title = record.Name.String()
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
	Message   jsonValue `json:"message"`
	Timestamp jsonText  `json:"timestamp"`
	Type      jsonText  `json:"type"`
}

func (piAdapter) scan(path string, visit func(event) bool) (int, error) {
	malformed := 0
	err := forEachRecord(path, func(line int, record jsonValue) bool {
		var envelope piEnvelope
		if !record.decode(&envelope) {
			malformed++
			return true
		}
		if envelope.Type.String() != "message" {
			return true
		}
		return piMessageEvents(decodeNested[piMessage](envelope.Message), event{line: line, timestamp: parseTimestamp(envelope.Timestamp)}, visit)
	})
	return malformed, err
}

type piMessage struct {
	Content []struct {
		Arguments jsonValue `json:"arguments"`
		ID        jsonText  `json:"id"`
		Name      jsonText  `json:"name"`
		Text      jsonText  `json:"text"`
		Type      jsonText  `json:"type"`
	} `json:"content"`
	IsError    *bool    `json:"isError"`
	Role       jsonText `json:"role"`
	ToolCallID jsonText `json:"toolCallId"`
	ToolName   jsonText `json:"toolName"`
}

func piMessageEvents(message piMessage, base event, visit func(event) bool) bool {
	base.kind, base.origin = KindMessage, EventOrigin{Kind: EventOriginUnknown}
	switch recorded := message.Role.String(); recorded {
	case "user", "assistant":
		role := RoleUser
		if recorded == "assistant" {
			role = RoleAssistant
			base.origin = EventOrigin{Kind: EventOriginAgent}
		}
		for _, block := range message.Content {
			switch block.Type.String() {
			case "text":
				if !block.Text.empty() {
					e := base
					e.role, e.recorded = role, block.Text
					if !visit(e) {
						return false
					}
				}
			case "toolCall":
				e := base
				e.callID, e.kind, e.origin = block.ID.String(), KindToolCall, EventOrigin{Kind: EventOriginAgent}
				e.role, e.tool, e.recorded, e.structured = RoleTool, block.Name.String(), jsonLine(block.Arguments), true
				if !visit(e) {
					return false
				}
			}
		}
	case "toolResult":
		parts := make([]jsonText, 0, len(message.Content))
		for _, block := range message.Content {
			if !block.Text.empty() {
				parts = append(parts, block.Text)
			} else if kind := block.Type.String(); kind != "text" {
				base.textless = appendDistinctType(base.textless, kind)
			}
		}
		base.role, base.tool, base.recorded = RoleTool, message.ToolName.String(), joinText(parts)
		base.callID, base.kind, base.origin = message.ToolCallID.String(), KindToolResult, EventOrigin{Kind: EventOriginTool}
		base.failed = message.IsError != nil && *message.IsError
		return visit(base)
	}
	return true
}
