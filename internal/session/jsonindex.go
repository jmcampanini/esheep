package session

import (
	"encoding/binary"
	"encoding/json/jsontext"
	"iter"
	"math/bits"
	"slices"
	"unicode/utf8"
)

// maxJSONDepth is the nesting limit of encoding/json.
const maxJSONDepth = 10000

// jsonIndex locates every value of one JSON text without decoding any of them,
// and holds the buffers that decoding reuses.
type jsonIndex struct {
	data []byte
	// chunks hold the first count nodes. A text with many values adds chunks,
	// so indexing it never copies the nodes it already has.
	chunks []*[nodeChunk]jsonNode
	count  int
	// spaced reports whether whitespace surrounds any token.
	spaced bool

	nested  *jsonIndex
	recent  [256]string
	scratch []byte
	text    []byte
}

const (
	nodeChunk = 1 << 10
	// keptChunks is how many chunks an index keeps for the next text.
	keptChunks = 16
)

// jsonNode is a value or a member name. The nodes inside a container follow
// its own, and those of an object alternate between names and values.
type jsonNode struct {
	// start and end bound the value in data, with its quotes or brackets.
	start, end int
	// next is the node after this one and everything inside it.
	next int
	// escaped and unicode describe a string as scanString does.
	escaped, unicode bool
}

// parse indexes data, which must hold one JSON value. It accepts repeated names
// and invalid UTF-8, and returns the zero jsonValue when data is malformed. The
// result and all that is read from it are valid until the next parse and only
// as long as data is.
func (x *jsonIndex) parse(data []byte) jsonValue {
	x.data, x.count, x.spaced = data, 0, false
	if len(x.chunks) > keptChunks {
		clear(x.chunks[keptChunks:])
		x.chunks = x.chunks[:keptChunks]
	}
	if i := x.addValue(x.skipSpace(0), 0); i < 0 || x.skipSpace(i) != len(data) {
		return jsonValue{}
	}
	return jsonValue{index: x}
}

func (x *jsonIndex) node(at int) *jsonNode {
	i := uint(at)
	return &x.chunks[i/nodeChunk][i%nodeChunk]
}

func (x *jsonIndex) addNode(node jsonNode) {
	if x.count == len(x.chunks)*nodeChunk {
		x.chunks = append(x.chunks, new([nodeChunk]jsonNode))
	}
	*x.node(x.count) = node
	x.count++
}

func (x *jsonIndex) skipSpace(i int) int {
	if i < len(x.data) && x.data[i] <= ' ' {
		x.spaced = true
		return skipSpace(x.data, i)
	}
	return i
}

// The add methods append the nodes of what starts at offset i and return the
// offset after it, or a negative offset when it is malformed. A value sits
// inside depth containers.

func (x *jsonIndex) addValue(i, depth int) int {
	if i >= len(x.data) {
		return -1
	}
	at := x.count
	end := 0
	switch x.data[i] {
	case '"':
		return x.addString(i)
	case '{', '[':
		if depth == maxJSONDepth {
			return -1
		}
		x.addNode(jsonNode{start: i})
		if x.data[i] == '{' {
			end = x.addMembers(i+1, depth+1)
		} else {
			end = x.addElements(i+1, depth+1)
		}
		container := x.node(at)
		container.end, container.next = end, x.count
		return end
	case 't':
		end = skipLiteral(x.data, i, "true")
	case 'f':
		end = skipLiteral(x.data, i, "false")
	case 'n':
		end = skipLiteral(x.data, i, "null")
	default:
		end = skipNumber(x.data, i)
	}
	x.addNode(jsonNode{start: i, end: end, next: at + 1})
	return end
}

func (x *jsonIndex) addString(i int) int {
	end, escaped, unicode := scanString(x.data, i+1)
	x.addNode(jsonNode{start: i, end: end, next: x.count + 1, escaped: escaped, unicode: unicode})
	return end
}

func (x *jsonIndex) addMembers(i, depth int) int {
	i = x.skipSpace(i)
	if i < len(x.data) && x.data[i] == '}' {
		return i + 1
	}
	for {
		if i >= len(x.data) || x.data[i] != '"' {
			return -1
		}
		if i = x.addString(i); i < 0 {
			return -1
		}
		i = x.skipSpace(i)
		if i >= len(x.data) || x.data[i] != ':' {
			return -1
		}
		if i = x.addValue(x.skipSpace(i+1), depth); i < 0 {
			return -1
		}
		i = x.skipSpace(i)
		if i >= len(x.data) {
			return -1
		}
		switch x.data[i] {
		case ',':
			i = x.skipSpace(i + 1)
		case '}':
			return i + 1
		default:
			return -1
		}
	}
}

func (x *jsonIndex) addElements(i, depth int) int {
	i = x.skipSpace(i)
	if i < len(x.data) && x.data[i] == ']' {
		return i + 1
	}
	for {
		if i = x.addValue(i, depth); i < 0 {
			return -1
		}
		i = x.skipSpace(i)
		if i >= len(x.data) {
			return -1
		}
		switch x.data[i] {
		case ',':
			i = x.skipSpace(i + 1)
		case ']':
			return i + 1
		default:
			return -1
		}
	}
}

// kind returns the first byte of the value at a node.
func (x *jsonIndex) kind(at int) byte { return x.data[x.node(at).start] }

func (x *jsonIndex) raw(at int) []byte {
	node := x.node(at)
	return x.data[node.start:node.end:node.end]
}

// decodeString returns the decoded contents of the string at a node. They are
// in buffer unless the record spells them out, and must not be modified.
func (x *jsonIndex) decodeString(at int, buffer *[]byte) []byte {
	node := x.node(at)
	content := x.data[node.start+1 : node.end-1]
	if !node.escaped && (!node.unicode || utf8.Valid(content)) {
		return content
	}
	*buffer = x.appendString((*buffer)[:0], at)
	return *buffer
}

func (x *jsonIndex) appendString(out []byte, at int) []byte {
	node := x.node(at)
	content := x.data[node.start+1 : node.end-1]
	switch {
	case node.unicode && !utf8.Valid(content):
		out, _ = jsontext.AppendUnquote(out, x.data[node.start:node.end])
		return out
	case node.escaped:
		start := len(out)
		out = slices.Grow(out, len(content))[:start+len(content)]
		return out[:start+len(unescape(out[start:], content))]
	}
	return append(out, content...)
}

// jsonValue refers to one value of an indexed JSON text. The zero jsonValue is
// absent.
type jsonValue struct {
	index *jsonIndex
	at    int
}

func (v jsonValue) present() bool { return v.index != nil }

// kind returns the first byte of a value that is present.
func (v jsonValue) kind() byte { return v.index.kind(v.at) }

func (v jsonValue) raw() []byte {
	if !v.present() {
		return nil
	}
	return v.index.raw(v.at)
}

// members visits the members of an object.
func (v jsonValue) members() iter.Seq2[jsonText, jsonValue] {
	return func(yield func(jsonText, jsonValue) bool) {
		end := v.index.node(v.at).next
		for name := v.at + 1; name < end; name = v.index.node(name + 1).next {
			if !yield(jsonText{index: v.index, at: name}, jsonValue{index: v.index, at: name + 1}) {
				return
			}
		}
	}
}

// elements visits the elements of an array.
func (v jsonValue) elements() iter.Seq[jsonValue] {
	return func(yield func(jsonValue) bool) {
		end := v.index.node(v.at).next
		for at := v.at + 1; at < end; at = v.index.node(at).next {
			if !yield(jsonValue{index: v.index, at: at}) {
				return
			}
		}
	}
}

// asText returns the zero jsonText when the value is not a string.
func (v jsonValue) asText() jsonText {
	if !v.present() || v.kind() != '"' {
		return jsonText{}
	}
	return jsonText(v)
}

// jsonText refers to one string of an indexed JSON text. The zero jsonText is
// absent and decodes to nothing.
type jsonText jsonValue

func (t jsonText) empty() bool {
	return t.index == nil || len(t.index.raw(t.at)) == len(`""`)
}

// decode returns the text, which is valid until the next text of the record is
// decoded.
func (t jsonText) decode() []byte {
	if t.index == nil {
		return nil
	}
	return t.index.decodeString(t.at, &t.index.text)
}

// String returns a copy of the text. Short texts repeat across records, so a
// repeat returns the copy made before.
func (t jsonText) String() string {
	if t.index == nil {
		return ""
	}
	content := t.index.decodeString(t.at, &t.index.scratch)
	const longest = 256
	if len(content) < 2 || len(content) > longest {
		return string(content)
	}
	recent := &t.index.recent[shortHash(content)]
	if *recent != string(content) {
		*recent = string(content)
	}
	return *recent
}

// parse returns the JSON value that the text spells, or the zero jsonValue when
// it spells none. The value is valid until the next text of the record is
// decoded.
func (t jsonText) parse() jsonValue {
	if t.index == nil {
		return jsonValue{}
	}
	if t.index.nested == nil {
		t.index.nested = new(jsonIndex)
	}
	return t.index.nested.parse(t.decode())
}

// shortHash mixes the ends of text that is at least two bytes long.
func shortHash(text []byte) uint8 {
	var mix uint64
	if len(text) >= 8 {
		mix = binary.LittleEndian.Uint64(text) ^ bits.RotateLeft64(binary.LittleEndian.Uint64(text[len(text)-8:]), 31)
	} else {
		mix = uint64(binary.LittleEndian.Uint16(text)) | uint64(binary.LittleEndian.Uint16(text[len(text)-2:]))<<16
	}
	return uint8((mix + uint64(len(text))) * 0x9e3779b97f4a7c15 >> 56)
}
