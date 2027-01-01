package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"hash/fnv"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// lastMatchRewrite is what `Regexp.last_match` and `Regexp.last_match(i)` are compiled as: the caller's $~ (decision
// 171: it is the frame's), handed for an index to the helper that indexes it. nil for any other call. The type graph
// types the call through it too.
func lastMatchRewrite(n *parser.CallNode) parser.Node {
	n = unsentLastMatch(n)
	if !isRegexpConst(n.Receiver) || n.Name != "last_match" || n.Block != nil || len(callArgs(n)) > 1 {
		return nil
	}
	gv := &parser.GlobalVariableReadNode{Location: n.Location, Name: "$~"}
	if len(callArgs(n)) == 0 {
		return gv
	}
	return &parser.CallNode{Location: n.Location, Receiver: n.Receiver, Name: "__last_match_at",
		Arguments: &parser.ArgumentsNode{Location: n.Location, Arguments: []parser.Node{gv, callArgs(n)[0]}}}
}

// mixedLit is mixedLitRewrite's node, the same one each time.
func (c *Compiler) mixedLit(n *parser.CallNode) parser.Node {
	if n.Name != "[]" {
		return nil
	}
	if _, ok := n.Receiver.(*parser.ConstantReadNode); !ok {
		return nil
	}
	return c.rewrite(n, func() parser.Node { return c.mixedLitRewrite(n) })
}

// mixedLitRewrite is `Set[1.5, 2]` as Set.new([1.5, 2]) (and Set[nil]) and `Array[1, nil]` as [1, nil]: an Array literal types its
// elements together, so one that holds several kinds keeps each as written, where `*X` binds X from the first argument
// and converts or refuses the rest. nil when the arguments are literals of one kind, or for any other call. The type
// graph types the call through it too.
func (c *Compiler) mixedLitRewrite(n *parser.CallNode) parser.Node {
	k, ok := n.Receiver.(*parser.ConstantReadNode)
	if !ok || n.Name != "[]" || n.Block != nil || k.Name != "Set" && k.Name != "Array" {
		return nil
	}
	args := callArgs(n)
	_, isNil := firstArg(args).(*parser.NilNode)
	oneNil := isNil && len(args) == 1 && k.Name == "Set" // nil alone is no element type
	if !oneNil && (len(args) < 2 || litKind(args[0]) != "" && !slices.ContainsFunc(args, func(a parser.Node) bool { return litKind(a) != litKind(args[0]) })) {
		return nil
	}
	if _, kw := args[len(args)-1].(*parser.KeywordHashNode); kw {
		return nil
	}
	if e := c.classes[k.Name].meta.lookup("[]"); e == nil || e.M.File == nil || !e.M.File.isPrelude() || c.userNames(k.Name) {
		return nil
	}
	lit := &parser.ArrayNode{Location: n.Arguments.Location, Elements: args}
	if k.Name == "Array" {
		return lit
	}
	return &parser.CallNode{Location: n.Location, Receiver: n.Receiver, Name: "new", Arguments: &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: []parser.Node{lit}}}
}

// userNames reports a class or module of the program's own whose name ends in name, which the bare constant may mean.
func (c *Compiler) userNames(name string) bool {
	return c.accessorAny.get(c, name+" (a class)", func() bool {
		return slices.ContainsFunc(c.classList, func(k *Class) bool {
			return strings.HasSuffix(k.RubyName, "::"+name) && k.File != nil && !k.File.isPrelude()
		})
	})
}

// litKind names the class of a scalar literal, "" for any other expression.
func litKind(n parser.Node) string {
	switch n.(type) {
	case *parser.IntegerNode:
		return "Integer"
	case *parser.FloatNode:
		return "Float"
	case *parser.StringNode, *parser.InterpolatedStringNode:
		return "String"
	case *parser.SymbolNode, *parser.InterpolatedSymbolNode:
		return "Symbol"
	}
	return ""
}

// unsentLastMatch is `Regexp.send(:last_match, ...)` (or public_send, __send__) as the plain call it names, so it reads the frame's $~ too; n otherwise.
func unsentLastMatch(n *parser.CallNode) *parser.CallNode {
	args := callArgs(n)
	if !isRegexpConst(n.Receiver) || n.Name != "send" && n.Name != "public_send" && n.Name != "__send__" || len(args) == 0 {
		return n
	}
	if sym, ok := args[0].(*parser.SymbolNode); !ok || sym.Unescaped.Value != "last_match" {
		return n
	}
	c := *n
	c.Name, c.Arguments = "last_match", nil
	if len(args) > 1 {
		c.Arguments = &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: args[1:]}
	}
	return &c
}

// genCallRewrite is a call compiled as another expression: Regexp.last_match on the caller's $~ (decision 232), a
// frozen proc literal at its expected type (decision 226).
func (f *fctx) genCallRewrite(n *parser.CallNode, expected Type) (expr, bool) {
	if rw := lastMatchRewrite(n); rw != nil {
		return f.genExpr(rw, expected), true
	}
	if rw := f.c.mixedLit(n); rw != nil {
		return f.genExpr(rw, expected), true
	}
	if r, ok := n.Receiver.(*parser.CallNode); ok && r.Name == "singleton_class" && r.Arguments == nil && n.Block == nil &&
		(n.Name == "<" || n.Name == "<=" || n.Name == "include?") && len(callArgs(n)) == 1 {
		// `x.singleton_class < M`: M is among x's singleton ancestors, which is x.is_a?(M) for a module M (decision 241)
		if cls := f.classRef(callArgs(n)[0]); cls != nil && cls.IsModule {
			self := r.Receiver
			if self == nil {
				self = &parser.SelfNode{Location: r.Location}
			}
			isA := &parser.CallNode{Location: n.Location, Receiver: self, Name: "is_a?", Arguments: n.Arguments}
			if n.Name == "include?" {
				return f.genCall(isA, expected), true
			}
			return f.genExpr(&parser.OrNode{Location: n.Location, Left: isA, Right: &parser.NilNode{Location: n.Location}}, expected), true // nil when unrelated
		}
	}
	if e, ok := f.genericParameters(n); ok {
		return e, true
	}
	if e, ok := f.dynArity(n); ok {
		return e, true
	}
	if e, ok := f.genFoldOrLower(n, expected); ok {
		return e, true
	}
	if e, ok := f.symbolToProc(n, expected); ok {
		return e, true
	}
	if f.lenient() && f.undefsSingleton(n) {
		// `singleton_class.send(:undef_method, :inherited)` ahead of a define_singleton_method (bindata's register_subclasses):
		// the closed world has the one definition boot recorded, so removing the earlier one is a no-op (decision 301)
		return expr{x: nil, typ: TVoid{}, stmt: true, done: true}, true
	}
	if e, ok := f.runtimeExtend(n); ok {
		return e, true
	}
	if rw := f.indexedMap(n); rw != nil {
		return f.genCall(rw, expected), true
	}
	f.noteRuntimeRegexp(n)
	if e, ok := f.callSugar(n, expected); ok {
		return e, true
	}
	if procLiteral(n.Receiver) && (n.Name == "freeze" || n.Name == "itself") && n.Arguments == nil && n.Block == nil {
		if _, fn := expected.(TFunc); fn { // `T.let(-> {}.freeze, T.proc.void)`: the lambda at the expected type; freezing a Proc changes nothing it does but answer frozen?
			lit := f.genExpr(n.Receiver, expected)
			if n.Name == "itself" || f.lenient() {
				return lit, true
			}
			frozen := *n
			frozen.Receiver = &exprNode{Node: n.Receiver, e: lit}
			return f.genCall(&frozen, nil), true
		}
	}
	return expr{}, false
}

// runtimeExtend is `extend M` run by a class method (`safe_initialization!`): the closed world extends classes when
// they load (selfExtendCall), so at run time it is a no-op for a class that has M, and NotImplementedError for one that
// does not (decision 241).
func (f *fctx) runtimeExtend(n *parser.CallNode) (expr, bool) {
	if n.Name != "extend" || n.Receiver != nil || n.Block != nil || f.m == nil || f.owner == nil || f.owner.metaOf == nil || len(callArgs(n)) == 0 {
		return expr{}, false
	}
	self := expr{x: goExpr(f.selfCode), typ: f.selfType}
	var checks []ast.Expr
	for _, a := range callArgs(n) {
		if f.classRef(a) == nil {
			return expr{}, false
		}
		checks = append(checks, f.isACheck(n, self, a))
	}
	msg := fmt.Sprintf("rugaroo: extend at run time is not supported (%s:%d)", f.f.Name, f.f.line(n.Location.StartOffset))
	f.openIf(nil, &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: opChain(checks, token.LAND)}})
	f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("panic", "", goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit(msg)))))})
	f.closeBlock()
	return expr{x: goExpr(f.selfCode), typ: f.selfType}, true
}

// noteRuntimeRegexp: Regexp.new/compile/union of anything but string literals RE2 compiles builds a pattern only run
// time knows, so the program gets the regexp2 engine (decision 242).
func (f *fctx) noteRuntimeRegexp(n *parser.CallNode) {
	if !isRegexpConst(n.Receiver) || n.Name != "new" && n.Name != "compile" && n.Name != "union" || f.f.isPrelude() {
		return
	}
	for _, a := range callArgs(n) {
		s, ok := a.(*parser.StringNode)
		if !ok {
			f.assignTo(leaf("_"), ast.NewIdent("rxAltReady")) // this body may build what RE2 rejects: naming the engine keeps it
			return
		}
		p, err := rxPrepare(s.Unescaped.Value, false) // only decides whether the alternate engine is needed
		if err == nil && n.Name != "union" {
			_, err = regexp.Compile(p)
		}
		if err != nil {
			f.assignTo(leaf("_"), ast.NewIdent("rxAltReady"))
			return
		}
	}
}

// callSugar rewrites a call into the form rugaroo compiles (decision 241): `ENV.fetch(k, d)` is `ENV[k] || d` (an ENV
// value is a String, so this is fetch's answer whatever d is), and renamedCall's.
func (f *fctx) callSugar(n *parser.CallNode, expected Type) (expr, bool) {
	if e, ok := f.envFetchBlock(n, expected); ok {
		return e, true
	}
	if r, ok := n.Receiver.(*parser.ConstantReadNode); ok && r.Name == "ENV" && n.Name == "fetch" && len(callArgs(n)) == 2 && n.Block == nil {
		key, def := callArgs(n)[0], callArgs(n)[1]
		if !isLiteral(def) { // MRI evaluates the default (after the key) even when the key exists
			ke := f.genExpr(key, nil)
			if pinnableX(ke.x) && !ke.lit && !isVoid(ke.typ) {
				t := f.newTmp()
				f.define(goExpr(t), nodeOf(ke))
				ke.x, ke.view = ast.NewIdent(t), nil
			}
			de := f.genExpr(def, expected)
			if !de.lit && !isVoid(de.typ) && !noGo(de.x) && !isNilIdent(de.x) {
				t := f.newTmp()
				f.define(goExpr(t), nodeOf(de))
				de.x, de.view = ast.NewIdent(t), nil
			}
			key, def = &exprNode{Node: key, e: ke}, &exprNode{Node: def, e: de}
		}
		idx := &parser.CallNode{Location: n.Location, Receiver: n.Receiver, Name: "[]", Arguments: &parser.ArgumentsNode{Location: n.Location, Arguments: []parser.Node{key}}}
		return f.genExpr(&parser.OrNode{Location: n.Location, Left: idx, Right: def}, expected), true
	}
	if e, ok := f.fetchOtherDefault(n, expected); ok {
		return e, true
	}
	if c := f.numbersRecv(n); c != nil {
		return f.genCall(c, expected), true
	}
	if c := f.injectSymbol(n); c != nil {
		return f.genCall(c, expected), true
	}
	if c := f.pairFold(n); c != nil {
		return f.genCall(c, expected), true
	}
	if f.writesWithOpts(n) {
		c := *n
		name := "File"
		c.Receiver, c.Name = &parser.ConstantPathNode{Location: n.Receiver.GetLocation(), Name: &name}, "__write_opts"
		return f.genCall(&c, expected), true
	}
	if c := f.chrEncode(n); c != nil {
		return f.genCall(c, expected), true
	}
	if to := renamedCall(n); to != "" {
		c := *n
		c.Name = to
		return f.genCall(&c, expected), true
	}
	if f.kernelSpawn(n) { // decision 591: Process.spawn, not a Kernel method, which would add a dispatcher arm per class
		c := *n
		c.Receiver = &parser.ConstantReadNode{Location: n.Location, Name: "Process"}
		return f.genCall(&c, expected), true
	}
	return expr{}, false
}

// chrEncode is `n.chr(enc).encode(to)` as `n.chr(enc).encode(to, enc)`: the character's encoding is on the page, where a
// String carries none (decision 136). nil for any other call.
func (f *fctx) chrEncode(n *parser.CallNode) *parser.CallNode {
	r, ok := n.Receiver.(*parser.CallNode)
	if !ok || n.Name != "encode" || r.Name != "chr" || r.Receiver == nil || len(callArgs(r)) != 1 || len(callArgs(n)) == 0 || f.f.isPrelude() || f.c.programDefines("chr") {
		return nil
	}
	args := callArgs(n)
	if len(args) > 1 {
		if _, kw := args[1].(*parser.KeywordHashNode); !kw {
			return nil // it names its source
		}
	}
	switch args[0].(type) {
	case *parser.KeywordHashNode, *parser.SplatNode:
		return nil
	}
	enc := callArgs(r)[0]
	switch enc.(type) {
	case *parser.StringNode, *parser.ConstantPathNode, *parser.LocalVariableReadNode: // reading it twice is reading it once
	default:
		return nil
	}
	c := *n
	c.Arguments = &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: slices.Concat(args[:1], []parser.Node{enc}, args[1:])}
	return &c
}

// envFetchBlock is `ENV.fetch(k) { v }` as `ENV.key?(k) ? ENV.fetch(k) : ENV.__missing(k) { v }`: __missing only yields,
// so the block's value keeps its own type beside the variable's String.
func (f *fctx) envFetchBlock(n *parser.CallNode, expected Type) (expr, bool) {
	args := callArgs(n)
	if !isTopConst(n.Receiver, "ENV") || n.Name != "fetch" || n.Block == nil || len(args) == 0 || len(args) > 2 || isSplat(args[0]) {
		return expr{}, false
	}
	if len(args) == 2 && !isLiteral(args[1]) {
		f.errorf(n, "ENV.fetch with a default and a block: Ruby takes the block's value; drop the default")
	}
	key := args[0]
	if !isLiteral(key) { // once
		ke := f.genExpr(key, nil)
		if pinnableX(ke.x) && !ke.lit && !isVoid(ke.typ) {
			t := f.newTmp()
			f.define(goExpr(t), nodeOf(ke))
			ke.x, ke.view = ast.NewIdent(t), nil
		}
		key = &exprNode{Node: key, e: ke}
	}
	call := func(name string, blk parser.Node) parser.Node {
		return &parser.CallNode{Location: n.Location, Receiver: n.Receiver, Name: name, Arguments: &parser.ArgumentsNode{Location: n.Location, Arguments: []parser.Node{key}}, Block: blk}
	}
	arm := func(x parser.Node) *parser.StatementsNode {
		return &parser.StatementsNode{Location: n.Location, Body: []parser.Node{x}}
	}
	return f.genExpr(&parser.IfNode{Location: n.Location, Predicate: call("key?", nil), Statements: arm(call("fetch", nil)),
		Subsequent: &parser.ElseNode{Location: n.Location, Statements: arm(call("__missing", n.Block))}}, expected), true
}

// kernelSpawn is a receiverless spawn that self's class does not define itself.
func (f *fctx) kernelSpawn(n *parser.CallNode) bool {
	if n.Name != "spawn" || n.Receiver != nil {
		return false
	}
	return f.owner == nil || f.owner.lookup("spawn") == nil
}

// injectSymbol is Enumerable's `xs.inject(:+)` and `xs.inject(init, :*)` as `xs.inject(&:+)`: the literal Symbol names
// the method at compile time, so the fold is the block form's (#145). A Symbol only run time knows is a compile error.
func (f *fctx) injectSymbol(n *parser.CallNode) *parser.CallNode {
	args := callArgs(n)
	_, blockLit := n.Block.(*parser.BlockNode)
	if n.Name != "inject" && n.Name != "reduce" && (n.Name != "sum" || len(args) != 1) || n.Block != nil && (n.Name != "sum" || !blockLit) || len(args) == 0 || len(args) > 2 {
		return nil
	}
	recvT := f.selfType
	if n.Receiver != nil {
		var recv expr
		f.probe(func() { recv = f.genExpr(n.Receiver, nil) })
		recvT = recv.typ
	}
	if sym, ok := args[len(args)-1].(*parser.SymbolNode); ok && isAny(recvT) && (f.lenient() || !f.c.ownDef(n.Name)) && n.Name != "sum" {
		if len(args) == 2 && isLiteral(args[0]) { // `x.reduce(0, :+)` over Floats: the sum is no Integer
			args = []parser.Node{&exprNode{Node: args[0], e: withNode(f.coerceToAny(f.genExpr(args[0], nil)), TAny{})}, sym}
		}
		return foldBySymbol(n, args, sym) // a gem's `body.map(&:bytesize).reduce(0, :+)` on an untyped body (decision 603), and the program's own (decision 638)
	}
	e := f.resolve(recvT, n.Name)
	if e == nil || e.M.Owner == nil { // a program's own top-level `def sum(xs)` (or inject, reduce): its call, not Enumerable's
		return nil
	}
	if n.Name == "sum" && sumOwners[e.M.Owner.RubyName] { // Range's and Array's own sum add numbers only, as Enumerable's
		return f.sumPlus(n, args)
	}
	if e.M.Owner.RubyName != "Enumerable" {
		return nil
	}
	last := args[len(args)-1]
	sym, ok := last.(*parser.SymbolNode)
	if !ok {
		var a expr
		f.probe(func() { a = f.genExpr(last, nil) })
		if c, isSym := a.typ.(TClass); isSym && c.C.RubyName == "Symbol" {
			f.errorf(n, "%s(sym) needs a literal Symbol (`%s(:+)`) or a block", n.Name, n.Name)
		}
		return nil
	}
	return foldBySymbol(n, args, sym)
}

// foldBySymbol is `xs.inject(init, :+)` as `xs.inject(init, &:+)`.
func foldBySymbol(n *parser.CallNode, args []parser.Node, sym *parser.SymbolNode) *parser.CallNode {
	c := *n
	c.Block = &parser.BlockArgumentNode{Location: sym.Location, Expression: sym}
	c.Arguments = nil
	if len(args) == 2 {
		c.Arguments = &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: args[:1]}
	}
	return &c
}

// genDescent is a gem's `keys.inject(tree) { |node, key| node[key] }` (i18n's lookup), which starts from a Hash or Array
// it did not make and answers what that holds: the accumulator is untyped. A block that hands the accumulator itself
// back keeps its type.
func (f *fctx) genDescent(n *parser.CallNode, expected Type) (expr, bool) {
	args := callArgs(n)
	blk, ok := n.Block.(*parser.BlockNode)
	if !ok || n.Name != "inject" && n.Name != "reduce" || n.Receiver == nil || len(args) != 1 || !f.lenient() {
		return expr{}, false
	}
	switch args[0].(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.CallNode, *parser.SelfNode:
	default:
		return expr{}, false
	}
	tc, ok := f.probeType(args[0], nil).(TClass)
	if !ok || f.freshContainer(args[0]) || !tc.C.isSubclassOf(f.c.classes["Hash"]) && !tc.C.isSubclassOf(f.c.classes["Array"]) {
		return expr{}, false
	}
	names := blockParamNames(blk)
	if st, ok := blk.Body.(*parser.StatementsNode); !ok || len(names) == 0 || handsBack(st.Body, names[0]) {
		return expr{}, false
	}
	call := *n
	call.Arguments = &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: []parser.Node{&boxedNode{args[0]}}}
	return f.genCall(&call, expected), true
}

// indexedMap is `x.map.with_index(off) { |v, i| }` on an untyped x as `x.each.with_index(off).map { |v, i| }`, or nil:
// Array#map's own Enumerator has a type a wrapper cannot hold, while each's pairs reach the same block (decision 663).
// Only for a block that names both, as the pair would be a lone parameter's value.
func (f *fctx) indexedMap(n *parser.CallNode) *parser.CallNode {
	m, ok := n.Receiver.(*parser.CallNode)
	if !ok || n.Name != "with_index" && n.Name != "each_with_index" || m.Receiver == nil || m.Arguments != nil || m.Block != nil ||
		m.Name != "map" && m.Name != "collect" && m.Name != "flat_map" && m.Name != "collect_concat" {
		return nil
	}
	blk, ok := n.Block.(*parser.BlockNode)
	if !ok || len(blockParamNames(blk)) < 2 || !isAny(f.probeType(m.Receiver, nil)) {
		return nil
	}
	for _, cls := range f.c.classList {
		if e := cls.Methods[m.Name]; e != nil && e.File != nil && !e.File.isPrelude() {
			return nil // a class of the program's own answers what it likes
		}
	}
	each := *m
	each.Name = "each"
	pairs := *n
	pairs.Receiver, pairs.Block = &each, nil
	out := *m
	out.Receiver, out.Block = &pairs, n.Block
	return &out
}

// handsBack reports a block body that ends in its parameter name, which it never assigns.
func handsBack(body []parser.Node, name string) bool {
	last, ok := body[len(body)-1].(*parser.LocalVariableReadNode)
	if !ok || last.Name != name {
		return false
	}
	return !slices.ContainsFunc(body, func(s parser.Node) bool {
		written := false
		walkNode(s, func(x parser.Node) (bool, bool) {
			w, ok := x.(*parser.LocalVariableWriteNode)
			written = written || ok && w.Name == name
			return written, true
		})
		return written
	})
}

// isFold is `xs.inject { }` or `reduce` with no initial value.
func isFold(n *parser.CallNode) bool {
	return (n.Name == "inject" || n.Name == "reduce") && n.Receiver != nil && n.Block != nil && len(callArgs(n)) == 0
}

// foldedPair is the pair Enumerable's inject takes one by one from a receiver of type recv: a Hash's, an Array of pairs'.
func foldedPair(recv Type) (TTuple, bool) {
	rc, ok := recv.(TClass)
	if !ok {
		return TTuple{}, false
	}
	e := rc.C.lookup("__fold_same")
	if e == nil || len(rc.C.TypeParams) != len(rc.Args) {
		return TTuple{}, false
	}
	env := map[string]Type{}
	for i, tp := range rc.C.TypeParams {
		env[tp] = rc.Args[i]
	}
	el := subst(e.M.Block.Params[0], e.Env) // Enumerable's E in terms of the class's own parameters
	t, ok := subst(el, env).(TTuple)
	return t, ok
}

// pairFold is `{ a: 1, b: 2 }.reduce { |a, b| a + b }`, a fold of pairs whose block answers no pair of their types: the
// accumulator is untyped, the Array MRI has there.
func (f *fctx) pairFold(n *parser.CallNode) *parser.CallNode {
	if !isFold(n) {
		return nil
	}
	pair, ok := foldedPair(f.probeType(n.Receiver, nil))
	if !ok {
		return nil
	}
	same := *n
	same.Name = "__fold_same"
	var got expr
	err := f.attempt(func() { f.probe(func() { got = f.genExpr(&same, nil) }) })
	if err == nil && typeEq(got.typ, pair) {
		return nil
	}
	same.Name = "__fold_pairs"
	return &same
}

// sumOwners are the classes whose sum sumPlus may rewrite.
var sumOwners = map[string]bool{"Enumerable": true, "Range": true, "Array": true, "Set": true, "Hash": true}

// sumPlus is `xs.sum("")` and `xs.sum([])`: MRI adds with `+` past the numeric tower, so a String or Array init is
// `xs.inject(init, &:+)`, and with a block `xs.map { ... }.inject(init, &:+)` (#145).
func (f *fctx) sumPlus(n *parser.CallNode, args []parser.Node) *parser.CallNode {
	var a expr
	f.probe(func() { a = f.genExpr(args[0], nil) })
	if c, ok := a.typ.(TClass); !ok || c.C.RubyName != "String" && c.C.RubyName != "Array" {
		return nil
	}
	c := *n
	if n.Block != nil {
		c.Receiver = &parser.CallNode{Location: n.Location, Receiver: n.Receiver, Name: "map", Block: n.Block}
	}
	c.Name = "inject"
	c.Block = &parser.BlockArgumentNode{Location: n.Location, Expression: &parser.SymbolNode{Location: n.Location, Unescaped: parser.RubyString{Value: "+"}}}
	return &c
}

// writesWithOpts is `File.write(path, s, 3)` or `IO.binwrite(path, s, mode: "a")`: more than File.write's own two
// arguments, so the program's plain writes stay one Go call (decision 638).
func (f *fctx) writesWithOpts(n *parser.CallNode) bool {
	if n.Name != "write" && n.Name != "binwrite" || len(callArgs(n)) < 3 || slices.ContainsFunc(callArgs(n), isSplat) {
		return false
	}
	switch n.Receiver.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		cls := f.classRef(n.Receiver)
		return cls != nil && (cls.RubyName == "File" || cls.RubyName == "IO") && cls.lookup("open") != nil
	}
	return false
}

// renamedCall is the prelude name a call goes to (decision 241): Thread.fork is MRI's alias of Thread.start (defined as
// itself it would override Kernel#fork), and Kernel#exit! is __exit_bang, a name no dispatcher lists.
func renamedCall(n *parser.CallNode) string {
	if r, ok := n.Receiver.(*parser.ConstantReadNode); ok && r.Name == "Thread" && n.Name == "fork" {
		return "start"
	}
	if n.Name == "exit!" && n.Receiver == nil && n.Block == nil {
		return "__exit_bang"
	}
	return ""
}

// genCallForm is a call some form of genCall's handles before ordinary dispatch: a Sorbet cast, a boot-compiled
// define_method or eval (a no-op), to_enum, a Kernel intrinsic, a String bang, a block call, a bare name.
func (f *fctx) genCallForm(n *parser.CallNode, expected Type) (expr, bool) {
	if t, ok := f.f.sorbetCasts[n]; ok {
		return f.genSorbetCast(n, t), true
	}
	if units := f.evalUnitsAt(n); len(units) > 0 && f.m != nil {
		return f.genEvalSwitch(n, units), true
	}
	if rec := f.c.smSites[n]; rec != nil { // a run-time singleton method or extend: recorded on the object (decision 324)
		return f.genExpr(rec, expected), true
	}
	if n.Receiver != nil && f.c.dmSites[n] { // boot made their methods defs (decision 198)
		args := callArgs(n)
		if n.Name == "send" || n.Name == "__send__" || n.Name == "public_send" { // `singleton_class.send(:define_method, name)`
			args = args[1:]
		}
		return f.definedName(n, args, expected), true
	}
	if f.isEvalSite(n) || f.c.blockEvalSites[n] { // so are these (decision 204)
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}, true
	}
	for _, form := range []func() (expr, bool){
		func() (expr, bool) { return f.genToEnum(n) },
		func() (expr, bool) { return f.genEachEdit(n, expected) },
		func() (expr, bool) { return f.genScanMatches(n, expected) },
		func() (expr, bool) { return f.genRecvToEnum(n, expected) },
		func() (expr, bool) { return f.genUserToEnum(n, expected) },
		func() (expr, bool) { return f.genHashProc(n) },
		func() (expr, bool) { return f.genKernelCall(n, expected) },
		func() (expr, bool) { return f.genMatchSet(n) },
		func() (expr, bool) { return f.genStringBang(n) },
		func() (expr, bool) { return f.genDescent(n, expected) },
		func() (expr, bool) { return f.genBlockCall(n) },
		func() (expr, bool) { return f.genBareName(n, expected) },
		func() (expr, bool) { return f.genIndexSplat(n) },
		func() (expr, bool) { return f.genFwdSplit(n) },
		func() (expr, bool) { return f.genProcInfo(n) },
	} {
		if e, ok := form(); ok {
			return e, true
		}
	}
	return expr{}, false
}

// genIndexSplat is `a[*xs]` and `a[*xs] = v` (decision 363): `[]`'s arity picks its form, so it is a switch on
// xs's length over the one- and two-index forms, each the static call; a length no form compiles for raises ArgumentError.
func (f *fctx) genIndexSplat(n *parser.CallNode) (expr, bool) {
	args := callArgs(n)
	want := map[string]int{"[]": 1, "[]=": 2}[n.Name]
	if want == 0 || n.Receiver == nil || n.Block != nil || f.lenient() || len(args) != want || !isSplat(args[0]) {
		return expr{}, false
	}
	xs := f.genExpr(args[0].(*parser.SplatNode).Expression, nil) //nolint:forcetypeassert // isSplat
	at, ok := xs.typ.(TClass)
	if !ok || at.C.RubyName != "Array" || len(at.Args) != 1 {
		return expr{}, false
	}
	pin := func(e expr) *exprNode {
		tmp := f.newTmp()
		if bareLitX(e.x) { // `"I".downcase(*o)`: an untyped Go constant would stay a Go string
			f.varDecl(tmp, f.c.goType(e.typ), nodeOf(e))
		} else {
			f.define(goExpr(tmp), nodeOf(e))
		}
		return &exprNode{Node: n, e: expr{x: goExpr(tmp), typ: e.typ}}
	}
	xn, recv := pin(xs), pin(f.valueOf(f.genExpr(n.Receiver, nil)))
	tail := args[1:]
	if len(tail) == 1 && !pureNode(tail[0]) { // a literal's Go type follows the parameter: left to each arm
		tail = []parser.Node{pin(f.genExpr(tail[0], nil))}
	}
	arm := func(k int) parser.Node {
		idx := make([]parser.Node, 0, k+len(tail))
		for i := range k {
			idx = append(idx, &exprNode{Node: n, e: expr{x: goCall("rbSplatElem", "", xOf(xn.e), intLit(strconv.Itoa(i))), typ: at.Args[0]}})
		}
		return &parser.CallNode{Location: n.Location, Receiver: recv, Name: n.Name, Arguments: &parser.ArgumentsNode{Location: n.Location, Arguments: append(idx, tail...)}}
	}
	var types []Type
	var arities []int
	for k := 1; k <= 2; k++ {
		var e expr
		if f.attempt(func() { f.probe(func() { e = f.genExpr(arm(k), nil) }) }) == nil {
			types, arities = append(types, e.typ), append(arities, k)
		}
	}
	if len(types) == 0 {
		return expr{}, false
	}
	t := types[0]
	for _, u := range types[1:] {
		if j, ok := join(t, u); ok {
			t = j
		} else {
			t = TAny{}
		}
	}
	out := f.newTmp()
	f.varDecl(out, f.c.goType(t), nil)
	f.openSwitch(nil, goCall("len", "", selX(xOf(xn.e), "s")))
	for _, k := range arities {
		f.caseClause(intLit(strconv.Itoa(k)))
		f.indent++
		f.assignTo(goExpr(out), f.coerce(n, f.genExpr(arm(k), nil), t))
		f.indent--
	}
	f.caseClause(nil)
	given := ast.Expr(goCall("len", "", selX(xOf(xn.e), "s")))
	if len(tail) == 1 {
		given = binX(given, token.ADD, intLit("1"))
	}
	f.emitStmtIn("\t", panicX(argErrorX(methodCall(ast.NewIdent("fmt"), "Sprintf", strLit(fmt.Sprintf("wrong number of arguments (given %%d, expected %d..%d)", arities[0]+len(tail), arities[len(arities)-1]+len(tail))), given))))
	f.closeBlock()
	return expr{x: goExpr(out), typ: t}, true
}

// undefsSingleton is `singleton_class.undef_method(:x)`, `.remove_method(:x)` or `.send(:undef_method, :x)` on the current class's singleton.
func (f *fctx) undefsSingleton(n *parser.CallNode) bool {
	r, ok := n.Receiver.(*parser.CallNode)
	if !ok || r.Name != "singleton_class" || r.Arguments != nil || r.Receiver != nil && !isSelf(r.Receiver) || n.Block != nil {
		return false
	}
	switch n.Name {
	case "undef_method", "remove_method":
		return true
	case "send", "public_send", "__send__":
		if args := callArgs(n); len(args) > 0 {
			if sym, ok := args[0].(*parser.SymbolNode); ok {
				return sym.Unescaped.Value == "undef_method" || sym.Unescaped.Value == "remove_method"
			}
		}
	}
	return false
}

// untypedRest is a gem's untyped Proc or block signature, `^(*untyped) -> untyped` (decision 244).
func untypedRest(params []Type, rest bool) bool { return rest && len(params) == 1 && isAny(params[0]) }

// symbolProcAny is `&:name` as an untyped Proc: its first argument receives name, the rest are passed on, dispatched at
// run time, as MRI's Symbol#to_proc.
func (f *fctx) symbolProcAny(name string) string {
	f.c.noteDyn(name)
	return "func(xs_ ...any) any { if len(xs_) == 0 { panic(NewArgumentError(Ref(String(\"no receiver given\")))) }; " +
		"return " + rbDynFn(name) + "(rbCall, xs_[0], xs_[1:]...) }"
}

// symbolToProc compiles `:<=.to_proc` where a Proc is expected (`@order = block || :<=.to_proc`): the lambda `&:<=` would
// pass, typed by it.
func (f *fctx) symbolToProc(n *parser.CallNode, expected Type) (expr, bool) {
	sym, ok := n.Receiver.(*parser.SymbolNode)
	if !ok || n.Name != "to_proc" || n.Arguments != nil || n.Block != nil {
		return expr{}, false
	}
	name := sym.Unescaped.Value
	ft, ok := stripOpt(expected).(TFunc)
	switch {
	case ok && ft.Proc && untypedRest(ft.Params, ft.Rest): // a gem's untyped Proc (decision 244)
		return expr{x: f.symbolProc(name), typ: ft}, true
	case ok && ft.Proc:
		return f.genLambda(n, &parser.BlockArgumentNode{Location: n.Location, Expression: sym}, nil, ft), true
	}
	// nothing says what it is given (Roda's `@opt_json_serializer || :to_json.to_proc`, `up = :upcase.to_proc`)
	t := TFunc{Params: []Type{TAny{}}, Ret: TAny{}, Proc: true, Rest: true}
	if !f.lenient() {
		t.Src = lambdaSrc(f.f.posKey(n.Location.StartOffset))
		f.noteProcLit(n, t)
		f.c.procLits[t.Src] = procLit{lambda: true, params: []procParam{{kind: "req", required: true}, {kind: "rest"}}}
	}
	return expr{x: f.symbolProc(name), typ: t}, true
}

// symbolProc is the Proc of symbolProcAny: in user code one per name, as Ruby keeps (`:x.to_proc == :x.to_proc`), made at
// its first use, as an initializer naming the dispatcher could reach itself.
func (f *fctx) symbolProc(name string) ast.Expr {
	fn := goExpr(f.symbolProcAny(name))
	if f.lenient() {
		return goCall("Ref", "", fn)
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(name)) // a hash.Hash never fails
	v := fmt.Sprintf("rbSymProc_%016x", h.Sum64())
	f.c.addPkgVar("var " + v + " atomic.Pointer[func(...any) any]")
	return goCall("rbSymProc", "", goExpr("&"+v), fn)
}

// isRegexpConst is `Regexp` or `::Regexp` (Homebrew's `::Regexp.last_match(1)`).
func isRegexpConst(n parser.Node) bool { return isTopConst(n, "Regexp") }

// isLiteral reports a String, Symbol, Integer, Float, nil, true or false literal: evaluating it or not is unobservable, and it means the same in any scope.
func isLiteral(n parser.Node) bool {
	switch n.(type) {
	case *parser.StringNode, *parser.SymbolNode, *parser.IntegerNode, *parser.FloatNode, *parser.NilNode, *parser.TrueNode, *parser.FalseNode:
		return true
	}
	return false
}

// compactNil is `xs.compact` of an Array[C?] whose C holds nil itself: its elements are already C's Go type, where the
// prelude's `@self Array[U?]` form wants a box per element (decision 378).
func (f *fctx) compactNil(n *parser.CallNode) (expr, bool) {
	if n.Name != "compact" || n.Receiver == nil || n.Block != nil || n.Arguments != nil {
		return expr{}, false
	}
	t, ok := f.probeType(n.Receiver, nil).(TClass) // not an Array? receiver: that call is genSafeNav's or an error
	if ok && t.C.RubyName == "Enumerator::Lazy" && len(t.Args) == 1 && (valOpt(t.Args[0]) || leafOpt(t.Args[0])) {
		recv := f.genExpr(n.Receiver, nil)
		fn := "rbLazyCompactNil"
		if valOpt(t.Args[0]) {
			fn = "rbLazyCompactVal"
		}
		return expr{x: goCall(fn, "", recv.x), typ: TClass{C: t.C, Args: []Type{stripOpt(t.Args[0])}}}, true
	}
	if !ok || t.C.RubyName != "Array" || len(t.Args) != 1 || !leafOpt(t.Args[0]) && !valOpt(t.Args[0]) {
		return expr{}, false
	}
	recv := f.genExpr(n.Receiver, nil)
	elem := t.Args[0].(TOpt).Elem //nolint:forcetypeassert // leafOpt and valOpt hold only for a TOpt
	if valOpt(t.Args[0]) {
		return expr{x: goCall("rbCompactVal", "", xOf(recv)), typ: TClass{C: t.C, Args: []Type{elem}}}, true
	}
	return expr{x: goCall("rbCompactNil", "", xOf(recv)), typ: TClass{C: t.C, Args: []Type{elem}}}, true
}

// genStringLowering is decisions 377-378's compile-time forms: a literal format string, a String + chain, and compact on
// an Array whose optional elements hold nil themselves.
func (f *fctx) genStringLowering(n *parser.CallNode) (expr, bool) {
	if e, ok := f.genLiteralFormat(n); ok {
		return e, true
	}
	if e, ok := f.compactNil(n); ok {
		return e, true
	}
	return f.genStrChain(n)
}

// genFoldOrLower is a Struct writer's __frozen_flag? as a constant, else a String lowering.
func (f *fctx) genFoldOrLower(n *parser.CallNode, expected Type) (expr, bool) {
	if c := f.lastLinePrint(n); c != nil {
		return f.genCall(c, expected), true
	}
	if c := f.withIndexChain(n); c != nil {
		return f.genCall(c, expected), true
	}
	if c := slicePattern(n); c != nil {
		return f.genCall(c, expected), true
	}
	if e, ok := f.genFreezeData(n); ok {
		return e, true
	}
	if e, ok := f.genFrozenGuard(n); ok {
		return e, true
	}
	if e, ok := f.genLitFrozen(n); ok {
		return e, true
	}
	if f.frozenFlagConst(n) {
		return expr{x: goCall("Boolean", "", leaf("false")), typ: f.cls("Boolean")}, true
	}
	return f.genStringLowering(n)
}

// frozenFlagConst: a Go constant when nothing can freeze (rbObjFrozenFlag is nil), so Go's inliner skips the writer's raise (decision 400).
func (f *fctx) frozenFlagConst(n *parser.CallNode) bool {
	return n.Name == "__frozen_flag?" && n.Receiver == nil && n.Arguments == nil && n.Block == nil && f.m != nil &&
		!f.c.freezables().has(f.m.Owner) && slices.Contains(f.m.Owner.allAncestors(), f.c.classes["Struct"])
}

// genScanMatches is `str.to_enum(:scan, re).map { Regexp.last_match }`, Ruby's idiom for every match's MatchData
// (rubocop's directive comments): String#__scan_matches, with no Enumerator or $~ between (decision 444).
func (f *fctx) genScanMatches(n *parser.CallNode, expected Type) (expr, bool) {
	b, ok := n.Block.(*parser.BlockNode)
	if !ok || n.Name != "map" && n.Name != "collect" || len(callArgs(n)) != 0 || b.Parameters != nil {
		return expr{}, false
	}
	last, ok := soleStmt(b.Body).(*parser.CallNode)
	if !ok || last.Name != "last_match" || len(callArgs(last)) != 0 || !isTopConst(last.Receiver, "Regexp") {
		return expr{}, false
	}
	en, ok := n.Receiver.(*parser.CallNode)
	if !ok || en.Name != "to_enum" && en.Name != "enum_for" || en.Receiver == nil || en.Block != nil {
		return expr{}, false
	}
	args := callArgs(en)
	if sym, ok := firstArg(args).(*parser.SymbolNode); !ok || len(args) != 2 || sym.Unescaped.Value != "scan" {
		return expr{}, false
	}
	return f.genExpr(&parser.CallNode{Location: n.Location, Receiver: en.Receiver, Name: "__scan_matches", MessageLoc: n.MessageLoc,
		Arguments: &parser.ArgumentsNode{Location: en.Arguments.Location, Arguments: args[1:]}}, expected), true
}

// genEachEdit is a gem's `lines.each { |line| line.chomp!("\n") }` on a local or an instance variable holding Strings:
// MRI edits each element where it is, and a String is a value here, so the block would edit a copy and say nothing
// (parser's Buffer#source_lines kept every newline). The loop counts its elements, and each edit of the parameter
// writes its slot back (decisions 444, 661; amends 405, whose `<<` on such a parameter raised).
func (f *fctx) genEachEdit(n *parser.CallNode, expected Type) (expr, bool) {
	r, done := f.eachEdit(n)
	if r == nil {
		return expr{}, false
	}
	defer done()
	return f.genExpr(r, expected), true
}

// eachSlot is a loop genEachEdit counts: an edit of param in its block is one of recv's element at the Go variable idx.
type eachSlot struct {
	block *parser.BlockNode
	param string
	recv  parser.Node
	idx   string
	whole *parser.LocalVariableReadNode // the list recv is the tail of, past its first skip elements; nil for none
	skip  int
}

// eachEdit is n with its block counting the elements, for genEachEdit, or nil. done ends the loop: a later block's
// parameter of the same name is no element of it.
func (f *fctx) eachEdit(n *parser.CallNode) (r *parser.CallNode, done func()) {
	b, ok := n.Block.(*parser.BlockNode)
	if !ok || n.Name != "each" && n.Name != "each_with_index" || len(callArgs(n)) != 0 || !f.lenient() ||
		slices.ContainsFunc(f.eachSlots, func(s eachSlot) bool { return s.block == b }) {
		return nil, nil
	}
	st, ok := b.Body.(*parser.StatementsNode)
	ps, isParams := b.Parameters.(*parser.BlockParametersNode)
	if !ok || !isParams || ps.Parameters == nil || ps.Parameters.Rest != nil || len(ps.Parameters.Optionals) > 0 {
		return nil, nil
	}
	if want := map[string]int{"each": 1, "each_with_index": 2}[n.Name]; len(ps.Parameters.Requireds) != want {
		return nil, nil
	}
	p, ok := ps.Parameters.Requireds[0].(*parser.RequiredParameterNode)
	if !ok {
		return nil, nil
	}
	switch n.Receiver.(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode:
	default:
		return nil, nil
	}
	if !editsParamInPlace(b.Body, p.Name, n.Receiver) || !f.stringElements(n) {
		return nil, nil
	}
	idx := f.newTmp()
	f.varDecl(idx, "Integer", goExpr("Integer(-1)"))
	count := &exprNode{Node: n, e: expr{x: goCall("rbCountUp", "", goExpr("&"+idx)), typ: TVoid{}, stmt: true}}
	blk := *b
	blk.Body = &parser.StatementsNode{Location: st.Location, Body: append([]parser.Node{count}, st.Body...)}
	call := *n
	call.Block = &blk
	whole, skip := f.tailOf(n.Receiver, n)
	f.eachSlots = append(f.eachSlots, eachSlot{&blk, p.Name, n.Receiver, idx, whole, skip})
	return &call, func() { f.eachSlots = f.eachSlots[:len(f.eachSlots)-1] }
}

// inEachSlot reports name the parameter of a loop genEachEdit counts, and that loop: the innermost one.
func (f *fctx) inEachSlot(name string) (eachSlot, bool) {
	for _, s := range slices.Backward(f.eachSlots) {
		if s.param == name {
			return s, true
		}
	}
	return eachSlot{}, false
}

// writeEachSlot stores the edited local t back into the list, when t is the parameter of a loop genEachEdit counts.
func (f *fctx) writeEachSlot(t *parser.LocalVariableReadNode) {
	s, ok := f.inEachSlot(t.Name)
	if !ok {
		return
	}
	saved := f.noStrIndexSet
	f.noStrIndexSet = true // the list is no String
	defer func() { f.noStrIndexSet = saved }()
	f.writeSlot(t, s.recv, goExpr(s.idx))
	if s.whole == nil {
		return
	}
	rest, whole := f.genExpr(s.recv, nil), f.genExpr(s.whole, nil)
	other := ast.Expr(&ast.BinaryExpr{X: xOf(rest), Op: token.NEQ, Y: xOf(whole)})
	if isAny(rest.typ) || isAny(whole.typ) || !typeEq(rest.typ, whole.typ) {
		other = goCall("rbOtherList", "", f.coerce(s.recv, rest, TAny{}), f.coerce(s.whole, whole, TAny{}))
	}
	f.openIf(nil, other)
	f.writeSlot(t, s.whole, &ast.BinaryExpr{X: goExpr(s.idx), Op: token.ADD, Y: intLit(strconv.Itoa(s.skip))})
	f.closeBlock()
}

// writeSlot is `list[at] = t`.
func (f *fctx) writeSlot(t *parser.LocalVariableReadNode, list parser.Node, at ast.Expr) {
	i := &exprNode{Node: t, e: expr{x: at, typ: f.cls("Integer")}}
	src := &parser.CallNode{Location: t.Location, Receiver: list, Name: "[]", Arguments: &parser.ArgumentsNode{Location: t.Location, Arguments: []parser.Node{i}}}
	f.emitSlotWrite(src, &parser.CallNode{Location: t.Location, Receiver: list, Name: "[]=", Arguments: &parser.ArgumentsNode{Location: t.Location, Arguments: []parser.Node{i, t}}})
}

// tailOf is the local list and how many of its elements recv leaves out, when recv is its tail (`_first, *rest = lines`,
// parser's Dedenter): both lists hold the same Strings. nil when the list is used again before the loop n ends, for it
// may have moved its elements.
func (f *fctx) tailOf(recv parser.Node, n *parser.CallNode) (list *parser.LocalVariableReadNode, skip int) {
	r, ok := recv.(*parser.LocalVariableReadNode)
	if !ok || f.m == nil || f.m.Node == nil {
		return nil, 0
	}
	from := 0
	walkNode(f.m.Node, func(x parser.Node) (bool, bool) {
		if w, ok := x.(*parser.MultiWriteNode); ok && w.Location.StartOffset < n.Location.StartOffset {
			if sp, ok := w.Rest.(*parser.SplatNode); ok && len(w.Rights) == 0 && writtenLocal(sp.Expression) == r.Name {
				if v, ok := w.Value.(*parser.LocalVariableReadNode); ok {
					list, skip, from = v, len(w.Lefts), w.Location.StartOffset+w.Location.Length
				}
			}
		}
		return false, true
	})
	if list == nil {
		return nil, 0
	}
	end := n.Location.StartOffset + n.Location.Length
	if anyNode(f.m.Node, func(x parser.Node) bool {
		at := x.GetLocation().StartOffset
		if at < from || at >= end {
			return false
		}
		v, ok := x.(*parser.LocalVariableReadNode)
		return ok && v.Name == list.Name || writtenLocal(x) == list.Name
	}) {
		return nil, 0
	}
	return list, skip
}

// editsParamInPlace reports a block body that edits its parameter name in place (`line.chomp!`, `s << x`), where name
// is the element throughout and recv the list.
func editsParamInPlace(body parser.Node, name string, recv parser.Node) bool {
	edits, rebound := false, false
	list, _ := recv.(*parser.LocalVariableReadNode)
	iv, _ := recv.(*parser.InstanceVariableReadNode)
	walkNode(body, func(x parser.Node) (bool, bool) {
		if w := writtenLocal(x); w != "" && (w == name || list != nil && w == list.Name) {
			rebound = true
		}
		switch x := x.(type) {
		case *parser.RedoNode:
			rebound = true
		case *parser.RequiredParameterNode: // an inner block's own
			rebound = rebound || x.Name == name || list != nil && x.Name == list.Name
		case *parser.InstanceVariableWriteNode:
			rebound = rebound || iv != nil && x.Name == iv.Name
		case *parser.CallNode:
			if r, ok := x.Receiver.(*parser.LocalVariableReadNode); ok && r.Name == name && x.Name != "!" && x.Name != "!=" &&
				(strings.HasSuffix(x.Name, "!") || strAppendNames[x.Name] || x.Name == "replace" || x.Name == "clear" || x.Name == "[]=" || strInserts[x.Name]) {
				edits = true
			}
		}
		return false, true
	})
	return edits && !rebound
}

// stringElements reports n's receiver an Array whose elements are Strings, or untyped ones, as far as the compiler knows.
func (f *fctx) stringElements(n *parser.CallNode) bool {
	recv := n.Receiver
	rt := stripOpt(f.probeType(recv, nil))
	if t, ok := rt.(TClass); !f.heldAsAny(rt) && (!ok || t.C.RubyName != "Array" || len(t.Args) != 1 || !isClass(t.Args[0], "String") && !isAny(t.Args[0])) {
		return false
	}
	var pt Type
	f.probe(func() {
		_ = catchCompileError(func() {
			pt = f.genExpr(&parser.CallNode{Location: n.Location, Receiver: n.Receiver, Name: "first"}, nil).typ
		})
	})
	return pt != nil && (f.heldAsAny(stripOpt(pt)) || isClass(stripOpt(pt), "String"))
}

// withIndexChains are the blockless Enumerable methods whose `.with_index { |x, i| }` feeds the block's value back; String's gsub(pat) is one too.
var withIndexChains = map[string]bool{"sort_by": true, "min_by": true, "max_by": true, "group_by": true, "partition": true,
	"select": true, "filter": true, "reject": true, // these three only where the class has the twin: Hash's (#155)
	"find": true, "detect": true, "take_while": true, "drop_while": true}

// withIndexEdits are the ones that change their receiver, or whose Enumerator no method can be called on (decision 576).
var withIndexEdits = map[string]bool{"map!": true, "collect!": true, "select!": true, "filter!": true, "reject!": true, "keep_if": true,
	"delete_if": true, "transform_values": true, "transform_values!": true, "transform_keys": true, "transform_keys!": true}

// indexedChain is n when it reads `xs.sort_by.with_index(off) { }` or `.each_with_index { }`, as the one call of xs that says
// the same, `xs.__indexed_sort_by(off) { }`, and the blockless call inside it. Not `__sort_by_...`: a `sort` call's overload scan would match it.
func indexedChain(n *parser.CallNode) (call, inner *parser.CallNode) {
	inner, ok := n.Receiver.(*parser.CallNode)
	gsub := ok && inner.Name == "gsub" && len(callArgs(inner)) == 1 && !isSplat(callArgs(inner)[0])
	if !ok || n.Name != "with_index" && n.Name != "each_with_index" || !withIndexChains[inner.Name] && !withIndexEdits[inner.Name] && !gsub ||
		inner.Block != nil || inner.Arguments != nil && !gsub || inner.Receiver == nil {
		return nil, nil
	}
	if _, ok := n.Block.(*parser.BlockNode); !ok {
		return nil, nil
	}
	args := callArgs(n)
	if n.Name == "each_with_index" && len(args) > 0 || len(args) > 1 {
		return nil, nil
	}
	off := parser.Node(&parser.IntegerNode{Location: parser.Location{StartOffset: n.Location.StartOffset}, Value: 0}) // no source text: the literal is its Value
	if len(args) == 1 {
		off = args[0]
	}
	return &parser.CallNode{Location: n.Location, Receiver: inner.Receiver, Name: "__indexed_" + overloadBase(inner.Name), Block: n.Block,
		Arguments: &parser.ArgumentsNode{Location: n.Location, Arguments: append(slices.Clone(callArgs(inner)), off)}}, inner
}

// withIndexChain is n as its indexedChain, where the receiver's class has the method:
// the enumerator MRI builds is decided here, at compile time (#145).
func (f *fctx) withIndexChain(n *parser.CallNode) *parser.CallNode {
	call, inner := indexedChain(n)
	if call == nil {
		return nil
	}
	var recv expr
	f.probe(func() { recv = f.genExpr(inner.Receiver, nil) })
	if isAny(recv.typ) && f.lenient() && !withIndexEdits[inner.Name] && f.c.classes["Array"].lookup(inner.Name) != nil {
		// sidekiq's `procs.select.with_index { }` on an untyped list: the Array's own chain; another receiver raises TypeError
		list := TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}
		in, out := *inner, *n
		in.Receiver = &exprNode{Node: inner.Receiver, e: expr{x: f.coerce(inner.Receiver, f.genExpr(inner.Receiver, nil), list), typ: list}}
		out.Receiver = &in
		return &out
	}
	if f.resolve(recv.typ, call.Name) == nil {
		return nil
	}
	return call
}

const slicePatternVar = "slice_pattern_x_"

// slicePattern is `xs.slice_before(pat)` / `slice_after(pat)` as the block form `{ |x| pat === x }` (#145), for a pat
// that reads the same each time (a literal, a local, a constant): no `__slice_*` twin, whose name a `slice` call's
// overload scan would also match.
func slicePattern(n *parser.CallNode) *parser.CallNode {
	if n.Name != "slice_before" && n.Name != "slice_after" || n.Block != nil || len(callArgs(n)) != 1 {
		return nil
	}
	pat := callArgs(n)[0]
	switch pat.(type) {
	case *parser.RegularExpressionNode, *parser.StringNode, *parser.IntegerNode, *parser.SymbolNode, *parser.RangeNode,
		*parser.LocalVariableReadNode, *parser.ConstantReadNode, *parser.ConstantPathNode:
	default:
		return nil
	}
	blk := eqqBlock(n.Location, pat, slicePatternVar)
	c := *n
	c.Arguments, c.Block = nil, blk
	return &c
}

// fetchOtherDefault is a gem's `h.fetch(k, d)` whose default is of another class than the Hash's values (rubocop's
// `REVERSE_COMPARISON.fetch(operator.to_s, operator)`, a Symbol beside String values): MRI answers d as it is, where
// the typed fetch converted it to the value type and raised TypeError. The call is `h.key?(k) ? h.fetch(k) : d`, with h
// and k evaluated once. MRI evaluates d whether or not the key is there, so only a literal or a variable read qualifies.
func (f *fctx) fetchOtherDefault(n *parser.CallNode, expected Type) (expr, bool) {
	args := callArgs(n)
	if !f.lenient() || n.Name != "fetch" || n.Receiver == nil || len(args) != 2 || n.Block != nil {
		return expr{}, false
	}
	switch args[1].(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode: // reading it or not is unobservable
	default:
		if !isLiteral(args[1]) {
			return expr{}, false
		}
	}
	var rt, dt Type
	f.probe(func() { rt, dt = f.genExpr(n.Receiver, nil).typ, f.genExpr(args[1], nil).typ })
	ht, ok := rt.(TClass)
	if !ok || ht.C.RubyName != "Hash" || len(ht.Args) != 2 {
		return expr{}, false
	}
	if dt == nil || isNil(dt) || isOpt(dt) || isVoid(dt) || !isAny(dt) && fits(dt, ht.Args[1]) {
		return expr{}, false // a nil default is nilableFetch's; one that fits is the typed fetch's
	}
	if _, class := ht.Args[1].(TClass); !class {
		return expr{}, false
	}
	pin := func(node parser.Node) parser.Node {
		e := f.genExpr(node, nil)
		if pinnableX(e.x) && !e.lit && !isVoid(e.typ) {
			t := f.newTmp()
			f.define(goExpr(t), nodeOf(e))
			e.x, e.view = ast.NewIdent(t), nil
		}
		return &exprNode{Node: node, e: e}
	}
	recv, key := pin(n.Receiver), pin(args[0])
	loc := n.Location
	call := func(name string) parser.Node {
		return &parser.CallNode{Location: loc, Receiver: recv, Name: name, Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{key}}}
	}
	stmts := func(x parser.Node) *parser.StatementsNode {
		return &parser.StatementsNode{Location: loc, Body: []parser.Node{x}}
	}
	return f.genExpr(&parser.IfNode{Location: loc, Predicate: call("key?"), Statements: stmts(call("fetch")), Subsequent: &parser.ElseNode{Location: loc, Statements: stmts(args[1])}}, expected), true
}

// arrayOfToA is `Array(x)` as `Array(x.to_a)` for an x whose class is known here and answers to_a: MRI's Kernel#Array asks
// for it once x has no to_ary (decision 444). An untyped x is rbSplatObj's. Any other call is n.
func (f *fctx) arrayOfToA(n *parser.CallNode) *parser.CallNode {
	args := callArgs(n)
	if n.Name != "Array" || n.Block != nil || len(args) != 1 || n.Receiver != nil && !isTopConst(n.Receiver, "Kernel") || f.c.ownDef("Array") {
		return n
	}
	if _, kw := args[0].(*parser.KeywordHashNode); kw || isSplat(args[0]) {
		return n
	}
	t, ok := f.ownType(args[0]).(TClass)
	if !ok || t.C.RubyName == "Array" || t.C.RubyName == "Hash" || t.C.lookup("to_ary") != nil {
		return n
	}
	e := t.C.lookup("to_a")
	if e == nil || len(e.M.Params) > 0 {
		return n
	}
	if r := e.M.Ret; r != nil && (isAny(r) || isOpt(r) || isNil(r) || isVoid(r)) { // it may answer nil, which leaves x itself: rbSplatObj's
		return n
	}
	return f.c.rewrite(n, func() parser.Node {
		toA := &parser.CallNode{Location: n.Location, Receiver: args[0], Name: "to_a"}
		return &parser.CallNode{Location: n.Location, Receiver: n.Receiver, Name: n.Name, Arguments: &parser.ArgumentsNode{Location: n.Location, Arguments: []parser.Node{toA}}}
	}).(*parser.CallNode)
}
