package cli

import (
	"encoding/csv"
	"fmt"
	"strings"
	"time"

	"github.com/jmcampanini/esheep/internal/config"
	"github.com/jmcampanini/esheep/internal/session"
	"github.com/spf13/cobra"
)

const sessionIDHelp = `--id selects exact, case-sensitive session IDs. Repeat the flag or use
comma-separated IDs to select any of them; all other filters still apply,
including --subagents. Empty IDs fail with exit 1. Cowork accepts either its
full scoped ID or its complete local_<id> component; the latter selects every
matching scope. Output retains full scoped IDs. Multiple files sharing an ID
remain separate results; 'sessions read --path' selects one of them. A
completed scan that returns no session for an ID exits 0; the report says what
became of each requested ID, as described below.
When a scan finds a matching ID but excludes the session as a subagent, it
also reports subagent-excluded without changing complete.

--exclude-id leaves out the sessions that --id with the same value would
select, by the same exact matching and with the same repeated or
comma-separated values. A session named by both flags is left out. Exclusion
comes before --limit, cursors, and every count, so no count includes an
excluded session. Leaving one out is reported only for a session --id also
names, in "requested_ids" as described below.

ID values cannot contain line breaks. Values use CSV quoting: to select the
ID a"b,c, pass --id '"a""b,c"'.

ID filtering rejects nonmatches and excluded IDs before further metadata reads
where possible. Claude and Cowork use path-derived IDs. Codex and Work read
the first-line header, whose ID takes precedence over the filename fallback.
Pi retains its bounded metadata read. Matching sessions keep the same metadata
and eligibility rules as an unfiltered scan. Errors in skipped content or
companion metadata are not reported; discovery failures and failures reading
required IDs or matching transcripts still affect completeness.`

const sessionRequestedIDsHelp = `"requested_ids" has one entry for each distinct --id value, in the order given,
and is [] without --id. An entry holds "id", "status", and "transcripts", the
transcripts the scan examined that carry the ID, sorted by path. Each has
"harness", "path", and its own "status":

  matched             list: the session passed every filter, whether or not
                      --limit left it out. search: it has at least one
                      matching event, on this page or another.
  no-matching-events  The transcript was searched. list: no event is in the
                      period. search: no event matched.
  excluded            A filter left the transcript out. "reason" names the
                      first that did: exclude-id (--exclude-id also names
                      the session), no-conversation (a Work or Cowork file
                      with no saved conversation event), archive-state,
                      harness (a Codex or Work session in the directories the
                      two share), project, or subagent. exclude-id,
                      archive-state, harness, and project name the flag that
                      did it; for subagent, pass --subagents.
  unreadable          The transcript carries the ID but reading it failed or
                      the scan stopped first.

An entry's status is the first of those four, in that order, that any of its
transcripts has. An entry without transcripts is one of:

  not-found           The scan was complete and no transcript it examined
                      carries the ID.
  unknown             The ID was not seen but may exist. "reason" is
                      incomplete-scan when "complete" is false, otherwise
                      since-skipped-transcripts when --since skipped any
                      transcript by modification time before reading its ID.

not-found covers only what the filters selected. --harness limits the roots,
and --archive-state leaves out whole roots and every transcript in one of the
two Codex directories, so the ID may exist there. So may one under a root that
is missing or not configured. "reason" appears only where described here.

Text output gives each requested ID one line with the ID in double quotes,
its status, each of its transcripts with that transcript's outcome, and what
to change. These outcomes never change the exit status; only an incomplete
scan fails.`

const sessionJSONHelp = `The JSON object contains "complete", "period", "requested_ids",
"searched_sessions", and "sessions". "period" always holds the resolved since
and until instants, each null when open. An empty result has "sessions": [].
Each session contains "harness" and "id" strings, "path" naming the canonical
transcript, "projects" as an array of directory paths, "archived" and
"subagent" booleans, and "modified_at" as an RFC 3339 timestamp. "started_at"
is an RFC 3339 timestamp omitted when unknown; "title" is a string omitted
when unavailable. Sessions sort by start time, falling back to modification
time, most recent first. "complete" covers discovery and required reads. It
can be true when --since skips files.

Each session has an "origin" object with "kind" (unknown, human, automation,
agent, or subagent) and, where something was recorded, "evidence".
'esheep help origin' defines both. Text output also shows origins and
evidence.`

const sessionSinceHelp = `With --since, list and search skip transcripts whose filesystem modification
time is more than 24 hours before the resolved start of the period. The
24-hour margin allows for clock skew. This check precedes ID lookup and
decompression, even with --id. Skipped files produce no read diagnostics.
Backdated files can silently hide qualifying events even when "complete" is
true. Omit --since to check those files too. --until never skips files.`

const sessionPeriodHelp = sessionSinceHelp + `

In the remaining transcripts, an event qualifies when its recorded timestamp
satisfies since <= timestamp < until. Omitted bounds are unrestricted.
The session's start time does not affect which events qualify.

Dates (2026-01-02) are inclusive local calendar days. --since starts at local
midnight on that date; --until ends at local midnight on the next date. Day
counts (7d) and durations (36h) subtract elapsed time from one clock reading
and resolve to exact instants at either bound.

Date-times are exact instants at either bound: an event recorded at that
instant is kept by --since and left out by --until, which does not extend to
the end of the day. With Z or a numeric offset they are RFC 3339 instants
(2026-01-02T15:04:05Z, 2026-01-02T15:04:05.123+02:00) and need seconds.
Without one they are read in the local time zone (2026-01-02T15:04:05,
2026-01-02T15:04). Fractional seconds take up to nine digits. A local
date-time that a clock change skips or repeats is read with one of the two
offsets around that change; pass an offset to choose.

Any other form is a failure with exit 1, as is a since at or after until,
which names both resolved instants.`

func newSessionsCommand(load configLoader, operations commandOperations) *cobra.Command {
	command := &cobra.Command{
		Use:   "sessions",
		Short: "Find and read historical harness sessions",
		Long: `Find and read historical session transcripts recorded by Claude Code, Pi,
Codex, local ChatGPT Work tasks, and local Claude Cowork conversations,
reading the harness-owned files in place. 'list' inventories sessions,
'search' locates matching events, and 'read' reads a session's events in full.

Transcripts are read-only inputs: esheep never creates, updates, or deletes
anything under a session root and keeps no copies or indexes. Every result
points at the canonical transcript file so the original can be read directly.

A bare 'esheep sessions' prints this help on stdout. Every command in
this group writes its report to stdout and diagnostics to stderr, offers
the report as one JSON document, and never prompts.

` + sessionTopicsHelp,
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return command.Help()
		},
	}
	command.AddCommand(
		newSessionsListCommand(load, operations),
		newSessionsReadCommand(load, operations),
		newSessionsSearchCommand(load, operations),
	)
	return command
}

// sessionFilterFlags carries the raw flag values shared by list and search.
type sessionFilterFlags struct {
	archiveState string
	excludeIDs   []string
	harnesses    []string
	ids          []string
	project      string
	since        string
	subagents    bool
	until        string
}

func registerSessionFilterFlags(command *cobra.Command, flags *sessionFilterFlags) {
	command.Flags().StringVar(&flags.archiveState, "archive-state", config.DefaultArchiveState, "limit to archive state (all, active, archived)")
	command.Flags().StringArrayVar(&flags.excludeIDs, "exclude-id", nil, "leave out exact session IDs, even those --id selects; repeatable or comma-separated")
	command.Flags().StringSliceVar(&flags.harnesses, "harness", nil, "limit to harnesses (chatgpt-work, claude, claude-cowork, codex, pi); repeatable or comma-separated")
	command.Flags().StringArrayVar(&flags.ids, "id", nil, "limit to exact session IDs; repeatable or comma-separated")
	command.Flags().StringVar(&flags.project, "project", "", "limit to sessions with any project path containing this text")
	command.Flags().StringVar(&flags.since, "since", "", "keep activity recorded at or after a day count (7d), duration (36h), local date (2026-01-02), or date-time (2026-01-02T15:04:05Z; local without an offset)")
	command.Flags().BoolVar(&flags.subagents, "subagents", false, "include subagent transcripts and embedded child activity")
	command.Flags().StringVar(&flags.until, "until", "", "keep activity recorded before a day count, duration, date-time, or the end of a local date")
}

// requestFilter converts the flag values into the request form, resolving
// relative times against now.
func (f sessionFilterFlags) requestFilter(now time.Time) (session.RequestFilter, error) {
	filter := session.RequestFilter{ArchiveState: f.archiveState, Harnesses: f.harnesses, Project: f.project, Subagents: f.subagents}
	var err error
	if filter.IDs, err = parseIDs("--id", f.ids); err != nil {
		return session.RequestFilter{}, err
	}
	if filter.ExcludeIDs, err = parseIDs("--exclude-id", f.excludeIDs); err != nil {
		return session.RequestFilter{}, err
	}
	if f.since != "" {
		since, err := session.ParseSince(f.since, now)
		if err != nil {
			return session.RequestFilter{}, fmt.Errorf("--since: %w", err)
		}
		filter.Since = &since
	}
	if f.until != "" {
		until, err := session.ParseUntil(f.until, now)
		if err != nil {
			return session.RequestFilter{}, fmt.Errorf("--until: %w", err)
		}
		filter.Until = &until
	}
	return filter, nil
}

// parseIDs splits each value of the named flag as one CSV record of IDs.
func parseIDs(flag string, values []string) ([]string, error) {
	var ids []string
	for _, value := range values {
		if value == "" {
			return nil, fmt.Errorf("%s must not be empty", flag)
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("%s must not contain line breaks", flag)
		}
		record, err := csv.NewReader(strings.NewReader(value)).Read()
		if err != nil {
			return nil, fmt.Errorf("%s: parse comma-separated IDs: %w", flag, err)
		}
		ids = append(ids, record...)
	}
	return ids, nil
}

// requireListValue rejects a list flag that was given without any value,
// which the command would otherwise treat as not given.
func requireListValue(command *cobra.Command, name string, values []string) error {
	if command.Flags().Changed(name) && len(values) == 0 {
		return fmt.Errorf("--%s must not be empty", name)
	}
	return nil
}

func sessionRoots(loaded config.LoadResult) session.Roots {
	return session.Roots{
		Claude:                loaded.ResolvedSessions.Claude,
		ClaudeCowork:          loaded.ResolvedSessions.ClaudeCowork,
		CodexArchivedSessions: loaded.ResolvedSessions.Codex.ArchivedSessions,
		CodexHome:             loaded.ResolvedSessions.Codex.Home,
		CodexSessions:         loaded.ResolvedSessions.Codex.Sessions,
		Pi:                    loaded.ResolvedSessions.Pi,
	}
}
