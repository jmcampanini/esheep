package session

import (
	"fmt"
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
					if err := shape.decode(data); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkDecodeTranscript decodes mixed records, which defeats the branch
// prediction that decoding one record over and over enjoys.
func BenchmarkDecodeTranscript(b *testing.B) {
	for _, harness := range []string{"claude", "cowork", "codex", "pi"} {
		b.Run(harness, func(b *testing.B) {
			records := syntheticTranscript(harness, 1)
			size := 0
			for _, record := range records {
				size += len(record.data)
			}
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				for _, record := range records {
					if err := record.decode(record.data); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
