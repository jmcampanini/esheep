package session

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// decodeRecord decodes a line as the adapters do.
func decodeRecord(data []byte, dst any) bool {
	return new(jsonIndex).parse(data).decode(dst)
}

// decodeReference is the encoding/json/v2 decoder that decodeRecord must agree
// with. It decodes into the referenceType of a destination.
func decodeReference(data []byte, dst any) error {
	return jsonv2.Unmarshal(data, dst, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false))
}

// referenceType returns t with a string for every jsonText and a
// json.RawMessage for every jsonValue in it.
func referenceType(t reflect.Type) reflect.Type {
	switch t {
	case reflect.TypeFor[jsonText]():
		return reflect.TypeFor[string]()
	case reflect.TypeFor[jsonValue]():
		return reflect.TypeFor[json.RawMessage]()
	case reflect.TypeFor[json.RawMessage]():
		return t
	}
	switch t.Kind() {
	case reflect.Pointer:
		return reflect.PointerTo(referenceType(t.Elem()))
	case reflect.Slice:
		return reflect.SliceOf(referenceType(t.Elem()))
	case reflect.Struct:
		var fields []reflect.StructField
		for _, field := range reflect.VisibleFields(t) {
			if !field.Anonymous {
				fields = append(fields, reflect.StructField{Name: field.Name, Type: referenceType(field.Type), Tag: field.Tag})
			}
		}
		return reflect.StructOf(fields)
	}
	return t
}

// resolved returns v as its referenceType, with every text decoded. It passes
// each value that v refers to on to visit.
func resolved(t *testing.T, v reflect.Value, visit func(jsonValue)) reflect.Value {
	t.Helper()
	out := reflect.New(referenceType(v.Type())).Elem()
	switch value := v.Interface().(type) {
	case jsonText:
		text := value.String()
		if string(value.decode()) != text || value.empty() != (text == "") {
			t.Fatalf("text %q decodes to %q, empty %v", text, value.decode(), value.empty())
		}
		out.SetString(text)
		return out
	case jsonValue:
		if value.present() {
			visit(value)
			out.SetBytes(value.raw())
		}
		return out
	}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			out.Set(resolved(t, v.Elem(), visit).Addr())
		}
	case reflect.Slice:
		if v.Type() == out.Type() {
			return v
		}
		if v.IsNil() {
			return out
		}
		out.Set(reflect.MakeSlice(out.Type(), 0, v.Len()))
		for i := range v.Len() {
			out.Set(reflect.Append(out, resolved(t, v.Index(i), visit)))
		}
	case reflect.Struct:
		for _, field := range reflect.VisibleFields(v.Type()) {
			if !field.Anonymous {
				out.FieldByName(field.Name).Set(resolved(t, v.FieldByIndex(field.Index), visit))
			}
		}
	default:
		out.Set(v)
	}
	return out
}

// recordTypes are the types that the adapters decode records into.
var recordTypes = []reflect.Type{
	reflect.TypeFor[[]claudeContentItem](),
	reflect.TypeFor[[]textBlock](),
	reflect.TypeFor[claudeAssistantMessage](),
	reflect.TypeFor[claudeEnvelope](),
	reflect.TypeFor[claudeMetaRecord](),
	reflect.TypeFor[claudeSandboxArgs](),
	reflect.TypeFor[claudeUserMessage](),
	reflect.TypeFor[codexEnvelope](),
	reflect.TypeFor[codexEvent](),
	reflect.TypeFor[codexResponseItem](),
	reflect.TypeFor[codexSandboxArgs](),
	reflect.TypeFor[codexSessionMeta](),
	reflect.TypeFor[codexWorkspace](),
	reflect.TypeFor[coworkEnvelope](),
	reflect.TypeFor[piEnvelope](),
	reflect.TypeFor[piMessage](),
	reflect.TypeFor[piMetaRecord](),
}

func checkAgainstReference(t *testing.T, data []byte) {
	t.Helper()
	checkValue(t, new(jsonIndex).parse(data), data, make(map[int]bool))
}

// checkValue decodes a value into every type, and does the same with each value
// that the results refer to. The nodes in seen are checked already.
func checkValue(t *testing.T, value jsonValue, data []byte, seen map[int]bool) {
	t.Helper()
	var nested []jsonValue
	for _, recordType := range recordTypes {
		got, want := reflect.New(recordType), reflect.New(referenceType(recordType))
		fits, err := value.decode(got.Interface()), decodeReference(data, want.Interface())
		if fits != (err == nil) {
			t.Fatalf("%v: fits %v, reference error %v\nrecord: %.300q", recordType, fits, err, data)
		}
		if !fits {
			continue
		}
		result := resolved(t, got.Elem(), func(v jsonValue) {
			if !seen[v.at] {
				seen[v.at] = true
				nested = append(nested, v)
			}
		})
		if !reflect.DeepEqual(result.Interface(), want.Elem().Interface()) {
			t.Fatalf("%v:\n     got %+v\nreference %+v\nrecord: %.300q", recordType, result, want.Elem(), data)
		}
	}
	for _, v := range nested {
		var line bytes.Buffer
		if err := json.Compact(&line, v.raw()); err != nil || !bytes.Equal(jsonLine(v).decode(), line.Bytes()) {
			t.Fatalf("line %.300q, reference %.300q, %v", jsonLine(v).decode(), line.Bytes(), err)
		}
		checkValue(t, v, v.raw(), seen)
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
			if fits := decodeRecord([]byte(test.data), new(claudeEnvelope)); fits == test.reject {
				t.Errorf("decoded %v, want rejection %v", fits, test.reject)
			}
			checkAgainstReference(t, []byte(test.data))
		})
	}
}

// recorded returns a resolved value with every struct as a map from member names
// to the fields that are not zero.
func recorded(v reflect.Value) any {
	switch v.Kind() {
	case reflect.Pointer:
		return recorded(v.Elem())
	case reflect.Struct:
		members := make(map[string]any)
		for field, value := range v.Fields() {
			if !value.IsZero() {
				members[field.Tag.Get("json")] = recorded(value)
			}
		}
		return members
	case reflect.Slice:
		if raw, ok := v.Interface().(json.RawMessage); ok {
			return string(raw)
		}
		elements := make([]any, v.Len())
		for i := range elements {
			elements[i] = recorded(v.Index(i))
		}
		return elements
	}
	return v.Interface()
}

func TestDecodeRecordValues(t *testing.T) {
	type members = map[string]any
	type elements = []any
	for _, test := range []struct {
		name string
		data string
		into any
		want any
	}{
		{"names match without regard to case", `{"TYPE":"user","IsMeta":true}`, new(claudeEnvelope), members{"type": "user", "isMeta": true}},
		{"names match Unicode case folds", `{"timeſtamp":"now"}`, new(claudeEnvelope), members{"timestamp": "now"}},
		{"names match after decoding escapes", `{"\u0074ype":"user"}`, new(claudeEnvelope), members{"type": "user"}},
		{"names keep underscores", `{"is_meta":true,"isMeta_":true}`, new(claudeEnvelope), members{}},
		{"promoted fields", `{"origin":{"kind":"human"},"parent_tool_use_id":"a","isMeta":true}`, new(coworkEnvelope),
			members{"origin": `{"kind":"human"}`, "parent_tool_use_id": "a", "isMeta": true}},
		{"texts that differ only in the middle", `{"type":"identical-a-identical","timestamp":"identical-b-identical"}`, new(claudeEnvelope),
			members{"type": "identical-a-identical", "timestamp": "identical-b-identical"}},
		{"last scalar wins", `{"type":"user","type":"assistant","Type":"system"}`, new(claudeEnvelope), members{"type": "system"}},
		{"last value wins", `{"message":{"content":"a"},"message":{}}`, new(claudeEnvelope), members{"message": `{}`}},
		{"null keeps an earlier scalar", `{"type":"user","type":null,"isMeta":true,"isMeta":null}`, new(claudeEnvelope), members{"type": "user", "isMeta": true}},
		{"repeated objects merge", `{"item":{"id":"a","status":"failed"},"item":{"id":"b"},"item":null}`, new(codexEvent), members{"item": members{"id": "b", "status": "failed"}}},
		{"repeated arrays merge by position", `{"content":[{"id":"a","text":"a"},{"id":"b"}],"content":[{"id":"c"}]}`, new(claudeAssistantMessage),
			members{"content": elements{members{"id": "c", "text": "a"}}}},
		{"elements dropped by a shorter repeat return", `{"content":[{"id":"a"},{"id":"b"}],"content":[{}],"content":[{},{}]}`, new(claudeAssistantMessage),
			members{"content": elements{members{"id": "a"}, members{"id": "b"}}}},
		{"empty array clears", `{"workspace_roots":["a"],"workspace_roots":[]}`, new(codexWorkspace), members{"workspace_roots": elements{}}},
		{"null array clears", `{"workspace_roots":["a"],"workspace_roots":null}`, new(codexWorkspace), members{}},
		{"null element", `{"workspace_roots":["a",null]}`, new(codexWorkspace), members{"workspace_roots": elements{"a", ""}}},
		{"null pointer clears", `{"item":{"error":{"message":"a"},"error":null}}`, new(codexEvent), members{}},
		{"raw values keep their spelling", `{"payload": { "a" : [1.0, "\u0061"] } ,"type":"x"}`, new(codexEnvelope), members{"type": "x", "payload": `{ "a" : [1.0, "\u0061"] }`}},
		{"raw null", `{"payload":null}`, new(codexEnvelope), members{"payload": `null`}},
		{"integers", `{"started_at_ms":-0,"completed_at_ms":9223372036854775807}`, new(codexEvent), members{"completed_at_ms": int64(9223372036854775807)}},
		{"escapes", `{"message":"\"\\\/\b\f\n\r\t\u0000\u00e9\uFFFD plain text after \ud83d\ude80"}`, new(codexEvent), members{"message": "\"\\/\b\f\n\r\t\x00é\ufffd plain text after 🚀"}},
		{"unpaired surrogates", `{"message":"\ud83d|\ude80|\ud83d\n|\ud83d\u0041|\ud83d\ud83d\ude80"}`, new(codexEvent), members{"message": "\ufffd|\ufffd|\ufffd\n|\ufffdA|\ufffd🚀"}},
		{"invalid UTF-8", "{\"message\":\"a\xff\xe6\x97b \xc0\xaf\\n\xed\xa0\x80\"}", new(codexEvent), members{"message": "a\ufffd\ufffd\ufffdb \ufffd\ufffd\n\ufffd\ufffd\ufffd"}},
		{"invalid UTF-8 in a name", "{\"type\xff\":\"a\",\"type\":\"b\"}", new(claudeEnvelope), members{"type": "b"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if !decodeRecord([]byte(test.data), test.into) {
				t.Fatal("the record does not fit")
			}
			if got := recorded(resolved(t, reflect.ValueOf(test.into).Elem(), func(jsonValue) {})); !reflect.DeepEqual(got, test.want) {
				t.Errorf("got %+v\nwant %+v", got, test.want)
			}
			checkAgainstReference(t, []byte(test.data))
		})
	}
}

func TestDecodeRecordRejectsIntegersItCannotHold(t *testing.T) {
	for _, number := range []string{"1.5", "1e3", "9223372036854775808", "-9223372036854775809", `"1"`, "true"} {
		data := []byte(`{"started_at_ms":` + number + `}`)
		if decodeRecord(data, new(codexEvent)) {
			t.Errorf("decoded %s, want an error", number)
		}
		checkAgainstReference(t, data)
	}
}

func TestIndexingManySmallValuesAllocatesInProportionToTheLine(t *testing.T) {
	const values = 1 << 18
	line := []byte("[" + strings.Repeat("0,", values-1) + "0]")
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	array := new(jsonIndex).parse(line)
	runtime.ReadMemStats(&after)

	const mostPerByte = 24
	if perByte := (after.TotalAlloc - before.TotalAlloc) / uint64(len(line)); perByte > mostPerByte {
		t.Errorf("indexing allocated %d bytes per byte of the line, want at most %d", perByte, mostPerByte)
	}
	if !array.present() {
		t.Fatal("the line did not parse")
	}
	found := 0
	for element := range array.elements() {
		if string(element.raw()) != "0" {
			t.Fatalf("element %d = %s, want 0", found, element.raw())
		}
		found++
	}
	if found != values {
		t.Errorf("found %d elements, want %d", found, values)
	}
}

func TestEventsOutliveTheirRecords(t *testing.T) {
	base := t.TempDir()
	roots := Roots{Claude: filepath.Join(base, "claude"), CodexSessions: filepath.Join(base, "codex"), Pi: filepath.Join(base, "pi")}
	writeTranscript(t, filepath.Join(roots.Claude, "project", "claude.jsonl"), time.Now(),
		`{"type":"user","message":{"content":"ask\tone"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"call-\u0061","name":"Re\u0061d","input":{ "path":"a\tb"}},{"type":"text","text":"say\tone"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call-a","content":[{"text":"out\tone"},{"text":"out\ttwo"}]}]}}`,
		`{"type":"user","message":{"content":"ASK\tTWO"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"CALL-\u0042","name":"Wr\u0069te","input":{ "path":"A\tB"}},{"type":"text","text":"SAY\tTWO"}]}}`)
	writeTranscript(t, filepath.Join(roots.CodexSessions, "codex.jsonl"), time.Now(),
		`{"type":"session_meta","payload":{"id":"codex"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"text":"say\tone"},{"text":"say\ttwo"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call","call_id":"call-\u0061","name":"re\u0061d","arguments":"{\"path\":\"a\"}"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call-a","output":"out\tone"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"text":"SAY\tONE"},{"text":"SAY\tTWO"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call","call_id":"CALL-\u0042","name":"wr\u0069te","arguments":"{\"path\":\"B\"}"}}`)
	writeTranscript(t, filepath.Join(roots.Pi, "project", "pi.jsonl"), time.Now(),
		`{"type":"session","id":"pi"}`,
		`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"say\tone"},{"type":"toolCall","id":"call-\u0061","name":"re\u0061d","arguments":{ "path":"a\tb"}}]}}`,
		`{"type":"message","message":{"role":"toolResult","toolCallId":"call-\u0061","toolName":"re\u0061d","content":[{"text":"out\tone"},{"text":"out\ttwo"}]}}`,
		`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"SAY\tTWO"},{"type":"toolCall","id":"CALL-\u0042","name":"wr\u0069te","arguments":{ "path":"A\tB"}}]}}`)
	for id, want := range map[string][]string{
		"claude": {
			"||ask\tone", `call-a|Read|{"path":"a\tb"}`, "||say\tone", "call-a|Read|out\tone\nout\ttwo",
			"||ASK\tTWO", `CALL-B|Write|{"path":"A\tB"}`, "||SAY\tTWO",
		},
		"codex": {
			"||say\tone\nsay\ttwo", `call-a|read|{"path":"a"}`, "call-a|read|out\tone", "||SAY\tONE\nSAY\tTWO", `CALL-B|write|{"path":"B"}`,
		},
		"pi": {
			"||say\tone", `call-a|read|{"path":"a\tb"}`, "call-a|read|out\tone\nout\ttwo", "||SAY\tTWO", `CALL-B|write|{"path":"A\tB"}`,
		},
	} {
		t.Run(id, func(t *testing.T) {
			report := readEvents(t, roots, ReadQuery{ID: id})

			var got []string
			for _, e := range report.Events {
				got = append(got, e.CallID+"|"+e.Tool+"|"+e.Text)
			}
			if !slices.Equal(got, want) {
				t.Errorf("events = %q\nwant %q", got, want)
			}
		})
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
				if !decodeRecord(data, new(claudeEnvelope)) {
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
		switch t = referenceType(t); t.Kind() {
		case reflect.Pointer, reflect.Slice:
			visit(t.Elem())
		case reflect.Struct:
			for field := range t.Fields() {
				names = append(names, field.Tag.Get("json"))
				visit(field.Type)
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
