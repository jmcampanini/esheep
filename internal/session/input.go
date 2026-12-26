package session

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// ArgFilter selects tool calls whose structured input holds, at one path, a
// scalar with exactly this text.
type ArgFilter struct {
	path  []inputStep
	value string
}

// inputStep is one object key or array index on a path into structured input.
type inputStep struct {
	index   int
	indexed bool
	key     string
}

// ParseArgFilter converts a user-supplied PATH=VALUE. The path starts at the
// input's root and joins object keys with dots; a bracketed number is an array
// index and a double-quoted key is taken literally, with \" and \\ escapes.
// The first equals sign outside a quoted key ends the path.
func ParseArgFilter(value string) (ArgFilter, error) {
	var filter ArgFilter
	rest := value
	indexed := strings.HasPrefix(rest, "[")
	for {
		step := inputStep{indexed: indexed}
		var err error
		if indexed {
			step.index, rest, err = cutInputIndex(rest)
		} else {
			step.key, rest, err = cutInputKey(rest)
		}
		if err != nil {
			return ArgFilter{}, err
		}
		filter.path = append(filter.path, step)

		switch {
		case rest == "":
			return ArgFilter{}, errors.New("no =VALUE after the path; expected PATH=VALUE, such as skill=pr-loop")
		case rest[0] == '=':
			filter.value = rest[1:]
			return filter, nil
		case rest[0] == '[':
			indexed = true
		case rest[0] == '.':
			indexed, rest = false, rest[1:]
		default:
			return ArgFilter{}, fmt.Errorf("unexpected %q in the path; separate keys with dots, index arrays as [0], and double-quote keys with other special characters", rest)
		}
	}
}

func cutInputKey(rest string) (string, string, error) {
	if strings.HasPrefix(rest, `"`) {
		return cutQuotedInputKey(rest)
	}
	end := strings.IndexAny(rest, `.[]="`)
	if end < 0 {
		end = len(rest)
	}
	if end == 0 {
		return "", "", errors.New("empty key in the path; expected PATH=VALUE, such as skill=pr-loop")
	}
	return rest[:end], rest[end:], nil
}

func cutQuotedInputKey(rest string) (string, string, error) {
	var key strings.Builder
	for i := 1; i < len(rest); i++ {
		switch rest[i] {
		case '"':
			return key.String(), rest[i+1:], nil
		case '\\':
			i++
			if i == len(rest) || (rest[i] != '"' && rest[i] != '\\') {
				return "", "", errors.New(`unsupported escape in a quoted key; only \" and \\ are escapes`)
			}
		}
		key.WriteByte(rest[i])
	}
	return "", "", errors.New("unterminated quoted key in the path")
}

func cutInputIndex(rest string) (int, string, error) {
	digits, after, closed := strings.Cut(rest[1:], "]")
	index, err := strconv.ParseUint(digits, 10, 31)
	if !closed || err != nil {
		return 0, "", errors.New("bad array index in the path; expected a number in brackets, such as items[0]")
	}
	return int(index), after, nil
}

// inputMatcher evaluates a query in one pass over a call's structured input.
// The pattern sees every object key and scalar on its own, decoded and in
// document order; text and loc hold the first scalar it matches, or the first
// key when it matches no scalar.
type inputMatcher struct {
	decoder   *jsontext.Decoder
	held      []bool
	loc       []int
	path      []inputStep
	query     SearchQuery
	text      string
	valueText bool
}

// matchInput reports false when input is not one JSON value.
func (q SearchQuery) matchInput(input string) (inputMatcher, bool) {
	m := inputMatcher{
		decoder: jsontext.NewDecoder(bytes.NewBufferString(input), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)),
		held:    make([]bool, len(q.Args)),
		query:   q,
		text:    input,
	}
	if m.visitValue() != nil {
		return m, false
	}
	_, err := m.decoder.ReadToken()
	return m, errors.Is(err, io.EOF)
}

func (m *inputMatcher) matched() bool {
	return (m.query.Pattern == nil || m.loc != nil) && !slices.Contains(m.held, false)
}

func (m *inputMatcher) visitValue() error {
	token, err := m.decoder.ReadToken()
	if err != nil {
		return err
	}
	switch token.Kind() {
	case '{':
		for m.decoder.PeekKind() != '}' {
			name, err := m.decoder.ReadToken()
			if err != nil {
				return err
			}
			key := name.String()
			m.find(key, false)
			if err := m.visitChild(inputStep{key: key}); err != nil {
				return err
			}
		}
		_, err = m.decoder.ReadToken()
	case '[':
		for index := 0; m.decoder.PeekKind() != ']'; index++ {
			if err := m.visitChild(inputStep{index: index, indexed: true}); err != nil {
				return err
			}
		}
		_, err = m.decoder.ReadToken()
	case 'n':
	default:
		text := token.String()
		m.find(text, true)
		for i, arg := range m.query.Args {
			if text == arg.value && slices.Equal(m.path, arg.path) {
				m.held[i] = true
			}
		}
	}
	return err
}

func (m *inputMatcher) visitChild(step inputStep) error {
	m.path = append(m.path, step)
	err := m.visitValue()
	m.path = m.path[:len(m.path)-1]
	return err
}

func (m *inputMatcher) find(text string, value bool) {
	if m.query.Pattern == nil || m.valueText || (m.loc != nil && !value) {
		return
	}
	if loc := m.query.needle.findStringIndex(m.query.Pattern, text); loc != nil {
		m.loc, m.text, m.valueText = loc, text, value
	}
}
