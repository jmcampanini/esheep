package cli

import "github.com/spf13/cobra"

func newOutputTopic() *cobra.Command {
	return newHelpTopic("output", "Text and JSON reports, streams, and color", `This topic covers the streams, color, and JSON conventions of 'sessions list',
'sessions search', and 'sessions read', then the session object, the list
report, the search report, hit fields, shared IDs, and the outcomes of
requested IDs. 'esheep help read' describes the report of 'sessions read'.

Streams

Payload goes to stdout; human-readable diagnostics and the final failure
line go to stderr. These commands never prompt and need no terminal.

Color

The table of 'sessions list' carries color only under --color=auto (the
default) when stdout is a terminal, NO_COLOR is unset or empty, and TERM is
not dumb; --color=always and --color=never override that detection.

JSON

--json writes one complete JSON document to stdout followed by a newline.
It uses two-space indentation on a terminal and one compact line otherwise.
The document never carries terminal escapes. --color has no effect on JSON.
Diagnostics and the final failure line go to stderr as in text mode, never
into the document, and the exit status still reports failure.

List and search JSON objects contain "complete", "period", "requested_ids",
"searched_sessions", "matched_sessions", and "sessions". "period" always holds
the resolved since and until instants, each null when open. An empty result
has "sessions": []. "complete" covers discovery and required reads. It can be
true when --since skips files.

Session object

Each session contains "harness" and "id" strings, "path" naming the canonical
transcript, "projects" as an array of directory paths, "archived" and
"subagent" booleans, and "modified_at" as an RFC 3339 timestamp. "started_at"
is an RFC 3339 timestamp omitted when unknown; "title" is a string omitted
when unavailable. Each session has an "origin" object with "kind" (unknown,
human, automation, agent, or subagent) and, where something was recorded,
"evidence". 'esheep help origin' defines both.

Sessions sort by start time, falling back to modification time, most recent
first.

List report

In text output each row carries the harness, session ID, recorded start time
(or file modification time when unavailable), archive state, origin, project
directories, and title where one is recorded. Best-effort fields a grammar
does not record appear as -. When a listed session shares its ID, a last
column holds the canonical transcript path of each such session, and - for the
others. 'Shared IDs' below says when that is.

list keeps the 20 most recent sessions that pass every filter. --limit N keeps
N instead, and N must be at least 1. --all keeps every one and cannot combine
with --limit. With --id the default does not apply, so list returns every
session the IDs select unless --limit is given. When a limit leaves sessions
out, text output begins with a line counting them. The scan and its
diagnostics cover every session either way. Reaching the limit exits 0.

"matched_sessions" counts every session that passes the filters before
the limit, and "omitted_sessions" the ones the limit left out. A script that
needs every session passes --all or checks that "omitted_sessions" is 0.
"searched_sessions" counts the sessions that passed every file and session
filter and, under a period, were scanned for an event in it without a read
error. Without a period it equals "matched_sessions". Text output ends with
the matched and searched counts, after the lines for requested IDs.

Search report

"matched_sessions" and "matched_hits" count every match in the whole search
whatever the page. Search JSON also contains "remaining_sessions", the matching
sessions after this page; "has_more", true when that count is positive; and
"next_cursor", the --cursor value for the next page, or null when has_more is
false. "sources" lists each session root the search considered, ordered by
harness and path, with "harness", "path" (omitted for a disabled harness),
"status" (searched, missing, unusable, or disabled), and "matched_sessions"
from that root. Roots excluded by --harness or --archive-state are not listed.
Counts cover only readable history. A root still counts as searched when
--since skips all its transcripts.

"searched_sessions" counts the sessions that passed every file and session
filter and were read for the query without a read error. Like
"matched_sessions" and "requested_ids", it describes the whole search,
whatever the page.

Text output begins with the same summary: matched, searched, and returned
counts, the sources, the next cursor when more sessions remain, and the line
for each requested ID. Each session then begins with its harness, id= followed
by the full session ID, recorded start time (or file modification time when
unavailable), project directories, title where one is recorded, archive state,
and origin. The canonical transcript path follows on the next line only for a
session that shares its ID, as 'Shared IDs' below describes. A session with
omitted hits ends with a line counting them, which are the earlier ones under
--from-end. With --full-text each hit's text follows its line, indented four
spaces, with a note after text the cap cut. Text output labels calls as
call:<tool> and results as result:<tool>, using ? for an unknown tool name,
and shows origin and recorded call IDs.

Search sessions also contain "hits", the returned matching events;
"matched_hits", every matching event in the session; and "omitted_hits", the
matching events this page left out.

Hit fields

Each hit contains "line", the 1-based transcript line number; "role", the
event role; "kind", one of message, tool_call, tool_result, or raw; and
"excerpt", a window of up to 160 bytes starting up to 40 bytes before the
match, expanded to UTF-8 boundaries with whitespace collapsed and ellipses
marking omitted text. In structured arguments the window covers only the name
or value that matched. Without a text match the window starts at the
beginning. "tool" names a known tool, "timestamp" is an RFC 3339 event time
when known, and "error": true appears only for a known tool failure.
With --full-text a hit also contains "text", omitted when the event recorded
no text or the cap is smaller than its first character. "text_cut": true
appears when the cap cut the text, with "text_bytes", the size of the whole
recorded text.

Each hit has its own "origin" object saying what produced the event, which
'esheep help origin' defines. "call_id" and "parent_call_id" relate calls,
results, and child events, as 'esheep help search' describes.

Command calls and linked results include a "sandbox" object. "policy" is
the recorded sandbox policy name when available. "execution" is "inside",
"outside", or "unknown". "escalation_requested" is true for an explicit
request, false for known ordinary arguments, and null when unknown.
Neither a request nor a failure establishes execution or approval.
Text output shows sandbox= and escalation_requested= with unknown for
missing evidence. It also shows policy= when a policy was recorded.

Shared IDs

Several transcripts can carry one session ID, and 'sessions read' then needs
--path as well. List and search text output show the path of a session whose
ID the scan found on another session too, even when a filter, the limit, or the
search left the other one out. They omit the path of every other session,
which --json and 'sessions read' give. A scan does not read the IDs of
transcripts that --since skips by modification time, that --harness or
--archive-state leaves out by location, or, without --subagents and --id, that
are stored as subagents. An ID shared only with one of those appears without a
path. 'sessions read' looks among all of them and never picks one, so it fails
and lists their paths.

Requested IDs

"requested_ids" has one entry for each distinct --id value, in the order given,
and is [] without --id. An entry holds "id", "status", and "transcripts", the
transcripts the scan examined that carry the ID, sorted by path. Each has
"harness", "path", and its own "status":

  matched             list: the session passed every filter, whether or not
                      the limit left it out. search: it has at least one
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
scan fails.`)
}
