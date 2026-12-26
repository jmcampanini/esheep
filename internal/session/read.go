package session

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// DefaultReadBytes caps the events a read returns, measured as their compact
// JSON encoding, when the request sets neither a cap nor all.
const DefaultReadBytes = 24000

// Event is one decoded transcript event carrying its recorded text.
// Line addresses the event's transcript line, which several events can share.
// Position is the event's 1-based place among every event decoded from the
// transcript, so consecutive positions mean adjacent events. OmittedContent
// names the recorded types of a tool result's content blocks that hold no
// text and so are absent from Text. TextCut marks text a read shortened to
// fit a cap, and TextBytes is then the size of the whole recorded text.
// CallID and ParentCallID relate events as they do on a Hit.
type Event struct {
	CallID         string      `json:"call_id,omitempty"`
	Error          bool        `json:"error,omitempty"`
	Kind           EventKind   `json:"kind"`
	Line           int         `json:"line"`
	OmittedContent []string    `json:"omitted_content,omitempty"`
	Origin         EventOrigin `json:"origin"`
	ParentCallID   string      `json:"parent_call_id,omitempty"`
	Position       int         `json:"position"`
	Role           Role        `json:"role"`
	Sandbox        *Sandbox    `json:"sandbox,omitempty"`
	Text           string      `json:"text"`
	TextBytes      int         `json:"text_bytes,omitempty"`
	TextCut        bool        `json:"text_cut,omitempty"`
	Timestamp      time.Time   `json:"timestamp,omitzero"`
	Tool           string      `json:"tool,omitempty"`
}

// LineRange selects the transcript lines First through Last, 1-based and
// inclusive. A Last of LastLine extends the range to the transcript's end.
type LineRange struct {
	First int
	Last  int
}

// LastLine is the Last of a range that runs to the end of the transcript.
const LastLine = math.MaxInt

// ParseLineRange converts a user-supplied line number ("12"), inclusive range
// ("12-20"), or range open to the end of the transcript ("12-").
func ParseLineRange(value string) (LineRange, error) {
	first, last, isRange := strings.Cut(value, "-")
	if !isRange {
		last = first
	}
	lines := LineRange{}
	var err error
	lines.First, err = strconv.Atoi(first)
	if isRange && last == "" {
		lines.Last = LastLine
	} else if err == nil {
		lines.Last, err = strconv.Atoi(last)
	}
	if err != nil || lines.First < 1 || lines.Last < lines.First {
		return LineRange{}, fmt.Errorf("session: line %q is not a line number (12), ascending range (12-20), or open range (12-)", value)
	}
	return lines, nil
}

func (r LineRange) String() string {
	if r.First == r.Last {
		return strconv.Itoa(r.First)
	}
	if r.Last == LastLine {
		return fmt.Sprintf("%d-", r.First)
	}
	return fmt.Sprintf("%d-%d", r.First, r.Last)
}

// ReadQuery selects events from the one session ID names, or from the one of
// several whose transcript path is exactly Path. Roles leaves only
// events of any listed role to select, and all of them when it is empty.
// Lines selects the events on those transcript lines, or every event when it
// is empty, and Context adds that many events before and after them.
// MaxEventBytes caps the text of each event, and MaxBytes then caps the
// returned events' total size as compact JSON; zero removes either cap.
// IncludeSubagents returns embedded child activity, which is otherwise counted
// but left out. ScriptCalls reads the commands and MCP calls a Codex script ran
// without failing, which are otherwise not events at all.
type ReadQuery struct {
	Context          int
	ID               string
	IncludeSubagents bool
	Lines            []LineRange
	MaxBytes         int
	MaxEventBytes    int
	Path             string
	Roles            []Role
	ScriptCalls      bool
}

// ReadReport holds the selected events of one session in transcript order.
// Complete is false when a session root or candidate transcript could not be
// read, so the ID may also name a transcript the report does not know of.
// TotalEvents counts every event decoded from the transcript. OmittedEvents
// counts the selected events the cap left out, and NextLine is the line of
// the first event on a selected line among them, nil when the cap left out
// none. Partial is true when MissingLines names the line ranges that selected
// no event beside others that did. Its JSON form omits Diagnostics, as
// ListReport's does.
type ReadReport struct {
	Complete      bool           `json:"complete"`
	Diagnostics   []Diagnostic   `json:"-"`
	Events        []Event        `json:"events"`
	MissingLines  []MissingLines `json:"missing_lines"`
	NextLine      *int           `json:"next_line"`
	OmittedEvents int            `json:"omitted_events"`
	Partial       bool           `json:"partial"`
	Session       Session        `json:"session"`
	TotalEvents   int            `json:"total_events"`
}

// MissingLines is a selected line range that holds no event a read returns.
// Message explains Reason with the flags or line numbers involved.
type MissingLines struct {
	Lines   string             `json:"lines"`
	Message string             `json:"message"`
	Reason  MissingLinesReason `json:"reason"`
}

// MissingLinesReason is the stable code for why a line range is missing.
type MissingLinesReason string

// Missing line range reasons.
const (
	MissingNeedsSubagents          MissingLinesReason = "needs-subagents"
	MissingNeedsScriptCalls        MissingLinesReason = "needs-script-calls"
	MissingNeedsRole               MissingLinesReason = "needs-role"
	MissingNeedsSubagentsAndRole   MissingLinesReason = "needs-subagents-and-role"
	MissingNeedsScriptCallsAndRole MissingLinesReason = "needs-script-calls-and-role"
	MissingPastEnd                 MissingLinesReason = "past-end"
	MissingNotDecodedAndPastEnd    MissingLinesReason = "not-decoded-and-past-end"
	MissingNotDecoded              MissingLinesReason = "not-decoded"
)

// Read reads the events the query selects from the one session its ID names,
// looking among subagent transcripts too. It fails without events when the ID
// and path do not name one readable session, the transcript cannot be read to
// its end, or no selected line range holds a returned event. A report whose
// Complete is false carries the events of the session found.
func Read(ctx context.Context, roots Roots, query ReadQuery) (ReadReport, error) {
	sessions, _, diagnostics, complete, requested, _ := collect(ctx, roots, Filter{IDs: []string{query.ID}, IncludeSubagents: true}, query.ScriptCalls)
	report := ReadReport{Complete: complete, Diagnostics: diagnostics}
	for _, entry := range sessions {
		requested.record(entry.session, IDMatched, "")
	}
	entry, err := query.selectSession(sessions, requested.report(complete)[0].Transcripts, complete)
	if err != nil {
		return report, err
	}
	report.Session = entry.session

	var events []Event
	var withheld withheldEvents
	malformed, err := entry.adapter.scan(entry.session.Path, func(e event) bool {
		report.TotalEvents++
		if e.subagent && !query.IncludeSubagents {
			withheld.child = append(withheld.child, lineRole{e.line, e.role})
			return true
		}
		if !selectsRole(query.Roles, e.role) {
			withheld.otherRole = append(withheld.otherRole, lineRole{e.line, e.role})
			return true
		}
		text, textBytes, textCut := capText(e.text.decode(), query.MaxEventBytes)
		events = append(events, Event{
			CallID:         e.callID,
			Error:          e.failed,
			Kind:           e.kind,
			Line:           e.line,
			OmittedContent: e.textless,
			Origin:         e.origin,
			ParentCallID:   e.parentCallID,
			Position:       report.TotalEvents,
			Role:           e.role,
			Sandbox:        e.sandbox,
			Text:           text,
			TextBytes:      textBytes,
			TextCut:        textCut,
			Timestamp:      e.timestamp,
			Tool:           e.tool,
		})
		return true
	})
	if err != nil {
		return report, fmt.Errorf("read transcript %q: %w", entry.session.Path, err)
	}
	if malformed > 0 {
		report.Diagnostics = append(report.Diagnostics, Diagnostic{
			Code: codeMalformedLines, Harness: entry.session.Harness,
			Message: fmt.Sprintf("skipped %d unparseable lines", malformed), Path: entry.session.Path,
		})
	}

	selected, around, unmatched := query.selectEvents(events)
	if len(unmatched) != 0 {
		missing, err := query.explainMissing(entry, unmatched, withheld)
		if err != nil {
			return report, err
		}
		if len(unmatched) == len(query.Lines) {
			return report, noEventError(missing)
		}
		report.MissingLines, report.Partial = missing, true
	}
	returned := query.fit(events, selected, around)
	for index := range events {
		if returned[index] {
			report.Events = append(report.Events, events[index])
		}
	}
	report.OmittedEvents = len(selected) + len(around) - len(report.Events)
	if first := slices.IndexFunc(selected, func(index int) bool { return !returned[index] }); first >= 0 {
		report.NextLine = &events[selected[first]].Line
	}
	return report, nil
}

// selectSession returns the one session the query's ID and Path name.
// Otherwise its error says what the scan saw instead. carrying lists every
// transcript that carries the ID, including those sessions leaves out because
// they could not be read or hold no conversation. Path is only compared with
// discovered paths, never opened.
func (q ReadQuery) selectSession(sessions []located, carrying []RequestedTranscript, complete bool) (located, error) {
	named := sessions
	if q.Path != "" {
		named = slices.DeleteFunc(slices.Clone(sessions), func(entry located) bool { return entry.session.Path != q.Path })
	}
	if len(named) == 1 {
		return named[0], nil
	}

	paths := make([]string, 0, len(carrying))
	for _, transcript := range carrying {
		note := q.unreadableNote(transcript)
		switch {
		case note == "":
			paths = append(paths, transcript.Path)
		case transcript.Path == q.Path:
			return located{}, fmt.Errorf("transcript %q carries ID %q but %s", q.Path, q.ID, note)
		default:
			paths = append(paths, fmt.Sprintf("%s (%s)", transcript.Path, note))
		}
	}
	if len(named) > 1 {
		return located{}, fmt.Errorf("ID %q names %d transcripts, so read cannot choose one; pass --path with one of these: %s", q.ID, len(paths), strings.Join(paths, ", "))
	}

	switch {
	case q.Path != "" && !complete && len(paths) != 0:
		return located{}, fmt.Errorf("the scan was incomplete, so it could not confirm that --path %q has ID %q; the diagnostics name what could not be read, and these transcripts have the ID: %s", q.Path, q.ID, strings.Join(paths, ", "))
	case q.Path != "" && !complete:
		return located{}, fmt.Errorf("the scan was incomplete, so it could not confirm that --path %q has ID %q; the diagnostics name what could not be read", q.Path, q.ID)
	case q.Path != "" && len(paths) != 0:
		return located{}, fmt.Errorf("--path %q is not a discovered transcript with ID %q; pass one of these: %s", q.Path, q.ID, strings.Join(paths, ", "))
	case q.Path != "":
		return located{}, fmt.Errorf("--path %q is not a discovered transcript with ID %q; no discovered transcript has that ID", q.Path, q.ID)
	case len(paths) != 0:
		incomplete := ""
		if !complete {
			incomplete = "; the scan was incomplete, so a transcript it missed may have the ID"
		}
		return located{}, fmt.Errorf("ID %q names no session that can be read: %s%s", q.ID, strings.Join(paths, ", "), incomplete)
	case !complete:
		return located{}, fmt.Errorf("ID %q was not seen, but the scan was incomplete, so it may exist; the diagnostics name what could not be read", q.ID)
	default:
		return located{}, fmt.Errorf("no session has ID %q; 'sessions list --subagents --all' prints the IDs", q.ID)
	}
}

// unreadableNote says why a transcript that carries the ID holds no session
// to read, or "" when it holds one.
func (q ReadQuery) unreadableNote(transcript RequestedTranscript) string {
	switch {
	case transcript.Status == IDUnreadable:
		return "could not be read"
	case transcript.Reason == ReasonNoConversation && transcript.Harness == HarnessChatGPTWork && !q.ScriptCalls:
		return "has no saved conversation event; --script-calls also reads the calls its scripts ran"
	case transcript.Reason == ReasonNoConversation:
		return "has no saved conversation event"
	default:
		return ""
	}
}

// lineRole is the line and role of an event the report leaves out.
type lineRole struct {
	line int
	role Role
}

// withheldEvents are the decoded events a read does not select from: child
// events without IncludeSubagents, and otherwise events of unselected roles.
type withheldEvents struct {
	child     []lineRole
	otherRole []lineRole
}

// explainMissing says why each of the unmatched line ranges returned no event,
// reading the transcript again for what the read's own scan does not keep.
// The only events of the read's own scan on an unmatched line are withheld
// ones, so any other event that a scan with script calls finds there is a
// script's call.
func (q ReadQuery) explainMissing(entry located, unmatched []LineRange, withheld withheldEvents) ([]MissingLines, error) {
	path := entry.session.Path
	lastLine := 0
	err := forEachLine(path, func(line int, _ []byte) bool {
		lastLine = line
		return true
	})
	var withScriptCalls []lineRole
	if scripts, ok := entry.adapter.(scriptCallAdapter); ok && !q.ScriptCalls && err == nil {
		_, err = scripts.withScriptCalls().scan(path, func(e event) bool {
			withScriptCalls = append(withScriptCalls, lineRole{e.line, e.role})
			return true
		})
	}
	if err != nil {
		return nil, fmt.Errorf("read transcript %q: %w", path, err)
	}

	const rawSearchHint = "'sessions search <pattern> --raw --subagents --id <id>' matches such lines"
	selected := func(role Role) bool { return selectsRole(q.Roles, role) }
	explained := make([]MissingLines, 0, len(unmatched))
	for _, lines := range unmatched {
		childRoles := rolesOn(lines, withheld.child)
		otherRoles := rolesOn(lines, withheld.otherRole)
		scriptRoles := rolesOn(lines, withScriptCalls)
		var reason MissingLinesReason
		var message string
		switch {
		case slices.ContainsFunc(childRoles, selected):
			reason, message = MissingNeedsSubagents, "child activity; add --subagents"
		case slices.ContainsFunc(scriptRoles, selected):
			reason, message = MissingNeedsScriptCalls, "a script's call; add --script-calls"
		case len(otherRoles) != 0:
			reason, message = MissingNeedsRole, "only events of other roles; add --role "+joinRoles(otherRoles)
		case len(childRoles) != 0:
			reason, message = MissingNeedsSubagentsAndRole, "child activity of other roles; add --subagents and --role "+joinRoles(childRoles)
		case len(scriptRoles) != 0:
			reason, message = MissingNeedsScriptCallsAndRole, "a script's call of another role; add --script-calls and --role "+joinRoles(scriptRoles)
		case lines.First > lastLine:
			reason, message = MissingPastEnd, fmt.Sprintf("past the end; the transcript ends at line %d", lastLine)
		case lines.Last > lastLine:
			reason, message = MissingNotDecodedAndPastEnd, fmt.Sprintf("not a decoded event, and the transcript ends at line %d; %s", lastLine, rawSearchHint)
		default:
			reason, message = MissingNotDecoded, "not a decoded event; "+rawSearchHint
		}
		explained = append(explained, MissingLines{Lines: lines.String(), Message: message, Reason: reason})
	}
	return explained, nil
}

func noEventError(missing []MissingLines) error {
	reasons := make([]string, 0, len(missing))
	for _, lines := range missing {
		reasons = append(reasons, fmt.Sprintf("%s (%s)", lines.Lines, lines.Message))
	}
	return fmt.Errorf("no event to return on line %s", strings.Join(reasons, ", "))
}

// rolesOn returns the roles of the events on lines, each once.
func rolesOn(lines LineRange, events []lineRole) []Role {
	var roles []Role
	for _, e := range events {
		if lines.First <= e.line && e.line <= lines.Last && !slices.Contains(roles, e.role) {
			roles = append(roles, e.role)
		}
	}
	return roles
}

// selectEvents returns the indexes of the events on the selected lines, in
// transcript order, and of their context, nearest first, and the line ranges
// that hold no event. A query without lines selects every event. Events arrive
// in transcript order, so each line range covers one run of them.
func (q ReadQuery) selectEvents(events []Event) (requested, around []int, unmatched []LineRange) {
	if len(q.Lines) == 0 {
		for index := range events {
			requested = append(requested, index)
		}
		return requested, nil, nil
	}

	const far = -1
	distance := make([]int, len(events))
	for index := range distance {
		distance[index] = far
	}
	for _, lines := range q.Lines {
		first := slices.IndexFunc(events, func(e Event) bool { return e.Line >= lines.First })
		if first < 0 || events[first].Line > lines.Last {
			unmatched = append(unmatched, lines)
			continue
		}
		end := first
		for end < len(events) && events[end].Line <= lines.Last {
			end++
		}
		for index := max(0, first-q.Context); index < min(len(events), end+q.Context); index++ {
			gap := max(0, first-index, index-end+1)
			if distance[index] == far || gap < distance[index] {
				distance[index] = gap
			}
		}
	}
	for index, gap := range distance {
		switch {
		case gap == 0:
			requested = append(requested, index)
		case gap != far:
			around = append(around, index)
		}
	}
	slices.SortStableFunc(around, func(left, right int) int { return cmp.Compare(distance[left], distance[right]) })
	return requested, around, unmatched
}

// fit reports which selected events the cap admits, cutting text in events
// where it must. Requested events are admitted a transcript line at a time
// until a line does not fit. The first line is always admitted, with its text
// cut as far as the cap needs, so a read that resumes at NextLine always
// advances. Context is admitted nearest first, and only once every requested
// event fits whole.
func (q ReadQuery) fit(events []Event, requested, around []int) []bool {
	returned := make([]bool, len(events))
	if q.MaxBytes == 0 {
		for _, index := range slices.Concat(requested, around) {
			returned[index] = true
		}
		return returned
	}

	remaining := q.MaxBytes
	for start := 0; start < len(requested); {
		end, size := start, 0
		for end < len(requested) && events[requested[end]].Line == events[requested[start]].Line {
			size += encodedSize(events[requested[end]])
			end++
		}
		line := requested[start:end]
		if size > remaining {
			if start == 0 {
				cutLineToFit(events, line, remaining)
				for _, index := range line {
					returned[index] = true
				}
			}
			return returned
		}
		for _, index := range line {
			returned[index] = true
		}
		remaining -= size
		start = end
	}

	for _, index := range around {
		size := encodedSize(events[index])
		if size > remaining {
			break
		}
		returned[index] = true
		remaining -= size
	}
	return returned
}

// encodedSize is the size of the event's compact JSON encoding, the unit a
// read's cap counts.
func encodedSize(e Event) int {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(e)
	return encoded.Len() - len("\n")
}

// cutLineToFit cuts the text of one line's events so that together they
// encode within limit bytes where cutting can achieve that. Each event keeps
// as much text as the limit allows once the events after it are left the
// least room they can take.
func cutLineToFit(events []Event, line []int, limit int) {
	least := make([]int, len(line))
	reserved := 0
	for n, index := range line {
		emptied := events[index]
		least[n] = cutToFit(&emptied, 0)
		reserved += least[n]
	}
	for n, index := range line {
		reserved -= least[n]
		limit -= cutToFit(&events[index], limit-reserved)
	}
}

// cutToFit shortens the event's text at a UTF-8 boundary, recording the cut,
// until the event encodes within limit bytes or no text is left. An event
// that cutting cannot make smaller keeps its text. An event whose text is
// already cut keeps the size recorded for its whole text. It returns the
// event's encoded size.
func cutToFit(e *Event, limit int) int {
	whole := *e
	size := encodedSize(whole)
	if size <= limit || whole.Text == "" {
		return size
	}

	if !whole.TextCut {
		e.TextBytes, e.TextCut = len(whole.Text), true
	}
	fits := func(length int) bool {
		for length > 0 && length < len(whole.Text) && !utf8.RuneStart(whole.Text[length]) {
			length--
		}
		e.Text = whole.Text[:length]
		return encodedSize(*e) <= limit
	}
	kept := sort.Search(len(whole.Text), func(length int) bool { return !fits(length + 1) })
	fits(kept)
	if cut := encodedSize(*e); cut < size {
		return cut
	}
	*e = whole
	return size
}
