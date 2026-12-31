package main

import (
	"math/rand/v2"
	"slices"
	"strings"
)

// value is a Ruby expression the generator built from smaller ones, so that shrinking can take parts out again.
type value struct {
	kind        string // arr, hash, pair, set, str, int, ...
	typ         string // its RBS type
	open, close string // around the parts
	parts       []value
	text        string // a value with no parts
	fixed       bool   // no part can be left out
}

func (v value) String() string {
	if v.open == "" {
		return v.text
	}
	if v.kind == "pair" {
		return v.parts[0].String() + " => " + v.parts[1].String()
	}
	parts := make([]string, len(v.parts))
	for i, p := range v.parts {
		parts[i] = p.String()
	}
	return v.open + strings.Join(parts, ", ") + v.close
}

func leaf(kind, typ, text string) value { return value{kind: kind, typ: typ, text: text} }

// join is the RBS type of a value that is any of vs.
func join(vs []value, i int) string {
	var types []string
	for _, v := range vs {
		if v.kind == "pair" {
			v = v.parts[i]
		}
		if !slices.Contains(types, v.typ) {
			types = append(types, v.typ)
		}
	}
	switch len(types) {
	case 0:
		return "Integer"
	case 1:
		return types[0]
	}
	return "untyped"
}

// retype gives a container the type of the parts it has now.
func (v value) retype() value {
	switch v.kind {
	case "arr":
		v.typ = "Array[" + join(v.parts, 0) + "]"
	case "set":
		v.typ = "Set[" + join(v.parts, 0) + "]"
	case "hash":
		v.typ = "Hash[" + join(v.parts, 0) + ", " + join(v.parts, 1) + "]"
	}
	return v
}

// smaller lists v with one part taken out, or made simpler.
func (v value) smaller() []value {
	var out []value
	if first := pools[v.kind]; len(v.parts) == 0 && first != nil && v.text != first[0] { // every one of a kind ends as the same, so that two finds of one bug look alike
		out = append(out, leaf(v.kind, v.typ, first[0]))
	}
	for i, p := range v.parts {
		if !v.fixed {
			w := v
			w.parts = slices.Delete(slices.Clone(v.parts), i, i+1)
			out = append(out, w.retype())
		}
		for _, q := range p.smaller() {
			w := v
			w.parts = slices.Clone(v.parts)
			w.parts[i] = q
			out = append(out, w.retype())
		}
	}
	return out
}

// gen makes everything random about a program, from one seed.
type gen struct{ *rand.Rand }

func pick[T any](g gen, xs ...T) T { return xs[g.IntN(len(xs))] }

func (g gen) chance(percent int) bool { return g.IntN(100) < percent }

var pools = map[string][]string{
	"int":   {"0", "1", "2", "3", "4", "5", "-1", "-3", "10"},
	"num":   {"0", "1", "2", "3", "-2", "7", "1.5", "-0.5", "2.0", "0.0"},
	"float": {"1.5", "-2.5", "0.0", "3.25", "2.0", "0.1", "1e20", "-0.0"},
	"str":   {`""`, `"a"`, `"b"`, `"c"`, `"ab"`, `"B"`, `"1"`, `"é"`, `"a b"`},
	"text":  {`""`, `"hello world"`, `"a1b2c3"`, `"héllo"`, `" x y "`, `"Hello\n"`, `"aabbcc"`, `"a,b,,c"`, `"12abc"`, `"3.7"`, `"az"`, `"Zz"`, `"one\ntwo\n"`, `"%s-%s"`},
	"sym":   {":a", ":b", ":c", ":d"},
	"range": {"(1..4)", "(1...4)", "(0..2)", "(3..1)", "(-2..-1)", "(1..2)"},
	"re":    {`/([a-c])(\d)/`, `/l+/`, `/(q)/`, `/\s/`, `/[aeiou]/`, `/(?<w>[b-z])/`, `/b/`, `/\z/`},
	"chars": {`"a-c"`, `"l"`, `"^a"`, `"lo"`, `"xyz"`, `""`},
	"sep":   {`","`, `" "`, `""`, `"-"`},
	"klass": {"String", "Array", "Hash", "Set", "Integer", "Float", "Symbol", "Numeric", "Comparable", "Enumerable", "Struct", "NilClass", "Range"},
	"bool":  {"true", "false"},
	"nil":   {"nil"},
}

var poolTypes = map[string]string{
	"int": "Integer", "float": "Float", "str": "String", "text": "String", "sym": "Symbol", "range": "Range[Integer]", "bool": "bool",
	"nil": "nil", "num": "untyped", "re": "Regexp", "chars": "String", "sep": "String", "klass": "untyped",
}

func (g gen) leaf(pool string) value { return leaf(pool, poolTypes[pool], pick(g, pools[pool]...)) }

// elem is a value of one element kind; `mixed` and `own` are different on every call.
func (g gen) elem(kind string) value {
	switch kind {
	case "mixed":
		return g.elem(pick(g, "int", "str", "sym", "float", "nil", "bool", "ints"))
	case "maybe":
		return g.elem(pick(g, "int", "int", "nil"))
	case "own":
		return g.elem(pick(g, "Str", "Ary", "str", "Card"))
	case "ints":
		return g.many("arr", "[", "int", g.IntN(4))
	case "pairs":
		v := value{kind: "arr", open: "[", close: "]", parts: []value{g.leaf("sym"), g.leaf("int")}}
		return v.retype()
	case "Str":
		return value{kind: "Str", typ: "Str", open: "Str.new(", close: ")", parts: []value{g.leaf("str")}}
	case "Card":
		return value{kind: "Card", typ: "Card", open: "Card.new(", close: ")", parts: []value{g.leaf("int")}, fixed: true}
	case "Ary", "St", "Bag":
		v := g.many("own", kind+"[", "int", g.IntN(4))
		if kind == "Bag" {
			v.open, v.close = "Bag.new(", ")"
		}
		v.typ = kind
		return v
	case "Pt":
		return value{kind: "own", fixed: true, typ: "Pt", open: "Pt.new(", close: ")", parts: []value{g.leaf("int"), g.elem(pick(g, "int", "str", "nil"))}}
	case "Hsh":
		return value{kind: "own", fixed: true, typ: "Hsh", open: "Hsh[", close: "]", parts: []value{g.hash("sym", "int", 1+g.IntN(2))}}
	}
	return g.leaf(kind)
}

func (g gen) many(kind, open, of string, n int) value {
	v := value{kind: kind, open: open, close: "]"}
	for range n {
		v.parts = append(v.parts, g.elem(of))
	}
	return v.retype()
}

func (g gen) hash(key, val string, n int) value {
	v := value{kind: "hash", open: "{ ", close: " }"}
	var seen []string
	for range n {
		k := g.elem(key)
		if !slices.Contains(seen, k.String()) {
			seen = append(seen, k.String())
			v.parts = append(v.parts, value{kind: "pair", fixed: true, open: " ", parts: []value{k, g.elem(val)}})
		}
	}
	return v.retype()
}

// receiver is a value whose class has the methods of an area, and the kinds of its elements and hash values.
func (g gen) receiver(area string) (v value, elem, val string) {
	elem = pick(g, "int", "int", "int", "str", "sym", "float", "mixed", "maybe", "ints", "pairs", "own")
	val = pick(g, "int", "str", "maybe", "mixed", "ints")
	n := pick(g, 0, 1, 2, 3, 3, 4, 5)
	switch area {
	case "array":
		if g.chance(20) {
			return g.elem("Ary"), "int", val
		}
		return g.many("arr", "[", elem, n), elem, val
	case "set":
		if g.chance(20) {
			return g.elem("St"), "int", val
		}
		return g.many("set", "Set[", elem, n), elem, val
	case "hash":
		if g.chance(20) {
			return g.elem("Hsh"), "sym", "int"
		}
		elem = pick(g, "sym", "sym", "str", "int", "mixed")
		return g.hash(elem, val, n), elem, val
	case "string":
		if g.chance(20) {
			return g.elem("Str"), "str", val
		}
		return g.leaf("text"), "str", val
	case "integer":
		return g.leaf("int"), "int", val
	case "float":
		return g.leaf("float"), "float", val
	case "range":
		return g.leaf("range"), "int", val
	case "struct":
		return g.elem("Pt"), "int", val
	case "enum":
		if g.chance(20) {
			return g.elem("Bag"), "int", val
		}
		return g.receiver(pick(g, "array", "array", "hash", "set", "range", "struct"))
	case "comparable":
		if g.chance(50) {
			return g.elem("Card"), "Card", val
		}
	}
	return g.receiver(pick(g, "array", "hash", "set", "string", "integer", "float", "range", "struct"))
}
