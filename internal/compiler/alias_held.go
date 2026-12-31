package compiler

import (
	"fmt"
	"go/ast"
	"reflect"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Decision 526: a container converted at a call is a copy, so a callee that may write to it or keep it must get the caller's own.

// containerReaders neither mutate their receiver nor hand out storage it shares, so a copy answers them as the original would.
var containerReaders = map[string]bool{
	"size": true, "length": true, "count": true, "empty?": true, "any?": true, "all?": true, "none?": true, "one?": true,
	"include?": true, "member?": true, "key?": true, "has_key?": true, "value?": true, "has_value?": true, "index": true,
	"find_index": true, "[]": true, "at": true, "fetch": true, "dig": true, "first": true, "last": true, "min": true,
	"max": true, "sum": true, "min_by": true, "max_by": true, "sort": true, "sort_by": true, "reverse": true, "uniq": true,
	"compact": true, "flatten": true, "map": true, "collect": true, "flat_map": true, "filter_map": true, "select": true,
	"filter": true, "reject": true, "find": true, "detect": true, "partition": true, "group_by": true, "tally": true,
	"each": true, "each_with_index": true, "each_with_object": true, "each_pair": true, "each_key": true,
	"each_value": true, "each_slice": true, "each_cons": true, "reduce": true, "inject": true, "zip": true, "take": true,
	"drop": true, "take_while": true, "drop_while": true, "join": true, "keys": true, "values": true, "values_at": true,
	"to_s": true, "inspect": true, "hash": true, "==": true, "!=": true, "eql?": true, "nil?": true, "frozen?": true,
	"is_a?": true, "kind_of?": true, "instance_of?": true, "+": true, "-": true, "&": true, "|": true, "*": true,
	"dup": true, "merge": true, "transform_values": true, "transform_keys": true, "sum_by": true, "minmax": true,
	"to_set": true, "subset?": true, "superset?": true, "intersect?": true, "class": true,
}

// paramHeld reports whether m may write to, keep or hand on its parameter name: any use but the receiver of a reader.
func (c *Compiler) paramHeld(m *Method, name string) bool {
	if m == nil || m.Node == nil {
		return true
	}
	key := fmt.Sprintf("%p:%s", m, name)
	if v, ok := c.heldMemo[key]; ok {
		return v
	}
	h := heldCheck{name: name}
	held := h.held(m.Node.Body)
	if c.heldMemo == nil {
		c.heldMemo = map[string]bool{}
	}
	c.heldMemo[key] = held
	return held
}

type heldCheck struct{ name string }

func (h heldCheck) held(n parser.Node) bool {
	switch x := n.(type) {
	case nil:
		return false
	case *parser.LocalVariableReadNode:
		return x.Name == h.name // a bare value: returned, stored, passed or yielded
	case *parser.LocalVariableWriteNode:
		return x.Name == h.name || h.held(x.Value)
	case *parser.LocalVariableOperatorWriteNode, *parser.LocalVariableOrWriteNode, *parser.LocalVariableAndWriteNode, *parser.LocalVariableTargetNode:
		return true // conservative: rebinding the name or splitting into it
	case *parser.DefNode:
		return false // its own scope
	case *parser.CaseNode: // `case x`: each `when` only tests it
		return h.heldIn(x, x.Predicate)
	case *parser.IfNode:
		return h.heldIn(x, x.Predicate)
	case *parser.UnlessNode:
		return h.heldIn(x, x.Predicate)
	case *parser.CallNode:
		if x.Receiver == nil && (x.Name == "binding" || x.Name == "eval" || x.Name == "local_variables") {
			return true
		}
		if r, ok := x.Receiver.(*parser.LocalVariableReadNode); ok && r.Name == h.name {
			if !containerReaders[x.Name] {
				return true
			}
		} else if h.held(x.Receiver) {
			return true
		}
		if x.Arguments != nil {
			for _, a := range x.Arguments.Arguments {
				if h.held(a) {
					return true
				}
			}
		}
		return h.held(x.Block)
	}
	return !reflect.ValueOf(n).IsNil() && h.heldIn(n, nil)
}

// heldIn is held of n's children; the test of a condition, where it is the name alone, only looks at it.
func (h heldCheck) heldIn(n, test parser.Node) bool {
	for _, ch := range n.CompactChildNodes() {
		if r, ok := ch.(*parser.LocalVariableReadNode); ok && ch == test && r.Name == h.name {
			continue
		}
		if h.held(ch) {
			return true
		}
	}
	return false
}

// deepCopy: a conversion that rebuilds containers inside the container copies the elements too, so even a reader hands out copies.
func deepCopy(from, to Type) bool {
	fc, ok1 := stripOpt(from).(TClass)
	tc, ok2 := stripOpt(to).(TClass)
	if !ok1 || !ok2 {
		return false
	}
	for i := range min(len(fc.Args), len(tc.Args)) {
		a, b := stripOpt(fc.Args[i]), stripOpt(tc.Args[i])
		if ac, ok := a.(TClass); ok && len(ac.Args) > 0 && !typeEq(a, b) {
			return true
		}
	}
	return false
}

// noteArgCopy: a user call that copies a container into a user method's parameter that holds it is a compile error once the pass stands.
func (f *fctx) noteArgCopy(n parser.Node, a expr, p Param, code ast.Expr) {
	c := f.c
	if f.pass != 2 || f.probeDepth > 0 || f.discover || c.round || c.inDryRun || f.lenient() || p.Pending == "" || isAny(p.Type) {
		return
	}
	if !typeEq(a.typ, stripArgOpts(a.typ)) { // a caller whose container holds nil: decision 537 does not narrow its parameter
		if c.optArgNil == nil {
			c.optArgNil = map[pendingKey]bool{}
		}
		c.optArgNil[p.Pending] = true
	}
	to, union := unionContainer(a.typ, p.Type)
	if !union && c.convKind(a, p.Type, code) != "copy" {
		return
	}
	m := c.pendingMethod(p.Pending)
	if m == nil || m.File == nil || m.File.isPrelude() || c.gemFile(m.File) {
		return
	}
	pn := strings.TrimLeft(p.Name, "*&")
	if !deepCopy(a.typ, to) && !c.paramHeld(m, pn) {
		return
	}
	line := 0
	if n != nil {
		line = f.f.shownLine(n.GetLocation().StartOffset)
	}
	err := compileError{pos: srcPos{f.f, line}, msg: fmt.Sprintf(
		"%s passed to %s(%s), typed %s from its calls, would be a converted copy that %s may change or keep: give the value that type (`#: %s`)",
		a.typ, m.Name, pn, p.Type, m.Name, p.Type)}
	if c.nilRuntimeIn(m.File) && typeEq(a.typ, stripArgOpts(p.Type)) && (c.infer == nil || !c.infer.NoOptStore[p.Pending]) {
		if c.optStorePending == nil {
			c.optStorePending = map[pendingKey]compileError{}
		}
		if _, ok := c.optStorePending[p.Pending]; !ok {
			c.optStorePending[p.Pending] = err // only nil widened it: narrowed in the next solve, its stores checked at run time (decision 537)
		}
		return
	}
	c.aliasErrs = append(c.aliasErrs, err)
}

// unionContainer is the member of a union parameter that takes a container a holds (itself, or a member of the union it is) as
// a converted copy: one of its class where none is its own instantiation. to itself, and false, for any other conversion.
func unionContainer(a, to Type) (Type, bool) {
	u, ok := stripOpt(to).(TUnion)
	if !ok {
		return to, false
	}
	held := []Type{stripOpt(a)}
	if au, ok := stripOpt(a).(TUnion); ok {
		held = au.Members
	}
	for _, h := range held {
		ac, ok := h.(TClass)
		if !ok || !converts(ac) || slices.ContainsFunc(u.Members, func(m Type) bool { return typeEq(m, ac) }) {
			continue
		}
		for _, m := range u.Members {
			if mc, ok := m.(TClass); ok && mc.C == ac.C {
				return m, true
			}
		}
	}
	return to, false
}

func (m *Method) paramName(key pendingKey) string {
	for _, q := range m.Params {
		if q.Pending == key {
			return q.Name
		}
	}
	return ""
}

// pendingMethod is the method whose parameter is typed under key.
func (c *Compiler) pendingMethod(key pendingKey) *Method {
	if c.pendingMethods == nil {
		c.pendingMethods = map[pendingKey]*Method{}
		for _, m := range c.allMethods() {
			for _, q := range m.Params {
				if q.Pending != "" && c.pendingMethods[q.Pending] == nil {
					c.pendingMethods[q.Pending] = m
				}
			}
		}
	}
	return c.pendingMethods[key]
}

// stripArgOpts is t with each type argument's nil taken out (`Array[Integer??]` is `Array[Integer]`).
func stripArgOpts(t Type) Type {
	tc, ok := t.(TClass)
	if !ok || len(tc.Args) == 0 {
		return t
	}
	args := make([]Type, len(tc.Args))
	for i, a := range tc.Args {
		for isOpt(a) {
			a = stripOpt(a)
		}
		args[i] = a
	}
	return TClass{C: tc.C, Args: args}
}
