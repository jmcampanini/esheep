package cli

import "github.com/spf13/cobra"

func newReadTopic() *cobra.Command {
	return newHelpTopic("read", "What sessions read returns, its caps, and resuming", `'sessions read' prints one session's events without parsing the harness's
native transcript. 'sessions search' locates evidence and prints an excerpt of
each hit; 'sessions read' prints a hit in full, with the events around it.
This topic covers choosing the session, selecting events, partial reads, size
caps, resuming, what an event holds, incomplete scans, and the report.

Choosing the session

--id is required. It is one exact, case-sensitive session ID, as 'sessions
list' and 'sessions search' print it; search text output puts it after id=.
Take an ID with leading, trailing, or repeated spaces or with control
characters from --json, because text output changes those. --id selects among
every transcript, including subagent transcripts, whatever the archive state.
An ID that names no session fails with exit 1; so does an ID that names
several transcripts without --path, with their paths in the message. Either
failure prints nothing on stdout, with --json too. When the scan was
incomplete the failure says that the ID may exist, and when transcripts carry
the ID but cannot be read or hold no saved conversation event, it names them.
Cowork accepts its full scoped ID or its local_<id> component.

--path selects one of several transcripts that carry the --id value. It must
equal the "path" of one of them character for character, as 'sessions list'
and 'sessions search' report it with --json. Their text output shows the path
of a session that shares its ID, as 'esheep help output' describes, but
changes repeated spaces and control characters. --path only chooses among the
transcripts discovered under the configured session roots. It is never opened
or looked up as a file, so a relative path, another spelling of the same file,
a file outside those roots, and a transcript with another ID all fail with
exit 1 and nothing on stdout, listing the paths that carry the ID. When the
scan was incomplete the failure says instead that it could not confirm the
path has the ID. An ID that names one transcript still has to match --path
when it is given. An empty --path fails with exit 1.

Selecting events

Without --line the command selects every event of the session. A session
with no event to select then succeeds and returns none. --line selects the
events on one transcript line (12), on an inclusive range of lines (12-20),
or on a line and every line after it (12-); repeat the flag or separate
values with commas to select several. --context adds that many events before
and after the events of each --line value, and requires --line. It counts
events, not lines. An event selected more than once is returned once.

--role selects only user, assistant, or tool events; tool covers both calls
and results. Repeat the flag or separate roles with commas to select events
of any of them. Without it events of every role are selected. The role
applies first: events of other roles are not returned, --context does not
count them, and they use none of the size cap.

--subagents returns Cowork child activity recorded inside the primary
audit. Without it those events are counted but not returned.

--script-calls returns the commands and MCP calls a Codex or ChatGPT Work
script ran without failing, which 'esheep help search' describes. Without it
they are not events: they are neither counted nor returned, and positions
number the remaining events.

Partial reads

When some --line values select an event and others select none, the result is
partial. The command returns exactly what it would without the missing values,
marks the report partial, names each missing value with its reason, and exits
1 with a final stderr line that counts them. When no --line value selects an
event, the command fails with exit 1, prints nothing on stdout, with --json
too, and says why each value selected none. The reasons are:

  needs-subagents              The lines hold child activity; add --subagents.
  needs-script-calls           The lines hold a script's call; add
                               --script-calls.
  needs-role                   The lines hold only events of roles that --role
                               leaves out.
  needs-subagents-and-role     The lines hold child activity, of roles that
                               --role leaves out.
  needs-script-calls-and-role  The lines hold a script's call, of a role that
                               --role leaves out.
  past-end                     The lines are past the end of the transcript.
  not-decoded-and-past-end     The lines hold no decoded event, and the range
                               runs past the end of the transcript.
  not-decoded                  The lines hold no decoded event.

Each value gets the first of these that applies. Lines that cannot be parsed
are not decoded events. 'sessions search <pattern> --raw --subagents --id
<id>' matches lines that are not decoded events.

Size caps

At most --max-bytes bytes of events are returned (default 24000), counting
each returned event as its compact JSON encoding. The rest of the JSON
document and any indentation do not count toward the cap. Without --line, or
on the --line lines, events are admitted first, in transcript order and a
whole line at a time, until a line's events do not fit. The first line is
always returned: when its events exceed the cap, their text is cut as far as
the cap needs, at a UTF-8 boundary, and the cap is exceeded only when it is
smaller than those events with no text. Context events are admitted next,
nearest first, and only when every event admitted before them fits whole.
Stopping at the cap exits 0.

--max-event-bytes N cuts each event's text to at most N bytes, at a UTF-8
boundary, before the --max-bytes cap is applied, so one long event does not
crowd out the events after it. N must be at least 1. Without it no event is
cut on its own. --all removes the --max-bytes cap and cannot combine with
--max-bytes, which must be at least 1. --all with --max-event-bytes returns
every selected event and still cuts each one's text; --all alone cuts
nothing. To write one long event whole to a file:

  esheep sessions read --id SESSION_ID --line 120 --all > event.txt

Resuming

The report counts the events left out and names the line to resume at,
"next_line". To read on, repeat the command with the same other flags and a
--line selection that starts at that line: --line <next_line>- after a read
without --line or of an open range, or --line <next_line>-<last> to end
where a closed range did. After several --line values, drop the values
already read or missing, start the one that holds "next_line" at that line,
and keep the values after it, so the lines between them stay left out.

What an event holds

Events are the decoded events that 'sessions search' matches: user and
assistant messages, tool calls, and tool results, including results with no
text. 'esheep help search' names the records each harness does not decode.
Each event's text is everything the transcript recorded for it: the message
text, a tool call's input, or a tool result's text blocks joined by newlines.
A tool result's content blocks that hold no text, such as an image, are not
carried: the event names their recorded types instead, and a result holding
only such blocks has empty text.

When a harness saved a shortened copy of an output, the text is that copy,
including any notice the harness wrote into it. esheep does not follow such a
notice to another file and does not mark the event: an event without
"text_cut" means only that esheep did not cut it.

Events follow transcript line order, the order the harness recorded them.
That order is not a reconstructed conversation: results of concurrent tool
calls interleave, and where a harness records more than one branch in a
file, esheep does not tell the branches apart.

Incomplete scans

Session roots are read as 'sessions list' reads them, with the same
diagnostics. A missing root is skipped. When a root or a transcript that
could carry the ID cannot be read, the ID may also name a transcript esheep
cannot see: the command still prints the events of the one session it found,
and exits 1. Unparseable transcript lines are skipped and reported as a
diagnostic without failing the command.

JSON report

'esheep help output' describes the JSON conventions every command shares. The
JSON object contains "complete", false when a root or a transcript that could
carry the ID could not be read; "session", the session object
'esheep help output' describes; "total_events", every event decoded from the
transcript, whatever its role; "events", the returned events in transcript
order; "omitted_events", the selected and context events the --max-bytes cap
left out; and "next_line", the transcript line of the first selected event
left out, or null when it left out none or only context. "partial" is true
when some --line values selected no event beside others that did, and false
otherwise. "missing_lines" has one entry for each of those values, in the
order given, and is [] without any. An entry holds "lines", the value as a
line or range; "reason", one of the codes above; and "message", the reason in
words with the flags to add or the line the transcript ends at.

Each event contains "line", the 1-based transcript line number, which
several events can share; "position", the event's 1-based place among all of
the transcript's events of every role, so consecutive positions mean adjacent
events and a jump means events are not shown; and "text", the recorded text.
"text_cut": true appears when either cap cut the text, with "text_bytes", the
size of the whole recorded text. "omitted_content" appears on a tool result
whose recorded content has blocks without text, listing each such block type
once as the harness names it, for example image. Each event also contains
"kind", "role", "origin", "tool", "timestamp", "error", "call_id",
"parent_call_id", and optional "sandbox" exactly as a search hit does;
'esheep help output' defines them.

Text report

Text output prints the session as search text output does, with its ID after
id= and always with its path, and the count of events shown. A partial result
then has a line starting with PARTIAL: and one indented line for each missing
--line value with its reason. Each event follows as a line starting with a
colon and its line number, then its text indented four spaces. That line
carries omitted_content when the event has it, and a note follows text a cap
cut. A parenthesized count marks each place where the session's other events
are not shown. A final line reports the events the --max-bytes cap left out
and the line to resume at.`)
}
