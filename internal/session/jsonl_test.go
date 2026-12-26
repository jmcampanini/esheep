package session

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestTranscriptLineBoundaries(t *testing.T) {
	const size = 64 * 1024
	want := []string{
		"", "a\rb", strings.Repeat("a", size-2), strings.Repeat("b", size-1),
		strings.Repeat("c", size), strings.Repeat("d", size+1),
		strings.Repeat("e", 2*size-2), strings.Repeat("f", 2*size-1),
		strings.Repeat("abc", size+1), strings.Repeat("0123456789", 210000), "after", "",
	}
	body := strings.Join(want, "\r\n")
	for _, compressed := range []bool{false, true} {
		t.Run(boolName(compressed, "zstd", "plain"), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lines.jsonl")
			if compressed {
				path += ".zst"
				writeCompressedTranscript(t, path, time.Now(), body)
			} else {
				writeTranscript(t, path, time.Now(), body)
			}

			count := 0
			err := forEachLine(path, func(line int, data []byte) bool {
				count++
				if line != count || line > len(want) || string(data) != want[line-1] {
					t.Fatalf("unexpected line %d (%d bytes) on visit %d", line, len(data), count)
				}
				return true
			})
			if err != nil || count != len(want) {
				t.Errorf("visited %d lines, error %v, want %d lines without error", count, err, len(want))
			}
		})
	}
}

func TestReadLinesAtEndOfInput(t *testing.T) {
	full := strings.Repeat("x", 64*1024)
	broken := func(data string) io.Reader {
		return io.MultiReader(strings.NewReader(data), iotest.ErrReader(io.ErrUnexpectedEOF))
	}
	wrapped := errors.Join(bufio.ErrBufferFull, io.ErrUnexpectedEOF)
	failed := iotest.DataErrReader(io.MultiReader(strings.NewReader("x"), iotest.ErrReader(wrapped)))
	for _, test := range []struct {
		name   string
		input  io.Reader
		stopAt int
		want   []string
		err    error
	}{
		{name: "empty", input: strings.NewReader("")},
		{name: "no newline", input: strings.NewReader("a\n\nb\r\r"), want: []string{"a", "", "b"}},
		{name: "exact buffer", input: strings.NewReader(full), want: []string{full}},
		{name: "two full buffers", input: strings.NewReader(full + full), want: []string{full + full}},
		{name: "partial buffer", input: strings.NewReader(full + "end"), want: []string{full + "end"}},
		{name: "error between lines", input: broken("a\n"), want: []string{"a"}, err: io.ErrUnexpectedEOF},
		{name: "error at boundary", input: broken(full), want: []string{full}, err: io.ErrUnexpectedEOF},
		{name: "error with data", input: iotest.DataErrReader(broken(full + "end")), want: []string{full + "end"}, err: io.ErrUnexpectedEOF},
		{name: "wrapped buffer error", input: io.LimitReader(failed, 1), want: []string{"x"}, err: wrapped},
		{name: "stop before next line", input: broken(full + "\nnext"), stopAt: 1, want: []string{full}},
		{name: "stop overrides error", input: broken(full), stopAt: 1, want: []string{full}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got []string
			err := readLines(test.input, func(line int, data []byte) bool {
				got = append(got, string(data))
				return line != test.stopAt
			})
			if !errors.Is(err, test.err) || !slices.Equal(got, test.want) {
				t.Errorf("read %d lines, error %v, want %d lines, error %v", len(got), err, len(test.want), test.err)
			}
		})
	}
}

func TestReadBlocksKeepsLinesWhole(t *testing.T) {
	line := func(size int) string { return strings.Repeat("x", size-1) + "\n" }
	for name, text := range map[string]string{
		"empty":                      "",
		"only newlines":              "\n\n\n",
		"no newline":                 "x",
		"unfinished last line":       "a\nbc\n\ndef",
		"line ends with buffer":      line(readBlockSize) + "after\n",
		"line ends after buffer":     line(readBlockSize+1) + "after\n",
		"newline starts next buffer": line(readBlockSize-3) + "abc\nafter",
		"line longer than buffers":   "before\n" + line(5*readBlockSize) + "after\n" + line(3*readBlockSize) + "last",
	} {
		for kind, input := range map[string]io.Reader{
			"whole":         strings.NewReader(text),
			"halves":        iotest.HalfReader(strings.NewReader(text)),
			"end with data": iotest.DataErrReader(strings.NewReader(text)),
			"bytes":         iotest.OneByteReader(strings.NewReader(text)),
		} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				var got strings.Builder
				unfinished := false
				err := readBlocks(input, func(block []byte) {
					if unfinished || len(block) == 0 {
						t.Fatalf("block of %d bytes after %d bytes, unfinished line %v", len(block), got.Len(), unfinished)
					}
					unfinished = block[len(block)-1] != '\n'
					got.Write(block)
				})
				if err != nil || got.String() != text {
					t.Errorf("read %d bytes, error %v, want the %d bytes of the input", got.Len(), err, len(text))
				}
			})
		}
	}
}

func TestReadBlocksReportsReadErrors(t *testing.T) {
	input := io.MultiReader(strings.NewReader("a\nb"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := readBlocks(input, func([]byte) {}); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("error = %v, want %v", err, io.ErrUnexpectedEOF)
	}
}

func TestLastNewline(t *testing.T) {
	for _, size := range []int{0, 1, 1023, 1024, 1025, 5000} {
		text := bytes.Repeat([]byte("x"), size)
		if got := lastNewline(text); got != -1 {
			t.Errorf("last newline of %d bytes without one = %d, want -1", size, got)
		}
		for at := range text {
			text[0], text[at] = '\n', '\n'
			if got := lastNewline(text); got != at {
				t.Fatalf("last newline of %d bytes = %d, want %d", size, got, at)
			}
			text[at] = 'x'
		}
	}
}

func TestReadLinesReusesMemory(t *testing.T) {
	pair := "short\n" + strings.Repeat("x", 96*1024) + "\n"
	allocations := func(pairs int) float64 {
		input := strings.Repeat(pair, pairs)
		return testing.AllocsPerRun(5, func() {
			if err := readLines(strings.NewReader(input), func(int, []byte) bool { return true }); err != nil {
				t.Fatal(err)
			}
		})
	}
	if few, many := allocations(2), allocations(16); many > few {
		t.Errorf("reading 16 pairs took %v allocations, want no more than %v for 2 pairs", many, few)
	}
}

func TestTranscriptMovedBetweenDiscoveryAndMetadata(t *testing.T) {
	base := t.TempDir()
	active := filepath.Join(base, "sessions")
	archive := filepath.Join(base, "archived_sessions")
	path := filepath.Join(active, "moving.jsonl")
	writeTranscript(t, path, time.Now(), `{"type":"session_meta","payload":{"id":"moving"}}`)
	if err := os.Mkdir(archive, 0o755); err != nil {
		t.Fatal(err)
	}
	reader := codexAdapter{}
	transcripts, diagnostics := reader.discover(active, false)
	if len(transcripts) != 1 || len(diagnostics) != 0 {
		t.Fatalf("discover = %+v, diagnostics = %+v", transcripts, diagnostics)
	}
	if err := os.Rename(path, filepath.Join(archive, "moving.jsonl")); err != nil {
		t.Fatal(err)
	}

	meta := reader.meta(transcripts[0], idFilter{})

	if !errors.Is(meta.err, os.ErrNotExist) {
		t.Errorf("meta after move = %v, want not-exist", meta.err)
	}
}

func TestTranscriptMoveDuringReadIsReported(t *testing.T) {
	for _, earlyStop := range []bool{false, true} {
		for _, replace := range []bool{false, true} {
			t.Run(strings.Join([]string{boolName(earlyStop, "metadata", "search"), boolName(replace, "replaced", "moved")}, "/"), func(t *testing.T) {
				base := t.TempDir()
				path := filepath.Join(base, "active.jsonl")
				archive := filepath.Join(base, "archived.jsonl")
				writeTranscript(t, path, time.Now(), `{"type":"session_meta"}`, `{"type":"event_msg"}`)

				err := forEachLine(path, func(line int, _ []byte) bool {
					if line == 1 {
						if err := os.Rename(path, archive); err != nil {
							t.Fatal(err)
						}
						if replace {
							if err := os.WriteFile(path, []byte("replacement\n"), 0o600); err != nil {
								t.Fatal(err)
							}
						}
					}
					return !earlyStop
				})

				if err == nil || !strings.Contains(err.Error(), "rerun") {
					t.Errorf("read during move = %v, want actionable failure", err)
				}
			})
		}
	}
}

func boolName(value bool, yes, no string) string {
	if value {
		return yes
	}
	return no
}
