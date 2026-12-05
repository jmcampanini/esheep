package session

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

const (
	t3AgentBannerLine = `[T3 Code: the agent in T3 thread "mcp:launch:5f2c" sent this message, not the user.]`
	piSubagentTrailer = "Complete your task autonomously. When you finish your final reply, this session closes automatically and that reply is reported back to the caller as your result."
)

func claudeUserLine(t *testing.T, text string) string {
	t.Helper()
	content, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	return `{"type":"user","timestamp":"2026-11-20T10:00:00Z","cwd":"/work","message":{"role":"user","content":` + string(content) + `}}`
}

func TestConventionsRecognizeOriginFromTheFirstUserMessage(t *testing.T) {
	for _, test := range []struct {
		name       string
		message    string
		want       OriginKind
		convention string
	}{
		{name: "delegate", message: "Act as the review sub-agent for this task.\n\nReview the diff.", want: OriginSubagent, convention: "t3-delegate"},
		{name: "delegate after the agent banner", message: t3AgentBannerLine + "\n\nAct as the implementation sub-agent for this task.", want: OriginSubagent, convention: "t3-delegate"},
		{name: "delegate wording later in the message", message: "Please act as the review sub-agent for this task.", want: OriginUnknown},
		{name: "agent thread", message: t3AgentBannerLine + "\n\nResearch the three gaps.", want: OriginAgent, convention: "t3-agent-thread"},
		{name: "agent banner quoted later in the message", message: "What does this mean? " + t3AgentBannerLine, want: OriginUnknown},
		{name: "scheduled task", message: `[T3 Code: scheduled task "scheduled-task:9" sent this prompt, not the user typing in this chat.]` + "\n\nRun the sweep.", want: OriginAutomation, convention: "t3-scheduled-task"},
		{name: "scheduled task without an ID", message: `[T3 Code: scheduled task sent this prompt, not the user typing in this chat.]`, want: OriginUnknown},
		{name: "pi subagent task", message: "# Your task\n\nFind the flaky test.\n\n" + piSubagentTrailer + "\n", want: OriginSubagent, convention: "pi-subagent-task"},
		{name: "task heading without the closing line", message: "# Your task\n\nFind the flaky test.", want: OriginUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			writeTranscript(t, filepath.Join(root, "project", "session.jsonl"), time.Now(), claudeUserLine(t, test.message))
			roots := Roots{Claude: root}

			listed := List(context.Background(), roots, Filter{})
			all := List(context.Background(), roots, Filter{IncludeSubagents: true})

			if len(all.Sessions) != 1 {
				t.Fatalf("List(subagents) = %+v, want the one session", all.Sessions)
			}
			entry := all.Sessions[0]
			if entry.Origin.Kind != test.want || entry.Origin.Evidence["convention"] != test.convention || entry.Subagent != (test.want == OriginSubagent) {
				t.Errorf("session = origin %+v subagent %v, want %s by convention %q", entry.Origin, entry.Subagent, test.want, test.convention)
			}
			if hidden := len(listed.Sessions) == 0; hidden != (test.want == OriginSubagent) {
				t.Errorf("default listing hides the session = %v, want %v", hidden, test.want == OriginSubagent)
			}
		})
	}
}

func TestConventionsReadOnlyTheFirstUserMessage(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "project", "session.jsonl"), time.Now(),
		claudeUserLine(t, "what does the delegate prompt look like?"),
		claudeUserLine(t, "Act as the review sub-agent for this task."))

	report := List(context.Background(), Roots{Claude: root}, Filter{})

	if len(report.Sessions) != 1 || report.Sessions[0].Origin.Kind != OriginUnknown || report.Sessions[0].Origin.Evidence != nil {
		t.Errorf("List = %+v, want one session of unknown origin without evidence", report.Sessions)
	}
}

func TestConventionsReadEveryTextBlockOfTheFirstUserMessage(t *testing.T) {
	root := t.TempDir()
	banner, err := json.Marshal(t3AgentBannerLine)
	if err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, filepath.Join(root, "project", "session.jsonl"), time.Now(),
		`{"type":"user","timestamp":"2026-11-20T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":`+string(banner)+`},{"type":"text","text":"Act as the review sub-agent for this task."}]}}`,
		claudeUserLine(t, "a later message"))

	report := List(context.Background(), Roots{Claude: root}, Filter{IncludeSubagents: true})

	if len(report.Sessions) != 1 || report.Sessions[0].Origin.Evidence["convention"] != "t3-delegate" || !report.Sessions[0].Subagent {
		t.Errorf("List = %+v, want the session recognized as t3-delegate across its two text blocks", report.Sessions)
	}
}

func TestConventionsNeverReplaceARecordedOrigin(t *testing.T) {
	delegate := `{"type":"event_msg","payload":{"type":"user_message","message":"Act as the review sub-agent for this task."}}`
	for _, test := range []struct {
		name     string
		header   string
		want     OriginKind
		evidence map[string]string
	}{
		{name: "recorded user", header: `{"thread_source":"user","originator":"T3 Code"}`, want: OriginHuman, evidence: map[string]string{"originator": "T3 Code", "thread_source": "user"}},
		{name: "nothing recorded", header: `{"originator":"T3 Code"}`, want: OriginSubagent, evidence: map[string]string{"convention": "t3-delegate", "originator": "T3 Code"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			writeTranscript(t, filepath.Join(root, "session.jsonl"), time.Now(), `{"type":"session_meta","payload":`+test.header+`}`, delegate)

			report := List(context.Background(), Roots{CodexSessions: root}, Filter{IncludeSubagents: true})

			if len(report.Sessions) != 1 {
				t.Fatalf("List = %+v, want the one session", report.Sessions)
			}
			origin := report.Sessions[0].Origin
			if origin.Kind != test.want || len(origin.Evidence) != len(test.evidence) {
				t.Fatalf("origin = %+v, want %s with evidence %v", origin, test.want, test.evidence)
			}
			for key, value := range test.evidence {
				if origin.Evidence[key] != value {
					t.Errorf("evidence[%q] = %q, want %q", key, origin.Evidence[key], value)
				}
			}
		})
	}
}
