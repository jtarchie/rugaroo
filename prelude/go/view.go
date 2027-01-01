//go:build rugaroo_prelude

package prelude

import (
	"fmt"
	"slices"
	"strings"
)

// rbView: six accessors per Array instantiation let rbViewCall's one body answer whole-array dynamic calls (decision 236); _At is the raw E, rbUnbox gives the Ruby value.
type rbView interface {
	_Len() Integer
	_At(i Integer) any
	_Set(i Integer, v any)
	_Append(v any)
	_Resize(n Integer)
	_Drop(n Integer)
	_Make() any
	_Sub(i, j Integer) any
	rbCheckFrozen()
	rbFrozen() bool
}

// rbHashView is the same for a Hash: keys in insertion order, values by key.
type rbHashView interface {
	_Len() Integer
	_KeysAny() any
	_PairsAny() any
	_Has(k any) Boolean
	_Get(k any) any
	_Store(k, v any)
	_Delete(k any)
	_Make() any
	_Dup() any
	_Widened(k, v any) any
	rbCheckFrozen()
}

// rbAnyKey is a typed key as an untyped Hash or Set holds it: a tuple is an Array there, which an Array found equal to it must hash as.
func rbAnyKey(k any) any {
	if t, ok := k.(interface{ _Tuple() *Array[any] }); ok {
		return t._Tuple()
	}
	return rbUnbox(k)
}

// rbTupleArray is a tuple value as the Array untyped code sees (decision 22): a mixed literal (`[left, right, :name]`)
// is a Go tuple, and one held in a union reaches a dispatcher unconverted. An Array is a view already: not ok.
func rbTupleArray(recv any) (*Array[any], bool) {
	if _, ok := recv.(rbView); ok {
		return nil, false
	}
	if t, ok := recv.(interface{ _ToAny() *Array[any] }); ok {
		return t._ToAny(), true
	}
	return nil, false
}

func rbViewElems(s rbView) []any {
	n := int(s._Len())
	out := make([]any, n)
	for i := range n {
		out[i] = s._At(Integer(i))
	}
	return out
}

func rbViewSorted(s rbView) []any {
	xs := rbViewElems(s)
	rbSortStable(xs, func(a, b any) int { return int(rbCmp(rbUnbox(a), rbUnbox(b))) })
	return xs
}

func rbViewFrom(s rbView, xs []any) any {
	out := s._Make()
	v := out.(rbView)
	v._Resize(Integer(len(xs))) // one allocation of the final size: appending grew it by doubling (decision 519)
	for i, x := range xs {
		v._Set(Integer(i), x)
	}
	return out
}

// rbViewFromWide is rbViewFrom for a new Array that may mix classes (`host.split(".") + port.divmod(256)`, net-ftp's
// sendport): an Array[untyped] when an element is not s's, as MRI's holds any (decision 416). No per-instantiation
// accessor answers "is it an E", so the typed build's TypeError says it.
func rbViewFromWide(s rbView, xs []any) (out any) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(TypeErrorI); !ok {
				panic(r)
			}
			out = &Array[any]{s: xs}
		}
	}()
	return rbViewFrom(s, xs)
}

// rbViewReplace makes s hold xs (raw elements), in place.
func rbViewReplace(s rbView, xs []any) {
	s.rbCheckFrozen()
	s._Resize(0)
	for _, x := range xs {
		s._Append(x)
	}
}

// rbViewArg is an Array argument's raw elements (a view's keep their E, so a T? value round-trips), else as untyped code sees them.
func rbViewArg(v any, what string) []any {
	switch a := rbUnbox(v).(type) {
	case rbView:
		return rbViewElems(a)
	case Array_Any:
		return a._ToAny().s
	}
	panic(NewTypeError(Ref(String("no implicit conversion of " + rbClassName(v) + " into " + what))))
}

// rbViewCmp compares raw elements x and y: by the block's -1/0/1 when there is one (sort { |a, b| ... }), else <=>.
func rbViewCmp(b *rbBlockArg, x, y any) Integer {
	if b == nil {
		return rbCmp(rbUnbox(x), rbUnbox(y))
	}
	r := rbElem(b.fn(rbElem(x), rbElem(y)))
	if r == nil {
		panic(rbCmpErr(rbUnbox(x), rbUnbox(y)))
	}
	return rbCmp[any](r, Integer(0))
}

func rbViewSortedBy(s rbView, b *rbBlockArg) []any {
	if b == nil {
		return rbViewSorted(s)
	}
	xs := rbViewElems(s)
	rbSortStable(xs, func(x, y any) int { return int(rbViewCmp(b, x, y)) })
	return xs
}

// rbViewUniqBy is rbViewUniq keyed by the block's result when there is one.
func rbViewUniqBy(xs []any, b *rbBlockArg) []any {
	if b == nil {
		return rbViewUniq(xs)
	}
	seen := rbNewKeySet[any](nil)
	var out []any
	for _, x := range xs {
		k := rbUnbox(b.fn(rbElem(x)))
		if !seen.has(k) {
			seen.put(k)
			out = append(out, x)
		}
	}
	return out
}

// rbViewUniq keeps the first of each element by eql?/hash, as Array#uniq.
func rbViewUniq(xs []any) []any {
	seen := rbNewKeySet[any](nil)
	var out []any
	for _, x := range xs {
		u := rbUnbox(x)
		if !seen.has(u) {
			seen.put(u)
			out = append(out, x)
		}
	}
	return out
}

func rbViewIndex(s rbView, v any, fromEnd bool) any {
	xs := rbViewElems(s)
	for n := range xs {
		i := n
		if fromEnd {
			i = len(xs) - 1 - n
		}
		if rbEq[any](rbUnbox(xs[i]), v) {
			return Integer(i)
		}
	}
	return nil
}

func rbViewAssoc(s rbView, key any, at int) any {
	for _, x := range rbViewElems(s) {
		if a, ok := rbUnbox(x).(Array_Any); ok {
			if inner := a._ToAny().s; len(inner) > at && rbEq[any](inner[at], key) {
				return rbElem(x)
			}
		}
	}
	return nil
}

func rbViewTakeDrop(s rbView, args []any, take bool) any {
	rbArity(len(args), 1, 1)
	n := int(rbAs[Integer](args[0], "Integer"))
	what := "drop"
	if take {
		what = "take"
	}
	if n < 0 {
		panic(NewArgumentError(Ref(String("attempt to " + what + " negative size"))))
	}
	l := int(s._Len())
	n = min(n, l)
	if take {
		return s._Sub(0, Integer(n))
	}
	return s._Sub(Integer(n), Integer(l))
}

// rbViewCall answers a dynamic call of name on the view, or false when name is not one of its names.
func rbViewCall(name string, s rbView, args []any) (any, bool) { //nolint:cyclop,gocognit,gocyclo,maintidx // one switch per name, as the dispatchers are
	b, args := rbPopBlock(args) // the block forms (decision 302): sort/max/min compare with it, count/index test with it, uniq keys by it
	switch name {
	case "sort":
		rbArity(len(args), 0, 0)
		return rbViewFrom(s, rbViewSortedBy(s, b)), true
	case "sort!":
		rbArity(len(args), 0, 0)
		s.rbCheckFrozen()
		for i, x := range rbViewSortedBy(s, b) {
			s._Set(Integer(i), x)
		}
		return s, true
	case "reverse", "reverse!":
		rbArity(len(args), 0, 0)
		xs := rbViewElems(s)
		for i, j := 0, len(xs)-1; i < j; i, j = i+1, j-1 {
			xs[i], xs[j] = xs[j], xs[i]
		}
		if name == "reverse" {
			return rbViewFrom(s, xs), true
		}
		s.rbCheckFrozen()
		for i, x := range xs {
			s._Set(Integer(i), x)
		}
		return s, true
	case "compact":
		rbArity(len(args), 0, 0)
		var xs []any
		for _, x := range rbViewElems(s) {
			if rbUnbox(x) != nil {
				xs = append(xs, x)
			}
		}
		return rbViewFrom(s, xs), true
	case "include?":
		rbArity(len(args), 1, 1)
		return Boolean(rbViewIndex(s, args[0], false) != nil), true
	case "index", "find_index", "rindex":
		if b != nil && len(args) == 0 {
			return rbViewOrNil(rbViewIndexWhere(s, b, name == "rindex")), true
		}
		rbArity(len(args), 1, 1)
		return rbViewIndex(s, args[0], name == "rindex"), true
	case "count":
		rbArity(len(args), 0, 1)
		if b != nil && len(args) == 0 {
			return Integer(len(rbViewKeep(s, b, true))), true
		}
		if len(args) == 0 {
			return s._Len(), true
		}
		n := 0
		for _, x := range rbViewElems(s) {
			if rbEq[any](rbUnbox(x), args[0]) {
				n++
			}
		}
		return Integer(n), true
	case "max", "min":
		if len(args) > 0 && args[0] != nil {
			return rbViewMost(s, b, args, name == "max"), true
		}
		rbArity(len(args), 0, 1)
		var best, raw any
		for i, x := range rbViewElems(s) {
			if i == 0 {
				best, raw = rbElem(x), x
				continue
			}
			c := rbViewCmp(b, x, raw)
			if (name == "max") == (c > 0) && c != 0 {
				best, raw = rbElem(x), x
			}
		}
		return best, true
	case "join":
		rbArity(len(args), 0, 1)
		sep := String("")
		if len(args) == 1 && args[0] != nil {
			sep = rbAs[String](args[0], "String")
		}
		parts := make([]string, int(s._Len()))
		for i := range parts {
			x := rbElem(s._At(Integer(i)))
			if a, ok := x.(Array_Any); ok {
				parts[i] = string(Array_Join(a._ToAny(), sep))
				continue
			}
			parts[i] = string(rbToS(x))
		}
		return rbStrClone(String(strings.Join(parts, string(sep)))), true
	case "uniq":
		rbArity(len(args), 0, 0)
		return rbViewFrom(s, rbViewUniqBy(rbViewElems(s), b)), true
	case "uniq!":
		rbArity(len(args), 0, 0)
		s.rbCheckFrozen()
		xs := rbViewElems(s)
		u := rbViewUniqBy(xs, b)
		if len(u) == len(xs) {
			return nil, true
		}
		rbViewReplace(s, u)
		return s, true
	case "+":
		rbArity(len(args), 1, 1)
		return rbViewFromWide(s, append(rbViewElems(s), rbViewArg(args[0], "Array")...)), true
	case "-", "difference":
		drop := rbNewKeySet(rbViewArgs(args, name == "-"))
		var xs []any
		for _, x := range rbViewElems(s) {
			if !drop.has(rbUnbox(x)) {
				xs = append(xs, x)
			}
		}
		return rbViewFrom(s, xs), true
	case "&", "intersection", "intersect?":
		if name != "intersection" {
			rbArity(len(args), 1, 1)
		}
		xs := rbViewUniq(rbViewElems(s))
		for _, a := range args {
			keep := rbNewKeySet(rbViewArg(a, "Array"))
			xs = slices.DeleteFunc(xs, func(x any) bool { return !keep.has(rbUnbox(x)) })
		}
		if name == "intersect?" {
			return Boolean(len(xs) > 0), true
		}
		return rbViewFrom(s, xs), true
	case "|", "union":
		return rbViewFromWide(s, rbViewUniq(append(rbViewElems(s), rbViewArgs(args, name == "|")...))), true
	case "*":
		rbArity(len(args), 1, 1)
		if sep, ok := rbUnbox(args[0]).(String); ok {
			return rbViewCall("join", s, []any{sep})
		}
		n := int(rbAs[Integer](args[0], "Integer"))
		if n < 0 {
			panic(NewArgumentError(Ref(String("negative argument"))))
		}
		xs := rbViewElems(s)
		var out []any
		if len(xs) > 0 {
			if rbAllocTooBig(n, len(xs)*16) {
				panic(NewArgumentError(Ref(String("argument too big"))))
			}
			out = make([]any, 0, len(xs)*n)
			for range n {
				out = append(out, xs...)
			}
		}
		return rbViewFrom(s, out), true
	case "delete":
		rbArity(len(args), 1, 1)
		var found any
		var xs []any
		hit := false
		for _, x := range rbViewElems(s) {
			if rbEq[any](rbUnbox(x), args[0]) {
				found, hit = rbElem(x), true
				continue
			}
			xs = append(xs, x)
		}
		if hit {
			rbViewReplace(s, xs)
		}
		return found, true
	case "delete_at":
		rbArity(len(args), 1, 1)
		xs := rbViewElems(s)
		i := int(rbAs[Integer](args[0], "Integer"))
		if i < 0 {
			i += len(xs)
		}
		if i < 0 || i >= len(xs) {
			return nil, true
		}
		x := xs[i]
		rbViewReplace(s, append(xs[:i:i], xs[i+1:]...))
		return rbElem(x), true
	case "concat":
		s.rbCheckFrozen()
		for _, x := range rbViewArgs(args, false) {
			s._Append(x)
		}
		return s, true
	case "replace":
		rbArity(len(args), 1, 1)
		rbViewReplace(s, rbViewArg(args[0], "Array"))
		return s, true
	case "fill":
		rbArity(len(args), 1, 3)
		s.rbCheckFrozen()
		n := int(s._Len())
		from, to := 0, n
		if len(args) > 1 { // fill(v, start, len = to the end): past the end the Array grows, nil between
			if sp, isRange := rbRangeSpan(args[1], Integer(n)); isRange {
				rbArity(len(args), 1, 2)
				if sp == nil {
					panic(NewRangeError(Ref(rbInspect(args[1]) + " out of range")))
				}
				args = []any{args[0], sp.F0, sp.F1}
			}
			if st, ok := rbUnbox(args[1]).(Integer); ok {
				if from = int(st); from < 0 {
					from = max(from+n, 0)
				}
			}
			if len(args) > 2 && rbUnbox(args[2]) != nil {
				if to = from + int(rbAs[Integer](rbUnbox(args[2]), "Integer")); to < from {
					return s, true
				}
			}
		}
		for i := n; i < to; i++ { // a length of 0 past the end still grows it
			if i < from {
				s._Append(nil)
			} else {
				s._Append(args[0])
			}
		}
		for i := from; i < min(to, n); i++ {
			s._Set(Integer(i), args[0])
		}
		return s, true
	case "insert":
		rbArity(len(args), 1, -1)
		s.rbCheckFrozen()
		xs := rbViewElems(s)
		i := int(rbAs[Integer](args[0], "Integer"))
		if i < 0 {
			i += len(xs) + 1
		}
		if i < 0 {
			panic(NewIndexError(Ref(String(fmt.Sprintf("index %d too small for array; minimum: -%d", int(rbAs[Integer](args[0], "Integer")), len(xs)+1)))))
		}
		if i > len(xs) {
			rbCheckPad(i)
		}
		for len(xs) < i {
			xs = append(xs, nil)
		}
		out := append(append(append([]any{}, xs[:i]...), args[1:]...), xs[i:]...)
		rbViewReplace(s, out)
		return s, true
	case "rotate":
		rbArity(len(args), 0, 1)
		xs := rbViewElems(s)
		if len(xs) == 0 {
			return rbViewFrom(s, nil), true
		}
		n := 1
		if len(args) == 1 {
			n = int(rbAs[Integer](args[0], "Integer"))
		}
		k := ((n % len(xs)) + len(xs)) % len(xs)
		return rbViewFrom(s, append(append([]any{}, xs[k:]...), xs[:k]...)), true
	case "take":
		return rbViewTakeDrop(s, args, true), true
	case "drop":
		return rbViewTakeDrop(s, args, false), true
	case "assoc":
		rbArity(len(args), 1, 1)
		return rbViewAssoc(s, args[0], 0), true
	case "rassoc":
		rbArity(len(args), 1, 1)
		return rbViewAssoc(s, args[0], 1), true
	case "transpose":
		rbArity(len(args), 0, 0)
		return rbTransposeAny(rbViewElems(s)), true
	case "flatten", "flatten!":
		rbArity(len(args), 0, 1)
		depth := -1
		if len(args) == 1 {
			depth = int(rbAs[Integer](args[0], "Integer"))
		}
		xs := rbViewElems(s)
		nested := false
		for i, x := range xs {
			xs[i] = rbElem(x)
			if _, isArr := xs[i].(Array_Any); isArr {
				nested = true
			}
		}
		if name == "flatten!" {
			s.rbCheckFrozen()
			a, untyped := s.(*Array[any]) // a typed E cannot hold what its nested Arrays held (decision 92): nil, as the typed path
			if !nested || !untyped {
				return nil, true
			}
			out := &Array[any]{}
			rbFlattenInto(out, a.s, depth)
			a.s = out.s
			return s, true
		}
		if !nested {
			return rbViewFrom(s, rbViewElems(s)), true
		}
		out := &Array[any]{}
		rbFlattenInto(out, xs, depth)
		return out, true
	default:
	}
	return nil, false
}

// rbHashViewArg is a Hash argument as a view (raw values round-trip), else its untyped copy, which is one too.
func rbHashViewArg(v any) rbHashView {
	switch h := rbUnbox(v).(type) {
	case rbHashView:
		return h
	case Hash_Any:
		return h._ToAny()
	case interface{ DynToHash(...any) any }: // MRI's implicit to_hash (rubocop's `base_hash.merge(config)` of a Config)
		return rbHashViewArg(h.DynToHash())
	}
	panic(NewTypeError(Ref(String("no implicit conversion of " + rbClassName(v) + " into Hash"))))
}

func rbHashViewKeys(s rbHashView) []any {
	return s._KeysAny().([]any)
}

func rbHashViewCopy(s rbHashView) rbHashView {
	return s._Dup().(rbHashView)
}

// rbHashViewMerge stores each argument's entries in out; a block among args resolves a key both hold. With widen (merge, whose out is a new
// Hash) an entry out's types cannot hold makes it an untyped one: `{ a: 1 }.merge(b: "x")`. It answers out.
func rbHashViewMerge(out rbHashView, args []any, widen bool) rbHashView {
	blk, others := rbPopBlock(args)
	for _, a := range others {
		other := rbHashViewArg(a)
		for _, k := range rbHashViewKeys(other) {
			v := other._Get(k)
			if blk != nil && out._Has(k) {
				v = blk.fn(rbElem(k), rbElem(out._Get(k)), rbElem(v))
			}
			if widen {
				if w, ok := out._Widened(k, v).(rbHashView); ok {
					out = w
				}
			}
			out._Store(k, v)
		}
	}
	return out
}

// rbHashViewCall answers a dynamic call of name on a Hash's view, or false when name is not one of its names.
func rbHashViewCall(name string, s rbHashView, args []any) (any, bool) { //nolint:cyclop,gocognit,gocyclo // one switch per name
	if b, rest := rbPopBlock(args); b == nil { // a forwarder's `&block` the caller did not give is not an argument (rubocop's Config#replace)
		args = rest
	}
	switch name {
	case "<", "<=", ">", ">=": // subset and superset, values by == (rubocop's `@options > { cache: 'false' }`)
		rbArity(len(args), 1, 1)
		a, b := s, rbHashViewArg(args[0])
		if name[0] == '>' {
			a, b = b, a
		}
		ka, kb := rbHashViewKeys(a), rbHashViewKeys(b)
		if len(ka) > len(kb) || len(name) == 1 && len(ka) == len(kb) {
			return Boolean(false), true
		}
		for _, k := range ka {
			if !b._Has(k) || !rbEq[any](rbUnbox(a._Get(k)), rbUnbox(b._Get(k))) {
				return Boolean(false), true
			}
		}
		return Boolean(true), true
	case "merge":
		return rbHashViewMerge(rbHashViewCopy(s), args, true), true
	case "merge!", "update":
		s.rbCheckFrozen()
		rbHashViewMerge(s, args, false)
		return s, true
	case "except", "slice":
		ks := rbNewKeySet(args)
		out := s._Make().(rbHashView)
		if name == "slice" {
			for _, k := range args {
				if s._Has(k) {
					out._Store(k, s._Get(k))
				}
			}
			return out, true
		}
		for _, k := range rbHashViewKeys(s) {
			if !ks.has(rbUnbox(k)) {
				out._Store(k, s._Get(k))
			}
		}
		return out, true
	case "to_h":
		rbArity(len(args), 0, 0)
		return s, true // MRI's Hash#to_h without a block is self
	case "compact":
		rbArity(len(args), 0, 0)
		out := s._Make().(rbHashView)
		for _, k := range rbHashViewKeys(s) {
			if v := s._Get(k); rbUnbox(v) != nil {
				out._Store(k, v)
			}
		}
		return out, true
	case "compact!":
		rbArity(len(args), 0, 0)
		s.rbCheckFrozen()
		changed := false
		for _, k := range rbHashViewKeys(s) {
			if rbUnbox(s._Get(k)) == nil {
				s._Delete(k)
				changed = true
			}
		}
		if !changed {
			return nil, true
		}
		return s, true
	case "flatten":
		rbArity(len(args), 0, 1)
		depth := Integer(1)
		if len(args) == 1 {
			depth = rbAs[Integer](args[0], "Integer")
		}
		out := &Array[any]{}
		for _, k := range rbHashViewKeys(s) {
			if depth == 0 {
				out.s = append(out.s, &Array[any]{s: []any{rbElem(k), rbElem(s._Get(k))}})
				continue
			}
			out.s = append(out.s, rbElem(k), rbElem(s._Get(k)))
		}
		if depth < 0 || depth > 1 {
			return Array_Flatten(out, max(depth-1, -1)), true
		}
		return out, true
	case "value?", "has_value?":
		rbArity(len(args), 1, 1)
		for _, k := range rbHashViewKeys(s) {
			if rbEq[any](rbUnbox(s._Get(k)), args[0]) {
				return Boolean(true), true
			}
		}
		return Boolean(false), true
	case "key":
		rbArity(len(args), 1, 1)
		for _, k := range rbHashViewKeys(s) {
			if rbEq[any](rbUnbox(s._Get(k)), args[0]) {
				return rbElem(k), true
			}
		}
		return nil, true
	case "replace":
		rbArity(len(args), 1, 1)
		s.rbCheckFrozen()
		other := rbHashViewArg(args[0])
		for _, k := range rbHashViewKeys(s) {
			s._Delete(k)
		}
		for _, k := range rbHashViewKeys(other) {
			s._Store(k, other._Get(k))
		}
		return s, true
	default:
	}
	return nil, false
}

// rbViewYield calls a dynamic call's block with the elements as Ruby sees them (an Array? element is its Array, not the
// pointer that holds it: decision 665), or raises as a missing yield does.
func rbViewYield(b *rbBlockArg, xs ...any) any {
	if b == nil {
		panic(NewLocalJumpError(Ref(String("no block given (yield)"))))
	}
	for i, x := range xs {
		xs[i] = rbElem(x)
	}
	return b.fn(xs...)
}

// rbViewTest is the block's result for x as a condition: a raw E result (an Integer? element's nil pointer) unboxed first.
func rbViewTest(b *rbBlockArg, xs ...any) bool {
	return rbTruthy(rbUnbox(rbViewYield(b, xs...)))
}

// rbViewLive is a live loop's bound: i is still inside s, read again each pass, as MRI's each sees what the block appends.
func rbViewLive(s rbView, i int) bool { return i < int(s._Len()) }

// rbViewKeep is the raw elements whose block result is truthy (or falsy when keep is false).
func rbViewKeep(s rbView, b *rbBlockArg, keep bool) []any {
	var out []any
	for _, x := range rbViewElems(s) {
		if rbViewTest(b, x) == keep {
			out = append(out, x)
		}
	}
	return out
}

// rbViewKeepBang is select!/reject!/keep_if/delete_if: in place, nil when nothing changed unless always.
func rbViewKeepBang(s rbView, b *rbBlockArg, keep, always bool) any {
	s.rbCheckFrozen()
	n := int(s._Len())
	xs := rbViewKeep(s, b, keep)
	if len(xs) == n && !always {
		return nil
	}
	rbViewReplace(s, xs)
	return s
}

// rbViewBy is the element whose block key is greatest (max_by) or least, as its Ruby value.
func rbViewBy(s rbView, b *rbBlockArg, most bool) any {
	var best, key any
	for i, x := range rbViewElems(s) {
		k := rbUnbox(rbViewYield(b, x))
		if i == 0 {
			best, key = x, k
			continue
		}
		if c := rbCmp(k, key); most && c > 0 || !most && c < 0 {
			best, key = x, k
		}
	}
	return rbElem(best)
}

// rbViewSortBy is the raw elements ordered by their block keys, stable as the typed path.
func rbViewSortBy(s rbView, b *rbBlockArg) []any {
	xs := rbViewElems(s)
	keys := make([]any, len(xs))
	for i, x := range xs {
		keys[i] = rbUnbox(rbViewYield(b, x))
	}
	idx := make([]int, len(xs))
	for i := range idx {
		idx[i] = i
	}
	rbSortStable(idx, func(i, j int) int { return int(rbCmp(keys[i], keys[j])) })
	out := make([]any, len(xs))
	for i, j := range idx {
		out[i] = xs[j]
	}
	return out
}

// rbViewBsearch is the index bsearch finds (rbArrayBsearch over the view); -1 when none.
func rbViewBsearch(s rbView, b *rbBlockArg) int {
	return rbArrayBsearch(int(s._Len()), func(i int) any { return rbViewYield(b, s._At(Integer(i))) })
}

// rbViewIndexWhere is the first (or, fromEnd, last) index whose block result is truthy, or -1.
func rbViewIndexWhere(s rbView, b *rbBlockArg, fromEnd bool) int {
	n := int(s._Len())
	for k := range n {
		i := k
		if fromEnd {
			i = n - 1 - k
		}
		if rbViewTest(b, s._At(Integer(i))) {
			return i
		}
	}
	return -1
}

func rbViewOrNil(i int) any {
	if i < 0 {
		return nil
	}
	return Integer(i)
}

// rbViewSizeArg is each_slice/each_cons's size: positive, else ArgumentError with MRI's message.
func rbViewSizeArg(args []any, msg string) int {
	rbArity(len(args), 1, 1)
	n := int(rbAs[Integer](args[0], "Integer"))
	if n <= 0 {
		panic(NewArgumentError(Ref(String(msg))))
	}
	return n
}

// rbViewBlockCall answers a block-taking whole-array name on the view (decision 302): one body for every element type,
// where each Array[E] instantiation compiled a wrapper and the Enumerable chain it names. Blocks get raw elements.
func rbViewBlockCall(name string, s rbView, args []any) (any, bool) { //nolint:cyclop,gocognit,gocyclo,maintidx // one switch per name, as the dispatchers are
	b, args := rbPopBlock(args)
	if b == nil { // without a block: an Array standing in for the Enumerator, as the prelude's __each_enum twins (regexp_parser's `expressions.reverse_each.find { }`)
		switch name {
		case "each":
			rbArity(len(args), 0, 0)
			return &Array[any]{s: slices.Clone(rbViewElems(s))}, true
		case "each_entry": // a real Enumerator: Enumerator::Product pulls it with next
			rbArity(len(args), 0, 0)
			return rbEnumOf(slices.Values(slices.Clone(rbViewElems(s))), any(s), "each_entry", nil, nil), true
		case "reverse_each":
			rbArity(len(args), 0, 0)
			return rbEnumOf(rbReverseSeq(slices.Values(rbViewElems(s))), any(s), "reverse_each", func() *Integer { n := s._Len(); return &n }, nil), true
		case "filter_map": // its with_index keeps the block's truthy results (prism's `unescaped.filter_map.with_index { }`, decision 496)
			rbArity(len(args), 0, 0)
			return &Enumerator_FilterMap[any]{items: &Array[any]{s: slices.Clone(rbViewElems(s))}}, true
		case "each_with_index":
			rbArity(len(args), 0, 0)
			out := &Array[any]{}
			for i, x := range rbViewElems(s) {
				out.s = append(out.s, &Array[any]{s: []any{x, Integer(i)}})
			}
			return out, true
		case "each_index":
			rbArity(len(args), 0, 0)
			out := &Array[any]{}
			for i := range rbViewElems(s) {
				out.s = append(out.s, Integer(i))
			}
			return out, true
		}
	}
	switch name {
	case "each", "each_entry":
		rbArity(len(args), 0, 0)
		for i := 0; rbViewLive(s, i); i++ { // MRI's each sees elements the block appends
			rbViewYield(b, s._At(Integer(i)))
		}
		return s, true
	case "each_with_index":
		rbArity(len(args), 0, 0)
		for i := 0; rbViewLive(s, i); i++ {
			rbViewYield(b, s._At(Integer(i)), Integer(i))
		}
		return s, true
	case "each_index":
		rbArity(len(args), 0, 0)
		for i := 0; rbViewLive(s, i); i++ {
			rbViewYield(b, Integer(i))
		}
		return s, true
	case "reverse_each":
		rbArity(len(args), 0, 0)
		for _, x := range slices.Backward(rbViewElems(s)) {
			rbViewYield(b, x)
		}
		return s, true
	case "each_slice", "each_cons":
		msg := "invalid slice size"
		if name == "each_cons" {
			msg = "invalid size"
		}
		n := rbViewSizeArg(args, msg)
		xs := rbViewElems(s)
		if name == "each_slice" {
			for i := 0; i < len(xs); i += n {
				rbViewYield(b, rbViewFrom(s, xs[i:min(i+n, len(xs))]))
			}
		} else {
			for i := 0; i+n <= len(xs); i++ {
				rbViewYield(b, rbViewFrom(s, xs[i:i+n]))
			}
		}
		return s, true
	case "cycle":
		rbArity(len(args), 0, 1)
		times := -1
		if len(args) == 1 && args[0] != nil {
			times = max(int(rbAs[Integer](args[0], "Integer")), 0)
		}
		for k := 0; times < 0 || k < times; k++ {
			if s._Len() == 0 {
				break
			}
			for i := 0; rbViewLive(s, i); i++ {
				rbViewYield(b, s._At(Integer(i)))
			}
		}
		return nil, true
	case "first":
		rbArity(len(args), 0, 1)
		if len(args) == 0 {
			if s._Len() == 0 {
				return nil, true
			}
			return rbElem(s._At(0)), true
		}
		n := int(rbAs[Integer](args[0], "Integer"))
		if n < 0 {
			panic(NewArgumentError(Ref(String("negative array size"))))
		}
		return s._Sub(0, Integer(min(n, int(s._Len())))), true
	case "filter_map":
		rbArity(len(args), 0, 0)
		out := &Array[any]{}
		for _, x := range rbViewElems(s) {
			if v := rbElem(rbViewYield(b, x)); rbTruthy(v) {
				out.s = append(out.s, v)
			}
		}
		return out, true
	case "select", "filter", "find_all":
		rbArity(len(args), 0, 0)
		return rbViewFrom(s, rbViewKeep(s, b, true)), true
	case "reject":
		rbArity(len(args), 0, 0)
		return rbViewFrom(s, rbViewKeep(s, b, false)), true
	case "select!", "filter!", "keep_if":
		rbArity(len(args), 0, 0)
		return rbViewKeepBang(s, b, true, name == "keep_if"), true
	case "reject!", "delete_if":
		rbArity(len(args), 0, 0)
		return rbViewKeepBang(s, b, false, name == "delete_if"), true
	case "map!", "collect!":
		rbArity(len(args), 0, 0)
		s.rbCheckFrozen()
		for i := 0; rbViewLive(s, i); i++ {
			s._Set(Integer(i), rbViewYield(b, s._At(Integer(i))))
		}
		return s, true
	case "find", "detect":
		rbArity(len(args), 0, 0)
		if i := rbViewIndexWhere(s, b, false); i >= 0 {
			return rbElem(s._At(Integer(i))), true
		}
		return nil, true
	case "rfind":
		rbArity(len(args), 0, 0)
		if i := rbViewIndexWhere(s, b, true); i >= 0 {
			return rbElem(s._At(Integer(i))), true
		}
		return nil, true
	case "inject", "reduce":
		rbArity(len(args), 0, 1)
		xs := rbViewElems(s)
		var memo any
		if len(args) == 1 {
			memo = args[0]
		} else if len(xs) > 0 {
			memo, xs = xs[0], xs[1:]
		}
		for _, x := range xs {
			memo = rbViewYield(b, memo, x)
		}
		return rbElem(memo), true
	case "each_with_object":
		rbArity(len(args), 1, 1)
		for _, x := range rbViewElems(s) {
			rbViewYield(b, x, args[0])
		}
		return args[0], true
	case "sort_by":
		rbArity(len(args), 0, 0)
		return rbViewFrom(s, rbViewSortBy(s, b)), true
	case "sort_by!":
		rbArity(len(args), 0, 0)
		s.rbCheckFrozen()
		rbViewReplace(s, rbViewSortBy(s, b))
		return s, true
	case "max_by", "min_by":
		rbArity(len(args), 0, 0)
		return rbViewBy(s, b, name == "max_by"), true
	case "take_while", "drop_while":
		rbArity(len(args), 0, 0)
		xs := rbViewElems(s)
		n := 0
		for n < len(xs) && rbViewTest(b, xs[n]) {
			n++
		}
		if name == "take_while" {
			return rbViewFrom(s, xs[:n]), true
		}
		return rbViewFrom(s, xs[n:]), true
	case "bsearch":
		rbArity(len(args), 0, 0)
		if i := rbViewBsearch(s, b); i >= 0 {
			return rbElem(s._At(Integer(i))), true
		}
		return nil, true
	case "bsearch_index":
		rbArity(len(args), 0, 0)
		return rbViewOrNil(rbViewBsearch(s, b)), true
	default:
	}
	return nil, false
}

// rbViewPredicate answers all?/any?/none?/one? with a block, a pattern (===) or neither (truthiness); its own function
// so only programs that call one of them dynamically keep the === dispatcher.
func rbViewPredicate(name string, s rbView, args []any) (any, bool) {
	b, args := rbPopBlock(args)
	rbArity(len(args), 0, 1)
	test := func(x any) bool {
		x = rbElem(x)
		switch {
		case len(args) == 1:
			return rbTruthy(rbDynOp_eqq(rbCall, args[0], x))
		case b != nil:
			return rbTruthy(rbUnbox(b.fn(x)))
		}
		return rbTruthy(rbUnbox(x))
	}
	hits := 0
	for _, x := range rbViewElems(s) {
		if !test(x) {
			if name == "all?" {
				return Boolean(false), true
			}
			continue
		}
		hits++
		if name == "any?" || name == "none?" || name == "one?" && hits > 1 {
			return Boolean(name == "any?"), true
		}
	}
	return Boolean(name != "any?" && (name != "one?" || hits == 1)), true
}

// rbViewSum is sum(init = 0) with an optional block: Integers add natively, Floats with rbSummer's compensation, anything
// else through +.
func rbViewSum(_ string, s rbView, args []any) (any, bool) {
	b, args := rbPopBlock(args)
	rbArity(len(args), 0, 1)
	var acc any = Integer(0)
	if len(args) == 1 {
		acc = args[0]
	}
	var fs rbSummer // the Float sum acc is, once there is one
	for _, x := range rbViewElems(s) {
		v := rbElem(x)
		if b != nil {
			v = rbElem(b.fn(rbElem(x)))
		}
		switch a := acc.(type) {
		case Integer:
			if n, ok := v.(Integer); ok {
				acc = a.Op_plus(n)
				continue
			}
			if f, ok := v.(Float); ok {
				fs = rbSummer{f: float64(a), floating: true}
				fs.addFloat(float64(f))
				acc = fs.result()
				continue
			}
		case Float:
			if !fs.floating {
				fs = rbSummer{f: float64(a), floating: true}
			}
			switch n := v.(type) {
			case Float:
				fs.addFloat(float64(n))
				acc = fs.result()
				continue
			case Integer:
				fs.addFloat(float64(n))
				acc = fs.result()
				continue
			case *Rational:
				fs.add(n)
				acc = fs.result()
				continue
			}
		}
		fs = rbSummer{}
		acc = rbDynOp_plus(rbCall, acc, v)
	}
	return acc, true
}

// rbHashViewKeep is a copy of s with the pairs whose block result (two arguments, key and value, as Hash#select yields)
// is truthy, or falsy when keep is false.
func rbHashViewKeep(s rbHashView, b *rbBlockArg, keep bool) rbHashView {
	out := s._Make().(rbHashView)
	for _, k := range rbHashViewKeys(s) {
		v := s._Get(k)
		if rbViewTest(b, k, v) == keep {
			out._Store(k, v)
		}
	}
	return out
}

// rbHashViewKeepBang is select!/reject!/keep_if/delete_if: in place, nil when nothing changed unless always.
func rbHashViewKeepBang(s rbHashView, b *rbBlockArg, keep, always bool) any {
	s.rbCheckFrozen()
	changed := false
	for _, k := range rbHashViewKeys(s) {
		if rbViewTest(b, k, s._Get(k)) != keep {
			s._Delete(k)
			changed = true
		}
	}
	if !changed && !always {
		return nil
	}
	return s
}

func rbHashViewPairs(s rbHashView) []any {
	return s._PairsAny().([]any)
}

// rbHashViewBlockCall answers a block-taking Hash name on the view (decision 302), yielding what each per-shape
// wrapper yielded: the pair (a [K, V] tuple) for iteration and Enumerable names, key and value for the select family.
func rbHashViewBlockCall(name string, s rbHashView, args []any) (any, bool) { //nolint:cyclop,gocognit,gocyclo,maintidx // one switch per name
	b, args := rbPopBlock(args)
	switch name {
	case "each", "each_pair", "each_entry":
		rbArity(len(args), 0, 0)
		for _, p := range rbHashViewPairs(s) {
			rbViewYield(b, p)
		}
		return s, true
	case "each_key":
		rbArity(len(args), 0, 0)
		if b == nil { // without a block: the keys as an Array standing in for the Enumerator, as an Array's blockless each does (rubocop's `hash.each_key.with_object([])`)
			return &Array[any]{s: slices.Clone(rbHashViewKeys(s))}, true
		}
		for _, k := range rbHashViewKeys(s) {
			rbViewYield(b, k)
		}
		return s, true
	case "each_value":
		rbArity(len(args), 0, 0)
		if b == nil {
			keys := rbHashViewKeys(s)
			vals := make([]any, len(keys))
			for i, k := range keys {
				vals[i] = s._Get(k)
			}
			return &Array[any]{s: vals}, true
		}
		for _, k := range rbHashViewKeys(s) {
			rbViewYield(b, s._Get(k))
		}
		return s, true
	case "each_with_index":
		rbArity(len(args), 0, 0)
		for i, p := range rbHashViewPairs(s) {
			rbViewYield(b, p, Integer(i))
		}
		return s, true
	case "each_slice", "each_cons":
		msg := "invalid slice size"
		if name == "each_cons" {
			msg = "invalid size"
		}
		n := rbViewSizeArg(args, msg)
		ps := rbHashViewPairs(s)
		if name == "each_slice" {
			for i := 0; i < len(ps); i += n {
				rbViewYield(b, &Array[any]{s: slices.Clone(ps[i:min(i+n, len(ps))])})
			}
		} else {
			for i := 0; i+n <= len(ps); i++ {
				rbViewYield(b, &Array[any]{s: slices.Clone(ps[i : i+n])})
			}
		}
		return s, true
	case "cycle":
		rbArity(len(args), 0, 1)
		times := -1
		if len(args) == 1 && args[0] != nil {
			times = max(int(rbAs[Integer](args[0], "Integer")), 0)
		}
		for k := 0; times < 0 || k < times; k++ {
			ps := rbHashViewPairs(s)
			if len(ps) == 0 {
				break
			}
			for _, p := range ps {
				rbViewYield(b, p)
			}
		}
		return nil, true
	case "select", "filter":
		rbArity(len(args), 0, 0)
		return rbHashViewKeep(s, b, true), true
	case "reject":
		rbArity(len(args), 0, 0)
		return rbHashViewKeep(s, b, false), true
	case "select!", "filter!", "keep_if":
		rbArity(len(args), 0, 0)
		return rbHashViewKeepBang(s, b, true, name == "keep_if"), true
	case "reject!", "delete_if":
		rbArity(len(args), 0, 0)
		return rbHashViewKeepBang(s, b, false, name == "delete_if"), true
	case "count":
		rbArity(len(args), 0, 1)
		if len(args) == 1 {
			n := 0
			for _, p := range rbHashViewPairs(s) {
				if rbEq[any](rbUnbox(p), args[0]) {
					n++
				}
			}
			return Integer(n), true
		}
		if b == nil {
			return s._Len(), true
		}
		n := 0
		for _, p := range rbHashViewPairs(s) {
			if rbViewTest(b, p) {
				n++
			}
		}
		return Integer(n), true
	case "find", "detect":
		rbArity(len(args), 0, 0)
		for _, p := range rbHashViewPairs(s) {
			if rbViewTest(b, p) {
				return p, true
			}
		}
		return nil, true
	case "inject", "reduce":
		rbArity(len(args), 0, 1)
		ps := rbHashViewPairs(s)
		var memo any
		if len(args) == 1 {
			memo = args[0]
		} else if len(ps) > 0 {
			memo, ps = ps[0], ps[1:]
		}
		for _, p := range ps {
			memo = rbViewYield(b, memo, p)
		}
		return rbElem(memo), true
	case "each_with_object":
		rbArity(len(args), 1, 1)
		for _, p := range rbHashViewPairs(s) {
			rbViewYield(b, p, args[0])
		}
		return args[0], true
	case "transform_values!":
		rbArity(len(args), 0, 0)
		s.rbCheckFrozen()
		for _, k := range rbHashViewKeys(s) {
			s._Store(k, rbViewYield(b, s._Get(k)))
		}
		return s, true
	case "transform_keys!": // as Hash#transform_keys! and __transform_keys_bang_1; the Hash of names first, then the block
		rbArity(len(args), 0, 1)
		var names rbHashView
		if len(args) == 1 {
			names = rbHashViewArg(args[0])
		} else if b == nil {
			return nil, false
		}
		s.rbCheckFrozen()
		seen := s._Make().(rbHashView)
		keys := rbHashViewKeys(s)
		vals := make([]any, len(keys))
		for i, k := range keys {
			vals[i] = s._Get(k)
		}
		for i, k := range keys {
			nk := k
			if names != nil && bool(names._Has(k)) {
				nk = rbUnbox(names._Get(k))
			} else if b != nil {
				nk = rbUnbox(rbViewYield(b, k))
			}
			if !seen._Has(k) {
				s._Delete(k)
			}
			s._Store(nk, vals[i])
			seen._Store(nk, vals[i])
		}
		return s, true
	default:
	}
	return nil, false
}

// rbHashViewPredicate is all?/any?/none?/one? on a Hash's pairs: pattern (===), block or truthiness, as rbViewPredicate.
func rbHashViewPredicate(name string, s rbHashView, args []any) (any, bool) {
	b, args := rbPopBlock(args)
	rbArity(len(args), 0, 1)
	hits := 0
	for _, p := range rbHashViewPairs(s) {
		var ok bool
		switch {
		case len(args) == 1:
			ok = rbTruthy(rbDynOp_eqq(rbCall, args[0], p))
		case b != nil:
			ok = rbTruthy(rbUnbox(b.fn(p)))
		default:
			ok = true // a pair is never nil or false
		}
		if !ok {
			if name == "all?" {
				return Boolean(false), true
			}
			continue
		}
		hits++
		if name == "any?" || name == "none?" || name == "one?" && hits > 1 {
			return Boolean(name == "any?"), true
		}
	}
	return Boolean(name != "any?" && (name != "one?" || hits == 1)), true
}

// rbViewCore answers the element-level Array methods (fetch, [], []=, push, pop, shift, ...) on the view, as the
// prelude's bodies do: one body for every element type instead of a _DynGen case and its callees per type (decision 304).
func rbViewCore(name string, s rbView, args []any) (any, bool) { //nolint:cyclop,gocognit,gocyclo,maintidx // one switch per name, as the dispatchers are
	b, args := rbPopBlock(args)
	n := s._Len()
	switch name {
	case "length", "size":
		rbArity(len(args), 0, 0)
		return n, true
	case "empty?":
		rbArity(len(args), 0, 0)
		return Boolean(n == 0), true
	case "frozen?":
		rbArity(len(args), 0, 0)
		return Boolean(s.rbFrozen()), true
	case "to_a", "to_ary", "entries", "deconstruct", "itself":
		rbArity(len(args), 0, 0)
		return s, true
	case "dup":
		rbArity(len(args), 0, 0)
		return s._Sub(0, s._Len()), true
	case "clear":
		rbArity(len(args), 0, 0)
		s.rbCheckFrozen()
		s._Resize(0)
		return s, true
	case "[]", "slice":
		if len(args) == 2 {
			return rbViewIdx2(s, rbAs[Integer](args[0], "Integer"), rbAs[Integer](args[1], "Integer")), true
		}
		rbArity(len(args), 1, 1)
		if sl, ok := rbRangeSlice(args[0], n); ok {
			if sl == nil {
				return nil, true
			}
			return rbViewIdx2(s, sl.F0, sl.F1), true
		}
		return rbViewAt(s, rbAs[Integer](args[0], "Integer")), true
	case "at":
		rbArity(len(args), 1, 1)
		return rbViewAt(s, rbAs[Integer](args[0], "Integer")), true
	case "fetch":
		rbArity(len(args), 1, 2)
		i := rbAs[Integer](args[0], "Integer")
		if i >= -n && i < n {
			return rbViewAt(s, i), true
		}
		switch {
		case b != nil:
			return b.fn(i), true
		case len(args) == 2:
			return args[1], true
		}
		panic(NewIndexError(Ref(String(fmt.Sprintf("index %d outside of array bounds: %d...%d", i, -n, n)))))
	case "fetch_values":
		var out []any
		for _, a := range args {
			i := rbAs[Integer](a, "Integer")
			if i < -n || i >= n {
				panic(NewIndexError(Ref(String(fmt.Sprintf("index %d outside of array bounds: %d...%d", i, -n, n)))))
			}
			out = append(out, s._At(rbViewNorm(i, n)))
		}
		return rbViewFrom(s, out), true
	case "dig":
		rbArity(len(args), 1, -1)
		rbAs[Integer](args[0], "Integer")
		return rbDig(s, args), true
	case "last":
		if len(args) == 1 {
			k := rbAs[Integer](args[0], "Integer")
			if k < 0 {
				panic(NewArgumentError(Ref(String("negative array size"))))
			}
			return s._Sub(max(n-k, 0), n), true
		}
		rbArity(len(args), 0, 0)
		return rbViewAt(s, -1), true
	case "[]=":
		return rbViewIdxSet(s, args), true
	case "<<", "push", "append":
		if name == "<<" {
			rbArity(len(args), 1, 1)
		}
		xs := rbViewChecked(s, args)
		s.rbCheckFrozen()
		for _, x := range xs {
			s._Append(x)
		}
		return s, true
	case "unshift", "prepend":
		xs := rbViewChecked(s, args)
		s.rbCheckFrozen()
		rbViewReplace(s, append(xs, rbViewElems(s)...))
		return s, true
	case "pop", "shift":
		rbArity(len(args), 0, 1)
		s.rbCheckFrozen()
		if len(args) == 1 {
			return rbViewCut(s, rbAs[Integer](args[0], "Integer"), name == "pop"), true
		}
		if n == 0 {
			return nil, true
		}
		if name == "pop" {
			x := s._At(n - 1)
			s._Resize(n - 1)
			return rbElem(x), true
		}
		x := s._At(0)
		s._Drop(1)
		return rbElem(x), true
	case "shuffle", "shuffle!":
		rbArity(len(args), 0, 1)
		xs := rbViewElems(s)
		rbShuffle(xs, &rbViewRandom(args, 0).mt)
		if name == "shuffle" {
			return rbViewFrom(s, xs), true
		}
		rbViewReplace(s, xs)
		return s, true
	case "sample":
		rbArity(len(args), 0, 2)
		count := -1 // no count: one element or nil
		opts := 0
		if len(args) > 0 {
			if _, ok := args[0].(*Hash[Symbol, *Random]); !ok {
				count, opts = int(rbAs[Integer](args[0], "Integer")), 1
				if count < 0 {
					panic(NewArgumentError(Ref(String("negative sample number"))))
				}
			}
		}
		rng := rbViewRandom(args, opts)
		if count < 0 {
			if idx := rbSampleIdx(1, int(n), &rng.mt); len(idx) > 0 {
				return rbElem(s._At(Integer(idx[0]))), true
			}
			return nil, true
		}
		var out []any
		for _, i := range rbSampleIdx(count, int(n), &rng.mt) {
			out = append(out, s._At(Integer(i)))
		}
		return rbViewFrom(s, out), true
	}
	return nil, false
}

// rbViewArgs is the elements of every Array in args, in order; op is an operator, which takes one.
func rbViewArgs(args []any, op bool) []any {
	if op {
		rbArity(len(args), 1, 1)
	}
	out := make([]any, 0, len(args))
	for _, a := range args {
		out = append(out, rbViewArg(a, "Array")...)
	}
	return out
}

// rbViewMost is max(n) or min(n): the n first of the sorted elements, from the largest for max.
func rbViewMost(s rbView, b *rbBlockArg, args []any, most bool) any {
	rbArity(len(args), 0, 1)
	n := int(rbAs[Integer](args[0], "Integer"))
	if n < 0 {
		panic(NewArgumentError(Ref(String(fmt.Sprintf("negative size (%d)", n)))))
	}
	xs := rbViewSortedBy(s, b)
	if most {
		slices.Reverse(xs)
	}
	return rbViewFrom(s, xs[:min(n, len(xs))])
}

// rbViewCut takes n elements off the end or the front (pop(n), shift(n)) and answers them.
func rbViewCut(s rbView, k Integer, end bool) any {
	if k < 0 {
		panic(NewArgumentError(Ref(String("negative array size"))))
	}
	n := s._Len()
	k = min(k, n)
	if end {
		out := s._Sub(n-k, n)
		s._Resize(n - k)
		return out
	}
	out := s._Sub(0, k)
	s._Drop(k)
	return out
}

// rbViewRows answers what makes Arrays of the elements: zip and product, for any number of Arrays, and values_at.
func rbViewRows(name string, s rbView, args []any) (any, bool) {
	b, args := rbPopBlock(args)
	if b != nil {
		return nil, false
	}
	xs := rbViewElems(s)
	for i, x := range xs {
		xs[i] = rbElem(x)
	}
	if name == "values_at" {
		return rbViewValuesAt(xs, s, args), true
	}
	lists := make([][]any, len(args))
	for i, a := range args {
		if name == "product" {
			lists[i] = rbViewArg(a, "Array")
		} else if en, ok := rbEnumElems(rbUnbox(a)); ok {
			lists[i] = en.s
		} else {
			panic(NewTypeError(Ref(String("wrong argument type " + rbClassName(a) + " (must respond to :each)"))))
		}
		lists[i] = slices.Clone(lists[i])
		for j, x := range lists[i] {
			lists[i][j] = rbElem(x)
		}
	}
	rows := make([][]any, len(xs))
	for i, x := range xs {
		rows[i] = []any{x}
	}
	for _, l := range lists {
		if name == "zip" {
			for i := range rows {
				var x any
				if i < len(l) {
					x = l[i]
				}
				rows[i] = append(rows[i], x)
			}
			continue
		}
		next := make([][]any, 0, len(rows)*len(l))
		for _, row := range rows {
			for _, x := range l {
				next = append(next, append(slices.Clone(row), x))
			}
		}
		rows = next
	}
	out := &Array[any]{s: make([]any, len(rows))}
	for i, row := range rows {
		out.s[i] = &Array[any]{s: row}
	}
	return out, true
}

func rbViewValuesAt(xs []any, s rbView, args []any) any {
	n := Integer(len(xs))
	out := make([]any, 0, len(args))
	for _, a := range args {
		sp, ok := rbRangeSpan(a, n)
		if !ok {
			out = append(out, rbViewAt(s, rbAs[Integer](a, "Integer")))
			continue
		}
		if sp == nil {
			panic(NewRangeError(Ref(rbInspect(a) + " out of range")))
		}
		for i := sp.F0; i < sp.F0+sp.F1; i++ {
			out = append(out, rbViewAt(s, i))
		}
	}
	if slices.Contains(out, nil) { // past the end: no typed Array holds a nil
		return &Array[any]{s: out}
	}
	return rbViewFrom(s, out)
}

// rbViewNorm is index i counted from the end when negative.
func rbViewNorm(i, n Integer) Integer {
	if i < 0 {
		return i + n
	}
	return i
}

// rbViewEnum reads a typed Array in place by index, as Array#each does: no Array[untyped] copy, and find/any? stop early (decision 517).
func rbViewEnum(recv any, elems func(any) *Array[any]) *Enumerator[any] {
	if o, ok := rbDelegateObj(recv); ok {
		recv = o
	}
	if a, ok := recv.(*Array[any]); ok { // most receivers at boot: no per-element interface call
		return &Enumerator[any]{seq: func(yield func(any) bool) {
			for i := 0; ; i++ { // the length is read each step: the block may push
				if i >= len(a.s) || !yield(a.s[i]) {
					return
				}
			}
		}}
	}
	v, ok := recv.(rbView)
	if !ok {
		v = elems(recv)
	}
	return &Enumerator[any]{seq: func(yield func(any) bool) {
		for i := Integer(0); i < v._Len(); i++ {
			if !yield(rbElem(v._At(i))) {
				return
			}
		}
	}}
}

// rbViewAt is the element at i (from the end when negative) as Ruby sees it, nil outside the array.
func rbViewAt(s rbView, i Integer) any {
	n := s._Len()
	if i = rbViewNorm(i, n); i < 0 || i >= n {
		return nil
	}
	return rbElem(s._At(i))
}

// rbViewIdx2 is self[start, count]: a new array of the same element type, nil when start is out of bounds.
func rbViewIdx2(s rbView, start, count Integer) any {
	n := s._Len()
	start = rbViewNorm(start, n)
	if start < 0 || start > n || count < 0 {
		return nil
	}
	return s._Sub(start, min(start+count, n)) // only the slice's own elements: a stack's `[-n, n]` must not copy the stack
}

// rbViewChecked converts xs to the array's element type before anything is written, as a typed call converts its
// arguments: a TypeError leaves the array as it was.
func rbViewChecked(s rbView, xs []any) []any {
	tmp := s._Make().(rbView)
	for _, x := range xs {
		tmp._Append(x)
	}
	return rbViewElems(tmp)
}

// rbViewIdxSet is []= with an index, a start and length, or a range, as Array#[]= and __idxset_3.
func rbViewIdxSet(s rbView, args []any) any {
	rbArity(len(args), 2, 3)
	n := s._Len()
	var start, count Integer
	v := args[len(args)-1]
	switch sp, ok := rbRangeSpan(args[0], n); {
	case len(args) == 3:
		start, count = rbAs[Integer](args[0], "Integer"), rbAs[Integer](args[1], "Integer")
	case ok:
		if sp == nil {
			panic(NewRangeError(Ref(rbInspect(args[0]) + " out of range")))
		}
		start, count = sp.F0, sp.F1
	default: // one index: the element itself, grown with E's zero value up to it
		i := rbAs[Integer](args[0], "Integer")
		s.rbCheckFrozen()
		if i < 0 && -i > n {
			panic(NewIndexError(Ref(String(fmt.Sprintf("index %d too small for array; minimum: -%d", i, n)))))
		}
		i = rbViewNorm(i, n)
		if i >= n {
			s._Resize(i + 1)
		}
		s._Set(i, v)
		return v
	}
	s.rbCheckFrozen()
	if start < 0 {
		if -start > n {
			panic(NewIndexError(Ref(String(fmt.Sprintf("index %d too small for array; minimum: -%d", start, n)))))
		}
		start += n
	}
	if count < 0 {
		panic(NewIndexError(Ref(String(fmt.Sprintf("negative length (%d)", count)))))
	}
	items := []any{v}
	if a, ok := v.(Array_Any); ok {
		items = a._ToAny().s
	}
	items = rbViewChecked(s, items)
	if n < start {
		s._Resize(start)
	}
	end := min(start+count, s._Len())
	if len(items) == 0 && end == s._Len() { // `stack[-n, n] = []`: a truncation, whatever the element type
		s._Resize(start)
		return v
	}
	if a, ok := s.(*Array[any]); ok { // spliced in place, not rebuilt
		a.s = slices.Replace(a.s, int(start), int(end), items...)
		return v
	}
	xs := rbViewElems(s)
	rbViewReplace(s, slices.Concat(xs[:start:start], items, xs[end:]))
	return v
}

// rbViewRandom is the random: option at args[i], else the default generator.
func rbViewRandom(args []any, i int) *Random {
	if i < len(args) {
		if r := Hash_Op_idx(rbAs[*Hash[Symbol, *Random]](args[i], "Hash[Symbol, Random]"), Symbol("random")); r != nil {
			return *r
		}
	}
	return rbDefaultRandom
}

// rbViewGrep is grep/grep_v (pattern ===), mapping each match through the block when there is one; its own function so
// only programs that call it dynamically keep the === dispatcher.
func rbViewGrep(name string, s rbView, args []any) (any, bool) {
	b, args := rbPopBlock(args)
	rbArity(len(args), 1, 1)
	var out []any
	for _, x := range rbViewElems(s) {
		if rbTruthy(rbDynOp_eqq(rbCall, args[0], x)) == (name == "grep") {
			if b != nil {
				x = b.fn(x)
			}
			out = append(out, x)
		}
	}
	if b != nil {
		return &Array[any]{s: out}, true
	}
	return rbViewFrom(s, out), true
}

// rbRangeSlice is __slice on a Range held untyped, of any instantiation.
func rbRangeSlice(a any, n Integer) (*Tuple2[Integer, Integer], bool) {
	if r, ok := rbIndexRangeOf(a); ok {
		return Range___Slice[Integer](r, n), true
	}
	return nil, false
}

// rbRangeSpan is __span, as rbRangeSlice.
func rbRangeSpan(a any, n Integer) (*Tuple2[Integer, Integer], bool) {
	if r, ok := rbIndexRangeOf(a); ok {
		return Range___Span[Integer](r, n), true
	}
	return nil, false
}
