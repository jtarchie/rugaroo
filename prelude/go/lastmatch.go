//go:build rugaroo_prelude

package prelude

import (
	"strings"
	"unicode/utf8"
)

// rbLMSetAt stores r's match of s at loc, or nil for no match.
func rbLMSetAt(lm ***MatchData, r *Regexp, s string, loc []int, bin bool) {
	if loc == nil {
		*lm = nil
		return
	}
	m := rbMatchAt(r, s, loc)
	m.bin = bin
	*lm = &m
}

func rbLMFind(r *Regexp, s string, bin bool) []int {
	if bin {
		return rbFindLocBin(r, s)
	}
	return rbFindLoc(r, s)
}

// rbLMFirst is a call that searches from the start: sub, [], slice, partition, =~.
func rbLMFirst[T any](lm ***MatchData, r *Regexp, s string, bin bool, v T) T {
	rbLMSetAt(lm, r, s, rbLMFind(r, s, bin), bin)
	return v
}

// rbLMFinal is gsub or scan: the last match, or nil.
func rbLMFinal[T any](lm ***MatchData, r *Regexp, s string, bin bool, v T) T {
	rbLMSetLast(lm, r, s, bin)
	return v
}

func rbLMSetLast(lm ***MatchData, r *Regexp, s string, bin bool) {
	find := rbFindAll
	if bin {
		find = rbFindAllBin
	}
	var last []int
	if locs := find(r, s, -1); len(locs) > 0 {
		last = locs[len(locs)-1]
	}
	rbLMSetAt(lm, r, s, last, bin)
}

// rbLMStr is sub, gsub, scan or match with a String pattern: its first or last occurrence.
func rbLMStr[T any](lm ***MatchData, pat, s string, last bool, v T) T {
	rbLMSetStr(lm, pat, s, last)
	return v
}

func rbLMSetStr(lm ***MatchData, pat, s string, last bool) {
	i := strings.Index(s, pat)
	if last {
		i = -1
		for from := 0; from <= len(s); { // gsub's occurrences do not overlap, so not LastIndex
			k := strings.Index(s[from:], pat)
			if k < 0 {
				break
			}
			i = from + k
			from = i + max(len(pat), 1)
		}
	}
	if i < 0 {
		*lm = nil
		return
	}
	*lm = Ref(rbLMStrAt(pat, s, i))
}

func rbLMStrAt(pat, s string, i int) *MatchData {
	g, end := String(pat), i+len(pat)
	return &MatchData{groups: []*String{&g}, names: []string{""}, pre: s[:i], post: s[end:], subj: s, loc: []int{i, end}}
}

// rbLMScanned is scan with a block, done: the last of its matches.
func rbLMScanned(lm ***MatchData, ms *Array[*MatchData]) {
	*lm = nil
	if n := len(ms.s); n > 0 {
		m := ms.s[n-1]
		*lm = &m
	}
}

// rbLMRlast is rpartition: the match with the last start.
func rbLMRlast[T any](lm ***MatchData, r *Regexp, s string, bin bool, v T) T {
	rbLMSetRlast(lm, r, s, bin)
	return v
}

func rbLMSetRlast(lm ***MatchData, r *Regexp, s string, bin bool) {
	loc := rbRindexLoc(r, s)
	if loc != nil {
		loc = rbLMFrom(r, s, loc[0]) // with its groups on a binary String too
	}
	rbLMSetAt(lm, r, s, loc, bin)
}

// rbLMFrom is r's first match of s starting at or after byte offset from.
func rbLMFrom(r *Regexp, s string, from int) []int {
	if rbValidUTF8(s) {
		if loc := rbFindFrom(r, s)(from); loc != nil {
			return append([]int(nil), loc...)
		}
		return nil
	}
	loc := rbFindLoc(r, s[from:])
	for i := range loc {
		if loc[i] >= 0 {
			loc[i] += from
		}
	}
	return loc
}

// rbLMIndex is index, rindex, byteindex or byterindex, whose answer v says where the match starts.
func rbLMIndex(lm ***MatchData, r *Regexp, s string, bin, bytes bool, v rbOpt[Integer]) rbOpt[Integer] {
	rbLMSetIndex(lm, r, s, bin, bytes, int(v.v), v.ok)
	return v
}

func rbLMSetIndex(lm ***MatchData, r *Regexp, s string, bin, bytes bool, at int, ok bool) {
	if !ok {
		*lm = nil
		return
	}
	if !bytes && !bin {
		at, _ = rbCharOffset(s, at)
	}
	rbLMSetAt(lm, r, s, rbLMFrom(r, s, at), bin)
}

// rbLMStart is start_with?(re).
func rbLMStart[T any](lm ***MatchData, r *Regexp, s string, bin bool, v T) T {
	rbLMSetStart(lm, r, s, bin)
	return v
}

func rbLMSetStart(lm ***MatchData, r *Regexp, s string, bin bool) bool {
	loc := rbLMFind(r, s, bin)
	if loc != nil && loc[0] != 0 {
		loc = nil
	}
	rbLMSetAt(lm, r, s, loc, bin)
	return loc != nil
}

// rbLMSplit is split(re, limit): nil once a search has failed, the last separator when the limit stopped it, and
// untouched where MRI does not search (no pieces to split, or a pattern it splits by character or space).
func rbLMSplit[T any](lm ***MatchData, r *Regexp, s string, limit int, bin bool, v T) T {
	rbLMSetSplit(lm, r, s, limit, bin)
	return v
}

func rbLMSetSplit(lm ***MatchData, r *Regexp, s string, limit int, bin bool) {
	if limit == 1 || r.src == "" || r.src == " " {
		return
	}
	var stop []int
	if limit > 1 && s != "" {
		locs := rbFindAll(r, s, -1)
		n := 0
		for _, loc := range locs {
			if loc[1] == 0 && loc[0] == 0 || loc[0] == loc[1] && loc[0] == len(s) { // an empty match at either end splits nothing
				continue
			}
			if n++; n == limit-1 {
				stop = loc
				break
			}
		}
	}
	rbLMSetAt(lm, r, s, stop, bin)
}

// rbLMEqq is `re === x`, which sets $~ for any x: nil for one that is no String or Symbol.
func rbLMEqq(lm ***MatchData, r *Regexp, x any) bool {
	s, ok := rbLMText(rbUnbox(x))
	if !ok {
		*lm = nil
		return false
	}
	rbLMSetAt(lm, r, s, rbFindLoc(r, s), false)
	return *lm != nil
}

// rbLMTest is a `when` or `in` of a pattern only the run knows, before its own ===; always true.
func rbLMTest(lm ***MatchData, pat, x any) bool {
	if r, ok := rbUnbox(pat).(*Regexp); ok {
		rbLMEqq(lm, r, x)
	}
	return true
}

// rbLMOther is a `when /re/` whose subject x may be no String: then $~ is nil, and the test that follows is false. Always true.
func rbLMOther(lm ***MatchData, x any) bool {
	if _, ok := rbLMText(rbUnbox(x)); !ok {
		*lm = nil
	}
	return true
}

func rbLMText(x any) (string, bool) {
	switch v := x.(type) {
	case String:
		return string(v), true
	case Symbol:
		return string(v), true
	}
	switch v := x.(type) { // a single-type case: dropped from programs without StrBuf
	case *StrBuf:
		return string(v.str()), true
	}
	if v, ok := x.(interface{ rbLMOwn() string }); ok {
		return v.rbLMOwn(), true
	}
	return "", false
}

// rbLMOwn is how a String subclass, which embeds its String, answers it.
func (s String) rbLMOwn() string { return string(s) }

// rbLMCall is a call of name whose receiver or pattern is known only at run time; v is its answer (what index found).
func rbLMCall[T any](lm ***MatchData, name string, recv any, args []any, v T) T {
	rbLMSetCall(lm, name, rbUnbox(recv), args, any(v))
	return v
}

func rbLMSetCall(lm ***MatchData, name string, recv any, args []any, v any) {
	if len(args) == 0 {
		return
	}
	pat := rbUnbox(args[0])
	if r, ok := recv.(*Regexp); ok {
		switch name {
		case "===", "=~":
			rbLMEqq(lm, r, pat)
		case "match":
			rbLMSetMatch(lm, v)
		}
		return
	}
	s, ok := rbLMText(recv)
	if !ok || name == "===" {
		return
	}
	if name == "match" {
		rbLMSetMatch(lm, v)
		return
	}
	if name == "start_with?" {
		for _, a := range args {
			a = rbUnbox(a)
			if r, ok := a.(*Regexp); ok {
				if rbLMSetStart(lm, r, s, false) {
					return
				}
			} else if p, ok := rbLMText(a); ok && strings.HasPrefix(s, p) {
				return
			}
		}
		return
	}
	r, ok := pat.(*Regexp)
	if !ok {
		p, ok := rbLMText(pat)
		if ok && (name == "sub" || name == "gsub" || name == "scan") {
			rbLMSetStr(lm, p, s, name != "sub")
		}
		return
	}
	switch name {
	case "gsub", "scan":
		rbLMSetLast(lm, r, s, false)
	case "rpartition":
		rbLMSetRlast(lm, r, s, false)
	case "split":
		limit := 0
		if len(args) > 1 {
			if n, ok := rbUnbox(args[1]).(Integer); ok {
				limit = int(n)
			}
		}
		rbLMSetSplit(lm, r, s, limit, false)
	case "index", "rindex", "byteindex", "byterindex":
		at, ok := rbUnbox(v).(Integer)
		rbLMSetIndex(lm, r, s, false, strings.HasPrefix(name, "byte"), int(at), ok)
	default:
		rbLMSetAt(lm, r, s, rbFindLoc(r, s), false)
	}
}

// rbLMTests is any?(pat), all?, none? or one? of a receiver known only at run time: the last element's test, where MRI stops.
func rbLMTests[T any](lm ***MatchData, name string, recv, pat any, v T) T {
	r, ok := rbUnbox(pat).(*Regexp)
	if !ok {
		return v
	}
	var xs []any
	switch c := rbUnbox(recv).(type) {
	case Array_Any, Hash_Any:
		xs = rbSplatAny(c)
	}
	hits := 0
	for _, x := range xs {
		hit := rbLMEqq(lm, r, x)
		if hit {
			hits++
		}
		if !hit && name == "all?" || hit && (name == "any?" || name == "none?") || hits == 2 && name == "one?" {
			break
		}
	}
	return v
}

func rbLMSetMatch(lm ***MatchData, v any) {
	m, ok := rbUnbox(v).(*MatchData)
	if !ok || m == nil {
		*lm = nil
		return
	}
	*lm = &m
}

// rbLMSteps gives a block its $~ where the method calling it does not: next stores the match its coming run is for, and
// done, after the call, what MRI leaves. ms holds each run's match, a nil one for grep_v's.
type rbLMSteps struct {
	lm   ***MatchData
	ms   []*MatchData
	i    int
	last *MatchData
	end  bool // done stores last
}

func (st *rbLMSteps) next() {
	if st.i < len(st.ms) {
		st.set(st.ms[st.i])
		st.i++
	}
}

func (st *rbLMSteps) set(m *MatchData) {
	if m == nil {
		*st.lm = nil
		return
	}
	*st.lm = &m
}

func rbLMDone[T any](st *rbLMSteps, v T) T {
	if st.end {
		st.set(st.last)
	}
	return v
}

// rbLMBlock is rbLMSteps for `x.sub(pat) { }`, gsub or scan: gsub and scan end with their last match, sub with what its
// block left, nil when it did not run.
func rbLMBlock(lm ***MatchData, name string, recv, pat any) *rbLMSteps {
	st := &rbLMSteps{lm: lm}
	s, ok := rbLMText(rbUnbox(recv))
	if !ok {
		return st
	}
	n := -1
	if name == "sub" {
		n = 1
	}
	if r, ok := rbUnbox(pat).(*Regexp); ok {
		for _, loc := range rbFindAll(r, s, n) {
			st.ms = append(st.ms, rbMatchAt(r, s, loc))
		}
	} else if p, ok := rbLMText(rbUnbox(pat)); ok {
		for from := 0; from <= len(s) && (n < 0 || len(st.ms) < n); {
			k := strings.Index(s[from:], p)
			if k < 0 {
				break
			}
			st.ms = append(st.ms, rbLMStrAt(p, s, from+k))
			from += k + len(p)
			if p == "" {
				_, w := utf8.DecodeRuneInString(s[from:])
				from += max(w, 1)
			}
		}
	} else {
		return st
	}
	st.end = name != "sub" || len(st.ms) == 0
	if len(st.ms) > 0 {
		st.last = st.ms[len(st.ms)-1]
	}
	return st
}

// rbLMGrep is rbLMSteps for `xs.grep(pat) { }` and grep_v: every element's test sets $~, and the block runs after some.
func rbLMGrep(lm ***MatchData, pat, xs any, invert bool) *rbLMSteps {
	st := &rbLMSteps{lm: lm}
	r, ok := rbUnbox(pat).(*Regexp)
	arr, isArr := rbUnbox(xs).(Array_Any)
	if !ok || !isArr {
		return st
	}
	for _, x := range arr._ToAny().s {
		st.last = nil
		if s, ok := rbLMText(rbUnbox(x)); ok {
			if loc := rbFindLoc(r, s); loc != nil {
				st.last = rbMatchAt(r, s, loc)
			}
		}
		runs := (st.last != nil) != invert
		if runs {
			st.ms = append(st.ms, st.last)
		}
		st.end = !runs // the last test's stands, unless the block ran after it
	}
	return st
}
