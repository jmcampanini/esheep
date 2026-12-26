package session

import (
	"encoding/json"
	"slices"
	"strings"
)

// recordedString is a JSON string as its record spells it, quotes included, or
// nil where the record has none. It aliases the record.
type recordedString []byte

func (s *recordedString) decodeValue(d *recordDecoder, i int) (int, error) {
	switch d.peek(i) {
	case '"':
		end, _, _ := scanString(d.data, i+1)
		if end < 0 {
			return 0, errMalformedJSON
		}
		*s = d.data[i:end:end]
		return end, nil
	case 'n':
		return d.null(i)
	}
	return 0, errMistypedJSON
}

func (s recordedString) empty() bool {
	return len(s) <= len(`""`)
}

func (s recordedString) String() string {
	if s.empty() {
		return ""
	}
	d := recordDecoders.Get().(*recordDecoder)
	d.data = s
	text, _, _ := d.text(0)
	d.data = nil
	recordDecoders.Put(d)
	return text
}

// eventText is an event's text before decoding: strings that newlines join, or
// a JSON value that reads compacted. It aliases the record.
type eventText struct {
	blocks []recordedString
	value  json.RawMessage
}

func textOf(blocks ...recordedString) eventText {
	return eventText{blocks: blocks}
}

func (t eventText) String() string {
	switch {
	case t.value != nil:
		return compactJSON(t.value)
	case len(t.blocks) == 1:
		return t.blocks[0].String()
	}
	decoded := make([]string, len(t.blocks))
	for i, block := range t.blocks {
		decoded[i] = block.String()
	}
	return strings.Join(decoded, "\n")
}

// rulesOut reports whether the pattern cannot match the event's text, given a
// needle from newRecordedNeedle. That needle's literals hold no newline, so
// none spans two blocks, and matching structured text one name or scalar at a
// time keeps each match inside one recorded token. Other JSON values match as
// compacted text, where a literal may span whitespace that the record has.
func (n *needle) rulesOut(e event) bool {
	if n == nil || (e.text.value != nil && !e.structured) {
		return false
	}
	mayMatch := func(s recordedString) bool { return n.start([]byte(s)) >= 0 }
	return !mayMatch(recordedString(e.text.value)) && !slices.ContainsFunc(e.text.blocks, mayMatch)
}
