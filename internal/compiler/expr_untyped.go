package compiler

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// dynEach is a gem's `x.each { |a, b| }` on an untyped x, as a Rack app's headers and body are (decision 176).
func (f *fctx) dynEach(n parser.Node, recv expr, b *parser.BlockNode) expr {
	k := len(f.blockParamList(b.Parameters))
	f.c.dynEach = true
	if k == 0 { // liquid's `@input.each { return false }`: each element runs the block, which takes none (decision 331)
		clo := f.genClosure(n, b, &BlockSig{Ret: TVoid{}}, nil)
		return expr{x: goCall("rbEachAny1", "", xOf(recv), closureCallLit("(any)", clo, exprS(callOf(&ast.ParenExpr{X: clo})))), typ: TAny{}}
	}
	params, xs := make([]Type, k), make([]ast.Expr, k) // 3+ parameters splat each element across them, as MRI's
	for i := range k {
		params[i], xs[i] = TAny{}, &ast.IndexExpr{X: id("xs_"), Index: intLit(strconv.Itoa(i))}
	}
	clo := f.genClosure(n, b, &BlockSig{Params: params, Ret: TVoid{}}, nil)
	if k == 1 { // the closure is a func(any) already: no []any per element (decision 529)
		return expr{x: goCall("rbEachAny1", "", xOf(recv), clo), typ: TAny{}}
	}
	return expr{x: goCall("rbEachAny", "", xOf(recv), intLit(strconv.Itoa(k)), closureCallLit("(xs_ ...any)", clo, exprS(callOf(&ast.ParenExpr{X: clo}, xs...)))), typ: TAny{}}
}

// gemDynShortcut is a gem's untyped call the runtime answers without a dispatcher (decision 324): `names.zip(objs)`
// (bindata's Struct#each_pair) and a blockless `pairs.each`, an Enumerator over the elements.
func (f *fctx) gemDynShortcut(n parser.Node, recv expr, name string, args []parser.Node) (expr, bool) {
	switch {
	case !f.lenient():
	case name == "zip" && len(args) > 0 && !slices.ContainsFunc(args, isSplat):
		f.c.dynEach = true
		codes := make([]ast.Expr, 0, len(args)+1)
		codes = append(codes, f.coerce(n, recv, TAny{}))
		for _, a := range args {
			codes = append(codes, f.coerce(a, f.genExpr(a, nil), TAny{}))
		}
		return expr{x: goCall("rbZipAny", "", codes...), typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}, true
	case name == "each" && len(args) == 0:
		f.c.dynEach = true
		return expr{x: goCall("rbEachEnumAny", "", f.coerce(n, recv, TAny{})), typ: TAny{}}, true
	case name == "scan" && len(args) == 1 && f.c.classes["String"].lookup("__scan_any") != nil:
		return f.dynStringScan(n, recv, args), true
	case (name == "each_cons" || name == "each_slice") && len(args) == 1 && !isSplat(args[0]):
		// `tokens.each_cons(2).all? { |a, b| ... }` with no block on an untyped list (rubocop-ast's tokens_sorted?): the
		// Array's own blockless form over its elements (decision 444)
		f.c.dynEach = true
		elems := expr{x: goCall("rbElemsAny", "", f.coerce(n, recv, TAny{})), typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}
		// an untyped count (sidekiq's `args.each_slice(batch_size)`) as an Integer: left untyped, the call comes back here
		count := expr{x: f.coerce(args[0], f.genExpr(args[0], nil), f.cls("Integer")), typ: f.cls("Integer")}
		return f.genMethodCall(n, elems, name, []parser.Node{&exprNode{Node: args[0], e: count}}, nil), true
	case (name == "with_index" || name == "each_with_index") && len(args) == 0:
		// `x.each.with_index` with no block on an untyped Enumerator (or anything with an each): the pairs, as an
		// Array's each_with_index enumerator gives them (decision 444)
		f.c.dynEach = true
		elems := expr{x: goCall("rbElemsAny", "", f.coerce(n, recv, TAny{})), typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}
		return f.genMethodCall(n, f.genMethodCall(n, elems, "each", nil, nil), "__with_index_enum", nil, nil), true
	}
	return expr{}, false
}

// dynStringScan is a gem's `x.scan(re)` on an untyped x: a String's matches or groups as its pattern has them
// (liquid's `token.scan(ContentOfVariable)`), anything else's scan (a StringScanner's) as before (decision 331).
func (f *fctx) dynStringScan(n parser.Node, recv expr, args []parser.Node) expr {
	r, res, sv := f.newTmp(), f.newTmp(), f.newTmp()
	f.varDecl(r, "any", f.coerce(n, recv, TAny{})) // declared: a String's own scan by an untyped pattern comes here too
	f.varDecl(res, "any", nil)
	f.ifElseInto(res, define(xs(id(sv), id("ok")), assertX(id(r), "String")), leaf("ok"), func() ast.Expr {
		return f.coerce(n, f.genMethodCall(n, expr{x: goExpr(sv), typ: f.cls("String")}, "__scan_any", args, nil), TAny{})
	}, func() ast.Expr {
		f.c.noteDyn("scan")
		codes := make([]ast.Expr, 0, 2+len(args))
		codes = append(codes, id("rbCall"), id(r))
		for _, a := range args {
			codes = append(codes, f.coerce(a, f.genExpr(a, nil), TAny{}))
		}
		return goCall("rbDyn"+f.c.dynGoName("scan"), "", codes...)
	})
	return expr{x: goExpr(res), typ: TAny{}}
}

// dynStringIters: String's iterators, which an untyped receiver's block call answers in a String arm (decision 534).
var dynStringIters = map[string]bool{"each_char": true, "each_byte": true, "each_line": true}

// stringArm: a block of an untyped receiver's String iterator that leaves only by its end, so both arms can hold it.
func stringArm(recv expr, name string, args []parser.Node, b *parser.BlockNode) bool {
	return isAny(recv.typ) && dynStringIters[name] && len(args) == 0 && (b.Body == nil || !blockBreaks(b.Body) && !blockBreaksValue(b.Body))
}

// dynStringBlock is a gem's `x.each_char { |c| }` on an untyped x: a String walks itself with the block typed (rubocop-ast's offset cache), anything else dispatches as before (decision 534).
func (f *fctx) dynStringBlock(n parser.Node, recv expr, name string, b *parser.BlockNode) expr {
	r, res, sv := f.newTmp(), f.newTmp(), f.newTmp()
	f.define(goExpr(r), f.coerce(n, recv, TAny{}))
	f.varDecl(res, "any", nil)
	str := expr{x: goExpr(sv), typ: f.cls("String")}
	if f.probeErr(func() { f.genMethodCall(n, str, name, nil, b) }) != nil {
		f.discardStmt(goIdentOr(res))
		f.assignTo(goExpr(res), xOf(f.genDynBlockCall(n, expr{x: goExpr(r), typ: TAny{}}, name, nil, b)))
		return expr{x: goExpr(res), typ: TAny{}}
	}
	f.ifElseInto(res, define(xs(id(sv), id("ok")), assertX(id(r), "String")), leaf("ok"), func() ast.Expr {
		f.redeclareBlockLocals(b)
		e := f.genMethodCall(n, str, name, nil, b)
		if isVoid(e.typ) || e.stmt {
			f.emitExprStmt(n, e)
			return goIdentOr(sv)
		}
		return f.coerce(n, e, TAny{})
	}, func() ast.Expr {
		f.redeclareBlockLocals(b)
		return xOf(f.genDynBlockCall(n, expr{x: goExpr(r), typ: TAny{}}, name, nil, b))
	})
	return expr{x: goExpr(res), typ: TAny{}}
}

// dynBlockArgCall is an untyped receiver's call given `&expr`: a method's own block passed on, or a callable or a
// Symbol decided when it runs.
func (f *fctx) dynBlockArgCall(n parser.Node, recv expr, name string, args []parser.Node, ba *parser.BlockArgumentNode) (expr, bool) {
	if v, ok := f.dynBlockValue(n, ba); ok { // a method's own `&block` passed on (concurrent-ruby's `ns_initialize(opts, &block)`)
		if f.c.dynBlockNames == nil {
			f.c.dynBlockNames = map[string]bool{}
		}
		f.c.dynBlockNames[name] = true
		return f.genDynCall(n, recv, name, append(slices.Clone(args), &exprNode{e: expr{x: v, typ: TAny{}}})), true
	}
	if ba.Expression != nil {
		if pb := f.procBlock(n, ba, -1); pb != nil { // `&order`, a callable or a Symbol decided when it runs (decision 444)
			if ps, ok := pb.Parameters.(*parser.BlockParametersNode); ok && ps.Parameters != nil && ps.Parameters.Rest != nil && len(pb.Locals) == 1 {
				// a dynamic block takes named parameters: `{ |x| xs = [x]; ... }`, the one value an iterator yields
				loc, x, xs := pb.Location, "x1_", pb.Locals[0]
				st, _ := pb.Body.(*parser.StatementsNode)
				one := &parser.LocalVariableWriteNode{Location: loc, Name: xs, Value: &parser.ArrayNode{Location: loc, Elements: []parser.Node{&parser.LocalVariableReadNode{Location: loc, Name: x}}}}
				pb = &parser.BlockNode{Location: loc, Locals: []string{x, xs},
					Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: x}}}},
					Body:       &parser.StatementsNode{Location: loc, Body: append([]parser.Node{one}, st.Body...)}}
			}
			return f.genDynBlockCall(n, recv, name, args, pb), true
		}
	}
	return expr{}, false
}

// universalBlockCall is universalCall with a block: one method every receiver shares, or a gem's untyped each.
func (f *fctx) universalBlockCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr { //nolint:cyclop // one case per form of call
	if e := f.c.universalOnly(name); e != nil { // the same method on every receiver: no dispatch needed
		return f.callEntry(n, e, recv, args, block)
	}
	if f.c.isNumericMod(classOf(recv.typ)) {
		f.errorf(n, "a block on a Numeric is not supported: narrow it with is_a? first (decision 142)")
	}
	if b, ok := block.(*parser.BlockNode); ok && name == "each" && len(args) == 0 && f.blocksOnAny() && isAny(recv.typ) {
		if !f.lenient() && f.uncaughtBreak(b) {
			return f.dynBlockBreakCatch(b, func() expr { return f.dynEach(n, recv, b) })
		}
		return f.dynEach(n, recv, b)
	}
	if ba, ok := block.(*parser.BlockArgumentNode); ok && name == "each" && len(args) == 0 && f.blocksOnAny() && f.c.goType(recv.typ) != "" && (isAny(recv.typ) || isTypeVar(recv.typ)) &&
		f.isBlockParam(ba.Expression) && !f.iterator && f.blockSig != nil && len(f.blockSig.Params) >= 1 && len(f.blockSig.Params) <= 2 {
		return f.dynEachForward(n, recv)
	}
	if e, ok := f.forwardedEnum(n, recv, name, args, block); ok {
		return e
	}
	name = f.untypedEnumName(recv, name, args)
	if !f.lenient() && strEditBlocks[name] && f.c.hasSharedStrs() {
		f.errorf(n, "%s with a block on a String held untyped is not supported where Strings are edited in place: the block may edit it, which Ruby refuses", name)
	}
	if f.foldsUntyped(name, block) && f.heldAsAny(recv.typ) {
		return f.dynEnumBlock(n, withNode(f.coerce(n, recv, TAny{}), TAny{}), name, args, block)
	}
	if b, ok := block.(*parser.BlockNode); ok && f.blocksOnAny() {
		if stringArm(recv, name, args, b) {
			return f.dynStringBlock(n, recv, name, b)
		}
		return f.genDynBlockCall(n, recv, name, args, b)
	}
	if ba, ok := block.(*parser.BlockArgumentNode); ok && f.blocksOnAny() {
		if e, ok := f.dynBlockArgCall(n, recv, name, args, ba); ok {
			return e
		}
	}
	f.untypedParamBlockError(n)
	f.errorf(n, "blocks on untyped receivers are not supported%s", f.untypedRecvNote(n))
	return expr{}
}

// strEditBlocks read the receiver's text while their block runs: MRI raises when the block edits it.
var strEditBlocks = map[string]bool{"gsub": true, "sub": true, "gsub!": true, "sub!": true}

// blocksOnAny reports whether a block may run on a receiver whose class only the run knows: in gem code always, in the
// program's own once a compile that types every such receiver has failed (decision 669). The prelude's is typed.
func (f *fctx) blocksOnAny() bool {
	if f.lenient() {
		return true
	}
	if f.f == nil || f.f.isPrelude() {
		return false
	}
	if !f.c.blocksAny && f.c.blocksAsked != nil {
		*f.c.blocksAsked = true
	}
	return f.c.blocksAny
}

// foldsUntyped reports a call dynEnumBlock takes: any of its names in a gem, `reduce(:+)` in the program's own code.
func (f *fctx) foldsUntyped(name string, block parser.Node) bool {
	return dynEnumNames[name] && (f.blocksOnAny() || f.symbolFold(name, block))
}

// symbolFold is `x.reduce(:+)` (injectSymbol) in the program's own code: the Symbol names the operator, so no block is untyped.
func (f *fctx) symbolFold(name string, block parser.Node) bool {
	ba, ok := block.(*parser.BlockArgumentNode)
	if !ok || name != "inject" && name != "reduce" {
		return false
	}
	_, sym := ba.Expression.(*parser.SymbolNode)
	return sym && !f.c.ownDef(name)
}

// ownDef reports a class of the program or a gem with a method called name, which an untyped receiver may be.
func (c *Compiler) ownDef(name string) bool {
	return slices.ContainsFunc(c.classList, func(k *Class) bool {
		m := k.Methods[name]
		return m != nil && m.File != nil && !m.File.isPrelude()
	})
}

// untypedRecvNote says which receiver is untyped: `grid.each_with_index` in `grid.each_with_index.sum do ...`.
func (f *fctx) untypedRecvNote(n parser.Node) string {
	c, ok := n.(*parser.CallNode)
	if !ok || c.Receiver == nil {
		return ""
	}
	if s := f.srcNote(c.Receiver, ": "); s != "" {
		return s + " is untyped; annotate where it comes from (`#: T`)"
	}
	return ""
}

// untypedParamBlockError names the root when the untyped receiver is a parameter typed from use (decision 447).
func (f *fctx) untypedParamBlockError(n parser.Node) {
	c, ok := n.(*parser.CallNode)
	if !ok || f.m == nil {
		return
	}
	r := c.Receiver
	for { // `grid.each_with_index.sum do`: the chain's root is the parameter
		rc, ok := r.(*parser.CallNode)
		if !ok || rc.Receiver == nil {
			break
		}
		r = rc.Receiver
	}
	lv, ok := r.(*parser.LocalVariableReadNode)
	if !ok {
		return
	}
	if i := slices.IndexFunc(f.m.Params, func(p Param) bool { return p.Name == lv.Name }); i >= 0 && f.m.Params[i].Pending != "" {
		f.errorf(n, "blocks on untyped receivers are not supported: parameter %s of %s is untyped, as no call gives it one type; annotate it (`# @rbs %s: T`)", lv.Name, f.m.Name, lv.Name)
	}
}

// untypedEnumName: an untyped Enumerator's with_object is each_with_object over what it yields (rubocop's
// `lines.each.with_index.with_object({}) do |(line, i), acc|`; decision 444); any other name is itself.
func (f *fctx) untypedEnumName(recv expr, name string, args []parser.Node) string {
	if f.lenient() && f.heldAsAny(recv.typ) && name == "with_object" && len(args) == 1 {
		return "each_with_object"
	}
	return name
}

// forwardedEnum is a forwarder's `target.map(*args, &block)` on an untyped target (Forwardable's def_delegators over an
// untyped ivar, rubocop's Config; decision 444). An iterator (each_key) goes to the dispatcher, whose wrappers take the
// block; a generic Enumerable method (map) has no such wrapper, so with no arguments it is dynEnumBlock's call, and
// with some the dispatcher's.
func (f *fctx) forwardedEnum(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	_, fwd := block.(*parser.BlockArgumentNode)
	if !fwd || !f.lenient() || !f.heldAsAny(recv.typ) || !dynEnumNames[name] || len(args) != 1 || !isSplat(args[0]) {
		return expr{}, false
	}
	v, ok := f.dynBlockValue(n, block)
	if !ok {
		return expr{}, false
	}
	dispatch := func() expr {
		return f.genDynCall(n, recv, name, append(slices.Clone(args), &exprNode{e: expr{x: v, typ: TAny{}}}))
	}
	iter := func(cls string) bool { e := f.c.classes[cls].lookup(name); return e != nil && e.M.Iterator }
	if iter("Hash") || iter("Array") {
		if f.c.dynBlockNames == nil {
			f.c.dynBlockNames = map[string]bool{}
		}
		f.c.dynBlockNames[name] = true // only here: a generic method's wrapper cannot bind its type parameters to a block
		// no block: the target's blockless call (rubocop's `derived_hash.each_key.with_object([])` through Config's
		// def_delegators), not a nil block the iterator would yield to
		res := f.newTmp()
		f.varDecl(res, "any", nil)
		f.ifElseInto(res, nil, &ast.BinaryExpr{X: leaf("blk"), Op: token.EQL, Y: leaf("nil")},
			func() ast.Expr { return xOf(f.genDynCall(n, recv, name, args)) }, func() ast.Expr { return xOf(dispatch()) })
		return expr{x: goExpr(res), typ: TAny{}}, true
	}
	rest := f.genExpr(args[0].(*parser.SplatNode).Expression, nil)
	if !isClass(rest.typ, "Array") {
		return expr{}, false
	}
	res := f.newTmp()
	f.varDecl(res, "any", nil)
	bare := &ast.BinaryExpr{X: &ast.BinaryExpr{X: goCall("len", "", selX(f.materialize(rest), "s")), Op: token.EQL, Y: intLit("0")}, Op: token.LAND, Y: &ast.BinaryExpr{X: leaf("blk"), Op: token.NEQ, Y: leaf("nil")}}
	f.ifElseInto(res, nil, bare, func() ast.Expr {
		return f.coerce(n, f.dynEnumBlock(n, withNode(f.coerce(n, recv, TAny{}), TAny{}), name, nil, block), TAny{})
	}, func() ast.Expr { // no block: the plain call, through the dispatcher
		return xOf(f.genDynCall(n, recv, name, args)) // ponytail: a block with arguments is dropped here, as before this rule
	})
	return expr{x: goExpr(res), typ: TAny{}}, true
}

// heldAsAny is untyped, a gem module's self, or a value held as Go any (a Sorbet T::Enumerable[X]).
func (f *fctx) heldAsAny(t Type) bool {
	_, tv := t.(TVar)
	return isAny(t) || tv || f.c.goType(t) == "any"
}

// autoSplat is the statement that splats a lone Array argument across a literal block of two or more parameters, as
// MRI does for a proc (decision 302); empty for fewer.
func autoSplat(params int, args string) []ast.Stmt {
	if params < 2 {
		return nil
	}
	return []ast.Stmt{assign(xs(id(args)), callOf(id("rbAutoSplat"), id(args)))}
}

// genDynBlockCall is a gem's call with a block on an untyped receiver (concurrent-ruby's `synchronize { }` on a mixin's
// self): the block goes last, as an rbBlockArg each wrapper of a block-taking method of that name adapts (decision 243).
func (f *fctx) genDynBlockCall(n parser.Node, recv expr, name string, args []parser.Node, b *parser.BlockNode) expr {
	names := f.blockParamList(b.Parameters)
	if slices.ContainsFunc(names, func(p blockParam) bool { return p.Rest }) { // a destructuring one binds as any closure's does (rubocop's `with_object({}) do |(line, i), acc|`; decision 444)
		f.errorf(n, "a block with a rest parameter on an untyped receiver is not supported")
	}
	if f.uncaughtBreak(b) {
		return f.dynBlockBreakCatch(b, func() expr { return f.genDynBlockCall(n, recv, name, args, b) })
	}
	if f.c.dynBlockNames == nil {
		f.c.dynBlockNames = map[string]bool{}
	}
	f.c.dynBlockNames[name] = true
	vals := argAts(len(names))
	clo := f.genClosure(n, b, &BlockSig{Params: anyTypes(len(names)), Ret: TAny{}}, map[string]Type{})
	arg := blockArgLit(closureCallLit("(xs_ ...any) any", clo, append(autoSplat(len(names), "xs_"), retX(callOf(&ast.ParenExpr{X: clo}, vals...)))...))
	return f.genDynCall(n, recv, name, append(slices.Clone(args), &exprNode{e: expr{x: arg, typ: TAny{}}}))
}

// uncaughtBreak reports a block that breaks out of its call with nothing set to catch it yet.
func (f *fctx) uncaughtBreak(b *parser.BlockNode) bool {
	return b.Body != nil && (blockBreaks(b.Body) || blockBreaksValue(b.Body)) && (f.breakCatch == nil || f.breakCatch.block != b)
}

// dynBlockBreakCatch is call, a dynamic call with a block that breaks: the call runs inside a function that recovers the
// block's rbBreak, and its value is the break's when one leaves it (decisions 241, 444).
func (f *fctx) dynBlockBreakCatch(b *parser.BlockNode, call func() expr) expr {
	saved, out := f.breakCatch, f.buf
	bc := &breakCatch{block: b, any: true, id: fmt.Sprintf("%s:%d", f.f.Name, b.Location.StartOffset)}
	tmp := f.newTmp()
	f.breakCatch, f.buf = bc, &stmtList{}
	restored := false
	defer func() {
		if !restored {
			f.breakCatch, f.buf = saved, out
		}
	}()
	f.indent++
	e := call()
	f.assignTo(goExpr(tmp), nodeOf(e))
	f.indent--
	body := f.buf.root()
	f.breakCatch, f.buf, restored = saved, out, true
	f.varDecl(tmp, "any", nil)
	f.exprStmt(callOf(funcLit("()")))
	f.emitStmtIn("\t", &ast.DeferStmt{Call: goCall("rbBreakRecoverTo", "", strLit(bc.id), &ast.UnaryExpr{Op: token.AND, X: goExpr(tmp)})})
	f.buf.add(body)
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: TAny{}}
}

// dynEnumNames are the Enumerable, Array and Hash methods that take a block and leave their receiver as it is: what
// dynEnumBlock answers on an untyped receiver from a Hash or Array copy of it.
var dynEnumNames = map[string]bool{
	"select": true, "filter": true, "reject": true, "map": true, "collect": true, "flat_map": true, "collect_concat": true,
	"filter_map": true, "find": true, "detect": true, "find_index": true, "find_all": true, "any?": true, "all?": true,
	"none?": true, "one?": true, "count": true, "sum": true, "min_by": true, "max_by": true, "sort_by": true, "group_by": true,
	"partition": true, "each_with_index": true, "each_with_object": true, "inject": true, "reduce": true, "to_h": true,
	"fetch": true, "uniq": true, "sort": true, "min": true, "max": true, "each_slice": true, "each_cons": true,
	"sum_by": true, "tally_by": true, "chunk_while": true, "slice_when": true, "zip": true, "each_key": true,
	"each_value": true, "each_pair": true, "transform_values": true, "transform_keys": true, "index_by": true, "to_set": true,
}

// dynEnumBlock is a gem's `x.select { }` on an untyped x (decision 224): a Hash takes Hash[untyped, untyped]'s method,
// anything else Array[untyped]'s over its elements (an Array's own, else what its each yields, rbEnumAny). Each branch
// compiles on its own; one that cannot (a Hash-only name on the Array side) raises NoMethodError if taken.
func (f *fctx) dynEnumBlock(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr { //nolint:cyclop,gocognit // one case per form of call
	if b, ok := block.(*parser.BlockNode); ok && !f.lenient() && f.uncaughtBreak(b) {
		return f.dynBlockBreakCatch(b, func() expr { return f.dynEnumBlock(n, recv, name, args, block) })
	}
	f.c.dynEach = true
	hashT := TClass{C: f.c.classes["Hash"], Args: []Type{TAny{}, TAny{}}}
	arrT := TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}
	tmp, r := f.newTmp(), f.newTmp()
	f.varDecl(tmp, "any", nil)
	hashOn := ast.Expr(callOf(selX(goExpr(r), "_ToAny")))
	fetched := name == "fetch" && len(args) == 1 && !isSplat(args[0])
	if fetched { // a Hash's fetch looks the key up in place; only a miss runs the block, on an empty Hash (decision 518)
		rv, kt, lk, v := f.newTmp(), f.newTmp(), f.newTmp(), f.newTmp()
		f.define(goExpr(rv), nodeOf(recv))
		f.define(goExpr(kt), f.coerce(args[0], f.genExpr(args[0], nil), TAny{}))
		args = []parser.Node{&exprNode{e: expr{x: goExpr(kt), typ: TAny{}}}}
		f.assignTo(goExpr(tmp), ast.NewIdent("rbFetchMiss"))
		f.openIf(define(xs(id(lk), id("ok")), &ast.TypeAssertExpr{X: callOf(id("rbUnbox"), id(rv)), Type: goExpr("interface{ _Lookup(k any) any }")}), leaf("ok"))
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(v)}, Tok: token.DEFINE, Rhs: []ast.Expr{methodCall(goExpr(lk), "_Lookup", goExpr(kt))}}, &ast.BinaryExpr{X: goExpr(v), Op: token.NEQ, Y: ast.NewIdent("rbNoKey")})
		f.assignTo(goExpr(tmp), goIdentOr(v))
		f.closeBlock()
		f.closeBlock()
		f.openIf(nil, &ast.BinaryExpr{X: goExpr(tmp), Op: token.EQL, Y: ast.NewIdent("rbFetchMiss")})
		recv = expr{x: goExpr(rv), typ: TAny{}}
		hashOn = callOf(ast.NewIdent("rbFetchMissView"), goExpr(r))
	}
	f.openTypeSwitch(r, goCall("rbUnbox", "", xOf(recv)))
	branch := func(head ast.Expr, on expr) {
		name := name
		if classOf(on.typ) == hashT.C && f.symbolFold(name, block) && len(args) == 0 { // `h.inject(:+)`: what two pairs make is no pair (pairFold)
			name = "__fold_pairs"
		}
		f.caseClause(head)
		defer func(saved bool) { f.anyArm = saved }(f.anyArm)
		f.anyArm = true
		f.redeclareBlockLocals(block) // each arm is the block's body again, in another Go scope
		if call, ok := n.(*parser.CallNode); ok {
			if e := classOf(on.typ).lookup(name); e != nil && e.M.Iterator && e.M.Block != nil {
				if _, isBlock := call.Block.(*parser.BlockNode); isBlock { // `each_key do ... end`, `each_cons(2) do |a, b| ... end` (rubocop's token pairs): a range loop, valued its receiver as MRI's
					err := f.probeErr(func() { f.genIterLoop(call, e, on) })
					f.arm(func() {
						if err != nil {
							f.exprStmt(noMethod(name, goExpr(r)))
						} else {
							f.genIterLoop(call, e, on)
							f.assignTo(goExpr(tmp), goIdentOr(r))
						}
					})
					return
				}
			}
		}
		err := f.probeErr(func() { f.genMethodCall(n, on, name, args, block) })
		if err != nil && f.c.env.ArmDebug && !f.probing() { // RUGAROO_ARM_DEBUG: why a receiver class of an untyped call raises NoMethodError
			fmt.Fprintf(os.Stderr, "rugaroo: arm %s of %s does not compile: %s\n", cmp.Or(goRender(head), "default"), name, err.Error())
		}
		raise := noMethod(name, goExpr(r))
		if err != nil && !f.lenient() && classOf(on.typ).lookup(name) != nil { // the program's own code: Ruby would run it
			if head == nil {
				panic(*err)
			}
			raise = goCall("panic", "", goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit("rugaroo: "+name+" on a "+classOf(on.typ).RubyName+" held untyped does not compile: "+err.Error())))))
		}
		f.arm(func() {
			if err != nil {
				f.assignTo(goExpr(tmp), f.coerce(n, expr{x: raise, typ: TVoid{}, noreturn: true}, TAny{})) // not a bare panic: were every arm one, what follows would be dead code to go vet
			} else if e := f.genMethodCall(n, on, name, args, block); isVoid(e.typ) || e.stmt {
				f.emitExprStmt(n, e)
			} else {
				f.assignTo(goExpr(tmp), f.coerce(n, e, TAny{}))
			}
		})
	}
	for _, o := range f.c.ownEachArms(name) {
		branch(o.head, expr{x: methodCall(goExpr(r), o.fn), typ: TClass{C: f.c.classes["Enumerator"], Args: []Type{TAny{}}}})
	}
	branch(ast.NewIdent("Hash_Any"), expr{x: hashOn, typ: hashT})
	if env := f.c.classes["ENVClass"]; env != nil && env.lookup("to_h") != nil { // ENV is Hash-like: its pairs, as a Hash (decision 229)
		branch(&ast.StarExpr{X: ast.NewIdent("ENVClass")}, expr{x: methodCall(methodCall(goExpr(r), "ToH"), "_ToAny"), typ: hashT})
	}
	seenOwner := map[*Class]bool{}
	var owners []*Class
	for _, m := range f.c.gemMethodsNamed(name) {
		// a gem class with its own method of the name (rubocop's Config#transform_values, a forwarder to its Hash) is
		// neither a Hash nor a list of elements: its method (decision 444)
		o := m.Owner
		if o == nil || seenOwner[o] || o.IsModule || o.metaOf != nil || len(o.TypeParams) > 0 || !o.isStruct() || o.hashBase || m.Block == nil {
			continue
		}
		seenOwner[o] = true
		owners = append(owners, o)
	}
	slices.SortStableFunc(owners, func(a, b *Class) int { return len(b.allAncestors()) - len(a.allAncestors()) }) // a subclass before the class it is one of
	for _, o := range owners {
		t := TClass{C: o}
		branch(f.c.goTypeX(t), expr{x: goExpr(r), typ: t})
	}
	elemsFn, elems := ast.Expr(ast.NewIdent("rbElemsAny")), goCall("rbElemsAny", "", goExpr(r))
	if !f.lenient() {
		elems = goCall("rbElemsFor", "", goExpr(r), strLit(name)) // the method the program called is the one nil lacks
		elemsFn = lineLit("(o any) *Array[any]", retX(goCall("rbElemsFor", "", id("o"), strLit(name))))
		if lazy := f.c.classes["Enumerator::Lazy"]; lazy != nil && lazy.lookup(name) != nil {
			branch(goExpr("Enumerator_Lazy_Any"), expr{x: methodCall(goExpr(r), "_ToAny"), typ: TClass{C: lazy, Args: []Type{TAny{}}}})
		}
	}
	if viewEnumNames[name] {
		branch(nil, expr{x: goCall("rbViewEnum", "", goExpr(r), elemsFn), typ: TClass{C: f.c.classes["Enumerator"], Args: []Type{TAny{}}}})
	} else {
		branch(nil, expr{x: elems, typ: arrT})
	}
	f.closeBlock()
	if fetched {
		f.closeBlock()
	}
	return expr{x: goExpr(tmp), typ: TAny{}}
}

// viewEnumNames: Enumerable answers these as Array does and never returns the receiver, so a view can stand in (decision 517).
var viewEnumNames = map[string]bool{
	"any?": true, "all?": true, "none?": true, "one?": true, "find": true, "detect": true, "select": true, "filter": true,
	"find_all": true, "reject": true, "partition": true, "map": true, "collect": true, "flat_map": true, "filter_map": true,
	"count": true, "min_by": true, "max_by": true, "sort_by": true, "group_by": true, "inject": true, "reduce": true,
	"each_with_object": true,
}

// universalType is the type of a call of name with argc arguments and no block that code generation answers itself
// whatever the receiver holds (universalCall, genDynRespondTo, isACheck): nil for any other call. The type graph asks
// it too, so a call on an untyped value has one type (decisions 516, 579).
func (c *Compiler) universalType(name string, argc int) Type {
	cls := func(n string) Type { return TClass{C: c.classes[n]} }
	switch name {
	case "to_s", "inspect":
		if argc == 0 {
			return cls("String")
		}
	case "nil?", "!":
		if argc == 0 {
			return cls("Boolean")
		}
	case "==", "!=", "equal?", "is_a?", "kind_of?":
		if argc == 1 {
			return cls("Boolean")
		}
	case "respond_to?":
		if argc == 1 || argc == 2 {
			return cls("Boolean")
		}
	case "hash":
		if argc == 0 {
			return cls("Integer")
		}
	}
	return nil
}

// universalText is to_s or inspect of a value of unknown type.
func (f *fctx) universalText(n parser.Node, recv expr, name string, args []parser.Node) expr {
	if len(args) > 0 { // `x.to_s(16)`: an Integer's radix, or a class's own parameter
		return f.genDynCall(n, recv, name, args)
	}
	fn := map[string]string{"to_s": "rbToS", "inspect": "rbInspect"}[name]
	if f.c.keepsToS(f.f, n) {
		return expr{x: goCall(fn+"Kept", "", f.coerce(n, recv, TAny{})), typ: TAny{}}
	}
	return expr{x: goCall(fn, "", xOf(recv)), typ: f.c.universalType(name, 0)}
}

// universalCall handles Kernel-level methods on values of unknown type.
func (f *fctx) universalCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr { //nolint:cyclop // one case per form of call
	if block != nil {
		return f.universalBlockCall(n, recv, name, args, block)
	}
	one := func(exp Type) expr {
		if len(args) != 1 {
			f.errorf(n, "%s takes one argument", name)
		}
		return f.genExpr(args[0], exp)
	}
	if len(args) > 0 && f.c.universalType(name, 0) != nil && f.c.universalType(name, len(args)) == nil && isAny(recv.typ) { // `x.to_s(2)` is the class's own, not Kernel's
		return f.genDynCall(n, recv, name, args)
	}
	switch name {
	case "to_s", "inspect":
		return f.universalText(n, recv, name, args)
	case "to_json":
		if f.c.classes["JSON"] == nil { // no json loaded: only a class's own to_json answers, MRI's NoMethodError for the rest (decision 665)
			return f.genDynCall(n, recv, name, args)
		}
		return expr{x: goCall("rbToJson", "", append([]ast.Expr{xOf(recv)}, f.jsonArgs(args)...)...), typ: f.cls("String")}
	case "nil?":
		return expr{x: goCall("Boolean", "", &ast.BinaryExpr{X: goCall("rbUnbox", "", goCall("any", "", xOf(recv))), Op: token.EQL, Y: leaf("nil")}), typ: f.c.universalType(name, 0)} // T may be X?, a *X box
	case "!":
		return expr{x: goCall("Boolean", "", &ast.UnaryExpr{Op: token.NOT, X: goCall("rbTruthy", "", xOf(recv))}), typ: f.c.universalType(name, 0)}
	case "==":
		a := one(recv.typ)
		code := ast.Expr(callOf(ast.NewIdent("rbEq"), recv.x, f.coerce(args[0], a, recv.typ)))
		if isAny(recv.typ) || isNil(recv.typ) || isAbstract(recv.typ) || isAny(a.typ) { // `x == v` with v untyped: Enumerable#include?
			code = callOf(f.c.eqUntyped(recv.typ), recv.x, f.coerce(args[0], a, TAny{}))
		}
		return expr{x: code, typ: f.c.universalType(name, 1)}
	case "equal?":
		a := one(nil)
		return expr{x: goCall("Boolean", "", goCall("rbIdentical", "", xOf(recv), f.coerce(args[0], a, TAny{}))), typ: f.c.universalType(name, 1)}
	case "<=>":
		if isAny(recv.typ) || isNil(recv.typ) || f.c.isNumericMod(classOf(recv.typ)) { // a Numeric's <=> is nil for an incomparable argument too
			break // DynOp_cmp: untyped, since MRI answers nil for incomparable values
		}
		a := one(recv.typ)
		return expr{x: goCall("rbCmp", "", xOf(recv), f.coerce(args[0], a, recv.typ)), typ: f.cls("Integer")}
	case "hash":
		return expr{x: goCall("rbHash", "", xOf(recv)), typ: f.c.universalType(name, 0)}
	case "eql?":
		if c := classOf(recv.typ); c != nil && c.universal && !c.IsModule { // Object has no eql? to dispatch to: the value's own, else identity
			a := one(nil)
			return expr{x: goCall("rbEql", "", xOf(recv), f.coerce(args[0], a, TAny{})), typ: f.cls("Boolean")}
		}
	}
	if isNil(recv.typ) && len(args) == 0 {
		if t, ok := map[string]Type{"to_a": TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}, "to_h": TClass{C: f.c.classes["Hash"], Args: []Type{TAny{}, TAny{}}}, "to_i": f.cls("Integer"), "to_f": f.cls("Float")}[name]; ok {
			f.discard(recv)
			return expr{x: goExpr(nilConversions[name]), typ: t}
		}
	}
	if recv.nilable {
		f.warn(n, "%s called on possibly-nil untyped (raises NoMethodError on nil)", name)
	}
	return f.genDynCall(n, recv, name, args)
}

// descendantResponds: a self call the class can't answer may still reach a subclass's method (or one it includes) at run time.
func descendantResponds(c *Class, name string) bool {
	for _, sub := range c.Subclasses {
		if sub.metaOf != nil && c.metaOf == nil {
			continue
		}
		if sub.lookup(name) != nil || descendantResponds(sub, name) {
			return true
		}
	}
	return false
}

// untypedIntrinsics are what universalCall answers inline, for any value.
var untypedIntrinsics = map[string]bool{"to_s": true, "inspect": true, "to_json": true, "nil?": true, "!": true, "==": true, "equal?": true, "<=>": true, "hash": true}

// nilConversions are NilClass's conversions, for nil held statically or untyped.
var nilConversions = map[string]string{"to_a": "(&Array[any]{})", "to_h": "NewHash[any, any]()", "to_i": "Integer(0)", "to_f": "Float(0)"}

// nilOps are NilClass's other methods, answered for an untyped nil by its dispatcher: arity bounds and the value.
var nilOps = map[string]struct {
	min, max int
	code     string
}{
	"to_r": {0, 0, "rbRat(0, 1)"}, "rationalize": {0, 1, "rbRat(0, 1)"}, "to_c": {0, 0, "&Complex{Integer(0), Integer(0)}"},
	"&": {1, 1, "Boolean(false)"}, "|": {1, 1, "Boolean(rbTruthy(args[0]))"}, "^": {1, 1, "Boolean(rbTruthy(args[0]))"}, "=~": {1, 1, "nil"}, "<=>": {1, 1, "rbNilCmp(args[0])"}, "!~": {1, 1, "Boolean(true)"},
}

func (f *fctx) dynClassOf(n parser.Node, recv expr) expr {
	f.c.classOf = true
	return expr{x: goCall("rbClassOf", "", f.coerce(n, recv, TAny{})), typ: f.cls("Class")}
}

// callMissing sends an unknown method to the receiver's method_missing,
// with the name as a Symbol; Ruby calls it even when it is private.
func (f *fctx) callMissing(n parser.Node, mm *entry, recv expr, name string, args []parser.Node, block parser.Node) expr {
	if block != nil && mm.M.Block == nil {
		f.errorf(n, "a block passed to %s (handled by method_missing) is not supported", name)
	}
	if f.c.sendFwd.missing == nil {
		f.c.sendFwd.missing = map[string]bool{}
	}
	f.c.sendFwd.missing[name] = true
	nodes := append([]parser.Node{&parser.SymbolNode{Unescaped: parser.RubyString{Value: name}}}, args...)
	if b, ok := block.(*parser.BlockNode); ok && anyRestBlock(mm.M.Block) {
		if fn, ok := f.rebindableBlock(n, b, false); ok {
			block = &parser.BlockArgumentNode{Expression: &exprNode{e: expr{x: fn, typ: TFunc{Params: []Type{TAny{}}, Rest: true, Ret: TAny{}}}}}
		}
	}
	f.implicitCall = true
	defer func() { f.implicitCall = false }()
	return f.callEntry(n, mm, recv, nodes, block) // a method_missing taking &block gets the call's (bindata's `struct :e_ident do ... end`)
}

// notImplemented are MRI's rb_f_notimplement methods here (a Go program cannot fork): respond_to? is false (decision 326).
var notImplemented = map[string]bool{"fork": true}

// rubyPrivate names methods Ruby makes private whoever defines them.
var rubyPrivate = map[string]bool{"initialize": true, "respond_to_missing?": true, "initialize_copy": true}

// literalIncludeAll is respond_to?'s second argument as a true or false node; not ok for one only the run knows.
func literalIncludeAll(args []parser.Node) (parser.Node, bool) {
	if len(args) > 1 {
		switch args[1].(type) {
		case *parser.TrueNode:
			return args[1], true
		case *parser.FalseNode, *parser.NilNode:
		default:
			return nil, false
		}
	}
	return &parser.FalseNode{}, true
}

// genRespondTo decides `recv.respond_to?(:name, include_all)` for a typed
// receiver, a literal name and a literal include_all: true for a public
// method (any method with include_all), else respond_to_missing?, else
// false. Returns false when the answer depends on the runtime class.
func (f *fctx) genRespondTo(n parser.Node, recv expr, args []parser.Node) (expr, bool) {
	name := literalName(args[0])
	includeAll, literal := literalIncludeAll(args)
	if !literal {
		return expr{}, false
	}
	_, priv := includeAll.(*parser.TrueNode)
	var cls *Class
	switch t := recv.typ.(type) {
	case TStrBuf:
		panic(strBufUnhandled("genRespondTo"))
	case TClass:
		cls = t.C
	case TVar:
		if t.Name == "Self" {
			cls = f.owner
		}
	case TAny, TFunc, TNil, TOpt, TTuple, TUnion, TVoid: // no class known here: answered at run time
	}
	if name == "" || cls == nil {
		return expr{}, false
	}
	if cls.descendantDefines("respond_to?", true) { // a subclass answers for itself
		return expr{}, false
	}
	if cls.RubyName == "String" && stringMutators[name] { // MRI's in-place methods, which rugaroo compiles as rebinding (decisions 172, 382): answered, so prism's polyfill (`String.include(Module.new { def append_as_bytes ... })` unless `"".respond_to?(:append_as_bytes)`) stays out
		f.discard(recv)
		return expr{x: goCall("Boolean", "", leaf("true")), typ: f.cls("Boolean")}, true
	}
	if e := cls.lookup(name); e != nil && e.M.File != nil && e.M.File.isPrelude() && notImplemented[name] {
		f.discard(recv) // MRI's rb_f_notimplement: defined, raises NotImplementedError, and respond_to? is false
		return expr{x: goCall("Boolean", "", leaf("false")), typ: f.cls("Boolean")}, true
	}
	if e := cls.lookup(name); e != nil && (priv || !e.M.Private && !e.M.Protected && !rubyPrivate[name] || kernelModuleFunction(e.M, recv.typ)) {
		f.discard(recv)
		return expr{x: goCall("Boolean", "", leaf("true")), typ: f.cls("Boolean")}, true
	}
	if f.c.respondsBeyond(cls, name, priv, f.lenient()) && !cls.IsModule && !cls.descendantLacks(f.c, name) {
		f.discard(recv)
		return expr{x: goCall("Boolean", "", leaf("true")), typ: f.cls("Boolean")}, true
	}
	// a module's value is some includer; a Class or Module value is any class, with its own singleton methods
	if cls.IsModule || cls.RubyName == "Class" || cls.RubyName == "Module" || cls.descendantDefines(name, priv) {
		return expr{}, false
	}
	if rm := cls.lookup("respond_to_missing?"); rm != nil {
		f.implicitCall = true
		defer func() { f.implicitCall = false }()
		// Ruby hands respond_to_missing? a Symbol even for respond_to?("x").
		sym := &parser.SymbolNode{Unescaped: parser.RubyString{Value: name}, Location: args[0].GetLocation()}
		return f.callEntry(n, rm, recv, []parser.Node{sym, includeAll}, nil), true
	}
	f.discard(recv)
	return expr{x: goCall("Boolean", "", leaf("false")), typ: f.cls("Boolean")}, true
}

// affixList is the Array a start_with?/end_with? call takes its candidates from: `path.end_with?(*EXTS)`, whose list may
// be empty, which is false in Ruby, or more of them than the prelude has a method for. Nil for any other call.
func affixList(name string, args []parser.Node) parser.Node {
	if name != "end_with?" && name != "start_with?" || len(args) == 0 {
		return nil
	}
	if len(args) == 1 && isSplat(args[0]) {
		return args[0].(*parser.SplatNode).Expression
	}
	if len(args) <= 4 && !slices.ContainsFunc(args, isSplat) {
		return nil
	}
	return &parser.ArrayNode{Location: args[0].GetLocation(), Elements: args}
}

// dynTwin is the prelude method a dynamic call's shape names instead of name.
func (f *fctx) dynTwin(name string, args []parser.Node) (string, []parser.Node) {
	if list := affixList(name, args); list != nil {
		return "__" + strings.TrimSuffix(name, "?") + "_any", []parser.Node{list}
	}
	if (name == "unpack" || name == "unpack1") && f.lenient() { // a gem's 64-bit fields wrap (decision 324)
		return "__" + name + "_wrap", args
	}
	return name, args
}

// gemShift is a gem's `x << 32` on an untyped x: rbShlGem (decisions 324, 664).
func (f *fctx) gemShift(recv expr, name string, args []parser.Node) (expr, bool) {
	if name != "<<" || len(args) != 1 || !f.lenient() {
		return expr{}, false
	}
	by, ok := args[0].(*parser.IntegerNode)
	if !ok || by.Value < 8 { // `list << 1`
		return expr{}, false
	}
	f.c.noteDyn(name)
	return expr{x: goCall("rbShlGem", "", f.coerce(by, recv, TAny{}), intLit(strconv.FormatInt(by.Value, 10)), id(rbDynFn(name))), typ: TAny{}}, true
}

// genDynCall sends a method to an untyped value: see docs/dynamic-dispatch.md.
// Like MRI, only a call with an explicit receiver (other than self) cannot
// reach a private method; send (implicitCall) can.
func (f *fctx) genDynCall(n parser.Node, recv expr, name string, args []parser.Node) expr {
	// a receiver not known yet in this round (docs/research/inference-2026-11.md): the call says nothing yet, so it is
	// no dynamic use, no warning, and its result is not known either
	unk := f.c.unknownNow() && isUnknown(recv.typ)
	if e, ok := f.gemDynShortcut(n, recv, name, args); ok && !unk {
		return e
	}
	if e, ok := f.gemShift(recv, name, args); ok && !unk {
		return e
	}
	name, args = f.dynTwin(name, args)
	if e, ok := f.dynHashProc(n, recv); ok && !unk {
		return e
	}
	if e, ok := f.dynContainerCall(n, recv, name, args); ok && !unk {
		return e
	}
	if !unk {
		f.c.noteDyn(name)
		if f.f != nil && !f.f.isPrelude() && !f.c.gemFile(f.f) {
			if f.c.dynByUser == nil {
				f.c.dynByUser = map[string]bool{}
			}
			f.c.dynByUser[name] = true
		}
		f.noteStrEdit(n, name)
	}
	if !unk && (f.m == nil || !f.m.quietDynamic) && !f.patQuiet && !f.c.isNumericMod(classOf(recv.typ)) { // a Numeric's class is chosen at run time by design (decision 142)
		f.noteDynSite(n, n, recv.typ, fmt.Sprintf("dynamic call: %s on %s", name, recv.typ))
		if call, ok := n.(*parser.CallNode); ok && f.c.env.UntypedWhy && isAny(recv.typ) {
			f.warn(n, "dynamic call: %s on %s [why: %s]", name, recv.typ, f.untypedWhy(call.Receiver, 0).text)
		} else {
			f.warn(n, "dynamic call: %s on %s", name, recv.typ)
		}
		f.warnDynEncoding(n, name, args)
	}
	how := f.dynHow(n, name)
	defer func(implicit bool) { f.implicitCall = implicit }(f.implicitCall)
	f.implicitCall = false       // the arguments' own calls are not the send's
	recvAny := func() ast.Expr { // after the arguments, as before the counter
		rc := leafOr(f.coerce(n, recv, TAny{}))
		if unk {
			return rc
		}
		return f.dynHit(n, fmt.Sprintf("%s on %s argc=%d%s", name, typeString(recv.typ), len(args), kwShape(args)), rc)
	}
	if !unk {
		if e, ok := f.fastIntOp(name, args, how, recvAny); ok {
			return e
		}
	}
	if spread, ok := f.anySpread(args); ok { // `x.m(a, *rest, *more, **kw)` untyped: one slice into the wrapper's ...any (decision 227)
		return withNode(spreadCall(leaf(rbDynFn(name)), leaf(how), recvAny(), spread), TAny{Unknown: unk})
	}
	argCodes := f.anyArgsX(args)
	if i := slices.IndexFunc(argCodes, spreadLeaf); i >= 0 {
		// an argument already spread (a forwarded *rest) with more after it: one slice, spread once at the end
		spread := ast.Expr(callOf(leaf("append"), &ast.CompositeLit{Type: &ast.ArrayType{Elt: leaf("any")}, Elts: argCodes[:i]}, argCodes[i]))
		if len(argCodes) > i+1 {
			spread = callOf(leaf("append"), append([]ast.Expr{spread}, argCodes[i+1:]...)...)
		}
		return withNode(spreadCall(leaf(rbDynFn(name)), leaf(how), recvAny(), spread), TAny{Unknown: unk})
	}
	return withNode(goCall(rbDynFn(name), "", append([]ast.Expr{leaf(how), recvAny()}, argCodes...)...), TAny{Unknown: unk})
}

// dynHow is the kind of dynamic call n is, for the dispatcher: which of private and protected methods answer it.
func (f *fctx) dynHow(n parser.Node, name string) string {
	call, _ := n.(*parser.CallNode)
	switch {
	case call != nil && call.IsVARIABLE_CALL():
		return "rbVCall"
	case f.implicitCall || call != nil && (call.Receiver == nil || isSelf(call.Receiver)):
		return "rbFCall"
	case call != nil && hookNames[name] && isClassObjHook(call.Receiver): // the runtime calls a hook, private or not (ruby-macho's `private def inherited`)
		return "rbFCall"
	case f.c.protectedFrom(name, f.owner):
		return "rbProtCall"
	}
	return "rbCall"
}

// jsonArgs is anyArgs for to_json, plus its `to_json(*a)` idiom: a lone
// splat of an Array passes the elements on.
func (f *fctx) jsonArgs(args []parser.Node) []ast.Expr {
	if len(args) != 1 {
		return f.anyArgsX(args)
	}
	sp, ok := args[0].(*parser.SplatNode)
	if !ok {
		return f.anyArgsX(args)
	}
	a := f.genExpr(sp.Expression, nil)
	ac, ok := a.typ.(TClass)
	if !ok || ac.C.Name != "Array" {
		f.errorf(sp, "splat of non-array %s", a.typ)
	}
	if !isAny(ac.Args[0]) {
		a.x = methodCall(xOf(a), "_ToAny")
	}
	return []ast.Expr{leaf("(" + a.src() + ").s...")}
}

// dynHashProc is an untyped `x.to_proc` in user code, where x may be a Hash (decision 646).
func (f *fctx) dynHashProc(n parser.Node, recv expr) (expr, bool) {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != "to_proc" || call.Arguments != nil || f.inDynContainer || f.lenient() || f.f == nil || f.f.isPrelude() || f.c.programDefines("to_proc") {
		return expr{}, false
	}
	f.inDynContainer = true
	defer func() { f.inDynContainer = false }()
	tmp, r := f.newTmp(), f.newTmp()
	f.varDecl(tmp, "any", nil)
	f.openTypeSwitch(r, goCall("rbUnbox", "", f.coerce(n, recv, TAny{})))
	f.caseClause(ast.NewIdent("Hash_Any"))
	f.arm(func() {
		f.assignTo(goExpr(tmp), f.coerce(n, f.hashProc(call, expr{x: goExpr(r), typ: TAny{}}, TFunc{Params: []Type{TAny{}}, Ret: TAny{}, Proc: true}), TAny{}))
	})
	f.caseClause(nil)
	f.arm(func() {
		f.assignTo(goExpr(tmp), nodeOf(f.genDynCall(n, expr{x: goExpr(r), typ: TAny{}}, "to_proc", nil)))
	})
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: TAny{}}, true
}

// hashProc is Hash#to_proc: a lambda typed ft that looks its argument up in h, a local or temporary.
func (f *fctx) hashProc(call *parser.CallNode, h expr, ft TFunc) expr {
	k, loc := "__to_proc_k", call.Location
	if call.MessageLoc != nil {
		loc = *call.MessageLoc
	}
	look := &parser.CallNode{Location: loc, Receiver: &exprNode{Node: call.Receiver, e: h}, Name: "[]", MessageLoc: &loc,
		Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{&parser.LocalVariableReadNode{Location: loc, Name: k}}}}
	return f.genExpr(&parser.LambdaNode{Location: loc, Locals: []string{k}, Body: &parser.StatementsNode{Location: loc, Body: []parser.Node{look}},
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc,
			Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: k}}}}}, ft)
}

// genHashProc is `h.to_proc` on a typed Hash or a subclass of it.
func (f *fctx) genHashProc(n *parser.CallNode) (expr, bool) {
	if n.Name != "to_proc" || n.Receiver == nil || n.Arguments != nil || n.Block != nil {
		return expr{}, false
	}
	t, ok := f.probeType(n.Receiver, nil).(TClass)
	if !ok || t.C.lookup("to_proc") != nil {
		return expr{}, false
	}
	args := t.Args
	if in, sub := containerInst(t); sub {
		t, args = in, in.Args
	}
	if t.C.RubyName != "Hash" || len(args) != 2 {
		return expr{}, false
	}
	h := f.newTmp()
	recv := f.genExpr(n.Receiver, nil)
	f.define(goExpr(h), xOf(recv))
	recv.x = goExpr(h)
	return f.hashProc(n, recv, TFunc{Params: []Type{args[0]}, Ret: optOf(args[1]), Proc: true}), true
}

// dynContainerCall is an untyped `x.keys`, `x.values`, `x.to_a`: a Hash or Array method decision 207 gives no Dyn
// wrapper, since its result grows the class's type (Array[K]). On the [untyped] instantiation it grows nothing, so the
// receiver is switched on (Hash_Any, Array_Any) and the method called there; anything else goes to the dispatcher
// (decision 232).
func (f *fctx) dynContainerCall(n parser.Node, recv expr, name string, args []parser.Node) (expr, bool) { //nolint:cyclop,gocognit // one case per form of call
	if f.inDynContainer {
		return expr{}, false
	}
	hash, arr := f.c.classes["Hash"], f.c.classes["Array"]
	user := !f.lenient() && f.f != nil && !f.f.isPrelude()
	grows := func(cls *Class) bool {
		e := cls.lookup(name)
		switch {
		case e == nil:
			return false
		case user && cls == arr && seqNames[name] == "rbViewRows": // the view's, for any number of Arrays
			return false
		case e.M.Block == nil:
			return !e.M.generic() && (growsTypeParams(cls, e) || user && takesElems(cls, name)) && (!user || name == "shift" || !changesSelf(e.M)) ||
				user && e.M.generic() && name != "to_h" && !changesSelf(e.M) && !e.M.hasKeywords()
		}
		return user && f.enumWithoutBlock(n, e.M)
	}
	// a Range, Enumerator or Set whose own wrapper would grow too (`minmax`'s pair, `chain`) takes its [untyped] view,
	// in user code: a gem's many sites would each carry the arms (ponytail: there it raises NoMethodError, as before)
	var views []*Class
	if user {
		views = slices.DeleteFunc([]*Class{f.c.classes["Range"], f.c.classes["Enumerator"], f.c.classes["Set"]}, func(cls *Class) bool { return !grows(cls) })
	}
	onHash, onArr := grows(hash), grows(arr)
	var own, held []*Class
	if user {
		own, held = f.dynEnumOwners(n, name), f.dynHeldOwners(name)
	}
	if user && name == "round" && len(args) > 0 && isKwHash(args[len(args)-1]) { // `half:` is a twin's keyword, which the wrappers do not take
		held = append(held, f.c.classes["Integer"], f.c.classes["Float"])
	}
	if !onHash && !onArr && len(views)+len(own)+len(held) == 0 || slices.ContainsFunc(args, func(a parser.Node) bool { _, sp := a.(*parser.SplatNode); return sp }) {
		return expr{}, false
	}
	f.inDynContainer = true // the [untyped] method may itself call name dynamically (an arithmetic mix): plain dispatch there
	defer func() { f.inDynContainer = false }()
	tmp, r := f.newTmp(), f.newTmp()
	anyArr := TClass{C: arr, Args: []Type{TAny{}}}
	type arm struct {
		head ast.Expr
		on   expr
	}
	var arms []arm
	branch := func(head ast.Expr, on expr) {
		if tc := classOf(on.typ); tc != arr && takesElems(tc, name) { // `chain`'s Arrays of elements: any object, beside the receiver's
			on = expr{x: f.coerce(n, f.genMethodCall(n, on, "to_a", nil, nil), anyArr), typ: anyArr}
		}
		err := f.probeErr(func() { f.genMethodCall(n, on, name, args, nil) })
		if err != nil && f.c.env.ArmDebug && !f.probing() {
			fmt.Fprintf(os.Stderr, "rugaroo: arm %s of %s does not compile: %s\n", goRender(head), name, err.Error())
		}
		if err == nil { // else the dispatcher answers, or says what is wrong
			arms = append(arms, arm{head, on})
		}
	}
	for _, o := range f.c.ownEachArms(name) {
		branch(o.head, expr{x: methodCall(goExpr(r), o.fn), typ: TClass{C: f.c.classes["Enumerator"], Args: []Type{TAny{}}}})
	}
	for _, cls := range held { // before the container each one is
		t := TClass{C: cls, Args: anyTypes(len(cls.TypeParams))}
		branch(f.c.goTypeX(t), expr{x: goExpr(r), typ: t})
	}
	shift := onHash && name == "shift" && len(args) == 0 // it changes the Hash: on _ToAny's copy the receiver kept its pair
	if onHash && name != "shift" {
		branch(ast.NewIdent("Hash_Any"), expr{x: methodCall(goExpr(r), "_ToAny"), typ: TClass{C: hash, Args: []Type{TAny{}, TAny{}}}})
	}
	if onArr {
		branch(ast.NewIdent("Array_Any"), expr{x: methodCall(goExpr(r), "_ToAny"), typ: anyArr})
	}
	for _, cls := range views {
		if e := cls.lookup(name); cls.Name == "Range" && e.Owner.IsModule || name == "each" && cls.Name == "Range" { // Enumerable's: over the typed Range's own steps, as an untyped one cannot step a user class
			view := methodCall(goExpr(r), "_SeqView")
			if name != "each" {
				view = goCall("rbSeqNamed", "", goExpr(r)) // an Enumerator made from it names the Range
			}
			branch(ast.NewIdent("rbRangeSeqViewer"), expr{x: view, typ: TClass{C: f.c.classes["Enumerator"], Args: []Type{TAny{}}}})
			continue
		}
		branch(ast.NewIdent(cls.Name+"_Any"), expr{x: methodCall(goExpr(r), "_ToAny"), typ: TClass{C: cls, Args: []Type{TAny{}}}})
	}
	for _, cls := range own {
		t := TClass{C: cls}
		branch(f.c.goTypeX(t), expr{x: goExpr(r), typ: t})
	}
	if len(arms) == 0 && !shift {
		return expr{}, false
	}
	f.varDecl(tmp, "any", nil)
	on, rest := f.coerce(n, recv, TAny{}), goExpr(r)
	if f.looseOn() && len(args) > 0 { // r is a String's text as it is now: an argument may change it (`s + (s << "x")`, decision 619)
		rest = goExpr(f.newTmp())
		f.define(rest, on)
		on = rest
	}
	f.openTypeSwitch(r, goCall("rbUnbox", "", on))
	if shift {
		f.caseClause(goExpr("interface{ _ShiftAny() any }"))
		f.indent++
		f.assignTo(goExpr(tmp), methodCall(goExpr(r), "_ShiftAny"))
		f.indent--
	}
	for _, a := range arms {
		f.caseClause(a.head)
		f.arm(func() { f.assignTo(goExpr(tmp), f.coerce(n, f.genMethodCall(n, a.on, name, args, nil), TAny{})) })
	}
	f.caseClause(nil)
	f.arm(func() { f.assignTo(goExpr(tmp), nodeOf(f.genDynCall(n, expr{x: rest, typ: TAny{}}, name, args))) })
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: TAny{}}, true
}

// copyChanged are the core block methods without a ! that change their receiver: on an [untyped] copy they would change that.
var copyChanged = setOf("delete_if", "keep_if")

// dynEnumOwners are the program's own classes that answer a blockless call of name with a method of Enumerable's that no
// wrapper can hold, as it has type parameters or its form without a block is another method: `zip`, `inject(:+)`. A
// subclass comes before the class it is one of.
func (f *fctx) dynEnumOwners(n parser.Node, name string) []*Class {
	enum := f.c.classes["Enumerable"]
	m := enum.Methods[name]
	if m == nil || m.Block == nil && (!m.generic() || changesSelf(m)) || m.Block != nil && !f.enumWithoutBlock(n, m) {
		return nil
	}
	var out []*Class
	for _, cls := range f.c.classList {
		if cls.IsModule || cls.universal || cls.metaOf != nil || !cls.isStruct() || len(cls.TypeParams) > 0 || cls.File == nil || cls.File.isPrelude() {
			continue
		}
		if e := cls.lookup(name); e == nil || e.Owner != enum {
			continue
		}
		if e, _ := f.c.dynEntry(cls, name); e == nil {
			out = append(out, cls)
		}
	}
	slices.SortStableFunc(out, func(a, b *Class) int { return len(b.allAncestors()) - len(a.allAncestors()) })
	return out
}

// dynHeldOwners are the program's subclasses of a core class whose name answers an object of the subclass, or is the
// subclass's own method, where the core class's view would answer with the core one: `St[1] | [2]` is a St.
func (f *fctx) dynHeldOwners(name string) []*Class {
	var out []*Class
	for _, cls := range f.c.classList {
		if !cls.hashBase || cls.metaOf != nil || cls.File == nil || cls.File.isPrelude() || cls.embedder().Super == nil {
			continue
		}
		e, base := cls.lookup(name), cls.embedder().Super
		if e == nil {
			continue
		}
		own := (base.RubyName == "Set" || base.RubyName == "Array" && seqNames[name] == "rbViewRows") && e.Owner != base && !e.Owner.IsModule
		clamp := name == "clamp" && e.Owner == f.c.classes["Comparable"] && !cls.copiesContainer()
		if own || clamp || base.RubyName == "Set" && mergesHeld(cls, e) {
			out = append(out, cls)
		}
	}
	slices.SortStableFunc(out, func(a, b *Class) int { return len(b.allAncestors()) - len(a.allAncestors()) })
	return out
}

// changesSelf reports whether m, a core method, changes its receiver: it asks whether that is frozen.
func changesSelf(m *Method) bool {
	if m.File == nil || !m.File.isPrelude() || m.Node == nil {
		return false
	}
	body := m.File.text(m.Node.GetLocation())
	return slices.ContainsFunc([]string{frozenGuardLine, "__frozen_guard", "rbCheckFrozen(", "__check_frozen"}, func(s string) bool { return strings.Contains(body, s) })
}

// enumWithoutBlock reports whether n calls m, a core method that must have a block, with none: its Enumerator (`x.each`,
// `x.map`) or a form without one (`inject(:+)`) is a method of its own that a dispatcher's wrapper cannot hold.
func (f *fctx) enumWithoutBlock(n parser.Node, m *Method) bool {
	call, ok := n.(*parser.CallNode)
	return ok && call.Block == nil && !m.Block.Optional && m.File != nil && m.File.isPrelude() && !strings.HasSuffix(m.Name, "!") && !copyChanged[m.Name]
}

// takesElems reports whether cls's name, an included module's, takes containers of cls's own element type.
func takesElems(cls *Class, name string) bool {
	e := cls.lookup(name)
	return e != nil && e.Owner.IsModule && slices.ContainsFunc(e.M.Params, func(p Param) bool { _, cont := p.Type.(TClass); return cont && mentionsVar(p.Type) })
}

// anySpread is args as one []any when any of them is a splat: each splat's elements (an Array's own, else rbSplatAny's
// MRI to_a), the rest in place, keywords last as a Hash (rbDyn_kw takes them back). ok is false without a splat.
func (f *fctx) anySpread(args []parser.Node) (ast.Expr, bool) {
	if !slices.ContainsFunc(args, func(a parser.Node) bool { _, ok := a.(*parser.SplatNode); return ok }) {
		return nil, false
	}
	var parts, plain []ast.Expr
	flush := func() {
		if len(plain) > 0 {
			parts = append(parts, &ast.CompositeLit{Type: &ast.ArrayType{Elt: id("any")}, Elts: plain})
			plain = nil
		}
	}
	for _, a := range args {
		if kh, ok := a.(*parser.KeywordHashNode); ok { // `**kwargs` of an empty Hash passes nothing, as in Ruby
			flush()
			parts = append(parts, callOf(id("rbKwArgs"), f.anyArgsX([]parser.Node{kh})[0]))
			continue
		}
		sp, ok := a.(*parser.SplatNode)
		if !ok {
			plain = append(plain, f.anyArgsX([]parser.Node{a})...)
			continue
		}
		flush()
		e := f.genExpr(sp.Expression, nil)
		if ac, ok := e.typ.(TClass); ok && ac.C.RubyName == "Array" && len(ac.Args) == 1 {
			if isAny(ac.Args[0]) || f.c.goType(ac.Args[0]) == "any" { // a union element is already Array[any] in Go
				parts = append(parts, selX(&ast.ParenExpr{X: xOf(e)}, "s"))
			} else {
				parts = append(parts, selX(goCall("Array__ToAny", f.c.goType(ac.Args[0]), xOf(e)), "s")) // the free func: the method is kept only for an interface
			}
			continue
		}
		parts = append(parts, callOf(id("rbSplatObj"), f.coerce(sp, e, TAny{})))
	}
	flush()
	if len(parts) == 1 {
		return parts[0], true
	}
	return callOf(id("rbArgsCat"), parts...), true
}

// spreadLeaf: Go has no node for a bare `xs...`, so a spread argument is always a text leaf.
func spreadLeaf(x ast.Expr) bool {
	l, ok := x.(*ast.Ident)
	return ok && strings.HasSuffix(l.Name, "...")
}

// anyArgsX generates call arguments for an `...any` parameter.
func (f *fctx) anyArgsX(args []parser.Node) []ast.Expr {
	codes := make([]ast.Expr, 0, len(args))
	for _, a := range args {
		if _, ok := a.(*parser.SplatNode); ok {
			f.errorf(a, "splat arguments in a dynamic call are not supported")
		}
		if kh, ok := a.(*parser.KeywordHashNode); ok { // keywords travel as a Hash; the wrapper's rbDyn_kw takes them back
			a = &parser.HashNode{Location: kh.Location, Elements: kh.Elements}
		}
		e := f.genExpr(a, nil)
		codes = append(codes, f.coerce(a, e, TAny{}))
	}
	return codes
}

// ownSendOrName is a gem's `x.send(a, b)` on an untyped x when some class defines its own send: that class's method for
// its objects (BasicSocket#send(mesg, flags), which net-ftp's BufferedSocket forwards OOB data through), Kernel#send's
// call by name for the rest, decided at run time as MRI's method lookup decides it (decision 416).
func (f *fctx) ownSendOrName(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if name != "send" || !isAny(recv.typ) || block != nil || !f.lenient() || f.noOwnSend || slices.ContainsFunc(args, isSplat) {
		return expr{}, false
	}
	var owners []string
	for _, cls := range f.c.classList {
		if m := cls.Methods["send"]; m != nil && !cls.universal && !cls.IsModule && cls.metaOf == nil && m.Owner == cls &&
			!slices.ContainsFunc(cls.ancestors()[1:], func(a *Class) bool { return !a.universal && a.Methods["send"] != nil }) { // a superclass's arm takes its subclasses
			owners = append(owners, f.c.goType(cls.instance()))
		}
	}
	if len(owners) == 0 {
		return expr{}, false
	}
	slices.Sort(owners)
	owners = slices.Compact(owners)
	r := f.newTmp()
	f.define(goExpr(r), callOf(id("any"), f.coerce(n, recv, TAny{}))) // its Go type may be a narrower interface, which the switch's cases need not implement
	pinned := make([]parser.Node, len(args))
	for i, a := range args {
		t := f.newTmp()
		f.define(goExpr(t), f.coerce(a, f.genExpr(a, nil), TAny{}))
		pinned[i] = &exprNode{Node: a, e: expr{x: goExpr(t), typ: TAny{}}}
	}
	ra := expr{x: goExpr(r), typ: TAny{}}
	res := f.newTmp()
	f.varDecl(res, "any", nil)
	f.openTypeSwitch("", goIdentOr(r))
	f.caseClause(goIdentOr(strings.Join(owners, ", ")))
	f.indent++
	own := f.genDynCall(n, ra, "send", pinned)
	f.assignTo(goExpr(res), f.coerce(n, own, TAny{}))
	f.indent--
	f.caseClause(nil)
	f.indent++
	f.noOwnSend = true
	byName := f.genSend(n, ra, name, pinned, nil)
	f.noOwnSend = false
	f.assignTo(goExpr(res), f.coerce(n, byName, TAny{}))
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(res), typ: TAny{}}, true
}

// unsplatName is `send(*name)` with a Symbol or String name (mspec's `@object.send(*@method)`): neither has to_a, so
// MRI's splat is [name].
func (f *fctx) unsplatName(args []parser.Node) []parser.Node {
	sp, ok := args[0].(*parser.SplatNode)
	if !ok || sp.Expression == nil {
		return args
	}
	if c := classOf(f.probeType(sp.Expression, nil)); c != nil && (c.RubyName == "Symbol" || c.RubyName == "String") {
		return append([]parser.Node{sp.Expression}, args[1:]...)
	}
	return args
}

// genSend compiles send/public_send/__send__. A literal name is an
// ordinary call (send may reach private methods); a computed one switches
// over every method name at run time.
func (f *fctx) genSend(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr {
	args = f.unsplatName(args)
	if lit := literalName(args[0]); lit != "" {
		f.implicitCall = name != "public_send" // `x.__send__(:public_send, :m)` calls m as public_send does
		e := f.genMethodCall(n, recv, lit, args[1:], block)
		f.implicitCall = false
		return e
	}
	if e, ok := f.ownSendOrName(n, recv, name, args, block); ok {
		return e
	}
	var blockArg ast.Expr
	if block != nil {
		blockArg = f.sendBlockArg(n, recv, args, block)
	}
	if blockArg == nil && name != "public_send" {
		if on := f.sendOnClasses(recv.typ); on != nil {
			if e, ok := f.sendSwitch(n, recv, on, args); ok {
				return e
			}
		}
	}
	fn := "rbSendByName"
	if on := f.sendOnClasses(recv.typ); on != nil { // decision 316: only what the receiver's classes and their subclasses answer
		fn = "rbSendOn_" + f.c.noteSendOn(on)
		if f.m == nil || !f.m.quietDynamic {
			f.noteDynSite(n, nil, recv.typ, fmt.Sprintf("dynamic call: %s with a computed name", name))
			f.warn(n, "dynamic call: %s with a computed name", name)
		}
	} else if names, ok := f.c.boundedSendNames(f.f, args[0]); ok && !isSplat(args[0]) { // decision 509: only the names the operand may hold
		f.c.debugSendSite(f.f, n, args[0], names, true)
		fn = "rbSendIn_" + f.c.noteSendIn(names)
		if f.m == nil || !f.m.quietDynamic {
			f.noteDynSite(n, nil, recv.typ, fmt.Sprintf("dynamic call: %s with a computed name", name))
			f.warn(n, "dynamic call: %s with a computed name on %s", name, recv.typ)
		}
	} else if f.forwardsMissing(args[0]) { // a method_missing's own name: one the program calls
		fn = "rbSendFwd"
		f.c.sendFwd.strict = f.c.sendFwd.strict || !f.lenient()
		if f.c.dynEvery { // the eager pass, whose rbSendFwd is rbSendByName: it needs every name, as an unbounded send does
			f.noteDynAll()
		}
		if f.m == nil || !f.m.quietDynamic {
			f.noteDynSite(n, n, recv.typ, fmt.Sprintf("dynamic call: %s with a computed name on %s", name, recv.typ))
			f.warn(n, "dynamic call: %s with a computed name on %s", name, recv.typ)
		}
	} else {
		if !isSplat(args[0]) {
			f.c.debugSendSite(f.f, n, args[0], nil, false)
		}
		f.noteDynAll()
		if f.m == nil || !f.m.quietDynamic {
			f.noteDynSite(n, n, recv.typ, fmt.Sprintf("dynamic call: %s with a computed name on %s", name, recv.typ))
			f.warn(n, "dynamic call: %s with a computed name on %s%s", name, recv.typ, f.everyNameWhy(n, recv))
		}
	}
	how := "rbFCall"
	if name == "public_send" {
		how = "rbProtCall" // wherever it stands
	}
	if _, ok := args[0].(*parser.SplatNode); ok && f.lenient() { // `send(*args, &block)`: the name is the first element
		spread, ok := f.anySpread(args)
		if !ok {
			f.errorf(n, "%s(*args) needs an Array of the name and arguments", name)
		}
		a := id("a_")
		tail := ast.Expr(&ast.SliceExpr{X: a, Low: intLit("1")})
		if blockArg != nil {
			tail = goCall("append", "", goExpr("a_[1:len(a_):len(a_)]"), blockArg) // a leaf: goRender drops a 3-index slice's max
		}
		noName := panicX(goCall("NewArgumentError", "", goCall("Ref", "", goCall("String", "", strLit("no method name given")))))
		call := spreadCall(id(fn), f.coerce(n, recv, TAny{}), goCall("rbConstName", "", &ast.IndexExpr{X: a, Index: intLit("0")}), id(how), tail)
		body := lineLit("() any", define([]ast.Expr{a}, spread), ifThen(nil, binX(goCall("len", "", a), token.EQL, intLit("0")), noName), retX(call))
		return expr{x: callOf(body), typ: TAny{}}
	}
	nameExpr := f.genExpr(args[0], nil)
	codes := []ast.Expr{f.coerce(n, recv, TAny{}), f.constName(args[0], nameExpr), id(how)}
	if spread, ok := f.anySpread(args[1:]); ok { // `send(m, state, *args)`
		if blockArg != nil {
			spread = callOf(id("append"), spread, blockArg)
		}
		return expr{x: spreadCall(goExpr(fn), append(codes, spread)...), typ: TAny{}}
	}
	for _, a := range args[1:] {
		e := f.genExpr(a, nil)
		codes = append(codes, f.coerce(a, e, TAny{}))
	}
	return expr{x: callOf(goExpr(fn), append(codes, blockArg)...), typ: TAny{}}
}

// sendBlockArg is the Go block value a computed send passes on. Gem code may send it to any block-taking method
// (decision 243); user code only to the names decision 509's walk bounds, each of which takes the block or takes none
// (decision 595).
func (f *fctx) sendBlockArg(n parser.Node, recv expr, args []parser.Node, block parser.Node) ast.Expr {
	code, ok := f.dynBlockValue(n, block)
	if !ok {
		f.errorf(n, "a block with a computed send is not supported")
	}
	if f.lenient() {
		f.c.dynBlockAll = true // any block-taking method a computed name reaches (decision 243)
		return code
	}
	names, bounded := f.c.boundedSendNames(f.f, args[0])
	if !bounded || isSplat(args[0]) {
		f.errorf(n, "a block with a computed send is not supported: the name is not known at compile time")
	}
	if bad, ok := f.c.sendBlockOK(names, f.sendOnClasses(recv.typ)); !ok {
		f.errorf(n, "a block with a computed send is not supported: the name may be %s, whose block cannot be passed dynamically", bad)
	}
	return code
}

// dynBlockValue is a dynamic call's block as an rbBlockArg (decision 243): a literal block's closure over untyped
// values, or a method's own `&block` passed on (nil when the caller gave none).
func (f *fctx) dynBlockValue(n parser.Node, block parser.Node) (ast.Expr, bool) {
	switch b := block.(type) {
	case *parser.BlockNode:
		names := f.blockParamList(b.Parameters)
		if names.special() {
			return nil, false
		}
		if fn, ok := f.rebindableBlock(n, b, false); ok {
			return blockArgLit(fn), true
		}
		clo := f.genClosure(n, b, &BlockSig{Params: anyTypes(len(names)), Ret: TAny{}}, map[string]Type{})
		var self []ast.Stmt
		if len(names) > 0 { // a block without parameters reads none of its values
			self = append(self, assign(xs(id("_"), id("xs_")), callOf(id("rbSelfOr"), id("nil"), id("xs_"))))
		}
		return blockArgLit(closureCallLit("(xs_ ...any) any", clo, append(append(self, autoSplat(len(names), "xs_")...), retX(callOf(&ast.ParenExpr{X: clo}, argAts(len(names))...)))...)), true
	case *parser.BlockArgumentNode:
		if b.Expression == nil {
			return nil, false
		}
		if sym, ok := b.Expression.(*parser.SymbolNode); ok { // `emit :tSYMBOL, &:to_sym` on a method only subclasses define (rubocop-ast's rex lexer)
			return blockArgLit(goExpr(f.symbolProcAny(sym.Unescaped.Value))), true
		}
		if bs := f.selflessBlock(b.Expression); bs != nil {
			return f.typedBlockArg(n, leaf("blk"), TFunc{Params: bs.Params, Ret: bs.Ret}), true
		}
		e := f.genExpr(b.Expression, nil)
		if isAny(e.typ) { // `public_send(key, *args, &block)` of a Proc or nil held untyped (Homebrew's cask artifact stanzas)
			return callOf(id("rbBlockArgAny"), xOf(e)), true
		}
		fn, opt := e.typ.(TFunc) // the method's own &block, or a Proc value (a tuple's `T.nilable(T.proc.void)`)
		if o, ok := e.typ.(TOpt); ok {
			fn, opt = o.Elem.(TFunc)
			if opt && fn.Rest && len(fn.Params) == 1 && isAny(fn.Params[0]) && isAny(fn.Ret) {
				return callOf(id("rbBlockArgOf"), xOf(e)), true
			}
			if opt && !fn.Rest {
				gt := f.c.goType(e.typ)
				deref := xOf(e) // a Proc value is boxed again
				for range len(gt) - len(strings.TrimLeft(gt, "*")) {
					deref = &ast.StarExpr{X: deref}
				}
				none := ifThen(nil, isNilX(xOf(e)), retX(&ast.CompositeLit{Type: id("rbBlockArg")}))
				return callOf(blockLit("() rbBlockArg", none, retX(f.typedBlockArg(n, deref, fn)))), true
			}
			return nil, false
		}
		if opt && fn.Rest && len(fn.Params) == 1 && isAny(fn.Params[0]) && isAny(fn.Ret) {
			if strings.HasPrefix(f.c.goType(e.typ), "*") { // a Proc value is boxed (elftools' `tag_at(i).tap(&block)`)
				return blockArgLit(&ast.StarExpr{X: xOf(e)}), true
			}
			return blockArgLit(xOf(e)), true
		}
		if opt && !fn.Rest {
			code := reparsed(e)
			if strings.HasPrefix(f.c.goType(e.typ), "*") { // a Proc value is boxed
				code = &ast.StarExpr{X: code}
			}
			return f.typedBlockArg(n, code, fn), true
		}
	}
	return nil, false
}

// rebindableBlock is a gem's DSL block in a class body (bindata's `struct :e_ident do ... end`), or nested in one, as
// a dynamic block: its self is whatever instance_eval later gives it, so its own calls are dynamic on that, else the
// class it was written in (decision 324).
func (f *fctx) rebindableBlock(n parser.Node, b *parser.BlockNode, typedSelf bool) (ast.Expr, bool) {
	if !f.lenient() && !typedSelf || !typedSelf && !f.selfClassObj && !isAny(f.selfType) || f.selfCode == "" {
		return nil, false
	}
	names := f.blockParamList(b.Parameters)
	if names.special() {
		return nil, false
	}
	vals := append([]ast.Expr{id("s_")}, argAts(len(names))...)
	clo := f.genClosure(n, b, &BlockSig{Params: anyTypes(len(names)), Ret: TAny{}, Self: TAny{}}, map[string]Type{})
	rest := "xs_"
	if len(names) == 0 {
		rest = "_"
	}
	self := define(xs(id("s_"), id(rest)), callOf(id("rbSelfOr"), f.coerce(n, expr{x: goExpr(f.selfCode), typ: f.selfType, classObj: f.selfClassObj}, TAny{}), id("xs_")))
	return closureCallLit("(xs_ ...any) any", clo, append(append([]ast.Stmt{self}, autoSplat(len(names), "xs_")...), retX(callOf(&ast.ParenExpr{X: clo}, vals...)))...), true
}

// closureCallLit is a func literal whose body calls clo: on lines of its own when clo's text spans lines, as the text it replaced did.
func closureCallLit(sig string, clo ast.Expr, body ...ast.Stmt) *ast.FuncLit {
	if strings.Contains(goRender(clo), "\n") {
		return blockLit(sig, body...)
	}
	return lineLit(sig, body...)
}

// argAts is rbArgAt(xs_, i) for each of n block parameters.
func argAts(n int) []ast.Expr {
	out := make([]ast.Expr, n)
	for i := range out {
		out[i] = callOf(id("rbArgAt"), id("xs_"), intLit(strconv.Itoa(i)))
	}
	return out
}

// blockArgLit is rbBlockArg{fn: fn}.
func blockArgLit(fn ast.Expr) ast.Expr {
	return &ast.CompositeLit{Type: id("rbBlockArg"), Elts: []ast.Expr{&ast.KeyValueExpr{Key: id("fn"), Value: fn}}}
}

// selflessBlock is the block of a gem's generic or signed method when n reads it (`def self.redis: [T] () { (Conn) -> T } -> T`):
// its Go type is the signature's, with no self for a caller to give, as reading it for its value would add after the callers took the signature's (decisions 651, 663).
func (f *fctx) selflessBlock(n parser.Node) *BlockSig {
	if !f.lenient() || !f.isBlockParam(n) || !f.m.generic() && (f.m.sig == nil || f.m.sig.Block == nil || f.m.Block.Untyped) || f.blockSig == nil || f.blockSig.Self != nil || f.blockSig.Rest || f.blockSig.Optional {
		return nil
	}
	return f.blockSig
}

// typedBlockArg is a method's own typed `&block` passed on to a dynamic call: its values asserted in, a bound block's
// self first (Homebrew's `def bottle(&block) = stable.bottle(&block)`, a `T.proc.bind`; decision 281).
func (f *fctx) typedBlockArg(n parser.Node, fnCode ast.Expr, fn TFunc) ast.Expr {
	ps := fn.Params
	if fn.Self != nil {
		ps = append([]Type{fn.Self}, ps...)
	}
	vals := make([]ast.Expr, len(ps))
	for i, p := range ps {
		vals[i] = f.coerce(n, expr{x: goCall("rbArgAt", "", ast.NewIdent("xs_"), intLit(strconv.Itoa(i))), typ: TAny{}}, p)
	}
	call := ast.Expr(callOf(&ast.ParenExpr{X: fnCode}, vals...))
	body := []ast.Stmt{exprS(call), retX(id("nil"))}
	if !isVoid(fn.Ret) {
		body = []ast.Stmt{retX(f.coerce(n, expr{x: call, typ: fn.Ret}, TAny{}))}
	}
	return &ast.CompositeLit{Type: id("rbBlockArg"), Elts: []ast.Expr{&ast.KeyValueExpr{Key: id("fn"), Value: lineLit("(xs_ ...any) any", body...)}, &ast.KeyValueExpr{Key: id("bound"), Value: id(strconv.FormatBool(fn.Self != nil))}}}
}

// noteDynAll: a computed name may be any method; from a gem file, or a prelude forwarder (SimpleDelegator's
// respond_to_missing?, which only passes a name on), only names gem and user code answer (decision 235).
func (f *fctx) noteDynAll() {
	f.c.dynAll = true
	if !f.lenient() && (!f.f.isPrelude() || !f.c.pruneGems) {
		f.c.dynAllStrict = true
	}
}

// genDynRespondTo answers respond_to? when the static type cannot: a class that overrides respond_to? is asked, any
// other answers from the tables.
func (f *fctx) genDynRespondTo(n parser.Node, recv expr, args []parser.Node) expr {
	overrides := slices.ContainsFunc(f.c.classList, func(k *Class) bool { m := k.Methods["respond_to?"]; return m != nil && !m.File.isPrelude() })
	if t, ok := recv.typ.(TClass); !overrides || ok && !t.C.universal && !t.C.IsModule && !t.C.descendantDefines("respond_to?", true) {
		return f.genRespondByTable(n, recv, args)
	}
	f.c.noteDyn("respond_to?")
	v, name := f.newTmp(), f.newTmp()
	f.varDecl(v, "any", f.coerce(n, recv, TAny{}))
	f.varDecl(name, "any", f.coerce(args[0], f.genExpr(args[0], nil), TAny{}))
	passed := []ast.Expr{goExpr(name)}
	table := slices.Clone(args)
	if literalName(args[0]) == "" {
		table[0] = &exprNode{Node: args[0], e: expr{x: goExpr(name), typ: TAny{}}}
	}
	if len(args) > 1 {
		all := f.newTmp()
		f.varDecl(all, "any", f.coerce(args[1], f.genExpr(args[1], nil), TAny{}))
		passed = append(passed, goExpr(all))
		table[1] = &exprNode{Node: args[1], e: expr{x: goExpr(all), typ: TAny{}}}
	}
	own := ifThen(define(xs(id("r"), id("ok")), &ast.TypeAssertExpr{X: goExpr(v), Type: dynIface("DynRespondToQ")}), id("ok"),
		retX(goCall("Boolean", "", goCall("rbTruthy", "", methodCall(id("r"), "DynRespondToQ", passed...)))))
	answer := f.genRespondByTable(n, expr{x: goExpr(v), typ: TAny{}}, table)
	return expr{x: callOf(blockLit("() Boolean", own, retX(xOf(answer)))), typ: f.cls("Boolean")}
}

// genRespondByTable is Object#respond_to? of a value whose class the run time knows.
func (f *fctx) genRespondByTable(n parser.Node, recv expr, args []parser.Node) expr {
	if lit := literalName(args[0]); f.c.objectAnswers(lit) && len(args) == 1 {
		if lack, hidden := f.c.objectExceptions(lit); len(lack)+len(hidden) == 0 {
			f.discard(recv)
			return expr{x: goCall("Boolean", "", leaf("true")), typ: f.cls("Boolean")}
		}
	}
	r := f.coerce(n, recv, TAny{})
	includeAll := func() ast.Expr {
		if len(args) < 2 {
			return id("false")
		}
		return callOf(id("rbTruthy"), f.coerce(args[1], f.genExpr(args[1], nil), TAny{}))
	}
	if lit := literalName(args[0]); lit != "" {
		f.c.noteRespond(lit)
		return expr{x: goCall("rbResponds"+goMethodName(lit), "", r, includeAll()), typ: f.cls("Boolean")}
	}
	fn := "rbResponds_byName"
	if on := f.sendOnClasses(recv.typ); on != nil {
		fn = "rbResponds_on_" + f.c.noteSendOn(on)
		if _, ok := f.c.boundedSendNames(f.f, args[0]); !ok && f.c.answersMissing(on) { // its unmatched name may reach a forwarding respond_to_missing?
			f.c.respondFwdOpen = true
		}
	} else if names, ok := f.c.boundedSendNames(f.f, args[0]); ok {
		f.c.debugSendSite(f.f, n, args[0], names, true)
		fn = "rbResponds_in_" + f.c.noteSendIn(names)
	} else if f.respondForward(args[0]) { // decision 509: the names other respond_to? calls ask, emitted with the tables
		f.c.respondFwd = true
	} else {
		f.c.debugSendSite(f.f, n, args[0], nil, false)
		f.noteDynAll()
	}
	nameExpr := f.genExpr(args[0], nil)
	return expr{x: callOf(goExpr(fn), r, f.constName(args[0], nameExpr), includeAll()), typ: f.cls("Boolean")}
}

// sendOnClasses are the classes a computed send or respond_to? on a receiver of type t can be scoped to (decision
// 316): the value is an instance of one of them or a subclass, so only their method names can answer. A class object
// (a metaclass) counts, with its subclasses' metaclasses; a module (or `Self` in a module body) is the module and
// everything that includes it. nil for an untyped, `T?` or universal receiver (or a union holding one), which keep
// the every-name switch.
func (f *fctx) sendOnClasses(t Type) []*Class {
	var cls *Class
	switch t := t.(type) {
	case TStrBuf:
		panic(strBufUnhandled("sendOnClasses"))
	case TClass:
		cls = t.C
	case TVar:
		if t.Name == "Self" {
			cls = f.owner
		}
	case TOpt:
		return nil // nil answers only Kernel's names, which a class's set would not promise
	case TUnion:
		var out []*Class
		for _, m := range t.Members {
			on := f.sendOnClasses(m)
			if on == nil {
				return nil
			}
			out = append(out, on...)
		}
		return out
	case TAny, TFunc, TNil, TTuple, TVoid:
	}
	if cls == nil || cls.universal {
		return nil
	}
	if cls.IsModule {
		return moduleIncluders(cls, nil)
	}
	return []*Class{cls}
}

// moduleIncluders is mod and every class or module that includes it, transitively.
func moduleIncluders(mod *Class, out []*Class) []*Class {
	if slices.Contains(out, mod) {
		return out
	}
	out = append(out, mod)
	for _, inc := range mod.includers {
		out = moduleIncluders(inc, out)
	}
	return out
}

// universalOnly is Object's (or Kernel's) name when no class of the program defines its own, so a call on any value
// reaches it; nil otherwise.
func (c *Compiler) universalOnly(name string) *entry {
	e := c.classes["Object"].lookup(name)
	if e == nil || !e.Owner.universal {
		return nil
	}
	for _, cls := range c.classList {
		if !cls.universal && cls.Methods[name] != nil {
			return nil
		}
	}
	return e
}

// dynSelfCall reports a self call in a gem method added to a core module, which dispatches dynamically (selfCalls).
func (f *fctx) dynSelfCall(name string) bool {
	if f.owner == nil || !f.owner.IsModule || f.m == nil || !f.c.gemFile(f.m.File) {
		return false
	}
	f.c.selfCalls(f.owner)
	return f.owner.gemSelfCalls[name]
}

// dynEachForward is a gem's `x.each(&block)` on an untyped x passing the method's own closure block on.
func (f *fctx) dynEachForward(n parser.Node, recv expr) expr {
	k := len(f.blockSig.Params)
	f.c.dynEach = true
	args := make([]ast.Expr, k)
	for i := range k {
		args[i] = f.coerce(n, expr{x: &ast.IndexExpr{X: ast.NewIdent("xs_"), Index: intLit(strconv.Itoa(i))}, typ: TAny{}}, f.blockSig.Params[i])
	}
	call := ast.Expr(callOf(leaf("blk"), args...))
	stmt := exprS(call)
	each, blkT := "rbEachAny", ""
	if isAny(f.blockSig.Ret) && f.lenient() { // the block's value reaches each (prime's `last_value = yield prime`), and each's value the caller
		f.c.dynEachV = true
		each, blkT = "rbEachAnyV", " any"
		stmt = retX(call)
	} else if !isVoid(f.blockSig.Ret) {
		stmt = assign(xs(id("_")), call)
	}
	if f.m == nil || f.m.Block == nil || !f.m.Block.Optional && !f.m.Block.Untyped {
		return expr{x: goCall(each, "", callOf(id("any"), xOf(recv)), intLit(strconv.Itoa(k)), lineLit("(xs_ ...any)"+blkT, stmt)), typ: TAny{}}
	}
	// called without a block (prime's `Prime.instance.each` over a generator a mock made untyped): x.each with none,
	// as MRI's `x.each(&nil)` is (decision 410)
	rt, out := f.newTmp(), f.newTmp()
	f.varDecl(rt, "any", f.coerce(n, recv, TAny{}))
	// a lazy Enumerator over x's each, pulled one value at a time as MRI's is: an eager one collects every value first,
	// which never ends for prime's infinite generator
	yieldEach := lineLit("(y func(any))", exprS(callOf(id("rbEachAny"), id(rt), intLit("1"), lineLit("(xs_ ...any)", exprS(callOf(id("y"), &ast.IndexExpr{X: id("xs_"), Index: intLit("0")}))))))
	without := ast.Expr(callOf(id("rbEnumOf"), callOf(id("rbSeq"), yieldEach), id(rt), strLit("each"), id("nil"), id("nil")))
	if k != 1 {
		without = f.coerce(n, f.genDynCall(n, expr{x: goExpr(rt), typ: TAny{}}, "each", nil), TAny{})
	} else if f.c.blocklessTwin["each"] { // a gem each's own `return self.dup unless block_given?` (prime's generators, decision 418)
		f.c.noteDyn("__each_enum")
		w := "Dyn" + goMethodName("__each_enum")
		test := define([]ast.Expr{id("t_"), id("ok")}, assertX(id(rt), "interface{ "+w+"(...any) any }"))
		without = callOf(lineLit("() any", ifThen(test, id("ok"), retX(methodCall(id("t_"), w))), retX(without)))
	}
	f.varDecl(out, "any", nil)
	f.openIf(nil, &ast.BinaryExpr{X: leaf("blk"), Op: token.EQL, Y: leaf("nil")})
	f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(out)}, Tok: token.ASSIGN, Rhs: []ast.Expr{without}})
	f.elseBlock()
	f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(out)}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall(each, "", goExpr(rt), intLit(strconv.Itoa(k)), &ast.FuncLit{Type: funcLit("(xs_ ...any)" + blkT).Type, Body: &ast.BlockStmt{List: []ast.Stmt{stmt}}})}})
	f.closeBlock()
	return expr{x: goExpr(out), typ: TAny{}}
}

// isClassObjHook is the synthesized receiver of a class hook call (hookCall): a class object.
func isClassObjHook(n parser.Node) bool {
	e, ok := n.(*exprNode)
	return ok && e.e.classObj
}

// everyNameWhy: under RUGAROO_UNTYPED_WHY, the root of an untyped receiver whose computed send keeps the every-name switch.
func (f *fctx) everyNameWhy(n parser.Node, recv expr) string {
	call, ok := n.(*parser.CallNode)
	if !ok || !f.c.env.UntypedWhy || !isAny(recv.typ) {
		return ""
	}
	return " [why: " + f.untypedWhy(call.Receiver, 0).text + "]"
}

// sendSwitch compiles a pattern-named send on known classes to a Go switch of direct typed calls, one per matching method that compiles (decision 354).
func (f *fctx) sendSwitch(n parser.Node, recv expr, on []*Class, args []parser.Node) (expr, bool) {
	rest := args[1:]
	if slices.ContainsFunc(rest, func(a parser.Node) bool {
		switch a.(type) {
		case *parser.SplatNode, *parser.KeywordHashNode, *parser.BlockArgumentNode, *parser.ForwardingArgumentsNode:
			return true
		}
		return false
	}) {
		return expr{}, false
	}
	pre, suf, ok := namePattern(args[0])
	if !ok {
		return expr{}, false
	}
	call := func(name string, as []parser.Node) expr {
		f.implicitCall = true // send reaches private methods
		defer func() { f.implicitCall = false }()
		return f.genMethodCall(n, recv, name, as, nil)
	}
	var names []string
	var res Type
	complete := true // every matching name is an arm: the default is only NoMethodError
	for _, name := range f.c.sendOnNames(on) {
		if len(name) < len(pre)+len(suf) || !strings.HasPrefix(name, pre) || !strings.HasSuffix(name, suf) {
			continue
		}
		if slices.ContainsFunc(on, func(k *Class) bool { return k.lookup(name) == nil }) { // a subclass's own method: the default's
			complete = false
			continue
		}
		var t Type
		var err *compileError
		f.probe(func() { err = f.try(func() { t = call(name, rest).typ }) })
		if err != nil {
			complete = false
			continue
		}
		names = append(names, name)
		if t != nil && !isVoid(t) {
			res = joinOrNil(res, t)
		}
	}
	if len(names) == 0 {
		return expr{}, false
	}
	if complete && f.c.definesMissing(on) {
		complete = false
	}
	if res == nil {
		res = TNil{}
	}
	if !isSimpleX(recv.x) {
		tmp := f.newTmp()
		f.define(goExpr(tmp), f.materialize(recv))
		recv.x = goExpr(tmp)
	}
	pinned := f.pinArgs(args, len(args))
	nameExpr := f.genExpr(pinned[0], nil)
	key := f.newTmp()
	f.define(goExpr(key), f.constName(args[0], nameExpr))
	tmp := f.newTmp()
	goT := f.c.goType(res)
	if strings.TrimLeft(goT, "*") == "" { // arms answering only nil
		goT = "any"
	}
	f.varDecl(tmp, goT, nil)
	f.openSwitch(nil, goIdentOr(key))
	f.switches++
	for _, name := range names {
		f.caseClause(strLit(name))
		f.arm(func() {
			e := call(name, pinned[1:])
			switch {
			case e.noreturn:
				f.emitExprStmt(n, e)
			case isVoid(e.typ) || noGo(e.x):
				f.emitExprStmt(n, e)
				f.assignTo(goExpr(tmp), nilCode(goT))
			default:
				f.assignTo(goExpr(tmp), f.coerce(n, e, res))
			}
		})
	}
	f.caseClause(nil)
	f.indent++
	if complete {
		f.exprStmt(goCall("panic", "", goCall("rbNoMethod", "", goExpr(key), f.coerce(n, recv, TAny{}), leaf("false"))))
	} else {
		if f.m == nil || !f.m.quietDynamic {
			f.noteDynSite(n, n, recv.typ, fmt.Sprintf("dynamic call: send with a computed name (the %s*%s names that are not direct calls)", pre, suf))
			f.warn(n, "dynamic call: send with a computed name (the %s*%s names that are not direct calls)", pre, suf)
		}
		codes := []ast.Expr{f.coerce(n, recv, TAny{}), id(key), id("rbFCall")}
		for i, a := range rest {
			codes = append(codes, f.coerce(a, f.genExpr(pinned[i+1], nil), TAny{}))
		}
		dyn := expr{x: goCall("rbSendOn_"+f.c.noteSendOn(on), "", codes...), typ: TAny{}}
		f.assignTo(goExpr(tmp), f.coerce(n, dyn, res))
	}
	f.indent--
	f.switches--
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: res}, true
}

// joinOrNil is joinUnion with nil as the empty start.
func joinOrNil(a, b Type) Type {
	if a == nil {
		return b
	}
	return joinUnion(a, b)
}

// definesMissing reports a class in on, or a subclass, whose method_missing is not the prelude's.
func (c *Compiler) definesMissing(on []*Class) bool {
	var walk func(k *Class) bool
	walk = func(k *Class) bool {
		if e := k.lookup("method_missing"); e != nil && e.M.File != nil && !e.M.File.isPrelude() {
			return true
		}
		return slices.ContainsFunc(k.Subclasses, walk)
	}
	return slices.ContainsFunc(on, walk)
}

// namePattern is the literal text around an interpolated method name; ok is false when there is none.
func namePattern(n parser.Node) (pre, suf string, ok bool) {
	var parts []parser.Node
	switch n := n.(type) {
	case *parser.InterpolatedStringNode:
		parts = n.Parts
	case *parser.InterpolatedSymbolNode:
		parts = n.Parts
	default:
		return "", "", false
	}
	if len(parts) < 2 { // Prism merges adjacent literal text, so only the ends can be literal
		return "", "", false
	}
	if s, isStr := parts[0].(*parser.StringNode); isStr {
		pre = s.Unescaped.Value
	}
	if s, isStr := parts[len(parts)-1].(*parser.StringNode); isStr {
		suf = s.Unescaped.Value
	}
	return pre, suf, pre+suf != ""
}

// redeclareBlockLocals forgets where this pass declared the locals of block and of the blocks inside it: a block
// compiled once per receiver class (dynEnumBlock's arms) declares them again in each arm's Go scope, and a read outside
// the Go block of the first assignment (`dot = a.loc.dot if a.loc?(:dot)`, then `next unless dot`) must find this arm's
// (decision 444).
func (f *fctx) redeclareBlockLocals(block parser.Node) {
	if block == nil {
		return
	}
	loc := block.GetLocation()
	for key, li := range f.locals {
		if key.scope >= loc.StartOffset && key.scope < loc.StartOffset+loc.Length {
			li.declPass = -1
		}
	}
}

// eqUntyped is the helper for `x == v` with v untyped: rbEqVar for an x of a type parameter, not boxed when v is its own Go type (decision 530).
func (c *Compiler) eqUntyped(t Type) ast.Expr {
	if !isAny(t) && !isNil(t) && !isAbstract(t) && c.preludeEq() {
		return ast.NewIdent("rbEqVar")
	}
	return &ast.IndexExpr{X: ast.NewIdent("rbEq"), Index: leaf("any")}
}

// preludeEq reports whether Symbol, Integer and String keep the prelude's ==, which is Go's == for two of one class.
func (c *Compiler) preludeEq() bool {
	for _, name := range []string{"Symbol", "Integer", "String"} {
		if k := c.classes[name]; k != nil {
			if e := k.lookup("=="); e == nil || e.M.File == nil || !e.M.File.isPrelude() {
				return false
			}
		}
	}
	return true
}

// constName is a send or respond_to? name as a Go string: a Symbol or String one directly, since rbConstName's untyped parameter boxed it per call (decision 532).
func (f *fctx) constName(n parser.Node, name expr) ast.Expr {
	if c, ok := name.typ.(TClass); ok && (c.C.RubyName == "Symbol" || c.C.RubyName == "String") {
		return callOf(id("string"), xOf(name))
	}
	return callOf(id("rbConstName"), f.coerce(n, name, TAny{}))
}
