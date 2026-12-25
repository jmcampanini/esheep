package cli

import "github.com/spf13/cobra"

// sessionTopicsHelp points a session command's help at the topics that hold
// the reference text every session command shares.
const sessionTopicsHelp = `'esheep help harnesses' describes what is read for each harness: storage
locations, the files that qualify, projects, titles, archive state, subagent
markers, and the diagnostics a scan reports. 'esheep help origin' describes
session and event origins and the conventions that recognize delegated
sessions.`

func newHarnessesTopic() *cobra.Command {
	return newHelpTopic("harnesses", "What esheep reads for each harness", `esheep reads the sessions of five harnesses where each harness keeps them.
This topic states which files are read for each harness and where a
session's projects, title, archive state, and subagent marker come from.
'sessions list', 'sessions search', and 'sessions peek' all follow it.

`+sessionSinceHelp+`

Session roots default to ~/.claude/projects, ~/.pi/agent/sessions,
~/.codex/sessions, and ~/.codex/archived_sessions. Configure the Claude and Pi
paths and the Codex home under [sessions] in TOML; Codex transcript paths are
derived from its home. 'esheep config --help' describes every setting.

claude-cowork reads local Cowork conversations from
[sessions.claude-cowork].path. Its precedence is --claude-cowork-sessions-path,
ESHEEP_CLAUDE_COWORK_SESSIONS_PATH, TOML, then the platform default. On macOS,
the default is ~/Library/Application Support/Claude/local-agent-mode-sessions.
Linux requires an explicit path; an empty path disables Cowork discovery.
Only <scope>/<scope>/local_<id>/audit.jsonl files are discovered. Scope names
are opaque. The adjacent <scope>/<scope>/local_<id>.json file supplies companion
metadata. Supporting files and regular Claude chats are not session sources.

The codex harness includes Codex CLI and desktop sessions. chatgpt-work
identifies local ChatGPT Work tasks whose recorded originator is exactly
codex_work_desktop. Missing or unrecognized originators are classified as codex.
Subagents use their own recorded originator.

Both harnesses share [sessions.codex].home. Its precedence is --codex-home,
ESHEEP_CODEX_HOME, CODEX_HOME, TOML, then ~/.codex. The sessions and
archived_sessions directories beneath that home are read in place, and so is
its session_index.jsonl title index; no other home is scanned. Shared storage
is discovered once; root diagnostics use codex. Omit --harness to include all
harnesses, or use --harness codex,chatgpt-work to select both.

Codex and Work rollouts are discovered as .jsonl files and as
Zstandard-compressed .jsonl.zst files in both directories. A compressed
rollout is decompressed while streaming and never written back out; its
result path names the compressed file, and hit line numbers address lines of
the decompressed content. A compressed rollout and a plain rollout of the same
session are distinct files and remain separate results. If decompression
fails, esheep reports transcript-read and marks the scan incomplete.
Other harnesses discover only .jsonl transcripts.

Work and Cowork transcripts qualify when they contain a supported user message,
assistant message, tool call, or tool result. Transcripts holding only titles,
injected context, or compaction summaries are excluded, including from --raw
searches.
Partial or unknown local history qualifies; results do not imply complete
remote history. A transcript's history_base may reference earlier history
elsewhere. That history is not expanded or searched through the reference;
hits address only saved lines in each discovered file. Cowork uses its
session folder's relative path, including both scopes, as its ID.
Companion metadata supplies title, creation time,
selected host folders, and the archive flag. Missing or invalid companions
do not exclude readable messages. Invalid or mismatched companions produce
diagnostics; a mismatched sessionId discards that companion's metadata.
Cowork event times prefer timestamp, then _audit_timestamp. A missing creation
time falls back to the first recorded event time.

Every session has a projects array. Claude Code and Pi supply their recorded
working directory. Cowork supplies userSelectedFolders, excluding its execution
working directory. Codex and Work supply the distinct workspace_roots across
saved turn_context records, falling back to the session header's cwd when no
workspace roots are recorded. --project matches any path, case-insensitively.
Unknown folders produce an empty array and do not match --project.

A session's title comes from where its harness records one. Claude Code
writes custom-title records into the transcript and writes the current title
again as the session grows. A Claude session shows the last custom title in
the final 64 KB of its file; failing that, the first custom title in its
opening 512 lines; failing that, the first ai-title there. Pi shows the first
session_info name in a transcript's opening 512 lines. Codex and Work
rollouts hold no title. Such a session shows the last thread_name recorded
for its ID in session_index.jsonl, and has no title when that file is
missing or does not name it. An index that exists and cannot be read is a
metadata-read diagnostic and makes the scan incomplete. Cowork shows its
companion's title.

Active and archived transcripts are included by default. --archive-state
all|active|archived selects archive state independently of --subagents.
Cowork uses its companion's isArchived flag; absent or invalid evidence means
not archived. Claude and Pi are treated as active. Both Codex directories
are discovered before filtering so overlapping files have one archive state.
Repeated physical files, including hard links, appear once; archive placement
and its path win when a file occurs in both locations. Distinct files with
the same session ID remain separate.

A session is a subagent, and left out unless --subagents is set, when its
harness marks it or a convention recognizes it. Claude Code marks every
transcript beneath a directory named subagents, at any depth. Pi marks a
transcript that has a sibling file named after it with .meta appended. Codex
and Work mark a rollout whose header has a source.subagent member or a
thread_source of subagent. A convention recognizes a delegated session from
the text of its first user message where the harness recorded nothing;
'esheep help origin' lists the conventions.

Primary activity includes requests to subagents and their returned results.
--subagents additionally includes child activity, including Cowork records
marked with parent_tool_use_id inside the primary audit. An audit remains one
session result. --raw searches all original lines in included transcripts,
including embedded child activity, without decoding event roles.

Selecting a harness with no configured path reports a nonfatal diagnostic
naming its setting. Disabled harnesses are skipped quietly when --harness is
omitted. Missing locations are skipped with diagnostics. Unreadable inputs and
detected file moves make the scan incomplete; rerun after moves finish.
Unreadable Cowork companions make the scan incomplete while preserving
readable hits. Scans are not atomic snapshots and do not retry. "complete"
describes the filesystem scan, not conversation or remote-history
completeness.`)
}

func newOriginTopic() *cobra.Command {
	return newHelpTopic("origin", "Who started a session and what produced an event", `Sessions and events each carry an "origin" object. A session's origin says
what started the session. An event's origin says what produced that event.
The two are independent. A session a person started holds events an agent
and its tools produced.

Session origin

A session's origin has "kind": unknown, human, automation, agent, or
subagent. It comes from what the harness recorded about initiation and,
where the harness recorded nothing, from a convention. Subagent origin always
accompanies "subagent": true and follows the markers 'esheep help harnesses'
lists. Claude, Pi, and Cowork record nothing more, so their other sessions
have unknown origin unless a convention applies; Cowork session origin is
unknown even when the audit includes child activity.

Codex and Work use the subagent markers first, then source.internal (agent),
then thread_source: user means human, automation means automation, and
memory_consolidation means agent. Other values mean unknown. thread_source
is the harness's analytics classification: human means recorded user initiation,
not independently verified human action. Automation does not distinguish a
scheduled run from a manual run. Source strings such as cli, vscode, and exec,
and the originator product name, do not establish initiation.

Conventions

Tools that start sessions for an agent open the first message with fixed
wording. Where a session's origin would otherwise be unknown, esheep reads the
session up to its first user message and compares that message with the
conventions below, in this order. The first that matches sets the origin's
kind. A recorded origin is never replaced, and only a subagent convention
leaves a session out of the default listing.

  t3-delegate, subagent. The message starts with
      Act as the <role> sub-agent for this task.
    or with the t3-agent-thread line followed by it. <role> is lowercase
    letters and hyphens.

  t3-agent-thread, agent. The message starts with
      [T3 Code: the agent in T3 thread "<id>" sent this message, not the
      user.]
    An agent opened the session. A person may have continued it, so it
    stays listed.

  t3-scheduled-task, automation. The message starts with
      [T3 Code: scheduled task "<id>" sent this prompt, not the user typing
      in this chat.]

  pi-subagent-task, subagent. The message's first line is exactly
      # Your task
    and the message ends with
      reported back to the caller as your result.

The bracketed lines are shown wrapped; each is one line in a message. Matching
is exact and case-sensitive. A convention is wording a tool writes by habit,
so a person who opened a session with the same words would be recognized too.
The list is built into esheep and changes only with a release.

Evidence

Origin objects may include "evidence", a map of native field paths to recorded
string or number values rendered as strings. Codex and Work session evidence
comes from source, thread_source, and originator. Nested object keys become
dotted paths. Nulls, booleans, and arrays are omitted. Evidence is bounded to
four object descents per root and 32 entries in sorted key order. Keys longer
than 256 bytes are omitted; values longer than 256 bytes are shortened at a
UTF-8 boundary with a trailing '...' inside that limit. Evidence is not a
complete copy of native metadata. A session origin a convention set also has
the evidence key "convention", whose value is the convention's name; that key
is esheep's own and marks an origin read from text. Text output also shows
origins and evidence.

Event origin

Each search hit and peek event has its own origin with "kind": unknown,
human, agent, harness, or tool. Role describes the transcript channel, not
human authorship.
Assistant messages and tool calls have agent origin; results have tool origin,
meaning the recorded tool-result channel (including harness error text).
Claude and Cowork user-message origin.kind maps human to human,
task-notification to harness, and peer or coordinator to agent. Absent or null
origin falls back to turnOrigin: human, peer, and task_notification map to
human, agent, and harness. Conflicting mapped origins mean unknown. Evidence
includes only the origin.kind scalar, turnOrigin, and promptSource;
promptSource alone never establishes authorship. Unknown labels remain unknown.
Codex user.text, legacy user messages, and Pi user messages have unknown origin.
Injected text remains excluded according to the harness metadata; a non-meta
task notification is a message with harness origin. Raw hits have unknown
origin and no decoded call relationships.`)
}
