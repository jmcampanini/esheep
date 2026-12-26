package session

import (
	"regexp"
	"strings"
)

// convention recognizes how a session was started from the text of its first
// user message. It applies only where the harness recorded no initiation, so
// a recorded origin always wins. A convention is wording some tool writes by
// habit, not a field a harness records: add a row when a new one appears,
// and delete a row once sessions stop carrying it.
type convention struct {
	name    string
	kind    OriginKind
	pattern *regexp.Regexp
}

const t3AgentBanner = `\[T3 Code: the agent in T3 thread "[^"\n]+" sent this message, not the user\.\]\s*`

// conventions are tried in order and the first match wins, so a row comes
// before any row whose pattern also matches its messages.
var conventions = []convention{
	{
		name:    "t3-delegate",
		kind:    OriginSubagent,
		pattern: regexp.MustCompile(`\A(?:` + t3AgentBanner + `)?Act as the [a-z-]+ sub-agent for this task\.`),
	},
	{
		name:    "t3-agent-thread",
		kind:    OriginAgent,
		pattern: regexp.MustCompile(`\A` + t3AgentBanner),
	},
	{
		name:    "t3-scheduled-task",
		kind:    OriginAutomation,
		pattern: regexp.MustCompile(`\A\[T3 Code: scheduled task "[^"\n]+" sent this prompt, not the user typing in this chat\.\]`),
	},
	{
		name:    "pi-subagent-task",
		kind:    OriginSubagent,
		pattern: regexp.MustCompile(`(?s)\A# Your task\n.*reported back to the caller as your result\.\s*\z`),
	},
}

// conventionEvidence is the origin evidence key that names the matched
// convention, marking an origin as recognized from text rather than recorded.
const conventionEvidence = "convention"

// recognizeConvention gives a session of unknown origin the origin of the
// first convention its first user message matches. A message recorded as
// several text blocks is matched as those blocks joined by newlines.
func recognizeConvention(a adapter, s *Session) error {
	var blocks []string
	line := 0
	_, err := a.scan(s.Path, func(e event) bool {
		if line != 0 && e.line != line {
			return false
		}
		if e.subagent || e.role != RoleUser {
			return true
		}
		line = e.line
		blocks = append(blocks, string(e.text.decode()))
		return true
	})
	if err != nil {
		return err
	}
	first := strings.Join(blocks, "\n")
	for _, c := range conventions {
		if !c.pattern.MatchString(first) {
			continue
		}
		if s.Origin.Evidence == nil {
			s.Origin.Evidence = make(map[string]string)
		}
		s.Origin.Evidence[conventionEvidence] = c.name
		s.Origin.Kind = c.kind
		s.Subagent = c.kind == OriginSubagent
		break
	}
	return nil
}
