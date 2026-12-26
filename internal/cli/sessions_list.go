package cli

import (
	"errors"
	"time"

	"github.com/jmcampanini/esheep/internal/session"
	"github.com/jmcampanini/esheep/internal/ui"
	"github.com/spf13/cobra"
)

func newSessionsListCommand(load configLoader, operations commandOperations) *cobra.Command {
	var filterFlags sessionFilterFlags
	var jsonOutput bool
	var limit int
	command := &cobra.Command{
		Use:   "list",
		Short: "List historical sessions, most recent first",
		Long: `List historical sessions under the configured session roots, most
recently started first. Claude Code and Pi usually need only a short read of
a transcript's opening lines, and Claude Code also the end of the file for
the current title. Codex and Work transcripts are read in full to collect
workspace roots across saved turns. Cowork audits are read until a supported
conversation event and a start time are found, or the end of the file. A
session whose harness recorded no origin is also read up to its first user
message. With a period, list also scans each transcript that passes the
file filters until its first event in the period or the end of the file.

Each row carries the harness, session ID, recorded start time (or file
modification time when unavailable), archive state, origin, project
directories, title where one is recorded, and the canonical transcript path.
Subagent sessions are excluded unless --subagents is set. Those are the
transcripts a harness marks as subagents and the sessions a convention
recognizes as delegated. --since and --until keep sessions with at least
one recorded event in the period. Best-effort fields a grammar does not
record appear as -.

--limit N keeps the N most recent sessions that pass every filter, and N must
be at least 1. Without it list returns all of them. When it leaves sessions
out, text output begins with a line counting them. The scan and its
diagnostics cover every session either way. Reaching the limit exits 0.

The command exits nonzero when filesystem failures prevent a complete
inventory; a missing session root merely skips that location with a
diagnostic.

` + sessionTopicsHelp + `

` + sessionIDHelp + `

` + ui.StreamContractHelp + `

` + ui.ColorContractHelp + `

` + sessionPeriodHelp + `

Under a period, undated events never qualify. List reports undated-events
for a session with undated events when none of its events qualify before the
end of the file. That diagnostic does not change complete. List stops at a
session's first qualifying event and reports malformed-lines only for the
portion scanned.

` + ui.JSONContractHelp + `

` + sessionJSONHelp + `

List JSON also contains "matched_sessions", counting every session that
passes the filters before --limit, and "omitted_sessions", the ones --limit
left out, 0 without it.

"searched_sessions" counts the sessions that passed every file and session
filter and, under a period, were scanned for an event in it without a read
error. Without a period it equals "matched_sessions". Text output ends with
the matched and searched counts, after the lines for requested IDs.

` + sessionRequestedIDsHelp,
		Example: `  esheep sessions list --since 7d --limit 20
  esheep sessions list --since 2026-01-02T09:00:00Z --until 2026-01-02T17:30:00Z
  esheep sessions list --exclude-id SESSION_ID,OTHER_ID --limit 5 --json`,
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			requestFilter, err := filterFlags.requestFilter(time.Now())
			if err != nil {
				return err
			}
			filter, err := requestFilter.Resolve()
			if err != nil {
				return err
			}

			var requestLimit *int
			if command.Flags().Changed("limit") {
				requestLimit = &limit
			}
			sessionLimit, err := session.ResolveListLimit(requestLimit)
			if err != nil {
				return err
			}

			loaded, err := loadConfiguration(command, load)
			if err != nil {
				return err
			}
			report := operations.sessionList(command.Context(), sessionRoots(loaded), filter).Limit(sessionLimit)

			if jsonOutput {
				if err := ui.WriteSessionListJSON(command.OutOrStdout(), report); err != nil {
					return err
				}
			} else if err := ui.WriteSessionList(command.OutOrStdout(), report, useColor(command, command.OutOrStdout())); err != nil {
				return err
			}
			if err := ui.WriteSessionDiagnostics(command.ErrOrStderr(), report.Diagnostics); err != nil {
				return err
			}
			if !report.Complete {
				return errors.New("session inventory is incomplete")
			}
			return nil
		},
	}
	registerSessionFilterFlags(command, &filterFlags)
	command.Flags().BoolVar(&jsonOutput, "json", false, "emit one JSON document")
	command.Flags().IntVar(&limit, "limit", 0, "return at most this many sessions, most recent first (default all)")
	return command
}
