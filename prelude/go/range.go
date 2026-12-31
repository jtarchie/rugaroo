//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import (
	"math"
	"math/big"
	"strings"
)

// rbLitFrozen is the frozen state of a class whose literals are frozen, Range and Regexp: frozen from the start, but for
// what dup or Regexp.new makes. An instance of a subclass, which no literal is, starts unfrozen (emitDup).
type rbLitFrozen uint8

const (
	rbLiteral rbLitFrozen = iota
	rbThawed
	rbFroze
)

// _Dup is Object#dup's copy, never frozen (rbDup).
func (r *Range[E]) _Dup() any {
	c := *r
	c.fz = rbThawed
	return &c
}

func (r *Range[E]) rbFrozen() bool { return r.fz != rbThawed }

func (r *Range[E]) rbSetFrozen() { r.fz = rbFroze }

type Range_Any interface{ _ToAny() *Range[any] }

// rbFrom converts another instantiation's Range (a gem's `i..(i + n)` of untyped bounds) to this one, bound by bound.
func (*Range[E]) rbFrom(v any) (*Range[E], bool) {
	r, ok := v.(Range_Any)
	if !ok {
		return nil, false
	}
	a := r._ToAny()
	out := &Range[E]{excl: a.excl, endless: a.endless, beginless: a.beginless, inf: a.inf}
	if !a.beginless {
		if out.b, ok = rbConv[E](a.b); !ok {
			return nil, false
		}
	}
	if !a.endless {
		if out.e, ok = rbConv[E](a.e); !ok {
			return nil, false
		}
	}
	return out, true
}

// rbIndexRange is a Range used as an index (`a[1..2.5]`, `s[r] = x`): each end read as NUM2LONG reads a number, so a
// Float is cut, a String raises and a nil end is none (decision 635).
func rbIndexRange(r Range_Any) *Range[Integer] {
	if x, ok := r.(*Range[Integer]); ok {
		return x
	}
	a := r._ToAny()
	out := &Range[Integer]{excl: a.excl, endless: a.endless || a.e == nil, beginless: a.beginless || a.b == nil}
	if !out.beginless {
		out.b = rbIndexEnd(a.b)
	}
	if !out.endless {
		out.e = rbIndexEnd(a.e)
	}
	return out
}

func rbIndexEnd(v any) Integer {
	switch v := v.(type) {
	case Float:
		return rbNum2Long(v)
	case *Rational:
		return v.ToI()
	}
	return rbAs[Integer](v, rbCount)
}

// rbIndexRangeOf is rbIndexRange of an untyped argument that may be no Range.
func rbIndexRangeOf(v any) (*Range[Integer], bool) {
	if r, ok := rbUnbox(v).(Range_Any); ok {
		return rbIndexRange(r), true
	}
	return nil, false
}

// rbSuccAny is succ for a class whose override narrows succ's result type, so its Go name differs (decision 8): DateTime.
type rbSuccAny interface{ rbSuccAny() any }

// rbRangeEach is MRI's Range#each for the element types with succ.
func rbRangeEach[E comparable](r *Range[E], yield func(E) bool) {
	rbRangeNoBegin(r)
	switch b := any(r.b).(type) {
	case Integer:
		first, last, open, _ := rbRangeInts(r)
		for i := first; open || i <= last; i++ {
			if !yield(any(i).(E)) {
				return
			}
			if i == math.MaxInt { // i++ would wrap; MRI goes on into a Bignum only for an endless range
				if open {
					rbIntOverflow(i, "+", 1)
				}
				return
			}
		}
	case rbOpt[Integer]: // an Integer? bound (bindata's `(0...index)` of an index typed from a find): nil is no bound
		if !b.ok {
			panic(NewTypeError(Ref(String("can't iterate from NilClass"))))
		}
		e, _ := any(r.e).(rbOpt[Integer])
		for i := b.v; r.endless || !e.ok || i < e.v || (!r.excl && i == e.v); i++ {
			if !yield(any(rbSome(i)).(E)) || i == math.MaxInt {
				return
			}
		}
	case String:
		e, ok := rbUnbox(any(r.e)).(String)
		rbStrUpto(string(b), string(e), r.excl, r.endless || !ok, func(s string) bool { return yield(any(String(s)).(E)) })
	default:
		succ := func(x E) E { return any(x).(interface{ Succ() E }).Succ() }
		if _, ok := any(r.b).(interface{ Succ() E }); !ok {
			if _, ok := any(r.b).(rbSuccAny); !ok {
				panic(NewTypeError(Ref(String("can't iterate from " + rbClassName(r.b)))))
			}
			succ = func(x E) E { return any(x).(rbSuccAny).rbSuccAny().(E) }
		}
		for x := r.b; r.endless || rbCmp(x, r.e) < 0 || (!r.excl && rbCmp(x, r.e) == 0); x = succ(x) {
			if !yield(x) {
				return
			}
		}
	}
}

// rbRangeEnds is a Range literal whose ends may be nil or of any class: nil is no end, and two without an order make no range.
func rbRangeEnds[E comparable](r *Range[E]) *Range[E] {
	b, e := rbUnbox(any(r.b)), rbUnbox(any(r.e))
	r.beginless, r.endless = b == nil, e == nil
	if b != nil && e != nil && !rbCmpNil(b, e).ok {
		panic(NewArgumentError(Ref(String("bad value for range"))))
	}
	return r
}

// rbRangeInts is the Integers of a range that starts at one (ok): first to last, none when last is below first, and no
// last when open. The end may be any number: `1..3.5` ends at 3, `1...3.0` at 2, `1..Float::INFINITY` never.
func rbRangeInts[E comparable](r *Range[E]) (first, last Integer, open, ok bool) {
	if first, ok = any(r.b).(Integer); !ok {
		first, ok = rbUnbox(any(r.b)).(Integer)
	}
	if !ok || r.beginless {
		return 0, -1, false, false
	}
	if r.endless {
		return first, 0, true, true
	}
	if e, isInt := any(r.e).(Integer); isInt && !r.excl {
		return first, e, false, true
	}
	last, open, some := rbLastInt(any(r.e), r.excl)
	if !some {
		return 0, -1, false, true
	}
	return first, last, open, true
}

// rbLastInt is the last Integer up to e, any number (below it when excl): open when every Integer is, !some when none is.
func rbLastInt(e any, excl bool) (last Integer, open, some bool) {
	e = rbUnbox(e)
	switch e := e.(type) {
	case nil: // an untyped end that turned out nil
		return 0, true, true
	case Integer:
		if excl {
			return e - 1, false, e != math.MinInt
		}
		return e, false, true
	case Float:
		f := math.Floor(float64(e))
		if f >= 1<<63 {
			return 0, true, true
		}
		if excl && f == float64(e) {
			return Integer(f) - 1, false, f > -1<<63
		}
		return Integer(f), false, f >= -1<<63
	case *Rational: // single-type cases: a program without the class keeps none of it
		return rbLastBelow(e, excl)
	case *BigDecimal:
		return rbLastBelow(e, excl)
	case Bignum:
		return rbLastBelow(e, excl)
	case OwnNumericI:
		return rbLastBelow(e, excl)
	}
	return 0, false, false
}

// rbLastBelow is rbLastInt for an end that only its <=> can place: a Rational, a BigDecimal, a Numeric of the program's.
func rbLastBelow(e any, excl bool) (last Integer, open, some bool) {
	below := func(i Integer) bool {
		c := rbCmp(any(i), e)
		return c < 0 || c == 0 && !excl
	}
	if below(math.MaxInt) {
		return 0, true, true
	}
	lo, hi := Integer(math.MinInt), Integer(math.MaxInt)
	if !below(lo) {
		return 0, false, false
	}
	for uint64(hi)-uint64(lo) > 1 { // below(lo), not below(hi)
		if mid := lo + Integer((uint64(hi)-uint64(lo))/2); below(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo, false, true
}

// rbStrUpto is MRI's rb_str_upto_each, minus its all-digits numeric mode.
func rbStrUpto(b, e string, excl, endless bool, yield func(string) bool) {
	if endless {
		for cur := b; ; cur = rbStrSucc(cur) {
			if !yield(cur) {
				return
			}
		}
	}
	if len(b) == 1 && len(e) == 1 && b[0] < 0x80 && e[0] < 0x80 {
		for c := int(b[0]); c < int(e[0]) || (!excl && c == int(e[0])); c++ {
			if !yield(string(rune(c))) {
				return
			}
		}
		return
	}
	if n := strings.Compare(b, e); n > 0 || (excl && n == 0) {
		return
	}
	after := rbStrSucc(e)
	for cur := b; cur != after; {
		next, last := "", !excl && cur == e
		if !last {
			next = rbStrSucc(cur)
		}
		if !yield(cur) || last {
			return
		}
		cur = next
		if (excl && cur == e) || len(cur) > len(e) || cur == "" {
			return
		}
	}
}

func rbIsAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// rbStrSucc is String#succ over ASCII: alphanumerics carry leftward past punctuation.
func rbStrSucc(s string) string {
	b := []byte(s)
	if len(b) == 0 {
		return ""
	}
	first, anyAlnum, gap := -1, false, false // first: the leftmost wrapped alnum; gap: the last byte seen was not alnum
	for i := len(b) - 1; i >= 0; i-- {
		c := b[i]
		if !rbIsAlnum(c) {
			// MRI stops the carry at a gap that separates a letter from a digit: "a1\nZ".succ is "a1\nAA"
			gap = true
			continue
		}
		if gap && first >= 0 {
			if l := b[first]; l >= '0' && l <= '9' && (c|0x20) >= 'a' && (c|0x20) <= 'z' || (l|0x20) >= 'a' && (l|0x20) <= 'z' && c >= '0' && c <= '9' {
				break
			}
		}
		gap, anyAlnum = false, true
		first = i
		switch c {
		case 'z':
			b[i] = 'a'
		case 'Z':
			b[i] = 'A'
		case '9':
			b[i] = '0'
		default:
			b[i]++
			return string(b)
		}
	}
	if !anyAlnum {
		first = -1
	}
	if first < 0 {
		for i := len(b) - 1; i >= 0; i-- {
			if b[i] != 0xff {
				b[i]++
				return string(b)
			}
			b[i] = 0
		}
		return "\x01" + string(b)
	}
	carry := map[byte]byte{'a': 'a', 'A': 'A', '0': '1'}[b[first]]
	return string(b[:first]) + string(carry) + string(b[first:])
}

func rbRangeCover[E comparable](r *Range[E], v E) bool {
	if a, ok := any(r).(*Range[any]); ok {
		return rbRangeCoverValue(a, any(v))
	}
	if !r.beginless && rbCmp(r.b, v) > 0 {
		return false
	}
	if r.endless {
		return true
	}
	c := rbCmp(v, r.e)
	return c < 0 || (c == 0 && !r.excl)
}

// rbRangeCoverNum is rbRangeCover for a number of the class the range's ends are not: 1.5 in 1..2 (decision 610).
func rbRangeCoverNum[E comparable](r *Range[E], v any) bool {
	switch v.(type) {
	case nil, String, Symbol, Boolean:
		return false
	}
	return rbRangeCoverValue(&Range[any]{b: any(r.b), e: any(r.e), excl: r.excl, endless: r.endless, beginless: r.beginless}, v) // not _ToAny, which would put every `when 1..5` on the heap
}

// rbRangeCoverValue is rbRangeCover where only the run knows the classes: a value with no order beside an end is not covered.
func rbRangeCoverValue(a *Range[any], v any) bool {
	if !a.beginless {
		if c := rbCmpNil(a.b, v); !c.ok || c.v > 0 {
			return false
		}
	}
	if a.endless {
		return true
	}
	c := rbCmpNil(v, a.e)
	return c.ok && (c.v < 0 || c.v == 0 && !a.excl)
}

// rbCmpEnds is rbCmp for two ranges' ends, greater where they have no order, as MRI's r_less has it.
func rbCmpEnds[E comparable](a, b E) Integer {
	if _, ok := any((*E)(nil)).(*any); !ok {
		return rbCmp(a, b)
	}
	if c := rbCmpNil(any(a), any(b)); c.ok {
		return c.v
	}
	return math.MaxInt
}

// rbRangeCoverRange is Range#cover?(range), MRI's r_cover_range_p: o is empty-free, starts inside r and ends no later,
// an exclusive o's last Integer counting as its end when r is inclusive.
func rbRangeCoverRange[E comparable](r, o *Range[E]) bool {
	if !r.endless && o.endless || !r.beginless && o.beginless {
		return false
	}
	if !o.beginless && !o.endless {
		if c := rbCmpEnds(o.b, o.e); c > 0 || c == 0 && o.excl {
			return false
		}
	}
	if !o.beginless && !rbRangeCover(r, o.b) {
		return false
	}
	cmpEnd := 0
	switch {
	case r.endless && o.endless:
	case r.endless:
		return true // nil <=> x is nil, which r_less counts as greater
	default:
		cmpEnd = int(rbCmpEnds(r.e, o.e))
	}
	switch {
	case r.excl == o.excl:
		return cmpEnd >= 0
	case r.excl:
		return cmpEnd > 0
	case cmpEnd >= 0:
		return true
	}
	_, bok := any(o.b).(Integer)
	oe, eok := any(o.e).(Integer)
	if !eok || !bok || o.beginless { // o.max raises TypeError, which MRI rescues to false
		return false
	}
	return rbCmp(r.e, any(oe-1).(E)) >= 0
}

// rbRangeCoverAny is rbRangeCoverRange for ranges whose elements only the run knows: bounds that do not compare
// ("a".."b" in 1..5) are not covered, as in MRI.
func rbRangeCoverAny(r, o *Range[any]) bool {
	for _, x := range rbRangeBounds(r) {
		for _, y := range rbRangeBounds(o) {
			if !rbComparable(x, y) {
				return false
			}
		}
	}
	return rbRangeCoverRange(r, o)
}

// rbRangeShape reports whether two ranges have the same kinds of ends.
func rbRangeShape[E comparable](a, b *Range[E]) bool {
	return a.excl == b.excl && a.endless == b.endless && a.beginless == b.beginless && a.inf == b.inf
}

// rbRangeBounds are the bounds r has.
func rbRangeBounds(r *Range[any]) []any {
	var out []any
	if !r.beginless {
		out = append(out, r.b)
	}
	if !r.endless {
		out = append(out, r.e)
	}
	return out
}

// rbComparable reports whether a <=> b answers.
func rbComparable(a, b any) bool {
	a, b = rbUnbox(a), rbUnbox(b)
	if c, ok := a.(interface{ DynOp_cmp(...any) any }); ok {
		return c.DynOp_cmp(b) != nil
	}
	return rbIdentical(a, b)
}

// rbRangeOf is the literal b..e of bounds only the run knows: a nil one is no bound, as in MRI (decision 496).
// A mutable String stays itself, as an edit to it shows in the Range.
func rbRangeOf(b, e any, excl bool) *Range[any] {
	return &Range[any]{b: b, e: e, excl: excl, beginless: b == nil, endless: e == nil}
}

// rbRangeIntSum is the sum of b..e (b <= e), a RangeError where MRI's is a Bignum (decision 35).
func rbRangeIntSum(b, e Integer) Integer {
	if b > -1<<30 && b < 1<<30 && e > -1<<30 && e < 1<<30 { // (e-b+1)*(b+e) fits
		return (e - b + 1) * (b + e) / 2
	}
	n := new(big.Int).Sub(big.NewInt(int64(e)), big.NewInt(int64(b)))
	s := n.Add(n, big.NewInt(1)).Mul(n, big.NewInt(0).Add(big.NewInt(int64(b)), big.NewInt(int64(e))))
	if s.Rsh(s, 1); !s.IsInt64() {
		rbIntOverflow(b, "..sum..", e)
	}
	return Integer(s.Int64())
}

// rbRangeInclude is Range#include?: cover? for numbers, but String ranges iterate (MRI's rb_str_include_range_p), so ("a".."z") holds "b" and not "bb".
func rbRangeInclude[E comparable](r *Range[E], v E) bool {
	b, bok := any(r.b).(String)
	e, eok := any(r.e).(String)
	if !bok && !eok {
		end := r.b
		if r.beginless {
			end = r.e
		}
		_, succ := any(end).(interface{ Succ() E })
		if _, ok := any(end).(rbSuccAny); ok {
			succ = true
		}
		switch any(end).(type) {
		case Integer, Float, *Rational:
			succ = false
		}
		if !succ {
			return rbRangeCover(r, v)
		}
		if r.beginless || r.endless { // MRI 3.3: a succ-able non-numeric range iterates, so an open one cannot answer
			panic(NewTypeError(Ref(String("cannot determine inclusion in beginless/endless ranges"))))
		}
		found := false
		rbRangeEach(r, func(x E) bool {
			found = bool(rbEq(x, v)) || rbCmp(x, v) == 0 // Comparable's == is <=>, which a typed Op_eq may not reach
			return !found
		})
		return found
	}
	if r.beginless || r.endless {
		panic(NewTypeError(Ref(String("cannot determine inclusion in beginless/endless ranges"))))
	}
	vs, ok := rbUnbox(any(v)).(String)
	if !ok || len(vs) > len(e) || len(vs) < len(b) {
		return false
	}
	found := false
	rbStrUpto(string(b), string(e), r.excl, false, func(s string) bool {
		found = s == string(vs)
		return !found
	})
	return found
}

// rbRangeIntCount is the number of integers in b..e; one past MaxInt is MRI's Bignum, so a RangeError (decision 35).
func rbRangeIntCount(b, e Integer) Integer {
	if e < b {
		return 0
	}
	if uint64(e)-uint64(b) >= math.MaxInt {
		rbIntOverflow(b, "..", e)
	}
	return e - b + 1
}

func rbRangeStr[E comparable](r *Range[E], str func(any) String) String {
	op := ".."
	if r.excl {
		op = "..."
	}
	switch {
	case r.inf: // `1..Float::INFINITY`, an endless Integer range (decision 140)
		return str(r.b) + String(op) + "Infinity"
	case r.endless:
		return str(r.b) + String(op)
	case r.beginless:
		return String(op) + str(r.e)
	}
	return str(r.b) + String(op) + str(r.e)
}

// rbRangeEmpty reports a range that covers nothing (3..1, 1...1).
func rbRangeEmpty[E comparable](r *Range[E]) bool {
	if r.endless || r.beginless {
		return false
	}
	c := rbCmp(r.b, r.e)
	return c > 0 || c == 0 && r.excl
}

// rbRangeOverlap is Range#overlap?: each range starts before the other ends.
func rbRangeOverlap[E comparable](a, b *Range[E]) bool {
	if rbRangeEmpty(a) || rbRangeEmpty(b) {
		return false
	}
	before := func(x, y *Range[E]) bool { // x starts no later than y ends
		if x.beginless || y.endless {
			return true
		}
		c := rbCmpEnds(x.b, y.e)
		return c < 0 || c == 0 && !y.excl
	}
	return before(a, b) && before(b, a)
}

// rbRangeBsearch is MRI's range_bsearch, find-minimum (true/false block values) or find-any (numbers): Integers
// directly (probing outward from an open end), Floats over their bits as ordered int64s.
func rbRangeBsearch[E comparable](r *Range[E], judge func(E) (smaller, hit, sat bool)) *E {
	_, bf := any(r.b).(Float)
	_, ef := any(r.e).(Float)
	if bf && !r.beginless || ef && !r.endless {
		lo, hi := math.Inf(-1), math.Inf(1)
		if !r.beginless {
			lo = rbNumFloat(any(r.b))
		}
		if !r.endless {
			hi = rbNumFloat(any(r.e))
		}
		return rbBsearchBits(rbFloatBits(lo), rbFloatBits(hi), r.excl, func(i int64) E { return any(Float(rbBitsFloat(i))).(E) }, judge)
	}
	lo, isInt := any(r.b).(Integer)
	if !isInt {
		panic(NewTypeError(Ref(String("can't do binary search for " + rbClassName(r.b)))))
	}
	if r.beginless {
		hi, isInt := any(r.e).(Integer)
		if !isInt || r.endless {
			panic(NewTypeError(Ref(String("can't do binary search for NilClass"))))
		}
		if r.excl {
			hi--
		}
		for step := Integer(1); ; step *= 2 {
			if hi < math.MinInt+step || step > math.MaxInt/2 {
				rbIntOverflow(hi, "-", step)
			}
			lo = hi - step
			v := any(lo).(E)
			smaller, hit, _ := judge(v)
			if hit {
				return &v
			}
			if !smaller {
				break
			}
		}
		return rbBsearchInt(lo, hi, judge)
	}
	if r.endless {
		var hi Integer
		for step := Integer(1); ; step *= 2 { // MRI probes lo+1, lo+2, lo+4, ... into Bignums
			if lo > math.MaxInt-step {
				rbIntOverflow(lo, "+", step)
			}
			hi = lo + step
			v := any(hi).(E)
			smaller, hit, _ := judge(v)
			if hit {
				return &v
			}
			if smaller {
				return rbBsearchInt(lo, hi, judge)
			}
			if step > math.MaxInt/2 {
				rbIntOverflow(lo, "+", step)
			}
		}
	}
	if _, ok := rbUnbox(any(r.e)).(Integer); !ok {
		panic(NewTypeError(Ref(String("can't do binary search for " + rbClassName(r.b)))))
	}
	lo, hi, _, _ := rbRangeInts(r)
	return rbBsearchInt(lo, hi, judge)
}

func rbBsearchInt[E comparable](lo, hi Integer, judge func(E) (smaller, hit, sat bool)) *E {
	var found *E
	for lo <= hi {
		mid := lo + Integer(uint64(hi-lo)/2) // hi-lo wraps past MaxInt; as unsigned it is exact
		v := any(mid).(E)
		smaller, hit, sat := judge(v)
		if hit {
			return &v
		}
		if sat {
			found = &v
		}
		if smaller {
			if mid == lo { // mid-1 would wrap
				break
			}
			hi = mid - 1
		} else {
			if mid == hi { // mid+1 would wrap
				break
			}
			lo = mid + 1
		}
	}
	return found
}

// rbFloatBits orders Floats as int64s (MRI's double_as_int64): the magnitude's bits, negated for a negative.
func rbFloatBits(d float64) int64 {
	i := int64(math.Float64bits(math.Abs(d)))
	if d < 0 {
		return -i
	}
	return i
}

func rbBitsFloat(i int64) float64 {
	if i < 0 {
		return -math.Float64frombits(uint64(-i))
	}
	return math.Float64frombits(uint64(i))
}

// rbBsearchJudge is MRI's BSEARCH_CHECK on a block's value: true marks a candidate and searches lower (find-minimum),
// false or nil searches higher, a number is find-any: 0 is the answer, negative searches lower, positive higher.
func rbBsearchJudge(v any) (smaller, hit, sat bool) {
	switch x := rbUnbox(v).(type) {
	case nil:
		return false, false, false
	case Boolean:
		return bool(x), false, bool(x)
	case bool:
		return x, false, x
	case Integer:
		return x < 0, x == 0, false
	case Float:
		return x < 0, x == 0, false
	case *Rational:
		return x.v.Sign() < 0, x.v.Sign() == 0, false
	}
	// ponytail: a Bignum block value raises here; give it a sign test when the promote lane needs it
	panic(NewTypeError(Ref(String("wrong argument type " + rbClassName(v) + " (must be numeric, true, false or nil)"))))
}

// rbArrayBsearch is MRI's ary_bsearch_index over n slots: the index found, or -1.
func rbArrayBsearch(n int, at func(int) any) int {
	low, high, found := 0, n, -1
	for low < high {
		mid := low + (high-low)/2
		smaller, hit, sat := rbBsearchJudge(at(mid))
		if hit {
			return mid
		}
		if sat {
			found = mid
		}
		if smaller {
			high = mid
		} else {
			low = mid + 1
		}
	}
	return found
}

// rbBsearchBits is MRI's BSEARCH macro over int64 keys.
func rbBsearchBits[E comparable](low, high int64, excl bool, conv func(int64) E, judge func(E) (smaller, hit, sat bool)) *E {
	if excl {
		high--
	}
	orgHigh := high
	var found *E
	for low < high {
		var mid int64
		switch {
		case (high < 0) == (low < 0):
			mid = low + (high-low)/2
		case low < -high:
			mid = -((-1-low-high)/2 + 1)
		default:
			mid = (low + high) / 2
		}
		v := conv(mid)
		smaller, hit, sat := judge(v)
		switch {
		case hit:
			return &v
		case sat:
			found, high = &v, mid
		case smaller:
			high = mid
		default:
			low = mid + 1
		}
	}
	if low == orgHigh {
		v := conv(low)
		smaller, hit, sat := judge(v)
		if hit || sat {
			return &v
		}
		if !smaller {
			return nil
		}
	}
	return found
}

// rbRangeNoBegin is MRI's TypeError for iterating a beginless range, which has no first element.
func rbRangeNoBegin[E comparable](r *Range[E]) {
	if r.beginless {
		panic(NewTypeError(Ref(String("can't iterate from NilClass"))))
	}
}
