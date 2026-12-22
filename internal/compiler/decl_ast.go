package compiler

import (
	"bytes"
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"strings"
)

// methodBody is a method's statements as a tree, and its text: what a %x{} Go body or a body with a statement still written as text prints.
type methodBody struct {
	list  []ast.Stmt
	text  string
	lines int
	src   *stmtList // the rest of the text, rendered when read (source)
	trim  bool      // src's last line, a //line directive, is left out
}

// prepend puts a statement first in the body, as text and as a node.
func (b methodBody) prepend(text string, st ast.Stmt) methodBody {
	b.text = "\t" + text + "\n" + b.text
	if b.list != nil {
		b.list = append([]ast.Stmt{st}, b.list...)
	}
	b.lines += 2
	return b
}

// typeAlias is the statement type name = typ; Assign only has to be valid for the printer to write the =.
func typeAlias(name string, typ ast.Expr) ast.Stmt {
	return &ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.TYPE, Specs: []ast.Spec{&ast.TypeSpec{Name: ast.NewIdent(name), Assign: 1, Type: typ}}}}
}

// funcHead is a function declaration without a body, from the signature text codegen writes its types in.
func funcHead(recv, name, tparams, params, results string) *ast.FuncDecl {
	src := "package p\nfunc " + recv + " " + name + tparams + "(" + params + ") " + results + "\n"
	f, err := goparser.ParseFile(token.NewFileSet(), "", src, goparser.SkipObjectResolution)
	if err != nil {
		panic(fmt.Sprintf("rugaroo: function header %q: %v", src, err))
	}
	fd, ok := f.Decls[0].(*ast.FuncDecl)
	if !ok {
		panic("rugaroo: function header: not a func: " + src)
	}
	noPos(fd)
	return fd
}

// funcDecl writes fd with body b: printed from the tree, or its header printed before the body's text.
func (c *Compiler) funcDecl(fd *ast.FuncDecl, b methodBody) {
	c.funcTight(fd, b)
	c.out.WriteString("\n")
}

// funcTight is funcDecl with no blank line after it.
func (c *Compiler) funcTight(fd *ast.FuncDecl, b methodBody) {
	if c.nodeOut && b.list != nil {
		c.nodeUnit(&nodeUnit{head: fd, list: b.list, lines: b.lines})
		return
	}
	c.out.WriteString(funcText(fd, b))
}

// funcText is fd with body b, ending in one newline; a body with no tree prints its text.
func funcText(fd *ast.FuncDecl, b methodBody) string {
	if b.list == nil {
		var buf bytes.Buffer
		err := gofmtConfig.Fprint(&buf, token.NewFileSet(), fd)
		if err != nil {
			panic(fmt.Sprintf("rugaroo: printing a function header: %v", err))
		}
		return buf.String() + " {\n" + b.source() + "}\n"
	}
	out, err := printFunc(fd, b.list, b.lines)
	if err != nil {
		panic(fmt.Sprintf("rugaroo: printing %s: %v", fd.Name.Name, err))
	}
	return strings.TrimPrefix(out, "package p\n\n")
}

// declTight writes d with no blank line after it: a run of forwarders stays one block, as gofmt keeps it.
func (c *Compiler) declTight(d ast.Decl, oneLine bool) {
	if c.nodeOut {
		c.nodeUnit(&nodeUnit{decl: d, oneLine: oneLine, tight: true})
		return
	}
	c.out.WriteString(tightText(d, oneLine))
}

func tightText(d ast.Decl, oneLine bool) string {
	text := printDeclNode(d, oneLine, "")
	if fd, ok := d.(*ast.FuncDecl); ok && oneLine && fd.Body != nil && len(fd.Body.List) == 1 && strings.Count(text, "\n") > 1 {
		text = longOneLine(fd)
	}
	return text
}

// nodesBody is a body built whole as nodes.
func nodesBody(list ...ast.Stmt) methodBody {
	return methodBody{list: list, lines: 4*stmtsSize(list) + 8}
}

// typeDecl is the declaration type name[tparams] typ; tparams is "[T comparable]" or "".
func typeDecl(name, tparams string, typ ast.Expr) *ast.GenDecl {
	ts := &ast.TypeSpec{Name: ast.NewIdent(name), Type: typ}
	if tparams != "" {
		ts.TypeParams = funcHead("", "_", tparams, "", "").Type.TypeParams
	}
	return &ast.GenDecl{Tok: token.TYPE, Specs: []ast.Spec{ts}}
}

// aliasDecl is the declaration type name = typ.
func aliasDecl(name string, typ ast.Expr) *ast.GenDecl {
	return &ast.GenDecl{Tok: token.TYPE, Specs: []ast.Spec{&ast.TypeSpec{Name: ast.NewIdent(name), Assign: 1, Type: typ}}}
}

// varDeclOf is the declaration var name typ = val; typ or val may be nil.
func varDeclOf(name string, typ, val ast.Expr) *ast.GenDecl {
	vs := &ast.ValueSpec{Names: []*ast.Ident{ast.NewIdent(name)}, Type: typ}
	if val != nil {
		vs.Values = []ast.Expr{val}
	}
	return &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{vs}}
}

// field is a struct field, or an embedded one when name is "".
func field(name string, typ ast.Expr) *ast.Field {
	f := &ast.Field{Type: typ}
	if name != "" {
		f.Names = []*ast.Ident{ast.NewIdent(name)}
	}
	return f
}

func structOf(fields ...*ast.Field) *ast.StructType {
	return &ast.StructType{Fields: &ast.FieldList{List: fields}}
}

func ifaceOf(methods ...*ast.Field) *ast.InterfaceType {
	return &ast.InterfaceType{Methods: &ast.FieldList{List: methods}}
}

// funcOf is a function declaration with its statements.
func funcOf(recv, name, tparams, params, results string, body ...ast.Stmt) *ast.FuncDecl {
	fd := funcHead(recv, name, tparams, params, results)
	fd.Body = &ast.BlockStmt{List: body}
	return fd
}

func retX(xs ...ast.Expr) *ast.ReturnStmt { return &ast.ReturnStmt{Results: xs} }

// decl writes d laid out as gofmt keeps the text it stands for (one line or one item per line); note ends its first line.
func (c *Compiler) decl(d ast.Decl, oneLine bool, note string) {
	if c.nodeOut {
		c.nodeUnit(&nodeUnit{decl: d, oneLine: oneLine, note: note})
		c.out.WriteString("\n")
		return
	}
	c.out.WriteString(printDeclNode(d, oneLine, note) + "\n")
}

func printDeclNode(d ast.Decl, oneLine bool, note string) string {
	fset := token.NewFileSet()
	p := newPlacer(fset, 16+4*declSize(d))
	pkg := p.next()
	out := p.decl(d, oneLine, note)
	file := &ast.File{Package: pkg, Name: &ast.Ident{Name: "p", NamePos: pkg}, Decls: []ast.Decl{out}, Comments: p.comments}
	var b bytes.Buffer
	err := gofmtConfig.Fprint(&b, fset, file)
	if err != nil {
		panic(fmt.Sprintf("rugaroo: printing a declaration: %v", err))
	}
	return strings.TrimPrefix(b.String(), "package p\n\n")
}

// decl places d on the next line, laid out as decl's text has it.
func (p *placer) decl(d ast.Decl, oneLine bool, note string) ast.Decl {
	at := p.next()
	if note != "" {
		p.comments = append(p.comments, &ast.CommentGroup{List: []*ast.Comment{{Slash: p.file.LineStart(p.line) + token.Pos(p.width) - 1, Text: note}}})
	}
	var out ast.Decl
	switch d := d.(type) {
	case *ast.FuncDecl:
		fd, ft := dup(p.own, d), dup(p.own, d.Type)
		ft.Func, fd.Type = at, ft
		oneLineTypes(ft, at)
		if oneLine {
			b := dup(p.own, d.Body)
			b.Lbrace, b.Rbrace = at, at
			fd.Body = b
		} else {
			fd.Body = p.block(d.Body, at)
		}
		out = fd
	case *ast.GenDecl:
		group, specs := d.Lparen.IsValid(), d.Specs
		g := dup(p.own, d)
		g.TokPos = at
		g.Specs = make([]ast.Spec, len(specs))
		if group { // a group: one spec per line
			g.Lparen = at
		}
		for i, s := range specs {
			g.Specs[i] = s
			if vs, ok := s.(*ast.ValueSpec); ok && group {
				v := dup(p.own, vs)
				name := dup(p.own, vs.Names[0])
				name.NamePos = p.next()
				v.Names = append([]*ast.Ident{name}, vs.Names[1:]...)
				g.Specs[i] = v
			}
			if ts, ok := s.(*ast.TypeSpec); ok {
				t := dup(p.own, ts)
				t.Type = p.fields(ts.Type, at, oneLine)
				g.Specs[i] = t
			}
			if vs, ok := g.Specs[i].(*ast.ValueSpec); ok && len(vs.Values) > 0 {
				v := dup(p.own, vs)
				v.Values = p.exprs(vs.Values)
				g.Specs[i] = v
			}
		}
		if group {
			g.Rparen = p.next()
		}
		out = g
	}
	return out
}

// longOneLine keeps a one-line func past go/printer's 100 columns on one line, as the text had it: the pruner's blank lines follow its line counts.
func longOneLine(fd *ast.FuncDecl) string {
	head := *fd
	head.Body = nil
	var b bytes.Buffer
	err := gofmtConfig.Fprint(&b, token.NewFileSet(), fd.Body.List[0])
	if err != nil {
		panic(fmt.Sprintf("rugaroo: printing a statement: %v", err))
	}
	var h bytes.Buffer
	err = gofmtConfig.Fprint(&h, token.NewFileSet(), &head)
	if err != nil {
		panic(fmt.Sprintf("rugaroo: printing a function header: %v", err))
	}
	return h.String() + " { " + b.String() + " }\n"
}

// fields places a struct's or interface's braces at open and its fields on one line or one each.
func (p *placer) fields(typ ast.Expr, open token.Pos, oneLine bool) ast.Expr {
	place := func(fl *ast.FieldList) *ast.FieldList {
		list := fl.List
		c := dup(p.own, fl)
		c.Opening = open
		c.List = make([]*ast.Field, len(list))
		for i, f := range list {
			g := dup(p.own, f)
			oneLineTypes(g.Type, p.here())
			if !oneLine {
				at := p.next()
				oneLineTypes(g.Type, at)
				if len(g.Names) > 0 {
					id := dup(p.own, g.Names[0])
					id.NamePos = at
					g.Names = append([]*ast.Ident{id}, g.Names[1:]...)
				} else {
					g.Type = p.leftAt(g.Type, at)
				}
			}
			c.List[i] = g
		}
		c.Closing = open
		if !oneLine {
			c.Closing = p.next()
		}
		return c
	}
	switch t := typ.(type) {
	case *ast.StructType:
		c := dup(p.own, t)
		c.Struct, c.Fields = open, place(t.Fields)
		return c
	case *ast.InterfaceType:
		c := dup(p.own, t)
		c.Interface, c.Methods = open, place(t.Methods)
		return c
	}
	return typ
}

// ctorOf is a container class's constructor, one line: name[tparams]() *inst returning &inst{} or &inst{embed: *init()}.
func ctorOf(name string, tparams string, inst ast.Expr, embed string, init ast.Expr) *ast.FuncDecl {
	lit := &ast.CompositeLit{Type: inst}
	if embed != "" {
		lit.Elts = []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent(embed), Value: &ast.StarExpr{X: callOf(init)}}}
	}
	return funcOf("", name, tparams, "", "*"+goRender(inst), retX(&ast.UnaryExpr{Op: token.AND, X: lit}))
}

// ret0 returns the zero value of the Go type goType.
func ret0(goType string) ast.Stmt { return retX(goZero(goType)) }

// typeX is a Go type written as text, parsed; goExpr's round trip would keep "struct { X }" a leaf.
func typeX(s string) ast.Expr {
	x, err := goparser.ParseExpr(s)
	if err != nil {
		return leaf(s)
	}
	noPos(x)
	return x
}

// declSize bounds the lines d's statements and fields take; ast.Inspect would panic on the statement tree's own nodes.
func declSize(d ast.Decl) int {
	switch d := d.(type) {
	case *ast.FuncDecl:
		if d.Body != nil {
			return stmtsSize(d.Body.List)
		}
	case *ast.GenDecl:
		n := 0
		for _, s := range d.Specs {
			n++
			if vs, ok := s.(*ast.ValueSpec); ok {
				for _, v := range vs.Values {
					n += exprSize(v)
				}
			}
			if ts, ok := s.(*ast.TypeSpec); ok {
				switch t := ts.Type.(type) {
				case *ast.StructType:
					n += len(t.Fields.List)
				case *ast.InterfaceType:
					n += len(t.Methods.List)
				}
			}
		}
		return n
	}
	return 0
}

func stmtsSize(list []ast.Stmt) int {
	n := 0
	for _, s := range list {
		n++
		switch s := s.(type) {
		case *notedStmt:
			n += stmtsSize([]ast.Stmt{s.Stmt})
		case *leadStmt:
			n += len(s.lead) + stmtsSize([]ast.Stmt{s.Stmt})
		case *ast.BlockStmt:
			n += stmtsSize(s.List)
		case *ast.IfStmt:
			n += stmtsSize(s.Body.List)
			if s.Else != nil {
				n += stmtsSize([]ast.Stmt{s.Else})
			}
		case *ast.ForStmt:
			n += stmtsSize(s.Body.List)
		case *ast.RangeStmt:
			n += stmtsSize(s.Body.List)
		case *ast.SwitchStmt:
			n += stmtsSize(s.Body.List)
		case *ast.TypeSwitchStmt:
			n += stmtsSize(s.Body.List)
		case *ast.CaseClause:
			n += stmtsSize(s.Body) + len(s.List)
		case *ast.LabeledStmt:
			n += stmtsSize([]ast.Stmt{s.Stmt})
		case *commentStmt:
		default:
			n += exprSize(s)
		}
	}
	return n
}

// oneLineTypes gives the struct and interface types in x braces on one line: go/printer writes struct{} as two lines when they have no position.
func oneLineTypes(x ast.Node, at token.Pos) {
	ast.Inspect(x, func(n ast.Node) bool {
		switch t := n.(type) {
		case *ast.StructType:
			t.Struct, t.Fields.Opening, t.Fields.Closing = at, at, at
		case *ast.InterfaceType:
			t.Interface, t.Methods.Opening, t.Methods.Closing = at, at, at
		}
		return true
	})
}

func id(s string) *ast.Ident { return ast.NewIdent(s) }

func exprS(x ast.Expr) ast.Stmt { return &ast.ExprStmt{X: x} }

func define(lhs []ast.Expr, rhs ...ast.Expr) *ast.AssignStmt {
	return &ast.AssignStmt{Lhs: lhs, Tok: token.DEFINE, Rhs: rhs}
}

func assign(lhs []ast.Expr, rhs ...ast.Expr) *ast.AssignStmt {
	return &ast.AssignStmt{Lhs: lhs, Tok: token.ASSIGN, Rhs: rhs}
}

func xs(x ...ast.Expr) []ast.Expr { return x }

func isNilX(x ast.Expr) ast.Expr { return &ast.BinaryExpr{X: x, Op: token.EQL, Y: id("nil")} }
func notX(x ast.Expr) ast.Expr   { return &ast.UnaryExpr{Op: token.NOT, X: x} }
func addr(x ast.Expr) ast.Expr   { return &ast.UnaryExpr{Op: token.AND, X: x} }

// typeSwitch is switch bind := x.(type) (switch x.(type) when bind is "").
func typeSwitch(bind string, x ast.Expr, clauses ...ast.Stmt) *ast.TypeSwitchStmt {
	a := exprS(&ast.TypeAssertExpr{X: x})
	if bind != "" {
		a = define(xs(id(bind)), &ast.TypeAssertExpr{X: x})
	}
	return &ast.TypeSwitchStmt{Assign: a, Body: &ast.BlockStmt{List: clauses}}
}

// caseOf is a case clause; no types is default.
func caseOf(types []ast.Expr, body ...ast.Stmt) *ast.CaseClause {
	return &ast.CaseClause{List: types, Body: body}
}

// typesX are Go types written as text.
func typesX(ss ...string) []ast.Expr {
	out := make([]ast.Expr, len(ss))
	for i, s := range ss {
		out[i] = typeX(s)
	}
	return out
}

// constGroup is const ( name = value ... ), one per line; Lparen only marks it a group for printDeclNode.
func constGroup(names []string, values []ast.Expr) *ast.GenDecl {
	g := &ast.GenDecl{Tok: token.CONST, Lparen: 1}
	for i, n := range names {
		g.Specs = append(g.Specs, &ast.ValueSpec{Names: []*ast.Ident{id(n)}, Values: []ast.Expr{values[i]}})
	}
	return g
}

// tableLit is [...]elem{elts}.
func tableLit(elem string, elts []ast.Expr) ast.Expr {
	return &ast.CompositeLit{Type: &ast.ArrayType{Len: &ast.Ellipsis{}, Elt: typeX(elem)}, Elts: elts}
}

// multiLine as a composite literal's Lbrace asks the placer for one element per line.
const multiLine = token.Pos(-2)

// linesLit is typ{elts} with one element per line.
func linesLit(typ ast.Expr, elts []ast.Expr) *ast.CompositeLit {
	return &ast.CompositeLit{Type: typ, Lbrace: multiLine, Elts: elts}
}

// aliasOf is type name[tparams] = typ.
func aliasOf(name, tparams string, typ ast.Expr) *ast.GenDecl {
	g := typeDecl(name, tparams, typ)
	g.Specs[0].(*ast.TypeSpec).Assign = 1
	return g
}

// blockLit is a func literal (sig as "(a A) R") whose statements print one per line.
func blockLit(sig string, body ...ast.Stmt) *ast.FuncLit {
	ft, ok := goExpr("func" + sig).(*ast.FuncType)
	if !ok {
		panic("rugaroo: blockLit: not a signature: " + sig)
	}
	return &ast.FuncLit{Type: ft, Body: &ast.BlockStmt{Lbrace: builtBlock, List: body}}
}

// exprSize is the lines x's literals can span: func literal bodies and composite elements.
func exprSize(x ast.Node) int {
	n := 0
	ast.Inspect(x, func(nd ast.Node) bool {
		switch nd := nd.(type) {
		case *ast.FuncLit:
			n += stmtsSize(nd.Body.List) + 1
			return false // its statements may be custom nodes Inspect cannot walk
		case *ast.CompositeLit:
			n += len(nd.Elts) + 1
		}
		return true
	})
	return n
}

// funcHead builds a signature from its parts, each type a copy of typeNode's: a lookup per parameter, not a parse per signature.
func (c *Compiler) funcHead(recv, name, tparams, params, results string) *ast.FuncDecl {
	fd := c.headOf(recv, tparams, params, results)
	if fd == nil {
		return funcHead(recv, name, tparams, params, results)
	}
	fd.Name = ast.NewIdent(name)
	return fd
}

// headOf is a signature from its parts, or nil when one part is not the plain shape funcHead's parse would read the same way.
func (c *Compiler) headOf(recv, tparams, params, results string) *ast.FuncDecl {
	if tparams != "" {
		return nil
	}
	fd := &ast.FuncDecl{Type: &ast.FuncType{}}
	if recv != "" {
		if !strings.HasPrefix(recv, "(") || !strings.HasSuffix(recv, ")") {
			return nil
		}
		fd.Recv = c.fieldsOf(recv[1:len(recv)-1], false)
		if fd.Recv == nil || len(fd.Recv.List) != 1 {
			return nil
		}
	}
	fd.Type.Params = c.fieldsOf(params, false)
	if fd.Type.Params == nil {
		return nil
	}
	if results != "" {
		paren := strings.HasPrefix(results, "(") && strings.HasSuffix(results, ")")
		if paren {
			fd.Type.Results = c.fieldsOf(results[1:len(results)-1], false)
		} else {
			fd.Type.Results = c.fieldsOf(results, true)
		}
		if fd.Type.Results == nil || len(fd.Type.Results.List) == 0 {
			return nil
		}
	}
	return fd
}

// fieldsOf is a parameter list's text as fields, all named or all bare; nil for anything else (a grouped "a, b T" reads differently).
func (c *Compiler) fieldsOf(s string, one bool) *ast.FieldList {
	fl := &ast.FieldList{}
	if s == "" {
		return fl
	}
	if strings.ContainsAny(s, "/\n\"`") {
		return nil
	}
	named := -1
	for _, p := range splitTop(s) {
		if one && len(fl.List) > 0 {
			return nil
		}
		f := &ast.Field{}
		typ := p
		if sp := strings.IndexByte(p, ' '); sp > 0 && token.IsIdentifier(p[:sp]) {
			f.Names = []*ast.Ident{ast.NewIdent(p[:sp])}
			typ = p[sp+1:]
		}
		if n := len(f.Names); named >= 0 && n != named || one && n > 0 {
			return nil
		}
		named = len(f.Names)
		dots := strings.HasPrefix(typ, "...")
		f.Type = c.typeNode(strings.TrimPrefix(typ, "..."))
		if f.Type == nil {
			return nil
		}
		f.Type = copyType(f.Type)
		if dots {
			f.Type = &ast.Ellipsis{Elt: f.Type}
		}
		fl.List = append(fl.List, f)
	}
	return fl
}

// splitTop splits a list at its top-level commas.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := range len(s) {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// typeNode is Go type text parsed once per compile; the node is shared, so a caller copies it before handing it out.
func (c *Compiler) typeNode(s string) ast.Expr {
	if x, ok := c.types[s]; ok {
		return x
	}
	x, err := goparser.ParseExpr(s)
	if err != nil || s == "" || strings.TrimSpace(s) != s || !copyable(x) {
		x = nil
	} else {
		noPos(x)
	}
	if c.types == nil {
		c.types = map[string]ast.Expr{}
	}
	c.types[s] = x
	return x
}

// copyable is whether copyType copies every node of n; anything else stays a parse per use.
func copyable(n ast.Node) bool {
	ok := true
	ast.Inspect(n, func(n ast.Node) bool {
		switch n.(type) {
		case nil, *ast.Ident, *ast.SelectorExpr, *ast.StarExpr, *ast.ArrayType, *ast.MapType, *ast.ChanType, *ast.FuncType, *ast.StructType, *ast.InterfaceType, *ast.Ellipsis, *ast.IndexExpr, *ast.IndexListExpr, *ast.ParenExpr, *ast.BinaryExpr, *ast.UnaryExpr, *ast.BasicLit, *ast.FieldList, *ast.Field:
		default:
			ok = false
		}
		return ok
	})
	return ok
}

// copyType deep-copies a cached type tree: a later pass may place, resolve or edit the copy in place.
func copyType(x ast.Expr) ast.Expr {
	switch x := x.(type) {
	case nil:
		return nil
	case *ast.Ident:
		n := *x
		return &n
	case *ast.BasicLit:
		n := *x
		return &n
	case *ast.SelectorExpr:
		n := *x
		n.X, n.Sel = copyType(x.X), copyIdent(x.Sel)
		return &n
	case *ast.StarExpr:
		n := *x
		n.X = copyType(x.X)
		return &n
	case *ast.ArrayType:
		n := *x
		n.Len, n.Elt = copyType(x.Len), copyType(x.Elt)
		return &n
	case *ast.MapType:
		n := *x
		n.Key, n.Value = copyType(x.Key), copyType(x.Value)
		return &n
	case *ast.ChanType:
		n := *x
		n.Value = copyType(x.Value)
		return &n
	case *ast.FuncType:
		n := *x
		n.TypeParams, n.Params, n.Results = copyFields(x.TypeParams), copyFields(x.Params), copyFields(x.Results)
		return &n
	case *ast.StructType:
		n := *x
		n.Fields = copyFields(x.Fields)
		return &n
	case *ast.InterfaceType:
		n := *x
		n.Methods = copyFields(x.Methods)
		return &n
	case *ast.Ellipsis:
		n := *x
		n.Elt = copyType(x.Elt)
		return &n
	case *ast.IndexExpr:
		n := *x
		n.X, n.Index = copyType(x.X), copyType(x.Index)
		return &n
	case *ast.IndexListExpr:
		n := *x
		n.X = copyType(x.X)
		n.Indices = make([]ast.Expr, len(x.Indices))
		for i, y := range x.Indices {
			n.Indices[i] = copyType(y)
		}
		return &n
	case *ast.ParenExpr:
		n := *x
		n.X = copyType(x.X)
		return &n
	case *ast.BinaryExpr:
		n := *x
		n.X, n.Y = copyType(x.X), copyType(x.Y)
		return &n
	case *ast.UnaryExpr:
		n := *x
		n.X = copyType(x.X)
		return &n
	}
	panic(fmt.Sprintf("rugaroo: copying %T", x))
}

func copyIdent(x *ast.Ident) *ast.Ident {
	if x == nil {
		return nil
	}
	n := *x
	return &n
}

func copyFields(fl *ast.FieldList) *ast.FieldList {
	if fl == nil {
		return nil
	}
	n := *fl
	if fl.List != nil {
		n.List = make([]*ast.Field, len(fl.List))
		for i, f := range fl.List {
			g := *f
			if f.Names != nil {
				g.Names = make([]*ast.Ident, len(f.Names))
				for j, nm := range f.Names {
					g.Names[j] = copyIdent(nm)
				}
			}
			g.Type = copyType(f.Type)
			if f.Tag != nil {
				t := *f.Tag
				g.Tag = &t
			}
			n.List[i] = &g
		}
	}
	return &n
}

// ifaceMethod is an interface method name(params) results.
func (c *Compiler) ifaceMethod(name, params, results string) *ast.Field {
	return &ast.Field{Names: []*ast.Ident{ast.NewIdent(name)}, Type: c.funcHead("", "_", "", params, results).Type}
}

// funcOf is a function declaration with its statements.
func (c *Compiler) funcOf(recv, name, tparams, params, results string, body ...ast.Stmt) *ast.FuncDecl {
	fd := c.funcHead(recv, name, tparams, params, results)
	fd.Body = &ast.BlockStmt{List: body}
	return fd
}
