package compiler

import (
	"go/ast"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// armOf is the first of m's overloads a call takes: by count, then as fit says of each argument. An arm that takes any
// arguments (`*untyped`) takes a splat's too. nil when none does.
func (c *Compiler) armOf(m *Method, args []parser.Node, fit func(i int, t rbs.Type, sc typeScope) bool) (*rbs.MethodType, typeScope) {
	sc := typeScope{class: m.Owner, lex: m.Scope, srcPos: srcPos{m.File, m.Line}}
	splat := slices.ContainsFunc(args, isSplat)
arms:
	for _, arm := range m.arms {
		sc.methodTPs = arm.TypeParams
		if takesAny(arm) {
			return arm, sc
		}
		req := 0
		for _, p := range arm.Params {
			if !p.Optional {
				req++
			}
		}
		if splat || len(args) < req || len(args) > len(arm.Params) {
			continue
		}
		for i := range args {
			if !fit(i, arm.Params[i].Type, sc) {
				continue arms
			}
		}
		return arm, sc
	}
	return nil, sc
}

// takesAny is an arm `(*untyped) ...`: the signature its method is compiled with, where the others only say more about
// some calls (decision 612).
func takesAny(arm *rbs.MethodType) bool {
	if len(arm.Params) != 1 || arm.Params[0].Kind != rbs.ParamRest || len(arm.TypeParams) > 0 {
		return false
	}
	_, untyped := arm.Params[0].Type.(rbs.Untyped)
	return untyped
}

// armBlock is a literal block and the parameter types its call's overload arm gives it.
type armBlock struct {
	block  *parser.BlockNode
	params []Type
}

// callArm picks the `.rbs` overload a call takes (decision 12): its return type, and its block's parameter types
// (decision 612).
func (f *fctx) callArm(n parser.Node, m *Method, args []parser.Node, block parser.Node) (Type, armBlock) {
	arm, sc := f.c.armOf(m, args, func(i int, t rbs.Type, sc typeScope) bool { return f.argFits(args[i], t, sc) })
	if arm == nil {
		arms := make([]string, len(m.arms))
		for i, a := range m.arms {
			arms[i] = a.String()
		}
		f.errorf(n, "no signature of %s matches this call: %s", m.Name, strings.Join(arms, " | "))
	}
	b, _ := block.(*parser.BlockNode)
	return f.c.resolveType(arm.Return, sc), armBlock{b, f.c.armBlockParams(m, arm, sc)}
}

// armBlockParams are the types arm says its block is given, nil when they are its method's own.
func (c *Compiler) armBlockParams(m *Method, arm *rbs.MethodType, sc typeScope) []Type {
	if arm.Block == nil || !takesAny(m.arms[len(m.arms)-1]) {
		return nil
	}
	var out []Type
	for _, p := range arm.Block.Params {
		if p.Kind != rbs.ParamPositional {
			return nil
		}
		out = append(out, c.resolveType(p.Type, sc))
	}
	return out
}

// armParam is e, one of the values a block was called with, as the type its call's arm gives it, checked here: the gem
// decides at run time what it passes.
func (f *fctx) armParam(n parser.Node, e expr, i int, params []Type) expr {
	if i >= len(params) || typeEq(e.typ, params[i]) || isAny(params[i]) {
		return e
	}
	if isOpt(params[i]) {
		return expr{x: f.coerceX(n, e, params[i]), typ: params[i]}
	}
	return expr{x: callOf(&ast.IndexExpr{X: leaf("rbAs"), Index: f.c.goTypeX(params[i])}, xOf(e), strLit(params[i].String())), typ: params[i]}
}

// argFits reports whether argument a may be passed as an arm's parameter of type t.
func (f *fctx) argFits(a parser.Node, t rbs.Type, sc typeScope) bool {
	switch t := t.(type) {
	case rbs.Literal:
		v, ok := f.c.literalOf(f.f, a, f.lex)
		return ok && v == t
	case rbs.Union:
		return slices.ContainsFunc(t.Elems, func(e rbs.Type) bool { return f.argFits(a, e, sc) })
	case rbs.Bool, rbs.Bot, rbs.Intersection, rbs.Name, rbs.Nil, rbs.Optional, rbs.Proc, rbs.Record, rbs.Self, rbs.Instance, rbs.Singleton, rbs.Tuple, rbs.Untyped, rbs.Void: // by the argument's class
	}
	var at expr
	f.probe(func() { at = f.genExpr(a, nil) })
	return fits(at.typ, f.c.resolveType(t, sc))
}

// literalOf is the literal type node n spells, following constants to their value (`Rack::PATH_INFO`).
func (c *Compiler) literalOf(file *File, n parser.Node, lex []*Class) (rbs.Literal, bool) {
	switch n := n.(type) {
	case *parser.StringNode:
		return rbs.Literal{Kind: rbs.LitString, Value: n.Unescaped.Value}, true
	case *parser.SymbolNode:
		return rbs.Literal{Kind: rbs.LitSymbol, Value: n.Unescaped.Value}, true
	case *parser.IntegerNode:
		return rbs.Literal{Kind: rbs.LitInteger, Value: file.text(n.Location)}, true
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		if _, k := c.lookupConst(file, n, lex); k != nil && k.Value != nil {
			return c.literalOf(k.File, k.Value, k.Scope)
		}
	}
	return rbs.Literal{}, false
}

// narrowToArm types a call by its overload arm's return: the merged
// result, a union or optional, narrows to it, checked at run time.
func (f *fctx) narrowToArm(n parser.Node, out expr, ret Type) expr {
	switch {
	case typeEq(out.typ, ret) || isAny(ret):
		return out
	case isOpt(out.typ) && !isOpt(ret) && !isUnion(out.typ.(TOpt).Elem):
		out = expr{x: goCall("rbMust", "", xOf(out), strLit(ret.String())), typ: out.typ.(TOpt).Elem}
		return f.narrowToArm(n, out, ret)
	case isUnion(out.typ) || isAny(out.typ):
		switch r := ret.(type) {
		case TOpt:
			return expr{x: f.c.optOfX(r.Elem, xOf(out)), typ: ret}
		default:
			return expr{x: &ast.TypeAssertExpr{X: xOf(out), Type: goExpr(f.c.goType(ret))}, typ: ret, assert: true}
		}
	}
	return withNode(f.coerceX(n, out, ret), ret)
}
