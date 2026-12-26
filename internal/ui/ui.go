// Package ui renders deterministic human and machine command reports and
// holds the help fragments that describe those reports.
package ui

import (
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/jmcampanini/esheep/internal/session"
)

// WriteSessionList writes a human session inventory table, after a line
// counting the sessions a limit left out, if any. Only when a listed session
// shares its ID does the table have a path column, filled in for such
// sessions. After the table come a line for each requested ID and the matched
// and searched counts.
func WriteSessionList(writer io.Writer, report session.ListReport, color bool) error {
	if report.OmittedSessions > 0 {
		if _, err := fmt.Fprintf(writer, "Showing %d of %d sessions; %d omitted by --limit.\n",
			len(report.Sessions), report.MatchedSessions, report.OmittedSessions); err != nil {
			return err
		}
	}
	headers := []string{"HARNESS", "ID", "STARTED", "ARCHIVE STATE", "ORIGIN", "PROJECTS", "TITLE"}
	showPaths := slices.ContainsFunc(report.Sessions, func(entry session.Session) bool { return report.SharedIDs.Has(entry.ID) })
	if showPaths {
		headers = append(headers, "PATH")
	}
	rows := make([][]string, 0, len(report.Sessions))
	for _, entry := range report.Sessions {
		row := []string{
			string(entry.Harness),
			dashIfEmpty(clean(entry.ID)),
			sessionTime(entry),
			sessionArchiveState(entry),
			formatOrigin(string(entry.Origin.Kind), entry.Origin.Evidence),
			dashIfEmpty(clean(strings.Join(entry.Projects, ", "))),
			dashIfEmpty(clean(entry.Title)),
		}
		if showPaths {
			path := ""
			if report.SharedIDs.Has(entry.ID) {
				path = clean(entry.Path)
			}
			row = append(row, dashIfEmpty(path))
		}
		rows = append(rows, row)
	}
	if err := writeTable(writer, headers, rows, color); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(writer); err != nil {
		return err
	}
	if err := writeRequestedIDs(writer, report.RequestedIDs, "passed every filter", "has no event in the period"); err != nil {
		return err
	}
	_, err := fmt.Fprintf(writer, "Matched %d of %d searched %s.\n",
		report.MatchedSessions, report.SearchedSessions, plural(report.SearchedSessions, "session", "sessions"))
	return err
}

// WriteSessionListJSON writes one complete session inventory JSON document.
func WriteSessionListJSON(writer io.Writer, report session.ListReport) error {
	if report.RequestedIDs == nil {
		report.RequestedIDs = []session.RequestedID{}
	}
	if report.Sessions == nil {
		report.Sessions = []session.Session{}
	}
	return writeJSON(writer, report)
}

// WriteSessionSearch writes a summary of the whole search, with a line for
// each requested ID, then the page's matching sessions grouped with their
// hits, each hit addressed as a line number within the transcript and followed
// by its text when the report carries it. Only a session that shares its ID
// has its path. fromEnd says the page kept each session's last hits, so the
// hits it left out come earlier in the transcript.
func WriteSessionSearch(writer io.Writer, report session.SearchReport, fromEnd bool) error {
	omitted := "more"
	if fromEnd {
		omitted = "earlier"
	}
	if err := writeSearchSummary(writer, report); err != nil {
		return err
	}
	if err := writeRequestedIDs(writer, report.RequestedIDs, "has a matching event", "has no matching event"); err != nil {
		return err
	}
	for _, entry := range report.Sessions {
		if _, err := fmt.Fprintln(writer); err != nil {
			return err
		}
		if err := writeSessionHeader(writer, entry.Session, report.SharedIDs.Has(entry.ID)); err != nil {
			return err
		}
		width := 0
		for _, hit := range entry.Hits {
			width = max(width, len(eventLabel(hit.Kind, hit.Role, hit.Tool)))
		}
		for _, hit := range entry.Hits {
			marker := ""
			if hit.Error {
				marker = "error  "
			}
			if _, err := fmt.Fprintf(writer, "  :%-6d %-*s  %s  %s  %s%s\n", hit.Line, width, eventLabel(hit.Kind, hit.Role, hit.Tool),
				eventTime(hit.Timestamp), eventMetadata(hit.Origin, hit.CallID, hit.ParentCallID, hit.Sandbox), marker, clean(hit.Excerpt)); err != nil {
				return err
			}
			if err := writeEventText(writer, hit.Text, hit.TextCut, hit.TextBytes); err != nil {
				return err
			}
		}
		if entry.OmittedHits > 0 {
			if _, err := fmt.Fprintf(writer, "  %d %s %s in this session\n", entry.OmittedHits, omitted, plural(entry.OmittedHits, "hit", "hits")); err != nil {
				return err
			}
		}
	}
	return nil
}

// WriteSessionRead writes one session's selected events with their text,
// each addressed as a line number within the canonical transcript path. A
// count stands in wherever the session's other events are not shown, and the
// last line reports what the size cap left out. A partial report names its
// missing line ranges before the events.
func WriteSessionRead(writer io.Writer, report session.ReadReport) error {
	if err := writeSessionHeader(writer, report.Session, true); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(writer, "Showing %d of %d %s.\n", len(report.Events), report.TotalEvents, plural(report.TotalEvents, "event", "events")); err != nil {
		return err
	}
	if report.Partial {
		if _, err := fmt.Fprintf(writer, "PARTIAL: %d --line %s selected no event:\n", len(report.MissingLines), plural(len(report.MissingLines), "value", "values")); err != nil {
			return err
		}
	}
	for _, missing := range report.MissingLines {
		if _, err := fmt.Fprintf(writer, "  --line %s: %s: %s\n", clean(missing.Lines), missing.Reason, clean(missing.Message)); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(writer); err != nil {
		return err
	}

	shown := 0
	for _, event := range report.Events {
		if err := writeEventsNotShown(writer, event.Position-shown-1); err != nil {
			return err
		}
		shown = event.Position
		if err := writeReadEvent(writer, event); err != nil {
			return err
		}
	}
	if err := writeEventsNotShown(writer, report.TotalEvents-shown); err != nil {
		return err
	}

	if report.OmittedEvents == 0 {
		return nil
	}
	resume := ""
	if report.NextLine != nil {
		resume = fmt.Sprintf(", resume at line %[1]d (--line %[1]d- reads on to the end)", *report.NextLine)
	}
	_, err := fmt.Fprintf(writer, "\n%d selected %s left out by the size cap; raise --max-bytes%s, or pass --all.\n",
		report.OmittedEvents, plural(report.OmittedEvents, "event", "events"), resume)
	return err
}

func writeReadEvent(writer io.Writer, event session.Event) error {
	markers := ""
	if len(event.OmittedContent) != 0 {
		markers += " omitted_content=" + clean(strings.Join(event.OmittedContent, ","))
	}
	if event.Error {
		markers += "  error"
	}
	if _, err := fmt.Fprintf(writer, ":%d  %s  %s  %s%s\n", event.Line, eventLabel(event.Kind, event.Role, event.Tool),
		eventTime(event.Timestamp), eventMetadata(event.Origin, event.CallID, event.ParentCallID, event.Sandbox), markers); err != nil {
		return err
	}
	return writeEventText(writer, event.Text, event.TextCut, event.TextBytes)
}

// writeEventText writes an event's text indented under its line, then a note
// when a cap cut the text from textBytes bytes.
func writeEventText(writer io.Writer, text string, cut bool, textBytes int) error {
	if text != "" {
		for _, line := range strings.Split(text, "\n") {
			if _, err := fmt.Fprintln(writer, strings.TrimRight("    "+strings.Map(printableKeepingTabs, line), " ")); err != nil {
				return err
			}
		}
	}
	if !cut {
		return nil
	}
	_, err := fmt.Fprintf(writer, "    (text cut: %d of %d bytes shown)\n", len(text), textBytes)
	return err
}

func writeEventsNotShown(writer io.Writer, count int) error {
	if count == 0 {
		return nil
	}
	_, err := fmt.Fprintf(writer, "  (%d %s not shown)\n", count, plural(count, "event", "events"))
	return err
}

// WriteSessionReadJSON writes one complete session events JSON document.
func WriteSessionReadJSON(writer io.Writer, report session.ReadReport) error {
	if report.Events == nil {
		report.Events = []session.Event{}
	}
	if report.MissingLines == nil {
		report.MissingLines = []session.MissingLines{}
	}
	return writeJSON(writer, report)
}

// writeSessionHeader writes a line describing the session and, under showPath,
// a line with its path.
func writeSessionHeader(writer io.Writer, entry session.Session, showPath bool) error {
	header := []string{string(entry.Harness), "id=" + clean(entry.ID), sessionTime(entry)}
	if len(entry.Projects) != 0 {
		header = append(header, clean(strings.Join(entry.Projects, ", ")))
	}
	if entry.Title != "" {
		header = append(header, clean(entry.Title))
	}
	header = append(header, sessionArchiveState(entry))
	header = append(header, "origin="+formatOrigin(string(entry.Origin.Kind), entry.Origin.Evidence))
	if _, err := fmt.Fprintln(writer, strings.Join(header, "  ")); err != nil {
		return err
	}
	if !showPath {
		return nil
	}
	_, err := fmt.Fprintln(writer, clean(entry.Path))
	return err
}

func writeSearchSummary(writer io.Writer, report session.SearchReport) error {
	returnedHits := 0
	for _, entry := range report.Sessions {
		returnedHits += len(entry.Hits)
	}
	lines := []string{
		fmt.Sprintf("Matched %d of %d searched %s and %d %s; showing %d %s and %d %s.",
			report.MatchedSessions, report.SearchedSessions, plural(report.SearchedSessions, "session", "sessions"),
			report.MatchedHits, plural(report.MatchedHits, "hit", "hits"),
			len(report.Sessions), plural(len(report.Sessions), "session", "sessions"),
			returnedHits, plural(returnedHits, "hit", "hits")),
		"Sources: " + formatSources(report.Sources) + ".",
	}
	if report.NextCursor != nil {
		lines = append(lines, fmt.Sprintf("%d more %s; next page: --cursor %s",
			report.RemainingSessions, plural(report.RemainingSessions, "session", "sessions"), *report.NextCursor))
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(writer, line); err != nil {
			return err
		}
	}
	return nil
}

// writeRequestedIDs writes one line for each requested ID, saying what the
// scan found for it. matched and noEvents complete a sentence about a
// transcript that matched and one that was searched without a match. The ID
// is quoted so that IDs differing only in whitespace stay distinct.
func writeRequestedIDs(writer io.Writer, ids []session.RequestedID, matched, noEvents string) error {
	for _, entry := range ids {
		outcomes := make([]string, 0, len(entry.Transcripts))
		for _, transcript := range entry.Transcripts {
			outcomes = append(outcomes, clean(transcript.Path)+" "+transcriptOutcome(transcript, matched, noEvents))
		}
		if len(outcomes) == 0 {
			outcomes = append(outcomes, unseenOutcome(entry))
		}
		if _, err := fmt.Fprintf(writer, "ID %q: %s: %s.\n", entry.ID, entry.Status, strings.Join(outcomes, "; ")); err != nil {
			return err
		}
	}
	return nil
}

func transcriptOutcome(transcript session.RequestedTranscript, matched, noEvents string) string {
	switch transcript.Status {
	case session.IDMatched:
		return matched
	case session.IDNoMatchingEvents:
		return "was searched and " + noEvents
	case session.IDUnreadable:
		return "carries this ID but was not read in full"
	}
	switch transcript.Reason {
	case session.ReasonSubagent:
		return "is a subagent session (pass --subagents to include it)"
	case session.ReasonNoConversation:
		return "has no saved conversation event"
	default:
		return "was left out by --" + string(transcript.Reason)
	}
}

func unseenOutcome(entry session.RequestedID) string {
	switch {
	case entry.Status == session.IDNotFound:
		return "no transcript under the searched roots carries this ID"
	case entry.Reason == session.ReasonSinceSkippedTranscripts:
		return "not seen, but may exist in a transcript --since skipped by modification time (omit --since to check those)"
	default:
		return "not seen, but may exist because the scan is incomplete"
	}
}

// formatSources lists searched roots as matched-session counts per harness,
// then every other root with its status.
func formatSources(sources []session.Source) string {
	var searched []session.Harness
	counts := make(map[session.Harness]int)
	var other []string
	for _, source := range sources {
		if source.Status != session.SourceSearched {
			other = append(other, strings.TrimSpace(fmt.Sprintf("%s %s %s", source.Harness, source.Status, clean(source.Path))))
			continue
		}
		if _, seen := counts[source.Harness]; !seen {
			searched = append(searched, source.Harness)
		}
		counts[source.Harness] += source.MatchedSessions
	}
	parts := make([]string, 0, len(searched)+len(other))
	for _, harness := range searched {
		parts = append(parts, fmt.Sprintf("%s %d", harness, counts[harness]))
	}
	parts = append(parts, other...)
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

func plural(count int, singular, many string) string {
	if count == 1 {
		return singular
	}
	return many
}

// WriteSessionSearchJSON streams one JSON document. Encoding errors leave
// the writer untouched. A write failure can leave a partial document.
func WriteSessionSearchJSON(writer io.Writer, report session.SearchReport) error {
	if report.RequestedIDs == nil {
		report.RequestedIDs = []session.RequestedID{}
	}
	if report.Sessions == nil {
		report.Sessions = []session.Match{}
	}
	if report.Sources == nil {
		report.Sources = []session.Source{}
	}

	options := []jsonv2.Options{json.DefaultOptionsV1(), jsontext.EscapeForHTML(false)}
	if isTerminal(writer) {
		options = append(options, jsontext.WithIndent("  "))
	}
	skipStringContents := jsonv2.MarshalToFunc(func(enc *jsontext.Encoder, _ string) error {
		return enc.WriteToken(jsontext.String(""))
	})
	encoder := jsontext.NewEncoder(io.Discard, options...)
	if err := jsonv2.MarshalEncode(encoder, &report, jsonv2.WithMarshalers(skipStringContents)); err != nil {
		return err
	}

	output := searchJSONOutput{writer: writer}
	encoder.Reset(&output, options...)
	err := jsonv2.MarshalEncode(encoder, &report)
	return cmp.Or(output.writeErr, err)
}

type searchJSONOutput struct {
	writer   io.Writer
	writeErr error
}

func (w *searchJSONOutput) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	w.writeErr = err
	return n, err
}

// WriteSessionDiagnostics writes actionable human session diagnostics.
func WriteSessionDiagnostics(writer io.Writer, diagnostics []session.Diagnostic) error {
	for _, diagnostic := range diagnostics {
		location := diagnostic.Path
		if diagnostic.Harness != "" {
			location += " [" + string(diagnostic.Harness) + "]"
		}
		if _, err := fmt.Fprintf(writer, "%s: %s: %s\n", clean(location), diagnostic.Code, clean(diagnostic.Message)); err != nil {
			return err
		}
	}
	return nil
}

func sessionTime(entry session.Session) string {
	when := entry.StartedAt
	if when.IsZero() {
		when = entry.ModifiedAt
	}
	if when.IsZero() {
		return "-"
	}
	return when.Local().Format("2006-01-02 15:04")
}

func sessionArchiveState(entry session.Session) string {
	if entry.Archived {
		return "archived"
	}
	return "active"
}

func eventLabel(kind session.EventKind, role session.Role, tool string) string {
	if tool == "" {
		tool = "?"
	}
	switch kind {
	case session.KindToolCall:
		return "call:" + clean(tool)
	case session.KindToolResult:
		return "result:" + clean(tool)
	}
	return clean(string(role))
}

func eventTime(timestamp time.Time) string {
	if timestamp.IsZero() {
		return "-"
	}
	return timestamp.Local().Format("2006-01-02 15:04:05")
}

func eventMetadata(origin session.EventOrigin, callID, parentCallID string, sandbox *session.Sandbox) string {
	metadata := "origin=" + formatOrigin(string(origin.Kind), origin.Evidence)
	if callID != "" {
		metadata += " call_id=" + clean(callID)
	}
	if parentCallID != "" {
		metadata += " parent_call_id=" + clean(parentCallID)
	}
	if sandbox != nil {
		metadata += " sandbox=" + string(sandbox.Execution)
		if sandbox.Policy != "" {
			metadata += " policy=" + clean(sandbox.Policy)
		}
		if sandbox.EscalationRequested != nil {
			metadata += fmt.Sprintf(" escalation_requested=%t", *sandbox.EscalationRequested)
		} else {
			metadata += " escalation_requested=unknown"
		}
	}
	return metadata
}

func formatOrigin(kind string, evidence map[string]string) string {
	parts := []string{clean(kind)}
	for _, key := range slices.Sorted(maps.Keys(evidence)) {
		parts = append(parts, clean(key)+"="+clean(evidence[key]))
	}
	return strings.Join(parts, " ")
}

func dashIfEmpty(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func writeTable(writer io.Writer, headers []string, rows [][]string, color bool) error {
	lines := append([][]string{headers}, rows...)
	widths := make([]int, len(headers)-1)
	for _, line := range lines {
		for column := range widths {
			widths[column] = max(widths[column], lipgloss.Width(line[column]))
		}
	}

	header := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("63"))
	var output strings.Builder
	for row, line := range lines {
		output.WriteByte(' ')
		for column, cell := range line {
			if color && row == 0 {
				cell = header.Render(cell)
			}
			output.WriteString(cell)
			if column < len(widths) {
				output.WriteString(strings.Repeat(" ", widths[column]-lipgloss.Width(cell)+2))
			}
		}
		output.WriteByte('\n')
	}
	_, err := io.WriteString(writer, output.String())
	return err
}

func writeJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	if isTerminal(writer) {
		encoder.SetIndent("", "  ")
	}
	return encoder.Encode(value)
}

func clean(value string) string {
	return strings.Join(strings.Fields(strings.Map(printable, value)), " ")
}

func printableKeepingTabs(character rune) rune {
	if character == '\t' {
		return character
	}
	return printable(character)
}

// printable replaces terminal control and format characters with a space.
func printable(character rune) rune {
	if unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
		return ' '
	}
	return character
}
