package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// yielderClass is Enumerator::Yielder, whose element type Enumerator.new infers from what its block feeds (decision 140).
const yielderClass = "Enumerator::Yielder"

// inferYielder binds X of a block taking a Yielder[X] (`Enumerator.new { |y| y << 1 }`) from the annotation, else from what a probe of the block feeds y; false for any other block.
func (f *fctx) inferYielder(n parser.Node, m *Method, env map[string]Type, block parser.Node) bool {
	if m.Block == nil || len(m.Block.Params) != 1 {
		return false
	}
	yt, ok := m.Block.Params[0].(TClass)
	if !ok || yt.C.RubyName != yielderClass || len(yt.Args) != 1 {
		return false
	}
	v, ok := yt.Args[0].(TVar)
	if !ok {
		return false
	}
	if _, bound := env[v.Name]; bound {
		return true
	}
	if n == f.retHintNode && f.retHint != nil && unify(m.Ret, f.retHint, env) {
		if _, bound := env[v.Name]; bound {
			return true
		}
	}
	// pass 2's locals hold pass 1's bound Yielder[X] (`z = [y, 1][0]`, `(nil; y)`), which the probe no longer takes for
	// its Yielder[untyped]: it would see only the feeds through y itself, so pass 1's join stands (#198)
	if t, ok := f.yielderElems[n]; ok && f.pass == 2 {
		env[v.Name] = t
		return true
	}
	var fed []Type
	saved := f.yielderFed
	f.yielderFed = &fed
	probeSig := &BlockSig{Params: []Type{TClass{C: yt.C, Args: []Type{TAny{}}}}, Ret: TVoid{}}
	f.probe(func() { f.genClosure(n, block, probeSig, env) })
	f.yielderFed = saved
	if len(fed) == 0 {
		f.errorf(n, "cannot infer the element type of %s: the block feeds its yielder nothing (`y << value`); annotate the result (`#: Enumerator[Integer]`)", m.Name)
	}
	env[v.Name] = f.joinAll(n, fed)
	if f.pass < 2 && f.yielderElems != nil {
		f.yielderElems[n] = env[v.Name]
	}
	return true
}

// valuedYielder ends an Enumerator.new block with a nil when its last statement has no value to give (a user's void
// `each { |x| y << x }`): any statement may end it (decision 140), and the iteration then answers nil.
func (f *fctx) valuedYielder(n parser.Node, m *Method, env map[string]Type, block parser.Node) {
	b, ok := block.(*parser.BlockNode)
	if !ok || b.Body == nil || f.probeErr(func() { f.genClosure(n, block, m.Block, maps.Clone(env)) }) == nil {
		return
	}
	if body, ok := b.Body.(*parser.StatementsNode); ok {
		if _, done := body.Body[len(body.Body)-1].(*parser.NilNode); !done {
			body.Body = append(body.Body, &parser.NilNode{Location: b.Location})
		}
	}
}

// isProbedYielder is a receiver of the Yielder[untyped] inferYielder probes with.
func (f *fctx) isProbedYielder(t Type) bool {
	tc, ok := t.(TClass)
	return ok && f.yielderFed != nil && tc.C.RubyName == yielderClass && len(tc.Args) == 1 && isAny(tc.Args[0])
}

// noteYielderFeed records the type of what `y << v` (or y.yield v) feeds the probed yielder.
func (f *fctx) noteYielderFeed(recv expr, name string, args []parser.Node) {
	if !f.isProbedYielder(recv.typ) || len(args) != 1 || (name != "<<" && name != "yield") {
		return
	}
	if name == "yield" && f.c.yieldedValues[args[0]] { // `y.yield k, v`: a pair, whatever the values' types
		t := TTuple{Vals: true}
		for _, a := range args[0].(*parser.ArrayNode).Elements { //nolint:forcetypeassert // yielderArgs made it
			var v expr
			f.probe(func() { v = f.genExpr(a, nil) })
			t.Elems = append(t.Elems, v.typ)
		}
		*f.yielderFed = append(*f.yielderFed, t)
		return
	}
	var a expr
	f.probe(func() { a = f.genExpr(args[0], nil) })
	*f.yielderFed = append(*f.yielderFed, a.typ)
}

// yielderArgs packs the values of `y.yield a, b` into one Array, as MRI's Enumerator hands them on, and none into nil.
func (f *fctx) yielderArgs(n parser.Node, t TClass, name string, args []parser.Node) []parser.Node {
	if name != "yield" || len(args) == 1 || t.C.RubyName != yielderClass || slices.ContainsFunc(args, isSplat) {
		return args
	}
	if len(args) == 0 {
		return []parser.Node{&parser.NilNode{Location: n.GetLocation()}}
	}
	pack := f.c.rewrite(args[0], func() parser.Node { return &parser.ArrayNode{Location: n.GetLocation(), Elements: args} })
	if f.c.yieldedValues == nil {
		f.c.yieldedValues = map[parser.Node]bool{}
	}
	f.c.yieldedValues[pack] = true
	return []parser.Node{pack}
}

// yielderBlock is `&y` for a Yielder y: the block `{ |x_0| y << x_0 }`.
func yielderBlock(ba *parser.BlockArgumentNode) *parser.BlockNode {
	loc := ba.Location
	arg := &parser.LocalVariableReadNode{Location: loc, Name: "x_0"}
	call := &parser.CallNode{Location: loc, Receiver: ba.Expression, Name: "<<", Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{arg}}}
	return &parser.BlockNode{
		Location:   loc,
		Locals:     []string{"x_0"},
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: "x_0"}}}},
		Body:       &parser.StatementsNode{Location: loc, Body: []parser.Node{call}},
	}
}

// iterEnum is a blockless call of a prelude iterator with no `__<name>_enum` (`(1..3).each`): an Enumerator over its sequence (a user's each without a block is MRI's LocalJumpError).
func (f *fctx) iterEnum(n parser.Node, e *entry, recv expr, codes []ast.Expr, env map[string]Type) (expr, bool) {
	m := e.M
	if _, ok := f.c.iterEnumType(m, recv.typ, len(codes), false, env); !ok {
		return expr{}, false
	}
	f.bindTypeParams(n, m, env)
	et, _ := f.c.iterEnumType(m, recv.typ, len(codes), false, env)
	params := substAll(m.Block.Params, env)
	ps := []string{"r_ " + f.c.goType(recv.typ)}
	names := make([]ast.Expr, len(codes))
	inspected := []ast.Expr{}
	for i := range codes {
		name := "a" + strconv.Itoa(i) + "_"
		names[i] = id(name)
		ps = append(ps, name+" "+f.c.goType(subst(m.Params[i].Type, env)))
		if i > 0 {
			inspected = append(inspected, strLit(", "))
		}
		inspected = append(inspected, callOf(id("string"), callOf(id("rbInspect"), names[i])))
	}
	seq := f.callX(e, expr{x: ast.NewIdent("r_"), typ: recv.typ}, names, env)
	if len(params) == 2 {
		seq = callOf(ast.NewIdent("rbPairSeq"), seq)
	}
	meth := goExpr(strconv.Quote(m.Name))
	if len(codes) > 0 {
		meth = &ast.BinaryExpr{X: &ast.BinaryExpr{X: &ast.BinaryExpr{X: meth, Op: token.ADD, Y: strLit("(")}, Op: token.ADD, Y: opChain(inspected, token.ADD)}, Op: token.ADD, Y: strLit(")")}
	}
	size := ast.Expr(id("nil"))
	if countSized[m.Name] {
		size = goCall("rbCountSize", "", callOf(id("any"), id("r_")))
	}
	fn := lineLit("("+strings.Join(ps, ", ")+") "+f.c.goType(et), retX(goCall("rbEnumOf", "", seq, callOf(id("any"), id("r_")), meth, size, id("nil"))))
	return expr{x: callOf(fn, append([]ast.Expr{f.materialize(recv)}, codes...)...), typ: et}, true
}

// countSized are the core iterators whose Enumerator's size is their receiver's, where that has one (rbCountSize).
var countSized = map[string]bool{"each": true, "each_with_index": true, "reverse_each": true, "each_pair": true, "each_key": true, "each_value": true}

// iterEnumType is the Enumerator a blockless call of the prelude iterator m answers (iterEnum): of what its block
// takes, a pair for two. Code generation and the type graph both ask it (decision 579).
func (c *Compiler) iterEnumType(m *Method, recv Type, nargs int, block bool, env map[string]Type) (Type, bool) {
	rt, ok := recv.(TClass)
	if m.Block == nil || !m.Iterator || block || m.Block.Optional || !ok || rt.C.IsModule || m.File == nil || !m.File.isPrelude() ||
		len(m.Block.Params) == 0 || nargs != len(m.Params) || slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest || p.Keyword }) {
		return nil, false
	}
	params := substAll(m.Block.Params, env)
	elem := params[0]
	if len(params) == 2 {
		elem = TTuple{Elems: params}
	}
	return TClass{C: c.classes["Enumerator"], Args: []Type{elem}}, true
}

// enumerable is m's block an Enumerator can feed: one closure block of 1-4 values (a Tuple for several).
func enumerable(m *Method) bool {
	return m != nil && m.Block != nil && !m.Iterator && len(m.Block.Params) > 0 && len(m.Block.Params) <= 4 &&
		(len(m.Block.Params) == 1 || !m.Block.Rest) && // callee-side defaults too: enumArgs passes their hidden counts (decision 444)
		(!m.calleeDefaults && !m.kwMask() || m.Block.Ret == nil || isVoid(m.Block.Ret)) // a Go range loop gives yield no value back: matrix's build keeps to_enum's run-time dispatch (decision 460)
}

// genToEnum is `to_enum`/`enum_for` (bare, or naming the enclosing method) in a method taking a closure block: an
// Enumerator that calls the method again with a block feeding it (rbSeq stops it early).
func (f *fctx) genToEnum(n *parser.CallNode) (expr, bool) {
	m := f.m
	typ, ok := f.c.selfEnumType(m, f.owner, f.f, n)
	if !ok {
		return expr{}, false
	}
	args := callArgs(n)
	name := m.Name
	if len(args) > 0 {
		name, args = enumName(args[0], m), args[1:]
	}
	as, rest, spread, ok := f.enumArgs(n, m, args)
	if !ok {
		return expr{}, false
	}
	et := typ.Args[0]
	elem := f.c.goType(et)
	as = append(as, f.enumBlock(m, elem))
	as = append(as, rest...)
	var call ast.Expr
	switch self := (expr{x: goExpr(f.selfCode), typ: f.selfType}); {
	case m.Owner != nil && (m.Owner.IsModule || f.lenient() && !m.Owner.hashBase) && !f.c.isDirectMethod(m): // the free func: a module's constraint, or a gem class's pruned interface, may not name it (elftools' each_symbol)
		targs := "[Self]"
		if f.c.plainSelf(m) {
			targs = ""
		}
		call = callSpread(ast.NewIdent(freeFuncName(m)+targs), append([]ast.Expr{self.x}, as...), spread)
	default: // as any call of its own: a top-level def is a plain Go func, a private or singleton method a free one
		call = f.callX(&entry{M: m, Owner: m.Owner}, self, as, map[string]Type{})
		if c, ok := call.(*ast.CallExpr); ok && spread {
			c.Ellipsis = 1
		}
	}
	code := goCall("rbEnumOf", "", goCall("rbSeq", "", seqLit("(y func("+elem+"))", call)), callOf(id("any"), goExpr(f.selfCode)), strLit(name), f.enumSize(n), id("nil"))
	return expr{x: code, typ: typ}, true
}

// sizeBlock is to_enum's `{ n }`, which answers the Enumerator's size: one that names no parameter.
func sizeBlock(b parser.Node) bool {
	n, ok := b.(*parser.BlockNode)
	return ok && n.Parameters == nil && n.Body != nil
}

// enumSize is the size of n's Enumerator, asked when size is: its block's value, nil without one.
func (f *fctx) enumSize(n *parser.CallNode) ast.Expr {
	if n.Block == nil {
		return id("nil")
	}
	blk := *n
	blk.Name, blk.Receiver, blk.Arguments = "proc", nil, nil
	t := TFunc{Ret: TAny{}, Proc: true}
	return goCall("rbToEnumSize", "", f.coerce(n, f.genExpr(&blk, t), t))
}

// selfEnumType is the Enumerator a method's own `to_enum`/`enum_for` (bare, or naming the method) answers, by its
// block's values: the test and the type of genToEnum, which the type graph asks too (decision 579). m is the
// enclosing method, of owner, written in file.
func (c *Compiler) selfEnumType(m *Method, owner *Class, file *File, n *parser.CallNode) (TClass, bool) {
	if n.Name != "to_enum" && n.Name != "enum_for" || n.Receiver != nil && !isSelf(n.Receiver) || n.Block != nil && !sizeBlock(n.Block) ||
		!enumerable(m) || m.Owner == nil && m.generic() || m.Owner != nil && !inInterface(m) && (m.generic() || !staticPrivate(m) || m.Name == "initialize") && (!c.pruneGems || !c.gemFile(file)) {
		return TClass{}, false
	}
	if args := callArgs(n); len(args) > 0 {
		if !namesMethod(owner, enumName(args[0], m), m) || len(args)-1 > len(m.Params) && !slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest }) {
			return TClass{}, false
		}
	}
	et := m.Block.Params[0]
	if len(m.Block.Params) > 1 { // `yield e, row, col` (matrix's each_with_index): each value is one Array, as MRI's Enumerator packs them (decision 414)
		et = TTuple{Elems: m.Block.Params}
	}
	return TClass{C: c.classes["Enumerator"], Args: []Type{et}}, true
}

// guardedEnum is the Enumerator a call of m without a block answers when m starts with `return to_enum(...) unless
// block_given?` and its type, ret, holds what the rest of its body answers as well (`n.times { yield }`: an Integer).
func (c *Compiler) guardedEnum(m *Method, ret Type) (Type, bool) {
	u, union := ret.(TUnion)
	if !union && !isOpt(ret) || m.Block == nil || m.Node == nil || m.Owner != nil && m.Owner.descendantDefines(m.Name, true) {
		return nil, false
	}
	n, ok := blockGuard(m.Node, true).(*parser.CallNode)
	if !ok {
		return nil, false
	}
	t, ok := c.selfEnumType(m, m.Owner, m.File, n)
	if !ok || !union && !typeEq(stripOpt(ret), t) || union && !slices.ContainsFunc(u.Members, func(x Type) bool { return typeEq(x, t) }) {
		return nil, false
	}
	return t, true
}

// guardedSelf is what a call of m with a block answers when m is guardedEnum's and its body ends in `self`: the receiver.
func (c *Compiler) guardedSelf(m *Method, ret Type, env map[string]Type) (Type, bool) {
	if _, ok := c.guardedEnum(m, ret); !ok {
		return nil, false
	}
	body, _ := m.Node.Body.(*parser.StatementsNode)
	self := env["Self"]
	if self == nil || isAny(self) || mentionsVar(self) || !isSelf(body.Body[len(body.Body)-1]) || anyNode(&parser.StatementsNode{Body: body.Body[1:]}, func(x parser.Node) bool { _, r := x.(*parser.ReturnNode); return r }) {
		return nil, false
	}
	return self, true
}

// namesMethod reports name being m or another name for it on owner (matrix's `alias_method :map, :collect`, `index`'s
// `to_enum :find_index`, decision 414).
func namesMethod(owner *Class, name string, m *Method) bool {
	if name == m.Name {
		return true
	}
	if name == "" || owner == nil || m.Node == nil {
		return false
	}
	e := owner.lookup(name)
	return e != nil && e.M.Node == m.Node
}

// enumArgs are the arguments to_enum passes m again: each param's, a default for one it leaves out, and a trailing
// rest param's as Go variadic arguments after the block (index's `to_enum :find_index, which, *args`).
func (f *fctx) enumArgs(n parser.Node, m *Method, args []parser.Node) (as, rest []ast.Expr, spread, ok bool) {
	bare := len(args) == 0
	kw := map[string]parser.Node{} // `enum_for(__method__, named: named)`: each keyword to its parameter (decision 444)
	if len(args) > 0 {
		if h, ok := args[len(args)-1].(*parser.KeywordHashNode); ok {
			for _, el := range h.Elements {
				a, ok := el.(*parser.AssocNode)
				sym, isSym := (*parser.SymbolNode)(nil), false
				if ok {
					sym, isSym = a.Key.(*parser.SymbolNode)
				}
				if !isSym {
					return nil, nil, false, false
				}
				kw[sym.Unescaped.Value] = a.Value
			}
			args = args[:len(args)-1]
		}
	}
	// the hidden counts a callee-side default reads (sig): the method's own for a bare to_enum, else every one given,
	// since the defaults of what is left out are passed below
	if m.calleeDefaults {
		if bare {
			as = append(as, id("rbArgc"))
		} else {
			as = append(as, intLit(strconv.Itoa(len(m.Params))))
		}
	}
	if m.kwMask() {
		if bare {
			as = append(as, id("rbKw"))
		} else {
			as = append(as, intLit("-1"))
		}
	}
	keywords := 0
	for at, p := range m.Params {
		i := at - keywords
		if p.Keyword {
			keywords++
		}
		switch {
		case p.Keyword && !p.KwRest && !bare:
			switch v := kw[p.Name]; {
			case v != nil:
				as = append(as, f.coerce(n, f.genExpr(v, p.Type), p.Type))
			case p.Default != nil:
				as = append(as, f.coerce(n, f.genExpr(p.Default, p.Type), p.Type))
			default:
				return nil, nil, false, false
			}
		case p.KwRest && !bare:
			return nil, nil, false, false
		case p.Rest:
			if at != len(m.Params)-1 || p.Keyword {
				return nil, nil, false, false
			}
			r, spread, ok := f.enumRest(n, p, args[min(i, len(args)):], len(args) == 0)
			return as, r, spread, ok
		case i < len(args):
			if isSplat(args[i]) {
				return nil, nil, false, false
			}
			as = append(as, f.coerce(n, f.genExpr(args[i], p.Type), p.Type))
		case len(args) > 0 && p.Default != nil: // `to_enum(:each)` leaves the rest at their defaults
			as = append(as, f.coerce(n, f.genExpr(p.Default, p.Type), p.Type))
		default:
			as = append(as, goExpr(goLocalName(p.Name)))
		}
	}
	return as, nil, false, true
}

// enumRest is a rest param's variadic arguments: the method's own (`to_enum` naming no arguments), or the given ones,
// a splat spread (into a Go any only).
func (f *fctx) enumRest(n parser.Node, p Param, args []parser.Node, own bool) ([]ast.Expr, bool, bool) {
	if own {
		return xs(goExpr(goLocalName(p.Name))), true, true
	}
	if len(args) == 0 {
		return nil, false, true
	}
	if sp, ok := args[0].(*parser.SplatNode); ok && len(args) == 1 && sp.Expression != nil && f.c.goType(p.Type) != "any" {
		// `to_enum(__method__, *types)` passing a typed rest on (rubocop-ast's each_ancestor): the Array's own elements
		// (decision 444)
		if e := f.genExpr(sp.Expression, nil); isClass(e.typ, "Array") && typeEq(e.typ.(TClass).Args[0], p.Type) {
			return xs(selX(&ast.ParenExpr{X: f.materialize(e)}, "s")), true, true
		}
		return nil, false, false
	}
	var lits, parts []ast.Expr
	anys := func(lits []ast.Expr) ast.Expr {
		return &ast.CompositeLit{Type: &ast.ArrayType{Elt: id("any")}, Elts: lits}
	}
	for _, a := range args {
		if sp, ok := a.(*parser.SplatNode); ok {
			if f.c.goType(p.Type) != "any" || sp.Expression == nil { // a union's Go type is any too (`Integer | Symbol`)
				return nil, false, false
			}
			if len(lits) > 0 {
				parts = append(parts, anys(lits))
				lits = nil
			}
			parts = append(parts, callOf(id("rbSplatObj"), f.coerce(sp, f.genExpr(sp.Expression, nil), TAny{})))
			continue
		}
		lits = append(lits, f.coerce(n, f.genExpr(a, p.Type), p.Type))
	}
	if len(parts) == 0 {
		return lits, false, true
	}
	if len(lits) > 0 {
		parts = append(parts, anys(lits))
	}
	return xs(callOf(selX(id("slices"), "Concat"), parts...)), true, true
}

// genRecvToEnum is `x.to_enum(:each, :diagonal)` where `x.each(:diagonal)` without a block is already an Enumerator
// (matrix's `return to_enum :each, which unless block_given?`): that call, which defers the iteration as MRI's to_enum
// does (decision 414). A core method's is one too, as is any on an untyped receiver in user code (decision 646). Any other
// method keeps to_enum's ordinary dispatch.
func (f *fctx) genRecvToEnum(n *parser.CallNode, expected Type) (expr, bool) {
	name, args, ok := toEnumOf(n)
	if !ok || name == "to_enum" || name == "enum_for" {
		return expr{}, false
	}
	call := &parser.CallNode{Location: n.Location, Receiver: n.Receiver, Name: name, MessageLoc: n.MessageLoc}
	if len(args) > 0 {
		call.Arguments = &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: args}
	}
	var recv Type
	if f.probeErr(func() { recv = f.genExpr(n.Receiver, nil).typ }) != nil {
		return expr{}, false
	}
	if isAny(recv) && !isUnknown(recv) && !f.lenient() && !f.f.isPrelude() && !f.c.programDefines(n.Name) {
		return f.anyToEnum(n, call), true
	}
	rc, ok := stripOpt(recv).(TClass)
	if !ok {
		return expr{}, false
	}
	if x, ok := f.coreToEnum(n, call, recv, expected); ok {
		return x, true
	}
	if e := rc.C.lookup(name); n.Arguments == nil || e == nil || e.M.Node == nil || e.M.Node.Body == nil || !enumsItself(e.M) {
		return expr{}, false
	}
	return f.genExpr(call, expected), true
}

// toEnumOf is the method an `x.to_enum(:m, args)` names (bare: each), and its arguments.
func toEnumOf(n *parser.CallNode) (name string, args []parser.Node, ok bool) {
	if n.Name != "to_enum" && n.Name != "enum_for" || n.Receiver == nil || isSelf(n.Receiver) || n.Block != nil {
		return "", nil, false
	}
	args = callArgs(n)
	if len(args) == 0 {
		return "each", nil, true
	}
	sym, ok := args[0].(*parser.SymbolNode)
	if !ok {
		return "", nil, false
	}
	return sym.Unescaped.Value, args[1:], true
}

// coreToEnum is to_enum in user code on a value whose class has none of its own: call, a core method without its block,
// or, where the class has no `each`, an Enumerator that raises when it runs.
func (f *fctx) coreToEnum(n, call *parser.CallNode, recv, expected Type) (expr, bool) {
	rc, ok := recv.(TClass)
	if !ok || f.lenient() || rc.C.lookup(n.Name) != nil {
		return expr{}, false
	}
	e := rc.C.lookup(call.Name)
	if f.coreIterator(e) {
		var t Type
		if f.probeErr(func() { t = f.genExpr(call, nil).typ }) == nil && isEnumClass(classOf(t)) {
			return f.genExpr(call, expected), true
		}
	}
	if e != nil || n.Arguments != nil || rc.C.IsModule || rc.C.universal || rc.C.lookup("method_missing") != nil || rc.C.descendantDefines("each", true) {
		return expr{}, false
	}
	return expr{x: goCall("rbEachlessEnum", "", f.coerceToAny(f.genExpr(n.Receiver, nil))), typ: TClass{C: f.c.classes["Enumerator"], Args: []Type{TAny{}}}}, true
}

// coreIterator reports e as a core method that must have a block.
func (f *fctx) coreIterator(e *entry) bool {
	return e != nil && e.M.File != nil && e.M.File.isPrelude() && e.M.Block != nil && !e.M.Block.Optional
}

// isEnumClass reports an Enumerator, or a class that prints as one (Enumerator::Map).
func isEnumClass(k *Class) bool {
	return k != nil && (k.RubyName == "Enumerator" || k.File != nil && k.File.isPrelude() && k.shownAs == "Enumerator")
}

// anyToEnum is to_enum on an untyped receiver: call, which has no block, answers the Enumerator; a value without `each`
// (a String) has one that raises when it runs.
func (f *fctx) anyToEnum(n *parser.CallNode, call *parser.CallNode) expr {
	r, out := f.newTmp(), f.newTmp()
	f.define(goExpr(r), f.coerce(n, f.genExpr(n.Receiver, nil), TAny{}))
	call.Receiver = &exprNode{Node: n.Receiver, e: expr{x: goExpr(r), typ: TAny{}}}
	f.varDecl(out, "any", nil)
	v := f.newTmp()
	f.openTypeSwitch(v, goCall("rbUnbox", "", goExpr(r)))
	f.indent++
	arm := func(head ast.Expr, x func() expr) {
		f.indent--
		f.caseClause(head)
		f.indent++
		f.assignTo(goExpr(out), f.coerce(n, x(), TAny{}))
	}
	for _, k := range f.yieldingClasses(call.Name) {
		on := *n
		on.Receiver = &exprNode{Node: n.Receiver, e: expr{x: goExpr(v), typ: TClass{C: k}}}
		if f.probeErr(func() { f.mustUserToEnum(&on) }) == nil {
			arm(f.c.goTypeX(TClass{C: k}), func() expr { return f.mustUserToEnum(&on) })
		}
	}
	if call.Name == "each" {
		arm(leaf("nil, Boolean, Integer, Float, String, Symbol, interface{ Op_cmp(String) Integer }"), func() expr {
			return expr{x: goCall("any", "", goCall("rbEachlessEnum", "", goExpr(v))), typ: TAny{}}
		})
	}
	arm(nil, func() expr { return f.genExpr(call, nil) })
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(out), typ: TAny{}}
}

func (f *fctx) mustUserToEnum(n *parser.CallNode) expr {
	e, ok := f.genUserToEnum(n, nil)
	if !ok {
		f.errorf(n, "%s names no method with a block", n.Name)
	}
	return e
}

// yieldingClasses are the program's classes whose own name takes a block, a subclass before the class it is one of.
func (f *fctx) yieldingClasses(name string) []*Class {
	var out []*Class
	for _, k := range f.c.classList {
		if k.IsModule || k.universal || k.metaOf != nil || !k.isStruct() || len(k.TypeParams) > 0 || k.File == nil || k.File.isPrelude() || k.hashBase {
			continue
		}
		if e := k.lookup(name); e != nil && e.M.Block != nil && e.M.File != nil && !e.M.File.isPrelude() {
			out = append(out, k)
		}
	}
	slices.SortStableFunc(out, func(a, b *Class) int { return len(b.allAncestors()) - len(a.allAncestors()) })
	return out
}

// genUserToEnum is `x.to_enum(:m, args)` (bare: :each) on a user class whose m takes a block: the receiver and
// arguments run now, as MRI's to_enum evaluates them, and the Enumerator is `Enumerator.new { |y| x.m(args) { |e| y << e } }`
// (several values: `y << [a, b]`, as MRI's Enumerator packs them). Each run calls m again.
func (f *fctx) genUserToEnum(n *parser.CallNode, expected Type) (expr, bool) {
	name, args, ok := toEnumOf(n)
	if !ok || n.MessageLoc == nil {
		return expr{}, false
	}
	var recv Type
	if f.probeErr(func() { recv = f.genExpr(n.Receiver, nil).typ }) != nil {
		return expr{}, false
	}
	rc, ok := recv.(TClass)
	if !ok || rc.C.File == nil || rc.C.File.isPrelude() || slices.ContainsFunc(args, isSplat) {
		return expr{}, false
	}
	e := rc.C.lookup(name)
	if e == nil || e.M.Block == nil || e.M.Node == nil || len(e.M.Block.Params) == 0 || len(e.M.Block.Params) > 4 || e.M.Block.Rest && len(e.M.Block.Params) != 1 {
		return expr{}, false
	}
	r := f.valueOf(f.genExpr(n.Receiver, nil))
	r.x = f.pinX(r.x)
	var as []parser.Node
	for _, a := range args {
		v := f.valueOf(f.genExpr(a, nil))
		v.x = f.pinX(v.x)
		as = append(as, &exprNode{Node: a, e: v})
	}
	outerLoc, innerLoc := n.Location, *n.MessageLoc
	yv, ev := "__to_enum_y", "__to_enum_e"
	reqs := []parser.Node{}
	var vals []parser.Node
	for i := range e.M.Block.Params {
		nm := fmt.Sprintf("%s%d", ev, i)
		reqs = append(reqs, &parser.RequiredParameterNode{Location: innerLoc, Name: nm})
		vals = append(vals, &parser.LocalVariableReadNode{Location: innerLoc, Name: nm})
	}
	fed := vals[0]
	var params *parser.ParametersNode
	switch {
	case e.M.Block.Rest: // yields of any arity (`|*v|`): nil, the one value, or an Array of several (Kernel#__pack_yield)
		rest := reqs[0].(*parser.RequiredParameterNode).Name
		params = &parser.ParametersNode{Location: innerLoc, Rest: &parser.RestParameterNode{Location: innerLoc, Name: &rest, NameLoc: &innerLoc}}
		fed = &parser.CallNode{Location: innerLoc, Name: "__pack_yield", MessageLoc: &innerLoc,
			Arguments: &parser.ArgumentsNode{Location: innerLoc, Arguments: []parser.Node{vals[0]}}}
	case len(vals) > 1:
		fed = &parser.ArrayNode{Location: innerLoc, Elements: vals}
	}
	if params == nil {
		params = &parser.ParametersNode{Location: innerLoc, Requireds: reqs}
	}
	locals := make([]string, len(reqs))
	for i, q := range reqs {
		locals[i] = q.(*parser.RequiredParameterNode).Name
	}
	push := &parser.CallNode{Location: innerLoc, Receiver: &parser.LocalVariableReadNode{Location: innerLoc, Name: yv, Depth: 1}, Name: "<<",
		MessageLoc: &innerLoc, Arguments: &parser.ArgumentsNode{Location: innerLoc, Arguments: []parser.Node{fed}}}
	inner := &parser.CallNode{Location: innerLoc, Receiver: &exprNode{Node: n.Receiver, e: r}, Name: name, MessageLoc: &innerLoc,
		Block: &parser.BlockNode{Location: innerLoc, Locals: locals,
			Parameters: &parser.BlockParametersNode{Location: innerLoc, Parameters: params},
			Body:       &parser.StatementsNode{Location: innerLoc, Body: []parser.Node{push}}}}
	if len(as) > 0 {
		inner.Arguments = &parser.ArgumentsNode{Location: innerLoc, Arguments: as}
	}
	outer := &parser.CallNode{Location: outerLoc, Receiver: &parser.ConstantReadNode{Location: outerLoc, Name: "Enumerator"}, Name: "new", MessageLoc: &innerLoc,
		Block: &parser.BlockNode{Location: outerLoc, Locals: []string{yv},
			Parameters: &parser.BlockParametersNode{Location: outerLoc, Parameters: &parser.ParametersNode{Location: outerLoc,
				Requireds: []parser.Node{&parser.RequiredParameterNode{Location: outerLoc, Name: yv}}}},
			Body: &parser.StatementsNode{Location: outerLoc, Body: []parser.Node{inner}}}}
	return f.enumNamed(f.genExpr(outer, expected), r, name, as), true
}

// enumNamed makes user code's Enumerator of a to_enum show its receiver, method and arguments, as inspect does.
func (f *fctx) enumNamed(made, r expr, name string, as []parser.Node) expr {
	if c := classOf(made.typ); f.lenient() || isOpt(made.typ) || c == nil || c.RubyName != "Enumerator" {
		return made
	}
	shown := []ast.Expr{xOf(made), f.coerceToAny(r), strLit(name)}
	for _, a := range as {
		shown = append(shown, f.coerceToAny(a.(*exprNode).e)) //nolint:forcetypeassert // genUserToEnum's
	}
	made.x = goCall("rbEnumNamed", "", shown...)
	return made
}

// enumsItself reports m's body answering an Enumerator of m itself without a block (`return to_enum(:each) unless block_given?`).
func enumsItself(m *Method) bool {
	return anyNode(m.Node.Body, func(x parser.Node) bool {
		c, ok := x.(*parser.CallNode)
		return ok && (c.Name == "to_enum" || c.Name == "enum_for") && (c.Receiver == nil || isSelf(c.Receiver)) && enumName(firstArg(callArgs(c)), m) == m.Name
	})
}

// eachReturnsSelf are the iterators whose value in MRI is their receiver.
var eachReturnsSelf = map[string]bool{"each": true, "each_with_index": true, "each_pair": true, "each_key": true, "each_value": true, "reverse_each": true,
	"each_line": true, "each_char": true, "each_byte": true, "each_index": true, "times": true}

// coreReturnsSelf are iterators whose value is their receiver only as the prelude's: `step`, `upto`, `each_slice`, and Range#% with a block
// (decision 559). A gem's own `step` keeps its value, so these stay out of the name-only eachReturnsSelf.
var coreReturnsSelf = map[string]bool{"step": true, "%": true, "each_slice": true, "each_cons": true, "each_entry": true, "upto": true, "downto": true,
	"with_index": true, "each_codepoint": true, "each_grapheme_cluster": true, "each_child": true, "ascend": true}

// enumName is the method a to_enum names: a Symbol literal, or `__method__` for m itself (patchelf's
// `to_enum(__method__, offset)`); "" otherwise.
func enumName(arg parser.Node, m *Method) string {
	switch a := arg.(type) {
	case *parser.SymbolNode:
		return a.Unescaped.Value
	case *parser.CallNode:
		if a.Name == "__method__" && a.Receiver == nil && a.Arguments == nil {
			return m.Name
		}
	}
	return ""
}

// enumBlock is the block to_enum hands m: each value it yields goes to the Enumerator's y.
func (f *fctx) enumBlock(m *Method, elem string) ast.Expr {
	if n := len(m.Block.Params); n > 1 {
		ps, fs := make([]string, n), make([]ast.Expr, n)
		for i, p := range m.Block.Params {
			ps[i] = fmt.Sprintf("x%d %s", i, f.c.goType(p))
			fs[i] = &ast.KeyValueExpr{Key: id("F" + strconv.Itoa(i)), Value: id("x" + strconv.Itoa(i))}
		}
		feed := exprS(callOf(ast.NewIdent("y"), &ast.CompositeLit{Type: goExpr(elem), Elts: fs}))
		if isVoid(m.Block.Ret) {
			return lineLit("("+strings.Join(ps, ", ")+")", feed)
		}
		r := f.c.goType(m.Block.Ret)
		return lineLit("("+strings.Join(ps, ", ")+") "+r, feed, retX(goZero(r)))
	}
	yx := exprS(callOf(id("y"), id("x")))
	if isVoid(m.Block.Ret) {
		return lineLit("(x "+elem+")", yx)
	}
	r := f.c.goType(m.Block.Ret)
	if m.Block.Rest { // `def each_symbol(&block)` of a gem: the block is variadic
		pack := ast.Expr(&ast.IndexExpr{X: ast.NewIdent("x"), Index: &ast.BasicLit{Kind: token.INT, Value: "0"}})
		if elem == "any" {
			pack = callOf(ast.NewIdent("rbPackYield"), ast.NewIdent("x"))
		}
		return lineLit("(x ..."+elem+") "+r, exprS(callOf(id("y"), pack)), retX(goZero(r)))
	}
	return lineLit("(x "+elem+") "+r, yx, retX(goZero(r)))
}
