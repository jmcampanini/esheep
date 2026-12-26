package cli

import (
	"errors"
	"time"

	"github.com/jmcampanini/esheep/internal/session"
	"github.com/jmcampanini/esheep/internal/ui"
	"github.com/spf13/cobra"
)

func newSessionsListCommand(load configLoader, operations commandOperations) *cobra.Command {
	var all bool
	var filterFlags sessionFilterFlags
	var jsonOutput bool
	var limit int
	command := &cobra.Command{
		Use:   "list",
		Short: "List historical sessions, most recent first",
		Long: `List historical sessions under the configured session roots, most recently
started first, with the ID that 'sessions read' takes. A session that shares
its ID with another also gets its transcript path, for 'sessions read --path'.
--json gives the path of every session. The file can be read there directly;
esheep only reads transcripts and never changes one. Subagent sessions are
left out unless --subagents is set. Pass --all to count or process every
matching session.`,
		Example: `  esheep sessions list --since 7d --limit 50
  esheep sessions list --since 2026-01-02T09:00:00Z --until 2026-01-02T17:30:00Z
  esheep sessions list --project my-app --harness claude,codex --all --json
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
			sessionLimit, err := session.ResolveListLimit(filter, all, requestLimit)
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

	report := newFlagGroup("Limit and output")
	report.IntVar(&limit, "limit", session.DefaultListLimit, "most recent sessions to list; --id lists every match")
	report.BoolVar(&all, "all", false, "every session the filters select")
	report.BoolVar(&jsonOutput, "json", false, "emit one JSON document")

	addFlagGroups(command,
		[]string{"filters", "output", "harnesses", "origin", "exit-codes"},
		newSessionFilterFlags(&filterFlags), report)
	return command
}
