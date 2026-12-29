package compiler

import (
	"fmt"
	"go/ast"
	"go/printer"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// leaf is Go text held as a node until its expression is built natively (stage 3 of decision 587).
func leaf(code string) *ast.Ident {
	if x := sharedIdents[code]; x != nil {
		return x
	}
	return &ast.Ident{Name: code}
}

// sharedIdents is one node for each name codegen writes most: nothing writes to a built ident (the output stage places a copy), so its uses can share it.
var sharedIdents = func() map[string]*ast.Ident {
	m := map[string]*ast.Ident{}
	for _, s := range []string{"len", "rbArity", "args", "self", "nil", "true", "false", "ok", "any", "panic", "Ref", "String", "Integer", "Symbol", "Float", "Opt", "OptOf", "Boolean", "bool", "rbGet", "rbPtrAny", "rbOptOf", "ToS", "rbAs", "rbAsInt", "rbArg", "recv", "blk_", "blk", "_", "r_", "kwh", "rbDyn_kw", "rbKwSplat", "append"} {
		m[s] = &ast.Ident{Name: s}
	}
	return m
}()

// leaves is each text as a leaf.
func leaves(codes ...string) []ast.Expr {
	xs := make([]ast.Expr, len(codes))
	for i, c := range codes {
		xs[i] = leaf(c)
	}
	return xs
}

// goCall is name[targs](args...), targs "" or the rendered "[A, B]" typeArgs gives.
func goCall(name, targs string, args ...ast.Expr) *ast.CallExpr {
	var fun ast.Expr = leaf(name)
	if t, ok := strings.CutPrefix(targs, "["); ok {
		fun = &ast.IndexExpr{X: fun, Index: leaf(strings.TrimSuffix(t, "]"))}
	}
	return newCall(fun, args)
}

// freeCall is name[targs](recv, args), args the rendered argument list.
func freeCall(name, targs, recv, args string) *ast.CallExpr {
	return freeCallN(name, targs, leaf(recv), argLeaves(args))
}

// freeCallN is freeCall with the receiver and each argument a node.
func freeCallN(name, targs string, recv ast.Expr, args []ast.Expr) *ast.CallExpr {
	var buf [4]ast.Expr // goCall copies the list, so a short one needs no allocation
	return goCall(name, targs, append(append(buf[:0], recv), args...)...)
}

// argsCall appends argNames' list to call, a name each, spreading a trailing "x...": one leaf for the list would send the declaration back to the parser.
func argsCall(call *ast.CallExpr, names string) *ast.CallExpr {
	if names == "" {
		return call
	}
	for _, a := range strings.Split(names, ", ") {
		if r, ok := strings.CutSuffix(a, "..."); ok {
			a = r
			call.Ellipsis = 1
		}
		call.Args = append(call.Args, ast.Expr(leaf(a)))
	}
	return call
}

// argLeaves is a rendered argument list as one leaf, none when empty.
func argLeaves(args string) []ast.Expr {
	if args == "" {
		return nil
	}
	return []ast.Expr{leaf(args)}
}

// renderAll is each node's text.
func renderAll(xs []ast.Expr) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = goRender(x)
	}
	return out
}

// methodCall is recv.name(args...).
func methodCall(recv ast.Expr, name string, args ...ast.Expr) *ast.CallExpr {
	return newCall(&ast.SelectorExpr{X: recv, Sel: leaf(name)}, args)
}

// callee is the function a call names, the generic one without its type arguments.
func callee(x ast.Expr) (*ast.Ident, bool) {
	c, ok := x.(*ast.CallExpr)
	if !ok {
		return nil, false
	}
	fun := c.Fun
	if ix, ok := fun.(*ast.IndexExpr); ok {
		fun = ix.X
	}
	id, ok := fun.(*ast.Ident)
	return id, ok
}

// renamed is the generic call x (name[T](args)) calling to instead; false when x calls no generic func named from.
func renamed(x ast.Expr, from, to string) (ast.Expr, bool) {
	c, ok := x.(*ast.CallExpr)
	if !ok {
		return x, false
	}
	ix, ok := c.Fun.(*ast.IndexExpr)
	if id, isID := callee(x); !ok || !isID || id.Name != from {
		return x, false
	}
	return &ast.CallExpr{Fun: &ast.IndexExpr{X: leaf(to), Index: ix.Index}, Args: c.Args}, true
}

// goRenderStmt is a statement built by emitStmt's helpers as Go text.
func goRenderStmt(s ast.Stmt) string {
	return string(renderStmt(make([]byte, 0, 64), s))
}

// renderList writes xs joined by ", ".
func renderList(b []byte, xs []ast.Expr) []byte {
	for i, x := range xs {
		if i > 0 {
			b = append(b, ", "...)
		}
		b = render(b, x)
	}
	return b
}

func renderStmt(b []byte, s ast.Stmt) []byte {
	switch s := s.(type) {
	case *ast.AssignStmt:
		b = renderList(b, s.Lhs)
		b = append(b, ' ')
		b = append(b, s.Tok.String()...)
		b = append(b, ' ')
		b = renderList(b, s.Rhs)
	case *ast.ReturnStmt:
		b = append(b, "return"...)
		if len(s.Results) > 0 {
			b = append(b, ' ')
			b = renderList(b, s.Results)
		}
	case *ast.ExprStmt:
		b = render(b, s.X)
	case *ast.IncDecStmt:
		b = render(b, s.X)
		b = append(b, s.Tok.String()...)
	case *ast.BranchStmt:
		b = append(b, s.Tok.String()...)
		if s.Label != nil {
			b = append(b, ' ')
			b = append(b, s.Label.Name...)
		}
	case *ast.DeferStmt:
		b = append(b, "defer "...)
		b = render(b, s.Call)
	case *ast.GoStmt:
		b = append(b, "go "...)
		b = render(b, s.Call)
	case *ast.DeclStmt:
		spec := s.Decl.(*ast.GenDecl).Specs[0].(*ast.ValueSpec)
		b = append(b, "var "...)
		for i, n := range spec.Names {
			if i > 0 {
				b = append(b, ", "...)
			}
			b = append(b, n.Name...)
		}
		if spec.Type != nil {
			b = append(b, ' ')
			b = render(b, spec.Type)
		}
		if len(spec.Values) > 0 {
			b = append(b, " = "...)
			b = renderList(b, spec.Values)
		}
	case *ast.IfStmt:
		b = append(b, "if "...)
		b = renderInit(b, s.Init)
		b = render(b, s.Cond)
		b = append(b, " {"...)
	case *ast.SwitchStmt:
		b = append(b, "switch "...)
		b = renderInit(b, s.Init)
		if s.Tag != nil {
			b = render(b, s.Tag)
			b = append(b, ' ')
		}
		b = append(b, '{')
	case *ast.TypeSwitchStmt:
		b = append(b, "switch "...)
		b = renderStmt(b, s.Assign)
		b = append(b, " {"...)
	case *ast.ForStmt, *ast.RangeStmt:
		b = renderLoop(b, s)
	case *ast.BlockStmt:
		b = append(b, '{')
	case *ast.LabeledStmt:
		b = append(b, s.Label.Name...)
		b = append(b, ':')
	case *ast.CaseClause:
		if s.List == nil {
			b = append(b, "default:"...)
		} else {
			b = append(b, "case "...)
			b = renderList(b, s.List)
			b = append(b, ':')
		}
	case *commentStmt:
		b = append(b, s.text...)
	case *notedStmt:
		b = renderStmt(b, s.Stmt)
		b = append(b, " // "...)
		b = append(b, s.note...)
	case *leadStmt:
		for _, l := range s.lead {
			b = append(b, l...)
			b = append(b, '\n')
		}
		b = renderStmt(b, s.Stmt)
	default:
		panic("rugaroo: goRenderStmt: no text for " + fmt.Sprintf("%T", s))
	}
	return b
}

// renderNested writes a statement inside a one-line func literal: renderStmt stops at a block's opening brace, and this goes on through its body.
func renderNested(b []byte, s ast.Stmt) []byte {
	b = renderStmt(b, s)
	switch s := s.(type) {
	case *ast.IfStmt:
		b = renderNestedBody(b, s.Body.List, true)
		if s.Else != nil {
			b = append(b, " else "...)
			b = renderNested(b, s.Else)
		}
	case *ast.BlockStmt:
		b = renderNestedBody(b, s.List, true)
	case *ast.SwitchStmt:
		b = renderNestedBody(b, s.Body.List, true)
	case *ast.TypeSwitchStmt:
		b = renderNestedBody(b, s.Body.List, true)
	case *ast.ForStmt:
		b = renderNestedBody(b, s.Body.List, true)
	case *ast.RangeStmt:
		b = renderNestedBody(b, s.Body.List, true)
	case *ast.CaseClause:
		b = renderNestedBody(b, s.Body, false)
	case *ast.LabeledStmt:
		b = append(b, ' ')
		b = renderNested(b, s.Stmt)
	}
	return b
}

// renderNestedBody writes a block's statements after its header on the same line; closed: and its " }".
func renderNestedBody(b []byte, list []ast.Stmt, closed bool) []byte {
	if len(list) == 0 {
		return append(b, '}')
	}
	for i, st := range list {
		if i == 0 {
			b = append(b, ' ')
		} else {
			b = append(b, "; "...)
		}
		b = renderNested(b, st)
	}
	if closed {
		b = append(b, " }"...)
	}
	return b
}

// renderLines writes a block literal's statements, one per line, nested blocks opened out.
func renderLines(b []byte, list []ast.Stmt) []byte {
	for _, s := range list {
		b = renderMulti(b, s)
		b = append(b, '\n')
	}
	return b
}

func renderMulti(b []byte, s ast.Stmt) []byte {
	b = renderStmt(b, s)
	switch s := s.(type) {
	case *ast.IfStmt:
		b = renderBlock(b, s.Body.List)
		if s.Else != nil {
			b = append(b, " else "...)
			b = renderMulti(b, s.Else)
		}
	case *ast.BlockStmt:
		b = renderBlock(b, s.List)
	case *ast.SwitchStmt:
		b = renderBlock(b, s.Body.List)
	case *ast.TypeSwitchStmt:
		b = renderBlock(b, s.Body.List)
	case *ast.ForStmt:
		b = renderBlock(b, s.Body.List)
	case *ast.RangeStmt:
		b = renderBlock(b, s.Body.List)
	case *ast.CaseClause:
		for _, st := range s.Body {
			b = append(b, '\n')
			b = renderMulti(b, st)
		}
	case *ast.LabeledStmt:
		b = append(b, '\n')
		b = renderMulti(b, s.Stmt)
	}
	return b
}

func renderBlock(b []byte, list []ast.Stmt) []byte {
	return append(renderLines(append(b, '\n'), list), '}')
}

// renderLoop writes a for or range header through its opening brace.
func renderLoop(b []byte, s ast.Stmt) []byte {
	switch s := s.(type) {
	case *ast.ForStmt:
		b = append(b, "for "...)
		switch {
		case s.Init != nil || s.Post != nil:
			if s.Init != nil {
				b = renderStmt(b, s.Init)
			}
			b = append(b, "; "...)
			if s.Cond != nil {
				b = render(b, s.Cond)
			}
			b = append(b, "; "...)
			if s.Post != nil {
				b = renderStmt(b, s.Post)
			}
			b = append(b, ' ')
		case s.Cond != nil:
			b = render(b, s.Cond)
			b = append(b, ' ')
		}
		b = append(b, '{')
	case *ast.RangeStmt:
		b = append(b, "for "...)
		if s.Key != nil {
			b = render(b, s.Key)
			if s.Value != nil {
				b = append(b, ", "...)
				b = render(b, s.Value)
			}
			b = append(b, ' ')
			b = append(b, s.Tok.String()...)
			b = append(b, ' ')
		}
		b = append(b, "range "...)
		b = render(b, s.X)
		b = append(b, " {"...)
	}
	return b
}

// renderInit writes an if or switch header's init statement and its "; ", nothing without one.
func renderInit(b []byte, s ast.Stmt) []byte {
	if s != nil {
		b = renderStmt(b, s)
		b = append(b, "; "...)
	}
	return b
}

// goRender is x as Go text: text leaves as they are, so a tree of goCall and leaves renders as the concatenation it replaced.
func goRender(x ast.Expr) string {
	return string(render(make([]byte, 0, 64), x))
}

func render(b []byte, x ast.Expr) []byte {
	switch x := x.(type) {
	case *ast.Ident:
		b = append(b, x.Name...)
	case *ast.CallExpr:
		b = render(b, x.Fun)
		b = append(b, '(')
		for i, a := range x.Args {
			if i > 0 {
				b = append(b, ", "...)
			}
			b = render(b, a)
		}
		if x.Ellipsis.IsValid() {
			b = append(b, "..."...)
		}
		b = append(b, ')')
	case *ast.BasicLit:
		b = append(b, x.Value...)
	case *ast.UnaryExpr:
		b = append(b, x.Op.String()...)
		b = render(b, x.X)
	case *ast.SelectorExpr:
		b = render(b, x.X)
		b = append(b, '.')
		b = append(b, x.Sel.Name...)
	case *ast.ParenExpr:
		b = append(b, '(')
		b = render(b, x.X)
		b = append(b, ')')
	case *ast.StarExpr:
		b = append(b, '*')
		b = render(b, x.X)
	case *ast.TypeAssertExpr:
		b = render(b, x.X)
		b = append(b, ".("...)
		if x.Type == nil {
			b = append(b, "type"...)
		} else {
			b = render(b, x.Type)
		}
		b = append(b, ')')
	case *ast.IndexExpr:
		b = render(b, x.X)
		b = append(b, '[')
		b = render(b, x.Index)
		b = append(b, ']')
	case *ast.BinaryExpr:
		b = render(b, x.X)
		b = append(b, ' ')
		b = append(b, x.Op.String()...)
		b = append(b, ' ')
		b = render(b, x.Y)
	case *ast.KeyValueExpr:
		b = render(b, x.Key)
		b = append(b, ": "...)
		b = render(b, x.Value)
	case *ast.CompositeLit:
		b = render(b, x.Type)
		b = append(b, '{')
		for i, e := range x.Elts {
			if i > 0 {
				b = append(b, ", "...)
			}
			b = render(b, e)
		}
		b = append(b, '}')
	case *ast.IndexListExpr:
		b = render(b, x.X)
		b = append(b, '[')
		for i, e := range x.Indices {
			if i > 0 {
				b = append(b, ", "...)
			}
			b = render(b, e)
		}
		b = append(b, ']')
	case *ast.SliceExpr:
		b = render(b, x.X)
		b = append(b, '[')
		if x.Low != nil {
			b = render(b, x.Low)
		}
		b = append(b, ':')
		if x.High != nil {
			b = render(b, x.High)
		}
		b = append(b, ']')
	case *ast.Ellipsis, *ast.FuncType, *ast.FuncLit, *ast.ArrayType, *ast.MapType, *ast.InterfaceType, *closureExpr:
		b = renderType(b, x)
	case nil:
	default:
		var sb strings.Builder
		_ = printer.Fprint(&sb, token.NewFileSet(), x) // a node built as Go syntax, not by goCall
		b = append(b, sb.String()...)
	}
	return b
}

// rbAsCall is rbAs[want](x, "name"), the checked conversion of an untyped value.
// An Integer place keeps the value, so a Float is no Integer there (rbAsInt, decision 610).
func rbAsCall(want string, x ast.Expr, name string) *ast.CallExpr {
	if want == "Integer" {
		return goCall("rbAsInt", "", x)
	}
	return goCall("rbAs", "["+want+"]", x, strLit(name))
}

// strLit is s as a Go string literal.
func strLit(s string) *ast.BasicLit {
	return &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(s)}
}

// intLit is a Go integer literal's text as a node, a leading minus as Go's unary minus.
func intLit(code string) ast.Expr {
	if digits, ok := strings.CutPrefix(code, "-"); ok {
		return &ast.UnaryExpr{Op: token.SUB, X: &ast.BasicLit{Kind: token.INT, Value: digits}}
	}
	if len(code) == 1 && code[0] >= '0' && code[0] <= '9' {
		return digitLits[code[0]-'0']
	}
	return &ast.BasicLit{Kind: token.INT, Value: code}
}

// argsLen is len(args), which every dynamic wrapper body tests, shared as sharedIdents are.
var argsLen = goCall("len", "", leaf("args"))

// argsAt0 is args[0], a wrapper's first argument, shared likewise.
var argsAt0 = &ast.IndexExpr{X: leaf("args"), Index: intLit("0")}

// digitLits are the integer literals 0-9, shared as sharedIdents are.
var digitLits = func() (ls [10]*ast.BasicLit) {
	for i := range ls {
		ls[i] = &ast.BasicLit{Kind: token.INT, Value: strconv.Itoa(i)}
	}
	return ls
}()

// goTypeX is goExpr of t's Go type, parsed once per compile: nothing writes to a built node, so its uses share it.
func (c *Compiler) goTypeX(t Type) ast.Expr {
	s := c.goType(t)
	if x, ok := c.typeXs[s]; ok {
		return x
	}
	if c.typeXs == nil {
		c.typeXs = map[string]ast.Expr{}
	}
	x := goExpr(s)
	c.typeXs[s] = x
	return x
}

// goIdentOr is code as an identifier node when it is one, else a leaf.
func goIdentOr(code string) ast.Expr {
	if token.IsIdentifier(code) {
		return &ast.Ident{Name: code}
	}
	return leaf(code)
}

// nodeOf is e's Go as a node to nest: its own, else its text as a leaf.
func nodeOf(e expr) ast.Expr {
	if x := e.node(); x != nil {
		return x
	}
	return xOf(e)
}

// assertX is x.(typ), typ given as Go type text.
func assertX(x ast.Expr, typ string) ast.Expr {
	if typ == "any" { // `x.(any)` is x, but panics on nil
		return x
	}
	return &ast.TypeAssertExpr{X: x, Type: goExpr(typ)}
}

// xOf is e's node, an empty leaf for no Go.
func xOf(e expr) ast.Expr {
	if e.x == nil {
		return leaf("")
	}
	return e.x
}

// callOf is fun(args...).
func callOf(fun ast.Expr, args ...ast.Expr) *ast.CallExpr {
	return newCall(fun, args)
}

// newCall is fun(args) without args' nils, the call and its list allocated together; it keeps no reference to args, so a caller's variadic list stays on its stack.
func newCall(fun ast.Expr, args []ast.Expr) *ast.CallExpr {
	n := 0
	for _, a := range args {
		if a != nil {
			n++
		}
	}
	var c *ast.CallExpr
	var xs []ast.Expr
	switch n {
	case 0:
		return &ast.CallExpr{Fun: fun}
	case 1:
		p := &struct {
			c  ast.CallExpr
			xs [1]ast.Expr
		}{}
		c, xs = &p.c, p.xs[:0]
	case 2:
		p := &struct {
			c  ast.CallExpr
			xs [2]ast.Expr
		}{}
		c, xs = &p.c, p.xs[:0]
	case 3:
		p := &struct {
			c  ast.CallExpr
			xs [3]ast.Expr
		}{}
		c, xs = &p.c, p.xs[:0]
	default:
		c, xs = &ast.CallExpr{}, make([]ast.Expr, 0, n)
	}
	for _, a := range args {
		if a != nil {
			xs = append(xs, a)
		}
	}
	c.Fun, c.Args = fun, xs
	return c
}

// nonNil drops the nil an empty rendered argument (goExpr("")) left in a list; go/printer cannot print one.
func nonNil(xs []ast.Expr) []ast.Expr {
	if !slices.Contains(xs, nil) {
		return xs
	}
	return slices.DeleteFunc(slices.Clone(xs), func(x ast.Expr) bool { return x == nil })
}

// spreadCall is fun(args...) with its last argument spread (`xs...`).
func spreadCall(fun ast.Expr, args ...ast.Expr) *ast.CallExpr {
	return &ast.CallExpr{Fun: fun, Args: args, Ellipsis: 1}
}

// selX is x.name.
func selX(x ast.Expr, name string) *ast.SelectorExpr {
	return &ast.SelectorExpr{X: x, Sel: ast.NewIdent(name)}
}

// goExprs is each Go text as a node.
func goExprs(codes []string) []ast.Expr {
	xs := make([]ast.Expr, len(codes))
	for i, c := range codes {
		xs[i] = goExpr(c)
	}
	return xs
}

// opChain is xs joined by op, left to right; nil for none.
func opChain(xs []ast.Expr, op token.Token) ast.Expr {
	if len(xs) == 0 {
		return nil
	}
	x := xs[0]
	for _, y := range xs[1:] {
		x = &ast.BinaryExpr{X: x, Op: op, Y: y}
	}
	return x
}

// openBody is the body of a func literal an opener line starts: the statements written after it fill it.
var openBody = &ast.BlockStmt{}

// funcLit is a func literal with signature sig ("(a A) R") whose body the following statements write.
func funcLit(sig string) *ast.FuncLit {
	ft, ok := goExpr("func" + sig).(*ast.FuncType)
	if !ok {
		panic("rugaroo: funcLit: not a signature: " + sig)
	}
	return &ast.FuncLit{Type: ft, Body: openBody}
}

// renderSig writes a signature's parameters and results as codegen spells them.
func renderSig(b []byte, ft *ast.FuncType) []byte {
	b = append(b, '(')
	b = renderFields(b, ft.Params)
	b = append(b, ')')
	if ft.Results == nil || len(ft.Results.List) == 0 {
		return b
	}
	if r := ft.Results.List; len(r) == 1 && len(r[0].Names) == 0 {
		b = append(b, ' ')
		b = render(b, r[0].Type)
		return b
	}
	b = append(b, " ("...)
	b = renderFields(b, ft.Results)
	b = append(b, ')')
	return b
}

func renderFields(b []byte, fl *ast.FieldList) []byte {
	if fl == nil {
		return b
	}
	for i, fd := range fl.List {
		if i > 0 {
			b = append(b, ", "...)
		}
		for j, n := range fd.Names {
			if j > 0 {
				b = append(b, ", "...)
			}
			b = append(b, n.Name...)
		}
		if len(fd.Names) > 0 {
			b = append(b, ' ')
		}
		b = render(b, fd.Type)
	}
	return b
}

// renderType writes a type, or a func literal; an opener's literal leaves a NUL where its body goes.
func renderType(b []byte, x ast.Expr) []byte {
	switch x := x.(type) {
	case *closureExpr:
		b = append(b, x.source()...)
	case *ast.ArrayType:
		b = append(b, '[')
		if x.Len != nil {
			b = render(b, x.Len)
		}
		b = append(b, ']')
		b = render(b, x.Elt)
	case *ast.MapType:
		b = append(b, "map["...)
		b = render(b, x.Key)
		b = append(b, ']')
		b = render(b, x.Value)
	case *ast.Ellipsis:
		b = append(b, "..."...)
		b = render(b, x.Elt)
	case *ast.FuncType:
		b = append(b, "func"...)
		b = renderSig(b, x)
	case *ast.FuncLit:
		b = append(b, "func"...)
		b = renderSig(b, x.Type)
		b = append(b, " {"...)
		if x.Body == openBody {
			b = append(b, 0)
		}
		if x.Body != nil && x.Body.Lbrace == builtBlock && len(x.Body.List) > 0 { // a statement per line, as the placer prints it: line budgets count this text's newlines
			b = append(b, '\n')
			b = renderLines(b, x.Body.List)
			b = append(b, '}')
			return b
		}
		if x.Body != nil && len(x.Body.List) > 0 { // a one-line literal: defer func() { *p.s = v }()
			for i, s := range x.Body.List {
				if i == 0 {
					b = append(b, ' ')
				} else {
					b = append(b, "; "...)
				}
				b = renderNested(b, s)
			}
			b = append(b, ' ')
		}
		b = append(b, '}')
	case *ast.InterfaceType:
		b = append(b, "interface{"...)
		for _, m := range x.Methods.List {
			b = append(b, ' ')
			b = append(b, m.Names[0].Name...)
			b = renderSig(b, m.Type.(*ast.FuncType))
		}
		if len(x.Methods.List) > 0 {
			b = append(b, ' ')
		}
		b = append(b, '}')
	}
	return b
}

// dynIface is interface{ name(...any) any }, the shape every Dyn wrapper has.
func dynIface(name string) *ast.InterfaceType {
	ft := &ast.FuncType{Params: &ast.FieldList{List: []*ast.Field{{Type: &ast.Ellipsis{Elt: leaf("any")}}}}, Results: &ast.FieldList{List: []*ast.Field{{Type: leaf("any")}}}}
	return &ast.InterfaceType{Methods: &ast.FieldList{List: []*ast.Field{{Names: []*ast.Ident{ast.NewIdent(name)}, Type: ft}}}}
}

// ifThen is if init; cond { body... } built whole.
func ifThen(init ast.Stmt, cond ast.Expr, body ...ast.Stmt) *ast.IfStmt {
	return &ast.IfStmt{Init: init, Cond: cond, Body: &ast.BlockStmt{List: body}}
}

// panicX is panic(x) as a statement.
func panicX(x ast.Expr) ast.Stmt { return &ast.ExprStmt{X: goCall("panic", "", x)} }

// argErrorX is NewArgumentError(Ref(String(msg))).
func argErrorX(msg ast.Expr) ast.Expr {
	return goCall("NewArgumentError", "", goCall("Ref", "", goCall("String", "", msg)))
}

// emptyLit is T{} for a Go type T, &T{} for *T.
func emptyLit(goType string) ast.Expr {
	if t, ok := strings.CutPrefix(goType, "*"); ok {
		return &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: goExpr(t), Elts: []ast.Expr{}}}
	}
	return &ast.CompositeLit{Type: goExpr(goType), Elts: []ast.Expr{}}
}

// closureExpr is a block's func literal: the tree, whose body came from the statement tree, for the printer, and the
// text codegen wrote for the hand renderer until the printer writes all output.
type closureExpr struct {
	*ast.FuncLit
	text string
	body *stmtList // the statements text is rendered from, when it is first read
}

// closureLit is the func literal a closure's statement list holds as its one statement, or nil.
func closureLit(b *stmtList) *ast.FuncLit {
	list, err := b.toAST()
	if err != nil || len(list) != 1 {
		return nil
	}
	if s, ok := list[0].(*ast.ExprStmt); ok {
		if fl, ok := s.X.(*ast.FuncLit); ok {
			return fl
		}
	}
	return nil
}
