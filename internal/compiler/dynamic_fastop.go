package compiler

import (
	"fmt"
	"maps"
	"slices"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// fastIntOps are the Integer operators an untyped receiver's call tries first on an Integer, before the dispatcher (decision 535).
var fastIntOps = map[string]bool{"<": true, "<=": true, ">": true, ">=": true, "+": true, "-": true}

// fastIntOp is `x < y` (and the rest of fastIntOps) on an untyped x with an Integer or untyped y: an Integer x and y run Integer's own method, with no []any, boxed argument or wrapper's arity and coercion checks; anything else goes to the dispatcher as before (decision 535).
func (f *fctx) fastIntOp(name string, args []parser.Node, how string, recvAny func() string) (expr, bool) {
	if !fastIntOps[name] || len(args) != 1 || how != "rbCall" || !f.c.preludeIntOp(name) {
		return expr{}, false
	}
	switch args[0].(type) {
	case *parser.SplatNode, *parser.KeywordHashNode, *parser.BlockArgumentNode, *parser.ForwardingArgumentsNode:
		return expr{}, false
	}
	kind := ""
	switch t := f.probeType(args[0], nil); {
	case isAny(t):
		kind = "A"
	case typeEq(t, f.cls("Integer")):
		kind = "I"
	default:
		return expr{}, false
	}
	a := f.genExpr(args[0], nil)
	code := a.src()
	if kind == "A" {
		code = f.coerce(args[0], a, TAny{})
	}
	if f.c.fastOps == nil {
		f.c.fastOps = map[string]bool{}
	}
	if f.pass == 2 { // only the final emission's sites are kept, as dynHit's
		f.c.fastOps[name+" "+kind] = true
	}
	return expr{x: goExpr(fmt.Sprintf("%s_%s(%s, %s)", rbDynFn(name), kind, recvAny(), code)), typ: TAny{}}, true
}

// preludeIntOp reports whether Integer's operator is the prelude's, whose Go method the fast path calls.
func (c *Compiler) preludeIntOp(name string) bool {
	k := c.classes["Integer"]
	if k == nil {
		return false
	}
	e := k.lookup(name)
	return e != nil && e.M.File != nil && e.M.File.isPrelude() && e.Owner == k
}

// emitFastOps writes the helpers fastIntOp's sites call, each once.
func (c *Compiler) emitFastOps() {
	if c.fastOpsOut == nil {
		c.fastOpsOut = map[string]bool{}
	}
	for _, k := range slices.Sorted(maps.Keys(c.fastOps)) {
		if c.fastOpsOut[k] {
			continue
		}
		c.fastOpsOut[k] = true
		var name, kind string
		_, _ = fmt.Sscanf(k, "%s %s", &name, &kind)
		fn, meth := rbDynFn(name), goMethodName(name)
		if kind == "I" {
			c.w("func %s_I(x any, y Integer) any {\n\tif a, ok := x.(Integer); ok {\n\t\treturn a.%s(y)\n\t}\n\treturn %s(rbCall, x, y)\n}\n\n", fn, meth, fn)
			continue
		}
		c.w("func %s_A(x, y any) any {\n\tif a, ok := x.(Integer); ok {\n\t\tif b, ok := y.(Integer); ok {\n\t\t\treturn a.%s(b)\n\t\t}\n\t}\n\treturn %s(rbCall, x, y)\n}\n\n", fn, meth, fn)
	}
}
