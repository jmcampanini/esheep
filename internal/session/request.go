package session

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// RequestFilter is the unvalidated form of Filter. It mirrors the command
// flags one-to-one and carries times as resolved instants. A nil Since or
// Until leaves that bound open.
type RequestFilter struct {
	ArchiveState string
	ExcludeIDs   []string
	Harnesses    []string
	IDs          []string
	Project      string
	Since        *time.Time
	Subagents    bool
	Until        *time.Time
}

// RequestQuery is the unvalidated form of SearchQuery. Pattern is the user's
// regular expression source before case folding is applied, and Args holds
// PATH=VALUE filters.
type RequestQuery struct {
	Args                []string
	Errors              bool
	EscalationRequested bool
	Sandbox             string
	Pattern             string
	Raw                 bool
	Roles               []string
	ScriptCalls         bool
	Tool                string
}

// RequestPage is the unvalidated form of Page. A nil field was not given.
type RequestPage struct {
	All      bool
	Cursor   *string
	FromEnd  bool
	FullText bool
	HitLimit *int
	Limit    *int
	MaxBytes *int
}

// RequestRead is the unvalidated form of ReadQuery, mirroring the command
// flags. A nil field was not given; without Lines the request is for the
// whole session.
type RequestRead struct {
	All           bool
	Context       int
	ID            string
	Lines         []string
	MaxBytes      *int
	MaxEventBytes *int
	Path          *string
	Roles         []string
	ScriptCalls   bool
	Subagents     bool
}

// Resolve validates the request and converts it into the query Read accepts,
// applying the default total cap unless All is set.
func (r RequestRead) Resolve() (ReadQuery, error) {
	if r.ID == "" {
		return ReadQuery{}, errors.New("read requires --id")
	}
	if r.Path != nil && *r.Path == "" {
		return ReadQuery{}, errors.New("--path must not be empty")
	}
	if r.Context < 0 {
		return ReadQuery{}, errors.New("--context must not be negative")
	}
	if r.Context > 0 && len(r.Lines) == 0 {
		return ReadQuery{}, errors.New("--context adds events around the --line events, so it requires --line")
	}
	if r.All && r.MaxBytes != nil {
		return ReadQuery{}, errors.New("--all removes the size cap, so it cannot combine with --max-bytes; --line and --role choose the events either way")
	}
	if r.MaxBytes != nil && *r.MaxBytes < 1 {
		return ReadQuery{}, errors.New("--max-bytes must be at least 1")
	}
	if r.MaxEventBytes != nil && *r.MaxEventBytes < 1 {
		return ReadQuery{}, errors.New("--max-event-bytes must be at least 1")
	}
	roles, err := parseRoles(r.Roles)
	if err != nil {
		return ReadQuery{}, err
	}

	query := ReadQuery{Context: r.Context, ID: r.ID, IncludeSubagents: r.Subagents, MaxBytes: DefaultReadBytes, Roles: roles, ScriptCalls: r.ScriptCalls}
	if r.All {
		query.MaxBytes = 0
	}
	if r.MaxBytes != nil {
		query.MaxBytes = *r.MaxBytes
	}
	if r.MaxEventBytes != nil {
		query.MaxEventBytes = *r.MaxEventBytes
	}
	if r.Path != nil {
		query.Path = *r.Path
	}
	for _, value := range r.Lines {
		lines, err := ParseLineRange(value)
		if err != nil {
			return ReadQuery{}, fmt.Errorf("--line: %w", err)
		}
		query.Lines = append(query.Lines, lines)
	}
	return query, nil
}

// Resolve validates the page flags and converts them into the Page
// SearchReport.Paginate accepts, applying the default limits and text cap
// unless All is set.
func (p RequestPage) Resolve() (Page, error) {
	if p.All && (p.Limit != nil || p.HitLimit != nil) {
		return Page{}, errors.New("--all cannot combine with --limit or --hit-limit")
	}
	if p.All && p.FromEnd {
		return Page{}, errors.New("--all returns every hit, so it cannot combine with --from-end")
	}
	if p.MaxBytes != nil && !p.FullText {
		return Page{}, errors.New("--max-bytes caps the text --full-text returns, so it requires --full-text")
	}
	if p.Limit != nil && *p.Limit < 1 {
		return Page{}, errLimitTooLow
	}
	if p.HitLimit != nil && *p.HitLimit < 1 {
		return Page{}, errors.New("--hit-limit must be at least 1")
	}
	if p.MaxBytes != nil && *p.MaxBytes < 1 {
		return Page{}, errors.New("--max-bytes must be at least 1")
	}

	page := Page{FromEnd: p.FromEnd, FullText: p.FullText, HitLimit: DefaultHitLimit, Limit: DefaultLimit}
	if p.All {
		page = Page{FullText: p.FullText}
	} else if p.FullText {
		page.MaxTextBytes = DefaultTextBytes
	}
	if p.MaxBytes != nil {
		page.MaxTextBytes = *p.MaxBytes
	}
	if p.Limit != nil {
		page.Limit = *p.Limit
	}
	if p.HitLimit != nil {
		page.HitLimit = *p.HitLimit
	}
	if p.Cursor != nil {
		cursor, err := ParseCursor(*p.Cursor)
		if err != nil {
			return Page{}, fmt.Errorf("--cursor: %w", err)
		}
		page.After = cursor
	}
	return page, nil
}

// ResolveListLimit validates a list's size flags and converts them into the
// limit ListReport.Limit accepts, where zero keeps every session. A nil limit
// was not given. The default applies only when neither all nor filter's IDs
// say which sessions to keep.
func ResolveListLimit(filter Filter, all bool, limit *int) (int, error) {
	if all && limit != nil {
		return 0, errors.New("--all cannot combine with --limit")
	}
	if limit != nil && *limit < 1 {
		return 0, errLimitTooLow
	}
	if limit != nil {
		return *limit, nil
	}
	if all || len(filter.IDs) != 0 {
		return 0, nil
	}
	return DefaultListLimit, nil
}

var errLimitTooLow = errors.New("--limit must be at least 1")

// ResolveSearch validates a search's filter and query and converts them into
// the filter and query Search accepts. The filter is checked first. Every
// rule the command flags enforce applies here with the flag's own message.
func ResolveSearch(f RequestFilter, q RequestQuery) (Filter, SearchQuery, error) {
	filter, err := f.Resolve()
	if err != nil {
		return Filter{}, SearchQuery{}, err
	}
	query, err := q.resolve()
	if err != nil {
		return Filter{}, SearchQuery{}, err
	}
	if query.Raw && filter.hasPeriod() {
		return Filter{}, SearchQuery{}, errors.New("--raw cannot combine with --since or --until")
	}
	return filter, query, nil
}

// Resolve validates the filter and converts it into the Filter List and
// Search accept. Every rule the command flags enforce applies here with the
// flag's own message.
func (f RequestFilter) Resolve() (Filter, error) {
	archiveState, err := ParseArchiveState(f.ArchiveState)
	if err != nil {
		return Filter{}, err
	}
	if slices.Contains(f.IDs, "") {
		return Filter{}, errors.New("--id must not contain empty IDs")
	}
	if slices.Contains(f.ExcludeIDs, "") {
		return Filter{}, errors.New("--exclude-id must not contain empty IDs")
	}

	filter := Filter{ArchiveState: archiveState, ExcludeIDs: slices.Clone(f.ExcludeIDs), IDs: slices.Clone(f.IDs), IncludeSubagents: f.Subagents, Project: f.Project}
	for _, name := range f.Harnesses {
		harness, err := ParseHarness(name)
		if err != nil {
			return Filter{}, err
		}
		filter.Harnesses = append(filter.Harnesses, harness)
	}
	if f.Since != nil {
		filter.Since = *f.Since
	}
	if f.Until != nil {
		filter.Until = *f.Until
	}
	if !filter.Since.IsZero() && !filter.Until.IsZero() && !filter.Since.Before(filter.Until) {
		return Filter{}, fmt.Errorf("--since %s must be before --until %s", filter.Since.Format(time.RFC3339Nano), filter.Until.Format(time.RFC3339Nano))
	}
	return filter, nil
}

func (q RequestQuery) resolve() (SearchQuery, error) {
	query := SearchQuery{
		ErrorsOnly: q.Errors, Raw: q.Raw, ScriptCalls: q.ScriptCalls, Tool: q.Tool,
		EscalationRequested: q.EscalationRequested, Sandbox: SandboxExecution(q.Sandbox),
	}
	switch query.Sandbox {
	case "", SandboxInside, SandboxOutside, SandboxUnknown:
	default:
		return SearchQuery{}, fmt.Errorf("invalid --sandbox %q (expected inside, outside, or unknown)", q.Sandbox)
	}
	roles, err := parseRoles(q.Roles)
	if err != nil {
		return SearchQuery{}, err
	}
	query.Roles = roles
	if q.Pattern != "" {
		pattern, err := regexp.Compile("(?i)" + q.Pattern)
		if err != nil {
			return SearchQuery{}, fmt.Errorf("invalid pattern: %w", err)
		}
		query.Pattern = pattern
	}
	for _, value := range q.Args {
		arg, err := ParseArgFilter(value)
		if err != nil {
			return SearchQuery{}, fmt.Errorf("--arg %q: %w", value, err)
		}
		query.Args = append(query.Args, arg)
	}

	toolFilter := query.Tool != "" || len(query.Args) != 0 || query.ErrorsOnly || query.Sandbox != "" || query.EscalationRequested
	if query.Pattern == nil && !toolFilter {
		return SearchQuery{}, errors.New("search requires a pattern, --tool, --arg, --errors, --sandbox, or --escalation-requested")
	}
	if query.Raw && (len(query.Roles) != 0 || toolFilter || query.ScriptCalls) {
		return SearchQuery{}, errors.New("--raw cannot combine with --role, --tool, --arg, --errors, --sandbox, --escalation-requested, or --script-calls")
	}
	if query.Raw && query.Pattern == nil {
		return SearchQuery{}, errors.New("--raw requires a pattern")
	}
	otherRoles := slices.DeleteFunc(slices.Clone(roles), func(role Role) bool { return role == RoleTool })
	if toolFilter && len(otherRoles) != 0 {
		return SearchQuery{}, fmt.Errorf("--tool, --arg, --errors, --sandbox, and --escalation-requested select tool calls and results, whose role is tool; drop --role %s or pass only --role tool", joinRoles(otherRoles))
	}
	if len(query.Args) != 0 && query.ErrorsOnly {
		return SearchQuery{}, errors.New("--arg selects tool calls and --errors selects tool results, so they cannot combine")
	}
	return query, nil
}
