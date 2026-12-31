package compiler

// regexp2 for patterns RE2 rejects, emitted only into programs that may need it so the rest skip the dependency (decision 242).

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

// rxMatchTimeout bounds one regexp2 match, which unlike RE2's can take exponential time; MRI memoizes and has no such blowup (decision 242).
var rxMatchTimeout = 10 * time.Second

// rxAltReady registers the engine as a variable, not in init: a program's pattern variables initialize before init runs, so they name it to go after it.
var rxAltReady = func() bool {
	rxAltCompile = func(pattern string) (rxAlt, error) { return rxAlt2New(pattern, rxMatchTimeout, false) }
	rxAltTimed = func(pattern string, ns int64) (rxAlt, error) { return rxAlt2New(pattern, time.Duration(ns), true) }
	return true
}()

// rxAlt2New compiles pattern with match limit d; fixed: Regexp.new's timeout:, which Regexp.timeout= does not replace.
func rxAlt2New(pattern string, d time.Duration, fixed bool) (rxAlt, error) {
	// RE2 mode keeps \w, \d and \s ASCII, as Ruby's; the translator already spelled Onigmo's classes and flags.
	re, err := regexp2.Compile(rxAltCaret(pattern), regexp2.RE2)
	if err != nil {
		return nil, fmt.Errorf("regexp2: %w", err)
	}
	re.MatchTimeout = d
	alt := rxAlt2{re, new(atomic.Pointer[rxRunes]), pattern, fixed, new(atomic.Pointer[regexp2.Regexp])}
	if strings.Contains(pattern, `\G`) { // only ever leading: the translator refuses it elsewhere
		body, err := regexp.Compile(strings.Replace(pattern, `\G`, `\A`, 1))
		if err == nil {
			return rxLed{alt, rxNew(body)}, nil
		}
	}
	return alt, nil
}

// rxLed is a pattern led by \G: one match from a text's start is RE2's with \A there, and the matches of a scan or gsub,
// each held to the end of the last, are the engine's (decision 638).
type rxLed struct {
	rxAlt2
	body *rxRegexp
}

func (a rxLed) findAll(s string, from, n int) ([][]int, error) {
	if n != 1 || from != 0 {
		return a.rxAlt2.findAll(s, from, n)
	}
	if loc := a.body.FindStringSubmatchIndex(s); loc != nil {
		return [][]int{loc}, nil
	}
	return nil, nil
}

// rxAltCaret spells Onigmo's ^ (a line start, but not the end after a final newline, which regexp2's (?m)^ also is) outside classes.
// A second group of a name gets a name of its own, since regexp2 makes one group of them (names takes the suffix off).
func rxAltCaret(pattern string) string {
	var b strings.Builder
	inClass := false
	seen := map[string]int{}
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; {
		case c == '\\' && i+1 < len(pattern):
			b.WriteString(pattern[i : i+2])
			i++
			continue
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '^' && !inClass:
			b.WriteString(`(?:\A|(?<=\n)(?!\z))`)
			continue
		case c == '(' && !inClass:
			open := "(?<"
			if strings.HasPrefix(pattern[i:], "(?P<") {
				open = "(?P<"
			}
			name, _, ok := strings.Cut(strings.TrimPrefix(pattern[i:], open), ">")
			if !ok || !strings.HasPrefix(pattern[i:], open) || strings.ContainsAny(name[:min(1, len(name))], "=!") {
				break
			}
			seen[name]++
			if seen[name] > 1 && !strings.Contains(pattern, `\k<`+name+">") { // a backreference reads whichever matched last, which the one group is
				b.WriteString(open + name + rxDupGroup + strconv.Itoa(seen[name]) + ">")
				i += len(open) + len(name)
				continue
			}
		}
		b.WriteByte(pattern[i])
	}
	return b.String()
}

// rxDupGroup ends the name of a group whose own name an earlier group has.
const rxDupGroup = "_rbdup"

type rxAlt2 struct {
	re    *regexp2.Regexp
	last  *atomic.Pointer[rxRunes] // the last subject's runes: StringScanner matches each rest of one string in turn
	pat   string
	fixed bool
	timed *atomic.Pointer[regexp2.Regexp] // re's twin under the last Regexp.timeout= seen: regexp2 reads MatchTimeout per match, so it is never written once shared
}

// engine is re, or its twin compiled for the Regexp.timeout= now in force (decision 590).
func (a rxAlt2) engine() *regexp2.Regexp {
	ns := rxTimeout.Load()
	if ns == 0 || a.fixed {
		return a.re
	}
	d := time.Duration(ns)
	if t := a.timed.Load(); t != nil && t.MatchTimeout == d {
		return t
	}
	t, err := regexp2.Compile(rxAltCaret(a.pat), regexp2.RE2)
	if err != nil { // compiled once already as re
		return a.re
	}
	t.MatchTimeout = d
	a.timed.Store(t)
	return t
}

// rxRunes is a subject converted for regexp2, which matches runes: byteAt maps a rune index to its byte offset (one past
// the end too); nil for an ASCII subject, where they are equal.
type rxRunes struct {
	s      string
	runes  []rune
	byteAt []int
}

// rxRecentRunes are the last subjects any regexp converted, replaced in turn: a StringScanner's patterns take turns on
// one string, and a parser runs a scanner per paragraph inside the one over the document.
var (
	rxRecentRunes [4]atomic.Pointer[rxRunes]
	rxRecentNext  atomic.Uint32
)

// rxSuffixAt is where s starts in c.s when s is its tail. A scanner's rest is a slice of its string, and Go's string
// comparison returns at once for the same bytes, so the usual hit costs no comparison of the text.
func rxSuffixAt(c *rxRunes, s string) (int, bool) {
	if c == nil || len(s) == 0 || !strings.HasSuffix(c.s, s) {
		return 0, false
	}
	return len(c.s) - len(s), true
}

// runesOf is s as runes, reusing this regexp's or a recent conversion when s is the tail of that subject starting on a
// rune boundary, so scanning a string piece by piece costs one conversion, not one per step and pattern. byteAt is
// relative to the cached subject: subtract off for s's offsets.
func (a rxAlt2) runesOf(s string) (runes []rune, byteAt []int, off int) {
	cands := [1 + len(rxRecentRunes)]*rxRunes{a.last.Load()}
	for i := range rxRecentRunes {
		cands[1+i] = rxRecentRunes[i].Load()
	}
	for _, c := range cands {
		off, ok := rxSuffixAt(c, s)
		if !ok {
			continue
		}
		if c.byteAt == nil {
			if a.last.Load() != c {
				a.last.Store(c)
			}
			return c.runes[off:], nil, 0
		}
		if k, ok := slices.BinarySearch(c.byteAt, off); ok {
			if a.last.Load() != c {
				a.last.Store(c)
			}
			return c.runes[k:], c.byteAt[k:], off
		}
	}
	c := &rxRunes{s: s, runes: []rune(s)}
	if len(c.runes) != len(s) {
		c.byteAt = make([]int, 0, len(s)+1)
		for i := range s {
			c.byteAt = append(c.byteAt, i)
		}
		c.byteAt = append(c.byteAt, len(s))
	}
	a.last.Store(c)
	if len(s) >= 64 { // short subjects are cheap to convert again; keep the slots for the long ones
		rxRecentRunes[rxRecentNext.Add(1)%uint32(len(rxRecentRunes))].Store(c)
	}
	return c.runes, c.byteAt, 0
}

// rxByte is rune index i's byte offset in a subject runesOf returned, off bytes into its cached subject.
func rxByte(byteAt []int, i, off int) int {
	if byteAt == nil {
		return i
	}
	return byteAt[i] - off
}

func (a rxAlt2) names() []string {
	nums := a.re.GetGroupNumbers()
	out := make([]string, len(nums))
	for i, n := range nums {
		if name := a.re.GroupNameFromNumber(n); name != strconv.Itoa(n) {
			out[i], _, _ = strings.Cut(name, rxDupGroup)
		}
	}
	return out
}

// findAll converts regexp2's rune offsets to the byte offsets the rest of the runtime uses.
func (a rxAlt2) findAll(s string, from, n int) ([][]int, error) {
	runes, byteAt, off := a.runesOf(s)
	start := utf8.RuneCountInString(s[:from])
	var out [][]int
	re := a.engine()
	m, err := re.FindRunesMatchStartingAt(runes, start)
	for err == nil && m != nil && (n < 0 || len(out) < n) {
		groups := m.Groups()
		loc := make([]int, 2*len(groups))
		for i, g := range groups {
			loc[2*i], loc[2*i+1] = -1, -1
			if len(g.Captures) > 0 {
				loc[2*i], loc[2*i+1] = rxByte(byteAt, g.Index, off), rxByte(byteAt, g.Index+g.Length, off)
			}
		}
		out = append(out, loc)
		if n >= 0 && len(out) == n {
			break // no search past the last wanted match, which could only time out
		}
		m, err = re.FindNextMatch(m)
	}
	switch {
	case err == nil:
		return out, nil
	case strings.HasPrefix(err.Error(), "match timeout"): // regexp2 words it as plain text, quoting the whole subject
		return nil, errRxTimeout
	}
	return nil, fmt.Errorf("regexp2: %w", err)
}
