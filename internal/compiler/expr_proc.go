package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// genLambda builds a Proc value (`->(x) { }`, `lambda { |x| }`, `proc { }`)
// as a pointer to a Go closure. Its parameter types come from the expected
// type (`#: ^(Integer) -> Integer`); a lambda without parameters may infer
// its return type from its body.
func (f *fctx) genLambda(n, block, params parser.Node, expected Type) expr {
	saved := f.lambdaClosure
	f.lambdaClosure = f.closures + 1
	defer func() { f.lambdaClosure = saved }()
	if _, sig := expected.(TFunc); f.c.reboundProcs[block] && (f.lenient() || !sig) {
		b, _ := block.(*parser.BlockNode)
		if l, ok := block.(*parser.LambdaNode); ok {
			b = lambdaBlock(l)
		}
		if fn, ok := f.rebindableBlock(n, b, true); ok {
			return expr{x: goCall("Ref", "", fn), typ: TFunc{Params: []Type{TAny{}}, Rest: true, Ret: TAny{}, Proc: true}}
		}
	}
	sig := &BlockSig{Ret: TVar{Name: "Ret_"}}
	if o, ok := expected.(TOpt); ok { // a lambda literal where a Proc? is expected is never nil
		expected = o.Elem
	}
	var src lambdaSrc
	if u, ok := expected.(TUnion); ok { // the one Proc type among the members (Logger#formatter=)
		var procs []Type
		for _, m := range u.Members {
			if mt, ok := m.(TFunc); ok && mt.Proc {
				procs = append(procs, m)
			}
		}
		if len(procs) == 1 {
			expected = procs[0]
		}
	}
	if ft, ok := expected.(TFunc); ok && ft.Proc {
		sig = &BlockSig{Params: ft.Params, Ret: ft.Ret, Rest: ft.Rest}
		if names := f.blockParamList(params); ft.Rest && (len(names) != len(ft.Params) || !names.hasRest()) && !isProcLiteral(n, ft) {
			f.errorf(n, "a lambda for %s needs %d params, the last a *rest", ft, len(ft.Params))
		}
	} else if names := f.blockParamList(params); len(names) > 0 {
		sig.Params, src = f.lambdaParams(n, names, block) // from its calls (decision 146)
		sig.Rest = names.hasRest()
	}
	if src != "" && procSplats(n, f.paramsNode(params)) {
		f.c.noteProcSplat(src)
	}
	env := map[string]Type{}
	var code ast.Expr
	if src != "" && f.c.round { // its still-untyped parameters may break the body in the solving pass
		if f.attempt(func() { code = f.genClosure(n, block, sig, env) }) != nil {
			return expr{x: leaf("nil"), typ: TFunc{Params: sig.Params, Ret: TAny{}, Proc: true, Src: src, Rest: sig.Rest}}
		}
	} else {
		code = f.genClosure(n, block, sig, env)
	}
	ft := TFunc{Params: sig.Params, Ret: subst(sig.Ret, env), Proc: true, Src: src, Rest: sig.Rest}
	if l, ok := n.(*parser.LambdaNode); ok && f.f.lambdaOpt[l] > 0 { // `->(value, local = false)` takes 1 or 2 (net-ftp's TIME_PARSER, decision 416)
		f.c.noteProcMinArity(ft, len(sig.Params)-f.f.lambdaOpt[l])
	}
	ft.Lits = f.noteProcLit(n, ft)
	lit := goCall("Ref", "", code)
	if isProcCall(n) && !untypedRest(ft.Params, ft.Rest) {
		lit = goCall("rbProcLit", "", lit) // marked where lambdas have this Go type too (emitProcTables)
	}
	return expr{x: lit, typ: ft}
}

// paramsNode is a literal's parameter list node, nil when it has none.
func (f *fctx) paramsNode(params parser.Node) *parser.ParametersNode {
	if bp, ok := params.(*parser.BlockParametersNode); ok {
		return bp.Parameters
	}
	return nil
}

// procSplats reports a `proc { }` or `Proc.new { }` literal that takes a leading name and either a second name or a
// `*rest`: called with one Array it binds the elements across its parameters, as MRI's proc does; a lambda, a lone
// `|a|` and a lone `|*r|` do not (decision 546).
func procSplats(n parser.Node, ps *parser.ParametersNode) bool {
	if ps == nil || !isProcCall(n) {
		return false
	}
	if len(ps.Optionals) > 0 || len(ps.Posts) > 0 || len(ps.Keywords) > 0 || ps.KeywordRest != nil || ps.Block != nil {
		return false
	}
	for _, r := range ps.Requireds {
		switch r.(type) {
		case *parser.RequiredParameterNode, *parser.MultiTargetNode:
		default:
			return false
		}
	}
	return len(ps.Requireds) >= 2 || len(ps.Requireds) == 1 && ps.Rest != nil
}

// isProcCall is a `proc { }` or `Proc.new { }` call (not a lambda).
func isProcCall(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	if !ok {
		return false
	}
	return c.Name == "proc" && c.Receiver == nil || c.Name == "new" && isTopConst(c.Receiver, "Proc")
}

// isLambdaCall is a `lambda { }` call or a `->() { }`, whose arguments bind strictly.
func isLambdaCall(n parser.Node) bool {
	if _, ok := n.(*parser.LambdaNode); ok {
		return true
	}
	c, ok := n.(*parser.CallNode)
	return ok && c.Name == "lambda" && c.Receiver == nil
}

// isProcSrc reports a Proc known to be written as a `proc { }`, not a lambda.
func (f *fctx) isProcSrc(t TFunc) bool {
	l, ok := f.procLit(t)
	return ok && !l.lambda && !l.mixed
}

// splatsLoneArg reports a one-argument call of a literal that splits a lone Array (procSplats).
func (f *fctx) splatsLoneArg(t TFunc, args []parser.Node) bool {
	if len(args) != 1 || t.Src == "" || t.Self != nil || isSplat(args[0]) {
		return false
	}
	return f.c.procSplat[t.Src] || f.c.procSplat[f.c.procSrc(t.Src)]
}

// noteProcSplat records a literal that splats a lone Array argument (procSplats).
func (c *Compiler) noteProcSplat(src lambdaSrc) {
	if c.procSplat == nil {
		c.procSplat = map[lambdaSrc]bool{}
	}
	c.procSplat[src] = true
}

// procSplatInvoke is `pr.call(x)` of a splatting literal: x's elements bind its parameters (an untyped value: the
// graph typed every slot untyped), a non-Array x the first alone, the rest nil (decision 546).
func (f *fctx) procSplatInvoke(recv expr, t TFunc, a parser.Node) expr {
	lead := len(t.Params)
	if t.Rest {
		lead--
	}
	e := f.genExpr(a, nil)
	ary := f.newTmp()
	f.define(goExpr(ary), goCall("rbToAry", "", f.coerce(a, e, TAny{})))
	codes := make([]ast.Expr, 0, len(t.Params))
	for i := range lead {
		el := flatOpt(expr{x: goCall("rbSplatAt", "", goExpr(ary), intLit(strconv.Itoa(i))), typ: TOpt{Elem: TAny{}}})
		codes = append(codes, f.coerce(a, el, t.Params[i]))
	}
	if t.Rest {
		return expr{x: spreadCall(derefCode(recv.x), append(codes, selX(callOf(id("rbMidSplat"), id(ary), intLit(strconv.Itoa(lead)), intLit("0")), "s"))...), typ: t.Ret}
	}
	return expr{x: callOf(derefCode(recv.x), codes...), typ: t.Ret}
}

// noteProcMinArity records that a Proc of ft's Go type may be called with as few as n arguments: a dynamic call checks the
// fewest any such lambda takes.
func (c *Compiler) noteProcMinArity(ft TFunc, n int) {
	g := c.goType(ft)
	if c.procMinArity == nil {
		c.procMinArity = map[string]int{}
	}
	if cur, ok := c.procMinArity[g]; !ok || n < cur {
		c.procMinArity[g] = n
	}
}

// isProcLiteral is `proc { }` or `Proc.new { }` for an untyped `^(*untyped)` Proc: a proc, not a lambda, takes any count,
// binding its names from the rest as a block's (decision 364).
func isProcLiteral(n parser.Node, ft TFunc) bool {
	return untypedRest(ft.Params, ft.Rest) && isProcCall(n)
}

// selfProcArg passes `&p` straight on when p is a Proc whose self is rebound and the block wanted rebinds the same
// self (decision 164): its Go func already takes self first, and wrapping it in a lexical call cannot.
func (f *fctx) selfProcArg(b *parser.BlockArgumentNode, self Type) (ast.Expr, bool) {
	if self == nil {
		return nil, false
	}
	pt := f.probeType(b.Expression, nil)
	o, isOpt := pt.(TOpt)
	if isOpt {
		pt = o.Elem
	}
	ft, ok := pt.(TFunc)
	if !ok || !ft.Proc || ft.Self == nil || !typeEq(ft.Self, self) {
		return nil, false
	}
	p := f.genExpr(b.Expression, nil)
	if isOpt {
		return callOf(id("rbBlockOf"), xOf(p)), true // `&nil` passes no block, as MRI's (Formula#service's `&self.class.service`)
	}
	return derefCode(p.x), true
}

// objectBlockArg is the block `&obj` passes when obj converts through its own to_proc
// (toProcClosure) or is a Proc whose self the block rebinds (selfProcArg).
func (f *fctx) objectBlockArg(n parser.Node, b *parser.BlockArgumentNode, sig *BlockSig, env map[string]Type, self Type) (ast.Expr, bool) {
	if code, ok := f.toProcClosure(n, b, sig, env); ok {
		return code, true
	}
	return f.selfProcArg(b, self)
}

// toProcClosure is the block `&obj` passes when obj's class defines to_proc (toProcBlockArg).
// MRI converts after the receiver and arguments: wrapped in a func called in the block
// argument's own place (a func literal's first line is its type), Go does too.
func (f *fctx) toProcClosure(n parser.Node, b *parser.BlockArgumentNode, sig *BlockSig, env map[string]Type) (ast.Expr, bool) {
	nb, tmp, conv, ok := f.toProcBlockArg(b)
	if !ok {
		return nil, false
	}
	code := f.genClosure(n, nb, sig, env)
	if text := goRender(code); strings.Contains(text, "\n") {
		if head, _, _ := strings.Cut(text, "\n"); strings.HasPrefix(head, "func(") && strings.HasSuffix(head, " {") {
			return goExpr("func() " + head + "\n" + tmp + " := " + conv + "\n_ = " + tmp + "\nreturn " + text + "\n}()"), true
		}
	}
	f.define(goExpr(tmp), goIdentOr(conv))
	f.discardStmt(goIdentOr(tmp))
	return code, true
}

// isHashValue reports a Hash or an object of a subclass of it, whose to_proc the compiler writes (genHashProc).
func isHashValue(t TClass) bool {
	if in, ok := containerInst(t); ok {
		t = in
	}
	return t.C.RubyName == "Hash"
}

// toProcBlockArg is `&obj` of an object whose class defines to_proc: obj.to_proc is
// converted once, and `&tmp` of that Proc stands for the block; conv is the Go that
// sets tmp, left to the caller to place where the block argument is evaluated.
func (f *fctx) toProcBlockArg(b *parser.BlockArgumentNode) (nb *parser.BlockArgumentNode, tmp, conv string, ok bool) {
	tc, ok := f.probeType(b.Expression, nil).(TClass)
	if !ok || tc.C.RubyName == yielderClass || tc.C.lookup("to_proc") == nil && !isHashValue(tc) {
		return nil, "", "", false
	}
	e := f.genExpr(&parser.CallNode{Location: b.Location, Receiver: b.Expression, Name: "to_proc"}, nil)
	typ := e.typ
	if o, isOpt := typ.(TOpt); isOpt {
		typ = o.Elem
	}
	if ft, ok := typ.(TFunc); !ok || !ft.Proc {
		f.errorf(b, "&%s: %s#to_proc must return a Proc", f.f.text(b.Expression.GetLocation()), tc)
	}
	tmp = f.newTmp()
	return &parser.BlockArgumentNode{Location: b.Location, Expression: &exprNode{Node: b.Expression, e: expr{x: goExpr(tmp), typ: e.typ}}}, tmp, e.src(), true
}

// blockArgBlock is the block `&expr` stands for: a Method taken by name, a Method value or a Proc.
func (f *fctx) blockArgBlock(n parser.Node, b *parser.BlockArgumentNode, nparams int) *parser.BlockNode {
	if mb := f.methodRefBlock(b, nparams); mb != nil {
		return mb
	}
	if sym, ok := b.Expression.(*parser.SymbolNode); ok && nparams > 0 {
		return symbolBlock(b, sym.Unescaped.Value, nparams)
	}
	if pb := f.procBlock(n, b, nparams); pb != nil {
		return pb
	}
	f.errorf(b, "only &:symbol, a Proc, a Method and a method's own &block are supported as block arguments")
	return nil
}

// procBlock desugars `&f` for a Proc or Method f, as call n's block, to `{ |x_0, ...| f.call(x_0, ...) }`, or nil when
// f is neither. nparams is how many values the block is given, below zero when that is not known: a Method, a lambda
// and a `*rest` take every one, a proc what it names.
func (f *fctx) procBlock(n parser.Node, ba *parser.BlockArgumentNode, nparams int) *parser.BlockNode {
	pt := f.probeType(ba.Expression, nil)
	if tc, ok := pt.(TClass); ok && tc.C.RubyName == yielderClass {
		return yielderBlock(ba)
	}
	if kind, _, typed := methodFn(pt); f.lenient() && !isNil(pt) && (f.heldAsAny(pt) || kind == "Method" && !typed) { // `&nil` passes no block
		return f.heldProcBlock(ba, kind)
	}
	if isClass(pt, "Hash") {
		return f.hashBlock(ba, nparams)
	}
	ft, ok := pt.(TFunc)
	if kind, mf, typed := methodFn(pt); kind == "Method" {
		if !typed {
			f.errorf(ba, "&%s needs the method's signature, which a %s lost (decision 141)", f.f.text(ba.Expression.GetLocation()), pt)
		}
		ft, ok = mf, true
	}
	if !ok || !ft.Proc {
		return nil
	}
	if nparams < 0 && ft.Opt != 0 && isMethod(pt) {
		return splatBlock(ba)
	}
	count := f.procBlockCount(n, ba, pt, ft, nparams)
	loc := ba.Location
	if x, call := ba.Expression.(*parser.CallNode); call && !procLiteral(x) { // `&make`: run once, before the call, as MRI converts it
		e := f.genExpr(x, nil)
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(e))
		f.discardStmt(goIdentOr(tmp))
		ba = &parser.BlockArgumentNode{Location: loc, Expression: &exprNode{Node: x, e: expr{x: goExpr(tmp), typ: e.typ}}}
	}
	var ps, args []parser.Node
	var locals []string
	for i := range count {
		name := "x_" + strconv.Itoa(i)
		locals = append(locals, name)
		ps = append(ps, &parser.RequiredParameterNode{Location: loc, Name: name})
		args = append(args, &parser.LocalVariableReadNode{Location: loc, Name: name})
	}
	call := &parser.CallNode{Location: loc, Receiver: ba.Expression, Name: "call", Arguments: &parser.ArgumentsNode{Location: loc, Arguments: args}}
	return &parser.BlockNode{
		Location:   loc,
		Locals:     locals,
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Requireds: ps}},
		Body:       &parser.StatementsNode{Location: loc, Body: []parser.Node{call}},
	}
}

// hashBlock is `xs.map(&h)` as `xs.map { |x| h[x] }`: Hash#to_proc, a lambda of one argument (decision 638).
func (f *fctx) hashBlock(ba *parser.BlockArgumentNode, nparams int) *parser.BlockNode {
	if nparams > 1 {
		f.errorf(ba, "wrong number of arguments (given %d, expected 1): &%s is a Hash, looked up by one key", nparams, f.f.text(ba.Expression.GetLocation()))
	}
	loc, x := ba.Location, "x_0"
	e := f.genExpr(ba.Expression, nil)
	h := f.newTmp()
	f.define(goExpr(h), f.materialize(e)) // once, before the call, as MRI converts it
	f.discardStmt(goIdentOr(h))
	call := &parser.CallNode{Location: loc, Receiver: &exprNode{Node: ba.Expression, e: expr{x: goExpr(h), typ: e.typ}}, Name: "[]",
		Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{&parser.LocalVariableReadNode{Location: loc, Name: x}}}}
	return &parser.BlockNode{Location: loc, Locals: []string{x},
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: x}}}},
		Body:       &parser.StatementsNode{Location: loc, Body: []parser.Node{call}}}
}

// procBlockCount is how many of the nparams values given to the block ba, of type pt over ft, it passes on.
func (f *fctx) procBlockCount(n parser.Node, ba *parser.BlockArgumentNode, pt Type, ft TFunc, nparams int) int {
	count := len(ft.Params)
	lead := count
	if ft.Rest {
		lead--
	}
	lambda := nparams >= 0 && !f.lenient() && f.lambdaValue(ba.Expression, pt)
	switch {
	case lambda && nparams < lead && !f.hashSplatsLambda(n, pt):
		f.errorf(ba, "wrong number of arguments (given %d, expected %d): &%s is a lambda, which takes a yielded Array as one argument", nparams, lead, f.f.text(ba.Expression.GetLocation()))
	case lambda && nparams > lead && !ft.Rest && !isMethod(pt):
		f.errorf(ba, "wrong number of arguments (given %d, expected %d): &%s is a lambda", nparams, lead, f.f.text(ba.Expression.GetLocation()))
	case nparams > count && isMethod(pt), ft.Rest && nparams >= lead && (lambda || lead == 0 || nparams > 1):
		count = nparams
	}
	return count
}

// maybeNoBlock is a gem's `&v` of an untyped v given to a method whose block is optional: v held, read once, and its
// Go, which is nil when the call passes no block (faraday's `builder_class.new(&block)` with `block = nil`; decision 644).
func (f *fctx) maybeNoBlock(b *parser.BlockArgumentNode, sig *BlockSig) (*parser.BlockArgumentNode, ast.Expr) {
	if !f.lenient() || !sig.Optional && !sig.Untyped {
		return b, nil
	}
	if pt := f.probeType(b.Expression, nil); isNil(pt) || !isAny(pt) {
		return b, nil
	}
	e := f.genExpr(b.Expression, nil)
	if f.isLocalRead(b.Expression) {
		return b, xOf(e)
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), f.coerce(b, e, TAny{}))
	return &parser.BlockArgumentNode{Location: b.Location, Expression: &exprNode{Node: b.Expression, e: expr{x: goExpr(tmp), typ: TAny{}}}}, goExpr(tmp)
}

// heldProcBlock is procBlock for a gem's callable the types do not know, of kind "Method" or "".
func (f *fctx) heldProcBlock(ba *parser.BlockArgumentNode, kind string) *parser.BlockNode {
	// a gem's untyped callable as a block (rubocop's `aligned_with_any_line_range?(ranges, range, &predicate)`, where
	// predicate is one of two Method objects): `{ |*xs| predicate.call(*xs) }`, called when it runs (decision 444)
	loc := ba.Location
	xs := "xs_"
	call := &parser.CallNode{Location: loc, Receiver: ba.Expression, Name: "call", Arguments: &parser.ArgumentsNode{Location: loc,
		Arguments: []parser.Node{&parser.SplatNode{Location: loc, Expression: &parser.LocalVariableReadNode{Location: loc, Name: xs}}}}}
	var body parser.Node = call
	if kind != "Method" && !f.isLocalRead(ba.Expression) {
		// read once, before the call, as MRI converts `&expr` once
		tmp := f.newTmp()
		f.define(goExpr(tmp), f.coerce(ba, f.genExpr(ba.Expression, nil), TAny{}))
		f.discardStmt(goIdentOr(tmp))
		held := &exprNode{Node: ba.Expression, e: expr{x: goExpr(tmp), typ: TAny{}}}
		call.Receiver = held
		ba = &parser.BlockArgumentNode{Location: ba.Location, Expression: held}
	}
	if names, ok := f.c.boundedSendNames(f.f, ba.Expression); kind != "Method" && (!ok || len(names) > 0) { // it may be a Symbol when it runs, unless the walk shows it never holds a name (decision 509; rubocop's `sort_by!(&order)`, :itself or a lambda): `x.__send__(sym, *rest)`
		read := func() parser.Node { return &parser.LocalVariableReadNode{Location: loc, Name: xs} }
		mk := func(recv parser.Node, name string, args ...parser.Node) *parser.CallNode {
			c := &parser.CallNode{Location: loc, Receiver: recv, Name: name}
			if len(args) > 0 {
				c.Arguments = &parser.ArgumentsNode{Location: loc, Arguments: args}
			}
			return c
		}
		rest := &parser.SplatNode{Location: loc, Expression: mk(read(), "drop", &parser.IntegerNode{Location: parser.Location{StartOffset: loc.StartOffset}, Value: 1})}
		body = &parser.IfNode{Location: loc, Predicate: mk(ba.Expression, "is_a?", &parser.ConstantReadNode{Location: loc, Name: "Symbol"}),
			Statements: &parser.StatementsNode{Location: loc, Body: []parser.Node{mk(mk(read(), "first"), "__send__", ba.Expression, rest)}},
			Subsequent: &parser.ElseNode{Location: loc, Statements: &parser.StatementsNode{Location: loc, Body: []parser.Node{call}}}}
	}
	return &parser.BlockNode{
		Location:   loc,
		Locals:     []string{xs},
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Rest: &parser.RestParameterNode{Location: loc, Name: &xs}}},
		Body:       &parser.StatementsNode{Location: loc, Body: []parser.Node{body}},
	}
}

// splatBlock is `{ |*xs| m.call(*xs) }` for a Method m that may take any count.
func splatBlock(ba *parser.BlockArgumentNode) *parser.BlockNode {
	loc, xs := ba.Location, "xs_"
	call := &parser.CallNode{Location: loc, Receiver: ba.Expression, Name: "call", Arguments: &parser.ArgumentsNode{Location: loc,
		Arguments: []parser.Node{&parser.SplatNode{Location: loc, Expression: &parser.LocalVariableReadNode{Location: loc, Name: xs}}}}}
	return &parser.BlockNode{
		Location:   loc,
		Locals:     []string{xs},
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Rest: &parser.RestParameterNode{Location: loc, Name: &xs}}},
		Body:       &parser.StatementsNode{Location: loc, Body: []parser.Node{call}},
	}
}

// isMethod reports a Method value.
func isMethod(t Type) bool {
	kind, _, _ := methodFn(t)
	return kind == "Method"
}

// lambdaValue reports that x, of type t, is a lambda for certain, which takes its block's values one for one where a
// proc splats a lone Array: a Method, its to_proc, a lambda literal, or a local that is only ever one of those.
func (f *fctx) lambdaValue(x parser.Node, t Type) bool {
	if isMethod(t) {
		return true
	}
	switch v := x.(type) {
	case *parser.LambdaNode:
		return true
	case *parser.CallNode:
		if v.Name == "to_proc" && v.Receiver != nil && v.Arguments == nil {
			return isMethod(f.probeType(v.Receiver, nil))
		}
		_, bound := methodObjName(v.Name)
		return procLiteral(v) && v.Name == "lambda" || bound && len(callArgs(v)) == 1 && literalName(callArgs(v)[0]) != ""
	case *parser.LocalVariableReadNode:
		var body parser.Node = f.f.Root
		if f.m != nil && f.m.Node != nil {
			body = f.m.Node.Body
		}
		if f.isParam(v.Name) || body == nil {
			return false
		}
		writes := 0
		other := anyNode(body, func(n parser.Node) bool {
			if writtenLocal(n) != v.Name {
				return false
			}
			w, ok := n.(*parser.LocalVariableWriteNode)
			writes++
			if !ok {
				return true
			}
			if _, again := w.Value.(*parser.LocalVariableReadNode); again {
				return true
			}
			return !f.lambdaValue(w.Value, nil)
		})
		return writes > 0 && !other
	}
	return false
}

// hashSplatsLambda: MRI's Hash#map gives a lambda or Method of two parameters the key and the value, and Hash#find a
// lambda, where every other method raises ArgumentError.
func (f *fctx) hashSplatsLambda(n parser.Node, t Type) bool {
	c, ok := n.(*parser.CallNode)
	if !ok || c.Receiver == nil {
		return false
	}
	if c.Name != "map" && c.Name != "collect" && (isMethod(t) || c.Name != "find" && c.Name != "detect") {
		return false
	}
	return isClass(f.probeType(c.Receiver, nil), "Hash")
}

// genInstanceEval compiles instance_eval/class_eval/module_eval (and the
// *_exec forms) with a Proc or a literal block: the block runs with self
// rebound to the receiver (decision 164). A Proc stored from an escaping
// &block takes the receiver as its leading self param, and the receiver's
// class is recorded as that block's self type.
func (f *fctx) genInstanceEval(n *parser.CallNode, recv expr) (expr, bool) {
	switch n.Name {
	case "instance_eval", "class_eval", "module_eval", "instance_exec", "class_exec", "module_exec":
	default:
		return expr{}, false
	}
	args := callArgs(n)
	exec := strings.HasSuffix(n.Name, "_exec")
	if units := f.runEvalsAt(n); len(units) > 0 {
		return f.genRunEval(n, units), true
	}
	if n.Block == nil && f.lenient() && len(args) > 0 { // gem code (decision 172)
		return f.gemStringEval(n, recv), true
	}
	if n.Block == nil {
		f.errorf(n, "%s needs a block or a Proc (a String to eval is not supported)", n.Name)
	}
	switch b := n.Block.(type) {
	case *parser.BlockNode:
		if b.Parameters != nil {
			f.errorf(b, "%s with a literal block that takes parameters is not supported yet", n.Name)
		}
		if exec && len(args) > 0 {
			f.errorf(n, "%s with a literal block and arguments is not supported yet", n.Name)
		}
		if e, ok := f.genIvarsEval(b, recv); ok {
			return e, true
		}
		env := map[string]Type{}
		sig := &BlockSig{Ret: TVar{Name: "Ret_"}, Self: recv.typ}
		code := f.genClosure(n, b, sig, env)
		return expr{x: callOf(code, xOf(recv)), typ: subst(sig.Ret, env)}, true
	case *parser.BlockArgumentNode:
		return f.evalProcArg(n, b, recv, args, exec), true
	}
	f.errorf(n, "%s needs a literal block or a Proc", n.Name)
	return expr{}, false
}

// evalProcArg is instance_eval/instance_exec with `&proc`: a Proc that escaped takes the receiver as its self
// (decision 164); a gem's untyped one rebinds through rbSelfArg (decision 324).
func (f *fctx) evalProcArg(n *parser.CallNode, b *parser.BlockArgumentNode, recv expr, args []parser.Node, exec bool) expr {
	if lr, ok := b.Expression.(*parser.LocalVariableReadNode); ok && (n.Receiver == nil || isSelf(n.Receiver)) && f.localProcLiteral(lr.Name) {
		// `instance_exec(*a, &blk)` on self with a proc this method made: its self is already ours, so it is blk.call(*a)
		return f.genMethodCall(n, f.genExpr(lr, nil), "call", args, nil)
	}
	target := b.Expression
	if c, ok := target.(*parser.CallNode); ok && f.lenient() && f.f.sorbetCasts[c] != "" && isAny(f.probeType(callArgs(c)[0], nil)) {
		target = callArgs(c)[0] // `&T.cast(block, T.proc.returns(T.anything))` of an untyped block still rebinds (Homebrew's AbstractFlightBlock#abstract_phase)
	}
	p := f.genExpr(target, nil)
	if isAny(p.typ) && f.lenient() {
		ft := TFunc{Params: []Type{TAny{}}, Rest: true, Ret: TAny{}, Proc: true}
		p = withNode(f.coerce(b, p, ft), ft)
	}
	if o, isOpt := p.typ.(TOpt); isOpt { // instance_eval(&nil) raises, as MRI does
		if ft, ok := o.Elem.(TFunc); ok && ft.Proc {
			tmp := f.newTmp()
			f.define(goExpr(tmp), nodeOf(p))
			f.emitTree(ifThen(nil, binX(goExpr(tmp), token.EQL, leaf("nil")), panicX(argErrorX(strLit("wrong number of arguments (given 0, expected 1..3)")))))
			p = expr{x: &ast.ParenExpr{X: &ast.StarExpr{X: goExpr(tmp)}}, typ: ft}
		}
	}
	pt, ok := p.typ.(TFunc)
	if !ok || !pt.Proc {
		f.errorf(b, "%s needs a Proc, got %s", n.Name, p.typ)
	}
	if pt.Self == nil && f.lenient() && pt.Rest && len(pt.Params) == 1 && isAny(pt.Params[0]) && isAny(pt.Ret) {
		return f.evalUntypedBlock(n, p, recv, args, exec)
	}
	if pt.Self == nil {
		f.errorf(b, "%s on a Proc that does not escape cannot rebind self (decision 164)", n.Name)
	}
	args, passRecv := f.evalProcArgs(n, pt, args, exec)
	codes := make([]ast.Expr, 0, len(args)+2)
	self := recv
	if o, ok := recv.typ.(TOpt); ok && !isOpt(pt.Self) { // `@livecheck.instance_eval(&block)` of a Livecheck?: the object itself
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(recv))
		// ponytail: MRI runs the block with self nil, failing at its first call; this raises before it runs
		f.emitTree(ifThen(nil, binX(goExpr(tmp), token.EQL, leaf("nil")), exprS(noMethod(n.Name, leaf("nil")))))
		self = withNode(f.coerce(n, withDeref(goExpr(tmp), o, expr{typ: o.Elem}), pt.Self), pt.Self)
	}
	if passRecv { // MRI's instance_eval yields the receiver too: `configure { |c| c.time_zone "UTC" }`
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(self))
		self.x = goExpr(tmp)
		codes = append(codes, id(tmp), f.coerce(n, self, pt.Params[0]))
	} else {
		codes = append(codes, xOf(self))
	}
	for i, a := range args {
		pt0 := pt.Params[min(i, len(pt.Params)-1)]
		e := f.genExpr(a, pt0)
		codes = append(codes, f.coerce(a, e, pt0))
	}
	return expr{x: callOf(derefCode(p.x), codes...), typ: pt.Ret}
}

// evalProcArgs is the values instance_eval/instance_exec passes the Proc pt: decision 183's unannotated &block takes any
// count, the arguments of instance_exec, or for instance_eval the receiver (passRecv), as MRI yields it; a typed block
// takes exactly its parameters.
func (f *fctx) evalProcArgs(n *parser.CallNode, pt TFunc, args []parser.Node, exec bool) (vals []parser.Node, passRecv bool) {
	if pt.Rest && len(pt.Params) == 1 {
		if !exec {
			return nil, true
		}
		return args, false
	}
	if !exec && len(args) == 0 && len(pt.Params) == 1 { // rack's `{ (Builder) [self: Builder] -> void }`
		return nil, true
	}
	if len(args) != len(pt.Params) {
		f.errorf(n, "%s passes %d values but the block takes %d", n.Name, len(args), len(pt.Params))
	}
	return args, false
}

// gemStringEval is a gem's run-time string eval: it fails only if it runs, as a ScriptError a loader can rescue
// (Formulary's `module_eval(contents, path)`, decision 301).
func (f *fctx) gemStringEval(n *parser.CallNode, recv expr) expr {
	if f.m != nil && f.m.Name == "method_missing" && n.Name != "instance_eval" {
		// a method_missing memoizing the name it answers as a def (bindata's BasePrimitive): without it, the next
		// call reaches method_missing again and gets the same answer (decision 324)
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}
	}
	if srcs := f.bootSources(n); len(srcs) > 0 {
		src := callArgs(n)[0]
		site := strLit(fmt.Sprintf("%s:%d", f.f.Name, f.f.line(n.Location.StartOffset)))
		args := slices.Concat([]ast.Expr{site, f.coerce(n, recv, TAny{}), f.coerce(src, f.genExpr(src, nil), TAny{})}, srcs)
		return expr{x: goCall("rbBootEvaluated", "", args...), typ: TAny{}}
	}
	if !recv.classObj {
		f.discard(recv) // `(scope_class || Object).class_eval(src)`: the temporary it was built in is used
	}
	msg := fmt.Sprintf("rugaroo: %s of a String at run time is not supported (%s:%d)", n.Name, f.f.Name, f.f.line(n.Location.StartOffset))
	return expr{x: goCall("panic", "", goCall("rbNoStringEval", "", strLit(msg))), typ: TVoid{}, stmt: true, noreturn: true}
}

// memoOfMissing reports a gem's `class << self; self; end.class_eval do ... define_method(name) ... end` in a method the
// class's method_missing calls (builder's cache_method_call): it only makes the missed name a method, and without it the
// next call reaches method_missing again and gets the same answer (decisions 324, 664).
func (f *fctx) memoOfMissing(n *parser.CallNode) bool {
	if n.Name != "class_eval" || !f.lenient() || f.m == nil || f.owner == nil || n.Arguments != nil {
		return false
	}
	sc, ok := n.Receiver.(*parser.SingletonClassNode)
	if !ok || !isSelf(sc.Expression) || !isSelf(soleStmt(sc.Body)) {
		return false
	}
	blk, ok := n.Block.(*parser.BlockNode)
	mm := f.owner.lookup("method_missing")
	if !ok || mm == nil || mm.M.Node == nil {
		return false
	}
	calls := func(body parser.Node, name string) bool {
		return anyNode(body, func(x parser.Node) bool {
			c, ok := x.(*parser.CallNode)
			return ok && c.Name == name && c.Receiver == nil
		})
	}
	return calls(blk.Body, "define_method") && calls(mm.M.Node.Body, f.m.Name)
}

// bootSources are the Strings boot saw n, a class_eval of a computed source, compile on named modules of the program
// (Sequel's `mod.class_eval lines.join("\n")`): their bodies are collected already, so with one of them on its module the call
// does nothing (decision 204).
func (f *fctx) bootSources(n *parser.CallNode) []ast.Expr {
	if n.Name != "class_eval" && n.Name != "module_eval" || len(callArgs(n)) == 0 {
		return nil
	}
	loc := n.Location
	if n.MessageLoc != nil {
		loc = *n.MessageLoc
	}
	var out []ast.Expr
	for _, e := range f.c.evalSources[f.f.bootLoc(loc.StartOffset)] {
		if f.c.classes[e.Self] != nil {
			out = append(out, strLit(f.c.classes[e.Self].displayName()), strLit(e.Source))
		}
	}
	return out
}

// liveStringEval is a gemStringEval's panic as the plain call inside it, which raises too: a statement whose value
// nobody wants, so the code after it is not dead to go vet (Roda's `class_eval("def ..."); private name`). nil for
// any other.
func liveStringEval(x ast.Expr) ast.Expr {
	call, ok := x.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return nil
	}
	in, ok := call.Args[0].(*ast.CallExpr)
	if !ok {
		return nil
	}
	if fn, ok := identText(in.Fun); !ok || fn != "rbNoStringEval" {
		return nil
	}
	return in
}

// evalUntypedBlock is a gem's instance_eval/instance_exec of an untyped &block (bindata's `parser.instance_eval(&block)`):
// a dynamic block rebinds the self it is given first (decision 324).
func (f *fctx) evalUntypedBlock(n parser.Node, p, recv expr, args []parser.Node, exec bool) expr {
	self := f.coerce(n, recv, TAny{})
	codes := []ast.Expr{&ast.StarExpr{X: xOf(p)}, self}
	if !exec {
		codes = append(codes, self) // instance_eval yields the receiver too
	} else if slices.ContainsFunc(args, isSplat) {
		if spread, ok := f.anySpread(args); ok { // `instance_exec(*args, &block)`
			return expr{x: spreadCall(id("rbEvalBlock"), append(codes, spread)...), typ: TAny{}}
		}
	}
	for _, a := range args {
		if exec {
			codes = append(codes, f.coerce(a, f.genExpr(a, nil), TAny{}))
		}
	}
	return expr{x: goCall("rbEvalBlock", "", codes...), typ: TAny{}}
}

// procCall is a method on a Proc value.
func (f *fctx) procCall(n parser.Node, recv expr, t TFunc, name string, args []parser.Node, block parser.Node) expr {
	if block != nil && slices.Contains([]string{"call", "()", "[]", "yield", "===", "arity", "lambda?", "parameters", "to_proc", ">>", "<<", "curry"}, name) {
		f.errorf(n, "a Proc's %s does not take a block", name)
	}
	if t.Curry.on() { // MRI's curried lambda takes any count
		switch name {
		case "call", "()", "[]", "yield", "===":
			return f.curryInvoke(n, recv, t, args)
		case "arity":
			f.discard(recv)
			return expr{x: intLit("-1"), typ: f.cls("Integer"), lit: true}
		case "parameters":
			f.errorf(n, "parameters of a curried Proc is not supported")
		}
	}
	if l, ok := f.procLit(t); ok && (!l.shared || name == "lambda?" && !l.mixed) && len(args) == 0 && (name == "lambda?" || name == "arity" || name == "parameters") {
		f.discard(recv)
		return f.procInfo(n, name, l.lambda, l.params)
	}
	switch name {
	case "curry":
		return f.procCurry(n, recv, t, args)
	case "call", "()", "[]", "yield", "===":
		return f.procInvoke(n, recv, t, args)
	case "arity":
		f.discard(recv)
		arity := len(t.Params)
		if t.Rest {
			arity = -arity // MRI: ->(a, *b) is -2
		}
		if t.Opt == optC { // `"x".method(:center).to_proc`
			arity = -1
		}
		return expr{x: intLit(strconv.Itoa(arity)), typ: f.cls("Integer"), lit: true}
	case "lambda?":
		f.discard(recv)
		return f.lambdaGuess(n)
	case "parameters":
		return f.procParameters(recv, t)
	case "to_proc":
		return recv
	case ">>", "<<":
		return f.procCompose(n, recv, t, name, args)
	}
	if e := f.c.classes["Proc"].lookup(name); e != nil && !untypedIntrinsics[name] {
		if e.Owner.Name == "Proc" {
			f.errorf(n, "a Proc is a Go func: a method defined on Proc (%s) cannot be called on one", name)
		}
		return f.callEntry(n, e, recv, args, block)
	}
	return f.universalCall(n, recv, name, args, block)
}

// procParameters is Proc#parameters from the Proc's Go type: each parameter `[:req, :name]` (`:rest` for a `*rest`), as a
// lambda's (lambda? is always true here). A Go func carries no names, so they are positional (`:p1`, `:p2`, ...):
// rubocop-ast's `with_temp_variables(&block)` reads `block.parameters.map(&:last)` only for the text of the Ruby
// source it generates, which boot's eval record already compiled (decision 204). ponytail: a literal block's names
// would need carrying beside the func.
func (f *fctx) procParameters(recv expr, t TFunc) expr {
	f.discard(recv)
	items := make([]ast.Expr, 0, len(t.Params))
	for i := range t.Params {
		kind := "req"
		if t.Rest && i == len(t.Params)-1 {
			kind = "rest"
		}
		items = append(items, arrayLit("Symbol", []ast.Expr{callOf(id("Symbol"), strLit(kind)), callOf(id("Symbol"), strLit("p"+strconv.Itoa(i+1)))}))
	}
	sym := f.cls("Symbol")
	inner := TClass{C: f.c.classes["Array"], Args: []Type{sym}}
	code := ast.Expr(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: &ast.StarExpr{X: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("Symbol")}}}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: &ast.CompositeLit{Type: &ast.ArrayType{Elt: &ast.StarExpr{X: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("Symbol")}}}, Elts: items}}}}})
	return expr{x: code, typ: TClass{C: f.c.classes["Array"], Args: []Type{inner}}}
}

// procCallLoose is a call whose arguments do not bind one by one: a proc's (or a gem's Proc's) with another count or a
// lone Array, and one of a value that is a proc or a lambda, which rbDyn_procCall tells apart.
func (f *fctx) procCallLoose(n parser.Node, recv expr, t TFunc, args []parser.Node) (expr, bool) {
	if t.Self != nil {
		return expr{}, false
	}
	uneven := len(args) != len(t.Params) || slices.ContainsFunc(args, isSplat)
	if f.lenient() && !t.Rest && uneven {
		return f.procInvokeLoose(recv, t, args), true
	}
	if len(t.Params) == 0 && len(args) > 0 && t.Lits&kindProc != 0 { // `proc { 7 }.call(1)`: it has no Src to know its literal by, so its value tells
		return f.genDynCall(n, recv, "call", args), true
	}
	if l, _ := f.procLit(t); l.mixed && len(t.Params) > 0 && (uneven || len(args) == 1 && len(t.Params) > 1) {
		return f.genDynCall(n, recv, "call", args), true
	}
	if f.splatsLoneArg(t, args) {
		return f.procSplatInvoke(recv, t, args[0]), true
	}
	if !t.Rest && uneven && f.isProcSrc(t) {
		return f.procInvokeLoose(recv, t, args), true
	}
	return expr{}, false
}

// procInvoke is a Proc's call/()/[]/yield/===: an arity check, each argument
// coerced to its parameter, then a Go call through the function pointer.
func (f *fctx) procInvoke(n parser.Node, recv expr, t TFunc, args []parser.Node) expr {
	if e, ok := f.procCallLoose(n, recv, t, args); ok {
		return e
	}
	last := len(t.Params) - 1
	if t.Rest && isAny(t.Params[last]) && t.Self == nil && len(args) > last && (slices.ContainsFunc(args[last:], isSplat) || onlyKwSplats(args[last:]) != nil) {
		// `task.call(*args)` of a (*untyped) Proc: the leading values, then every rest value spread into one slice
		codes := make([]ast.Expr, last, last+1)
		for i, a := range args[:last] {
			codes[i] = f.coerce(a, f.genExpr(a, t.Params[i]), t.Params[i])
		}
		spread, ok := f.anySpreadKw(args[last:])
		if !ok {
			spread = &ast.CompositeLit{Type: &ast.ArrayType{Elt: id("any")}, Elts: f.anyArgsX(args[last:])}
		}
		return expr{x: spreadCall(derefCode(recv.x), append(codes, spread)...), typ: t.Ret}
	}
	if !t.Rest && t.Self == nil && slices.ContainsFunc(args, isSplat) {
		return f.procInvokeLoose(recv, t, args)
	}
	switch {
	case t.Rest && len(args) < last:
		f.errorf(n, "wrong number of arguments (given %d, expected %d+)", len(args), last)
	case !t.Rest && len(args) != len(t.Params):
		f.errorf(n, "wrong number of arguments (given %d, expected %d)", len(args), len(t.Params))
	}
	codes := make([]ast.Expr, len(args))
	for i, a := range args {
		pi := i
		if t.Rest {
			pi = min(i, last) // every argument past the leading ones is the rest's element
		}
		want := t.Params[pi]
		if t.Src != "" && f.c.round && isAny(want) {
			want = nil
		}
		mark := f.buf.Len()
		e := f.genExpr(a, want)
		f.pinBeforeX(mark, codes[:i]) // `k[i += 1, i += 1]`: each argument is read at its turn
		codes[i] = f.coerce(a, e, t.Params[pi])
	}
	if t.Self != nil { // an escaped block: its self is rebound by instance_eval, so Proc#call is a compile error (decision 164)
		f.errorf(n, "a Proc whose self is rebound by instance_eval cannot be called with call/./[]: it takes no lexical self (decision 164)")
	}
	return expr{x: callOf(derefCode(recv.x), codes...), typ: t.Ret}
}

// procCompose is a Proc's >> or <<: a ref'd closure calling one Proc then the
// other, the receiver first for >> and the argument first for <<.
func (f *fctx) procCompose(n parser.Node, recv expr, t TFunc, name string, args []parser.Node) expr {
	if len(args) != 1 {
		f.errorf(n, "%s takes one Proc", name)
	}
	mark := f.buf.Len()
	g := f.genExpr(args[0], nil)
	pin := []expr{recv} // the receiver runs first, whichever side of the pair it ends up on (decision 98)
	f.pinExprs(mark, pin)
	recv = pin[0]
	if mt, ok := g.typ.(TClass); ok && isMethod(mt) {
		if _, _, typed := methodFn(mt); typed {
			g, _ = f.methodValueCall(n, g, mt, "to_proc", nil, nil)
		}
	}
	gt, ok := g.typ.(TFunc)
	if !ok || !gt.Proc {
		f.errorf(n, "%s takes a Proc, got %s", name, g.typ)
	}
	firstT, secondT := t, gt
	if name == "<<" {
		firstT, secondT = gt, t
	}
	if len(secondT.Params) != 1 && (!secondT.Rest || len(secondT.Params) != 2) || !typeEq(secondT.Params[0], firstT.Ret) && !isAny(secondT.Params[0]) || isVoid(firstT.Ret) {
		f.errorf(n, "cannot compose %s with %s", firstT, secondT)
	}
	out := TFunc{Params: firstT.Params, Ret: secondT.Ret, Proc: true, Rest: firstT.Rest}
	ps := make([]string, 0, len(firstT.Params))
	as := make([]ast.Expr, 0, len(firstT.Params))
	for i, p := range firstT.Params {
		variadic := ""
		if firstT.Rest && i == len(firstT.Params)-1 {
			variadic = "..."
		}
		ps = append(ps, "a"+strconv.Itoa(i)+" "+variadic+f.c.goType(p))
		as = append(as, id("a"+strconv.Itoa(i)))
	}
	callFirst := callOf
	if firstT.Rest {
		callFirst = spreadCall
	}
	inner := ast.Expr(callFirst(&ast.ParenExpr{X: &ast.StarExpr{X: ast.NewIdent("first")}}, as...))
	if !typeEq(secondT.Params[0], firstT.Ret) {
		inner = f.coerce(n, expr{x: inner, typ: firstT.Ret}, secondT.Params[0])
	}
	body := ast.Stmt(retX(callOf(&ast.ParenExpr{X: &ast.StarExpr{X: ast.NewIdent("second")}}, inner)))
	if isVoid(secondT.Ret) {
		body = exprS(callOf(&ast.ParenExpr{X: &ast.StarExpr{X: ast.NewIdent("second")}}, inner))
	}
	ret := ""
	if !isVoid(secondT.Ret) {
		ret = " " + f.c.goType(secondT.Ret)
	}
	// the literal's parameters follow the written order of the operands, so Go evaluates the receiver first
	params := "first " + f.c.goType(firstT) + ", second " + f.c.goType(secondT)
	if name == "<<" {
		params = "second " + f.c.goType(secondT) + ", first " + f.c.goType(firstT)
	}
	code := callOf(lineLit("("+params+") "+f.c.goType(out), retX(callOf(id("Ref"), lineLit("("+strings.Join(ps, ", ")+")"+ret, body)))), xOf(recv), xOf(g))
	return expr{x: code, typ: out}
}

// localProcLiteral reports a local of the current method assigned a `proc { }` literal, whose self is the method's.
func (f *fctx) localProcLiteral(name string) bool {
	if f.m == nil || f.m.Node == nil {
		return false
	}
	return anyNode(f.m.Node.Body, func(n parser.Node) bool {
		w, ok := n.(*parser.LocalVariableWriteNode)
		if !ok || w.Name != name {
			return false
		}
		c, ok := w.Value.(*parser.CallNode)
		return ok && c.Receiver == nil && (c.Name == "proc" || c.Name == "lambda") && c.Block != nil
	})
}

// procInvokeLoose calls a proc as Ruby's proc semantics do (gem code): a splat spread by position, extra arguments
// dropped, missing ones nil.
func (f *fctx) procInvokeLoose(recv expr, t TFunc, args []parser.Node) expr {
	var vals []ast.Expr // each argument as untyped, a splat's elements spread
	spread := ""
	for _, a := range args {
		if sp, ok := a.(*parser.SplatNode); ok {
			e := f.genExpr(sp.Expression, nil)
			tmp := f.newTmp()
			f.define(goExpr(tmp), goCall("rbSplatObj", "", f.coerce(sp, e, TAny{}))) // an object's own to_a spreads (`yield(*pair)`, a Node; decision 444)
			spread = tmp
			continue
		}
		vals = append(vals, f.coerce(a, f.genExpr(a, nil), TAny{}))
	}
	all := f.newTmp()
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(all)}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.CompositeLit{Type: &ast.ArrayType{Elt: leaf("any")}, Elts: vals}}})
	if spread != "" {
		f.assignTo(goExpr(all), spreadCall(leaf("append"), goExpr(all), goExpr(spread)))
		if len(t.Params) > 1 && f.isProcSrc(t) { // the splat's count is known when it runs: one Array spreads again
			f.assignTo(goExpr(all), goCall("rbAutoSplat", "", goExpr(all)))
		}
	}
	if !f.lenient() && !f.isProcSrc(t) { // a lambda's: a splat's count is known when it runs
		count := intLit(strconv.Itoa(len(t.Params)))
		f.exprStmt(goCall("rbArity", "", goCall("len", "", goExpr(all)), count, count))
	}
	codes := make([]ast.Expr, len(t.Params))
	for i, p := range t.Params {
		codes[i] = rbAsCall(f.c.goType(p), callOf(id("rbAt"), id(all), intLit(strconv.Itoa(i))), p.String())
	}
	if f.lenient() && spread != "" && len(t.Params) == 1 && f.c.goType(t.Params[0]) == "any" {
		// a splat's count is known when it runs, and the block has one Go parameter: several values go as the Array a
		// block of several parameters spreads (`yield(*pair)` into `|key, value|`; decision 444)
		codes[0] = callOf(id("rbYieldOne"), id(all))
	}
	return expr{x: callOf(derefCode(recv.x), codes...), typ: t.Ret}
}

// procLiteral: `-> { }`, `proc { }`, `lambda { }`.
func procLiteral(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.LambdaNode:
		return true
	case *parser.CallNode:
		_, blk := n.Block.(*parser.BlockNode)
		return blk && n.Receiver == nil && n.Arguments == nil && (n.Name == "proc" || n.Name == "lambda")
	}
	return false
}

// adoptBind is ann with the bound self of a Proc value of the same shape (decision 231): Sorbet's
// `T.let(block, T.nilable(T.proc.void))` of a `T.proc.bind(Parser)` block drops the bind its type cannot carry, where
// rugaroo's Proc type takes self as a parameter.
func adoptBind(ann, val Type) Type {
	vf, ok := stripOpt(val).(TFunc)
	if !ok || vf.Self == nil {
		return ann
	}
	o, opt := ann.(TOpt)
	af, ok := stripOpt(ann).(TFunc)
	if !ok || af.Self != nil || len(af.Params) != len(vf.Params) || af.Rest != vf.Rest {
		return ann
	}
	af.Self = vf.Self
	if opt {
		o.Elem = af
		return o
	}
	return af
}

// derefCode is `(*p)` for a Proc pointer p, and x itself for `(&x)`: a func just boxed as a Proc, whose `(*(&x))`
// staticcheck's SA4001 rejects.
func derefCode(p ast.Expr) ast.Expr {
	if inner, ok := strings.CutPrefix(goRender(p), "(&"); ok && strings.HasSuffix(inner, ")") && balancedParens(inner[:len(inner)-1]) {
		return goExpr(inner[:len(inner)-1])
	}
	return &ast.ParenExpr{X: &ast.StarExpr{X: p}}
}

// isLocalRead reports whether n reads a local variable.
func (f *fctx) isLocalRead(n parser.Node) bool {
	_, ok := n.(*parser.LocalVariableReadNode)
	return ok
}

// procFromBlockArg is `proc(&p)` and `Proc.new(&p)` (decision 47): a Proc is already a lambda-like *func, so the
// result is p itself; of a Proc? it is `p || raise ArgumentError`, and of nil it raises, as MRI does.
func (f *fctx) procFromBlockArg(n *parser.CallNode, ba *parser.BlockArgumentNode, expected Type) (expr, bool) {
	if ba.Expression == nil {
		return expr{}, false
	}
	pt := f.probeType(ba.Expression, nil)
	if ft, ok := pt.(TFunc); ok && ft.Proc {
		return f.genExpr(ba.Expression, expected), true
	}
	o, isOpt := pt.(TOpt)
	if isOpt {
		if ft, ok := o.Elem.(TFunc); !ok || !ft.Proc {
			return expr{}, false
		}
	} else if !isNil(pt) {
		return expr{}, false
	}
	loc := n.Location
	raise := &parser.CallNode{Location: loc, Name: "raise", Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{
		&parser.ConstantReadNode{Location: loc, Name: "ArgumentError"},
		&parser.StringNode{Location: loc, Unescaped: parser.RubyString{Value: "tried to create Proc object without a block"}},
	}}}
	if !isOpt {
		return f.genExpr(raise, expected), true
	}
	src := ba.Expression
	if !f.isLocalRead(src) { // read once, as MRI converts `&expr` once
		tmp := f.newTmp()
		e := f.genExpr(src, nil)
		f.define(goExpr(tmp), nodeOf(e))
		f.discardStmt(goIdentOr(tmp))
		src = &exprNode{Node: src, e: expr{x: goExpr(tmp), typ: e.typ}}
	}
	or := f.c.rewrite(n, func() parser.Node { return &parser.OrNode{Location: loc, Left: src, Right: raise} })
	return f.genExpr(or, expected), true
}

// procBlockArgCall is `proc(&p)`; a refused one reports what proc takes.
func (f *fctx) procBlockArgCall(n *parser.CallNode, expected Type) (expr, bool) {
	if n.Name != "proc" {
		return expr{}, false
	}
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok && n.Arguments == nil {
		if e, ok := f.procFromBlockArg(n, ba, expected); ok {
			return e, true
		}
	}
	f.errorf(n, "proc needs a literal block or a Proc")
	return expr{}, false
}

// symLambda is the block `lambda(&:response)` stands for: `{ |x| x.response }`.
func symLambda(sym *parser.SymbolNode, loc parser.Location) *parser.BlockNode {
	x := "x1_"
	call := &parser.CallNode{Location: loc, Receiver: &parser.LocalVariableReadNode{Location: loc, Name: x}, Name: sym.Unescaped.Value}
	return &parser.BlockNode{Location: loc, Locals: []string{x},
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: x}}}},
		Body:       &parser.StatementsNode{Location: loc, Body: []parser.Node{call}}}
}
