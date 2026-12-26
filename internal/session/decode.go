package session

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math/bits"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	errMalformedJSON = errors.New("malformed JSON")
	errMistypedJSON  = errors.New("JSON value does not fit its destination")
)

// decodeRecord decodes one JSON value into the struct dst points to. It agrees
// with encoding/json/v2 under v1 options on which records fail and on every
// decoded value, so it matches field names case-insensitively, merges repeated
// members, and replaces invalid UTF-8. Two things differ. json.RawMessage
// fields alias data, so they are valid only as long as data is, and errors
// carry no position. On error the caller must discard the partially decoded
// value.
func decodeRecord(data []byte, dst any) error {
	d := recordDecoders.Get().(*recordDecoder)
	d.data, d.depth = data, 0
	i, err := d.decode(skipSpace(data, 0), dst)
	d.data = nil
	recordDecoders.Put(d)
	if err != nil {
		return err
	}
	if skipSpace(data, i) != len(data) {
		return errMalformedJSON
	}
	return nil
}

var recordDecoders = sync.Pool{New: func() any { return new(recordDecoder) }}

// recordDecoder holds the state of one decodeRecord call and the buffers that
// calls reuse. Offsets index data. An offset passed to a decoding method is
// that of a value, or len(data), never that of leading whitespace.
type recordDecoder struct {
	data    []byte
	depth   int
	recent  [256]string
	scratch []byte
}

func (d *recordDecoder) decode(i int, dst any) (int, error) {
	v := reflect.ValueOf(dst).Elem()
	return decoderFor(v.Type())(d, i, v)
}

func (d *recordDecoder) peek(i int) byte {
	if i < len(d.data) {
		return d.data[i]
	}
	return 0
}

func (d *recordDecoder) skip(i int) (int, error) {
	if i = skipValue(d.data, i, d.depth); i < 0 {
		return 0, errMalformedJSON
	}
	return i, nil
}

func (d *recordDecoder) null(i int) (int, error) {
	if !hasLiteral(d.data, i, "null") {
		return 0, errMalformedJSON
	}
	return i + len("null"), nil
}

// A valueDecoder decodes the value at offset i into v and returns the offset
// after it. It may report errMistypedJSON before it has validated the value.
type valueDecoder func(d *recordDecoder, i int, v reflect.Value) (int, error)

// A nestedDecoder is a destination that decodes itself.
type nestedDecoder interface {
	decodeValue(d *recordDecoder, i int) (int, error)
}

var valueDecoders sync.Map // map[reflect.Type]valueDecoder

func decoderFor(t reflect.Type) valueDecoder {
	if decoder, ok := valueDecoders.Load(t); ok {
		return decoder.(valueDecoder)
	}
	decoder, _ := valueDecoders.LoadOrStore(t, newValueDecoder(t))
	return decoder.(valueDecoder)
}

func newValueDecoder(t reflect.Type) valueDecoder {
	switch {
	case reflect.PointerTo(t).Implements(reflect.TypeFor[nestedDecoder]()):
		return func(d *recordDecoder, i int, v reflect.Value) (int, error) {
			return v.Addr().Interface().(nestedDecoder).decodeValue(d, i)
		}
	case t == reflect.TypeFor[json.RawMessage]():
		return decodeRaw
	}
	switch t.Kind() {
	case reflect.String:
		return decodeString
	case reflect.Bool:
		return decodeBool
	case reflect.Int64:
		return decodeInt64
	case reflect.Pointer:
		return pointerDecoder(t.Elem())
	case reflect.Slice:
		return sliceDecoder(t)
	case reflect.Struct:
		return newStructDecoder(t).decode
	}
	panic(fmt.Sprintf("cannot decode a transcript value into %v", t))
}

func decodeRaw(d *recordDecoder, i int, v reflect.Value) (int, error) {
	end, err := d.skip(i)
	if err != nil {
		return 0, err
	}
	v.SetBytes(d.data[i:end:end])
	return end, nil
}

func decodeString(d *recordDecoder, i int, v reflect.Value) (int, error) {
	switch d.peek(i) {
	case '"':
		text, end, err := d.text(i)
		v.SetString(text)
		return end, err
	case 'n':
		return d.null(i)
	}
	return 0, errMistypedJSON
}

func decodeBool(d *recordDecoder, i int, v reflect.Value) (int, error) {
	switch {
	case hasLiteral(d.data, i, "true"):
		v.SetBool(true)
		return i + len("true"), nil
	case hasLiteral(d.data, i, "false"):
		v.SetBool(false)
		return i + len("false"), nil
	case hasLiteral(d.data, i, "null"):
		return i + len("null"), nil
	}
	return 0, errMistypedJSON
}

func decodeInt64(d *recordDecoder, i int, v reflect.Value) (int, error) {
	if d.peek(i) == 'n' {
		return d.null(i)
	}
	end := skipNumber(d.data, i)
	if end < 0 {
		return 0, errMistypedJSON
	}
	number, err := strconv.ParseInt(string(d.data[i:end]), 10, 64)
	if err != nil {
		return 0, errMistypedJSON
	}
	v.SetInt(number)
	return end, nil
}

func pointerDecoder(elem reflect.Type) valueDecoder {
	decode := decoderFor(elem)
	return func(d *recordDecoder, i int, v reflect.Value) (int, error) {
		if d.peek(i) == 'n' {
			v.SetZero()
			return d.null(i)
		}
		if v.IsNil() {
			v.Set(reflect.New(elem))
		}
		return decode(d, i, v.Elem())
	}
}

// sliceDecoder decodes over the elements a slice already holds, including
// those past its length, because a repeated member merges into them.
func sliceDecoder(t reflect.Type) valueDecoder {
	decode := decoderFor(t.Elem())
	empty := reflect.MakeSlice(t, 0, 0)
	return func(d *recordDecoder, i int, v reflect.Value) (int, error) {
		switch d.peek(i) {
		case '[':
		case 'n':
			v.SetZero()
			return d.null(i)
		default:
			return 0, errMistypedJSON
		}
		if d.depth == maxJSONDepth {
			return 0, errMalformedJSON
		}
		i = skipSpace(d.data, i+1)
		if d.peek(i) == ']' {
			v.Set(empty)
			return i + 1, nil
		}
		d.depth++
		for length := 0; ; {
			if length == v.Len() {
				v.Grow(1)
				v.SetLen(v.Cap())
			}
			var err error
			if i, err = decode(d, i, v.Index(length)); err != nil {
				return 0, err
			}
			length++
			i = skipSpace(d.data, i)
			switch d.peek(i) {
			case ',':
				i = skipSpace(d.data, i+1)
			case ']':
				v.SetLen(length)
				d.depth--
				return i + 1, nil
			default:
				return 0, errMalformedJSON
			}
		}
	}
}

// structDecoder decodes objects into one struct type. The names of its fields
// are unique under case folding, so at most one field matches a member.
type structDecoder struct {
	fields []structField
	// nameLengths has bit n set when a field name has n bytes.
	nameLengths uint64
}

type structField struct {
	decode valueDecoder
	index  []int
	name   []byte
}

func newStructDecoder(t reflect.Type) *structDecoder {
	s := new(structDecoder)
	for _, field := range reflect.VisibleFields(t) {
		if field.Anonymous {
			continue
		}
		name := field.Tag.Get("json")
		if name == "" || strings.ContainsAny(name, ",-") || len(name) >= 64 || s.field([]byte(name), true) != nil {
			panic(fmt.Sprintf("field %s of %v needs a json tag that holds only a distinct name", field.Name, t))
		}
		s.fields = append(s.fields, structField{decode: decoderFor(field.Type), index: field.Index, name: []byte(name)})
		s.nameLengths |= 1 << len(name)
	}
	return s
}

// field returns the field that a member name matches, or nil. A plain name is
// ASCII, so only a field name of the same length can match it.
func (s *structDecoder) field(name []byte, plain bool) *structField {
	if plain && s.nameLengths>>len(name)&1 == 0 {
		return nil
	}
	for i := range s.fields {
		if bytes.Equal(s.fields[i].name, name) {
			return &s.fields[i]
		}
	}
	for i := range s.fields {
		if bytes.EqualFold(s.fields[i].name, name) {
			return &s.fields[i]
		}
	}
	return nil
}

func (s *structDecoder) decode(d *recordDecoder, i int, v reflect.Value) (int, error) {
	switch d.peek(i) {
	case '{':
	case 'n':
		return d.null(i)
	default:
		return 0, errMistypedJSON
	}
	if d.depth == maxJSONDepth {
		return 0, errMalformedJSON
	}
	i = skipSpace(d.data, i+1)
	if d.peek(i) == '}' {
		return i + 1, nil
	}
	d.depth++
	for {
		if d.peek(i) != '"' {
			return 0, errMalformedJSON
		}
		name, plain, end := d.unquote(i)
		if end < 0 {
			return 0, errMalformedJSON
		}
		i = skipSpace(d.data, end)
		if d.peek(i) != ':' {
			return 0, errMalformedJSON
		}
		i = skipSpace(d.data, i+1)
		var err error
		if field := s.field(name, plain); field == nil {
			i, err = d.skip(i)
		} else {
			i, err = field.decode(d, i, v.FieldByIndex(field.index))
		}
		if err != nil {
			return 0, err
		}
		i = skipSpace(d.data, i)
		switch d.peek(i) {
		case ',':
			i = skipSpace(d.data, i+1)
		case '}':
			d.depth--
			return i + 1, nil
		default:
			return 0, errMalformedJSON
		}
	}
}

// text returns the string at offset i. Short strings repeat across records, so
// a repeat returns the copy made before.
func (d *recordDecoder) text(i int) (string, int, error) {
	content, _, end := d.unquote(i)
	if end < 0 {
		return "", 0, errMalformedJSON
	}
	const longest = 256
	if len(content) < 2 || len(content) > longest {
		return string(content), end, nil
	}
	recent := &d.recent[shortHash(content)]
	if *recent != string(content) {
		*recent = string(content)
	}
	return *recent, end, nil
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

// unquote returns the decoded contents of the string at offset i and the
// offset after it, which is negative when the string is malformed. The
// contents are valid until the next call. A plain string is ASCII with no
// escapes.
func (d *recordDecoder) unquote(i int) (content []byte, plain bool, end int) {
	end, escaped, unicode := scanString(d.data, i+1)
	if end < 0 {
		return nil, false, end
	}
	content = d.data[i+1 : end-1]
	switch {
	case unicode && !utf8.Valid(content):
		d.scratch, _ = jsontext.AppendUnquote(d.scratch[:0], d.data[i:end])
		return d.scratch, false, end
	case escaped:
		return d.unescape(content), false, end
	}
	return content, !unicode, end
}

// unescape decodes the escapes in content, which holds valid UTF-8 and valid
// escapes. No escape is shorter than what it stands for, so the output offset
// never passes the input offset, and a copy that overshoots a run stays inside
// the output until the next copy overwrites the excess.
func (d *recordDecoder) unescape(content []byte) []byte {
	if len(d.scratch) < len(content) {
		d.scratch = make([]byte, max(len(content), 2*len(d.scratch)))
	}
	out := d.scratch[:len(content)]
	i, n := 0, 0
	for len(content)-i >= 2*blockSize {
		block := i
		slashes := findSlashes((*[blockSize]byte)(content[block:]))
		for slashes != 0 {
			at := bits.TrailingZeros64(slashes)
			*(*[blockSize]byte)(out[n:]) = *(*[blockSize]byte)(content[i:])
			n += block + at - i
			i = block + at
			size := 2
			if escape := content[i+1]; escape != 'u' {
				out[n] = unescaped[escape]
				n++
			} else {
				var r rune
				r, size = unescapeRune(content[i:])
				n += utf8.EncodeRune(out[n:], r)
			}
			i += size
			slashes &^= (1<<size - 1) << at
		}
		if rest := block + blockSize - i; rest > 0 {
			*(*[blockSize]byte)(out[n:]) = *(*[blockSize]byte)(content[i:])
			i, n = i+rest, n+rest
		}
	}
	for i < len(content) {
		if content[i] != '\\' {
			out[n] = content[i]
			i, n = i+1, n+1
		} else if escape := content[i+1]; escape != 'u' {
			out[n] = unescaped[escape]
			i, n = i+2, n+1
		} else {
			r, size := unescapeRune(content[i:])
			i, n = i+size, n+utf8.EncodeRune(out[n:], r)
		}
	}
	return out[:n]
}

// findSlashes maps the backslashes in block to bits.
func findSlashes(block *[blockSize]byte) uint64 {
	return slashBits(binary.LittleEndian.Uint64(block[0:])) |
		slashBits(binary.LittleEndian.Uint64(block[8:]))<<8 |
		slashBits(binary.LittleEndian.Uint64(block[16:]))<<16 |
		slashBits(binary.LittleEndian.Uint64(block[24:]))<<24 |
		slashBits(binary.LittleEndian.Uint64(block[32:]))<<32 |
		slashBits(binary.LittleEndian.Uint64(block[40:]))<<40 |
		slashBits(binary.LittleEndian.Uint64(block[48:]))<<48 |
		slashBits(binary.LittleEndian.Uint64(block[56:]))<<56
}
