package compiler

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// procParam is one entry of Proc#parameters: its kind and name ("" for an unnamed destructuring one).
type procParam struct {
	kind, name string
	required   bool // a leading or trailing positional name, which a proc reports as :opt
}

// procLiteralParams is a receiver that is a Proc literal: whether it is a lambda, and its parameter list node.
func procLiteralParams(n parser.Node) (lambda bool, params parser.Node, ok bool) {
	switch r := n.(type) {
	case *parser.LambdaNode:
		return true, r.Parameters, true
	case *parser.CallNode:
		b, isBlock := r.Block.(*parser.BlockNode)
		named := r.Receiver == nil && (r.Name == "proc" || r.Name == "lambda") || r.Name == "new" && isTopConst(r.Receiver, "Proc")
		if !isBlock || r.Arguments != nil || !named {
			return false, nil, false
		}
		return r.Name == "lambda", b.Parameters, true
	}
	return false, nil, false
}

// procParams is MRI's Proc#parameters for a literal's parameter list.
func procParams(lambda bool, params parser.Node, moved map[*parser.BlockParametersNode]int) []procParam {
	req := map[bool]string{true: "req", false: "opt"}[lambda]
	var out []procParam
	switch p := params.(type) {
	case *parser.NumberedParametersNode:
		for i := range int(p.Maximum) {
			out = append(out, procParam{req, "_" + strconv.Itoa(i+1), true})
		}
		return out
	case *parser.ItParametersNode:
		return []procParam{{req, "", true}}
	case *parser.BlockParametersNode:
		if p.Parameters == nil {
			return nil
		}
		ps := p.Parameters
		named := func(kind string, nodes []parser.Node, required bool) {
			for _, x := range nodes {
				name := ""
				switch v := x.(type) {
				case *parser.RequiredParameterNode:
					name = v.Name
				case *parser.OptionalParameterNode:
					name = v.Name
				}
				out = append(out, procParam{kind, name, required})
			}
		}
		k := len(ps.Requireds) - moved[p] // the last moved ones were `|x = 1|`
		named(req, ps.Requireds[:k], true)
		named("opt", ps.Requireds[k:], false)
		named("opt", ps.Optionals, false)
		if r, ok := ps.Rest.(*parser.RestParameterNode); ok {
			out = append(out, procParam{kind: "rest", name: derefName(r.Name, "*")})
		}
		named(req, ps.Posts, true)
		for _, k := range ps.Keywords { // the required ones first, as MRI lists them
			if v, ok := k.(*parser.RequiredKeywordParameterNode); ok {
				out = append(out, procParam{kind: "keyreq", name: v.Name})
			}
		}
		for _, k := range ps.Keywords {
			if v, ok := k.(*parser.OptionalKeywordParameterNode); ok {
				out = append(out, procParam{kind: "key", name: v.Name})
			}
		}
		switch v := ps.KeywordRest.(type) {
		case *parser.KeywordRestParameterNode:
			out = append(out, procParam{kind: "keyrest", name: derefName(v.Name, "**")})
		case *parser.NoKeywordsParameterNode:
			out = append(out, procParam{kind: "nokey"})
		}
		if ps.Block != nil {
			out = append(out, procParam{kind: "block", name: derefName(amperParam(ps).Name, "&")})
		}
	}
	return out
}

func derefName(p *string, anon string) string {
	if p == nil {
		return anon
	}
	return *p
}

// procArity is MRI's Proc#arity from its parameters: a lambda's optional ones make it -(required+1), a proc's only a rest does.
func procArity(lambda bool, ps []procParam) int {
	req, opt, rest, keyreq, key := 0, false, false, false, false
	for _, p := range ps {
		switch p.kind {
		case "req":
			req++
		case "opt":
			if p.required {
				req++ // a proc's leading names count, though they are optional
			} else {
				opt = true
			}
		case "rest":
			rest = true
		case "keyreq":
			keyreq = true
		case "key":
			key = true
		}
	}
	if keyreq {
		req++
	}
	if rest || lambda && (opt || key && !keyreq) {
		return -(req + 1)
	}
	return req
}

// procLit is a Proc literal as its source names it: a lambda or a proc, and its parameters.
type procLit struct {
	lambda bool
	params []procParam
	shared bool // a value of its type may be another literal's: the parameters are not known
	mixed  bool // and one of a proc and a lambda: how a call binds is known when it runs
}

// procLit is the literal a Proc of type t is from, when it is only one or they are alike.
func (f *fctx) procLit(t TFunc) (procLit, bool) {
	l, ok := f.c.procLits[t.Src]
	l.shared = l.shared || t.Shared
	l.mixed = l.mixed || t.Lits == kindProc|kindLambda
	return l, ok
}

// noteProcInto records that a slot of type to, typed from one Proc literal, takes a value of another's.
func (c *Compiler) noteProcInto(from, to Type) {
	if a, ok := from.(TFunc); ok {
		if b, ok := stripOpt(to).(TFunc); ok {
			c.noteProcPair(a.Src, b.Src)
		}
	}
}

// noteProcPair records that a value may be either literal's Proc.
func (c *Compiler) noteProcPair(a, b lambdaSrc) {
	x, ok1 := c.procLits[a]
	y, ok2 := c.procLits[b]
	if a == b || !ok1 || !ok2 {
		return
	}
	mixed := x.mixed || y.mixed || x.lambda != y.lambda
	x.shared, y.shared, x.mixed, y.mixed = true, true, mixed, mixed
	c.procLits[a], c.procLits[b] = x, y
}

// noteProcLit records ft, literal n's type, for what a Proc answers by its literal: a proc, not a lambda, drops extra
// arguments and binds nil to missing ones, called where the literal is known (procInvoke) and dynamically by its Go type.
func (f *fctx) noteProcLit(n parser.Node, ft TFunc) procKind {
	lambda, params, ok := procLiteralParams(n)
	if f.c.procLits == nil {
		f.c.procKinds, f.c.procLits = map[string]procKind{}, map[lambdaSrc]procLit{}
	}
	kind := kindProc
	if lambda || !ok {
		kind = kindLambda
	}
	f.c.procKinds[f.c.goType(ft)] |= kind
	if ft.Src == "" || !ok {
		return kind
	}
	if o := f.f.procArgsOrig[asBlockParams(params)]; o != nil {
		params = o
	}
	was := f.c.procLits[ft.Src]
	f.c.procLits[ft.Src] = procLit{lambda: lambda, params: procParams(lambda, params, f.f.movedOpts), shared: was.shared, mixed: was.mixed}
	return kind
}

// procKind is which literals make Procs of one Go type.
type procKind uint8

const (
	kindProc procKind = 1 << iota
	kindLambda
)

// genProcInfo is `lambda?`, `arity` or `parameters` on a Proc literal: answered from its source, unbuilt (decision 364).
func (f *fctx) genProcInfo(n *parser.CallNode) (expr, bool) {
	if n.Receiver == nil || n.Block != nil || !procInfoNames[n.Name] {
		return expr{}, false
	}
	as, forced := parametersAs(n)
	if n.Arguments != nil && !forced {
		return expr{}, false
	}
	if n.Arguments == nil && f.m != nil && f.c.asksOwnBlock(f.m) && f.isBlockParam(n.Receiver) {
		return f.ownBlockInfo(n), true
	}
	if n.Name == "lambda?" {
		return f.genLambdaQ(n)
	}
	lambda, params, ok := procLiteralParams(n.Receiver)
	if !ok {
		return expr{}, false
	}
	if o := f.f.procArgsOrig[asBlockParams(params)]; o != nil {
		params = o
	}
	if forced {
		lambda = as
	}
	return f.procInfo(n, n.Name, lambda, procParams(lambda, params, f.f.movedOpts)), true
}

// procInfo is name (`lambda?`, `arity` or `parameters`) of a Proc whose literal has the parameters ps.
func (f *fctx) procInfo(n parser.Node, name string, lambda bool, ps []procParam) expr {
	switch name {
	case "lambda?":
		return expr{x: goExpr(strconv.FormatBool(lambda)), typ: f.cls("Boolean"), lit: true}
	case "arity":
		return expr{x: intLit(strconv.Itoa(procArity(lambda, ps))), typ: f.cls("Integer"), lit: true}
	}
	loc := n.GetLocation()
	sym := func(s string) parser.Node {
		return &parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: s}}
	}
	rows := make([]parser.Node, len(ps))
	for i, p := range ps {
		row := []parser.Node{sym(p.kind)}
		if p.name != "" {
			row = append(row, sym(p.name))
		}
		rows[i] = &parser.ArrayNode{Location: loc, Elements: row}
	}
	arr := f.c.classes["Array"]
	want := TClass{C: arr, Args: []Type{TClass{C: arr, Args: []Type{f.cls("Symbol")}}}}
	return f.genExpr(f.c.rewrite(n, func() parser.Node { return &parser.ArrayNode{Location: loc, Elements: rows} }), want)
}

func asBlockParams(n parser.Node) *parser.BlockParametersNode {
	bp, _ := n.(*parser.BlockParametersNode)
	return bp
}

// genLambdaQ is `lambda?` where the source tells which literal the Proc is: a Go func does not carry it, and answers true
// (procCall). A literal goes unbuilt.
func (f *fctx) genLambdaQ(n *parser.CallNode) (expr, bool) {
	yes, ok := f.lambdaKind(n.Receiver)
	if !ok {
		return expr{}, false
	}
	_, local := n.Receiver.(*parser.LocalVariableReadNode)
	if _, _, lit := procLiteralParams(n.Receiver); !lit && !local {
		f.discard(f.genExpr(n.Receiver, nil))
	}
	return expr{x: goExpr(strconv.FormatBool(yes)), typ: f.cls("Boolean"), lit: true}, true
}

// lambdaKind is whether the Proc n answers is a lambda, where its source says.
func (f *fctx) lambdaKind(n parser.Node) (lambda, ok bool) {
	if n == nil {
		return false, false
	}
	switch n.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		if _, k := f.c.lookupConst(f.f, n, f.lex); k != nil && k.first == nil && len(k.rewrites) == 0 {
			return literalKind(k.Value, nil)
		}
		return false, false
	}
	src := f.f
	if src.procLocals == nil {
		src.procLocals = map[parser.Node]bool{}
		for { // a local that holds another one takes another round
			seen := len(src.procLocals)
			for _, want := range []bool{false, true} {
				for read := range localsHolding(src.Root, func(v parser.Node) bool {
					kind, known := literalKind(v, src.procLocals)
					return known && kind == want
				}) {
					src.procLocals[read] = want
				}
			}
			if len(src.procLocals) == seen {
				break
			}
		}
	}
	return literalKind(n, src.procLocals)
}

// literalKind is lambdaKind given the reads of locals known to hold a Proc of one kind.
func literalKind(n parser.Node, locals map[parser.Node]bool) (lambda, ok bool) {
	if lambda, _, lit := procLiteralParams(n); lit {
		return lambda, true
	}
	switch n := n.(type) {
	case *parser.SymbolNode:
		return true, true
	case *parser.LocalVariableReadNode:
		lambda, ok = locals[n]
		return lambda, ok
	case *parser.ParenthesesNode:
		if body, isBody := n.Body.(*parser.StatementsNode); isBody && len(body.Body) == 1 {
			return literalKind(body.Body[0], locals)
		}
	case *parser.CallNode:
		if b, made := n.Block.(*parser.BlockArgumentNode); made && n.Arguments == nil && (n.Receiver == nil && n.Name == "proc" || n.Name == "new" && isTopConst(n.Receiver, "Proc")) {
			return literalKind(b.Expression, locals) // the very Proc
		}
		switch n.Name {
		case "<<": // a composition is what its first called Proc is
			if args := callArgs(n); len(args) == 1 {
				return literalKind(args[0], locals)
			}
		case ">>", "curry", "freeze", "dup", "clone", "itself", "to_proc": // the receiver's kind
			if n.Receiver != nil && n.Block == nil {
				return literalKind(n.Receiver, locals)
			}
		}
	}
	return false, false
}

// lambdaGuess is `lambda?` where no literal is in sight (genLambdaQ): a Go func does not say what made it. A method's own
// &block is a block at nearly every call, so not a lambda; any other Proc is taken for one, as it checks its arguments
// like one (decision 47).
func (f *fctx) lambdaGuess(n parser.Node) expr {
	own := false
	if call, ok := n.(*parser.CallNode); ok && f.m != nil && f.m.Node != nil {
		read, _ := call.Receiver.(*parser.LocalVariableReadNode)
		own = readsOwnBlock(f.m.Node, call.Receiver) && !anyNode(f.m.Node.Body, func(x parser.Node) bool {
			name, _, write := localUse(x)
			return write && name == read.Name
		})
	}
	if !f.f.isPrelude() && !f.lenient() {
		f.c.warn(f.f, n, "lambda? cannot see which literal made this Proc: it answers %t (decision 47)", !own)
	}
	return expr{x: goExpr(strconv.FormatBool(!own)), typ: f.cls("Boolean"), lit: true}
}

var procInfoNames = map[string]bool{"lambda?": true, "arity": true, "parameters": true}

// parametersAs is the bool of `parameters(lambda: true)`.
func parametersAs(n *parser.CallNode) (lambda, ok bool) {
	args := callArgs(n)
	if n.Name != "parameters" || len(args) != 1 {
		return false, false
	}
	kw, ok := args[0].(*parser.KeywordHashNode)
	if !ok || len(kw.Elements) != 1 {
		return false, false
	}
	a, ok := kw.Elements[0].(*parser.AssocNode)
	if !ok || kwSymName(a.Key) != "lambda" {
		return false, false
	}
	switch a.Value.(type) {
	case *parser.TrueNode:
		return true, true
	case *parser.FalseNode:
		return false, true
	}
	return false, false
}

// asksOwnBlock reports a def of the program or a gem that asks its own &blk what literal made it, or hands it to one that
// does: their calls pass that along (informedBlock), since a Go func does not say (decision 641).
func (c *Compiler) asksOwnBlock(m *Method) bool {
	if c.blockAskers == nil {
		c.blockAskers = c.findBlockAskers()
	}
	if len(c.blockAskers) > 0 && m.Name == "new" && m.Node == nil && m.Owner != nil && m.Owner.metaOf != nil { // a class object's new
		if init := m.Owner.metaOf.lookup("initialize"); init != nil {
			m = init.M
		}
	}
	return len(c.blockAskers) > 0 && m.Node != nil && !m.Iterator && c.blockAskers[m.Node]
}

func (c *Compiler) findBlockAskers() map[*parser.DefNode]bool {
	askers, handsOn := map[*parser.DefNode]bool{}, map[*parser.DefNode][]string{}
	names := map[string]bool{}
	look := func(m *Method) {
		if m.Node == nil || m.Node.Body == nil || m.BlockParam == "" || m.File == nil || m.File.isPrelude() {
			return
		}
		anyNode(m.Node.Body, func(x parser.Node) bool {
			call, ok := x.(*parser.CallNode)
			if !ok {
				return false
			}
			if procInfoNames[call.Name] && call.Arguments == nil && readsOwnBlock(m.Node, call.Receiver) {
				askers[m.Node] = true
			}
			if b, ok := call.Block.(*parser.BlockArgumentNode); ok && readsOwnBlock(m.Node, b.Expression) {
				handsOn[m.Node] = append(handsOn[m.Node], call.Name)
			}
			return false
		})
	}
	for _, m := range c.topDefs {
		look(m)
	}
	for _, cls := range c.classList {
		for _, m := range cls.MethodList {
			look(m)
		}
		if cls.meta != nil {
			for _, m := range cls.meta.MethodList {
				look(m)
			}
		}
	}
	add := func(n *parser.DefNode) {
		name := n.Name
		if name == "initialize" {
			name = "new"
		}
		askers[n], names[name] = true, true
	}
	for n := range askers {
		add(n)
	}
	for more := len(names) > 0; more; {
		more = false
		for n, calls := range handsOn {
			if !askers[n] && slices.ContainsFunc(calls, func(name string) bool { return names[name] }) {
				add(n)
				more = true
			}
		}
	}
	return askers
}

// informedBlock is the block argument fn, leaving what its source says for the method about to run.
func (f *fctx) informedBlock(block parser.Node, fn ast.Expr) ast.Expr {
	var lit procLit
	switch b := block.(type) {
	case *parser.BlockNode:
		params := b.Parameters
		if o := f.f.procArgsOrig[asBlockParams(params)]; o != nil {
			params = o
		}
		lit.params = procParams(false, params, f.f.movedOpts)
	case *parser.BlockArgumentNode:
		switch x := b.Expression.(type) {
		case *parser.SymbolNode:
			lit = procLit{lambda: true, params: []procParam{{"req", "", true}, {kind: "rest"}}}
		default:
			if f.m != nil && f.c.asksOwnBlock(f.m) && f.isBlockParam(x) {
				return goCall("rbBlockInfoPass", "", fn, leaf("blkInfo_"))
			}
			if lambda, params, ok := procLiteralParams(x); ok {
				if o := f.f.procArgsOrig[asBlockParams(params)]; o != nil {
					params = o
				}
				lit = procLit{lambda: lambda, params: procParams(lambda, params, f.f.movedOpts)}
				break
			}
			var t Type
			f.probe(func() { t = f.genExpr(x, nil).typ })
			ft, ok := stripOpt(t).(TFunc)
			if !ok {
				return fn
			}
			if lit, ok = f.procLit(ft); !ok || lit.shared {
				return fn
			}
		}
	}
	rows := make([]ast.Expr, len(lit.params))
	for i, p := range lit.params {
		rows[i] = &ast.CompositeLit{Elts: []ast.Expr{strLit(p.kind), strLit(p.name)}}
	}
	return goCall("rbBlockInfoPass", "", fn, &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: ast.NewIdent("rbBlockInfo"), Elts: []ast.Expr{
		infoField("lambda", ast.NewIdent(strconv.FormatBool(lit.lambda))),
		infoField("arity", intLit(strconv.Itoa(procArity(lit.lambda, lit.params)))),
		infoField("params", &ast.CompositeLit{Type: goExpr("[][2]string"), Elts: rows}),
	}}})
}

// ownBlockInfo is `blk.arity` and its like in a def whose calls say what they passed.
func (f *fctx) ownBlockInfo(n *parser.CallNode) expr {
	if f.m.Block.Optional { // nil's NoMethodError
		if e := f.genExpr(n.Receiver, nil); isOpt(e.typ) {
			f.discard(f.nilGuard(n, e, n.Name))
		}
	}
	info := ast.NewIdent("blkInfo_")
	switch n.Name {
	case "lambda?":
		return expr{x: methodCall(info, "isLambda"), typ: f.cls("Boolean")}
	case "arity":
		return expr{x: methodCall(info, "arityOf"), typ: f.cls("Integer")}
	}
	arr := f.c.classes["Array"]
	return expr{x: methodCall(info, "parameters"), typ: TClass{C: arr, Args: []Type{TClass{C: arr, Args: []Type{f.cls("Symbol")}}}}}
}

func infoField(name string, v ast.Expr) ast.Expr {
	return &ast.KeyValueExpr{Key: ast.NewIdent(name), Value: v}
}

// takeBlockInfo binds what informedBlock left for m's body.
func (f *fctx) takeBlockInfo(m *Method) {
	if f.c.asksOwnBlock(m) {
		f.define(leaf("blkInfo_"), goCall("rbBlockInfoTake", ""))
		f.discardStmt(leaf("blkInfo_"))
	}
}
