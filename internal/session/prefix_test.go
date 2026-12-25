package session

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestPrefixFilterSkipsImpossibleStarts(t *testing.T) {
	filter := newPrefixFilter(regexp.MustCompile("(?i)(github|git|key) issue"))
	if filter == nil {
		t.Fatal("expected a filter for literal alternatives")
	}
	const miss = "given the kernel output "
	if start := filter.start(miss); start != -1 {
		t.Errorf("start on miss = %d, want -1", start)
	}
	if start := filter.start(miss + "Key issue"); start != len(miss) {
		t.Errorf("start on late hit = %d, want %d", start, len(miss))
	}
}

func TestPrefixFilterLeavesUnsupportedPatternsToRegexp(t *testing.T) {
	for _, pattern := range []string{
		"(?-i)git", "123", "^git", `\bgit`, "foo|^bar", "git|", "git|.it", "a*", "πA",
		"ab|cd|ef|gh|ij|kl|mn|op|qr", strings.Repeat("a", 253),
	} {
		if newPrefixFilter(regexp.MustCompile("(?i)"+pattern)) != nil {
			t.Errorf("unexpected prefix filter for %q", pattern)
		}
	}
}

func TestPrefixFilterAgreesWithRegexp(t *testing.T) {
	patterns := []string{
		"git|github", "github|git", "(?:git|github)$", "(git|pull) request", "push|pull|fetch",
		`foo\|bar|git`, `\Qfoo|bar\E`, "foo[|]bar", "foo(?-i:Bar)|(?-i:Git)", "(?-i)git",
		"(?m)^git", `\Agit`, `\bgit`, `\Bgit`, `git\b`, `git\B`, `foo|\bgit`,
		"git|", "git|a*", "git|.it", "git|[fb]oo", ".*", ".", "^$", "timeout: [0-9]+", "github|key",
		"key", "Key", "sky", "ask", "ks", "ss", "ſs", "ß", "πA", "�x", "xx�",
		"ab|cd|ef|gh|ij|kl|mn|op", "ab|cd|ef|gh|ij|kl|mn|op|qr", strings.Repeat("a", 260),
	}
	texts := []string{
		"", "Git", "xxgithub", "GITHUB | Git", "git request", "PuLL request", "push git",
		"Foo|bAr", "fooBar", "foobar", "git ... github", "xgit", "git\n", "gitty", "\ngit",
		"Key", "kEy", "ſKy", "aſK", "Kſ", "ſſ", "ß", "πa", "xx\xff", "\xffX",
		"\xc5\xff\xe2\x84git", "op", "qr", "timeout: no timeout: 32", strings.Repeat("a", 260),
	}
	for _, pattern := range patterns {
		expression := regexp.MustCompile("(?i)" + pattern)
		filter := newPrefixFilter(expression)
		for _, prefix := range []string{"", "filler ", "prefix\xff🦊x", strings.Repeat("gi", 128)} {
			for _, suffix := range texts {
				text := prefix + suffix
				want := expression.FindStringIndex(text)
				got := filter.findIndex(expression, text)
				if (got == nil) != (want == nil) || !slices.Equal(got, want) {
					t.Fatalf("pattern %q on %q: got %v, want %v", pattern, text, got, want)
				}
			}
		}
	}
}
