package session

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// ReadText returns r with every returned hit carrying its recorded text, cut
// at maxBytes bytes unless maxBytes is zero. A raw hit's text is its
// undecoded line. Search keeps only excerpts, so the text is read from the
// transcripts again: call ReadText on a paginated report to read no more than
// the page shows. Each hit is matched against query again where the search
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
		if again.Sandbox != nil && again.Kind == KindToolCall && (m.Harness == HarnessClaude || m.Harness == HarnessClaudeCowork) {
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
			again, matched := matchRawLine(line, data, query.Pattern)
			return replace(line, again, matched, string(data))
		})
	} else {
		position := 0
		_, err = m.adapter.scan(m.Path, func(e event) bool {
			position++
			if byPosition[position] == nil {
				return true
			}
			again, matched := matchEvent(e, query)
			return replace(position, again, matched, e.text)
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
	if maxBytes == 0 || len(text) <= maxBytes {
		h.Text = text
		return
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	h.Text, h.TextBytes, h.TextCut = strings.Clone(text[:end]), len(text), true
}
