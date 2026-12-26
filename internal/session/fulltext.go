package session

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// TextCapture keeps matching text during Search for sessions past a cursor.
// A zero cursor starts at the first session. A zero MaxBytes keeps whole texts.
type TextCapture struct {
	After    Cursor
	MaxBytes int
}

type callKey struct{ parent, id string }

type pendingText map[callKey]int

func (h *Hit) awaitsResults(harness Harness) bool {
	return h.Sandbox != nil && h.Kind == KindToolCall && (harness == HarnessClaude || harness == HarnessClaudeCowork)
}

func (p pendingText) mayMatch(hit *Hit, query SearchQuery, harness Harness, index int) bool {
	if query.matchesSandbox(hit.Sandbox) {
		return true
	}
	if !hit.awaitsResults(harness) || hit.CallID == "" || !query.matchesEscalation(hit.Sandbox) {
		return false
	}
	p[callKey{hit.ParentCallID, hit.CallID}] = index
	return true
}

func (p pendingText) observe(e event, hits []Hit, want SandboxExecution) {
	key := callKey{e.parentCallID, e.callID}
	i, ok := p[key]
	if !ok {
		return
	}
	if e.kind == KindToolCall {
		delete(p, key)
	} else if e.sandbox == nil || e.sandbox.Execution == SandboxUnknown {
		return
	}
	if hits[i].Sandbox.Execution != want {
		hits[i].Text = ""
		delete(p, key)
	}
}

// ReadText rereads a bounded page's transcripts for the returned hits' text,
// cut at maxBytes bytes unless maxBytes is zero. A raw hit's text is its
// undecoded line. Each hit is matched against query again where the search
// found it and replaced by that match, so a hit and its text always describe
// one read of one event. A transcript that cannot be read again, or where a
// hit is no longer a match on its line, is diagnosed, keeps its hits as the
// search found them, without text, and makes the report incomplete.
func (r SearchReport) ReadText(ctx context.Context, query SearchQuery, maxBytes int) SearchReport {
	type read struct {
		err  error
		hits []Hit
	}
	reads := parallelMap(ctx, r.Sessions, func(match Match) read {
		hits, err := match.hitsWithText(query, maxBytes)
		return read{err: err, hits: hits}
	})

	report := r
	report.Diagnostics = slices.Clone(r.Diagnostics)
	report.Sessions = slices.Clone(r.Sessions)
	for index, result := range reads {
		match := &report.Sessions[index]
		switch {
		case result.err != nil:
			report.Diagnostics = append(report.Diagnostics, Diagnostic{
				Code: codeTranscriptRead, Harness: match.Harness, Message: result.err.Error(), Path: match.Path,
			})
			report.Complete = false
		case result.hits != nil:
			match.Hits = result.hits
		}
	}
	if ctx.Err() != nil {
		report.Complete = false
	}
	if !report.Complete {
		report.RequestedIDs = withUnseenUnknown(r.RequestedIDs)
	}
	return report
}

var errTranscriptChanged = errors.New("transcript changed since the search found its hits; rerun the command")

// hitsWithText matches the match's hits again where the search found them
// and returns those matches with their recorded text, including later results
// that establish execution for selected Claude calls.
func (m Match) hitsWithText(query SearchQuery, maxBytes int) ([]Hit, error) {
	hits := slices.Clone(m.Hits)
	if len(hits) == 0 {
		return hits, nil
	}
	byPosition := make(map[int]*Hit, len(hits))
	for index := range hits {
		byPosition[hits[index].position] = &hits[index]
	}

	found := 0
	needResults := false
	replace := func(position int, again Hit, matched bool, text string) bool {
		hit := byPosition[position]
		if !matched || again.Line != hit.Line {
			return false
		}
		again.position = position
		again.setText(text, maxBytes)
		*hit = again
		found++
		if again.awaitsResults(m.Harness) {
			needResults = true
		}
		return needResults || found < len(hits)
	}
	var err error
	if query.Raw {
		err = forEachLine(m.Path, func(line int, data []byte) bool {
			if byPosition[line] == nil {
				return true
			}
			again, text, matched := rawHit(line, data, query.needle.findIndex(query.Pattern, data))
			return replace(line, again, matched, text)
		})
	} else {
		position := 0
		_, err = m.adapter.scan(m.Path, func(e event) bool {
			position++
			if byPosition[position] == nil {
				return true
			}
			again, text, matched := matchEvent(e, query)
			return replace(position, again, matched, text)
		})
	}
	if err != nil {
		return nil, err
	}
	if found < len(hits) || slices.ContainsFunc(hits, func(h Hit) bool { return !query.matchesSandbox(h.Sandbox) }) {
		return nil, errTranscriptChanged
	}
	return hits, nil
}

// setText records the hit's text, keeping only a copy of its first maxBytes
// bytes, cut back to a UTF-8 boundary, unless maxBytes is zero.
func (h *Hit) setText(text string, maxBytes int) {
	h.Text, h.TextBytes, h.TextCut = capText(text, maxBytes)
}

// capText returns text whole when it fits maxBytes or maxBytes is zero.
// Otherwise it returns a copy of the first maxBytes bytes, cut back to a UTF-8
// boundary, with the size of the whole text and cut set.
func capText(text string, maxBytes int) (kept string, wholeBytes int, cut bool) {
	if maxBytes == 0 || len(text) <= maxBytes {
		return text, 0, false
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return strings.Clone(text[:end]), len(text), true
}
