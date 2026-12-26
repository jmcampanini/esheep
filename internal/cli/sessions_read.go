package cli

import (
	"errors"
	"fmt"

	"github.com/jmcampanini/esheep/internal/session"
	"github.com/jmcampanini/esheep/internal/ui"
	"github.com/spf13/cobra"
)

func newSessionsReadCommand(load configLoader, operations commandOperations) *cobra.Command {
	var all bool
	var contextEvents int
	var id string
	var jsonOutput bool
	var lines []string
	var maxBytes int
	var maxEventBytes int
	var path string
	var roles []string
	var scriptCalls bool
	var subagents bool
	command := &cobra.Command{
		Use:   "read --id <id> [--path <path>]",
		Short: "Read a session's events, whole or by transcript line",
		Long: `Read one session's events with their recorded text, the whole session or
chosen transcript lines of it, without parsing the harness's native
transcript. 'sessions search' locates evidence and prints an excerpt of each
hit; 'sessions read' prints a hit in full, with the events around it.

--id is required. It is one exact, case-sensitive session ID, as 'sessions
list' and 'sessions search' print it. It selects among every transcript,
including subagent transcripts, whatever the archive state. An ID that names
no session fails with exit 1; so does an ID that names several transcripts
without --path, with their paths in the message. Either failure prints nothing
on stdout, with --json too. When the scan was incomplete the failure says that
the ID may exist, and when transcripts carry the ID but cannot be read or hold
no saved conversation event, it names them. Cowork accepts its full scoped ID
or its local_<id> component.

--path selects one of several transcripts that carry the --id value. It must
equal the "path" of one of them character for character, as 'sessions list'
and 'sessions search' report it. Take a path with repeated spaces or control
characters from --json, because text output changes those. --path only chooses
among the transcripts discovered under the configured session roots. It is
never opened or looked up as a file, so a relative path, another spelling of
the same file, a file outside those roots, and a transcript with another ID
all fail with exit 1 and nothing on stdout, listing the paths that carry the
ID. When the scan was incomplete the failure says instead that it could not
confirm the path has the ID. An ID that names one transcript still has to
match --path when it is given. An empty --path fails with exit 1.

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

The report counts the events left out and names the line to resume at,
"next_line". To read on, repeat the command with the same other flags and a
--line selection that starts at that line: --line <next_line>- after a read
without --line or of an open range, or --line <next_line>-<last> to end
where a closed range did. After several --line values, drop the values
already read or missing, start the one that holds "next_line" at that line,
and keep the values after it, so the lines between them stay left out.

--max-event-bytes N cuts each event's text to at most N bytes, at a UTF-8
boundary, before the --max-bytes cap is applied, so one long event does not
crowd out the events after it. N must be at least 1. Without it no event is
cut on its own. --all removes the --max-bytes cap and cannot combine with
--max-bytes, which must be at least 1. --all with --max-event-bytes returns
every selected event and still cuts each one's text; --all alone cuts
nothing.

Events are the decoded events that 'sessions search' matches: user and
assistant messages, tool calls, and tool results, including results with no
text. 'esheep sessions search --help' names the records each harness does
not decode. Each event's text is everything the transcript recorded for it:
the message text, a tool call's input, or a tool result's text blocks joined
by newlines. A tool result's content blocks that hold no text, such as an
image, are not carried: the event names their recorded types instead, and a
result holding only such blocks has empty text.

When a harness saved a shortened copy of an output, the text is that copy,
including any notice the harness wrote into it. esheep does not follow such a
notice to another file and does not mark the event: an event without
"text_cut" means only that esheep did not cut it.

Events follow transcript line order, the order the harness recorded them.
That order is not a reconstructed conversation: results of concurrent tool
calls interleave, and where a harness records more than one branch in a
file, esheep does not tell the branches apart.

--subagents returns Cowork child activity recorded inside the primary
audit. Without it those events are counted but not returned.

--script-calls returns the commands and MCP calls a Codex or ChatGPT Work
script ran without failing, which 'esheep sessions search --help' describes.
Without it they are not events: they are neither counted nor returned, and
positions number the remaining events.

Session roots are read as 'sessions list' reads them, with the same
diagnostics. A missing root is skipped. When a root or a transcript that
could carry the ID cannot be read, the ID may also name a transcript esheep
cannot see: the command still prints the events of the one session it found,
and exits 1. Unparseable transcript lines are skipped and reported as a
diagnostic without failing the command.

` + ui.StreamContractHelp + `

` + ui.JSONContractHelp + `

The JSON object contains "complete", false when a root or a transcript
that could carry the ID could not be read; "session", the session object
'sessions list' describes; "total_events", every event decoded from the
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
'esheep sessions search --help' defines them, and 'esheep help origin'
defines origins.

Text output prints the session and the count of events shown. A partial
result then has a line starting with PARTIAL: and one indented line for each
missing --line value with its reason. Each event follows as a line starting
with a colon and its line number, then its text indented four spaces. That
line carries omitted_content when the event has it, and a note follows text a
cap cut. A parenthesized count marks each place where the session's other
events are not shown. A final line reports the events the --max-bytes cap left
out and the line to resume at.`,
		Example: `  esheep sessions read --id SESSION_ID
  esheep sessions read --id SESSION_ID --line 480-
  esheep sessions read --id SESSION_ID --role user,assistant --json
  esheep sessions read --id SESSION_ID --all --max-event-bytes 500
  esheep sessions read --id SESSION_ID --line 120 --context 3
  esheep sessions read --id SESSION_ID --line 120,480-495 --json
  esheep sessions read --id SESSION_ID --line 120 --all > event.txt
  esheep sessions read --id SHARED_ID --path /path/from/sessions/list.jsonl`,
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if err := requireListValue(command, "line", lines); err != nil {
				return err
			}
			if err := requireListValue(command, "role", roles); err != nil {
				return err
			}
			request := session.RequestRead{All: all, Context: contextEvents, ID: id, Lines: lines, Roles: roles, ScriptCalls: scriptCalls, Subagents: subagents}
			if command.Flags().Changed("max-bytes") {
				request.MaxBytes = &maxBytes
			}
			if command.Flags().Changed("max-event-bytes") {
				request.MaxEventBytes = &maxEventBytes
			}
			if command.Flags().Changed("path") {
				request.Path = &path
			}
			query, err := request.Resolve()
			if err != nil {
				return err
			}

			loaded, err := loadConfiguration(command, load)
			if err != nil {
				return err
			}
			report, readErr := operations.sessionRead(command.Context(), sessionRoots(loaded), query)

			if readErr == nil {
				write := ui.WriteSessionRead
				if jsonOutput {
					write = ui.WriteSessionReadJSON
				}
				if err := write(command.OutOrStdout(), report); err != nil {
					return err
				}
			}
			if err := ui.WriteSessionDiagnostics(command.ErrOrStderr(), report.Diagnostics); err != nil {
				return err
			}
			switch {
			case readErr != nil:
				return readErr
			case report.Partial:
				state := "partial"
				if !report.Complete {
					state = "incomplete and partial"
				}
				return fmt.Errorf("session read is %s: %d of %d --line values selected no event", state, len(report.MissingLines), len(query.Lines))
			case !report.Complete:
				return errors.New("session read is incomplete")
			default:
				return nil
			}
		},
	}
	command.Flags().BoolVar(&all, "all", false, "return every selected event, whatever their total size")
	command.Flags().IntVar(&contextEvents, "context", 0, "also return this many events before and after each selected line's events")
	command.Flags().StringVar(&id, "id", "", "the exact session ID to read")
	command.Flags().BoolVar(&jsonOutput, "json", false, "emit one JSON document")
	command.Flags().StringSliceVar(&lines, "line", nil, "read only the events on transcript lines (12), ranges (12-20), or open ranges (12-); repeatable or comma-separated")
	command.Flags().IntVar(&maxBytes, "max-bytes", session.DefaultReadBytes, "return at most this many bytes of events")
	command.Flags().IntVar(&maxEventBytes, "max-event-bytes", 0, "cut each event's text to at most this many bytes (default: no cut)")
	command.Flags().StringVar(&path, "path", "", "the exact discovered transcript path to read when several share the ID")
	command.Flags().StringSliceVar(&roles, "role", nil, "read only events of any given role (user, assistant, tool); repeatable or comma-separated")
	command.Flags().BoolVar(&scriptCalls, "script-calls", false, "return the commands and MCP calls a Codex script ran without failing")
	command.Flags().BoolVar(&subagents, "subagents", false, "return embedded child activity")
	return command
}
