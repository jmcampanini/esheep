package session

import (
	"cmp"
	"path"
	"slices"
)

// RequestedID reports what a scan learned about one ID its filter named.
// Transcripts holds every examined transcript that carries the ID, ordered by
// path. Status is the first of matched, no-matching-events, excluded, and
// unreadable that one of them has. Without any it is not-found or unknown,
// and only unknown has a Reason.
type RequestedID struct {
	ID          string                `json:"id"`
	Reason      IDReason              `json:"reason,omitempty"`
	Status      IDStatus              `json:"status"`
	Transcripts []RequestedTranscript `json:"transcripts"`
}

// RequestedTranscript is what became of one transcript that carries a
// requested ID. Only an excluded transcript has a Reason.
type RequestedTranscript struct {
	Harness Harness  `json:"harness"`
	Path    string   `json:"path"`
	Reason  IDReason `json:"reason,omitempty"`
	Status  IDStatus `json:"status"`
}

// IDStatus is the outcome of looking for a requested ID.
type IDStatus string

// Requested ID statuses. A transcript never has the last two.
const (
	IDMatched          IDStatus = "matched"
	IDNoMatchingEvents IDStatus = "no-matching-events"
	IDExcluded         IDStatus = "excluded"
	IDUnreadable       IDStatus = "unreadable"
	IDNotFound         IDStatus = "not-found"
	IDUnknown          IDStatus = "unknown"
)

var transcriptStatusOrder = []IDStatus{IDMatched, IDNoMatchingEvents, IDExcluded, IDUnreadable}

// IDReason explains an excluded transcript or an unknown ID.
type IDReason string

// Reasons a transcript is excluded, then reasons an ID is unknown.
const (
	ReasonArchiveState   IDReason = "archive-state"
	ReasonExcludeID      IDReason = "exclude-id"
	ReasonHarness        IDReason = "harness"
	ReasonNoConversation IDReason = "no-conversation"
	ReasonProject        IDReason = "project"
	ReasonSubagent       IDReason = "subagent"

	ReasonIncompleteScan          IDReason = "incomplete-scan"
	ReasonSinceSkippedTranscripts IDReason = "since-skipped-transcripts"
)

// requestedIDs accumulates the outcome of each distinct requested ID while a
// scan runs.
type requestedIDs struct {
	entries      []RequestedID
	sinceSkipped bool
}

func newRequestedIDs(ids []string) *requestedIDs {
	requested := &requestedIDs{entries: make([]RequestedID, 0, len(ids))}
	for _, id := range ids {
		if !slices.ContainsFunc(requested.entries, func(entry RequestedID) bool { return entry.ID == id }) {
			requested.entries = append(requested.entries, RequestedID{ID: id, Transcripts: []RequestedTranscript{}})
		}
	}
	return requested
}

// record notes the outcome of one transcript under every requested ID it
// carries, which is none for a transcript the ID filter rejected.
func (r *requestedIDs) record(s Session, status IDStatus, reason IDReason) {
	for index := range r.entries {
		if entry := &r.entries[index]; s.carriesID(entry.ID) {
			entry.Transcripts = append(entry.Transcripts, RequestedTranscript{Harness: s.Harness, Path: s.Path, Reason: reason, Status: status})
		}
	}
}

// report derives each ID's status from its recorded transcripts and from
// whether the scan could have missed one.
func (r *requestedIDs) report(complete bool) []RequestedID {
	for index := range r.entries {
		entry := &r.entries[index]
		if len(entry.Transcripts) == 0 {
			entry.Status = IDNotFound
			if r.sinceSkipped {
				entry.Status, entry.Reason = IDUnknown, ReasonSinceSkippedTranscripts
			}
			continue
		}
		slices.SortFunc(entry.Transcripts, func(left, right RequestedTranscript) int { return cmp.Compare(left.Path, right.Path) })
		entry.Status = slices.MinFunc(entry.Transcripts, func(left, right RequestedTranscript) int {
			return cmp.Compare(slices.Index(transcriptStatusOrder, left.Status), slices.Index(transcriptStatusOrder, right.Status))
		}).Status
	}
	if !complete {
		return withUnseenUnknown(r.entries)
	}
	return r.entries
}

// withUnseenUnknown returns ids as an incomplete scan must report them: an ID
// that no examined transcript carries may be in one the scan missed.
func withUnseenUnknown(ids []RequestedID) []RequestedID {
	ids = slices.Clone(ids)
	for index := range ids {
		if len(ids[index].Transcripts) == 0 {
			ids[index].Status, ids[index].Reason = IDUnknown, ReasonIncompleteScan
		}
	}
	return ids
}

// carriesID reports whether id names the session exactly.
func (s Session) carriesID(id string) bool {
	return slices.Contains(s.names(), id)
}

// names returns the session's ID and, for a Cowork session, also the ID's
// local_ component.
func (s Session) names() []string {
	if s.Harness == HarnessClaudeCowork {
		return slices.Compact([]string{s.ID, path.Base(s.ID)})
	}
	return []string{s.ID}
}

// SharedIDs holds the names that several sessions of a scan carry, whether or
// not its filters selected them. Reading a session by one of them takes its
// path too. A transcript the scan skipped before reading its ID is not
// counted.
type SharedIDs map[string]struct{}

// Has reports whether id is shared.
func (ids SharedIDs) Has(id string) bool {
	_, shared := ids[id]
	return shared
}
