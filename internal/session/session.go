// Package session reads historical harness session transcripts in place.
//
// Transcripts are harness-owned, read-only inputs. The package never creates,
// updates, or deletes anything under a session root and keeps no derived
// state; every result points back at the canonical transcript file.
package session

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Harness identifies one supported session producer.
type Harness string

// Supported harnesses.
const (
	HarnessChatGPTWork  Harness = "chatgpt-work"
	HarnessClaude       Harness = "claude"
	HarnessClaudeCowork Harness = "claude-cowork"
	HarnessCodex        Harness = "codex"
	HarnessPi           Harness = "pi"
)

// ParseHarness converts a user-supplied harness name.
func ParseHarness(value string) (Harness, error) {
	switch Harness(value) {
	case HarnessChatGPTWork, HarnessClaude, HarnessClaudeCowork, HarnessCodex, HarnessPi:
		return Harness(value), nil
	default:
		return "", fmt.Errorf("session: unknown harness %q (expected chatgpt-work, claude, claude-cowork, codex, or pi)", value)
	}
}

// Role identifies the transcript channel, not human authorship.
type Role string

// Event roles. RoleTool covers both tool calls and tool results; RoleRaw
// marks hits from raw byte-level searches.
const (
	RoleAssistant Role = "assistant"
	RoleRaw       Role = "raw"
	RoleTool      Role = "tool"
	RoleUser      Role = "user"
)

// ParseRole converts a user-supplied role name.
func ParseRole(value string) (Role, error) {
	switch Role(value) {
	case RoleAssistant, RoleTool, RoleUser:
		return Role(value), nil
	default:
		return "", fmt.Errorf("session: unknown role %q (expected user, assistant, or tool)", value)
	}
}

// parseRoles converts user-supplied role names, keeping each role once.
func parseRoles(values []string) ([]Role, error) {
	var roles []Role
	for _, value := range values {
		role, err := ParseRole(value)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	return roles, nil
}

// selectsRole reports whether roles include role. Empty roles include all.
func selectsRole(roles []Role, role Role) bool {
	return len(roles) == 0 || slices.Contains(roles, role)
}

// joinRoles formats roles as one comma-separated flag value.
func joinRoles(roles []Role) string {
	names := make([]string, 0, len(roles))
	for _, role := range roles {
		names = append(names, string(role))
	}
	return strings.Join(names, ",")
}

// event is one interpreted transcript record component. structured marks a
// tool call whose text its grammar records as JSON arguments rather than as
// plain text such as a script. textless names the types of a tool result's
// recorded content blocks that text does not carry. An event's text is valid
// only until the scan visits the next event.
type event struct {
	callID       string
	failed       bool
	kind         EventKind
	line         int
	origin       EventOrigin
	parentCallID string
	role         Role
	sandbox      *Sandbox
	structured   bool
	subagent     bool
	text         recordedText
	textless     []string
	timestamp    time.Time
	tool         string
}

// input returns the arguments of a structured call, or the zero jsonValue when
// its text is not one JSON value.
func (e *event) input() jsonValue {
	if line, ok := e.text.(jsonLine); ok {
		return jsonValue(line)
	}
	text, _ := e.text.(jsonText)
	return text.parse()
}

// Session is metadata about one historical session transcript. Path is the
// canonical transcript file; best-effort fields may be zero when a grammar
// does not record them.
type Session struct {
	Archived   bool      `json:"archived"`
	Harness    Harness   `json:"harness"`
	ID         string    `json:"id"`
	ModifiedAt time.Time `json:"modified_at"`
	Origin     Origin    `json:"origin"`
	Path       string    `json:"path"`
	Projects   []string  `json:"projects"`
	StartedAt  time.Time `json:"started_at,omitzero"`
	Subagent   bool      `json:"subagent"`
	Title      string    `json:"title,omitempty"`
}

// Hit is one matching event addressed by its transcript line number.
// CallID joins calls and results within a Path and ParentCallID.
// ParentCallID names the spawning call in the enclosing Cowork scope.
// An empty CallID means the relationship is unknown. Text is the event's
// recorded text when requested. TextCut marks text shortened to a cap, and
// TextBytes is then the size of the whole recorded text.
type Hit struct {
	CallID       string      `json:"call_id,omitempty"`
	Error        bool        `json:"error,omitempty"`
	Excerpt      string      `json:"excerpt"`
	Kind         EventKind   `json:"kind"`
	Line         int         `json:"line"`
	Origin       EventOrigin `json:"origin"`
	ParentCallID string      `json:"parent_call_id,omitempty"`
	Role         Role        `json:"role"`
	Sandbox      *Sandbox    `json:"sandbox,omitempty"`
	Text         string      `json:"text,omitempty"`
	TextBytes    int         `json:"text_bytes,omitempty"`
	TextCut      bool        `json:"text_cut,omitempty"`
	Timestamp    time.Time   `json:"timestamp,omitzero"`
	Tool         string      `json:"tool,omitempty"`

	// position finds the hit again in its transcript: its 1-based place
	// among the events a scan visits, or its line number for a raw hit.
	position int
}

// Match is one session together with its returned matching events, in
// transcript line order. MatchedHits counts every matching event in the
// session; OmittedHits counts the matching events a page left out.
type Match struct {
	Session
	Hits        []Hit `json:"hits"`
	MatchedHits int   `json:"matched_hits"`
	OmittedHits int   `json:"omitted_hits"`

	adapter adapter
}

// Diagnostic is a stable record of a session-reading issue.
type Diagnostic struct {
	Code    string  `json:"code"`
	Harness Harness `json:"harness,omitempty"`
	Message string  `json:"message,omitempty"`
	Path    string  `json:"path,omitempty"`
}

// Diagnostic codes.
const (
	codeMalformedLines   = "malformed-lines"
	codeMetadataInvalid  = "metadata-invalid"
	codeMetadataRead     = "metadata-read"
	codeRootDisabled     = "root-disabled"
	codeRootMissing      = "root-missing"
	codeRootUnusable     = "root-unusable"
	codeSubagentExcluded = "subagent-excluded"
	codeTranscriptRead   = "transcript-read"
	codeUndatedEvents    = "undated-events"
	codeWalk             = "walk"
)

// affectsCompleteness reports whether a diagnostic means results may be
// missing sessions or hits. A missing root is a skipped harness, and
// malformed lines are tolerated, so neither makes a report incomplete.
func affectsCompleteness(code string) bool {
	return code == codeRootUnusable || code == codeTranscriptRead || code == codeMetadataRead || code == codeWalk
}

// ListReport is the historical session inventory. MatchedSessions counts every
// session the filter selected; OmittedSessions counts those Limit left out.
// SearchedSessions counts the sessions that passed every other filter and,
// under a period, were scanned for an event in it. Its JSON form omits
// Diagnostics, which commands print on stderr, and SharedIDs, because every
// JSON session has its path.
type ListReport struct {
	Complete         bool          `json:"complete"`
	Diagnostics      []Diagnostic  `json:"-"`
	MatchedSessions  int           `json:"matched_sessions"`
	OmittedSessions  int           `json:"omitted_sessions"`
	Period           Period        `json:"period"`
	RequestedIDs     []RequestedID `json:"requested_ids"`
	SearchedSessions int           `json:"searched_sessions"`
	Sessions         []Session     `json:"sessions"`
	SharedIDs        SharedIDs     `json:"-"`
}

// SearchReport contains the sessions whose transcripts matched a query.
// MatchedSessions, MatchedHits, RequestedIDs, SearchedSessions, SharedIDs, and
// Sources describe the whole search; Sessions, RemainingSessions, HasMore, and
// NextCursor describe the page Paginate selected. SearchedSessions counts the
// sessions that passed the filters and were read without an error. Its JSON
// form omits Diagnostics and SharedIDs, as ListReport's does.
type SearchReport struct {
	Complete          bool          `json:"complete"`
	Diagnostics       []Diagnostic  `json:"-"`
	HasMore           bool          `json:"has_more"`
	MatchedHits       int           `json:"matched_hits"`
	MatchedSessions   int           `json:"matched_sessions"`
	NextCursor        *string       `json:"next_cursor"`
	Period            Period        `json:"period"`
	RemainingSessions int           `json:"remaining_sessions"`
	RequestedIDs      []RequestedID `json:"requested_ids"`
	SearchedSessions  int           `json:"searched_sessions"`
	Sessions          []Match       `json:"sessions"`
	SharedIDs         SharedIDs     `json:"-"`
	Sources           []Source      `json:"sources"`
}

// Source is one session root a search considered and the sessions it
// contributed. Disabled roots have no path.
type Source struct {
	Harness         Harness      `json:"harness"`
	MatchedSessions int          `json:"matched_sessions"`
	Path            string       `json:"path,omitempty"`
	Status          SourceStatus `json:"status"`
}

// SourceStatus reports what became of one session root.
type SourceStatus string

// Source statuses.
const (
	SourceDisabled SourceStatus = "disabled"
	SourceMissing  SourceStatus = "missing"
	SourceSearched SourceStatus = "searched"
	SourceUnusable SourceStatus = "unusable"
)

// Roots locates session storage. Codex and ChatGPT Work share active and
// archive roots, and CodexHome holds the title index of both. Empty roots
// are omitted; an explicitly selected harness with no roots produces a
// diagnostic. Callers resolve root aliases.
type Roots struct {
	Claude                string
	ClaudeCowork          string
	CodexArchivedSessions string
	CodexHome             string
	CodexSessions         string
	Pi                    string
}

// ArchiveState selects active transcripts, archived transcripts, or both.
// Its zero value selects both.
type ArchiveState string

// Supported archive selections.
const (
	ArchiveAll      ArchiveState = ""
	ArchiveActive   ArchiveState = "active"
	ArchiveArchived ArchiveState = "archived"
)

// ParseArchiveState converts a user-supplied archive selection.
func ParseArchiveState(value string) (ArchiveState, error) {
	switch value {
	case "all":
		return ArchiveAll, nil
	case "active":
		return ArchiveActive, nil
	case "archived":
		return ArchiveArchived, nil
	default:
		return ArchiveAll, fmt.Errorf("session: unknown archive state %q (expected all, active, or archived)", value)
	}
}

// Period echoes resolved event-time bounds, with null for each open bound.
type Period struct {
	Since *time.Time `json:"since"`
	Until *time.Time `json:"until"`
}

// Filter selects sessions by metadata and events by recorded time. A zero
// Filter selects every main session; subagents require IncludeSubagents.
type Filter struct {
	ArchiveState ArchiveState
	// ExcludeIDs removes the sessions IDs would select, and wins over IDs.
	ExcludeIDs []string
	Harnesses  []Harness
	// IDs selects any exact, case-sensitive ID; Cowork also accepts its local_ component.
	// An empty slice leaves IDs unrestricted.
	IDs              []string
	IncludeSubagents bool
	Project          string
	Since            time.Time
	Until            time.Time
}

func (f Filter) hasPeriod() bool {
	return !f.Since.IsZero() || !f.Until.IsZero()
}

func (f Filter) contains(t time.Time) bool {
	return !t.IsZero() && (f.Since.IsZero() || !t.Before(f.Since)) && (f.Until.IsZero() || t.Before(f.Until))
}

func (f Filter) period() Period {
	var period Period
	if !f.Since.IsZero() {
		period.Since = &f.Since
	}
	if !f.Until.IsZero() {
		period.Until = &f.Until
	}
	return period
}

func (f Filter) ids() idFilter {
	return idFilter{exclude: f.ExcludeIDs, include: f.IDs}
}

type idFilter struct {
	exclude []string
	include []string
}

// matches takes every ID that names one session.
func (ids idFilter) matches(names ...string) bool {
	named := func(id string) bool { return slices.Contains(names, id) }
	if slices.ContainsFunc(ids.exclude, named) {
		return false
	}
	return len(ids.include) == 0 || slices.ContainsFunc(ids.include, named)
}

// SearchQuery selects events within a session transcript. A nil Pattern
// matches every event that passes the structural criteria. In a tool call's
// structured input, Pattern matches one decoded name or scalar at a time. Args
// selects the calls that satisfy every filter in it. Raw matches
// Pattern against undecoded transcript lines and ignores the structural
// criteria. Roles selects events of any listed role; an empty slice selects
// every role. ScriptCalls also considers the commands and MCP calls a Codex
// script ran without failing.
type SearchQuery struct {
	Args                []ArgFilter
	CaptureText         *TextCapture
	ErrorsOnly          bool
	EscalationRequested bool
	Sandbox             SandboxExecution
	Pattern             *regexp.Regexp
	Raw                 bool
	Roles               []Role
	ScriptCalls         bool
	Tool                string

	needle *needle
}

// dateTimeForm is the date-time syntax ParseSince accepts, which is stricter
// than the layouts time.Parse reads: two-digit fields, a period before at
// most nine fractional digits, and an offset within a day.
var dateTimeForm = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d{1,9})?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)?)?$`)

// ParseSince interprets a lower bound as a day count
// ("7d"), a Go duration ("36h") subtracted from now, a local calendar date
// ("2026-08-01"), an RFC 3339 instant ("2026-08-01T15:04:05Z"), or a date-time
// without an offset in now's location ("2026-08-01T15:04:05" or
// "2026-08-01T15:04").
func ParseSince(value string, now time.Time) (time.Time, error) {
	if days, ok := strings.CutSuffix(value, "d"); ok {
		if n, err := time.ParseDuration(days + "h"); err == nil && !strings.ContainsAny(days, ".-") {
			return now.Add(-24 * n), nil
		}
	}
	if duration, err := time.ParseDuration(value); err == nil {
		if duration < 0 {
			return time.Time{}, fmt.Errorf("session: time %q must not be negative", value)
		}
		return now.Add(-duration), nil
	}
	if date, err := time.ParseInLocation("2006-01-02", value, now.Location()); err == nil {
		return date, nil
	}
	if dateTimeForm.MatchString(value) {
		if instant, err := time.Parse(time.RFC3339, value); err == nil {
			return instant, nil
		}
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04"} {
			if local, err := time.ParseInLocation(layout, value, now.Location()); err == nil {
				return local, nil
			}
		}
	}
	return time.Time{}, fmt.Errorf("session: time %q is not a day count (7d), duration (36h), local date (2026-01-02), local date-time (2026-01-02T15:04:05), or RFC 3339 instant (2026-01-02T15:04:05Z)", value)
}

// ParseUntil interprets an upper bound like ParseSince, but includes the
// entire local calendar day when value is a date.
func ParseUntil(value string, now time.Time) (time.Time, error) {
	if date, err := time.ParseInLocation("2006-01-02", value, now.Location()); err == nil {
		return date.AddDate(0, 0, 1), nil
	}
	return ParseSince(value, now)
}

// adapter interprets one harness grammar. Implementations own every fact
// about their format: layout, subagent marking, roles, and error flags.
type adapter interface {
	// discover returns transcript references under root in walk order.
	discover(root string, includeSubagents bool) ([]transcript, []Diagnostic)
	// meta must return an ineligible result for nonmatching IDs, rejecting them
	// before reading further metadata where possible.
	// Eligible transcripts retain their full best-effort metadata. Work and Cowork
	// transcripts require saved conversation events. On an error the session's
	// ID is empty unless the transcript established it first.
	meta(t transcript, ids idFilter) describedSession
	// scan interprets the transcript and calls visit once per event,
	// stopping when visit returns false and returning the count of unparseable
	// lines encountered before stopping.
	scan(path string, visit func(event) bool) (int, error)
}

// scriptCallAdapter is an adapter whose grammar records the calls a script
// ran and yields the ones that did not fail only on request.
type scriptCallAdapter interface {
	adapter
	// withScriptCalls returns the adapter that yields those calls too.
	withScriptCalls() adapter
}

// transcript is one discovered session file.
type transcript struct {
	identity fileIdentity
	modTime  time.Time
	path     string
	subagent bool
}

type located struct {
	adapter adapter
	session Session
	// source indexes the Source that discovered the session.
	source int
}

// List inventories historical sessions under the configured roots, most
// recently started first.
func List(ctx context.Context, roots Roots, filter Filter) ListReport {
	sessions, _, diagnostics, complete, requested, shared := collect(ctx, roots, filter, false)
	report := ListReport{Complete: complete, Diagnostics: diagnostics, Period: filter.period(), SharedIDs: shared}
	if !filter.hasPeriod() {
		for _, entry := range sessions {
			report.Sessions = append(report.Sessions, entry.session)
			requested.record(entry.session, IDMatched, "")
		}
		report.MatchedSessions = len(report.Sessions)
		report.SearchedSessions = len(report.Sessions)
		report.RequestedIDs = requested.report(report.Complete)
		return report
	}
	results := parallelMap(ctx, sessions, func(entry located) periodScan {
		return qualifiesInPeriod(entry, filter)
	})
	for index, result := range results {
		entry := sessions[index].session
		requested.record(entry, scannedStatus(result.scanned, result.qualified), "")
		if result.err != nil {
			report.Diagnostics = append(report.Diagnostics, Diagnostic{
				Code: codeTranscriptRead, Harness: entry.Harness, Message: result.err.Error(), Path: entry.Path,
			})
			report.Complete = false
			continue
		}
		if result.scanned {
			report.SearchedSessions++
		}
		if result.malformed > 0 {
			report.Diagnostics = append(report.Diagnostics, Diagnostic{
				Code: codeMalformedLines, Harness: entry.Harness,
				Message: fmt.Sprintf("skipped %d unparseable lines", result.malformed), Path: entry.Path,
			})
		}
		if result.qualified {
			report.Sessions = append(report.Sessions, entry)
		} else if result.undated > 0 {
			report.Diagnostics = append(report.Diagnostics, Diagnostic{
				Code: codeUndatedEvents, Harness: entry.Harness,
				Message: fmt.Sprintf("excluded session: %d events without a usable timestamp and none dated within the period", result.undated), Path: entry.Path,
			})
		}
	}
	report.MatchedSessions = len(report.Sessions)
	if ctx.Err() != nil {
		report.Complete = false
	}
	report.RequestedIDs = requested.report(report.Complete)
	return report
}

// scannedStatus is the outcome of a session that passed the filters. One the
// scan did not finish reading, because of an error or cancellation, is
// unreadable.
func scannedStatus(scanned, matched bool) IDStatus {
	switch {
	case !scanned:
		return IDUnreadable
	case matched:
		return IDMatched
	default:
		return IDNoMatchingEvents
	}
}

type periodScan struct {
	err       error
	malformed int
	qualified bool
	// scanned is false for an error and for a session cancellation skipped.
	scanned bool
	undated int
}

func qualifiesInPeriod(entry located, filter Filter) periodScan {
	var result periodScan
	result.malformed, result.err = entry.adapter.scan(entry.session.Path, func(e event) bool {
		if e.subagent && !filter.IncludeSubagents {
			return true
		}
		if e.timestamp.IsZero() {
			result.undated++
		} else if filter.contains(e.timestamp) {
			result.qualified = true
			return false
		}
		return true
	})
	result.scanned = result.err == nil
	return result
}

// Search scans matching sessions' transcripts and reports every session with
// at least one matching event, most recently started first. Paginate selects
// a bounded part of the report.
func Search(ctx context.Context, roots Roots, filter Filter, query SearchQuery) SearchReport {
	sessions, sources, diagnostics, complete, requested, shared := collect(ctx, roots, filter, query.ScriptCalls)
	report := SearchReport{Complete: complete, Diagnostics: diagnostics, Period: filter.period(), SharedIDs: shared, Sources: sources}
	if query.Pattern != nil {
		query.needle = newNeedle(query.Pattern)
	}

	results := parallelMap(ctx, sessions, func(entry located) scanResult {
		result := scanSession(entry, filter, query)
		if result.err != nil {
			result.hits = nil
		}
		result.scanned = result.err == nil
		return result
	})
	for index, result := range results {
		entry := sessions[index].session
		requested.record(entry, scannedStatus(result.scanned, len(result.hits) != 0), "")
		if result.err != nil {
			report.Diagnostics = append(report.Diagnostics, Diagnostic{
				Code: codeTranscriptRead, Harness: entry.Harness, Message: result.err.Error(), Path: entry.Path,
			})
			report.Complete = false
			continue
		}
		if result.scanned {
			report.SearchedSessions++
		}
		if result.malformed > 0 && !query.Raw {
			report.Diagnostics = append(report.Diagnostics, Diagnostic{
				Code:    codeMalformedLines,
				Harness: entry.Harness,
				Message: fmt.Sprintf("skipped %d unparseable lines", result.malformed),
				Path:    entry.Path,
			})
		}
		if len(result.hits) != 0 {
			report.Sessions = append(report.Sessions, Match{Session: entry, Hits: result.hits, MatchedHits: len(result.hits), adapter: sessions[index].adapter})
			report.MatchedHits += len(result.hits)
			report.Sources[sessions[index].source].MatchedSessions++
		}
		if result.undated > 0 {
			report.Diagnostics = append(report.Diagnostics, Diagnostic{
				Code: codeUndatedEvents, Harness: entry.Harness,
				Message: fmt.Sprintf("excluded %d matching events without a usable timestamp", result.undated), Path: entry.Path,
			})
		}
	}
	report.MatchedSessions = len(report.Sessions)
	slices.SortStableFunc(report.Sources, func(left, right Source) int {
		return cmp.Or(cmp.Compare(left.Harness, right.Harness), cmp.Compare(left.Path, right.Path))
	})
	if ctx.Err() != nil {
		report.Complete = false
	}
	report.RequestedIDs = requested.report(report.Complete)
	return report
}

type scanResult struct {
	err       error
	hits      []Hit
	malformed int
	// scanned is false for an error and for a session cancellation skipped.
	scanned bool
	undated int
}

func scanSession(entry located, filter Filter, query SearchQuery) scanResult {
	var result scanResult
	capture := query.CaptureText
	if capture != nil && capture.After.reached(entry.session) {
		capture = nil
	}
	if query.Raw {
		result.hits, result.err = scanRaw(entry.session.Path, query, capture)
		return result
	}
	pending := make(pendingText)
	position := 0
	result.malformed, result.err = entry.adapter.scan(entry.session.Path, func(e event) bool {
		position++
		if e.subagent && !filter.IncludeSubagents {
			return true
		}
		if len(pending) > 0 {
			pending.observe(e, result.hits, query.Sandbox)
		}
		undated := filter.hasPeriod() && e.timestamp.IsZero()
		if filter.hasPeriod() && !undated && !filter.contains(e.timestamp) {
			return true
		}
		hit, ok := matchEvent(&e, query)
		if !ok {
			return true
		}
		hit.position = position
		if capture != nil && !undated && pending.mayMatch(&hit, query, entry.session.Harness, len(result.hits)) {
			hit.setText(e.text.decode(), capture.MaxBytes)
		}
		result.hits = append(result.hits, hit)
		return true
	})
	// A later Claude result can supply the execution state of an earlier call.
	result.hits = slices.DeleteFunc(result.hits, func(hit Hit) bool {
		if !query.matchesSandbox(hit.Sandbox) {
			return true
		}
		if filter.hasPeriod() && hit.Timestamp.IsZero() {
			result.undated++
			return true
		}
		return false
	})
	return result
}

func scanRaw(path string, query SearchQuery, capture *TextCapture) ([]Hit, error) {
	var hits []Hit
	line := 1
	err := forEachBlock(path, func(block []byte) {
		candidates := query.needle.sweep(block)
		for start := 0; start < len(block); line++ {
			candidate := candidates.next(start)
			lineStart := start + lastNewline(block[start:candidate]) + 1
			line += bytes.Count(block[start:lineStart], []byte("\n"))
			if candidate == len(block) {
				return
			}
			data, _, _ := bytes.Cut(block[lineStart:], []byte("\n"))
			start = lineStart + len(data) + 1
			data = bytes.TrimRight(data, "\r")
			loc := query.needle.findIndexFrom(query.Pattern, data, min(candidate-lineStart, len(data)))
			if hit, ok := rawHit(line, data, loc); ok {
				if capture != nil {
					hit.setText(data, capture.MaxBytes)
				}
				hits = append(hits, hit)
			}
		}
	})
	return hits, err
}

func rawHit(line int, data []byte, loc []int) (Hit, bool) {
	if loc == nil {
		return Hit{}, false
	}
	return Hit{Excerpt: excerpt(data, loc), Kind: KindRaw, Line: line, Origin: EventOrigin{Kind: EventOriginUnknown}, Role: RoleRaw, position: line}, true
}

func (q SearchQuery) matchesSandbox(s *Sandbox) bool {
	if q.Sandbox != "" && (s == nil || s.Execution != q.Sandbox) {
		return false
	}
	return q.matchesEscalation(s)
}

func (q SearchQuery) matchesEscalation(s *Sandbox) bool {
	return !q.EscalationRequested || (s != nil && s.EscalationRequested != nil && *s.EscalationRequested)
}

func matchEvent(e *event, query SearchQuery) (Hit, bool) {
	if query.Sandbox != "" || query.EscalationRequested {
		if e.sandbox == nil || (!query.ErrorsOnly && e.kind != KindToolCall) {
			return Hit{}, false
		}
	}
	if !selectsRole(query.Roles, e.role) {
		return Hit{}, false
	}
	if query.Tool != "" && !strings.EqualFold(e.tool, query.Tool) {
		return Hit{}, false
	}
	if query.ErrorsOnly && !e.failed {
		return Hit{}, false
	}
	found, ok := query.matchText(e)
	if !ok {
		return Hit{}, false
	}
	return Hit{
		CallID:       e.callID,
		Error:        e.failed,
		Excerpt:      found,
		Kind:         e.kind,
		Line:         e.line,
		Origin:       e.origin,
		ParentCallID: e.parentCallID,
		Role:         e.role,
		Sandbox:      e.sandbox,
		Timestamp:    e.timestamp,
		Tool:         e.tool,
	}, true
}

// matchText applies the pattern and argument filters to an event. It returns
// an excerpt of the text around the pattern's match.
func (q SearchQuery) matchText(e *event) (string, bool) {
	if q.Pattern == nil && len(q.Args) == 0 {
		return excerpt(e.text.decode(), nil), true
	}
	if e.structured {
		if input := e.input(); input.present() {
			m := q.matchInput(input)
			if !m.matched() {
				return "", false
			}
			if q.Pattern == nil {
				return excerpt(e.text.decode(), nil), true
			}
			return m.excerpt, true
		}
	}
	if len(q.Args) != 0 {
		return "", false
	}
	text := e.text.decode()
	loc := q.needle.findIndex(q.Pattern, text)
	if loc == nil {
		return "", false
	}
	return excerpt(text, loc), true
}

// collect discovers, describes, filters, and orders the sessions in scope and
// reports the session roots it considered. An ID names a session whether or
// not it is a subagent, so an ID filter identifies subagent transcripts too
// and diagnoses the matches it leaves out as subagents. A transcript left
// out as a subagent does not claim its file, so another path to that file is
// still collected. scriptCalls has Codex transcripts also yield the commands
// and MCP calls a script ran without failing. The returned requestedIDs holds
// the transcripts left out here; the caller records what became of the rest.
// The returned SharedIDs also counts the sessions the filters left out.
func collect(ctx context.Context, roots Roots, filter Filter, scriptCalls bool) ([]located, []Source, []Diagnostic, bool, *requestedIDs, SharedIDs) {
	requested := newRequestedIDs(filter.IDs)
	var diagnostics []Diagnostic
	selectedRoots := harnessRoots(roots, filter.Harnesses, scriptCalls)
	if len(filter.Harnesses) != 0 {
		diagnostics = disabledHarnessDiagnostics(selectedRoots)
	}

	complete := true
	carried := make(map[string]struct{})
	shared := make(SharedIDs)
	var sessions []located
	var sources []Source
	seen := make(map[fileIdentity]struct{})
	seenRoots := make(map[string]struct{})
	const clockSkewMargin = 24 * time.Hour
	mtimeCutoff := filter.Since.Add(-clockSkewMargin)
	for _, root := range selectedRoots {
		if filter.ArchiveState == ArchiveArchived && root.harness != HarnessCodex && root.archiveState == ArchiveActive {
			continue
		}
		if root.root == "" {
			configured := slices.ContainsFunc(selectedRoots, func(other harnessRoot) bool { return other.harness == root.harness && other.root != "" })
			listed := slices.ContainsFunc(sources, func(source Source) bool { return source.Harness == root.harness })
			if !configured && !listed {
				sources = append(sources, Source{Harness: root.harness, Status: SourceDisabled})
			}
			continue
		}
		if _, duplicate := seenRoots[root.root]; duplicate {
			continue
		}
		seenRoots[root.root] = struct{}{}
		transcripts, status, rootDiagnostics := discoverRoot(root, filter.IncludeSubagents || len(filter.IDs) != 0)
		diagnostics = append(diagnostics, rootDiagnostics...)
		source := len(sources)
		sources = append(sources, Source{Harness: root.harness, Path: root.root, Status: status})

		kept := transcripts[:0]
		for _, t := range transcripts {
			if _, duplicate := seen[t.identity]; duplicate {
				continue
			}
			excluded := t.subagent && !filter.IncludeSubagents
			if !excluded {
				seen[t.identity] = struct{}{}
			}
			if filter.ArchiveState != ArchiveAll && root.archiveState != ArchiveAll && root.archiveState != filter.ArchiveState {
				continue
			}
			if excluded && len(filter.IDs) == 0 {
				continue
			}
			if !filter.Since.IsZero() && t.modTime.Before(mtimeCutoff) {
				requested.sinceSkipped = true
				continue
			}
			kept = append(kept, t)
		}

		metas := parallelMap(ctx, kept, func(t transcript) describedSession {
			meta := root.adapter.meta(t, filter.ids())
			if meta.eligible && meta.err == nil && meta.session.Origin.Kind == OriginUnknown {
				meta.err = recognizeConvention(root.adapter, &meta.session)
			}
			if root.archiveState != ArchiveAll {
				meta.session.Archived = root.archiveState == ArchiveArchived
			}
			if meta.session.Projects == nil {
				meta.session.Projects = []string{}
			}
			return meta
		})
		for _, meta := range metas {
			diagnostics = append(diagnostics, meta.diagnostics...)
			if meta.err != nil {
				diagnostics = append(diagnostics, Diagnostic{
					Code: codeTranscriptRead, Harness: meta.session.Harness, Message: meta.err.Error(), Path: meta.session.Path,
				})
				requested.record(meta.session, IDUnreadable, "")
				continue
			}
			if !meta.eligible || meta.session.Path == "" {
				reason := ReasonNoConversation
				if slices.ContainsFunc(filter.ExcludeIDs, meta.session.carriesID) {
					reason = ReasonExcludeID
				}
				requested.record(meta.session, IDExcluded, reason)
				continue
			}
			for _, name := range meta.session.names() {
				if _, repeated := carried[name]; repeated {
					shared[name] = struct{}{}
				}
				carried[name] = struct{}{}
			}
			if reason := filter.exclusion(meta.session); reason != "" {
				requested.record(meta.session, IDExcluded, reason)
				if reason == ReasonSubagent && len(filter.IDs) != 0 {
					diagnostics = append(diagnostics, Diagnostic{
						Code: codeSubagentExcluded, Harness: meta.session.Harness, Path: meta.session.Path,
						Message: fmt.Sprintf("session %q matches --id but is a subagent session; pass --subagents to include subagent sessions", meta.session.ID),
					})
				}
				continue
			}
			sessions = append(sessions, located{adapter: root.adapter, session: meta.session, source: source})
		}
	}
	for _, diagnostic := range diagnostics {
		if affectsCompleteness(diagnostic.Code) {
			complete = false
		}
	}
	if ctx.Err() != nil {
		complete = false
	}
	sort.SliceStable(sessions, func(left, right int) bool {
		l, r := sessions[left].session, sessions[right].session
		lt, rt := l.SortTime(), r.SortTime()
		if !lt.Equal(rt) {
			return lt.After(rt)
		}
		return l.Path < r.Path
	})
	sort.SliceStable(diagnostics, func(left, right int) bool {
		return diagnostics[left].Path < diagnostics[right].Path
	})
	return sessions, sources, diagnostics, complete, requested, shared
}

type describedSession struct {
	diagnostics []Diagnostic
	eligible    bool
	err         error
	session     Session
}

type harnessRoot struct {
	adapter adapter
	// archiveState is ArchiveAll when state must be read per transcript.
	archiveState ArchiveState
	harness      Harness
	root         string
	setting      string
}

func harnessRoots(roots Roots, harnesses []Harness, scriptCalls bool) []harnessRoot {
	codex := codexAdapter{scriptCalls: scriptCalls}
	if roots.CodexHome != "" {
		codex.titles = &codexTitles{path: filepath.Join(roots.CodexHome, codexTitleIndex)}
	}
	all := []harnessRoot{
		// Archive locations take ownership before overlapping active locations.
		{adapter: codex, archiveState: ArchiveArchived, harness: HarnessCodex, root: roots.CodexArchivedSessions, setting: "[sessions.codex].home"},
		{adapter: claudeAdapter{}, archiveState: ArchiveActive, harness: HarnessClaude, root: roots.Claude, setting: "[sessions.claude].path"},
		{adapter: coworkAdapter{root: roots.ClaudeCowork}, harness: HarnessClaudeCowork, root: roots.ClaudeCowork, setting: "[sessions.claude-cowork].path"},
		{adapter: codex, archiveState: ArchiveActive, harness: HarnessCodex, root: roots.CodexSessions, setting: "[sessions.codex].home"},
		{adapter: piAdapter{}, archiveState: ArchiveActive, harness: HarnessPi, root: roots.Pi, setting: "[sessions.pi].path"},
	}
	if len(harnesses) == 0 {
		return all
	}
	wanted := make(map[Harness]struct{}, len(harnesses))
	for _, harness := range harnesses {
		if harness == HarnessChatGPTWork {
			harness = HarnessCodex
		}
		wanted[harness] = struct{}{}
	}
	selected := make([]harnessRoot, 0, len(all))
	for _, root := range all {
		if _, ok := wanted[root.harness]; ok {
			selected = append(selected, root)
		}
	}
	return selected
}

func disabledHarnessDiagnostics(roots []harnessRoot) []Diagnostic {
	var diagnostics []Diagnostic
	for _, root := range roots {
		if slices.ContainsFunc(roots, func(other harnessRoot) bool {
			return other.harness == root.harness && other.root != ""
		}) || slices.ContainsFunc(diagnostics, func(diagnostic Diagnostic) bool {
			return diagnostic.Harness == root.harness
		}) {
			continue
		}
		diagnostics = append(diagnostics, Diagnostic{
			Code: codeRootDisabled, Harness: root.harness,
			Message: fmt.Sprintf("no session path configured; set %s to enable discovery", root.setting),
		})
	}
	return diagnostics
}

func discoverRoot(root harnessRoot, includeSubagents bool) ([]transcript, SourceStatus, []Diagnostic) {
	info, err := os.Stat(root.root)
	switch {
	case err != nil && os.IsNotExist(err):
		return nil, SourceMissing, []Diagnostic{{
			Code: codeRootMissing, Harness: root.harness, Message: "session root does not exist; location skipped", Path: root.root,
		}}
	case err != nil:
		return nil, SourceUnusable, []Diagnostic{{Code: codeRootUnusable, Harness: root.harness, Message: err.Error(), Path: root.root}}
	case !info.IsDir():
		return nil, SourceUnusable, []Diagnostic{{
			Code: codeRootUnusable, Harness: root.harness, Message: "session root is not a directory", Path: root.root,
		}}
	}
	transcripts, diagnostics := root.adapter.discover(root.root, includeSubagents)
	status := SourceSearched
	for index := range diagnostics {
		diagnostics[index].Harness = root.harness
		if diagnostics[index].Code == codeWalk && diagnostics[index].Path == root.root {
			status = SourceUnusable
		}
	}
	return transcripts, status, diagnostics
}

// exclusion returns why the filter leaves a session out, or "" when it does
// not. Subagent comes last, so it means IncludeSubagents alone would keep the
// session.
func (f Filter) exclusion(s Session) IDReason {
	if (f.ArchiveState == ArchiveActive && s.Archived) || (f.ArchiveState == ArchiveArchived && !s.Archived) {
		return ReasonArchiveState
	}
	if len(f.Harnesses) != 0 && !slices.Contains(f.Harnesses, s.Harness) {
		return ReasonHarness
	}
	if f.Project != "" && !slices.ContainsFunc(s.Projects, func(project string) bool {
		return strings.Contains(strings.ToLower(project), strings.ToLower(f.Project))
	}) {
		return ReasonProject
	}
	if s.Subagent && !f.IncludeSubagents {
		return ReasonSubagent
	}
	return ""
}

func projectPaths(paths ...string) []string {
	var projects []string
	for _, path := range paths {
		if path != "" && !slices.Contains(projects, path) {
			projects = append(projects, path)
		}
	}
	return projects
}

// SortTime is the instant sessions are ordered by: the recorded start, or
// the file modification time for transcripts whose grammar hid the start.
func (s Session) SortTime() time.Time {
	if !s.StartedAt.IsZero() {
		return s.StartedAt
	}
	return s.ModifiedAt
}

// excerpt returns a single-line window of text around the match location,
// with whitespace collapsed. A nil location windows the beginning.
func excerpt(text []byte, loc []int) string {
	const before, width = 40, 160
	start := 0
	if loc != nil && loc[0] > before {
		start = loc[0] - before
	}
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	end := min(start+width, len(text))
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	window := strings.Join(strings.Fields(string(text[start:end])), " ")
	if start > 0 {
		window = "…" + window
	}
	if end < len(text) {
		window += "…"
	}
	return window
}

// parallelMap applies fn to every item on a bounded worker pool and returns
// results in input order. Cancellation leaves unprocessed results zero.
func parallelMap[T, R any](ctx context.Context, items []T, fn func(T) R) []R {
	results := make([]R, len(items))
	workers := min(runtime.GOMAXPROCS(0), len(items))
	if workers <= 1 {
		for index, item := range items {
			if ctx.Err() != nil {
				break
			}
			results[index] = fn(item)
		}
		return results
	}
	indexes := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range indexes {
				results[index] = fn(items[index])
			}
		}()
	}
	for index := range items {
		if ctx.Err() != nil {
			break
		}
		indexes <- index
	}
	close(indexes)
	wg.Wait()
	return results
}
