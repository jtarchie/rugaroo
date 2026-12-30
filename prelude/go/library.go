//go:build rugaroo_prelude

package prelude

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// rbLib* are the conversions a library's exported wrappers use between plain Go values and Ruby's (decision 597). Containers are
// copied: neither side sees the other's later changes.
//
// rbLibError is a Ruby exception that left a library call.
type rbLibError struct {
	Class     string // the exception's class: "ArgumentError"
	Message   string
	Backtrace []string
	Ruby      any // the exception object
}

func (e *rbLibError) Error() string {
	if e.Message == "" || e.Message == e.Class {
		return e.Class
	}
	return e.Class + ": " + e.Message
}

// rbLibCatch turns a panic into *err, as a rescue sees it, and writes out what the call printed. Deferred by each wrapper.
func rbLibCatch(err *error) {
	if r := recover(); r != nil {
		r = rbWrapPanic(rbCaptureBacktrace(r))
		e, ok := r.(ExceptionI)
		if !ok {
			panic(r) // a throw or break past its frame: a bug in the library, not an exception
		}
		le := &rbLibError{Class: rbClassName(e), Message: string(e.Message()), Ruby: e}
		if bt := rbBacktrace(e); bt != nil {
			for _, l := range (*bt).s {
				le.Backtrace = append(le.Backtrace, string(l))
			}
		}
		*err = le
	}
	rbFlush()
}

func rbLibSlice[E comparable, G any](a *Array[E], f func(E) G) []G {
	if a == nil {
		return nil
	}
	out := make([]G, len(a.s))
	for i, e := range a.s {
		out[i] = f(e)
	}
	return out
}

func rbLibArray[E comparable, G any](xs []G, f func(G) E) *Array[E] {
	out := &Array[E]{s: make([]E, len(xs))}
	for i, x := range xs {
		out.s[i] = f(x)
	}
	return out
}

func rbLibMap[K, V, GK comparable, GV any](h *Hash[K, V], fk func(K) GK, fv func(V) GV) map[GK]GV {
	if h == nil {
		return nil
	}
	out := make(map[GK]GV, len(h.ents))
	for i := int(h.head); i < len(h.ents); i++ {
		if !rbGone(h.gone, i) {
			out[fk(h.ents[i].k)] = fv(h.ents[i].v)
		}
	}
	return out
}

// rbLibHash inserts in key order: a Hash keeps insertion order and a Go map has none, so the same map is always the same Hash.
func rbLibHash[K, V comparable, GK cmp.Ordered, GV any](m map[GK]GV, fk func(GK) K, fv func(GV) V) *Hash[K, V] {
	keys := make([]GK, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := NewHash[K, V]()
	for _, k := range keys {
		Hash___Set[K, V](out, fk(k), fv(m[k]))
	}
	return out
}

// rbLibObjHash is rbLibHash for keys that are objects: Go has no order for them, so they go in by what inspect says.
func rbLibObjHash[K, V, GK comparable, GV any](m map[GK]GV, fk func(GK) K, fv func(GV) V) *Hash[K, V] {
	type entry struct {
		by string
		k  K
		v  GV
	}
	ents := make([]entry, 0, len(m))
	for gk, v := range m {
		k := fk(gk)
		ents = append(ents, entry{string(rbInspect(k)), k, v})
	}
	slices.SortFunc(ents, func(a, b entry) int { return strings.Compare(a.by, b.by) })
	out := NewHash[K, V]()
	for _, e := range ents {
		Hash___Set[K, V](out, e.k, fv(e.v))
	}
	return out
}

// rbLibNew is a value class's object (decision 441) as the pointer its Go wrapper holds: a copy, as every use of one is.
func rbLibNew[T any](v T) *T { return &v }

// rbLibOptObj and rbLibObjOpt are a value class's T? and that pointer: nil on one side is nil on the other.
func rbLibOptObj[T any](o rbOpt[T]) *T {
	if !o.ok {
		return nil
	}
	return &o.v
}

func rbLibObjOpt[T any](p *T) rbOpt[T] {
	if p == nil {
		return rbOpt[T]{}
	}
	return rbSome(*p)
}

func rbLibOpt[E, G any](o rbOpt[E], f func(E) G) *G {
	if !o.ok {
		return nil
	}
	g := f(o.v)
	return &g
}

func rbLibSome[E, G any](p *G, f func(G) E) rbOpt[E] {
	if p == nil {
		return rbOpt[E]{}
	}
	return rbSome(f(*p))
}

func rbLibPtr[A, B any](p *A, f func(A) B) *B {
	if p == nil {
		return nil
	}
	b := f(*p)
	return &b
}

// rbLibDeref and rbLibRef are an optional object with a subclass: nil on one side is nil on the other.
func rbLibDeref[T any](p *T) T {
	if p == nil {
		var none T
		return none
	}
	return *p
}

func rbLibRef[T any](v T) *T {
	if any(v) == nil {
		return nil
	}
	return &v
}

// rbLibAny is a Go value as Ruby code expects an untyped one.
func rbLibAny(v any) any {
	switch v := v.(type) {
	case int:
		return Integer(v)
	case int64:
		return Integer(v)
	case float64:
		return Float(v)
	case string:
		return String(v)
	case bool:
		return Boolean(v)
	case []any:
		return rbLibArray(v, rbLibAny)
	case map[string]any:
		return rbLibHash(v, func(k string) any { return String(k) }, rbLibAny)
	}
	return v
}

// rbLibGo is an untyped Ruby value as a Go caller expects one; an object of the library stays the pointer it is.
func rbLibGo(v any) any {
	v = rbUnbox(v)
	switch x := rbUnbox(v).(type) {
	case Integer:
		return int(x)
	case Float:
		return float64(x)
	case String:
		return string(x)
	case Symbol:
		return string(x)
	case Boolean:
		return bool(x)
	case interface{ _ToAny() *Array[any] }:
		return rbLibSlice(x._ToAny(), rbLibGo)
	case interface{ _ToAny() *Hash[any, any] }:
		return rbLibMap(x._ToAny(), func(k any) string { return strings.TrimSpace(fmt.Sprint(rbLibGo(k))) }, rbLibGo)
	}
	return v
}
