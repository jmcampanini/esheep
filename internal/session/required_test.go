package session

import (
	"regexp/syntax"
	"strings"
	"testing"
)

func describeRequired(t *testing.T, pattern string) string {
	t.Helper()
	tree, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		t.Fatalf("Parse(%q): %v", pattern, err)
	}
	required := requiredBy(tree.Simplify(), spelledPlainly)
	var literals []string
	for _, l := range required.literals {
		var b strings.Builder
		for _, c := range l {
			switch {
			case len(c) == 1:
				b.WriteString(c[0])
			case strings.EqualFold(c[0], c[len(c)-1]):
				b.WriteString("~" + strings.ToLower(c[0]))
			default:
				b.WriteString("[" + strings.Join(c, "") + "]")
			}
		}
		literals = append(literals, b.String())
	}
	description := strings.Join(literals, " or ")
	if required.leading {
		return "leading " + description
	}
	return description
}

// A tilde marks a character that also matches its other cases.
func TestPatternsRequireLiterals(t *testing.T) {
	for _, test := range []struct {
		pattern string
		want    string
	}{
		{`Permission denied`, "leading Permission denied"},
		{`(?i)go build`, "leading ~g~o ~b~u~i~l~d"},
		{`(?i)in.*zebra`, "~z~e~b~r~a"},
		{`(?i)error.*timeout`, "~t~i~m~e~o~u~t"},
		{`(?i)timeout.*error`, "leading ~t~i~m~e~o~u~t"},
		{`(?i)[a-z]+ zebra`, " ~z~e~b~r~a"},
		{`(?i)\bzebra\b`, "leading ~z~e~b~r~a"},
		{`(?i)(?m)^zebra$`, "leading ~z~e~b~r~a"},
		{`fo+bar`, "bar"},
		{`(?:zq){2,}x`, "leading zqzq"},
		{`(?:zq){2}x`, "leading zqzqx"},
		{`zebras?`, "leading zebra"},
		{`zebra(s herd)?`, "leading zebra"},
		{`z(?:e)?bra`, "leading zebra or zbra"},
		{`timeout|timed out`, "leading timeout or timed out"},
		{`(?:gray|grey) (?:wolf|fox)`, "leading gray  or grey "},
		{`(?:in|on) (?:it|at)`, "leading in it or in at or on it or on at"},
		{`zebra.*|quagga+x`, "leading zebra or quagga"},
		{`.zebra|quagga`, "zebra or quagga"},
		{`quagga|\bzebra .*x`, "leading quagga or zebra "},
		{`pre(?:zebra.*|quagga.*x)`, "zebra or quagga"},
		{`foo(?-i:Bar)|(?i:q)ux`, "leading fooBar or ~qux"},
		{`(?i)foo(?-i:Bar)`, "leading ~f~o~oBar"},
		{`v[12]\.zip`, "leading v[12].zip"},
		{`v[a-z]zip`, "zip"},
		{`(?i)\x{212a}ey`, "leading ~k~e~y"},
		{`quaggas\x{fffd}zebra`, "leading quaggas"},
		{`.zebra\x{fffd}quaggas`, "quaggas"},
		{strings.Repeat("ab", 16) + "zebra", "leading " + strings.Repeat("ab", 16)},
	} {
		if got := describeRequired(t, test.pattern); got != test.want {
			t.Errorf("%q requires %q, want %q", test.pattern, got, test.want)
		}
	}
}

func TestPatternsWithoutARequiredLiteral(t *testing.T) {
	var words []string
	for letter := 'a'; letter <= 'q'; letter++ {
		words = append(words, string(letter)+"word")
	}
	for _, pattern := range []string{
		``, `.`, `(?s).*`, `[a-z]+`, `^$`, `\b`, `(?:zebra)?`, `(?:zebra)*`, `(?:zebra){0}`, `(?:zebra){0,3}`,
		`zebra|`, `|zebra`, `zebra|.*`, `zebra|[a-z]`, `(?:zebra|)`, `\x{fffd}`, `[\x{fffd}a]`, `[^a]`, `[^\x00-\x{10ffff}]`,
		strings.Join(words, "|"),
	} {
		if got := describeRequired(t, pattern); got != "" {
			t.Errorf("%q requires %q, want nothing", pattern, got)
		}
	}
}
