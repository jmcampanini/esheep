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
		Long: `Search session transcripts for matching events. The pattern is a
case-insensitive Go regexp, optional with a tool filter, run against decoded
messages, tool arguments, and tool results. Thinking and some other records
are not decoded; --raw searches the original lines. Hits give a line in the
canonical transcript file, which esheep only reads.`,
		Example: `  esheep sessions search '\bgit push' --tool Bash --since 7d
  esheep sessions search --tool Skill --arg skill=pr-loop
  esheep sessions search --errors --since 7d --json
  esheep sessions search . --id SESSION_ID --hit-limit 50
  esheep sessions search timeout --since 7d --cursor CURSOR
  First user event of each session, then the last assistant event:
  esheep sessions search . --role user --hit-limit 1 --full-text
  esheep sessions search . --role assistant --hit-limit 1 --from-end --full-text`,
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

	events := newFlagGroup("Event filters")
	events.StringSliceVar(&roles, "role", nil, "user, assistant, tool (default all); repeat or commas")
	events.StringVar(&tool, "tool", "", "this tool's calls and results")
	events.StringArrayVar(&argFilters, "arg", nil, "calls where `PATH=VALUE` holds; repeat to require all")
	events.BoolVar(&errorsOnly, "errors", false, "only failed tool results")
	events.StringVar(&sandbox, "sandbox", "", "commands run inside, outside, or unknown")
	events.BoolVar(&escalationRequested, "escalation-requested", false, "commands that asked for more access")
	events.BoolVar(&scriptCalls, "script-calls", false, "add commands and MCP calls scripts ran without failing")
	events.BoolVar(&raw, "raw", false, "match undecoded lines")

	paging := newFlagGroup("Paging and output")
	paging.IntVar(&limit, "limit", session.DefaultLimit, "sessions per page")
	paging.IntVar(&hitLimit, "hit-limit", session.DefaultHitLimit, "hits per session")
	paging.BoolVar(&fromEnd, "from-end", false, "keep each session's last hits, not its first")
	paging.StringVar(&cursor, "cursor", "", "the next page after this cursor")
	paging.BoolVar(&all, "all", false, "every session and hit; no default text cap")
	paging.BoolVar(&fullText, "full-text", false, "add each hit's recorded text")
	paging.IntVar(&maxBytes, "max-bytes", session.DefaultTextBytes, "cap each hit's full text in bytes")
	paging.BoolVar(&jsonOutput, "json", false, "emit one JSON document")

	addFlagGroups(command,
		[]string{"search", "filters", "output", "harnesses", "origin", "exit-codes"},
		newSessionFilterFlags(&filterFlags), events, paging)
	return command
}
