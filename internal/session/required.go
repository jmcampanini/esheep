package session

import (
	"regexp/syntax"
	"slices"
	"unicode"
	"unicode/utf8"
)

const (
	maxLiterals   = 16
	maxCharacters = 32
	maxClassRunes = 16
)

// character holds the UTF-8 spellings of the runes that match at one place.
type character []string

type literal []character

// requirement holds literals of which every match contains at least one. In a
// leading requirement only zero-width assertions come before that literal.
type requirement struct {
	cost     float64
	leading  bool
	literals []literal
}

// spelling tells which runes have a fixed spelling in the text to search.
type spelling func(r rune) bool

// spelledPlainly excludes the replacement character because Go reads every
// byte of invalid UTF-8 as one.
func spelledPlainly(r rune) bool {
	return r != utf8.RuneError && utf8.ValidRune(r)
}

// spelledInJSON also excludes the characters that a JSON string must escape.
func spelledInJSON(r rune) bool {
	return spelledPlainly(r) && r >= ' ' && r != '"' && r != '\\'
}

// requiredBy returns the cheapest requirement found, without literals when
// there is none.
func requiredBy(tree *syntax.Regexp, fixed spelling) requirement {
	e := newExtraction(fixed)
	e.visit(tree)
	e.gap()
	return e.best
}

// extraction reads an expression from left to right. run holds every spelling
// of the stretch since the last gap, a place that may hold other text.
type extraction struct {
	best   requirement
	fixed  spelling
	gapped bool
	run    []literal
}

func newExtraction(fixed spelling) *extraction {
	return &extraction{fixed: fixed, run: []literal{nil}}
}

func (e *extraction) visit(re *syntax.Regexp) {
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
	case syntax.OpLiteral:
		for _, r := range re.Rune {
			e.extendRunes(foldVariants(r, re.Flags&syntax.FoldCase != 0))
		}
	case syntax.OpCharClass:
		e.extendRunes(classRunes(re.Rune))
	case syntax.OpCapture, syntax.OpConcat:
		for _, sub := range re.Sub {
			e.visit(sub)
		}
	case syntax.OpPlus:
		e.visit(re.Sub[0])
		e.gap()
	case syntax.OpQuest:
		e.visitBranches([]*syntax.Regexp{re.Sub[0], {Op: syntax.OpEmptyMatch}})
	case syntax.OpAlternate:
		e.visitBranches(re.Sub)
	default:
		e.gap()
	}
}

func (e *extraction) visitBranches(branches []*syntax.Regexp) {
	var spellings, required []literal
	exact, covered := true, true
	leading := !e.gapped && len(e.run) == 1 && len(e.run[0]) == 0
	for _, branch := range branches {
		part := newExtraction(e.fixed)
		part.visit(branch)
		exact = exact && !part.gapped
		spellings = append(spellings, part.run...)
		part.gap()
		covered = covered && part.best.literals != nil
		leading = leading && part.best.leading
		required = append(required, part.best.literals...)
	}
	if exact && len(spellings) <= maxLiterals {
		e.extend(spellings)
		return
	}
	if covered {
		e.consider(requirement{leading: leading, literals: required})
	}
	e.gap()
}

// extendRunes ends the run at a rune without a fixed spelling.
func (e *extraction) extendRunes(runes []rune) {
	if len(runes) == 0 || slices.ContainsFunc(runes, func(r rune) bool { return !e.fixed(r) }) {
		e.gap()
		return
	}
	var spellings character
	for _, r := range runes {
		spellings = append(spellings, string(r))
	}
	e.extend([]literal{{spellings}})
}

func (e *extraction) extend(next []literal) {
	if len(e.run)*len(next) > maxLiterals || longest(e.run)+longest(next) > maxCharacters {
		e.gap()
	}
	if len(next) > 1 {
		e.considerRun()
	}
	run := make([]literal, 0, len(e.run)*len(next))
	for _, start := range e.run {
		for _, end := range next {
			run = append(run, slices.Concat(start, end))
		}
	}
	e.run = run
}

func longest(literals []literal) int {
	length := 0
	for _, l := range literals {
		length = max(length, len(l))
	}
	return length
}

func (e *extraction) gap() {
	e.considerRun()
	e.gapped = true
	e.run = []literal{nil}
}

func (e *extraction) considerRun() {
	e.consider(requirement{leading: !e.gapped, literals: e.run})
}

// consider keeps the requirement if it is the cheapest so far. The cost counts
// passes over the text: one per literal, and what the regexp costs when a
// literal turns up, which is twice as much when it cannot start at the literal.
func (e *extraction) consider(r requirement) {
	const foundCost = 1e7
	if len(r.literals) > maxLiterals {
		return
	}
	found := foundCost
	if !r.leading {
		found *= 2
	}
	for _, l := range r.literals {
		if len(l) == 0 {
			return
		}
		r.cost += 1 + found*l.frequency()
	}
	if e.best.literals == nil || r.cost < e.best.cost {
		e.best = r
	}
}

func (l literal) frequency() float64 {
	product := 1.0
	for _, c := range l {
		sum := 0.0
		for _, spelling := range c {
			each := 1.0
			for i := range len(spelling) {
				each *= byteFrequency(spelling[i])
			}
			sum += each
		}
		product *= sum
	}
	return product
}

// printablePer65536 is how often each byte from ' ' to '~' occurs in 65536
// bytes of real transcript lines.
var printablePer65536 = [...]float64{
	3097, 5, 1430, 21, 11, 12, 10, 70, 100, 99, 40, 569, 559, 507, 341, 884,
	793, 823, 819, 803, 724, 716, 711, 741, 736, 732, 540, 55, 22, 73, 34, 11,
	8, 939, 503, 546, 513, 578, 512, 486, 523, 592, 460, 495, 519, 483, 521, 524,
	580, 494, 589, 521, 564, 509, 496, 505, 532, 470, 489, 62, 760, 61, 2, 324,
	115, 2050, 856, 1358, 1444, 3162, 1000, 853, 1114, 1832, 558, 678, 1294, 990, 2200, 1908,
	1075, 533, 1778, 1975, 2557, 1148, 782, 733, 653, 741, 532, 136, 28, 134, 2,
}

// byteFrequency estimates the share of a byte in transcripts. Decoded text has
// control bytes, mostly newlines, that lines hold only as escapes. The bytes of
// non-ASCII characters share one estimate since they depend on the language.
func byteFrequency(b byte) float64 {
	per65536 := 0.6
	switch {
	case b < ' ':
		per65536 = 400
	case b <= '~':
		per65536 = printablePer65536[b-' ']
	}
	return per65536 / 65536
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

// classRunes lists a class given as pairs of bounds, or returns nil when it
// has none or more than maxClassRunes.
func classRunes(bounds []rune) []rune {
	var runes []rune
	for i := 0; i < len(bounds); i += 2 {
		if int(bounds[i+1]-bounds[i])+len(runes) >= maxClassRunes {
			return nil
		}
		for r := bounds[i]; r <= bounds[i+1]; r++ {
			runes = append(runes, r)
		}
	}
	return runes
}
