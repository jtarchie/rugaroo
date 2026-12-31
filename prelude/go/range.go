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

// rbSuccAny is succ for a class whose override narrows succ's result type, so its Go name differs (decision 8): DateTime.
type rbSuccAny interface{ rbSuccAny() any }

// rbRangeEach is MRI's Range#each for the element types with succ.
func rbRangeEach[E comparable](r *Range[E], yield func(E) bool) {
	rbRangeNoBegin(r)
	switch b := any(r.b).(type) {
	case Integer:
		e, _ := any(r.e).(Integer)
		for i := b; r.endless || i < e || (!r.excl && i == e); i++ {
			if !yield(any(i).(E)) {
				return
			}
			if i == math.MaxInt { // i++ would wrap; MRI goes on into a Bignum only for an endless range
				if r.endless {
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
		rbStrUpto(string(b), string(any(r.e).(String)), r.excl, r.endless, func(s string) bool { return yield(any(String(s)).(E)) })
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
	switch v := v.(type) {
	case Float:
		if ir, ok := any(r).(*Range[Integer]); ok {
			return rbRangeCover(&Range[Float]{b: Float(ir.b), e: Float(ir.e), excl: ir.excl, endless: ir.endless, beginless: ir.beginless}, v)
		}
	case Integer:
		if fr, ok := any(r).(*Range[Float]); ok {
			return rbRangeCover(fr, Float(v))
		}
	}
	return false
}

// rbRangeCoverRange is Range#cover?(range), MRI's r_cover_range_p: o is empty-free, starts inside r and ends no later,
// an exclusive o's last Integer counting as its end when r is inclusive.
func rbRangeCoverRange[E comparable](r, o *Range[E]) bool {
	if !r.endless && o.endless || !r.beginless && o.beginless {
		return false
	}
	if !o.beginless && !o.endless {
		if c := rbCmp(o.b, o.e); c > 0 || c == 0 && o.excl {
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
		cmpEnd = int(rbCmp(r.e, o.e))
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
	re, rok := any(r.e).(Integer)
	if !eok || !bok || o.beginless || !rok { // o.max raises TypeError, which MRI rescues to false
		return false
	}
	return re >= oe-1
}

// rbRangeCoverAny is rbRangeCoverRange for ranges whose elements only the run knows: bounds that do not compare
// ("a".."b" in 1..5) are not covered, as in MRI.
func rbRangeCoverAny(r, o *Range[any]) bool {
	for _, x := range rbRangeEnds(r) {
		for _, y := range rbRangeEnds(o) {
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

// rbRangeEnds are the bounds r has.
func rbRangeEnds(r *Range[any]) []any {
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
func rbRangeIntCount(b, e Integer, excl bool) Integer {
	if excl {
		if e == math.MinInt {
			return 0
		}
		e--
	}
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
		c := rbCmp(x.b, y.e)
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
	hi := any(r.e).(Integer)
	if r.excl {
		if hi == math.MinInt {
			return nil
		}
		hi--
	}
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
