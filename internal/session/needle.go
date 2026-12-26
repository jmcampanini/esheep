package session

import (
	"math"
	"math/bits"
	"regexp"
	"regexp/syntax"
	"slices"
	"unicode/utf8"
)

// needle finds text that a pattern cannot match without running the pattern.
// It stands for a requirement of the pattern; a nil needle rules nothing out.
type needle struct {
	leading bool
	targets []target
}

// newNeedle returns nil for a pattern that requires no literal and for one that
// Go already searches as fast: a plain string or a match at the text's start.
func newNeedle(pattern *regexp.Regexp) *needle {
	if _, complete := pattern.LiteralPrefix(); complete {
		return nil
	}
	tree, program := compilePattern(pattern)
	if program == nil || program.StartCond()&syntax.EmptyBeginText != 0 {
		return nil
	}
	return requiredBy(tree, spelledPlainly).needle()
}

// hidingEscape begins the escapes that may hide a literal, since JSON may spell
// any character as \uXXXX and a slash as \/. An escape in nested JSON still
// shows both of its characters, unless one of them is hidden the same way.
var hidingEscape = literal{{`\`}, {"u", "/"}}

// newRecordedNeedle returns a needle for JSON strings that are still spelled as
// recorded, which may nest JSON in a string. The offset it finds means nothing;
// only the lack of one does.
func newRecordedNeedle(pattern *regexp.Regexp) *needle {
	tree, program := compilePattern(pattern)
	if program == nil {
		return nil
	}
	n := requiredBy(tree, spelledInJSON).needle()
	if n == nil {
		return nil
	}
	n.leading = false
	n.targets = append(n.targets, newTarget(hidingEscape))
	return n
}

// compilePattern returns no program for a pattern too large to analyze.
func compilePattern(pattern *regexp.Regexp) (*syntax.Regexp, *syntax.Prog) {
	const maxInstructions = 4096
	tree, err := syntax.Parse(pattern.String(), syntax.Perl)
	if err != nil {
		return nil, nil
	}
	tree = tree.Simplify()
	program, err := syntax.Compile(tree)
	if err != nil || len(program.Inst) > maxInstructions {
		return nil, nil
	}
	return tree, program
}

func (r requirement) needle() *needle {
	if r.literals == nil {
		return nil
	}
	n := &needle{leading: r.leading}
	for _, l := range r.literals {
		n.targets = append(n.targets, newTarget(l))
	}
	return n
}

func (n *needle) findIndex(pattern *regexp.Regexp, text []byte) []int {
	start := n.start(text)
	if start < 0 {
		return nil
	}
	return shifted(pattern.FindIndex(text[start:]), start)
}

// findIndexFrom is findIndex for a text in which no required literal begins
// before offset.
func (n *needle) findIndexFrom(pattern *regexp.Regexp, text []byte, offset int) []int {
	start := n.lookBack(text, offset)
	return shifted(pattern.FindIndex(text[start:]), start)
}

func (n *needle) findStringIndex(pattern *regexp.Regexp, text string) []int {
	start := n.start(text)
	if start < 0 {
		return nil
	}
	return shifted(pattern.FindStringIndex(text[start:]), start)
}

func shifted(loc []int, start int) []int {
	if loc != nil {
		loc[0] += start
		loc[1] += start
	}
	return loc
}

// Each window of a text is searched for every literal before the next one is,
// so that a literal the text lacks costs little when another comes early.
const (
	searchWindow    = 32 << 10
	maxLiteralBytes = maxCharacters * utf8.UTFMax
)

// start returns an offset from which the pattern finds the same match as in
// the whole text, or -1 when it has no match.
func (n *needle) start[T string | []byte](text T) int {
	if n == nil {
		return 0
	}
	for from := 0; from < len(text); from += searchWindow {
		first := searchWindow
		part := text[from:min(len(text), from+searchWindow+maxLiteralBytes)]
		for i := range n.targets {
			found := n.targets[i].find(part)
			if found < 0 || found >= first {
				continue
			}
			first = found
			part = part[:min(len(part), first+maxLiteralBytes)]
		}
		if first < searchWindow {
			return n.lookBack(text, from+first)
		}
	}
	return -1
}

// lookBack returns the offset from which the pattern finds the same match as in
// the whole text when no required literal begins before offset. Assertions
// before the literal look back one character. No match can start there because
// the literal does not.
func (n *needle) lookBack[T string | []byte](text T, offset int) int {
	if n == nil || !n.leading {
		return 0
	}
	_, width := utf8.DecodeLastRuneInString(string(text[max(0, offset-utf8.UTFMax):offset]))
	return offset - width
}

// sweep crosses a text of many lines from left to right, looking for lines that
// a pattern may match. No occurrence of target i in the text begins at or after
// the last offset asked for and before places[i], so each target crosses the
// text once however often the others turn up.
type sweep struct {
	needle *needle
	places []int
	text   []byte
}

func (n *needle) sweep(text []byte) sweep {
	s := sweep{needle: n, text: text}
	if n != nil {
		s.places = slices.Repeat([]int{-1}, len(n.targets))
	}
	return s
}

// next returns an offset in the first line at or after from that the pattern may
// match, or the text's length when there is none. from never decreases.
func (s *sweep) next(from int) int {
	if s.needle == nil {
		return from
	}
	first := len(s.text)
	for i, place := range s.places {
		if place < from {
			place = len(s.text)
			if found := s.needle.targets[i].find(s.text[from:]); found >= 0 {
				place = from + found
			}
			s.places[i] = place
		}
		first = min(first, place)
	}
	return first
}

// target is a literal and the anchor that finds it. The anchor's near byte is
// at offset in every spelling of the literal's character at index.
type target struct {
	anchor  anchor
	index   int
	literal literal
	offset  int
}

func newTarget(l literal) target {
	// Letters next to each other pair up more often than their shares say.
	const adjacentPenalty = 2
	type place struct {
		frequency     float64
		index, offset int
		set           byteSet
	}
	t := target{literal: l}
	lowest := math.Inf(1)
	var fixed []place
	for index, c := range l {
		width, varies := len(c[0]), false
		for _, spelling := range c {
			varies = varies || len(spelling) != width
			width = min(width, len(spelling))
		}
		for offset := range width {
			set := newByteSet(c, offset)
			far := place{frequency: set.frequency(), index: index, offset: offset, set: set}
			fixed = append(fixed, far)
			for i, near := range fixed {
				gap := len(fixed) - 1 - i
				frequency := near.frequency
				if gap > 0 {
					frequency *= far.frequency
				}
				if gap == 1 {
					frequency *= adjacentPenalty
				}
				if frequency < lowest {
					lowest = frequency
					t.anchor, t.index, t.offset = anchor{far: far.set, gap: gap, near: near.set}, near.index, near.offset
				}
			}
		}
		if varies {
			fixed = nil
		}
	}
	return t
}

// find returns where the literal first begins or -1. It gives up before
// comparing places that only look like the literal costs more than the regexp
// would, and returns an offset before which the literal does not begin.
func (t *target) find[T string | []byte](text T) int {
	total := 0
	for at := t.anchor.next(text, 0); at >= 0; at = t.anchor.next(text, at+1) {
		begin, compared := t.begin(text, at)
		if begin >= 0 {
			return begin
		}
		total += compared
		if total > 64+2*at {
			return max(0, at+1-maxLiteralBytes)
		}
	}
	return -1
}

// begin returns where the literal begins if its anchor is at at, or -1, and how
// many characters it compared.
func (t *target) begin[T string | []byte](text T, at int) (begin, compared int) {
	begin = at - t.offset
	if begin < 0 {
		return -1, 1
	}
	end := begin
	for i, c := range t.literal[t.index:] {
		width := 0
		for _, spelling := range c {
			if len(text)-end >= len(spelling) && string(text[end:end+len(spelling)]) == spelling {
				width = len(spelling)
				break
			}
		}
		if width == 0 {
			return -1, i + 1
		}
		end += width
	}
	for i := t.index - 1; i >= 0; i-- {
		width := 0
		for _, spelling := range t.literal[i] {
			if begin >= len(spelling) && string(text[begin-len(spelling):begin]) == spelling {
				width = len(spelling)
				break
			}
		}
		if width == 0 {
			return -1, len(t.literal) - i
		}
		begin -= width
	}
	return begin, len(t.literal)
}

// anchor stands for the places where a byte of near is followed by one of far
// gap bytes later.
type anchor struct {
	far  byteSet
	gap  int
	near byteSet
}

// next returns the first such place at or after from, or -1. It is the scan
// that a vectorized version would replace.
func (a *anchor) next[T string | []byte](text T, from int) int {
	const low, high = 0x0101010101010101, 0x8080808080808080
	far := text[min(a.gap, len(text)):]
	near := text[:len(far)]
	nearMask, nearValue := uint64(a.near.mask)*low, uint64(a.near.value)*low
	farMask, farValue := uint64(a.far.mask)*low, uint64(a.far.value)*low
	i := from
	for ; i <= len(far)-8; i += 8 {
		differences := ((word(near[i:i+8]) | nearMask) ^ nearValue) | ((word(far[i:i+8]) | farMask) ^ farValue)
		if zeros := (differences - low) &^ differences & high; zeros != 0 {
			return i + bits.TrailingZeros64(zeros)/8
		}
	}
	for ; i < len(far); i++ {
		if a.near.has(near[i]) && a.far.has(far[i]) {
			return i
		}
	}
	return -1
}

func word[T string | []byte](b T) uint64 {
	_ = b[7]
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
}

// byteSet holds the bytes that equal value once the bits of mask are set.
type byteSet struct {
	mask  byte
	value byte
}

// newByteSet returns the smallest set with the byte at offset of each spelling.
func newByteSet(c character, offset int) byteSet {
	var set byteSet
	for _, spelling := range c {
		set.mask |= spelling[offset] ^ c[0][offset]
	}
	set.value = c[0][offset] | set.mask
	return set
}

func (s byteSet) has(b byte) bool {
	return b|s.mask == s.value
}

func (s byteSet) frequency() float64 {
	sum := 0.0
	for b := range 256 {
		if s.has(byte(b)) {
			sum += byteFrequency(byte(b))
		}
	}
	return sum
}
