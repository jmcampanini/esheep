package session

import (
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNeedleRulesOutText(t *testing.T) {
	const miss = "given the kernel output of timestamp 12 "
	for _, test := range []struct {
		pattern string
		hit     string
	}{
		{"(github|git|key) issue", "Key issue"},
		{`\bgithub`, "GitHub"},
		{"(?m)^github|gitlab$", "gitlab"},
		{"timeout|timed out", "Timed Out"},
		{"risk", "RIſ\u212a"},
		{"naïve", "NAÏVE"},
		{"v[12]-[ab]", "V2-B"},
	} {
		needle := newNeedle(regexp.MustCompile("(?i)" + test.pattern))
		if start := needle.start(miss); start != -1 {
			t.Errorf("%q: start on a miss = %d, want -1", test.pattern, start)
		}
		if start := needle.start(miss + test.hit); start != len(miss)-1 {
			t.Errorf("%q: start on a late hit = %d, want %d, one character before it", test.pattern, start, len(miss)-1)
		}
	}
}

func TestNeedleLeavesPatternsToRegexp(t *testing.T) {
	for _, pattern := range []string{"(?-i)git", "123", "^git", `\A(git|key)`, "git|", "git|.*", "a*", strings.Repeat("a", 5000)} {
		if newNeedle(regexp.MustCompile("(?i)"+pattern)) != nil {
			t.Errorf("unexpected needle for %q", pattern)
		}
	}
}

func TestNeedleGivesUpOnLongNearMisses(t *testing.T) {
	needle := newNeedle(regexp.MustCompile("(?i)sss"))
	if start := needle.start(strings.Repeat("ss ", 1000)); start != -1 {
		t.Errorf("start after short near misses = %d, want -1", start)
	}
	needle = newNeedle(regexp.MustCompile("(?i)" + strings.Repeat("s", 20)))
	if start := needle.start(strings.Repeat(strings.Repeat("s", 19)+" ", 1000)); start != 0 {
		t.Errorf("start after long near misses = %d, want 0 to leave the text to the regexp", start)
	}
}

func TestSweepKeepsTheGroundCoveredBeforeNearMisses(t *testing.T) {
	const clean = 10000
	needle := newNeedle(regexp.MustCompile("(?i)" + strings.Repeat("s", 20)))
	text := strings.Repeat(".", clean) + strings.Repeat(strings.Repeat("s", 19)+" ", 1000)
	sweep := needle.sweep([]byte(text))
	if next := sweep.next(0); next < clean-maxLiteralBytes || next == len(text) {
		t.Errorf("next before near misses at %d = %d, want a place near them", clean, next)
	}
}

func TestNeedleAgreesWithRegexp(t *testing.T) {
	patterns := []string{
		"git|github", "github|git", "(?:git|github)$", "(git|pull) request", "push|pull|fetch",
		`foo\|bar|git`, `\Qfoo|bar\E`, "foo[|]bar", "foo(?-i:Bar)|(?-i:Git)", "(?-i)git",
		"(?m)^git", "(?m)git$", `\Agit`, `\bgit`, `\Bgit`, `git\b`, `git\B`, `foo|\bgit`, `foo|^git`, `(?m)foo|^git`, `git\z`,
		"git|", "git|a*", "git|.it", "git|[fb]oo", ".*", ".", "^$", "timeout: [0-9]+", "github|key",
		"key", "Key", "sky", "ask", "ks", "ss", "ſs", "ß", "πA", "�x", "xx�", "x�git", "[^a]git",
		"ab|cd|ef|gh|ij|kl|mn|op", "ab|cd|ef|gh|ij|kl|mn|op|qr", "ab|cd|ef|gh|ij|kl|mn|op|qr|st|uv|wx|yz|za|zb|zc|zd",
		strings.Repeat("a", 260),
		"g.*request", ".git", "(?s).git", "(?s:.)git", "[a-z]+ request", "labels?x|gi(t|ft)", "(?:gi){2}t", "(?:gi){2,}t", "(?:gi)+t", "(?:git){0}hub", "(git)?hub",
		"é", "[ék]x", "σ", "\u2126m", "ⱥ", `\x{212a}ey`, "[sk]y", "k+y", "(k|s)+y", "g(i|)t", `\d+ timeout|git`, `[^\x00-\x{10ffff}]|git`,
		"pre(zebra.*|quagga.*x)", "[éĩ]z", "git[\u2500\u5500]",
	}
	texts := []string{
		"", "g", "Git", "xxgithub", "GITHUB | Git", "git request", "PuLL request", "push git",
		"Foo|bAr", "fooBar", "foobar", "git ... github", "xgit", "git\n", "gitty", "\ngit", "git\nx", "gi", "gigit", "giGIgit gift",
		"Key", "kEy", "ſKy", "aſK", "Kſ", "ſſ", "ß", "ẞ", "πa", "xx\xff", "\xffX", "\ufffdx", "x\xffgit", "É", "Kx", "Σς", "ωM", "Ωm", "Ⱥ", "LABELSx", "labelx", "prezebra", "PREquagga x", "éZ", "ĩz", "Git\u2500", "git\u5500",
		"\xc5\xff\xe2\x84git", "\xe2\x84", "op", "qr", "zd", "timeout: no timeout: 32", "1 timeout", strings.Repeat("a", 260),
	}
	for _, flags := range []string{"(?i)", ""} {
		for _, pattern := range patterns {
			expression := regexp.MustCompile(flags + pattern)
			needle := newNeedle(expression)
			for _, before := range []string{"", "filler ", "prefix\xff🦊x", strings.Repeat("gi", 128), strings.Repeat("filler gi ", 20)} {
				for _, middle := range texts {
					for _, after := range []string{"", " and more"} {
						checkNeedle(t, needle, expression, before+middle+after)
					}
				}
			}
		}
	}
}

func checkNeedle(t *testing.T, needle *needle, pattern *regexp.Regexp, text string) {
	t.Helper()
	want := pattern.FindStringIndex(text)
	for kind, got := range map[string][]int{"string": needle.findStringIndex(pattern, text), "bytes": needle.findIndex(pattern, []byte(text))} {
		if (got == nil) != (want == nil) || !slices.Equal(got, want) {
			t.Fatalf("pattern %q on %s %q: got %v, want %v", pattern, kind, text, got, want)
		}
	}
}

func TestNeedleFindsALiteralAtEveryOffset(t *testing.T) {
	pattern := regexp.MustCompile("(?i)retry|naïve|disk")
	needle := newNeedle(pattern)
	for before := range 40 {
		for after := range 20 {
			for _, middle := range []string{"RETRY", "naÏve", "diſ\u212a", "retr", "etry"} {
				checkNeedle(t, needle, pattern, strings.Repeat("r", before)+middle+strings.Repeat("n", after))
			}
		}
	}
}

func TestNeedleFindsTheFirstOfSeveralLiteralsAcrossWindows(t *testing.T) {
	const long = "abcdezqxxxxxxxxxxxxxxxxxxxxxxxxx"
	for _, source := range []string{long + "|zq", "zq|" + long} {
		pattern := regexp.MustCompile("(?i)" + source)
		needle := newNeedle(pattern)
		for before := searchWindow - 40; before < searchWindow+140; before++ {
			text := strings.Repeat(".", before) + long + " zq"
			if got, want := needle.findStringIndex(pattern, text), []int{before, before + len(long)}; !slices.Equal(got, want) {
				t.Fatalf("%q after %d bytes: got %v, want %v", source, before, got, want)
			}
		}
	}
}

func TestAnchorNextReturnsExactlyItsPlaces(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	const alphabet = "abcABCqQ\x01\x02\x42\x80\xc2\xff"
	for range 2000 {
		text := make([]byte, random.IntN(80))
		for i := range text {
			text[i] = alphabet[random.IntN(len(alphabet))]
		}
		a := anchor{near: byteSet{mask: 0x20, value: 'b'}, far: byteSet{value: alphabet[random.IntN(len(alphabet))]}, gap: random.IntN(12)}
		var got, want []int
		for at := a.next(text, 0); at >= 0; at = a.next(text, at+1) {
			got = append(got, at)
		}
		for at := range len(text) - a.gap {
			if (text[at] == 'b' || text[at] == 'B') && text[at+a.gap] == a.far.value {
				want = append(want, at)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("places in %q with gap %d and far %q = %v, want %v", text, a.gap, a.far.value, got, want)
		}
	}
}

func FuzzNeedleAgreesWithRegexp(f *testing.F) {
	for _, seed := range [][2]string{
		{"(?i)ta?sk|kill", "TaſK \u212aill"},
		{`(?i)\b(?-i:Go)+ (build|test)`, "go Go Test"},
		{`(?m)^(é|e{2,3})x$`, "\xffÉ\nex\nEEX"},
		{`a\x{fffd}bc`, "a\xffbc"},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, source, text string) {
		pattern, err := regexp.Compile(source)
		if err != nil {
			t.Skip()
		}
		checkNeedle(t, newNeedle(pattern), pattern, text)
	})
}

func TestRawSearchFindsTheLinesTheRegexpMatches(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	pieces := []string{
		"retry", "RETRY", "Refused", "di\u017f\u212a", "disk", "na\u00cfve", "retr", "efused", strings.Repeat("s", 19), strings.Repeat("S", 20),
		"\r", " ", "\xff", "\xc3", "filler text ", strings.Repeat("filler ", 30), strings.Repeat("x", 9000),
	}
	var lines []string
	for size := 0; size < 3*readBlockSize; {
		var line strings.Builder
		for range random.IntN(6) {
			line.WriteString(pieces[random.IntN(len(pieces))])
		}
		lines = append(lines, line.String())
		size += line.Len() + 1
	}
	lines = append(lines, strings.Repeat("y", 2*readBlockSize)+"retry", "", "last refused")
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "raw.jsonl"), time.Now(), []byte(strings.Join(lines, "\n")))

	for _, source := range []string{
		"retry", "absent", "absent|retry", "refused|absent|naïve", `\bdisk\b`, "[a-z]+ retry", "x*retry$", "^retry", "^$", "[0-9]", ".",
		strings.Repeat("s", 20), strings.Repeat("s", 20) + "|absent|refused", "[\\n ]retry", `retry\r`, `\r|absent`, `\n|absent`, "[a-z]{3} retry",
	} {
		t.Run(source, func(t *testing.T) {
			pattern := regexp.MustCompile("(?i)" + source)
			var want []int
			for i, line := range lines {
				if pattern.MatchString(strings.TrimRight(line, "\r")) {
					want = append(want, i+1)
				}
			}

			report := Search(t.Context(), Roots{Pi: root}, Filter{}, SearchQuery{Pattern: pattern, Raw: true})

			var got []int
			for _, session := range report.Sessions {
				for _, hit := range session.Hits {
					got = append(got, hit.Line)
				}
			}
			if !report.Complete || !slices.Equal(got, want) {
				t.Errorf("complete %v with %d hits %.40v, want %d hits %.40v", report.Complete, len(got), got, len(want), want)
			}
		})
	}
}

func TestRawSearchReadsEveryKindOfLine(t *testing.T) {
	filler := strings.Repeat("filler text ", 12000)
	lines := []string{
		`{"type":"session_meta","timestamp":"2026-10-03T12:00:00Z","payload":{"id":"raw","cwd":"/work"}}`,
		`{"text":"Retry the disk"}`,
		"",
		filler + "retry late",
		filler + "retr",
		"invalid \xff\xff RETRY",
		"retries, retryable, dis",
		"a di\u017f\u212a",
		"last retry",
	}
	want := []Hit{
		{Excerpt: `{"text":"Retry the disk"}`, Line: 2},
		{Excerpt: "…ext filler text filler text filler text retry late", Line: 4},
		{Excerpt: "invalid \xff\xff RETRY", Line: 6},
		{Excerpt: "a di\u017f\u212a", Line: 8},
		{Excerpt: "last retry", Line: 9},
	}
	for i := range want {
		want[i].Kind, want[i].Role, want[i].Origin.Kind = KindRaw, RoleRaw, EventOriginUnknown
		want[i].Text, want[i].position = lines[want[i].Line-1], want[i].Line
	}
	for name, content := range map[string][]byte{
		"raw.jsonl":     []byte(strings.Join(lines, "\r\n")),
		"raw.jsonl.zst": compressTranscript(t, strings.Join(lines, "\r\n")),
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, name), time.Now(), content)
			query := toolQuery(t, RequestQuery{Pattern: `\bretry\b|disk`, Raw: true})
			captured := query
			captured.CaptureText = &TextCapture{}

			search := Search(t.Context(), Roots{CodexSessions: root}, Filter{}, captured)
			page := searchPageText(Roots{CodexSessions: root}, query, Page{}, 0)

			for source, report := range map[string]SearchReport{"search": search, "page": page} {
				if !report.Complete || len(report.Diagnostics) != 0 || len(report.Sessions) != 1 {
					t.Fatalf("%s = %d sessions, complete %v, diagnostics %+v; want one session", source, len(report.Sessions), report.Complete, report.Diagnostics)
				}
				for i, hit := range report.Sessions[0].Hits {
					if i >= len(want) || !reflect.DeepEqual(hit, want[i]) {
						t.Errorf("%s hit %d = line %d, %q with %d bytes of text; want %d hits as listed", source, i, hit.Line, hit.Excerpt, len(hit.Text), len(want))
					}
				}
				if len(report.Sessions[0].Hits) != len(want) {
					t.Errorf("%s found %d hits, want %d", source, len(report.Sessions[0].Hits), len(want))
				}
			}
		})
	}
}
