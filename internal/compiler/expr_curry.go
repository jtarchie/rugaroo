package compiler

import (
	"fmt"
	"go/ast"
	"slices"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// curryAt marks a Proc type that Proc#curry or Method#curry made: it collects N arguments before the call and holds At of
// them. The zero value is any other Proc.
type curryAt struct{ N, At int }

func (c curryAt) on() bool { return c.N > 0 }

// curryType is ft curried for n arguments, one Proc per argument: `^(A, B) -> R` for 2 is `^(A) -> ^(B) -> R`. Go types
// it as the nested Procs it is, so a block argument or a dynamic call takes it as any other.
func curryType(ft TFunc, n int) TFunc {
	ret := ft.Ret
	for i := n - 1; i >= 0; i-- {
		ret = TFunc{Params: []Type{ft.Params[min(i, len(ft.Params)-1)]}, Ret: ret, Proc: true, Curry: curryAt{n, i}}
	}
	out, _ := ret.(TFunc)
	return out
}

// curryNeeds is how many arguments ft's curry collects when it is given no count: its required ones.
func curryNeeds(ft TFunc) int {
	if ft.Rest {
		return len(ft.Params) - 1
	}
	return len(ft.Params)
}

// curryCount is the count n of `curry(n)`, or def without one. The nested Procs are built at compile time, so n is a literal.
func (f *fctx) curryCount(n parser.Node, args []parser.Node, def int) int {
	if len(args) == 0 {
		return def
	}
	if len(args) > 1 {
		f.errorf(n, "wrong number of arguments (given %d, expected 0..1)", len(args))
	}
	lit, ok := args[0].(*parser.IntegerNode)
	if !ok {
		f.errorf(n, "curry needs its number of arguments as a literal")
	}
	c, err := strconv.Atoi(f.f.text(lit.Location))
	if err != nil || c < 0 {
		f.errorf(n, "curry needs its number of arguments as a plain literal, not %s", f.f.text(lit.Location))
	}
	return c
}

// procCurry is Proc#curry.
func (f *fctx) procCurry(n parser.Node, recv expr, t TFunc, args []parser.Node) expr {
	if t.Curry.on() && len(args) == 0 { // curried already: the same Proc
		return recv
	}
	switch {
	case t.Curry.on():
		f.errorf(n, "curry with a count on a Proc that is curried already is not supported")
	case t.Self != nil, t.Src.storedBlock():
		f.errorf(n, "curry on a method's own &block is not supported: its number of parameters is not known here")
	}
	if _, opt := f.c.procMinArity[f.c.goType(t)]; opt {
		f.errorf(n, "curry on a Proc with optional parameters is not supported")
	}
	needs := curryNeeds(t)
	count := f.curryCount(n, args, needs)
	if count < needs || !t.Rest && count > needs {
		f.errorf(n, "curry(%d) on a Proc of %d parameters: wrong number of arguments (given %d, expected %d)", count, needs, count, needs)
	}
	if count == 0 { // nothing to collect: a call calls it
		return recv
	}
	if t.Rest && count == 1 && t.Src != "" && (f.c.procSplat[t.Src] || f.c.procSplat[f.c.procSrc(t.Src)]) {
		f.errorf(n, "curry on a proc with one parameter and a *rest is not supported: it splits a lone Array across them")
	}
	if count == 1 && !t.Rest {
		return expr{x: recv.x, typ: curryType(t, count)}
	}
	return f.curried(f.methodRecv(recv).x, t, count)
}

// methodCurry is Method#curry: over F, the method's required parameters.
func (f *fctx) methodCurry(n parser.Node, recv expr, ft TFunc, args []parser.Node) expr {
	count := f.curryCount(n, args, len(ft.Params))
	if count != len(ft.Params) {
		f.errorf(n, "curry takes the method's own arity, %d, as a literal (decision 141)", len(ft.Params))
	}
	if count == 0 {
		return expr{x: fieldOf(recv.x, "fn"), typ: ft}
	}
	if count == 1 {
		return expr{x: fieldOf(recv.x, "fn"), typ: curryType(ft, count)}
	}
	return f.curried(selX(f.methodRecv(recv).x, "fn"), ft, count)
}

// curried is fn, a Proc of type ft held in a temp, as nested closures of one parameter each, the last calling it with all n.
// Each call makes its own closures, so one partial application can be called many times.
func (f *fctx) curried(fn ast.Expr, ft TFunc, n int) expr {
	t := curryType(ft, n)
	stages := make([]TFunc, n)
	names := make([]string, n)
	var stage Type = t
	for i := range n {
		stages[i], _ = stage.(TFunc)
		stage, names[i] = stages[i].Ret, fmt.Sprintf("a%d", i)
	}
	call := callOf(&ast.ParenExpr{X: &ast.StarExpr{X: fn}}, goExprs(names)...)
	body := exprS(call)
	if !isVoid(ft.Ret) {
		body = retX(call)
	}
	var code ast.Expr
	for i := n - 1; i >= 0; i-- {
		ret := ""
		if !isVoid(stages[i].Ret) {
			ret = " " + f.c.goType(stages[i].Ret)
		}
		code = goCall("Ref", "", lineLit("("+names[i]+" "+f.c.goType(stages[i].Params[0])+")"+ret, body))
		body = retX(code)
	}
	return expr{x: code, typ: t}
}

// curryInvoke is a call of a curried Proc: each argument goes to the next nested Proc, and none answers the Proc itself.
func (f *fctx) curryInvoke(n parser.Node, recv expr, t TFunc, args []parser.Node) expr {
	if slices.ContainsFunc(args, isSplat) {
		f.errorf(n, "a splat argument to a curried Proc is not supported")
	}
	if given := t.Curry.At + len(args); given > t.Curry.N {
		f.errorf(n, "wrong number of arguments (given %d, expected %d) for a curried Proc", given, t.Curry.N)
	}
	parts := append(make([]expr, 0, 1+len(args)), recv) // the receiver, then each argument
	var ret Type = t
	for _, a := range args {
		cur, _ := ret.(TFunc)
		mark := f.buf.Len()
		x := f.coerce(a, f.genExpr(a, cur.Params[0]), cur.Params[0])
		f.pinExprs(mark, parts) // `c[i += 1, i += 1]`: what came before keeps its value
		parts, ret = append(parts, expr{x: x, typ: cur.Params[0]}), cur.Ret
	}
	x := xOf(parts[0])
	for _, a := range parts[1:] {
		x = callOf(derefCode(x), a.x)
	}
	return expr{x: x, typ: ret}
}

// untypedCurry refuses `x.curry` on an untyped x in the program's own code: which Proc x holds, and so how many arguments to
// collect, is only known when it runs. A class with its own `curry` keeps the dynamic call.
func (f *fctx) untypedCurry(n parser.Node, recv expr, name string) {
	if name != "curry" || !isAny(recv.typ) || f.lenient() || f.c.unknownNow() {
		return
	}
	if slices.ContainsFunc(f.c.classList, func(k *Class) bool { return k.Methods["curry"] != nil }) {
		return
	}
	f.errorf(n, "curry on an untyped receiver is not supported: annotate where it comes from (`#: ^(T, T) -> R`)")
}

// callCurry is callLambda for `f.curry` and the calls of what it answers. The graph's type of a lambda it saw written names
// the lambda, so a curried one is that type with how many arguments it holds; any other Proc type is the nested one.
func (g *typeGraph) callCurry(f TFunc, name string, args []Type, count int, splat bool) (Type, bool) {
	if name == "curry" {
		switch {
		case f.Curry.on() && len(args) == 0:
			return f, true
		case f.Curry.on(), f.Src.storedBlock(), f.Self != nil:
			return nil, false
		case f.Src == "" && f.Ret == nil:
			return nil, false
		}
		needs := g.lambdas[f.Src]
		if f.Src == "" {
			needs = curryNeeds(f)
		}
		if len(args) > 0 {
			needs = count
		}
		switch {
		case needs == 0:
			return f, true
		case f.Src != "":
			f.Curry = curryAt{N: needs}
			return f, true
		case len(f.Params) == 0:
			return nil, false
		}
		return curryType(f, needs), true
	}
	if !f.Curry.on() || !procRunNames[name] && name != "()" || splat || f.Curry.At+len(args) > f.Curry.N {
		return nil, false
	}
	if f.Src == "" {
		var t Type = f
		for range args {
			cur, _ := t.(TFunc)
			t = cur.Ret
		}
		return t, true
	}
	for i, a := range args {
		if a == nil && g.resolved {
			a = TAny{}
		}
		if a != nil && (g.resolved || !holdsUnknown(a)) {
			g.flow(g.lambdaArg(f.Src, f.Curry.At+i), eraseUnknown(a))
		}
	}
	f.Curry.At += len(args)
	if f.Curry.At < f.Curry.N {
		return f, true
	}
	f.Curry = curryAt{}
	return g.lambdaResult(f)
}

// curryLiteral is the count of a `curry(n)` call, 0 when it is not a literal.
func (g *typeGraph) curryLiteral(m *Method, n *parser.CallNode) int {
	ca := callArgs(n)
	if n.Name != "curry" || len(ca) != 1 || m.File == nil {
		return 0
	}
	lit, ok := ca[0].(*parser.IntegerNode)
	if !ok {
		return 0
	}
	c, err := strconv.Atoi(m.File.text(lit.Location))
	if err != nil || c < 0 {
		return 0
	}
	return c
}
