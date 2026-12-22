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
func leaf(code string) *ast.Ident { return &ast.Ident{Name: code} }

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
	return &ast.CallExpr{Fun: fun, Args: nonNil(args)}
}

// freeCall is name[targs](recv, args), args the rendered argument list.
func freeCall(name, targs, recv, args string) *ast.CallExpr {
	return freeCallN(name, targs, leaf(recv), argLeaves(args))
}

// freeCallN is freeCall with the receiver and each argument a node.
func freeCallN(name, targs string, recv ast.Expr, args []ast.Expr) *ast.CallExpr {
	return goCall(name, targs, append([]ast.Expr{recv}, args...)...)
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
	return &ast.CallExpr{Fun: &ast.SelectorExpr{X: recv, Sel: leaf(name)}, Args: nonNil(args)}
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
	var b strings.Builder
	switch s := s.(type) {
	case *ast.AssignStmt:
		b.WriteString(strings.Join(renderAll(s.Lhs), ", "))
		b.WriteString(" " + s.Tok.String() + " ")
		b.WriteString(strings.Join(renderAll(s.Rhs), ", "))
	case *ast.ReturnStmt:
		b.WriteString("return")
		if len(s.Results) > 0 {
			b.WriteString(" " + strings.Join(renderAll(s.Results), ", "))
		}
	case *ast.ExprStmt:
		render(&b, s.X)
	case *ast.IncDecStmt:
		render(&b, s.X)
		b.WriteString(s.Tok.String())
	case *ast.BranchStmt:
		b.WriteString(s.Tok.String())
		if s.Label != nil {
			b.WriteString(" " + s.Label.Name)
		}
	case *ast.DeferStmt:
		b.WriteString("defer ")
		render(&b, s.Call)
	case *ast.GoStmt:
		b.WriteString("go ")
		render(&b, s.Call)
	case *ast.DeclStmt:
		spec := s.Decl.(*ast.GenDecl).Specs[0].(*ast.ValueSpec)
		b.WriteString("var ")
		for i, n := range spec.Names {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(n.Name)
		}
		if spec.Type != nil {
			b.WriteString(" " + goRender(spec.Type))
		}
		if len(spec.Values) > 0 {
			b.WriteString(" = " + strings.Join(renderAll(spec.Values), ", "))
		}
	case *ast.IfStmt:
		b.WriteString("if " + goRenderInit(s.Init) + goRender(s.Cond) + " {")
	case *ast.SwitchStmt:
		b.WriteString("switch " + goRenderInit(s.Init))
		if s.Tag != nil {
			b.WriteString(goRender(s.Tag) + " ")
		}
		b.WriteString("{")
	case *ast.TypeSwitchStmt:
		b.WriteString("switch " + goRenderStmt(s.Assign) + " {")
	case *ast.ForStmt, *ast.RangeStmt:
		b.WriteString(goRenderLoop(s))
	case *ast.BlockStmt:
		b.WriteString("{")
	case *ast.LabeledStmt:
		b.WriteString(s.Label.Name + ":")
	case *ast.CaseClause:
		if s.List == nil {
			b.WriteString("default:")
		} else {
			b.WriteString("case " + strings.Join(renderAll(s.List), ", ") + ":")
		}
	case *commentStmt:
		b.WriteString(s.text)
	case *notedStmt:
		b.WriteString(goRenderStmt(s.Stmt) + " // " + s.note)
	case *leadStmt:
		b.WriteString(strings.Join(s.lead, "\n") + "\n" + goRenderStmt(s.Stmt))
	default:
		panic("rugaroo: goRenderStmt: no text for " + fmt.Sprintf("%T", s))
	}
	return b.String()
}

// goRenderNested is a statement inside a one-line func literal: goRenderStmt stops at a block's opening brace, and this goes on through its body.
func goRenderNested(s ast.Stmt) string {
	body := func(list []ast.Stmt) string {
		parts := make([]string, len(list))
		for i, st := range list {
			parts[i] = goRenderNested(st)
		}
		if len(parts) == 0 {
			return "}"
		}
		return " " + strings.Join(parts, "; ") + " }"
	}
	switch s := s.(type) {
	case *ast.IfStmt:
		out := goRenderStmt(s) + body(s.Body.List)
		if s.Else != nil {
			out += " else " + goRenderNested(s.Else)
		}
		return out
	case *ast.BlockStmt:
		return goRenderStmt(s) + body(s.List)
	case *ast.SwitchStmt:
		return goRenderStmt(s) + body(s.Body.List)
	case *ast.TypeSwitchStmt:
		return goRenderStmt(s) + body(s.Body.List)
	case *ast.ForStmt:
		return goRenderStmt(s) + body(s.Body.List)
	case *ast.RangeStmt:
		return goRenderStmt(s) + body(s.Body.List)
	case *ast.CaseClause:
		return strings.TrimSuffix(goRenderStmt(s)+body(s.Body), " }")
	case *ast.LabeledStmt:
		return goRenderStmt(s) + " " + goRenderNested(s.Stmt)
	}
	return goRenderStmt(s)
}

// goRenderLines is a block literal's statements, one per line, nested blocks opened out.
func goRenderLines(list []ast.Stmt) string {
	var b strings.Builder
	for _, s := range list {
		b.WriteString(goRenderMulti(s) + "\n")
	}
	return b.String()
}

func goRenderMulti(s ast.Stmt) string {
	switch s := s.(type) {
	case *ast.IfStmt:
		out := goRenderStmt(s) + "\n" + goRenderLines(s.Body.List) + "}"
		if s.Else != nil {
			out += " else " + goRenderMulti(s.Else)
		}
		return out
	case *ast.BlockStmt:
		return goRenderStmt(s) + "\n" + goRenderLines(s.List) + "}"
	case *ast.SwitchStmt:
		return goRenderStmt(s) + "\n" + goRenderLines(s.Body.List) + "}"
	case *ast.TypeSwitchStmt:
		return goRenderStmt(s) + "\n" + goRenderLines(s.Body.List) + "}"
	case *ast.ForStmt:
		return goRenderStmt(s) + "\n" + goRenderLines(s.Body.List) + "}"
	case *ast.RangeStmt:
		return goRenderStmt(s) + "\n" + goRenderLines(s.Body.List) + "}"
	case *ast.CaseClause:
		return strings.TrimSuffix(goRenderStmt(s)+"\n"+goRenderLines(s.Body), "\n")
	case *ast.LabeledStmt:
		return goRenderStmt(s) + "\n" + goRenderMulti(s.Stmt)
	}
	return goRenderStmt(s)
}

// goRenderLoop is a for or range header through its opening brace.
func goRenderLoop(s ast.Stmt) string {
	var b strings.Builder
	switch s := s.(type) {
	case *ast.ForStmt:
		b.WriteString("for ")
		switch {
		case s.Init != nil || s.Post != nil:
			if s.Init != nil {
				b.WriteString(goRenderStmt(s.Init))
			}
			b.WriteString("; ")
			if s.Cond != nil {
				b.WriteString(goRender(s.Cond))
			}
			b.WriteString("; ")
			if s.Post != nil {
				b.WriteString(goRenderStmt(s.Post))
			}
			b.WriteString(" ")
		case s.Cond != nil:
			b.WriteString(goRender(s.Cond) + " ")
		}
		b.WriteString("{")
	case *ast.RangeStmt:
		b.WriteString("for ")
		if s.Key != nil {
			b.WriteString(goRender(s.Key))
			if s.Value != nil {
				b.WriteString(", " + goRender(s.Value))
			}
			b.WriteString(" " + s.Tok.String() + " ")
		}
		b.WriteString("range " + goRender(s.X) + " {")
	}
	return b.String()
}

// goRenderInit is an if or switch header's init statement and its "; ", or "" without one.
func goRenderInit(s ast.Stmt) string {
	if s == nil {
		return ""
	}
	return goRenderStmt(s) + "; "
}

// goRender is x as Go text: text leaves as they are, so a tree of goCall and leaves renders as the concatenation it replaced.
func goRender(x ast.Expr) string {
	var b strings.Builder
	render(&b, x)
	return b.String()
}

func render(b *strings.Builder, x ast.Expr) {
	switch x := x.(type) {
	case *ast.Ident:
		b.WriteString(x.Name)
	case *ast.CallExpr:
		render(b, x.Fun)
		b.WriteByte('(')
		for i, a := range x.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			render(b, a)
		}
		if x.Ellipsis.IsValid() {
			b.WriteString("...")
		}
		b.WriteByte(')')
	case *ast.BasicLit:
		b.WriteString(x.Value)
	case *ast.UnaryExpr:
		b.WriteString(x.Op.String())
		render(b, x.X)
	case *ast.SelectorExpr:
		render(b, x.X)
		b.WriteByte('.')
		b.WriteString(x.Sel.Name)
	case *ast.ParenExpr:
		b.WriteByte('(')
		render(b, x.X)
		b.WriteByte(')')
	case *ast.StarExpr:
		b.WriteByte('*')
		render(b, x.X)
	case *ast.TypeAssertExpr:
		render(b, x.X)
		b.WriteString(".(")
		if x.Type == nil {
			b.WriteString("type")
		} else {
			render(b, x.Type)
		}
		b.WriteByte(')')
	case *ast.IndexExpr:
		render(b, x.X)
		b.WriteByte('[')
		render(b, x.Index)
		b.WriteByte(']')
	case *ast.BinaryExpr:
		render(b, x.X)
		b.WriteString(" " + x.Op.String() + " ")
		render(b, x.Y)
	case *ast.KeyValueExpr:
		render(b, x.Key)
		b.WriteString(": ")
		render(b, x.Value)
	case *ast.CompositeLit:
		render(b, x.Type)
		b.WriteByte('{')
		for i, e := range x.Elts {
			if i > 0 {
				b.WriteString(", ")
			}
			render(b, e)
		}
		b.WriteByte('}')
	case *ast.IndexListExpr:
		render(b, x.X)
		b.WriteByte('[')
		for i, e := range x.Indices {
			if i > 0 {
				b.WriteString(", ")
			}
			render(b, e)
		}
		b.WriteByte(']')
	case *ast.SliceExpr:
		render(b, x.X)
		b.WriteByte('[')
		if x.Low != nil {
			render(b, x.Low)
		}
		b.WriteByte(':')
		if x.High != nil {
			render(b, x.High)
		}
		b.WriteByte(']')
	case *ast.Ellipsis, *ast.FuncType, *ast.FuncLit, *ast.ArrayType, *ast.MapType, *ast.InterfaceType, *closureExpr:
		renderType(b, x)
	case nil:
	default:
		_ = printer.Fprint(b, token.NewFileSet(), x) // a node built as Go syntax, not by goCall
	}
}

// rbAsCall is rbAs[want](x, "name"), the checked conversion of an untyped value.
func rbAsCall(want string, x ast.Expr, name string) *ast.CallExpr {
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
	return &ast.BasicLit{Kind: token.INT, Value: code}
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
	return &ast.CallExpr{Fun: fun, Args: nonNil(args)}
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
func renderSig(b *strings.Builder, ft *ast.FuncType) {
	b.WriteByte('(')
	renderFields(b, ft.Params)
	b.WriteByte(')')
	if ft.Results == nil || len(ft.Results.List) == 0 {
		return
	}
	if r := ft.Results.List; len(r) == 1 && len(r[0].Names) == 0 {
		b.WriteByte(' ')
		render(b, r[0].Type)
		return
	}
	b.WriteString(" (")
	renderFields(b, ft.Results)
	b.WriteByte(')')
}

func renderFields(b *strings.Builder, fl *ast.FieldList) {
	if fl == nil {
		return
	}
	for i, fd := range fl.List {
		if i > 0 {
			b.WriteString(", ")
		}
		for j, n := range fd.Names {
			if j > 0 {
				b.WriteString(", ")
			}
			b.WriteString(n.Name)
		}
		if len(fd.Names) > 0 {
			b.WriteByte(' ')
		}
		render(b, fd.Type)
	}
}

// renderType writes a type, or a func literal; an opener's literal leaves a NUL where its body goes.
func renderType(b *strings.Builder, x ast.Expr) {
	switch x := x.(type) {
	case *closureExpr:
		b.WriteString(x.source())
	case *ast.ArrayType:
		b.WriteByte('[')
		if x.Len != nil {
			render(b, x.Len)
		}
		b.WriteByte(']')
		render(b, x.Elt)
	case *ast.MapType:
		b.WriteString("map[")
		render(b, x.Key)
		b.WriteByte(']')
		render(b, x.Value)
	case *ast.Ellipsis:
		b.WriteString("...")
		render(b, x.Elt)
	case *ast.FuncType:
		b.WriteString("func")
		renderSig(b, x)
	case *ast.FuncLit:
		b.WriteString("func")
		renderSig(b, x.Type)
		b.WriteString(" {")
		if x.Body == openBody {
			b.WriteByte(0)
		}
		if x.Body != nil && x.Body.Lbrace == builtBlock && len(x.Body.List) > 0 { // a statement per line, as the placer prints it: line budgets count this text's newlines
			b.WriteString("\n" + goRenderLines(x.Body.List) + "}")
			return
		}
		if x.Body != nil && len(x.Body.List) > 0 { // a one-line literal: defer func() { *p.s = v }()
			for i, s := range x.Body.List {
				b.WriteString(map[bool]string{true: " ", false: "; "}[i == 0] + goRenderNested(s))
			}
			b.WriteByte(' ')
		}
		b.WriteByte('}')
	case *ast.InterfaceType:
		b.WriteString("interface{")
		for _, m := range x.Methods.List {
			b.WriteString(" " + m.Names[0].Name)
			renderSig(b, m.Type.(*ast.FuncType))
		}
		if len(x.Methods.List) > 0 {
			b.WriteByte(' ')
		}
		b.WriteByte('}')
	}
}

// dynIface is interface{ name(...any) any }, the shape every Dyn wrapper has.
func dynIface(name string) *ast.InterfaceType {
	ft := &ast.FuncType{Params: &ast.FieldList{List: []*ast.Field{{Type: &ast.Ellipsis{Elt: ast.NewIdent("any")}}}}, Results: &ast.FieldList{List: []*ast.Field{{Type: ast.NewIdent("any")}}}}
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
