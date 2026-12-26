package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkDecodeRecord(b *testing.B) {
	for _, shape := range recordShapes() {
		for _, size := range shape.sizes[:min(2, len(shape.sizes))] {
			b.Run(fmt.Sprintf("%s/%s/%d", shape.harness, shape.name, size), func(b *testing.B) {
				data := []byte(shape.build(newSyntheticSource(1), size))
				b.SetBytes(int64(len(data)))
				b.ReportAllocs()
				for b.Loop() {
					if !shape.decode(data) {
						b.Fatal("the record does not fit")
					}
				}
			})
		}
	}
}

// BenchmarkScanTranscript scans mixed records, which defeats the branch
// prediction that decoding one record over and over enjoys. A scan costs less
// when the texts of its events go unread.
func BenchmarkScanTranscript(b *testing.B) {
	for _, test := range []struct {
		harness string
		adapter adapter
	}{
		{"claude", claudeAdapter{}},
		{"cowork", coworkAdapter{}},
		{"codex", codexAdapter{}},
		{"pi", piAdapter{}},
	} {
		transcript := strings.Join(syntheticTranscript(test.harness, 1), "\n")
		path := filepath.Join(b.TempDir(), "session.jsonl")
		if err := os.WriteFile(path, []byte(transcript), 0o644); err != nil {
			b.Fatal(err)
		}
		for _, texts := range []string{"unread", "read"} {
			b.Run(test.harness+"/"+texts, func(b *testing.B) {
				b.SetBytes(int64(len(transcript)))
				b.ReportAllocs()
				for b.Loop() {
					malformed, err := test.adapter.scan(path, func(e event) bool {
						if texts == "read" {
							e.text.decode()
						}
						return true
					})
					if malformed != 0 || err != nil {
						b.Fatal(malformed, err)
					}
				}
			})
		}
	}
}
