package session

import (
	"errors"
	"fmt"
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
// document order; excerpt shows the first scalar it matches, or the first key
// when it matches no scalar.
type inputMatcher struct {
	excerpt    string
	found      bool
	foundValue bool
	held       []bool
	path       []inputStep
	query      SearchQuery
}

func (q SearchQuery) matchInput(input jsonValue) inputMatcher {
	m := inputMatcher{held: make([]bool, len(q.Args)), query: q}
	m.visit(input)
	return m
}

func (m *inputMatcher) matched() bool {
	return (m.query.Pattern == nil || m.found) && !slices.Contains(m.held, false)
}

func (m *inputMatcher) visit(value jsonValue) {
	switch value.kind() {
	case '{':
		for name, member := range value.members() {
			m.find(name.decode(), false)
			m.visitChild(inputStep{key: name.String()}, member)
		}
	case '[':
		index := 0
		for element := range value.elements() {
			m.visitChild(inputStep{index: index, indexed: true}, element)
			index++
		}
	case 'n':
	case '"':
		m.visitScalar(value.asText().decode())
	default:
		m.visitScalar(value.raw())
	}
}

func (m *inputMatcher) visitChild(step inputStep, value jsonValue) {
	m.path = append(m.path, step)
	m.visit(value)
	m.path = m.path[:len(m.path)-1]
}

func (m *inputMatcher) visitScalar(text []byte) {
	m.find(text, true)
	for i, arg := range m.query.Args {
		if string(text) == arg.value && slices.Equal(m.path, arg.path) {
			m.held[i] = true
		}
	}
}

func (m *inputMatcher) find(text []byte, value bool) {
	if m.query.Pattern == nil || m.foundValue || (m.found && !value) {
		return
	}
	if loc := m.query.needle.findIndex(m.query.Pattern, text); loc != nil {
		m.excerpt, m.found, m.foundValue = excerpt(text, loc), true, value
	}
}
