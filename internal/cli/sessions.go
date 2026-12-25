package cli

import (
	"encoding/csv"
	"errors"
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
remain separate results; no matches is a successful empty result when the scan
completes. When a scan finds a matching ID but excludes the session as a
subagent, it reports subagent-excluded without changing complete.

ID values cannot contain line breaks. Values use CSV quoting: to select the
ID a"b,c, pass --id '"a""b,c"'.

ID filtering rejects nonmatches before further metadata reads where possible.
Claude and Cowork use path-derived IDs. Codex and Work read the first-line
header, whose ID takes precedence over the filename fallback. Pi retains its
bounded metadata read. Matching sessions keep the same metadata and eligibility
rules as an unfiltered scan. Errors in skipped content or companion metadata
are not reported; discovery failures and failures reading required IDs or
matching transcripts still affect completeness.`

const sessionJSONHelp = `The JSON object contains "complete", "period", and "sessions". "period"
always holds the resolved since and until instants, each null when open. An
empty result has "sessions": []. Each session contains "harness" and "id"
strings, "path" naming the canonical transcript, "projects" as an array of
directory paths, "archived" and "subagent" booleans, and "modified_at" as an
RFC 3339 timestamp. "started_at" is an RFC 3339 timestamp omitted when
unknown; "title" is a string omitted when unavailable. Sessions sort by start
time, falling back to modification time, most recent first. "complete"
covers discovery and required reads. It can be true when --since skips files.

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

Dates are inclusive local calendar days. --since starts at local midnight on
that date; --until ends at local midnight on the next date. Day counts (7d)
and durations (36h) subtract elapsed time from one clock reading and resolve
to exact instants at either bound. A since at or after until is a failure with
exit 1 naming both resolved instants.`

func newSessionsCommand(load configLoader, operations commandOperations) *cobra.Command {
	command := &cobra.Command{
		Use:   "sessions",
		Short: "Find and read historical harness sessions",
		Long: `Find and read historical session transcripts recorded by Claude Code, Pi,
Codex, local ChatGPT Work tasks, and local Claude Cowork conversations,
reading the harness-owned files in place. 'list' inventories sessions,
'search' locates matching events, and 'peek' reads events in full.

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
		newSessionsPeekCommand(load, operations),
		newSessionsSearchCommand(load, operations),
	)
	return command
}

// sessionFilterFlags carries the raw flag values shared by list and search.
type sessionFilterFlags struct {
	archiveState string
	harnesses    []string
	ids          []string
	project      string
	since        string
	subagents    bool
	until        string
}

func registerSessionFilterFlags(command *cobra.Command, flags *sessionFilterFlags) {
	command.Flags().StringVar(&flags.archiveState, "archive-state", config.DefaultArchiveState, "limit to archive state (all, active, archived)")
	command.Flags().StringSliceVar(&flags.harnesses, "harness", nil, "limit to harnesses (chatgpt-work, claude, claude-cowork, codex, pi); repeatable or comma-separated")
	command.Flags().StringArrayVar(&flags.ids, "id", nil, "limit to exact session IDs; repeatable or comma-separated")
	command.Flags().StringVar(&flags.project, "project", "", "limit to sessions with any project path containing this text")
	command.Flags().StringVar(&flags.since, "since", "", "keep activity recorded at or after a day count (7d), duration (36h), or local date (2026-01-02)")
	command.Flags().BoolVar(&flags.subagents, "subagents", false, "include subagent transcripts and embedded child activity")
	command.Flags().StringVar(&flags.until, "until", "", "keep activity recorded before a day count, duration, or the end of a local date")
}

// requestFilter converts the flag values into the request form, resolving
// relative times against now.
func (f sessionFilterFlags) requestFilter(now time.Time) (session.RequestFilter, error) {
	filter := session.RequestFilter{ArchiveState: f.archiveState, Harnesses: f.harnesses, Project: f.project, Subagents: f.subagents}
	for _, value := range f.ids {
		if value == "" {
			return session.RequestFilter{}, errors.New("--id must not be empty")
		}
		if strings.ContainsAny(value, "\r\n") {
			return session.RequestFilter{}, errors.New("--id must not contain line breaks")
		}
		ids, err := csv.NewReader(strings.NewReader(value)).Read()
		if err != nil {
			return session.RequestFilter{}, fmt.Errorf("--id: parse comma-separated IDs: %w", err)
		}
		filter.IDs = append(filter.IDs, ids...)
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
