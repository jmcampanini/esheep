package session

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// decodeReference is the encoding/json/v2 decoder that decodeRecord must agree
// with. The UnmarshalJSONFrom methods below complete it.
func decodeReference(data []byte, dst any) error {
	return jsonv2.Unmarshal(data, dst, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false))
}

func (m *messageField[T]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	return decodeNestedReference(dec, '{', &m.value)
}

func (s *recordedString) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() != '"' {
		return jsonv2.UnmarshalDecode(dec, new(string))
	}
	value, err := dec.ReadValue()
	*s = recordedString(value.Clone())
	return err
}

func (c *textOrBlocks[T]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	*c = textOrBlocks[T]{occurrences: c.occurrences + 1}
	if dec.PeekKind() == '"' {
		return jsonv2.UnmarshalDecode(dec, &c.text)
	}
	return decodeNestedReference(dec, '[', &c.blocks)
}

func decodeNestedReference[T any](dec *jsontext.Decoder, kind jsontext.Kind, dst *T) error {
	var zero T
	*dst = zero
	if dec.PeekKind() != kind {
		return dec.SkipValue()
	}
	depth := dec.StackDepth()
	if err := jsonv2.UnmarshalDecode(dec, dst); err != nil {
		if _, ok := errors.AsType[*jsonv2.SemanticError](err); !ok {
			return err
		}
		*dst = zero
		for dec.StackDepth() > depth {
			if _, err := dec.ReadToken(); err != nil {
				return err
			}
		}
	}
	return nil
}

// recordTypes are the types that the adapters pass to decodeRecord.
var recordTypes = []reflect.Type{
	reflect.TypeFor[claudeEnvelope](),
	reflect.TypeFor[claudeMetaRecord](),
	reflect.TypeFor[claudeRepeatedContent](),
	reflect.TypeFor[codexEnvelope](),
	reflect.TypeFor[codexEvent](),
	reflect.TypeFor[codexResponseItem](),
	reflect.TypeFor[codexSessionMeta](),
	reflect.TypeFor[codexWorkspace](),
	reflect.TypeFor[coworkEnvelope](),
	reflect.TypeFor[piEnvelope](),
	reflect.TypeFor[piMetaRecord](),
}

func checkAgainstReference(t *testing.T, data []byte) {
	t.Helper()
	for _, recordType := range recordTypes {
		got, want := reflect.New(recordType), reflect.New(recordType)
		gotErr, wantErr := decodeRecord(data, got.Interface()), decodeReference(data, want.Interface())
		if (gotErr == nil) != (wantErr == nil) {
			t.Fatalf("%v: error %v, reference %v\nrecord: %.300q", recordType, gotErr, wantErr, data)
		}
		if gotErr == nil && !reflect.DeepEqual(got.Interface(), want.Interface()) {
			t.Fatalf("%v:\n     got %+v\nreference %+v\nrecord: %.300q", recordType, got, want, data)
		}
	}
}

func TestDecodeRecordRejectsInvalidRecords(t *testing.T) {
	nested := func(depth int) string {
		return strings.Repeat(`{"message":[`, depth/2) + strings.Repeat(`]}`, depth/2)
	}
	for _, test := range []struct {
		name   string
		data   string
		reject bool
	}{
		{"empty", "", true},
		{"only whitespace", " \t\r\n", true},
		{"surrounding whitespace", " \t\r\n{ \"type\" : \"user\" , \"message\" : { } } \r\n", false},
		{"other whitespace", "{\v\"type\":\"user\"}", true},
		{"byte order mark", "\ufeff{}", true},
		{"trailing value", `{} {}`, true},
		{"trailing brace", `{}}`, true},
		{"truncated object", `{"type":"user"`, true},
		{"truncated string", `{"type":"user`, true},
		{"truncated escape", `{"type":"user\`, true},
		{"truncated unicode escape", `{"type":"user\u00`, true},
		{"missing colon", `{"type" "user"}`, true},
		{"missing comma", `{"type":"user" "message":{}}`, true},
		{"trailing comma", `{"type":"user",}`, true},
		{"trailing comma in array", `{"message":{"content":[{},]}}`, true},
		{"unquoted name", `{type:"user"}`, true},
		{"mismatched brackets", `{"other":[}]`, true},
		{"unknown escape", `{"other":"\x41"}`, true},
		{"bad hexadecimal", `{"other":"\u00g0"}`, true},
		{"raw control character", "{\"other\":\"a\nb\"}", true},
		{"raw control character past a word", "{\"other\":\"0123456789abcdef\x1f\"}", true},
		{"delete character", "{\"other\":\"\x7f\"}", false},
		{"misspelled literal", `{"other":nul}`, true},
		{"literal with a suffix", `{"other":truex}`, true},
		{"leading zero", `{"other":01}`, true},
		{"leading plus", `{"other":+1}`, true},
		{"bare minus", `{"other":-}`, true},
		{"bare fraction", `{"other":1.}`, true},
		{"bare exponent", `{"other":1e+}`, true},
		{"numbers", `{"other":[0,-0,1.50,-2E+3,4e-5,123456789012345678901234567890]}`, false},
		{"nesting at the limit", nested(10000), false},
		{"nesting past the limit", nested(10002), true},
		{"nesting past the limit in a skipped value", `{"other":` + nested(10000) + `}`, true},
		{"nesting at the limit after closed values", `{"message":{"content":[{"content":[{}]}]},"message":{"content":[{"type":7}]},"other":` + strings.Repeat("[", 9999) + strings.Repeat("]", 9999) + `}`, false},
		{"mistyped string field", `{"type":7}`, true},
		{"mistyped bool field", `{"isMeta":"true"}`, true},
		{"mistyped record", `[]`, true},
		{"null record", `null`, false},
		{"syntax error in a mistyped message", `{"message":[{"a":tru}]}`, true},
		{"syntax error after a mistyped block", `{"message":{"content":[{"type":7},{"a":]}]}}`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := decodeRecord([]byte(test.data), new(claudeEnvelope)); (err != nil) != test.reject {
				t.Errorf("error %v, want rejection %v", err, test.reject)
			}
			checkAgainstReference(t, []byte(test.data))
		})
	}
}

func TestDecodeRecordValues(t *testing.T) {
	message := func(content textOrBlocks[claudeContentItem]) claudeEnvelope {
		return claudeEnvelope{Message: messageField[claudeMessage]{value: claudeMessage{Content: content}}}
	}
	repeatedContent := func(items ...claudeContentItem) claudeRepeatedContent {
		var record claudeRepeatedContent
		record.Message.value.Content = items
		return record
	}
	for _, test := range []struct {
		name string
		data string
		want any
	}{
		{"names match without regard to case", `{"TYPE":"user","IsMeta":true}`, claudeEnvelope{Type: "user", IsMeta: true}},
		{"names match Unicode case folds", `{"timeſtamp":"now"}`, claudeEnvelope{Timestamp: "now"}},
		{"names match after decoding escapes", `{"\u0074ype":"user"}`, claudeEnvelope{Type: "user"}},
		{"names keep underscores", `{"is_meta":true,"isMeta_":true}`, claudeEnvelope{}},
		{"promoted fields", `{"origin":{"kind":"human"},"parent_tool_use_id":"a","isMeta":true}`,
			coworkEnvelope{ParentToolUseID: "a", claudeEnvelope: claudeEnvelope{IsMeta: true, claudeOriginMetadata: claudeOriginMetadata{Origin: json.RawMessage(`{"kind":"human"}`)}}}},
		{"last scalar wins", `{"type":"user","type":"assistant","Type":"system"}`, claudeEnvelope{Type: "system"}},
		{"null keeps an earlier scalar", `{"type":"user","type":null,"isMeta":true,"isMeta":null}`, claudeEnvelope{Type: "user", IsMeta: true}},
		{"repeated objects merge", `{"item":{"id":"a","status":"failed"},"item":{"id":"b"},"item":null}`, codexEvent{Item: codexItem{ID: "b", Status: "failed"}}},
		{"repeated messages replace", `{"message":{"content":"a"},"message":{}}`, claudeEnvelope{}},
		{"repeated content counts", `{"message":{"content":[{"id":"a"}],"content":"b"}}`, message(textOrBlocks[claudeContentItem]{occurrences: 2, text: recordedString(`"b"`)})},
		{"null keeps an earlier text", `{"message":"a","message":null}`, codexEvent{Message: recordedString(`"a"`)}},
		{"text keeps its spelling", "{\"input\":\"\\u0061\\/\xff\"}", codexResponseItem{Input: recordedString("\"\\u0061\\/\xff\"")}},
		{"repeated arrays merge by position", `{"message":{"content":[{"id":"a","text":"a"},{"id":"b"}],"content":[{"id":"c"}]}}`,
			repeatedContent(claudeContentItem{ID: "c", Text: recordedString(`"a"`)})},
		{"elements dropped by a shorter repeat return", `{"message":{"content":[{"id":"a"},{"id":"b"}],"content":[{}],"content":[{},{}]}}`,
			repeatedContent(claudeContentItem{ID: "a"}, claudeContentItem{ID: "b"})},
		{"empty array clears", `{"workspace_roots":["a"],"workspace_roots":[]}`, codexWorkspace{WorkspaceRoots: []string{}}},
		{"null array clears", `{"workspace_roots":["a"],"workspace_roots":null}`, codexWorkspace{}},
		{"null element", `{"workspace_roots":["a",null]}`, codexWorkspace{WorkspaceRoots: []string{"a", ""}}},
		{"null pointer clears", `{"error":{"message":"a"},"error":null}`, codexItem{}},
		{"mistyped message", `{"type":"user","message":"text"}`, claudeEnvelope{Type: "user"}},
		{"null message", `{"type":"user","message":null}`, claudeEnvelope{Type: "user"}},
		{"mistyped content", `{"type":"user","message":{"content":{"a":1}}}`, claudeEnvelope{Type: "user", Message: message(textOrBlocks[claudeContentItem]{occurrences: 1}).Message}},
		{"mistyped block discards its array", `{"type":"user","message":{"content":[{"type":"text"},{"type":[7,{}]}]}}`,
			claudeEnvelope{Type: "user", Message: message(textOrBlocks[claudeContentItem]{occurrences: 1}).Message}},
		{"mistyped inner block keeps outer blocks", `{"message":{"content":[{"id":"a","content":[{"text":7}]}]}}`,
			message(textOrBlocks[claudeContentItem]{occurrences: 1, blocks: []claudeContentItem{{ID: "a", Content: textOrBlocks[textBlock]{occurrences: 1}}}})},
		{"raw values keep their spelling", `{"payload": { "a" : [1.0, "\u0061"] } ,"type":"x"}`, codexEnvelope{Type: "x", Payload: json.RawMessage(`{ "a" : [1.0, "\u0061"] }`)}},
		{"raw null", `{"payload":null}`, codexEnvelope{Payload: json.RawMessage(`null`)}},
		{"integers", `{"started_at_ms":-0,"completed_at_ms":9223372036854775807}`, codexEvent{CompletedAtMS: 9223372036854775807}},
		{"escapes", `{"type":"\"\\\/\b\f\n\r\t\u0000\u00e9\uFFFD plain text after \ud83d\ude80"}`, claudeEnvelope{Type: "\"\\/\b\f\n\r\t\x00é\ufffd plain text after 🚀"}},
		{"unpaired surrogates", `{"type":"\ud83d|\ude80|\ud83d\n|\ud83d\u0041|\ud83d\ud83d\ude80"}`, claudeEnvelope{Type: "\ufffd|\ufffd|\ufffd\n|\ufffdA|\ufffd🚀"}},
		{"invalid UTF-8", "{\"type\":\"a\xff\xe6\x97b \xc0\xaf\\n\xed\xa0\x80\"}", claudeEnvelope{Type: "a\ufffd\ufffd\ufffdb \ufffd\ufffd\n\ufffd\ufffd\ufffd"}},
		{"invalid UTF-8 in a name", "{\"type\xff\":\"a\",\"type\":\"b\"}", claudeEnvelope{Type: "b"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := reflect.New(reflect.TypeOf(test.want))
			if err := decodeRecord([]byte(test.data), got.Interface()); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Elem().Interface(), test.want) {
				t.Errorf("got %+v\nwant %+v", got.Elem(), test.want)
			}
			checkAgainstReference(t, []byte(test.data))
		})
	}
}

func TestDecodeRecordRejectsIntegersItCannotHold(t *testing.T) {
	for _, number := range []string{"1.5", "1e3", "9223372036854775808", "-9223372036854775809", `"1"`, "true"} {
		data := []byte(`{"started_at_ms":` + number + `}`)
		if decodeRecord(data, new(codexEvent)) == nil {
			t.Errorf("decoded %s, want an error", number)
		}
		checkAgainstReference(t, data)
	}
}

func TestDecodedTextOutlivesItsRecord(t *testing.T) {
	data := []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"path":"plan.md"}},{"type":"text","text":"line one\nline two"}]}}`)
	var envelope claudeEnvelope
	if err := decodeRecord(data, &envelope); err != nil {
		t.Fatal(err)
	}
	type decoded struct{ text, tool string }
	var events []decoded
	envelope.events(data, event{}, make(claudeCalls), func(e event) bool {
		events = append(events, decoded{e.text.String(), e.tool})
		return true
	})
	clear(data)
	if err := decodeRecord([]byte(`{"message":{"content":"other\ntext"}}`), new(claudeEnvelope)); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].text != `{"path":"plan.md"}` || events[0].tool != "Read" || events[1].text != "line one\nline two" {
		t.Errorf("events after their record was overwritten = %+v", events)
	}
}

func TestDecodeRecordMatchesReferenceOnSyntheticRecords(t *testing.T) {
	for seed, shape := range recordShapes() {
		for _, size := range shape.sizes {
			data := []byte(shape.build(newSyntheticSource(uint64(seed)), size))
			if err := shape.decode(data); err != nil {
				t.Fatalf("%s/%s: %v", shape.harness, shape.name, err)
			}
			checkAgainstReference(t, data)
			var envelope codexEnvelope
			if decodeRecord(data, &envelope) == nil && envelope.Payload != nil {
				checkAgainstReference(t, envelope.Payload)
			}
		}
	}
}

func TestDecodeRecordMatchesReferenceOnGeneratedRecords(t *testing.T) {
	const chunks, chunkRecords = 20, 1000
	for chunk := range uint64(chunks) {
		t.Run(fmt.Sprint(chunk), func(t *testing.T) {
			t.Parallel()
			rejected := 0
			for i := range uint64(chunkRecords) {
				g := recordGenerator{rand.New(rand.NewPCG(chunk*chunkRecords+i, 0))}
				data := g.record()
				checkAgainstReference(t, data)
				if decodeRecord(data, new(claudeEnvelope)) != nil {
					rejected++
				}
			}
			if rejected < chunkRecords/10 || rejected > chunkRecords*9/10 {
				t.Errorf("%d of %d generated records failed, want a mix", rejected, chunkRecords)
			}
		})
	}
}

func FuzzDecodeRecord(f *testing.F) {
	for _, shape := range recordShapes() {
		if size := shape.sizes[0]; size < 10_000 {
			f.Add([]byte(shape.build(newSyntheticSource(1), size)))
		}
	}
	for seed := range uint64(200) {
		g := recordGenerator{rand.New(rand.NewPCG(seed, 1))}
		f.Add(g.record())
	}
	f.Fuzz(checkAgainstReference)
}

// recordGenerator writes records whose members mostly name destination fields
// but whose values often do not fit them, and corrupts some of the results.
type recordGenerator struct {
	*rand.Rand
}

func (g recordGenerator) record() []byte {
	data := []byte(g.object(0))
	if g.IntN(4) == 0 {
		switch at := g.IntN(len(data)); g.IntN(4) {
		case 0:
			data = data[:at]
		case 1:
			data[at] = byte(g.IntN(256))
		case 2:
			data = slices.Insert(data, at, g.pick(`"`, `\`, `,`, `:`, `{`, `]`, "\x00", "\xff", ` `, `0`)[0])
		case 3:
			data = slices.Delete(data, at, min(len(data), at+1+g.IntN(4)))
		}
	}
	return data
}

func (g recordGenerator) pick(values ...string) string {
	return values[g.IntN(len(values))]
}

func (g recordGenerator) space() string {
	if g.IntN(8) != 0 {
		return ""
	}
	return g.pick(" ", "\t", "\r\n", "  ")
}

var generatedNames = sync.OnceValue(func() []string {
	var names []string
	var visit func(t reflect.Type)
	visit = func(t reflect.Type) {
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice:
			visit(t.Elem())
		case reflect.Struct:
			for _, field := range reflect.VisibleFields(t) {
				if name := field.Tag.Get("json"); name != "" {
					names = append(names, name)
				}
				if !field.Anonymous {
					visit(field.Type)
				}
			}
		}
	}
	for _, recordType := range recordTypes {
		visit(recordType)
	}
	slices.Sort(names)
	return slices.Compact(names)
})

func (g recordGenerator) name() string {
	names := generatedNames()
	name := names[g.IntN(len(names))]
	if g.IntN(3) == 0 {
		name = g.pick("message", "content", "item", "result", "output", "payload")
	}
	switch g.IntN(24) {
	case 0:
		name = strings.ToUpper(name)
	case 1:
		name = strings.ReplaceAll(strings.ReplaceAll(name, "s", "ſ"), "k", "\u212a")
	case 2:
		name += g.pick("_", "x", "\xff", `\u0000`)
	case 3:
		name = fmt.Sprintf(`\u%04x`, name[0]) + name[1:]
	case 4:
		return "other"
	}
	return name
}

func (g recordGenerator) object(depth int) string {
	var b strings.Builder
	b.WriteString("{" + g.space())
	for i := range g.IntN(7) {
		if i > 0 {
			b.WriteString("," + g.space())
		}
		b.WriteString(`"` + g.name() + `"` + g.space() + ":" + g.space() + g.value(depth+1) + g.space())
	}
	return b.String() + "}"
}

func (g recordGenerator) value(depth int) string {
	kind := g.IntN(20)
	switch {
	case kind < 5 && depth < 7:
		return g.object(depth)
	case kind < 9 && depth < 7:
		elements := make([]string, g.IntN(4))
		for i := range elements {
			if elements[i] = g.object(depth + 1); g.IntN(4) == 0 {
				elements[i] = g.value(depth + 1)
			}
		}
		return "[" + g.space() + strings.Join(elements, ","+g.space()) + g.space() + "]"
	case kind < 16:
		return g.text()
	case kind < 18:
		return g.pick("null", "true", "false")
	}
	return g.pick("0", "-1", "1795000000000", "1.5", "2e9", "-0", "9223372036854775808")
}

func (g recordGenerator) text() string {
	var b strings.Builder
	pieces := g.IntN(5)
	if g.IntN(10) == 0 {
		pieces = g.IntN(150)
	}
	for range pieces {
		b.WriteString(g.pick("a", "text", "0123456789abcdef", "é", "日本", "🚀", `\n`, `\"`, `\\`, `\/`, `\u0041`, `\u00E9`, `\ud83d\ude80`, `\ud83d`, `\ude80`, "\xff", "\xe6\x97", "\x7f"))
	}
	return `"` + b.String() + `"`
}
