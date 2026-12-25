package session

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// searchPageText runs a search, takes one page of it, and reads that page's
// text, as 'sessions search --full-text' does.
func searchPageText(roots Roots, query SearchQuery, page Page, maxBytes int) SearchReport {
	return Search(context.Background(), roots, Filter{}, query).Paginate(page).ReadText(context.Background(), query, maxBytes)
}

func TestReadTextReturnsTheFirstPromptAndTheFinalReplyWhole(t *testing.T) {
	root := t.TempDir()
	prompt := "Review the release plan. " + strings.Repeat("Check every step. ", 20)
	reply := "The plan holds. " + strings.Repeat("Step verified. ", 20)
	writeTranscript(t, filepath.Join(root, "project", "session.jsonl"), time.Now(),
		claudeUserLine(t, prompt),
		`{"type":"assistant","timestamp":"2026-11-20T10:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"Reading the plan."},{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"plan.md"}}]}}`,
		claudeUserLine(t, "anything else?"),
		`{"type":"assistant","timestamp":"2026-11-20T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"`+reply+`"}]}}`)
	roots := Roots{Claude: root}
	everything := regexp.MustCompile(".")

	prompts := searchPageText(roots, SearchQuery{Pattern: everything, Role: RoleUser}, Page{HitLimit: 1}, 0)
	replies := searchPageText(roots, SearchQuery{Pattern: everything, Role: RoleAssistant}, Page{FromEnd: true, HitLimit: 1}, 0)
	calls := searchPageText(roots, SearchQuery{Tool: "Read"}, Page{}, 0)

	for _, test := range []struct {
		name   string
		report SearchReport
		line   int
		text   string
	}{
		{name: "first prompt", report: prompts, line: 1, text: prompt},
		{name: "final reply", report: replies, line: 4, text: reply},
		{name: "second event on a shared line", report: calls, line: 2, text: `{"file_path":"plan.md"}`},
	} {
		if !test.report.Complete || len(test.report.Sessions) != 1 || len(test.report.Sessions[0].Hits) != 1 {
			t.Fatalf("%s: report = %+v, want one session with one hit", test.name, test.report)
		}
		hit := test.report.Sessions[0].Hits[0]
		if hit.Line != test.line || hit.Text != test.text || hit.TextCut || hit.TextBytes != 0 {
			t.Errorf("%s: hit = line %d, text %q, cut %v; want line %d with the whole text %q", test.name, hit.Line, hit.Text, hit.TextCut, test.line, test.text)
		}
	}
}

func TestReadTextCutsAtTheCapOnARuneBoundary(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, filepath.Join(root, "project", "session.jsonl"), time.Now(), claudeUserLine(t, "héllo wörld"))

	report := searchPageText(Roots{Claude: root}, SearchQuery{Pattern: regexp.MustCompile("llo")}, Page{}, 2)

	hit := report.Sessions[0].Hits[0]
	if hit.Text != "h" || !hit.TextCut || hit.TextBytes != 13 {
		t.Errorf("hit = text %q, cut %v, %d bytes; want %q cut from 13 bytes", hit.Text, hit.TextCut, hit.TextBytes, "h")
	}
}

func TestReadTextKeepsRawLinesAcrossBufferRefills(t *testing.T) {
	root := t.TempDir()
	lines := []string{
		`{"type":"progress","note":"compacting"}`,
		"compacting " + strings.Repeat("a", 80*1024),
		"compacting " + strings.Repeat("b", 80*1024),
		"compacting done",
	}
	writeTranscript(t, filepath.Join(root, "project", "session.jsonl"), time.Now(), lines...)

	report := searchPageText(Roots{Claude: root}, SearchQuery{Pattern: regexp.MustCompile("compacting"), Raw: true}, Page{}, 0)

	if !report.Complete || len(report.Sessions) != 1 || len(report.Sessions[0].Hits) != len(lines) {
		t.Fatalf("search returned %d hits, want %d", report.MatchedHits, len(lines))
	}
	for i, hit := range report.Sessions[0].Hits {
		if hit.Line != i+1 || hit.Text != lines[i] {
			t.Errorf("raw hit %d did not retain its undecoded line", i+1)
		}
	}
}

func TestReadTextMatchesEachHitAgainWhereTheSearchFoundIt(t *testing.T) {
	late := strings.Repeat("filler ", 20) + "the needle"
	progress := `{"type":"progress"}`
	for _, test := range []struct {
		name      string
		raw       bool
		pattern   string
		original  string
		rewritten []string
		text      string
	}{
		{name: "hit no longer present", pattern: "needle", original: "the needle", rewritten: []string{progress}},
		{name: "another event in the hit's place", pattern: "needle", original: "the needle", rewritten: []string{progress, claudeUserLine(t, "the needle")}},
		{name: "text that no longer matches", pattern: "a b", original: "a b", rewritten: []string{claudeUserLine(t, "a\tb")}},
		{name: "shorter text than the old match offset", pattern: "needle", original: late, rewritten: []string{claudeUserLine(t, "short")}},
		{name: "raw line that no longer matches", raw: true, pattern: "needle", original: late, rewritten: []string{progress}},
		{name: "text that still matches", pattern: "needle", original: "the needle", rewritten: []string{claudeUserLine(t, "a needle, moved")}, text: "a needle, moved"},
		{name: "different folded spelling", pattern: "(?i)key|lock", original: late + " lock", rewritten: []string{claudeUserLine(t, "a new Key")}, text: "a new Key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "project", "session.jsonl")
			writeTranscript(t, path, time.Now(), claudeUserLine(t, test.original))
			query := SearchQuery{Pattern: regexp.MustCompile(test.pattern), Raw: test.raw}
			page := Search(context.Background(), Roots{Claude: root}, Filter{}, query).Paginate(Page{})
			found := page.Sessions[0].Hits[0].Excerpt
			writeTranscript(t, path, time.Now(), test.rewritten...)

			report := page.ReadText(context.Background(), query, 0)

			hit := report.Sessions[0].Hits[0]
			if test.text != "" {
				if !report.Complete || len(report.Diagnostics) != 0 || hit.Text != test.text || hit.Excerpt != test.text {
					t.Errorf("report complete = %v, diagnostics = %+v, hit = %+v; want the hit as it now reads, %q", report.Complete, report.Diagnostics, hit, test.text)
				}
				return
			}
			if report.Complete || len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != "transcript-read" || report.Diagnostics[0].Path != path {
				t.Errorf("report complete = %v, diagnostics = %+v; want incomplete with one transcript-read for %s", report.Complete, report.Diagnostics, path)
			}
			if hit.Text != "" || hit.Excerpt != found {
				t.Errorf("hit = %+v, want the excerpt the search found, %q, and no text", hit, found)
			}
		})
	}
}

func TestReadTextDiagnosesATranscriptItCannotReadAgain(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "project", "session.jsonl")
	writeTranscript(t, path, time.Now(), claudeUserLine(t, "hello"))
	query := SearchQuery{Pattern: regexp.MustCompile("hello")}
	page := Search(context.Background(), Roots{Claude: root}, Filter{}, query).Paginate(Page{})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	report := page.ReadText(context.Background(), query, 0)

	if report.Complete || len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != "transcript-read" || report.Diagnostics[0].Path != path {
		t.Errorf("report complete = %v, diagnostics = %+v; want incomplete with one transcript-read for %s", report.Complete, report.Diagnostics, path)
	}
	if len(report.Sessions) != 1 || report.Sessions[0].Hits[0].Text != "" || report.Sessions[0].Hits[0].Excerpt != "hello" {
		t.Errorf("sessions = %+v, want the hit kept with its excerpt and no text", report.Sessions)
	}
	if !page.Complete || len(page.Diagnostics) != 0 {
		t.Errorf("ReadText changed its receiver: %+v", page)
	}
}
