package session

import (
	"math/bits"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"
)

// In each table, bit n admits literals[n] at that byte position. Intersecting
// the two masks may admit extra candidates, including mixed fold spellings.
type prefixFilter struct {
	first    [256]uint8
	second   [256]uint8
	literals []string
}

func newPrefixFilter(pattern *regexp.Regexp) *prefixFilter {
	const maxPatternBytes = 256
	if prefix, _ := pattern.LiteralPrefix(); prefix != "" || len(pattern.String()) > maxPatternBytes {
		return nil
	}
	tree, err := syntax.Parse(pattern.String(), syntax.Perl)
	if err != nil {
		return nil
	}
	filter := &prefixFilter{}
	if !filter.add(tree) {
		return nil
	}
	return filter
}

// Every branch must consume a literal before any assertion can observe
// the left context. This makes it safe to restart Go at a candidate.
func (f *prefixFilter) add(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpCapture, syntax.OpConcat:
		return f.add(re.Sub[0])
	case syntax.OpAlternate:
		for _, sub := range re.Sub {
			if !f.add(sub) {
				return false
			}
		}
		return true
	case syntax.OpLiteral:
		return f.addLiteral(re.Rune, re.Flags&syntax.FoldCase != 0)
	}
	return false
}

func (f *prefixFilter) addLiteral(runes []rune, fold bool) bool {
	const maxPrefixRunes = 16
	if len(f.literals) == 8 || len(runes) < 2 {
		return false
	}
	runes = runes[:min(maxPrefixRunes, len(runes))]
	for _, r := range runes {
		if r >= utf8.RuneSelf {
			return false
		}
	}
	bit := uint8(1) << len(f.literals)
	f.literals = append(f.literals, string(runes))
	first, second := foldVariants(runes[0], fold), foldVariants(runes[1], fold)
	for _, a := range first {
		for _, b := range second {
			s := string([]rune{a, b})
			f.first[s[0]] |= bit
			f.second[s[1]] |= bit
		}
	}
	return true
}

func foldVariants(r rune, fold bool) []rune {
	rs := []rune{r}
	if fold {
		for c := unicode.SimpleFold(r); c != r; c = unicode.SimpleFold(c) {
			rs = append(rs, c)
		}
	}
	return rs
}

func (f *prefixFilter) start(text string) int {
	failed := 0
	for i := range len(text) - 1 {
		candidates := f.first[text[i]] & f.second[text[i+1]]
		for ; candidates != 0; candidates &= candidates - 1 {
			// Give dense runs of false candidates back to Go.
			prefix := f.literals[bits.TrailingZeros8(candidates)]
			if failed >= 8+i/8 || hasFoldedPrefix(text[i:], prefix) {
				return i
			}
			failed++
		}
	}
	return -1
}

func hasFoldedPrefix(text, prefix string) bool {
	if len(text) < len(prefix) {
		return false
	}
	// Even an ASCII prefix can consume more bytes when folded, as in Key.
	end := 0
	for range len(prefix) {
		_, width := utf8.DecodeRuneInString(text[end:])
		end += width
	}
	return strings.EqualFold(text[:end], prefix)
}

func (f *prefixFilter) findIndex(pattern *regexp.Regexp, text string) []int {
	if f == nil || len(text) < 8 {
		return pattern.FindStringIndex(text)
	}
	start := f.start(text)
	if start < 0 {
		return nil
	}
	loc := pattern.FindStringIndex(text[start:])
	if loc != nil {
		loc[0] += start
		loc[1] += start
	}
	return loc
}
