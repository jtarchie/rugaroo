//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import "iter"

type Set_Any interface{ _ToAny() *Set[any] }

func NewSet[E comparable]() *Set[E] { return &Set[E]{h: NewHash[E, Boolean]()} }

// rbFrom converts v, a Set of any instantiation, into this one: a copy, each element converted (rbConv), as Array's rbFrom.
func (*Set[E]) rbFrom(v any) (*Set[E], bool) {
	s, ok := v.(Set_Any)
	if !ok {
		return nil, false
	}
	src := s._ToAny()
	if out, ok := any(src).(*Set[E]); ok {
		return out, true
	}
	out := NewSet[E]()
	for x := range src.Each() {
		e, ok := rbConv[E](x)
		if !ok {
			return nil, false
		}
		Set_Add(out, e)
	}
	return out, true
}

// rbEnumElems is xs's elements boxed as any, for any Array/Range/Set/Hash (every one has _to_any, a Hash's elements are [k, v] tuples); nil, false for anything else.
func rbEnumElems(xs any) (*Array[any], bool) {
	switch v := xs.(type) {
	case interface{ _ToAny() *Array[any] }:
		return v._ToAny(), true
	case interface{ _ToAny() *Range[any] }:
		return Range_ToA(v._ToAny()), true
	case interface{ _ToAny() *Set[any] }:
		return Set_ToA(v._ToAny()), true
	case interface{ _ToAny() *Hash[any, any] }:
		out := &Array[any]{}
		for _, t := range v._ToAny().ToA().s { // Enumerable's forwarder
			out.s = append(out.s, t)
		}
		return out, true
	}
	return nil, false
}

// rbEqlElems are the untyped values an E may equal by eql?, in order, as Es: own are the ones they are compared with.
func rbEqlElems[E comparable](xs []any, own iter.Seq[E]) *Array[E] {
	out := &Array[E]{}
	for _, x := range xs {
		if e, ok := rbKeyOf(x, own); ok {
			out.s = append(out.s, e)
		}
	}
	return out
}

// rbSetElems is a Set operator's untyped argument: its elements that an E may equal, how many it has, and whether it is a Set.
func rbSetElems[E comparable](self *Set[E], v any) (*Array[E], Integer, bool) {
	v = rbUnbox(v)
	if s, ok := v.(*Set[E]); ok {
		return Set_ToA(s), Set_Size(s), true
	}
	if s, ok := v.(Set_Any); ok {
		xs := Set_ToA(s._ToAny()).s
		return rbEqlElems(xs, self.Each()), Integer(len(xs)), true
	}
	xs, ok := rbEnumElems(v)
	if !ok {
		panic(NewArgumentError(Ref(String("value must be enumerable"))))
	}
	return rbEqlElems(xs.s, self.Each()), Integer(len(xs.s)), false
}
