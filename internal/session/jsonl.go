package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"
)

// zstdSuffix names a Zstandard-compressed JSONL transcript. Its decompressed
// stream is read in place; nothing is written beside the original.
const zstdSuffix = ".jsonl.zst"

func isZstdTranscript(path string) bool {
	return strings.HasSuffix(path, zstdSuffix)
}

// forEachLine streams a transcript file line by line, calling visit with
// 1-based line numbers until it returns false or the file ends. Lines can be
// arbitrarily long; the trailing newline is trimmed. The bytes are valid only
// during the call to visit. Zstandard line numbers address decompressed content.
func forEachLine(path string, visit func(line int, data []byte) bool) error {
	return readTranscript(path, func(input io.Reader) error { return readLines(input, visit) })
}

// forEachBlock streams a transcript file in blocks of whole lines. Only the
// last block can lack its final newline. The bytes are valid only during the
// call to visit.
func forEachBlock(path string, visit func(block []byte)) error {
	return readTranscript(path, func(input io.Reader) error { return readBlocks(input, visit) })
}

// readTranscript passes read the transcript's JSONL, decompressed if needed.
func readTranscript(path string, read func(io.Reader) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if isZstdTranscript(path) {
		if err := readZstd(file, info.Size(), read); err != nil {
			return fmt.Errorf("decompress transcript: %w", err)
		}
	} else if err := read(file); err != nil {
		return err
	}
	current, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("verify transcript after reading; rerun the command: %w", err)
	}
	if !os.SameFile(info, current) {
		return fmt.Errorf("transcript %q was replaced while reading; rerun the command", path)
	}
	return nil
}

// readZstd decodes one transcript of size bytes with a single-goroutine,
// low-memory decoder. An empty file fails because the decoder would read it as
// an empty transcript.
func readZstd(file io.Reader, size int64, read func(io.Reader) error) error {
	if size == 0 {
		return errors.New("empty file is not a Zstandard stream")
	}
	decoder, err := zstd.NewReader(file, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
	if err != nil {
		return err
	}
	defer decoder.Close()
	return read(decoder)
}

const readBlockSize = 256 << 10

var readBuffers = sync.Pool{New: func() any { return new([readBlockSize]byte) }}

func readBlocks(input io.Reader, visit func([]byte)) error {
	pooled := readBuffers.Get().(*[readBlockSize]byte)
	defer readBuffers.Put(pooled)
	buffer, held := pooled[:], 0
	for {
		if held == len(buffer) {
			buffer = append(buffer, make([]byte, len(buffer))...)
		}
		n, err := input.Read(buffer[held:])
		newline := lastNewline(buffer[held : held+n])
		whole := held + newline + 1
		held += n
		if newline >= 0 {
			visit(buffer[:whole])
			held = copy(buffer, buffer[whole:held])
		}
		if errors.Is(err, io.EOF) {
			if held > 0 {
				visit(buffer[:held])
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// lastNewline is bytes.LastIndexByte for a newline that may be far from the
// end. Only bytes.IndexByte is vectorized.
func lastNewline(text []byte) int {
	const window = 1024
	for end := len(text); end > 0; end -= window {
		begin := max(0, end-window)
		if bytes.IndexByte(text[begin:end], '\n') >= 0 {
			return begin + bytes.LastIndexByte(text[begin:end], '\n')
		}
	}
	return -1
}

func readLines(input io.Reader, visit func(int, []byte) bool) error {
	reader := bufio.NewReaderSize(input, 64*1024)
	var scratch []byte
	for line := 1; ; line++ {
		data, err := reader.ReadSlice('\n')
		var chunks [][]byte
		for err == bufio.ErrBufferFull { //nolint:errorlint // A wrapped error is an input failure.
			if scratch == nil {
				scratch = make([]byte, 0, 2*reader.Size())
			}
			scratch = append(scratch, data...)
			if len(scratch) == cap(scratch) {
				chunks = append(chunks, scratch)
				scratch = nil
			}
			data, err = reader.ReadSlice('\n')
		}
		if len(scratch) > 0 {
			data = append(scratch, data...)
			scratch = scratch[:0]
		}
		if len(chunks) > 0 {
			data = bytes.Join(append(chunks, data), nil)
		}
		if len(data) > 0 && !visit(line, slices.Clip(bytes.TrimRight(data, "\r\n"))) {
			return nil
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// readTail returns the last limit bytes of a file, or the whole file when it
// is shorter. The first line of a partial read is usually incomplete.
func readTail(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.NewSectionReader(file, max(0, info.Size()-limit), limit))
}

type fileIdentity struct {
	device uint64
	inode  uint64
}

// walkRules parameterizes JSONL transcript discovery for one harness grammar.
type walkRules struct {
	// accept reports whether a JSONL file is a session transcript.
	accept func(path string) bool
	// isSubagent reports whether a transcript belongs to a subagent.
	isSubagent func(path string) bool
	// skipDir reports whether a directory subtree holds no wanted transcripts.
	skipDir func(path string, entry fs.DirEntry) bool
	// zstd reports whether Zstandard-compressed .jsonl.zst files are transcripts too.
	zstd bool
}

func (r walkRules) isTranscript(path string) bool {
	return filepath.Ext(path) == ".jsonl" || (r.zstd && isZstdTranscript(path))
}

// walkJSONLTranscripts discovers transcript files under root, tolerating and
// recording per-entry failures instead of aborting.
func walkJSONLTranscripts(root string, rules walkRules) ([]transcript, []Diagnostic) {
	var transcripts []transcript
	var diagnostics []Diagnostic
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			diagnostics = append(diagnostics, Diagnostic{Code: codeWalk, Message: err.Error(), Path: path})
			return nil
		}
		if entry.IsDir() {
			if path != root && rules.skipDir != nil && rules.skipDir(path, entry) {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !rules.isTranscript(path) {
			return nil
		}
		if rules.accept != nil && !rules.accept(path) {
			return nil
		}
		subagent := rules.isSubagent != nil && rules.isSubagent(path)
		info, infoErr := entry.Info()
		if infoErr != nil {
			diagnostics = append(diagnostics, Diagnostic{Code: codeWalk, Message: infoErr.Error(), Path: path})
			return nil
		}
		stat := info.Sys().(*syscall.Stat_t)
		transcripts = append(transcripts, transcript{
			identity: fileIdentity{device: uint64(stat.Dev), inode: stat.Ino},
			modTime:  info.ModTime(), path: path, subagent: subagent,
		})
		return nil
	})
	return transcripts, diagnostics
}

// A mistyped message or block invalidates just its enclosing object or array.
// Skip that value from its start so syntax errors still fail the record.
func decodeNested[T any](d *recordDecoder, i int, open byte, dst *T) (int, error) {
	var zero T
	*dst = zero
	if d.peek(i) != open {
		return d.skip(i)
	}
	depth := d.depth
	end, err := d.decode(i, dst)
	if errors.Is(err, errMistypedJSON) {
		*dst, d.depth = zero, depth
		return d.skip(i)
	}
	return end, err
}

type messageField[T any] struct {
	value T
}

func (m *messageField[T]) decodeValue(d *recordDecoder, i int) (int, error) {
	return decodeNested(d, i, '{', &m.value)
}

type textOrBlocks[T any] struct {
	occurrences int
	text        recordedString
	blocks      []T
}

func (c *textOrBlocks[T]) decodeValue(d *recordDecoder, i int) (int, error) {
	*c = textOrBlocks[T]{occurrences: c.occurrences + 1}
	if d.peek(i) == '"' {
		return c.text.decodeValue(d, i)
	}
	return decodeNested(d, i, '[', &c.blocks)
}

type textBlock struct {
	Text *recordedString `json:"text"`
	Type string          `json:"type"`
}

// flattenText extracts human-readable text from content that is either a
// JSON string or an array of content blocks carrying "text" fields. It also
// returns the distinct types of the blocks that carry no text field.
func flattenText(content textOrBlocks[textBlock]) (eventText, []string) {
	if len(content.blocks) == 0 {
		return textOf(content.text), nil
	}
	parts := make([]recordedString, 0, len(content.blocks))
	var textless []string
	for _, block := range content.blocks {
		switch {
		case block.Text == nil:
			textless = appendDistinctType(textless, block.Type)
		case !block.Text.empty():
			parts = append(parts, *block.Text)
		}
	}
	return textOf(parts...), textless
}

func appendDistinctType(types []string, name string) []string {
	if name == "" || slices.Contains(types, name) {
		return types
	}
	return append(types, name)
}

// compactJSON renders raw JSON on one line for matching and excerpts.
func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// parseTimestamp reads an RFC 3339 timestamp, returning zero on failure.
func parseTimestamp(value string) time.Time {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}
	}
	return t
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
