package compiler

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// expr is a generated Go expression with its Ruby type.
type expr struct {
	x        ast.Expr // the Go, as a tree; text exists only as its rendering (decision 587)
	typ      Type
	classObj bool // exactly a class constant: its Go type is the concrete metaclass
	ctor     bool // a struct class's NewX(...): its Go type is *X, not XI
	lit      bool // untyped Go constant
	stmt     bool // already a complete statement (assignment, panic)
	noreturn bool // panic/exit: terminates the statement list
	done     bool // already emitted; code only names the value
	assert   bool // ends in a Go type assertion, which is not a statement
	// view is the untyped Go value that code converts, for an Array or Hash
	// seen as another instantiation (decision 21): a narrowed local, or a
	// call sent through it. Calls and untyped uses take the value itself.
	view    ast.Expr
	nilable bool // untyped collapsed from untyped? (Hash#[]): calls warn like T?'s
	// provisional: an inference round's untyped result of a method whose parameters are not typed yet (decision 358)
	provisional bool
	// bin: a String the compiler knows is binary (ASCII-8BIT: `.b`, binread), so its calls take the byte-wise
	// `__bin_*` twins; binDeps are the locals it was read from, binary only while each of them is (decision 352).
	bin     bool
	binDeps []*localInfo
	enc     string // the String's encoding when it is known and not binary (decision 657)
}

// src is e's Go as text, for the places that still read it.
func (e expr) src() string {
	if e.x == nil {
		return ""
	}
	return goRender(e.x)
}

// srcIs reports goRender(x) == s, read off the node where its kind settles it.
func srcIs(x ast.Expr, s string) bool {
	switch v := x.(type) {
	case nil:
		return s == ""
	case *ast.Ident:
		return v.Name == s
	case *ast.BasicLit:
		return v.Value == s
	case *ast.ParenExpr:
		inner, ok := strings.CutPrefix(s, "(")
		inner, ok2 := strings.CutSuffix(inner, ")")
		return ok && ok2 && srcIs(v.X, inner)
	case *ast.StarExpr:
		inner, ok := strings.CutPrefix(s, "*")
		return ok && srcIs(v.X, inner)
	case *ast.SelectorExpr:
		inner, ok := strings.CutSuffix(s, "."+v.Sel.Name)
		return ok && srcIs(v.X, inner)
	}
	return !token.IsIdentifier(s) && goRender(x) == s // only an Ident renders as an identifier
}

// srcHasPrefix is strings.HasPrefix(goRender(x), p), read off x's leftmost leaf when that settles it.
func srcHasPrefix(x ast.Expr, p string) bool {
	head := x
	for done := false; !done; {
		switch v := head.(type) {
		case *ast.CallExpr:
			head = v.Fun
		case *ast.SelectorExpr:
			head = v.X
		case *ast.IndexExpr:
			head = v.X
		case *ast.TypeAssertExpr:
			head = v.X
		case *ast.BinaryExpr:
			head = v.X
		default:
			done = true
		}
	}
	var h string
	switch v := head.(type) {
	case *ast.Ident:
		h = v.Name
	case *ast.BasicLit:
		h = v.Value
	}
	switch {
	case h == "":
	case len(h) >= len(p):
		return strings.HasPrefix(h, p)
	case !strings.HasPrefix(p, h):
		return false
	}
	return strings.HasPrefix(goRender(x), p)
}

// parenNil is strings.Trim(goRender(x), "()") == "nil": nil in any parentheses (a call of nil is no Go).
func parenNil(x ast.Expr) bool {
	for p, ok := x.(*ast.ParenExpr); ok; p, ok = x.(*ast.ParenExpr) {
		x = p.X
	}
	id, ok := x.(*ast.Ident)
	return ok && strings.Trim(id.Name, "()") == "nil"
}

// reparsed is goExpr(e.src()) where only a text root needs the parse.
func reparsed(e expr) ast.Expr {
	if x := e.node(); x != nil {
		return x
	}
	if e.x == nil {
		return nil
	}
	return goExpr(e.x.(*ast.Ident).Name)
}

// node is e's tree, or nil when e has none or its root is a text leaf.
func (e expr) node() ast.Expr {
	if id, ok := e.x.(*ast.Ident); ok && !token.IsIdentifier(id.Name) {
		return nil
	}
	return e.x
}

// goExpr is s as a tree: parsed when it reprints as s exactly, else a leaf holding s (the leaves left to convert).
func goExpr(s string) ast.Expr {
	if s == "" {
		return nil
	}
	if token.IsIdentifier(s) {
		return leaf(s)
	}
	x, err := goparser.ParseExpr(s)
	if err == nil && goRender(x) == s {
		noPos(x)
		return x
	}
	return leaf(s)
}

// lit is an expr holding the literal x.
func lit(x *ast.BasicLit, typ Type) expr { return expr{x: x, typ: typ, lit: true} }

// withNode is an expr holding x.
func withNode(x ast.Expr, typ Type) expr { return expr{x: x, typ: typ} }

// withX is e holding x, keeping e's other fields.
func withX(x ast.Expr, e expr) expr {
	e.x = x
	return e
}

// goX is e's tree, its leaf's text parsed when its root is a leaf; a leaf when the text is no expression.
func goX(e expr) ast.Expr {
	if x := e.node(); x != nil {
		return x
	}
	if e.x == nil {
		return leaf("")
	}
	x, err := goparser.ParseExpr(e.src())
	if err != nil {
		return e.x
	}
	return x
}

// endsCall reports e's Go is a call, so it can stand as a statement.
func endsCall(e expr) bool {
	var ok bool
	switch ast.Unparen(goX(e)).(type) { // `(a + b)` is a value, not a call: Integer's `1.5 + x` as Go arithmetic (decision 629)
	case *ast.CallExpr, *ast.TypeAssertExpr: // an assertion stands alone only where e.assert does not say so
		ok = true
	}
	return ok
}

// genExpr notes each value's type for Marshal: an inferred local's container type is never rendered (decision 137).
func (f *fctx) genExpr(n parser.Node, expected Type) expr {
	if f.c.genCount != nil {
		*f.c.genCount++
		if f.c.genLimit != nil && *f.c.genCount > *f.c.genLimit {
			f.errorf(n, "generation budget exceeded")
		}
	}
	if (expected == nil || holdsAny(expected)) && f.openArgs != nil && isEmptyLit(n) {
		if t := f.openArgType(n); t != nil { // `each_with_object(Hash.new(0))` typed by its block (decision 344)
			expected = t
		}
	}
	if f.looseLit { // for a literal and the literals in it, not what else computes an element
		switch n.(type) {
		case *parser.HashNode, *parser.KeywordHashNode, *parser.ArrayNode:
		default:
			f.looseLit = false
			defer func() { f.looseLit = true }()
		}
	}
	e := f.genExpr0(n, expected)
	if f.c.strMut != nil || f.c.strLooseOn || f.lenient() {
		e = f.looseHeld(n, f.strFreshWrap(n, e))
	}
	switch n.(type) {
	case *parser.YieldNode, *parser.SuperNode, *parser.ForwardingSuperNode: // the block or the parent may reassign ivars
		f.unnarrowIvars()
	}
	e = f.binMark(n, e)
	f.c.noteMarshal(e.typ)
	f.c.noteAnyViewed(e.typ)
	if tc, ok := e.typ.(TClass); ok && tc.C.Name == "Range" && mentionsVar(tc.Args[0]) && !f.f.isPrelude() {
		f.c.anyViewTVar = true
	}
	if fn, ok := e.typ.(TFunc); ok && fn.Proc {
		f.c.goType(fn) // a proc literal's Go type is written out inline, so rbIsProc (Marshal's "Proc" TypeError) would miss it
	}
	return e
}

func (f *fctx) genExpr0(n parser.Node, expected Type) expr {
	switch n.(type) {
	case *parser.CallNode, *parser.ArrayNode, *parser.HashNode, *parser.KeywordHashNode, *parser.RangeNode, *parser.YieldNode, *parser.SuperNode:
		defer f.orderOperands(n)()
	}
	if e, ok := f.genLiteral(n); ok {
		return e
	}
	switch n := n.(type) {
	case *parser.ItLocalVariableReadNode:
		v := f.readLocal(&parser.LocalVariableReadNode{Name: "it", Location: n.Location})
		return expr{x: goExpr(v.goName), typ: v.typ, view: v.view}
	case *parser.LocalVariableWriteNode:
		return f.genLocalWrite(n)
	case *parser.LocalVariableOperatorWriteNode:
		return f.genLocalOpWrite(n)
	case *parser.InstanceVariableReadNode, *parser.InstanceVariableWriteNode, *parser.InstanceVariableOperatorWriteNode,
		*parser.ClassVariableReadNode, *parser.ClassVariableWriteNode, *parser.ClassVariableOperatorWriteNode, *parser.ClassVariableOrWriteNode,
		*parser.ClassVariableAndWriteNode:
		return f.genIvarExpr(n)
	case *parser.CallNode:
		e := f.genCallValue(n, expected)
		f.noteCallAgree(n, e)
		return e
	case *parser.LocalVariableReadNode:
		e := f.genLocalRead(n)
		f.noteExprType(n, e)
		return e
	case *assignedArg:
		return f.genAssignedArg(n, expected)
	case *parser.ArrayNode:
		return f.genArray(n, expected)
	case *parser.HashNode:
		return f.genHash(n, n.Elements, expected)
	case *parser.RegularExpressionNode, *parser.InterpolatedRegularExpressionNode:
		return f.genRegexp(n)
	case *parser.MatchWriteNode:
		return f.genMatchWrite(n)
	case *parser.LocalVariableOrWriteNode, *parser.InstanceVariableOrWriteNode, *parser.CallOrWriteNode, *parser.IndexOrWriteNode,
		*parser.InstanceVariableAndWriteNode, *parser.LocalVariableAndWriteNode, *parser.CallAndWriteNode, *parser.IndexAndWriteNode:
		return f.genOrWrite(n)
	case *parser.CallOperatorWriteNode, *parser.IndexOperatorWriteNode:
		return f.genOpWrite(n)
	case *parser.MultiWriteNode:
		return f.genMultiWrite(n)
	case *parser.KeywordHashNode:
		// `f(a: 1)` on a method without keyword params passes a Hash.
		return f.genHash(n, n.Elements, expected)
	case *parser.ParenthesesNode:
		return f.genParens(n, expected)
	case *parser.IfNode, *parser.UnlessNode, *parser.CaseNode, *parser.CaseMatchNode, *parser.BeginNode,
		*parser.WhileNode, *parser.UntilNode: // a loop's value is nil, or what a `break v` passes (decision 364)
		return f.lift(n, expected, func(t tail) { f.genStmt(n, t) })
	case *parser.MatchRequiredNode, *parser.MatchPredicateNode:
		return f.genMatch(n)
	case *parser.OrNode:
		return f.genOr(n)
	case *boxedNode:
		return expr{x: f.coerce(n.Node, f.genExpr(n.Node, nil), TAny{}), typ: TAny{}}
	case *parser.AndNode:
		return f.genAnd(n)
	case *parser.YieldNode:
		return f.genYield(n)
	case *parser.SuperNode, *parser.ForwardingSuperNode:
		return f.genSuperNode(n)
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		return f.genConstRead(n)
	case *parser.RescueModifierNode:
		return f.genRescueModifier(n, expected)
	case *parser.RangeNode:
		return f.genRange(n, expected)
	case *parser.LambdaNode:
		return f.genLambda(n, n, n.Parameters, expected)
	}
	f.c.unsupported(f.f, n)
	return expr{}
}

// genLocalOpWrite is `s op= x`; `s += x` on a mutable local is a new *StrBuf, as MRI rebinds (§2.5 of decision 543).
func (f *fctx) genLocalOpWrite(n *parser.LocalVariableOperatorWriteNode) expr {
	fresh := f.c.strMut != nil && f.c.strMut.fresh[strKeyOf(f.f, n)]
	if _, loose := f.c.strSites[strKeyOf(f.f, n)]; n.BinaryOperator == "+" && !fresh && !loose {
		if val, ok := f.plusAppend(n.Name, n.Depth, n.Location, []parser.Node{n.Value}); ok {
			return f.assignLocal(n, n.Name, val, nil)
		}
	}
	cur := f.genExpr(&parser.LocalVariableReadNode{Name: n.Name, Location: n.Location}, nil)
	cur = f.holdLeft(n, &parser.LocalVariableReadNode{Name: n.Name}, cur, n.Value)
	val := f.genOp(n, cur, n.BinaryOperator, n.Value)
	if fresh {
		val = f.strFreshWrap(n, val)
	}
	return f.assignLocal(n, n.Name, val, nil)
}

func (f *fctx) genLocalWrite(n *parser.LocalVariableWriteNode) expr {
	if f.lenient() { // `lookahead = extend(lookahead)` as the local's first assignment: the read is nil, as Ruby defines the local at its `=` (parser's lexer-strings; decision 444)
		f.selfInit = append(f.selfInit, n.Name)
		defer func() { f.selfInit = f.selfInit[:len(f.selfInit)-1] }()
	}
	var ann Type
	if t := f.f.trailingAnnotation(n); t != "" {
		ann = f.strLocalType(n, f.parseTypeAnn(n, t))
	}
	exp := ann
	if exp == nil {
		if v := f.visibleLocal(n.Name); v != nil {
			exp = v.typ
		}
	}
	exp = f.selfProcDecl(n, ann, exp)
	f.noteAliasSrc(n)
	tmpl := f.openTemplate(n.Value)
	empty := ann == nil && (isEmptyLit(n.Value) || tmpl != nil)
	if exp == nil && empty {
		exp = f.refined[f.localKey(n.Name)]
	}
	if exp == nil && empty && f.pass == 1 { // pass 1: untyped, so what goes in it can type it
		exp = f.openType(n.Value)
		if tmpl != nil {
			exp = TClass{C: tmpl, Args: slices.Repeat([]Type{TAny{}}, len(tmpl.TypeParams))}
		}
	}
	known := exp != nil
	seed := f.widenSeed(n, ann, &exp)
	hn, full := n.Value.(*parser.HashNode)
	full = full && len(hn.Elements) > 0 && ann == nil && seed == nil && !f.lenient() // `h = { b: 1 }`: `h[:b] += 1.5` widens its values (overDefault)
	if full && exp == nil {
		exp = f.refined[f.localKey(n.Name)]
	}
	widened := exp // nil, or the type a gem's new Array is stored as (widenFreshSeed)
	exp = f.wideLocal(n, ann, exp)
	if r, ok := n.Value.(*parser.LocalVariableReadNode); ok && r.Name == n.Name && f.erbDepth > 0 { // `x = x` declares x for the template's parse: a no-op
		if v := f.visibleLocal(n.Name); v != nil {
			return expr{x: goExpr(v.goName), typ: v.typ, view: v.view, done: true}
		}
		return expr{x: nil, typ: TNil{}, done: true} // declared later in the def: not in scope here
	}
	val, fresh := f.freshUntyped(n, ann, exp)
	if !fresh {
		val = f.localWriteValue(n, ann, exp)
	}
	if _, call := n.Value.(*parser.CallNode); call && !known && widened != nil && f.lenient() && ann == nil && f.freshContainer(n.Value) {
		val = f.freshAs(n.Value, val, widened)
	}
	if val.noreturn { // `x = raise "e"`: x still needs a Go type for the (unreachable) code after
		t := exp
		if t == nil {
			t = TAny{}
		}
		val = withNode(f.coerce(n, val, t), t)
	}
	f.noteLoopNilFlow(n)
	e := f.assignLocal(n, n.Name, val, ann)
	f.noteAliasOf(n)
	if info := f.localInfo(n.Name); seed != nil && info != nil { // what later writes put in it may widen it (decision 193)
		info.open, info.seeded = true, true
		if _, ok := f.filledArray(n.Value); ok {
			info.filled = true
		}
		if kv, ok := seed.(TTuple); ok && isClass(stripOpt(info.typ), "Hash") { // a Hash literal's key and value types
			info.elems[0], info.elems[1] = append(info.elems[0], kv.Elems[0]), append(info.elems[1], kv.Elems[1])
		} else {
			info.elems[0] = append(info.elems[0], seed)
		}
	}
	if info := f.localInfo(n.Name); empty && f.pass == 1 && info != nil {
		info.open = true
	}
	if info := f.localInfo(n.Name); full && f.pass == 1 && info != nil {
		info.hashLit = true
	}
	return f.chainedNil(ann, val, e)
}

// chainedNil is e, the value of a local write, or nil itself when what it wrote is (`b = d = c`, c only ever nil),
// whatever else the local holds.
func (f *fctx) chainedNil(ann Type, val, e expr) expr {
	if ann == nil && isNil(val.typ) && !isNil(e.typ) && !val.noreturn && !f.lenient() {
		return expr{x: leaf("nil"), typ: TNil{}, done: true}
	}
	return e
}

// localWriteValue is the value a local write stores, expected to be exp.
func (f *fctx) localWriteValue(n *parser.LocalVariableWriteNode, ann, exp Type) expr {
	var val expr
	if xs := selfPlusArgs(n); xs != nil && ann == nil {
		if v, ok := f.plusAppend(n.Name, n.Depth, n.Location, xs); ok {
			return v
		}
	}
	if f.lenient() && ann == nil && exp != nil { // a gem's local rebound to what its type does not hold (`data = { **data, ... }`)
		err := f.tryClean(func() { val = f.genExpr(n.Value, exp) })
		if err != nil {
			val = f.genExpr(n.Value, nil) // as itself; the local widens (decision 233)
		}
	} else {
		val = f.genExpr(n.Value, exp)
	}
	if _, fill := f.filledArray(n.Value); fill && exp != nil && !typeEq(val.typ, exp) && !isAny(exp) { // a fresh Array.new(n, 0) as the Array[untyped] its writes need (decision 414)
		val = withNode(f.coerce(n, val, exp), exp)
	}
	return val
}

func isRangeNode(n parser.Node) bool {
	_, ok := n.(*parser.RangeNode)
	return ok
}

func (f *fctx) cls(name string) Type { return TClass{C: f.c.classes[name]} }

func (f *fctx) parseTypeAnn(n parser.Node, s string) Type {
	t, err := rbs.ParseType(s)
	if err != nil {
		f.errorf(n, "%v", err)
	}
	var tps []string
	if f.m != nil {
		tps = f.m.TypeParams
	}
	return f.c.resolveType(t, typeScope{class: f.owner, lex: f.lex, methodTPs: tps, srcPos: srcPos{f.f, f.f.line(n.GetLocation().StartOffset)}})
}

func isSelfVar(t Type) bool { v, ok := t.(TVar); return ok && v.Name == "Self" }

// firstType is ts[0], or nil when ts is empty.
func firstType(ts []Type) Type {
	if len(ts) == 0 {
		return nil
	}
	return ts[0]
}

// literalName returns the text of a Symbol or String literal.
func literalName(n parser.Node) string {
	switch n := n.(type) {
	case *parser.SymbolNode:
		return n.Unescaped.Value
	case *parser.StringNode:
		return n.Unescaped.Value
	}
	return ""
}

// constPath turns "A::B" into a constant node lookupConst understands.
func constPath(path string) parser.Node {
	parts := strings.Split(strings.TrimPrefix(path, "::"), "::")
	var n parser.Node = &parser.ConstantReadNode{Name: parts[0]}
	for _, p := range parts[1:] {
		name := p
		n = &parser.ConstantPathNode{Parent: n, Name: &name}
	}
	return n
}

// boxedNode is its node's value as an untyped one.
type boxedNode struct{ parser.Node }

func (x *boxedNode) CompactChildNodes() []parser.Node { return []parser.Node{x.Node} }
func (x *boxedNode) ChildNodes() []parser.Node        { return []parser.Node{x.Node} }

// exprNode carries an already generated expression where a node is
// expected (wrapper arguments).
type exprNode struct {
	parser.Node
	e expr
}

func (x *exprNode) GetLocation() parser.Location {
	if x.Node != nil {
		return x.Node.GetLocation() // the source node it was generated from
	}
	return parser.Location{}
}
func (x *exprNode) CompactChildNodes() []parser.Node { return nil } // a leaf: already generated
func (x *exprNode) ChildNodes() []parser.Node        { return nil }

func isSelf(n parser.Node) bool { _, ok := n.(*parser.SelfNode); return ok }

// genRescueModifier compiles `expr rescue fallback`: the fallback's value
// when expr raises a StandardError.
func (f *fctx) genRescueModifier(n *parser.RescueModifierNode, expected Type) expr {
	var e, r expr
	f.probe(func() {
		e = f.genExpr(n.Expression, expected)
		f.rescues++ // `x rescue $!` reads the handled exception (decision 414)
		r = f.genExpr(n.RescueExpression, expected)
		f.rescues--
	})
	typ, ok := join(e.typ, r.typ)
	switch {
	case r.noreturn: // `expr rescue raise(...)`
		typ = e.typ
	case !ok:
		typ = TAny{}
	}
	if isVoid(typ) && !isNil(typ) || isVoid(stripOpt(typ)) && !isNil(stripOpt(typ)) { // `require(x) rescue nil` (drb's auto_load): void or nil, untyped (decision 416)
		typ = TAny{}
	}
	tmp := f.newTmp()
	f.varDecl(tmp, f.c.goType(typ), nil)
	f.exprStmt(goCall("rbBegin", "", funcLit("()")))
	f.indent++
	saved := f.enterBlock()
	f.emitStmt(&ast.DeferStmt{Call: callOf(funcLit("()"))})
	f.emitStmtIn("\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{leaf("r_")}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("recover", "")}}, Cond: &ast.BinaryExpr{X: leaf("r_"), Op: token.NEQ, Y: leaf("nil")}, Body: &ast.BlockStmt{}})
	if readsErrorInfo(&parser.StatementsNode{Body: []parser.Node{n.RescueExpression}}) {
		f.emitStmtIn("\t\t", &ast.AssignStmt{Lhs: []ast.Expr{leaf("r_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("rbCaptureBacktrace", "", leaf("r_"))}})
	}
	f.emitStmtIn("\t\t", &ast.AssignStmt{Lhs: []ast.Expr{leaf("r_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.caught()}})
	f.emitStmtIn("\t\t", &ast.IfStmt{Init: nil, Cond: &ast.UnaryExpr{Op: token.NOT, X: callOf(&ast.IndexExpr{X: ast.NewIdent("rbIsA"), Index: ast.NewIdent("StandardErrorI")}, leaf("r_"))}, Body: &ast.BlockStmt{}})
	f.emitStmtIn("\t\t\t", &ast.ExprStmt{X: goCall("panic", "", leaf("r_"))})
	f.closeBlock()
	f.indent += 2
	if f.errinfoOn() {
		f.pushErrinfo("r_")
	}
	f.rescues++
	r = f.genExpr(n.RescueExpression, typ)
	f.rescues--
	if r.noreturn {
		f.exprStmt(nodeOf(r))
	} else {
		f.assignTo(goExpr(tmp), f.coerce(n, r, typ))
	}
	f.indent -= 2
	f.closeBlock()
	f.closeBlock()
	e = f.genExpr(n.Expression, typ)
	if isVoid(e.typ) && !isNil(e.typ) { // `require(x) rescue nil`: the call runs, its value is nil
		f.emitExprStmt(n, e)
		f.assignTo(goExpr(tmp), leaf("nil"))
	} else {
		f.assignTo(goExpr(tmp), f.coerce(n, e, typ))
	}
	f.leaveBlock(saved)
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: typ}
}

// genRange builds a Range literal directly: generic classes have no class methods.
func (f *fctx) genRange(n *parser.RangeNode, expected Type) expr {
	var want Type
	if et, ok := expected.(TClass); ok && et.C.RubyName == "Range" && len(et.Args) == 1 {
		want = et.Args[0]
	}
	if n = nilEndsOff(n); n.Left == nil && n.Right == nil && want == nil {
		want = TAny{} // `nil..nil` holds no value: a Range of anything where nothing asks for a Range[T]
	}
	var parts []parser.Node
	for _, p := range []parser.Node{n.Left, n.Right} {
		if p != nil {
			parts = append(parts, p)
		}
	}
	var types []Type
	f.probe(func() {
		for _, p := range parts {
			types = append(types, f.genExpr(p, want).typ)
		}
	})
	if isClass(want, "Integer") && !isFloatInfinity(n.Right) && slices.ContainsFunc(types, f.mayNotBeInteger) {
		want = nil // `xs[1..2.5]`: an index reads the ends as they are (rbIndexRange), anything else refuses the Range by its type
	}
	optEnd := f.nilableRangeEnd(n, want, types)
	elem := want
	inf := len(types) == 2 && isClass(types[0], "Integer") && isFloatInfinity(n.Right) && (want == nil || isClass(want, "Integer"))
	switch {
	case inf: // `1..Float::INFINITY` iterates Integers forever, as MRI: an endless Range[Integer] (decision 140)
		elem = types[0]
	case elem == nil:
		elem = f.joinAll(n, types)
	}
	if elem == nil || isVoid(elem) { // an endpoint that raises (decision 363) or has no value
		f.errorf(n, "cannot type this Range: an endpoint has no value")
	}
	t := TClass{C: f.c.classes["Range"], Args: []Type{elem}}
	kv := func(k string, v ast.Expr) ast.Expr { return &ast.KeyValueExpr{Key: id(k), Value: v} }
	var elts []ast.Expr
	if n.Left != nil {
		elts = append(elts, kv("b", f.coerce(n.Left, f.genExpr(n.Left, elem), elem)))
	} else {
		elts = append(elts, kv("beginless", id("true")))
	}
	switch {
	case inf:
		elts = append(elts, kv("endless", id("true")), kv("inf", id("true")))
	case optEnd:
		return f.endlessWhenNil(n, elts, elem, t)
	case n.Right != nil:
		elts = append(elts, kv("e", f.coerce(n.Right, f.genExpr(n.Right, elem), elem)))
	default:
		elts = append(elts, kv("endless", id("true")))
	}
	x := f.rangeLit(t, elts, n.IsEXCLUDE_END())
	if holdsNil(elem) && slices.ContainsFunc(types, holdsNil) {
		x = goCall("rbRangeEnds", "", x)
	}
	return expr{x: x, typ: t}
}

// mayNotBeInteger: a range's end of type t is another number, or only the run knows what it is.
func (f *fctx) mayNotBeInteger(t Type) bool {
	return isAny(t) && !f.lenient() || !isClass(t, "Integer") && numLevel(classOf(t)) >= 0
}

// rangeLit is (&Range[E]{elts}), with excl last.
func (f *fctx) rangeLit(t TClass, elts []ast.Expr, excl bool) ast.Expr {
	if excl {
		elts = append(elts, &ast.KeyValueExpr{Key: id("excl"), Value: id("true")})
	}
	lit := &ast.CompositeLit{Type: typeX(strings.TrimPrefix(f.c.goType(t), "*")), Elts: elts}
	return &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: lit}}
}

// nilEndsOff: a literal nil end is no end, as MRI's `1..nil` is `1..` and `nil..nil` beginless and endless.
func nilEndsOff(n *parser.RangeNode) *parser.RangeNode {
	_, l := n.Left.(*parser.NilNode)
	_, r := n.Right.(*parser.NilNode)
	if !l && !r {
		return n
	}
	c := *n
	if l {
		c.Left = nil
	}
	if r {
		c.Right = nil
	}
	return &c
}

// nilableRangeEnd: in gem code, `a...b` whose b may be nil is endless when it is, as MRI's Range.new(a, nil) (prism's
// `source.byteslice(start_offset...end_offset)`; decision 496). It narrows types[1] to the value's own type.
func (f *fctx) nilableRangeEnd(n *parser.RangeNode, want Type, types []Type) bool {
	if !f.lenient() || n.Left == nil || n.Right == nil {
		return false
	}
	rt := f.probeType(n.Right, nil)
	switch {
	case isOpt(rt) && !isAny(stripOpt(rt)) && (want == nil || typeEq(want, stripOpt(rt))):
		types[1] = stripOpt(rt)
		return true
	case isAny(rt) && want != nil && !isAny(want): // an untyped end where the callee wants a Range[T]: T or nil
		return true
	}
	return false
}

// endlessWhenNil finishes genRange's code (open at its fields) for a nilableRangeEnd: the end set when b is not nil.
func (f *fctx) endlessWhenNil(n *parser.RangeNode, elts []ast.Expr, elem Type, t TClass) expr {
	e := f.genExpr(n.Right, nil)
	tmp, r := f.newTmp(), f.newTmp()
	f.define(goExpr(tmp), f.materialize(e))
	f.define(goExpr(r), f.rangeLit(t, elts, n.IsEXCLUDE_END()))
	f.openIf(nil, optNotNil(goExpr(tmp), e.typ))
	val := expr{x: goExpr(tmp), typ: e.typ}
	if isOpt(e.typ) {
		val = withDeref(goExpr(tmp), e.typ, expr{typ: stripOpt(e.typ)})
	}
	f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{selX(goExpr(r), "e")}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n.Right, val, elem)}})
	f.elseBlock()
	f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{selX(goExpr(r), "endless")}, Tok: token.ASSIGN, Rhs: []ast.Expr{leaf("true")}})
	f.closeBlock()
	return expr{x: goExpr(r), typ: t}
}

// mentionsSelf reports whether t holds the Self type variable; no union does (resolveType refuses it).
func mentionsSelf(t Type) bool {
	return typeHolds(t, inProcs, func(t Type) bool { v, ok := t.(TVar); return ok && v.Name == "Self" })
}

// probing reports a dry-run generation (probe), whose output is discarded.
func (f *fctx) probing() bool { return f.probeDepth > 0 }

// rangeHead opens a range over an iterator; one yielding no values binds none (`for range seq`).
func rangeHead(vars, call string) string {
	if strings.TrimSpace(vars) == "" {
		return "for range " + call + " {"
	}
	return "for " + vars + " := range " + call + " {"
}

// defaultsFile is where m's parameter defaults are written: a synthesized `new`'s are its initialize's.
func defaultsFile(m *Method) *File {
	if m.Kind == kindSynth && m.Name == "new" && m.Owner != nil && m.Owner.metaOf != nil {
		if init := m.Owner.metaOf.lookup("initialize"); init != nil && init.M.File != nil {
			return init.M.File
		}
	}
	return m.File
}

// isTypeVar is a type parameter other than Self (a Hash subclass's untyped V).
func isTypeVar(t Type) bool {
	v, ok := t.(TVar)
	return ok && v.Name != "Self"
}

// genParens is `(x)`, `()` (nil) and `(a; b)` (a begin's statements, decision 364).
func (f *fctx) genParens(n *parser.ParenthesesNode, expected Type) expr {
	st, ok := n.Body.(*parser.StatementsNode)
	if n.Body == nil || ok && st == nil { // `()` is nil (decision 364)
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}
	}
	if ok && len(st.Body) > 1 { // `(a; b)`: a begin's statements, its value the last
		return f.genExpr(f.c.rewrite(n, func() parser.Node { return &parser.BeginNode{Location: n.Location, Statements: st} }), expected)
	}
	if !ok || len(st.Body) != 1 {
		f.errorf(n, "parenthesised statement lists are not supported")
	}
	e := f.genExpr(st.Body[0], expected)
	if !isNilIdent(e.x) { // `x = (h.default = nil)`: Go has no parenthesized nil to assign
		e.x = &ast.ParenExpr{X: xOf(e)}
	}
	return e
}
