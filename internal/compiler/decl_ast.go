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
	if b.list == nil {
		var buf bytes.Buffer
		err := gofmtConfig.Fprint(&buf, token.NewFileSet(), fd)
		if err != nil {
			panic(fmt.Sprintf("rugaroo: printing a function header: %v", err))
		}
		c.out.WriteString(buf.String() + " {\n" + b.text + "}\n\n")
		return
	}
	out, err := printFunc(fd, b.list, b.lines)
	if err != nil {
		panic(fmt.Sprintf("rugaroo: printing %s: %v", fd.Name.Name, err))
	}
	c.out.WriteString(strings.TrimPrefix(out, "package p\n\n") + "\n")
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

// ifaceMethod is an interface method name(params) results.
func ifaceMethod(name, params, results string) *ast.Field {
	return &ast.Field{Names: []*ast.Ident{ast.NewIdent(name)}, Type: funcHead("", "_", "", params, results).Type}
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
	c.out.WriteString(printDeclNode(d, oneLine, note) + "\n")
}

func printDeclNode(d ast.Decl, oneLine bool, note string) string {
	fset := token.NewFileSet()
	p := newPlacer(fset, 16+4*declSize(d))
	pkg, at := p.next(), p.next()
	if note != "" {
		p.comments = append(p.comments, &ast.CommentGroup{List: []*ast.Comment{{Slash: p.file.LineStart(p.line) + token.Pos(p.width) - 1, Text: note}}})
	}
	var out ast.Decl
	switch d := d.(type) {
	case *ast.FuncDecl:
		fd, ft := *d, *d.Type
		ft.Func, fd.Type = at, &ft
		oneLineTypes(&ft, at)
		if oneLine {
			b := *d.Body
			b.Lbrace, b.Rbrace = at, at
			fd.Body = &b
		} else {
			fd.Body = p.block(d.Body, at)
		}
		out = &fd
	case *ast.GenDecl:
		g := *d
		g.TokPos = at
		g.Specs = make([]ast.Spec, len(d.Specs))
		for i, s := range d.Specs {
			g.Specs[i] = s
			if ts, ok := s.(*ast.TypeSpec); ok {
				t := *ts
				t.Type = p.fields(ts.Type, at, oneLine)
				g.Specs[i] = &t
			}
		}
		out = &g
	}
	file := &ast.File{Package: pkg, Name: &ast.Ident{Name: "p", NamePos: pkg}, Decls: []ast.Decl{out}, Comments: p.comments}
	var b bytes.Buffer
	err := gofmtConfig.Fprint(&b, fset, file)
	if err != nil {
		panic(fmt.Sprintf("rugaroo: printing a declaration: %v", err))
	}
	return strings.TrimPrefix(b.String(), "package p\n\n")
}

// fields places a struct's or interface's braces at open and its fields on one line or one each.
func (p *placer) fields(typ ast.Expr, open token.Pos, oneLine bool) ast.Expr {
	place := func(fl *ast.FieldList) *ast.FieldList {
		c := *fl
		c.Opening = open
		c.List = make([]*ast.Field, len(fl.List))
		for i, f := range fl.List {
			g := *f
			oneLineTypes(g.Type, p.here())
			if !oneLine {
				at := p.next()
				oneLineTypes(g.Type, at)
				if len(g.Names) > 0 {
					id := *g.Names[0]
					id.NamePos = at
					g.Names = append([]*ast.Ident{&id}, g.Names[1:]...)
				} else {
					g.Type = leftAt(g.Type, at)
				}
			}
			c.List[i] = &g
		}
		c.Closing = open
		if !oneLine {
			c.Closing = p.next()
		}
		return &c
	}
	switch t := typ.(type) {
	case *ast.StructType:
		c := *t
		c.Struct, c.Fields = open, place(t.Fields)
		return &c
	case *ast.InterfaceType:
		c := *t
		c.Interface, c.Methods = open, place(t.Methods)
		return &c
	}
	return typ
}

// ctorOf is a container class's constructor, one line: name[tparams]() *inst returning &inst{} or &inst{embed: *init()}.
func ctorOf(name, tparams, inst, embed string, init ast.Expr) *ast.FuncDecl {
	lit := &ast.CompositeLit{Type: goExpr(inst)}
	if embed != "" {
		lit.Elts = []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent(embed), Value: &ast.StarExpr{X: callOf(init)}}}
	}
	return funcOf("", name, tparams, "", "*"+inst, retX(&ast.UnaryExpr{Op: token.AND, X: lit}))
}

// ret0 returns the zero value of the Go type goType.
func ret0(goType string) ast.Stmt { return retX(goExpr(goZero(goType))) }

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
			n += stmtsSize(s.Body)
		case *ast.LabeledStmt:
			n += stmtsSize([]ast.Stmt{s.Stmt})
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
