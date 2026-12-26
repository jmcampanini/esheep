package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

// decode stores the value in what dst points to and reports whether it fits.
// On failure the caller must discard the partially decoded value. An absent
// value fits nothing.
//
// It agrees with encoding/json/v2 under v1 options on which values fit and on
// what they decode to, so it matches field names case-insensitively, merges
// repeated members, and replaces invalid UTF-8. A jsonText or jsonValue field
// only refers to its value, and decodes like a string or json.RawMessage field
// once it is read. json.RawMessage fields alias the record.
func (v jsonValue) decode(dst any) bool {
	if !v.present() {
		return false
	}
	target := reflect.ValueOf(dst).Elem()
	return decoderFor(target.Type())(v.index, v.at, target)
}

// decodeNested returns the zero T for a value that does not fit T. A mistyped
// message or block invalidates just its enclosing object or array.
func decodeNested[T any](v jsonValue) T {
	var nested, zero T
	if !v.decode(&nested) {
		return zero
	}
	return nested
}

// A valueDecoder decodes the value at a node into v and reports whether it fits.
type valueDecoder func(x *jsonIndex, at int, v reflect.Value) bool

var valueDecoders sync.Map

func decoderFor(t reflect.Type) valueDecoder {
	if decoder, ok := valueDecoders.Load(t); ok {
		return decoder.(valueDecoder)
	}
	decoder, _ := valueDecoders.LoadOrStore(t, newValueDecoder(t))
	return decoder.(valueDecoder)
}

func newValueDecoder(t reflect.Type) valueDecoder {
	switch t {
	case reflect.TypeFor[json.RawMessage]():
		return decodeRaw
	case reflect.TypeFor[jsonText]():
		return decodeText
	case reflect.TypeFor[jsonValue]():
		return decodeValue
	}
	switch t.Kind() {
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

func decodeRaw(x *jsonIndex, at int, v reflect.Value) bool {
	v.SetBytes(x.raw(at))
	return true
}

func decodeText(x *jsonIndex, at int, v reflect.Value) bool {
	switch x.kind(at) {
	case '"':
		*v.Addr().Interface().(*jsonText) = jsonText{index: x, at: at}
		return true
	case 'n':
		return true
	}
	return false
}

func decodeValue(x *jsonIndex, at int, v reflect.Value) bool {
	*v.Addr().Interface().(*jsonValue) = jsonValue{index: x, at: at}
	return true
}

func decodeBool(x *jsonIndex, at int, v reflect.Value) bool {
	switch x.kind(at) {
	case 't':
		v.SetBool(true)
	case 'f':
		v.SetBool(false)
	case 'n':
	default:
		return false
	}
	return true
}

func decodeInt64(x *jsonIndex, at int, v reflect.Value) bool {
	if x.kind(at) == 'n' {
		return true
	}
	number, err := strconv.ParseInt(string(x.raw(at)), 10, 64)
	if err != nil {
		return false
	}
	v.SetInt(number)
	return true
}

func pointerDecoder(elem reflect.Type) valueDecoder {
	decode := decoderFor(elem)
	return func(x *jsonIndex, at int, v reflect.Value) bool {
		if x.kind(at) == 'n' {
			v.SetZero()
			return true
		}
		if v.IsNil() {
			v.Set(reflect.New(elem))
		}
		return decode(x, at, v.Elem())
	}
}

// sliceDecoder decodes over the elements a slice already holds, including
// those past its length, because a repeated member merges into them.
func sliceDecoder(t reflect.Type) valueDecoder {
	decode := decoderFor(t.Elem())
	empty := reflect.MakeSlice(t, 0, 0)
	return func(x *jsonIndex, at int, v reflect.Value) bool {
		switch x.kind(at) {
		case '[':
		case 'n':
			v.SetZero()
			return true
		default:
			return false
		}
		end := x.node(at).next
		element := at + 1
		if element == end {
			v.Set(empty)
			return true
		}
		length := 0
		for ; element < end; element = x.node(element).next {
			if length == v.Len() {
				v.Grow(1)
				v.SetLen(v.Cap())
			}
			if !decode(x, element, v.Index(length)) {
				return false
			}
			length++
		}
		v.SetLen(length)
		return true
	}
}

// structDecoder decodes objects into one struct type. The names of its fields
// are unique under case folding, so at most one field matches a member.
type structDecoder struct {
	fields []structField
	// nameBits is the union of the nameBit of every field name.
	nameBits uint64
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
		if name == "" || strings.ContainsAny(name, ",-") || s.field([]byte(name), true) != nil {
			panic(fmt.Sprintf("field %s of %v needs a json tag that holds only a distinct name", field.Name, t))
		}
		s.fields = append(s.fields, structField{decode: decoderFor(field.Type), index: field.Index, name: []byte(name)})
		s.nameBits |= nameBit([]byte(name))
	}
	return s
}

// nameBit maps an ASCII name to one bit that does not depend on its case.
func nameBit(name []byte) uint64 {
	if len(name) == 0 {
		return 0
	}
	return 1 << ((len(name) + 7*int(name[0]|0x20)) % 64)
}

// field returns the field that a member name matches, or nil. A plain name is
// ASCII, so only a field name of the same length can match it.
func (s *structDecoder) field(name []byte, plain bool) *structField {
	if plain && s.nameBits&nameBit(name) == 0 {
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

func (s *structDecoder) decode(x *jsonIndex, at int, v reflect.Value) bool {
	switch x.kind(at) {
	case '{':
	case 'n':
		return true
	default:
		return false
	}
	end := x.node(at).next
	for name := at + 1; name < end; {
		value := name + 1
		plain := !x.node(name).escaped && !x.node(name).unicode
		field := s.field(x.decodeString(name, &x.scratch), plain)
		if field != nil && !field.decode(x, value, v.FieldByIndex(field.index)) {
			return false
		}
		name = x.node(value).next
	}
	return true
}
