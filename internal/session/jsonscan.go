package session

import (
	"encoding/binary"
	"math/bits"
	"unicode/utf16"
	"unicode/utf8"
)

// maxJSONDepth is the nesting limit of encoding/json.
const maxJSONDepth = 10000

// The scanning functions take an offset into data and return the offset after
// what they consumed, or a negative offset when it is malformed.

func skipSpace(data []byte, i int) int {
	for i < len(data) && data[i] <= ' ' && (data[i] == ' ' || data[i] == '\n' || data[i] == '\t' || data[i] == '\r') {
		i++
	}
	return i
}

func hasLiteral(data []byte, i int, literal string) bool {
	return len(data)-i >= len(literal) && string(data[i:i+len(literal)]) == literal
}

// skipValue validates the value at offset i, which sits inside depth
// containers. It accepts repeated names and invalid UTF-8.
func skipValue(data []byte, i, depth int) int {
	if i >= len(data) {
		return -1
	}
	switch data[i] {
	case '"':
		end, _, _ := scanString(data, i+1)
		return end
	case '{':
		return skipObject(data, i, depth)
	case '[':
		return skipArray(data, i, depth)
	case 't':
		return skipLiteral(data, i, "true")
	case 'f':
		return skipLiteral(data, i, "false")
	case 'n':
		return skipLiteral(data, i, "null")
	}
	return skipNumber(data, i)
}

func skipLiteral(data []byte, i int, literal string) int {
	if !hasLiteral(data, i, literal) {
		return -1
	}
	return i + len(literal)
}

func skipObject(data []byte, i, depth int) int {
	if depth == maxJSONDepth {
		return -1
	}
	i = skipSpace(data, i+1)
	if i < len(data) && data[i] == '}' {
		return i + 1
	}
	for {
		if i >= len(data) || data[i] != '"' {
			return -1
		}
		if i, _, _ = scanString(data, i+1); i < 0 {
			return -1
		}
		i = skipSpace(data, i)
		if i >= len(data) || data[i] != ':' {
			return -1
		}
		if i = skipValue(data, skipSpace(data, i+1), depth+1); i < 0 {
			return -1
		}
		i = skipSpace(data, i)
		if i >= len(data) {
			return -1
		}
		switch data[i] {
		case ',':
			i = skipSpace(data, i+1)
		case '}':
			return i + 1
		default:
			return -1
		}
	}
}

func skipArray(data []byte, i, depth int) int {
	if depth == maxJSONDepth {
		return -1
	}
	i = skipSpace(data, i+1)
	if i < len(data) && data[i] == ']' {
		return i + 1
	}
	for {
		if i = skipValue(data, i, depth+1); i < 0 {
			return -1
		}
		i = skipSpace(data, i)
		if i >= len(data) {
			return -1
		}
		switch data[i] {
		case ',':
			i = skipSpace(data, i+1)
		case ']':
			return i + 1
		default:
			return -1
		}
	}
}

func skipNumber(data []byte, i int) int {
	if i < len(data) && data[i] == '-' {
		i++
	}
	if i < len(data) && data[i] == '0' {
		i++
	} else if i = skipDigits(data, i); i < 0 {
		return -1
	}
	if i < len(data) && data[i] == '.' {
		if i = skipDigits(data, i+1); i < 0 {
			return -1
		}
	}
	if i < len(data) && (data[i] == 'e' || data[i] == 'E') {
		i++
		if i < len(data) && (data[i] == '+' || data[i] == '-') {
			i++
		}
		return skipDigits(data, i)
	}
	return i
}

func skipDigits(data []byte, i int) int {
	start := i
	for i < len(data) && '0' <= data[i] && data[i] <= '9' {
		i++
	}
	if i == start {
		return -1
	}
	return i
}

const (
	wordSize  = 8
	blockSize = 64
	lowBits   = 0x0101010101010101
	highBits  = 0x8080808080808080
)

// bytesEqual sets the high bit of each byte of word that equals c. Bits above
// the lowest one set may be wrong.
func bytesEqual(word, c uint64) uint64 {
	word ^= c * lowBits
	return (word - lowBits) &^ word & highBits
}

// bytesBelow sets the high bit of each byte of word that is less than c, for c
// up to 128. Bits above the lowest one set may be wrong.
func bytesBelow(word, c uint64) uint64 {
	return (word - c*lowBits) &^ word & highBits
}

// scanString validates a string whose contents start at offset i. It reports
// whether the contents hold escapes and whether they may hold bytes beyond
// ASCII.
func scanString(data []byte, i int) (end int, escaped, unicode bool) {
	const shortWords = 8
	var seen uint64
	for range shortWords {
		if len(data)-i < wordSize {
			break
		}
		word := binary.LittleEndian.Uint64(data[i:])
		stop := bytesEqual(word, '"') | bytesEqual(word, '\\') | bytesBelow(word, ' ')
		if stop == 0 {
			seen |= word
			i += wordSize
			continue
		}
		seen |= word & (stop ^ (stop - 1))
		i += bits.TrailingZeros64(stop) / 8
		if data[i] == '"' {
			return i + 1, escaped, seen&highBits != 0
		}
		size := escapeSize(data, i)
		if size == 0 {
			return -1, false, false
		}
		escaped = true
		i += size
	}
	for len(data)-i >= blockSize {
		special, union := findSpecial((*[blockSize]byte)(data[i:]))
		seen |= union
		next := blockSize
		for special != 0 {
			at := bits.TrailingZeros64(special)
			if data[i+at] == '"' {
				return i + at + 1, escaped, seen&highBits != 0
			}
			size := escapeSize(data, i+at)
			if size == 0 {
				return -1, false, false
			}
			escaped = true
			special &^= (1<<size - 1) << at
			next = max(blockSize, at+size)
		}
		i += next
	}
	for i < len(data) {
		switch c := data[i]; {
		case c == '"':
			return i + 1, escaped, seen&highBits != 0
		case c == '\\' || c < ' ':
			size := escapeSize(data, i)
			if size == 0 {
				return -1, false, false
			}
			escaped = true
			i += size
		default:
			seen |= uint64(c)
			i++
		}
	}
	return -1, false, false
}

// findSpecial maps the bytes of block that cannot stand for themselves in a
// string to bits, and returns the union of its words.
func findSpecial(block *[blockSize]byte) (special, union uint64) {
	w0 := binary.LittleEndian.Uint64(block[0:])
	w1 := binary.LittleEndian.Uint64(block[8:])
	w2 := binary.LittleEndian.Uint64(block[16:])
	w3 := binary.LittleEndian.Uint64(block[24:])
	w4 := binary.LittleEndian.Uint64(block[32:])
	w5 := binary.LittleEndian.Uint64(block[40:])
	w6 := binary.LittleEndian.Uint64(block[48:])
	w7 := binary.LittleEndian.Uint64(block[56:])
	special = specialBits(w0) | specialBits(w1)<<8 | specialBits(w2)<<16 | specialBits(w3)<<24 |
		specialBits(w4)<<32 | specialBits(w5)<<40 | specialBits(w6)<<48 | specialBits(w7)<<56
	return special, w0 | w1 | w2 | w3 | w4 | w5 | w6 | w7
}

// specialBits maps the quotes, backslashes, and control characters in word to
// its low bits. Adding to the low seven bits of a byte cannot carry out of it,
// and sets its high bit exactly when those bits reach a threshold.
func specialBits(word uint64) uint64 {
	low := word &^ highBits
	ordinary := (low ^ '"'*lowBits + 0x7f*lowBits) & (low ^ '\\'*lowBits + 0x7f*lowBits) & (low + (0x80-' ')*lowBits)
	return gatherHighBits(^(ordinary | word))
}

// slashBits maps the backslashes in word to its low bits.
func slashBits(word uint64) uint64 {
	return gatherHighBits(^((word&^highBits ^ '\\'*lowBits + 0x7f*lowBits) | word))
}

// gatherHighBits packs the high bits of the bytes of word into its low byte.
func gatherHighBits(word uint64) uint64 {
	return (word & highBits) * 0x0002040810204081 >> 56
}

// unescaped maps the character after a backslash to the byte it stands for,
// or to zero when it has no such meaning.
var unescaped = [256]byte{'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t'}

// escapeSize returns the length of the escape at offset i, or zero when no
// valid escape starts there.
func escapeSize(data []byte, i int) int {
	if data[i] != '\\' || i+1 >= len(data) {
		return 0
	}
	if unescaped[data[i+1]] != 0 {
		return 2
	}
	if data[i+1] != 'u' || len(data)-i < len(`\u0000`) {
		return 0
	}
	for _, c := range data[i+2 : i+6] {
		if hexDigits[c] == 0 && c != '0' {
			return 0
		}
	}
	return len(`\u0000`)
}

var hexDigits = func() (values [256]uint8) {
	for value, digit := range "0123456789abcdef" {
		values[digit] = uint8(value)
	}
	for value, digit := range "ABCDEF" {
		values[digit] = uint8(10 + value)
	}
	return values
}()

// unescape decodes content, which holds valid UTF-8 and valid escapes, into out
// and returns the part it filled. No escape is shorter than what it stands for,
// so out needs the length of content, and a block copied past the end of a run
// stays inside out until later output overwrites the excess.
func unescape(out, content []byte) []byte {
	i, n := 0, 0
	for len(content)-i >= 2*blockSize {
		start := i
		slashes := findSlashes((*[blockSize]byte)(content[start:]))
		for slashes != 0 {
			run := start + bits.TrailingZeros64(slashes) - i
			*(*[blockSize]byte)(out[n:]) = *(*[blockSize]byte)(content[i:])
			i, n = i+run, n+run
			if escape := content[i+1]; escape != 'u' {
				out[n] = unescaped[escape]
				i, n = i+2, n+1
			} else {
				i, n = unescapeRune(out, content, i, n)
			}
			slashes &= ^uint64(0) << (i - start)
		}
		if run := start + blockSize - i; run > 0 {
			*(*[blockSize]byte)(out[n:]) = *(*[blockSize]byte)(content[i:])
			i, n = i+run, n+run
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
			i, n = unescapeRune(out, content, i, n)
		}
	}
	return out[:n]
}

// unescapeRune decodes the \u escape at offset i of content to offset n of out,
// and returns the offsets after both. A surrogate pair is one escape, and an
// unpaired surrogate stands for the replacement character.
func unescapeRune(out, content []byte, i, n int) (int, int) {
	const size = len(`\u0000`)
	r := hexRune(content[i+2 : i+size])
	i += size
	if utf16.IsSurrogate(r) {
		high := r
		r = utf8.RuneError
		if len(content)-i >= size && content[i] == '\\' && content[i+1] == 'u' {
			r = utf16.DecodeRune(high, hexRune(content[i+2:i+size]))
		}
		if r != utf8.RuneError {
			i += size
		}
	}
	return i, n + utf8.EncodeRune(out[n:], r)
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

func hexRune(digits []byte) rune {
	var r rune
	for _, digit := range digits {
		r = r<<4 | rune(hexDigits[digit])
	}
	return r
}
