package cli

import (
	"encoding/csv"
	"fmt"
	"strings"
	"time"

	"github.com/jmcampanini/esheep/internal/config"
	"github.com/jmcampanini/esheep/internal/session"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func newSessionsCommand(load configLoader, operations commandOperations) *cobra.Command {
	command := &cobra.Command{
		Use:   "sessions",
		Short: "Find and read historical harness sessions",
		Long: `Find and read historical session transcripts recorded by Claude Code, Pi,
Codex, local ChatGPT Work tasks, and local Claude Cowork conversations,
reading the harness-owned files in place. 'list' inventories sessions,
'search' locates matching events, and 'read' reads a session's events in full.

Transcripts are read-only inputs: esheep never creates, updates, or deletes
anything under a session root and keeps no copies or indexes. Every result
points at the canonical transcript file so the original can be read directly.

A bare 'esheep sessions' prints this help on stdout. Every command in
this group writes its report to stdout and diagnostics to stderr, offers
the report as one JSON document, and never prompts. A flag listed without a
value also takes =true or =false, as in --subagents=false.

Each command's --help lists its flags. The help topics hold the reference:

  esheep help search      What 'sessions search' matches and how it pages.
  esheep help filters     The session and period filters of list and search.
  esheep help output      Text and JSON reports, streams, and color.
  esheep help read        What 'sessions read' returns, its caps, and resuming.
  esheep help harnesses   What is read for each harness: storage locations,
                          the files that qualify, projects, titles, archive
                          state, subagent markers, and the diagnostics a scan
                          reports.
  esheep help origin      Session and event origins and the conventions that
                          recognize delegated sessions.
  esheep help exit-codes  Exit statuses and the failure format.`,
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return command.Help()
		},
	}
	command.AddCommand(
		newSessionsListCommand(load, operations),
		newSessionsReadCommand(load, operations),
		newSessionsSearchCommand(load, operations),
	)
	return command
}

// sessionFilterFlags carries the raw flag values shared by list and search.
type sessionFilterFlags struct {
	archiveState string
	excludeIDs   []string
	harnesses    []string
	ids          []string
	project      string
	since        string
	subagents    bool
	until        string
}

func newSessionFilterFlags(flags *sessionFilterFlags) *pflag.FlagSet {
	group := newFlagGroup("Session filters")
	group.StringArrayVar(&flags.ids, "id", nil, "only these exact session IDs; repeat or use commas")
	group.StringArrayVar(&flags.excludeIDs, "exclude-id", nil, "never these exact session IDs, even with --id")
	group.StringSliceVar(&flags.harnesses, "harness", nil, "chatgpt-work, claude, claude-cowork, codex, pi")
	group.StringVar(&flags.project, "project", "", "sessions with this text in any project path")
	group.StringVar(&flags.archiveState, "archive-state", config.DefaultArchiveState, "all, active, or archived")
	group.StringVar(&flags.since, "since", "", "7d, 36h, 2026-01-02, or 2026-01-02T15:04:05Z onward")
	group.StringVar(&flags.until, "until", "", "before a --since form; a date ends with that day")
	group.BoolVar(&flags.subagents, "subagents", false, "add subagent sessions, left out by default")
	return group
}

// requestFilter converts the flag values into the request form, resolving
// relative times against now.
func (f sessionFilterFlags) requestFilter(now time.Time) (session.RequestFilter, error) {
	filter := session.RequestFilter{ArchiveState: f.archiveState, Harnesses: f.harnesses, Project: f.project, Subagents: f.subagents}
	var err error
	if filter.IDs, err = parseIDs("--id", f.ids); err != nil {
		return session.RequestFilter{}, err
	}
	if filter.ExcludeIDs, err = parseIDs("--exclude-id", f.excludeIDs); err != nil {
		return session.RequestFilter{}, err
	}
	if f.since != "" {
		since, err := session.ParseSince(f.since, now)
		if err != nil {
			return session.RequestFilter{}, fmt.Errorf("--since: %w", err)
		}
		filter.Since = &since
	}
	if f.until != "" {
		until, err := session.ParseUntil(f.until, now)
		if err != nil {
			return session.RequestFilter{}, fmt.Errorf("--until: %w", err)
		}
		filter.Until = &until
	}
	return filter, nil
}

// parseIDs splits each value of the named flag as one CSV record of IDs.
func parseIDs(flag string, values []string) ([]string, error) {
	var ids []string
	for _, value := range values {
		if value == "" {
			return nil, fmt.Errorf("%s must not be empty", flag)
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("%s must not contain line breaks", flag)
		}
		record, err := csv.NewReader(strings.NewReader(value)).Read()
		if err != nil {
			return nil, fmt.Errorf("%s: parse comma-separated IDs: %w", flag, err)
		}
		ids = append(ids, record...)
	}
	return ids, nil
}

// requireListValue rejects a list flag that was given without any value,
// which the command would otherwise treat as not given.
func requireListValue(command *cobra.Command, name string, values []string) error {
	if command.Flags().Changed(name) && len(values) == 0 {
		return fmt.Errorf("--%s must not be empty", name)
	}
	return nil
}

func sessionRoots(loaded config.LoadResult) session.Roots {
	return session.Roots{
		Claude:                loaded.ResolvedSessions.Claude,
		ClaudeCowork:          loaded.ResolvedSessions.ClaudeCowork,
		CodexArchivedSessions: loaded.ResolvedSessions.Codex.ArchivedSessions,
		CodexHome:             loaded.ResolvedSessions.Codex.Home,
		CodexSessions:         loaded.ResolvedSessions.Codex.Sessions,
		Pi:                    loaded.ResolvedSessions.Pi,
	}
}
