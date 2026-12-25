package session

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResolveSearchResolvesFilterAndQuery(t *testing.T) {
	since := time.Date(2026, 9, 6, 21, 47, 6, 0, time.FixedZone("EDT", -4*3600))
	requestFilter := RequestFilter{
		ArchiveState: "archived",
		Harnesses:    []string{"claude", "pi"},
		IDs:          []string{`a"b,c`, "second"},
		Project:      "esheep",
		Since:        &since,
		Subagents:    true,
	}
	requestQuery := RequestQuery{Pattern: `time(out)?\b`, Roles: []string{"tool"}, Tool: "Bash"}

	filter, query, err := ResolveSearch(requestFilter, requestQuery)

	if err != nil {
		t.Fatalf("ResolveSearch() error = %v", err)
	}
	if filter.ArchiveState != ArchiveArchived || !filter.IncludeSubagents || filter.Project != "esheep" {
		t.Errorf("filter = %+v", filter)
	}
	if len(filter.Harnesses) != 2 || filter.Harnesses[0] != HarnessClaude || filter.Harnesses[1] != HarnessPi {
		t.Errorf("harnesses = %v", filter.Harnesses)
	}
	if len(filter.IDs) != 2 || filter.IDs[0] != `a"b,c` {
		t.Errorf("IDs = %q", filter.IDs)
	}
	if !filter.Since.Equal(since) || !filter.Until.IsZero() {
		t.Errorf("since = %v, until = %v", filter.Since, filter.Until)
	}
	if query.Pattern == nil || !query.Pattern.MatchString("TIMEOUT reached") || !slices.Equal(query.Roles, []Role{RoleTool}) || query.Tool != "Bash" {
		t.Errorf("query = %+v", query)
	}
}

func TestRequestFilterPreservesPeriodInstants(t *testing.T) {
	since := time.Date(2026, 11, 1, 0, 0, 0, 0, time.FixedZone("EDT", -4*3600))
	until := time.Date(2026, 11, 2, 0, 0, 0, 0, time.FixedZone("EST", -5*3600))
	requestFilter := RequestFilter{ArchiveState: "all", Since: &since, Until: &until}

	filter, err := requestFilter.Resolve()

	if err != nil || !filter.Since.Equal(since) || !filter.Until.Equal(until) {
		t.Fatalf("resolved filter = %+v, error = %v; want original instants", filter, err)
	}
}

func TestRequestResolveRejectsInvalidRequests(t *testing.T) {
	since := time.Date(2026, 9, 14, 0, 0, 0, 0, time.UTC)
	earlier := since.Add(-time.Hour)
	tests := []struct {
		name   string
		filter RequestFilter
		list   bool
		query  RequestQuery
		want   string
	}{
		{name: "equal bounds", filter: RequestFilter{ArchiveState: "all", Since: &since, Until: &since}, list: true, want: "--since 2026-09-14T00:00:00Z must be before --until 2026-09-14T00:00:00Z"},
		{name: "reversed bounds", filter: RequestFilter{ArchiveState: "all", Since: &since, Until: &earlier}, want: "--since 2026-09-14T00:00:00Z must be before --until 2026-09-13T23:00:00Z"},
		{name: "raw with until", filter: RequestFilter{ArchiveState: "all", Until: &since}, query: RequestQuery{Pattern: "x", Raw: true}, want: "--raw cannot combine with --since or --until"},
		{name: "unknown archive state", filter: RequestFilter{ArchiveState: "old"}, list: true, want: "unknown archive state"},
		{name: "unknown harness", filter: RequestFilter{ArchiveState: "all", Harnesses: []string{"emacs"}}, list: true, want: "unknown harness"},
		{name: "empty ID", filter: RequestFilter{ArchiveState: "all", IDs: []string{"one", ""}}, list: true, want: "--id must not contain empty IDs"},
		{name: "empty excluded ID", filter: RequestFilter{ArchiveState: "all", ExcludeIDs: []string{"one", ""}}, list: true, want: "--exclude-id must not contain empty IDs"},
		{name: "search without criteria", filter: RequestFilter{ArchiveState: "all"}, want: "search requires a pattern, --tool, --arg, --errors, --sandbox, or --escalation-requested"},
		{name: "unknown role", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Pattern: "x", Roles: []string{"system"}}, want: "unknown role"},
		{name: "bad pattern", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Pattern: "(unclosed"}, want: "invalid pattern"},
		{name: "raw with structural filter", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Pattern: "x", Raw: true, Tool: "Bash"}, want: "--raw cannot combine"},
		{name: "raw with script calls", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Pattern: "x", Raw: true, ScriptCalls: true}, want: "--raw cannot combine with --role, --tool, --arg, --errors, --sandbox, --escalation-requested, or --script-calls"},
		{name: "raw without pattern", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Raw: true, Errors: true}, want: "--raw cannot combine"},
		{name: "non-tool role with tool filter", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Pattern: "x", Roles: []string{"user"}, Tool: "Bash"}, want: "whose role is tool; drop --role user or pass only --role tool"},
		{name: "one non-tool role among several", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Errors: true, Roles: []string{"tool", "assistant", "user"}}, want: "drop --role assistant,user or pass only --role tool"},
		{name: "raw with a role", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Pattern: "x", Raw: true, Roles: []string{"user"}}, want: "--raw cannot combine with --role"},
		{name: "argument without a value", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"skill"}}, want: `--arg "skill": no =VALUE after the path`},
		{name: "argument without a path", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"=x"}}, want: `--arg "=x": empty key`},
		{name: "empty argument", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{""}}, want: `--arg "": empty key`},
		{name: "empty key between dots", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a..b=x"}}, want: "empty key"},
		{name: "empty key before an index", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a.[0]=x"}}, want: "empty key"},
		{name: "unterminated quoted key", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{`"a.b=x`}}, want: "unterminated quoted key"},
		{name: "unsupported escape in a quoted key", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{`"a\n"=x`}}, want: "unsupported escape"},
		{name: "quote inside a bare key", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{`a"b"=x`}}, want: "unexpected"},
		{name: "key joined to an index", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a[0]b=x"}}, want: "unexpected"},
		{name: "named array index", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a[first]=x"}}, want: "bad array index"},
		{name: "negative array index", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a[-1]=x"}}, want: "bad array index"},
		{name: "unclosed array index", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a[0=x"}}, want: "bad array index"},
		{name: "one malformed argument of two", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a=x", "b"}}, want: `--arg "b": `},
		{name: "raw with argument", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a=x"}, Pattern: "x", Raw: true}, want: "--raw cannot combine with --role, --tool, --arg,"},
		{name: "errors with argument", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a=x"}, Errors: true}, want: "--arg selects tool calls and --errors selects tool results"},
		{name: "non-tool role with argument", filter: RequestFilter{ArchiveState: "all"}, query: RequestQuery{Args: []string{"a=x"}, Roles: []string{"user"}}, want: "--tool, --arg, --errors, --sandbox, and --escalation-requested select tool calls and results, whose role is tool; drop --role user"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var err error
			if test.list {
				_, err = test.filter.Resolve()
			} else {
				_, _, err = ResolveSearch(test.filter, test.query)
			}

			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("resolve error = %v, want containing %q", err, test.want)
			}
		})
	}
}

func TestRequestReadResolve(t *testing.T) {
	maxBytes := 900
	base := RequestRead{ID: "abc", Lines: []string{"4", "9-12"}}

	query, err := RequestRead{Context: 2, ID: "abc", Lines: base.Lines, MaxBytes: &maxBytes, ScriptCalls: true, Subagents: true}.Resolve()

	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if query.Context != 2 || !query.IncludeSubagents || !query.ScriptCalls || query.ID != "abc" || query.MaxBytes != 900 || len(query.Lines) != 2 || query.Lines[0] != (LineRange{4, 4}) || query.Lines[1] != (LineRange{9, 12}) {
		t.Errorf("query = %+v", query)
	}
	if capped, err := base.Resolve(); err != nil || capped.MaxBytes != DefaultReadBytes {
		t.Errorf("default cap = %d, error %v; want %d", capped.MaxBytes, err, DefaultReadBytes)
	}
	if uncapped, err := (RequestRead{All: true, ID: "abc", Lines: base.Lines}).Resolve(); err != nil || uncapped.MaxBytes != 0 || uncapped.MaxEventBytes != 0 {
		t.Errorf("--all caps = %d and %d, error %v; want none", uncapped.MaxBytes, uncapped.MaxEventBytes, err)
	}
	if cut, err := (RequestRead{All: true, ID: "abc", MaxEventBytes: &maxBytes}).Resolve(); err != nil || cut.MaxBytes != 0 || cut.MaxEventBytes != 900 {
		t.Errorf("--all --max-event-bytes caps = %d and %d, error %v; want only the event cap", cut.MaxBytes, cut.MaxEventBytes, err)
	}
	if roles, err := (RequestRead{ID: "abc", Roles: []string{"tool", "user", "tool"}}).Resolve(); err != nil || !slices.Equal(roles.Roles, []Role{RoleTool, RoleUser}) {
		t.Errorf("roles = %v, error %v; want tool and user once each", roles.Roles, err)
	}

	if pathed, err := (RequestRead{ID: "abc", Path: &base.ID}).Resolve(); err != nil || pathed.Path != "abc" {
		t.Errorf("path = %q, error %v; want it kept as given", pathed.Path, err)
	}

	empty, zero := "", 0
	for _, test := range []struct {
		name    string
		request RequestRead
		want    string
	}{
		{name: "no ID", request: RequestRead{Lines: []string{"4"}}, want: "read requires --id"},
		{name: "path without ID", request: RequestRead{Path: &base.ID}, want: "read requires --id"},
		{name: "empty path", request: RequestRead{ID: "abc", Path: &empty}, want: "--path must not be empty"},
		{name: "context without lines", request: RequestRead{Context: 1, ID: "abc"}, want: "--context adds events around the --line events, so it requires --line"},
		{name: "unknown role", request: RequestRead{ID: "abc", Roles: []string{"user", "system"}}, want: `unknown role "system" (expected user, assistant, or tool)`},
		{name: "zero event cap", request: RequestRead{ID: "abc", MaxEventBytes: &zero}, want: "--max-event-bytes must be at least 1"},
		{name: "negative context", request: RequestRead{Context: -1, ID: "abc", Lines: []string{"4"}}, want: "--context must not be negative"},
		{name: "all with a cap", request: RequestRead{All: true, ID: "abc", Lines: []string{"4"}, MaxBytes: &maxBytes}, want: "--all removes the size cap, so it cannot combine with --max-bytes"},
		{name: "zero cap", request: RequestRead{ID: "abc", Lines: []string{"4"}, MaxBytes: &zero}, want: "--max-bytes must be at least 1"},
		{name: "descending range", request: RequestRead{ID: "abc", Lines: []string{"9-4"}}, want: `--line: session: line "9-4"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := test.request.Resolve()

			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Resolve() error = %v, want containing %q", err, test.want)
			}
		})
	}
}
