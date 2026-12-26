package session

import (
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"time"
)

// DefaultHitLimit and DefaultLimit apply when a search sets neither a limit
// nor all, and DefaultListLimit when a list sets neither and names no IDs.
// DefaultTextBytes caps each hit's text when a search asks for text.
const (
	DefaultHitLimit  = 5
	DefaultLimit     = 10
	DefaultListLimit = 20
	DefaultTextBytes = 24000
)

// Page selects the part of a search report that is returned. A zero Limit
// returns every remaining session and a zero HitLimit every hit in each; a
// zero After starts at the first session. FromEnd keeps each session's last
// HitLimit hits instead of its first. FullText asks for each returned hit's
// recorded text, cut at MaxTextBytes bytes unless that is zero.
// MaxTextBytes is zero without FullText.
type Page struct {
	After        Cursor
	FromEnd      bool
	FullText     bool
	HitLimit     int
	Limit        int
	MaxTextBytes int
}

// Cursor marks the last session of a page in the search order: sort time,
// most recent first, then path.
type Cursor struct {
	Path     string
	SortTime time.Time
}

// ParseCursor decodes a cursor produced by Cursor.String.
func ParseCursor(value string) (Cursor, error) {
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return Cursor{}, errInvalidCursor
	}
	sortTime, path, found := strings.Cut(string(data), "\n")
	if !found || path == "" {
		return Cursor{}, errInvalidCursor
	}
	parsed, err := time.Parse(time.RFC3339Nano, sortTime)
	if err != nil {
		return Cursor{}, errInvalidCursor
	}
	return Cursor{Path: path, SortTime: parsed}, nil
}

var errInvalidCursor = errors.New("invalid cursor")

// String encodes the cursor as an opaque URL-safe token.
func (c Cursor) String() string {
	return base64.RawURLEncoding.EncodeToString([]byte(c.SortTime.Format(time.RFC3339Nano) + "\n" + c.Path))
}

// reached reports whether s sorts at or before the cursor position. A zero
// cursor precedes every session.
func (c Cursor) reached(s Session) bool {
	if c == (Cursor{}) {
		return false
	}
	sortTime := s.SortTime()
	return sortTime.After(c.SortTime) || (sortTime.Equal(c.SortTime) && s.Path <= c.Path)
}

// Limit returns r with only its first limit sessions, counting the rest in
// OmittedSessions. A zero limit keeps every session.
func (r ListReport) Limit(limit int) ListReport {
	if limit > 0 && limit < len(r.Sessions) {
		r.Sessions = r.Sessions[:limit]
	}
	r.OmittedSessions = r.MatchedSessions - len(r.Sessions)
	return r
}

// Paginate returns the page of r that p selects: the sessions after
// p.After, up to p.Limit of them, each with its first p.HitLimit hits, or
// its last under p.FromEnd.
// MatchedSessions, MatchedHits, RequestedIDs, SearchedSessions, and Sources
// keep describing the whole search.
func (r SearchReport) Paginate(p Page) SearchReport {
	start := slices.IndexFunc(r.Sessions, func(m Match) bool { return !p.After.reached(m.Session) })
	if start < 0 {
		start = len(r.Sessions)
	}
	end := len(r.Sessions)
	if p.Limit > 0 {
		end = start + min(p.Limit, end-start)
	}

	page := r
	page.Sessions = make([]Match, 0, end-start)
	for _, match := range r.Sessions[start:end] {
		if p.HitLimit > 0 && len(match.Hits) > p.HitLimit {
			if p.FromEnd {
				match.Hits = match.Hits[len(match.Hits)-p.HitLimit:]
			} else {
				match.Hits = match.Hits[:p.HitLimit]
			}
		}
		match.OmittedHits = match.MatchedHits - len(match.Hits)
		page.Sessions = append(page.Sessions, match)
	}
	page.RemainingSessions = len(r.Sessions) - end
	page.HasMore = page.RemainingSessions > 0
	page.NextCursor = nil
	if page.HasMore {
		last := r.Sessions[end-1].Session
		next := Cursor{Path: last.Path, SortTime: last.SortTime()}.String()
		page.NextCursor = &next
	}
	return page
}
