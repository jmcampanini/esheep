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
chosen transcript lines of it. Find IDs with 'sessions list' and lines with
'sessions search'. Thinking and some other records are not decoded and never
returned; the transcript itself, which esheep only reads and never changes,
is at the path the report prints.`,
		Example: `  esheep sessions read --id SESSION_ID
  esheep sessions read --id SESSION_ID --line 480-
  esheep sessions read --id SESSION_ID --line 120 --context 3
  esheep sessions read --id SESSION_ID --line 120,480-495 --json
  esheep sessions read --id SESSION_ID --role user,assistant --json
  esheep sessions read --id SESSION_ID --all --max-event-bytes 500
  esheep sessions read --id SHARED_ID --path /path/from/sessions/list.jsonl
  Resume a read that reported next_line:
  esheep sessions read --id SESSION_ID --line <next_line>-`,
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

	selection := newFlagGroup("Selection")
	selection.StringVar(&id, "id", "", "the exact session ID to read (required)")
	selection.StringVar(&path, "path", "", "the exact transcript path, when several share the ID")
	selection.StringSliceVar(&lines, "line", nil, "lines 12, 12-20, or 12- onward; repeat or use commas")
	selection.IntVar(&contextEvents, "context", 0, "add this many events around each --line value")
	selection.StringSliceVar(&roles, "role", nil, "user, assistant, or tool; repeat or use commas (default all)")
	selection.BoolVar(&subagents, "subagents", false, "add Cowork child activity recorded in the session")
	selection.BoolVar(&scriptCalls, "script-calls", false, "add commands and MCP calls scripts ran without failing")

	output := newFlagGroup("Size caps and output")
	output.IntVar(&maxBytes, "max-bytes", session.DefaultReadBytes, "cap the returned events in bytes")
	output.IntVar(&maxEventBytes, "max-event-bytes", 0, "cut each event's text to this size (default no cut)")
	output.BoolVar(&all, "all", false, "every selected event, without the --max-bytes cap")
	output.BoolVar(&jsonOutput, "json", false, "emit one JSON document")

	addFlagGroups(command,
		[]string{"read", "search", "output", "harnesses", "origin", "exit-codes"},
		selection, output)
	return command
}
