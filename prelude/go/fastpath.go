//go:build rugaroo_prelude

package prelude

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"
	"unsafe"
)

// rbBDStripZeros is a copy of the nonzero mant with its k trailing decimal zeros removed.
func rbBDStripZeros(mant *big.Int) (*big.Int, int) {
	tz := mant.TrailingZeroBits() // 10^k divides mant only if 2^k does
	if tz == 0 {
		return new(big.Int).Set(mant), 0
	}
	m := new(big.Int).Set(mant)
	if tz > 16 { // many zeros are possible: count them in the decimal string, divide once
		s := mant.String()
		k := len(s) - len(strings.TrimRight(s, "0"))
		if k == 0 {
			return m, 0
		}
		return m.Quo(m, new(big.Int).Exp(rbBDTen, big.NewInt(int64(k)), nil)), k
	}
	r := new(big.Int)
	k := 0
	for {
		q, rem := new(big.Int).QuoRem(m, rbBDTen, r)
		if rem.Sign() != 0 {
			return m, k
		}
		m, k = q, k+1
	}
}

// rbReadUntil reads through the next want (to EOF when none); the separator's last byte is the only place a match can end.
func rbReadUntil(r *bufio.Reader, want []byte) []byte {
	if len(want) == 0 {
		out, _ := io.ReadAll(r)
		return out
	}
	last := want[len(want)-1]
	var out []byte
	for {
		chunk, err := r.ReadSlice(last)
		out = append(out, chunk...)
		if err == nil && bytes.HasSuffix(out, want) || err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return out
		}
	}
}

// rbStrFact is what MRI keeps on a String as its coderange and length: computed once for a large String, then read
// again by every index, slice, length and match against the same bytes (decision 464).
type rbStrFact struct {
	p      *byte // the key: the String's data pointer and length. Holding p keeps the bytes from being reused.
	n      int
	level  int // how much is known: rbFactASCII, then valid, then chars. An ASCII String knows all three.
	ascii  bool
	asciiN int  // the length of its ASCII prefix: len(s) when ascii; a character index below it is a byte index (decision 520)
	valid  bool // valid UTF-8
	chars  int  // its length in characters: bytes unless valid and not ASCII
	// idx is the byte offset of every rbIdxStride-th character of a valid, non-ASCII String (level rbFactIndex): a
	// character index is then a short walk from the nearest one, not one from the start (decision 483).
	idx []uint32
}

const (
	rbFactASCII = iota
	rbFactValid
	rbFactChars
	rbFactIndex
)

// rbIdxStride is how many characters lie between two entries of rbStrFact.idx.
const rbIdxStride = 64

// rbStrFactMin is the length from which a String's facts are cached; a shorter one costs less to scan than to look up.
const rbStrFactMin = 256

// rbStrFacts is a direct-mapped cache by length: whole immutable entries swapped atomically, so no lock; a
// collision only rescans, and at most 16 Strings are kept alive by it. Go strings never change in place except
// under rbStrSetbyte, which clears its slot.
var rbStrFacts [16]atomic.Pointer[rbStrFact]

// rbStrMutable is set when rbStrSetbyte first gives a long String a buffer it writes in place (decision 395). From
// then on no fact is cached: a cached one could describe bytes a later setbyte changed, and testing for that on every
// setbyte cost a byte-twiddling loop 7%. Entries cached before stay valid: they are of other, immutable Strings, and
// holding their bytes keeps a new buffer from taking their address.
var rbStrMutable atomic.Bool

func rbStrFactSlot(n int) *atomic.Pointer[rbStrFact] { return &rbStrFacts[(n^n>>4)&15] }

// rbStrFactOf is s's facts up to level; len(s) >= rbStrFactMin. A non-ASCII String is validated and counted only
// when asked, as its ASCII scan stops at the first high byte.
//
//go:noinline
func rbStrFactOf(s string, level int) *rbStrFact {
	p := unsafe.StringData(s) //nolint:gosec // the key: compared only
	slot := rbStrFactSlot(len(s))
	e := slot.Load()
	if e != nil && e.p == p && e.n == len(s) {
		if e.level >= level {
			return e
		}
		c := *e
		e = &c
	} else {
		e = &rbStrFact{p: p, n: len(s), level: rbFactASCII, chars: len(s), asciiN: rbASCIIPrefix(s)}
		if e.ascii = e.asciiN == len(s); e.ascii {
			e.valid, e.level = true, rbFactChars
		}
	}
	if e.level < level {
		if e.level < rbFactValid {
			e.valid = utf8.ValidString(s)
		}
		if level == rbFactChars && e.valid {
			e.chars = utf8.RuneCountInString(s)
		}
		if level == rbFactIndex && e.valid && !e.ascii && len(s) <= math.MaxUint32 {
			e.idx, e.chars = rbCharIndex(s)
		}
		e.level = level
	}
	if !rbStrMutable.Load() {
		slot.Store(e)
	}
	return e
}

// rbCharIndex is the byte offset of every rbIdxStride-th character of the valid UTF-8 s (the last entry is len(s)
// when its length is a multiple), and its length in characters.
func rbCharIndex(s string) ([]uint32, int) {
	idx := make([]uint32, 0, len(s)/rbIdxStride+1)
	chars := 0
	for i := 0; i < len(s); chars++ {
		if chars%rbIdxStride == 0 {
			idx = append(idx, uint32(i)) //nolint:gosec // len(s) fits, checked by the caller
		}
		if s[i] < utf8.RuneSelf {
			i++
			continue
		}
		_, n := utf8.DecodeRuneInString(s[i:])
		i += n
	}
	if chars%rbIdxStride == 0 {
		idx = append(idx, uint32(len(s))) //nolint:gosec // as above
	}
	return idx, chars
}

// rbRuneOffsetLong is rbRuneOffset for a character far into a long String: through the String's cached index, so a
// lexer slicing one non-ASCII source at every token walks a stride each time, not the source from its start (the
// parser gem keeps a UTF-32 copy for this; MRI indexes that in constant time). Decision 483.
func rbRuneOffsetLong(s string, k int) (int, bool) {
	if len(s) < 4*rbStrFactMin || k < 2*rbIdxStride || rbStrMutable.Load() {
		return rbRuneOffset(s, k)
	}
	f := rbStrFactOf(s, rbFactIndex)
	if f.idx == nil || f.ascii {
		return rbRuneOffset(s, k)
	}
	if k > f.chars {
		return len(s), false
	}
	b := int(f.idx[k/rbIdxStride])
	off, ok := rbRuneOffset(s[b:], k%rbIdxStride)
	return b + off, ok
}

// rbValidUTF8 is utf8.ValidString with MRI's cached coderange for the large subject a loop matches again and again.
func rbValidUTF8(s string) bool {
	if len(s) < rbStrFactMin {
		return utf8.ValidString(s)
	}
	return rbStrFactOf(s, rbFactValid).valid
}

// rbCharOffset is the byte offset of s's character k (k <= its length), and whether s has that many characters:
// k itself in an ASCII String.
func rbCharOffset(s string, k int) (int, bool) {
	if k <= len(s) && rbASCIIFact(s) {
		return k, true
	}
	return rbRuneOffsetLong(s, k)
}

// rbCharCount is how many characters s[:b] holds, b a character boundary of the valid UTF-8 s.
func rbCharCount(s string, b int) int {
	if rbASCIIFact(s) {
		return b
	}
	return rbRuneCountLong(s, b)
}

// rbRuneCountLong is utf8.RuneCountInString(s[:b]) through a long String's cached index, rbRuneOffsetLong's inverse: a match's begin far into one source counts a stride, not the source (decision 483).
func rbRuneCountLong(s string, b int) int {
	if len(s) >= 4*rbStrFactMin && b >= rbStrFactMin && !rbStrMutable.Load() {
		f := rbStrFactOf(s, rbFactIndex)
		if f.ascii {
			return b
		}
		if f.idx != nil {
			j := sort.Search(len(f.idx), func(i int) bool { return int(f.idx[i]) > b }) - 1
			return j*rbIdxStride + utf8.RuneCountInString(s[f.idx[j]:b])
		}
	}
	return utf8.RuneCountInString(s[:b])
}

// rbPrefixChars is rbStrLen(s[:b]) under the whole String's cached facts: a long prefix's own cache entry could take the slot of s's index (decision 483).
func rbPrefixChars(s string, b int) int {
	if b >= rbStrFactMin && rbValidUTF8(s) {
		return rbRuneCountLong(s, b)
	}
	return rbStrLen(s[:b])
}

// rbFormatFast is rbFormatOne for the flag-free %d, %s and %f with only a width (and a precision on %f): strconv and a space pad, no fmt parse. ok is false for everything else.
func rbFormatFast(spec string, verb byte, v any) (string, bool) {
	if verb != 'd' && verb != 'i' && verb != 'u' && verb != 's' && verb != 'f' {
		return "", false
	}
	i, width := 1, 0
	if i < len(spec) && spec[i] >= '1' && spec[i] <= '9' { // a leading 0 is the zero flag, not a width
		for ; i < len(spec) && spec[i] >= '0' && spec[i] <= '9'; i++ {
			width = width*10 + int(spec[i]-'0')
			if width > 4096 {
				return "", false
			}
		}
	}
	prec, hasPrec := 0, false
	if i < len(spec) && spec[i] == '.' {
		for i++; i < len(spec) && spec[i] >= '0' && spec[i] <= '9'; i++ {
			prec = prec*10 + int(spec[i]-'0')
			if prec > 4096 {
				return "", false
			}
		}
		hasPrec = true
	}
	if i != len(spec) || hasPrec && verb != 'f' {
		return "", false
	}
	var s string
	switch verb {
	case 'f':
		if x, ok := v.(Integer); ok && (x >= 1<<53 || x <= -1<<53) { // MRI prints an Integer's digits exactly (rbFormatOne)
			return "", false
		}
		f := rbFormatFloat(v)
		if math.IsInf(f, 0) || math.IsNaN(f) {
			return "", false
		}
		if !hasPrec {
			prec = 6
		}
		s = rbFmtFloatSpec(f, 'f', "%."+strconv.Itoa(prec)) // MRI's digits (decision 379)
	case 's':
		s = string(rbToS(v))
		if n := utf8.RuneCountInString(s); n < width {
			return strings.Repeat(" ", width-n) + s, true
		}
		return s, true
	default:
		s = strconv.Itoa(rbFormatInt(v))
	}
	if len(s) < width {
		s = strings.Repeat(" ", width-len(s)) + s
	}
	return s, true
}

// rbFloatLimit is a whole-number Float limit (already floored or ceiled) as an Integer, clamped to the 64-bit range
// (Go's conversion is undefined outside it); ok is false for NaN, which no Integer compares true against.
func rbFloatLimit(f float64) (Integer, bool) {
	switch {
	case f != f:
		return 0, false
	case f >= 9223372036854775808.0:
		return math.MaxInt, true
	case f < -9223372036854775808.0:
		return math.MinInt, true
	}
	return Integer(f), true
}
