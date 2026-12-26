package session

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// benchmarkPhrases says in how many of 100,000 short and long lines each phrase
// is planted, after the rates of real words. Chance adds the other hits of
// "risk".
var benchmarkPhrases = []struct {
	phrase      string
	short, long int
}{
	{"assistant", 44700, 97700},
	{"timeout", 5700, 12000},
	{"risk", 2100, 0},
	{"refused", 2100, 10300},
	{"git push", 230, 3000},
	{"Permission denied", 130, 1100},
	{"kubernetes", 21, 110},
}

var benchmarkPatterns = []struct{ name, pattern string }{
	{"no match", "zygomorphic"},
	{"rare word", "kubernetes"},
	{"error phrase", "permission denied"},
	{"typical word", "timeout"},
	{"very common word", "assistant"},
	{"short word", "risk"},
	{"two letters", "ss"},
	{"alternation", "deadlock|refused|timeout"},
	{"common last branch", "kubernetes|refused|assistant"},
	{"word boundary", `\bgit push\b`},
	{"inner literal", `[a-z]+ permission denied`},
	{"common inner literal", `[a-z]*risk`},
	{"false candidates", `[a-z]+\.go:[0-9]+`},
	{"no literal", `\b[0-9a-f]{40}\b`},
}

// benchmarkHeader has what discovery looks for, so that it reads no further.
const benchmarkHeader = `{"type":"user","timestamp":"2026-11-20T10:00:00Z","cwd":"/work","customTitle":"Benchmark","message":{"role":"user","content":"start"}}
{"type":"assistant","timestamp":"2026-11-20T10:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"started"}]}}
`

// A lineShape gives the length of each line of a benchmark transcript.
type lineShape func(number int) int

// The factor 97 visits the groups of a length table evenly.
func shortLines(number int) int { return shortLineBytes[number*97%len(shortLineBytes)] }

func longLines(number int) int { return longLineBytes[number*97%len(longLineBytes)] }

func longestLines(int) int { return longestLineBytes }

func allLines(number int) int {
	if number*longLinesPer10000%10000 < longLinesPer10000 {
		return longLines(number * longLinesPer10000 / 10000)
	}
	return shortLines(number)
}

// benchmarkTranscript returns a session whose lines follow the transcript
// model.
func benchmarkTranscript(size int, shape lineShape) []byte {
	random := rand.New(rand.NewPCG(1, 2))
	transcript := []byte(benchmarkHeader)
	short, long := 0, 0
	for number := 0; len(transcript) < size; number++ {
		length := shape(number)
		text, base64, planted := length, 0, " "
		if length < longLineMinBytes {
			for _, p := range benchmarkPhrases {
				if (short*p.short+50000)%100000 < p.short {
					planted += p.phrase + " "
				}
			}
			short++
		} else {
			text, base64 = longLineLeadBytes, length*longLineBase64Percent/100
			for _, p := range benchmarkPhrases {
				if (long*p.long+50000)%100000 < p.long {
					planted += p.phrase + " "
				}
			}
			long++
		}
		place := random.IntN(text)
		transcript = appendModelText(append(transcript, '{'), random, place)
		transcript = appendModelText(append(transcript, planted...), random, text-place)
		for range base64 {
			transcript = append(transcript, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"[random.IntN(64)])
		}
		transcript = append(appendModelText(transcript, random, length-text-base64), '\n')
	}
	return transcript
}

func appendModelText(text []byte, random *rand.Rand, length int) []byte {
	last := min(text[len(text)-1], 0x7f)
	for end := len(text) + length; len(text) < end; {
		if last != 0x7f && random.IntN(65536) < nonASCIIEntriesPer65536 {
			last = 0x7f
		} else {
			last = shortLineSuccessors[last-0x20][random.IntN(128)]
		}
		if last == 0x7f {
			text = append(text, string(nonASCIICharacters[random.IntN(len(nonASCIICharacters))])...)
		} else {
			text = append(text, last)
		}
	}
	return text
}

// benchmarkEvents returns a session whose texts are the lines of raw read as
// the JSON they imitate: escapes are undone and other quotes dropped. Every
// third text is a tool call's input.
func benchmarkEvents(b *testing.B, raw []byte) []byte {
	b.Helper()
	decode := strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\"`, `"`, `\\`, `\`, `\`, "", `"`, "")
	events := []byte(benchmarkHeader)
	number := 0
	for line := range bytes.Lines(raw[len(benchmarkHeader):]) {
		text, err := jsontext.AppendQuote(nil, decode.Replace(string(bytes.TrimSpace(line))))
		if err != nil {
			b.Fatal(err)
		}
		events = append(events, `{"type":"assistant","timestamp":"2026-11-20T10:00:05Z","message":{"role":"assistant","content":[`...)
		if number%3 == 0 {
			events = fmt.Appendf(events, `{"type":"tool_use","id":"toolu_%d","name":"Bash","input":{"command":%s}}]}}`+"\n", number, text)
		} else {
			events = fmt.Appendf(events, `{"type":"text","text":%s}]}}`+"\n", text)
		}
		number++
	}
	return events
}

func benchmarkQuery(b *testing.B, pattern string, raw bool) SearchQuery {
	b.Helper()
	_, query, err := ResolveSearch(RequestFilter{ArchiveState: "all"}, RequestQuery{Pattern: pattern, Raw: raw})
	if err != nil {
		b.Fatal(err)
	}
	return query
}

func BenchmarkSearch(b *testing.B) {
	for _, shape := range []struct {
		name       string
		raw        bool
		transcript []byte
	}{
		{"raw", true, benchmarkTranscript(32<<20, allLines)},
		{"raw short lines", true, benchmarkTranscript(16<<20, shortLines)},
		{"raw long lines", true, benchmarkTranscript(32<<20, longLines)},
		{"raw longest lines", true, benchmarkTranscript(16<<20, longestLines)},
		{"events", false, benchmarkEvents(b, benchmarkTranscript(8<<20, shortLines))},
	} {
		root := b.TempDir()
		if err := os.WriteFile(filepath.Join(root, "session.jsonl"), shape.transcript, 0o644); err != nil {
			b.Fatal(err)
		}
		for _, test := range benchmarkPatterns {
			b.Run(shape.name+"/"+test.name, func(b *testing.B) {
				query := benchmarkQuery(b, test.pattern, shape.raw)
				b.SetBytes(int64(len(shape.transcript)))
				b.ReportAllocs()
				for b.Loop() {
					if report := Search(b.Context(), Roots{Claude: root}, Filter{}, query); !report.Complete || len(report.Diagnostics) != 0 {
						b.Fatal(report.Diagnostics)
					}
				}
			})
		}
	}
}

func BenchmarkNeedle(b *testing.B) {
	transcript := benchmarkTranscript(32<<20, allLines)
	lines := bytes.Split(transcript, []byte("\n"))
	for _, test := range benchmarkPatterns {
		query := benchmarkQuery(b, test.pattern, true)
		for _, matcher := range []struct {
			name   string
			needle *needle
		}{{"regexp", nil}, {"needle", newNeedle(query.Pattern)}} {
			b.Run(test.name+"/"+matcher.name, func(b *testing.B) {
				b.SetBytes(int64(len(transcript)))
				b.ReportAllocs()
				for b.Loop() {
					for _, line := range lines {
						matcher.needle.findIndex(query.Pattern, line)
					}
				}
			})
		}
	}
}
