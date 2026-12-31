//go:build rugaroo_prelude

package prelude

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// rbEncUnit is the shortest character of enc, the encoding the compiler knows a String to be in (decision 657): of the dummy UTF-16 and UTF-32, whose byte order only a mark tells, a byte.
func rbEncUnit(enc string) int {
	switch enc {
	case "UTF-16LE", "UTF-16BE":
		return 2
	case "UTF-32LE", "UTF-32BE":
		return 4
	}
	return 1
}

// rbEncCut is the length of the character s starts with in enc: bytes that make none are one each, or one unit, as MRI's.
func rbEncCut(s, enc string) int {
	if n := rbMBChar(enc, []byte(s[:min(len(s), 4)])); n > 0 {
		return n
	}
	return min(rbEncUnit(enc), len(s))
}

func rbEncChars(s, enc string) []string {
	var out []string
	for s != "" {
		n := rbEncCut(s, enc)
		out = append(out, s[:n])
		s = s[n:]
	}
	return out
}

func rbEncLen(s, enc string) Integer {
	n := 0
	for s != "" {
		s = s[rbEncCut(s, enc):]
		n++
	}
	return Integer(n)
}

func rbEncValid(s, enc string) bool {
	if enc == "US-ASCII" {
		return rbASCII(s)
	}
	if rbMBChar(enc, nil) < 0 { // a byte is a character
		return true
	}
	for s != "" {
		n := rbMBChar(enc, []byte(s[:min(len(s), 4)]))
		if n <= 0 {
			return false
		}
		s = s[n:]
	}
	return true
}

// rbEncCode is String#ord of the one character c.
func rbEncCode(c, enc string) Integer {
	if !rbEncValid(c, enc) {
		panic(NewArgumentError(Ref(String("invalid byte sequence in " + enc))))
	}
	if rbEncUnit(enc) > 1 {
		r, _, _, _ := rbDecode1(enc, []byte(c))
		return Integer(r)
	}
	n := 0
	for i := range len(c) {
		n = n<<8 | int(c[i])
	}
	return Integer(n)
}

// The private-use characters rbEncIn gives a character UTF-8 has no exact one for: by its two bytes, by a lone byte, or by
// the last two of EUC-JP's three (0xA1A1 and up, so they never meet a lone byte's).
const (
	rbEncTwo  = 0xF0000
	rbEncByte = 0x100000
)

// rbEncIn reads s, in enc, as one UTF-8 character per character of its own: ASCII and the Unicode encodings' as they are,
// any other as a private-use one no method treats as a letter or a space.
func rbEncIn(s, enc string) string {
	if rbEncASCIICompat(enc) && rbASCII(s) {
		return s
	}
	var b strings.Builder
	for _, c := range rbEncChars(s, enc) {
		switch {
		case rbEncUnit(enc) > 1:
			r, _, st, _ := rbDecode1(enc, []byte(c))
			if st == rbDecOK {
				b.WriteRune(r)
				continue
			}
			for i := range len(c) {
				b.WriteRune(rbEncByte + rune(c[i]))
			}
		case len(c) == 1 && c[0] < utf8.RuneSelf && rbEncASCIICompat(enc):
			b.WriteByte(c[0])
		case len(c) == 1:
			b.WriteRune(rbEncByte + rune(c[0]))
		case len(c) == 2:
			b.WriteRune(rbEncTwo + rune(c[0])<<8 + rune(c[1]))
		case len(c) == 3:
			b.WriteRune(rbEncByte + rune(c[1])<<8 + rune(c[2]))
		default: // GB18030's four bytes, each a Unicode character
			r, _, _, _ := rbDecode1(enc, []byte(c))
			b.WriteRune(r)
		}
	}
	return b.String()
}

// rbEncOut is the bytes rbEncIn read.
func rbEncOut(s, enc string) string {
	if rbEncASCIICompat(enc) && rbASCII(s) {
		return s
	}
	out := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r > rbEncByte+0xFF:
			out = append(out, 0x8F, byte(r>>8), byte(r))
		case r >= rbEncByte:
			out = append(out, byte(r))
		case r >= rbEncTwo && rbEncUnit(enc) == 1:
			out = append(out, byte(r>>8), byte(r))
		case r < utf8.RuneSelf && rbEncUnit(enc) == 1:
			out = append(out, byte(r))
		default:
			out, _ = rbEncode1(out, enc, r)
		}
	}
	return string(out)
}

// rbEncShownName is how MRI's messages name enc.
func rbEncShownName(enc string) string {
	if enc == "ASCII-8BIT" {
		return "BINARY (ASCII-8BIT)"
	}
	return enc
}

// rbEncShown is what p shows of a String in its encoding. It is not a Ruby class, which a program's constants would list.
type rbEncShown string

func (s rbEncShown) Inspect() String { return String(s) }

// rbBinShow is rbEncShow for binary Strings.
func rbBinShow(x any) any {
	if s, ok := rbUnbox(x).(String); ok {
		return rbEncShown(rbDump(string(s), true))
	}
	return x
}

// rbEncShow is x as p shows it: a String in enc through rbEncInspect, anything else as it is.
func rbEncShow(x any, enc String) any {
	if s, ok := rbUnbox(x).(String); ok && enc != "" {
		return rbEncShown(rbEncInspect(string(s), string(enc)))
	}
	return x
}

// rbEncInspect is String#inspect of s in enc: a character past ASCII is \x{82A0}, or \u3042 in a Unicode encoding.
func rbEncInspect(s, enc string) string {
	if rbEncUnit(enc) == 1 && rbMBChar(enc, nil) < 0 && rbEncASCIICompat(enc) {
		return rbDump(s, true)
	}
	var b strings.Builder
	b.WriteByte('"')
	chars := rbEncChars(s, enc)
	for i, c := range chars {
		r := rune(c[0])
		if rbEncUnit(enc) > 1 {
			var st int
			if r, _, st, _ = rbDecode1(enc, []byte(c)); st != rbDecOK {
				for j := range len(c) {
					fmt.Fprintf(&b, "\\x%02X", c[j])
				}
				continue
			}
		}
		switch {
		case rbEncUnit(enc) == 1 && (len(c) > 1 || !rbEncASCIICompat(enc)):
			if len(c) == 1 {
				fmt.Fprintf(&b, "\\x%02X", c[0])
				continue
			}
			fmt.Fprintf(&b, "\\x{%X}", c)
		case r == '"' || r == '\\', r == '#' && i+1 < len(chars) && strings.IndexAny(chars[i+1], "{$@") >= 0:
			b.WriteString("\\" + string(r))
		case r >= ' ' && r < 0x7F:
			b.WriteRune(r)
		case r < utf8.RuneSelf && rbDumpEscapes[r] != "":
			b.WriteString("\\" + rbDumpEscapes[r])
		case r == 0x7F:
			b.WriteString("\\x7F")
		case rbEncUnit(enc) == 1:
			fmt.Fprintf(&b, "\\x%02X", c[0])
		case r > 0xFFFF:
			fmt.Fprintf(&b, "\\u{%X}", r)
		default:
			fmt.Fprintf(&b, "\\u%04X", r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// rbBinByte is what `bin << i` adds to a binary String.
func rbBinByte(i Integer) String {
	if i < 0 || i > 255 {
		panic(NewRangeError(Ref(Integer.ToS(i) + " out of char range")))
	}
	return String([]byte{byte(i)})
}
