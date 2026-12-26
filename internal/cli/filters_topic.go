package cli

import "github.com/spf13/cobra"

func newFiltersTopic() *cobra.Command {
	return newHelpTopic("filters", "Which sessions and events list and search select", `'sessions list' and 'sessions search' share the filters --id, --exclude-id,
--harness, --project, --archive-state, --subagents, --since, and --until. A
session has to pass all of them.

Session IDs

--id selects exact, case-sensitive session IDs. Repeat the flag or use
comma-separated IDs to select any of them; all other filters still apply,
including --subagents. Empty IDs fail with exit 1. Cowork accepts either its
full scoped ID or its complete local_<id> component; the latter selects every
matching scope. Output retains full scoped IDs. Multiple files sharing an ID
remain separate results; 'sessions read --path' selects one of them. A
completed scan that returns no session for an ID exits 0; the report says what
became of each requested ID under "requested_ids", which 'esheep help output'
describes. When a scan finds a matching ID but excludes the session as a
subagent, it also reports subagent-excluded without changing complete.

'sessions list' with --id locates a session without searching its content. In
'sessions search', --id limits which sessions are searched, and a pattern or
tool filter is still required.

--exclude-id leaves out the sessions that --id with the same value would
select, by the same exact matching and with the same repeated or
comma-separated values. A session named by both flags is left out. Exclusion
comes before --limit, cursors, and every count, so no count includes an
excluded session. Leaving one out is reported only for a session --id also
names, in "requested_ids".

ID values cannot contain line breaks. Values use CSV quoting: to select the
ID a"b,c, pass --id '"a""b,c"'.

ID filtering rejects nonmatches and excluded IDs before further metadata reads
where possible. Claude and Cowork use path-derived IDs. Codex and Work read
the first-line header, whose ID takes precedence over the filename fallback.
Pi retains its bounded metadata read. Matching sessions keep the same metadata
and eligibility rules as an unfiltered scan. Errors in skipped content or
companion metadata are not reported; discovery failures and failures reading
required IDs or matching transcripts still affect completeness.

Harness, project, archive state, and subagents

--harness limits to chatgpt-work, claude, claude-cowork, codex, or pi. Repeat
the flag or separate harnesses with commas to select any of them. --project
limits to sessions with any project path containing the given text.
--archive-state limits to all, active, or archived sessions and defaults to
all. 'esheep help harnesses' describes how each harness records projects and
archive state.

Subagent sessions are excluded unless --subagents is set, which also includes
embedded child activity. Subagent sessions are the transcripts a harness marks
as subagents and the sessions a convention recognizes as delegated.
'esheep help harnesses' lists the marks and 'esheep help origin' the
conventions.

Period

--since and --until bound a period of recorded events. 'sessions list' keeps
sessions with at least one recorded event in the period. The hits of
'sessions search' are matching events within the period, and a session that
started earlier contributes its qualifying events.

An event qualifies when its recorded timestamp satisfies
since <= timestamp < until. Omitted bounds are unrestricted. The session's
start time does not affect which events qualify.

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
which names both resolved instants.

Transcripts --since skips

With --since, list and search skip transcripts whose filesystem modification
time is more than 24 hours before the resolved start of the period. The
24-hour margin allows for clock skew. This check precedes ID lookup and
decompression, even with --id. Skipped files produce no read diagnostics.
Backdated files can silently hide qualifying events even when "complete" is
true. Omit --since to check those files too. --until never skips files.

Undated events

Under a period, undated events never qualify. List reports undated-events
for a session with undated events when none of its events qualify before the
end of the file. Search reports undated-events for events that match its other
criteria but lack usable timestamps. Neither diagnostic changes complete.

What list reads

Claude Code and Pi usually need only a short read of a transcript's opening
lines, and Claude Code also the end of the file for the current title. Codex
and Work transcripts are read in full to collect workspace roots across saved
turns. Cowork audits are read until a supported conversation event and a start
time are found, or the end of the file. A session whose harness recorded no
origin is also read up to its first user message. With a period, list also
scans each transcript that passes the file filters until its first event in
the period or the end of the file, and reports malformed-lines only for the
portion scanned.`)
}
