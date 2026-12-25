package cli

import (
	"errors"
	"strings"
	"time"

	"github.com/jmcampanini/esheep/internal/session"
	"github.com/jmcampanini/esheep/internal/ui"
	"github.com/spf13/cobra"
)

func newSessionsSearchCommand(load configLoader, operations commandOperations) *cobra.Command {
	var all bool
	var argFilters []string
	var cursor string
	var errorsOnly bool
	var escalationRequested bool
	var sandbox string
	var filterFlags sessionFilterFlags
	var fromEnd bool
	var fullText bool
	var hitLimit int
	var jsonOutput bool
	var limit int
	var maxBytes int
	var raw bool
	var roles []string
	var scriptCalls bool
	var tool string
	command := &cobra.Command{
		Use:   "search [pattern]",
		Short: "Search session transcripts in their native files",
		Long: `Search historical session transcripts for matching events, reading each
harness's native grammar in place and printing hits as line numbers within
the canonical transcript file.

esheep decodes every transcript line before matching, so the pattern runs
against what was actually said or done, not escaped JSON: user text,
assistant text, and tool calls and results (tool arguments and output). The
pattern is a case-insensitive Go regular expression and is optional when
--tool, --arg, --errors, --sandbox, or --escalation-requested selects events.
An empty pattern fails with exit 1. Use '.' to select every event that has
text to match. A hit carries an excerpt of the event. --full-text adds the
event's recorded text, and 'sessions read' prints a hit with the events
around it.

In a tool call with structured arguments, the pattern is matched against each
argument name and each value on its own, at any depth. Strings are decoded, so
a newline in a command is a real newline. A match never spans a name and its
value or two values. Numbers and booleans match as recorded. Null values and
empty objects and arrays have nothing to match. A call is one hit however many
of its names and values match. Its excerpt is the first value that matches,
or the first name when no value does. Its recorded text is still the whole
arguments as JSON. Plain-text input, such as a Codex exec script, is matched
as text and never parsed as JSON.

--id limits which sessions are searched. A pattern or tool filter is still
required. 'sessions list' with --id locates a session without searching its
content. Subagent sessions are searched only with --subagents. Those are the
transcripts a harness marks as subagents and the sessions a convention
recognizes as delegated.

Search scans every transcript that passes the filters, then returns a page of
results. Sessions follow the documented session order below. Hits within a
session follow transcript line order. A page holds at most --limit sessions
(default 10), each with its first --hit-limit hits (default 5). --from-end
keeps each session's last --hit-limit hits instead. --all returns every
matching session with every hit and cannot combine with --limit, --hit-limit,
or --from-end; both limits must be at least 1. When more sessions remain, the
report carries a cursor: pass it to --cursor with the same search to return
the sessions after that page. A cursor marks a position in the session order,
so sessions that start after it was issued appear only on a new first page,
and a cursor that names no remaining position returns an empty page. To see
more hits from one session, select it with --id and raise --hit-limit.
Stopping at a limit exits 0.

--full-text adds each returned hit's recorded text, the text 'sessions read'
prints for that event. A raw hit's text is its undecoded line. --max-bytes N
caps each hit's text at N bytes, cutting at a UTF-8 boundary. It requires
--full-text and N must be at least 1. Paged results default to 24000 bytes
per hit. With --all there is no cap unless you pass --max-bytes.
Matching and excerpts use the whole text, so the match can fall beyond the
returned prefix.

With --all, --full-text uses the text found during the search. It does
not reopen transcripts to check for later edits or deletions. The search
is not an atomic snapshot.

Without --all, --full-text reads only the selected page's transcripts again
and reports each hit as it matches on that second read. The first read alone
decides --since and --until membership and whether embedded child events are
included. If a transcript cannot be read again or a hit no longer matches on
its line, search reports transcript-read, keeps only that session's excerpts
and marks the report incomplete.

Two searches read the first user event and the last assistant event of each
session on a page, which is how most sessions began and ended. Where a
message's text blocks are decoded as separate events, these searches return
only its first or last block. The last assistant event can be a progress
update when the session stopped mid-turn. A session with no matching event
is absent from a search, so 'sessions list' with the same filters shows
which sessions a search left out. A page holds --limit sessions, so raise
--limit or follow the cursor until "remaining_sessions" is 0, and raise
--max-bytes when a hit reports "text_cut":

  esheep sessions search . --role user --hit-limit 1 --full-text \
    --limit 1000 --json
  esheep sessions search . --role assistant --hit-limit 1 --from-end \
    --full-text --limit 1000 --json

--role limits matching to user, assistant, or tool events. Repeat the flag or
separate roles with commas to match events of any of them; hits keep
transcript order. --tool limits to calls of and results from one tool.
--errors keeps only tool results whose grammar flags a failure. With a tool
filter, tool is the only role --role accepts. --raw matches undecoded lines
and cannot combine with --role, --tool, --arg, --errors, --sandbox,
--escalation-requested, --script-calls, --since, or --until.

--arg PATH=VALUE selects tool calls, never results, whose structured arguments
hold exactly VALUE at PATH. The comparison is case-sensitive and by text, so
count=3 matches both 3 and "3". Null, objects, and arrays never match. PATH
starts at the root of the arguments. Dots separate object keys and [0] is an
array index, as in items[0].name=x; digits without brackets are a key. Put a
key that contains dots or other special characters in double quotes, as in
'"a.b".c=x', where \" and \\ are the only escapes. PATH ends at the first =
outside a quoted key, and VALUE can be empty. Repeat --arg to require every
one on the same call. Add --tool or a pattern to narrow the same calls
further. --arg cannot combine with --errors, which selects results. A
plain-text script never satisfies --arg, and neither does JSON that a command
only prints.

--sandbox inside, outside, or unknown selects command calls by recorded
execution. --escalation-requested selects calls that explicitly ask for more
access. Together they require both conditions. Each filter searches the
call once, using its text and timestamp. With --errors they search failed
results instead, using the result's text and timestamp.
Setting --escalation-requested=false disables the filter. To find known
ordinary calls, select "escalation_requested" equal to false in JSON.

Claude Code and Cowork Bash calls use the linked result's sandboxed flag
and the input's dangerouslyDisableSandbox request. Codex and ChatGPT Work
record a turn policy, which cannot establish where a command ran. The
exec_command, shell, and shell_command tools can request escalation in
their arguments. A Codex exec script with direct tools.exec_command calls
is searched as one script. Literal sandbox_permissions requests belong to
the script, never to an individual CommandExecution record. Scripts are
parsed without running them. Calls inside functions or conditional branches
can be missed. Dynamic arguments can leave the request unknown. Other
tools, messages, and raw lines have no sandbox metadata.

Codex and ChatGPT Work run commands and MCP calls from scripts. A transcript
records the script as one tool call and one result. Newer transcripts also
record each command and MCP call the script ran, as a call and a result on
one transcript line with a shared "call_id". The call's timestamp is the
recorded start and the result's the recorded completion, so their difference
is the time between the two. Either falls back to the record's own timestamp
when the transcript does not record it. A command's own recorded duration can
be shorter and is not decoded. A command has no tool name.

A failure is flagged on the command or MCP call, never on the script's own
result, so --errors matches those. Failed commands and MCP calls are always
decoded. --script-calls also decodes the ones that did not fail. Without it
their output is searched only where the script's result repeats it, and
output the script did not pass on cannot match. With it, output the script
repeats matches twice, once in the command's result and once in the
script's; a failed command's output always can. Transcripts without those
records flag failures only on MCP calls and may report one MCP call twice
under different tool names. Decoded search omits web-search events. Use --raw
to inspect records that are not decoded.

Decoded search omits text that Claude Code or Cowork flags as injected or as
a compaction summary. One record can hold a prompt beside the skill text its
slash command injected; the prompt is decoded when the record counts the text
blocks the user wrote. Use --raw to match the omitted text.

Cowork decoded search supports user and assistant text, tool_use inputs,
and tool_result text. Thinking, images, documents, system events, rate-limit
events, and result summaries are not decoded search events. Only tool_result
is_error flags match --errors; a session-level result.is_error is not a tool
failure. Unknown tool names remain unset when the call is absent from the
saved history. Use --raw to inspect other records in qualifying audits.

` + sessionTopicsHelp + `

` + sessionIDHelp + `

Unparseable transcript lines are skipped and reported as diagnostics without
failing the search. The command exits nonzero when filesystem failures
prevent a complete search.

` + ui.StreamContractHelp + `

` + sessionPeriodHelp + `

With a period, hits are matching events within that period. A session that
started earlier contributes its qualifying events. Undated events never
qualify. Search reports undated-events for events that match its other
criteria but lack usable timestamps. That diagnostic does not change
complete. --raw cannot combine with --since or --until.

` + ui.JSONContractHelp + `

` + sessionJSONHelp + `

Search JSON also contains "matched_sessions" and "matched_hits", counting every
match in the whole search whatever the page; "remaining_sessions", the matching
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

` + sessionRequestedIDsHelp + `

Text output begins with the same summary: matched, searched, and returned
counts, the sources, the next cursor when more sessions remain, and the lines
for requested IDs that did not match. A session with omitted hits ends with a
line counting them, which are the earlier ones under --from-end. With
--full-text each hit's text follows its line, indented four spaces, with a
note after text the cap cut.

Search sessions also contain "hits", the returned matching events;
"matched_hits", every matching event in the session; and "omitted_hits", the
matching events this page left out. Each hit contains "line", the 1-based
transcript line number; "role", the event role; "kind", one of message,
tool_call, tool_result, or raw; and "excerpt", a window of up to 160 bytes
starting up to 40 bytes before the match, expanded to UTF-8 boundaries with
whitespace collapsed and ellipses marking omitted text. In structured
arguments the window covers only the name or value that matched. Without a
text match the window starts at the beginning. "tool" names a known tool,
"timestamp" is an RFC 3339 event time when known, and "error": true appears
only for a known tool failure.
With --full-text a hit also contains "text", omitted when the event recorded
no text or the cap is smaller than its first character. "text_cut": true
appears when the cap cut the text, with "text_bytes", the size of the whole
recorded text.

Command calls and linked results include a "sandbox" object. "policy" is
the recorded sandbox policy name when available. "execution" is "inside",
"outside", or "unknown". "escalation_requested" is true for an explicit
request, false for known ordinary arguments, and null when unknown.
Neither a request nor a failure establishes execution or approval.
Text output shows sandbox= and escalation_requested= with unknown for
missing evidence. It also shows policy= when a policy was recorded.

Each hit has its own "origin" object with "kind": unknown, human, agent,
harness, or tool, saying what produced the event. 'esheep help origin'
defines the kinds and their evidence. Raw hits have unknown origin and no
decoded call relationships.

"call_id", when recorded, identifies a tool call or the call a result belongs
to. "parent_call_id" identifies the enclosing call for every Cowork child
event, including messages. It names the spawning call in the enclosing scope,
not the event's own call. Associate calls and results by canonical path,
parent_call_id, and nonempty call_id, never by adjacency or tool name.
An absent parent_call_id denotes the main scope. A missing call_id means the
relationship is unknown. A call may have zero, one, or multiple results, and
a result may refer to a call absent from the saved history. Search filters
may return only one side of a relationship. Text output labels calls as
call:<tool> and results as result:<tool>, using ? for an unknown tool name,
and shows origin and recorded call IDs.`,
		Example: `  esheep sessions search timeout --harness codex --since 7d
  esheep sessions search timeout --since 7d --cursor CURSOR
  esheep sessions search timeout --since 2026-01-02T15:04:05Z
  esheep sessions search timeout --exclude-id SESSION_ID,OTHER_ID
  esheep sessions search . --id SESSION_ID --hit-limit 50
  esheep sessions search --errors --since 7d --json
  esheep sessions search --tool Skill --arg skill=pr-loop
  esheep sessions search '\bgit push' --tool Bash --arg run_in_background=true
  esheep sessions search --sandbox outside --escalation-requested --json
  esheep sessions search . --role user --hit-limit 1 --full-text --json
  esheep sessions search . --role user --all --full-text --max-bytes 3000 --json
  esheep sessions search 'mise run' --harness codex --script-calls`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			requestFilter, err := filterFlags.requestFilter(time.Now())
			if err != nil {
				return err
			}
			if command.Flags().Changed("sandbox") && sandbox == "" {
				return errors.New("--sandbox must be inside, outside, or unknown")
			}
			if err := requireListValue(command, "role", roles); err != nil {
				return err
			}
			requestQuery := session.RequestQuery{
				Args: argFilters, Errors: errorsOnly, EscalationRequested: escalationRequested, Sandbox: sandbox,
				Pattern: strings.Join(args, ""), Raw: raw, Roles: roles, ScriptCalls: scriptCalls, Tool: tool,
			}
			filter, query, err := session.ResolveSearch(requestFilter, requestQuery)
			if err != nil {
				return err
			}
			requestPage := session.RequestPage{All: all, FromEnd: fromEnd, FullText: fullText}
			if command.Flags().Changed("cursor") {
				requestPage.Cursor = &cursor
			}
			if command.Flags().Changed("hit-limit") {
				requestPage.HitLimit = &hitLimit
			}
			if command.Flags().Changed("limit") {
				requestPage.Limit = &limit
			}
			if command.Flags().Changed("max-bytes") {
				requestPage.MaxBytes = &maxBytes
			}
			page, err := requestPage.Resolve()
			if err != nil {
				return err
			}

			loaded, err := loadConfiguration(command, load)
			if err != nil {
				return err
			}
			if all && page.FullText {
				query.CaptureText = &session.TextCapture{After: page.After, MaxBytes: page.MaxTextBytes}
			}
			report := operations.sessionSearch(command.Context(), sessionRoots(loaded), filter, query).Paginate(page)
			if !all && page.FullText {
				report = report.ReadText(command.Context(), query, page.MaxTextBytes)
			}

			if jsonOutput {
				if err := ui.WriteSessionSearchJSON(command.OutOrStdout(), report); err != nil {
					return err
				}
			} else if err := ui.WriteSessionSearch(command.OutOrStdout(), report, page.FromEnd); err != nil {
				return err
			}
			if err := ui.WriteSessionDiagnostics(command.ErrOrStderr(), report.Diagnostics); err != nil {
				return err
			}
			if !report.Complete {
				return errors.New("session search is incomplete")
			}
			return nil
		},
	}
	registerSessionFilterFlags(command, &filterFlags)
	command.Flags().BoolVar(&all, "all", false, "return every matching session and hit, with no default cap on --full-text")
	command.Flags().StringArrayVar(&argFilters, "arg", nil, "limit to tool calls whose argument at PATH is exactly VALUE, as PATH=VALUE; repeat to require all")
	command.Flags().StringVar(&cursor, "cursor", "", "return the sessions after the page that printed this cursor")
	command.Flags().BoolVar(&escalationRequested, "escalation-requested", false, "select explicit requests for additional access (false disables this filter)")
	command.Flags().StringVar(&sandbox, "sandbox", "", "filter command execution (inside, outside, unknown)")
	command.Flags().BoolVar(&errorsOnly, "errors", false, "keep only tool results flagged as failures")
	command.Flags().BoolVar(&fromEnd, "from-end", false, "keep each session's last --hit-limit hits instead of its first")
	command.Flags().BoolVar(&fullText, "full-text", false, "add each returned hit's recorded text")
	command.Flags().IntVar(&hitLimit, "hit-limit", session.DefaultHitLimit, "return at most this many hits per session")
	command.Flags().BoolVar(&jsonOutput, "json", false, "emit one JSON document")
	command.Flags().IntVar(&limit, "limit", session.DefaultLimit, "return at most this many sessions")
	command.Flags().IntVar(&maxBytes, "max-bytes", session.DefaultTextBytes, "cap each hit's recorded text in bytes (requires --full-text)")
	command.Flags().BoolVar(&raw, "raw", false, "match the pattern against undecoded transcript lines")
	command.Flags().StringSliceVar(&roles, "role", nil, "limit to events of any given role (user, assistant, tool); repeatable or comma-separated")
	command.Flags().BoolVar(&scriptCalls, "script-calls", false, "also decode the commands and MCP calls a Codex script ran without failing")
	command.Flags().StringVar(&tool, "tool", "", "limit to calls of and results from one tool")
	return command
}
