package compiler

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
)

// specializer is specializeSelf's state: the generic module funcs, one-parameter types' constraints, copies asked for.
type specializer struct {
	gens     map[string]*ast.FuncDecl
	elemCons map[string]string // a single-parameter generic type's constraint: Array -> comparable
	made     map[string]bool
	queue    []specReq
	ownEach  bool // Array_Each is the prelude's body
}

type specReq struct{ gen, name, container string }

// specializeSelf copies a module func per single-parameter container Self (decision 377): behind Self, Each() is a dictionary call whose closure escapes.
func specializeSelf(fset *token.FileSet, f *ast.File, labels map[string]string) error {
	s := &specializer{gens: map[string]*ast.FuncDecl{}, elemCons: map[string]string{}, made: map[string]bool{}}
	for _, d := range f.Decls {
		s.index(d)
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "Array_Each" && fd.Body != nil {
			s.ownEach = readsElems(fd.Body)
		}
	}
	for _, d := range f.Decls {
		s.rewrite(d)
	}
	for i := 0; len(s.queue) > 0; i++ { // copies are rewritten too, and may ask for more
		r := s.queue[0]
		s.queue = s.queue[1:]
		if s.gens[r.name] != nil { // a func of that name exists: leave the call generic
			continue
		}
		d, err := specCopy(fset, f, s.gens[r.gen], r.name, r.container, i)
		if err != nil {
			return err
		}
		if fd := d.Decls[0].(*ast.FuncDecl); r.container == "Array" && s.ownEach && blockLoopHelpers[r.name] != "Each" { //nolint:forcetypeassert // specCopy parsed a FuncDecl
			indexLoops(fd)
		}
		s.rewrite(d.Decls[0])
		merge(f, d)
		if l, ok := labels[r.gen]; ok {
			labels[r.name] = l
		}
	}
	return nil
}

func (s *specializer) index(d ast.Decl) {
	switch d := d.(type) {
	case *ast.FuncDecl:
		if selfElem(d) != "" {
			s.gens[d.Name.Name] = d
		}
	case *ast.GenDecl:
		for _, sp := range d.Specs {
			if ts, ok := sp.(*ast.TypeSpec); ok && ts.TypeParams != nil && len(ts.TypeParams.List) == 1 && len(ts.TypeParams.List[0].Names) == 1 {
				s.elemCons[ts.Name.Name] = types.ExprString(ts.TypeParams.List[0].Type)
			}
		}
	}
}

// rewrite turns each `M_X[*G[T], T, rest...]` under root into `M_X_onG[T, rest...]`, in place.
func (s *specializer) rewrite(root ast.Node) {
	ast.Inspect(root, func(n ast.Node) bool {
		x, ok := n.(*ast.IndexListExpr)
		if !ok {
			return true
		}
		fn, container, ok := s.target(x)
		if !ok {
			return true
		}
		name := fn + "_on" + container
		if !s.made[name] {
			s.made[name] = true
			s.queue = append(s.queue, specReq{fn, name, container})
		}
		x.X = &ast.Ident{NamePos: x.X.Pos(), Name: name}
		x.Indices = x.Indices[1:] // one index left prints as F[T], as an IndexExpr would
		return true
	})
}

// target is the module func and container of an instantiation the copy applies to.
func (s *specializer) target(x *ast.IndexListExpr) (fn, container string, ok bool) {
	id, ok := x.X.(*ast.Ident)
	if !ok || s.gens[id.Name] == nil || len(x.Indices) < 2 {
		return "", "", false
	}
	star, ok := x.Indices[0].(*ast.StarExpr)
	if !ok {
		return "", "", false
	}
	inst, ok := star.X.(*ast.IndexExpr)
	if !ok {
		return "", "", false
	}
	cont, ok := inst.X.(*ast.Ident)
	if !ok || types.ExprString(inst.Index) != types.ExprString(x.Indices[1]) {
		return "", "", false
	}
	if cons, ok := s.elemCons[cont.Name]; !ok || cons != elemConstraint(s.gens[id.Name]) { // the copy's E must satisfy the container's parameter
		return "", "", false
	}
	return id.Name, cont.Name, true
}

// selfElem is E of `M_X[Self M_Self[Self, E], E ...]`; the copy's first type parameter must be it.
func selfElem(d *ast.FuncDecl) string {
	if d.Recv != nil || d.Type.TypeParams == nil || len(d.Type.TypeParams.List) < 2 {
		return ""
	}
	first := d.Type.TypeParams.List[0]
	if len(first.Names) != 1 || first.Names[0].Name != "Self" {
		return ""
	}
	cons, ok := first.Type.(*ast.IndexListExpr)
	if !ok || len(cons.Indices) < 2 {
		return ""
	}
	if s, ok := cons.Indices[0].(*ast.Ident); !ok || s.Name != "Self" {
		return ""
	}
	e, ok := cons.Indices[1].(*ast.Ident)
	if !ok || d.Type.TypeParams.List[1].Names[0].Name != e.Name {
		return ""
	}
	return e.Name
}

func elemConstraint(d *ast.FuncDecl) string { return types.ExprString(d.Type.TypeParams.List[1].Type) }

// specCopy reprints gen with its comments, so the copy keeps the //line directives backtraces read; Self is replaced as a token.
func specCopy(fset *token.FileSet, f *ast.File, gen *ast.FuncDecl, name, container string, i int) (*ast.File, error) {
	src, err := printDecl(fset, gen, f.Comments)
	if err != nil {
		return nil, fmt.Errorf("specialize %s: %w", name, err)
	}
	t, err := parser.ParseFile(fset, fmt.Sprintf("spec%d.go", i), src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("specialize %s: %w", name, err)
	}
	d := t.Decls[0].(*ast.FuncDecl) //nolint:forcetypeassert // printed from a FuncDecl
	elem := selfElem(d)
	d.Name.Name = name
	d.Type.TypeParams.List = d.Type.TypeParams.List[1:]
	substSelf(d, container, elem)
	left := false
	ast.Inspect(d, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == "Self" {
			left = true
		}
		return !left
	})
	if left {
		return nil, fmt.Errorf("specialize %s: Self in a place substSelf does not rewrite", name)
	}
	return t, nil
}

// substSelf writes *container[elem] for each Self in the type slots under root.
func substSelf(root ast.Node, container, elem string) {
	sub := func(x *ast.Expr) {
		if id, ok := (*x).(*ast.Ident); ok && id.Name == "Self" {
			p := id.NamePos
			*x = &ast.StarExpr{Star: p, X: &ast.IndexExpr{X: &ast.Ident{NamePos: p, Name: container}, Lbrack: p, Index: &ast.Ident{NamePos: p, Name: elem}, Rbrack: p}}
		}
	}
	ast.Inspect(root, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Field:
			sub(&n.Type)
		case *ast.StarExpr:
			sub(&n.X)
		case *ast.ParenExpr:
			sub(&n.X)
		case *ast.IndexExpr:
			sub(&n.X)
			sub(&n.Index)
		case *ast.IndexListExpr:
			for i := range n.Indices {
				sub(&n.Indices[i])
			}
		case *ast.ArrayType:
			sub(&n.Elt)
		case *ast.MapType:
			sub(&n.Key)
			sub(&n.Value)
		case *ast.ChanType:
			sub(&n.Value)
		case *ast.Ellipsis:
			sub(&n.Elt)
		case *ast.CompositeLit:
			sub(&n.Type)
		case *ast.TypeAssertExpr:
			sub(&n.Type)
		case *ast.ValueSpec:
			sub(&n.Type)
		case *ast.CallExpr:
			sub(&n.Fun)
			for i := range n.Args {
				sub(&n.Args[i])
			}
		case *ast.CaseClause:
			for i := range n.List {
				sub(&n.List[i])
			}
		}
		return true
	})
}

func printDecl(fset *token.FileSet, d ast.Node, comments []*ast.CommentGroup) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("package main\n")
	err := printer.Fprint(&buf, fset, &printer.CommentedNode{Node: d, Comments: comments})
	return buf.Bytes(), err
}

// readsElems: body reads self.s, which only the prelude's Go can; a program's own `def each` cannot, and every Enumerable method must then call it, as in MRI.
func readsElems(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "s" && isIdent(sel.X, "self") {
			found = true
		}
		return !found
	})
	return found
}

// indexLoops: behind `range self.Each()` each element costs an iterator closure and a yield closure Go does not always inline (decision 588).
func indexLoops(d *ast.FuncDecl) {
	if d.Body == nil || len(d.Type.Params.List) == 0 || len(d.Type.Params.List[0].Names) != 1 || d.Type.Params.List[0].Names[0].Name != "self" {
		return
	}
	list := func(l []ast.Stmt) {
		for i := range l {
			l[i] = indexLoop(l[i])
		}
	}
	ast.Inspect(d.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BlockStmt:
			list(n.List)
		case *ast.CaseClause:
			list(n.Body)
		case *ast.CommClause:
			list(n.Body)
		case *ast.LabeledStmt:
			n.Stmt = indexLoop(n.Stmt)
		}
		return true
	})
}

// indexLoop re-reads the length each step, as Array#each does: the block may grow or clear the receiver.
func indexLoop(s ast.Stmt) ast.Stmt {
	r, ok := s.(*ast.RangeStmt)
	if !ok || r.Tok != token.DEFINE || r.Value != nil {
		return s
	}
	x, ok := r.Key.(*ast.Ident)
	if !ok || x.Name == "_" {
		return s
	}
	c, ok := r.X.(*ast.CallExpr)
	if !ok || len(c.Args) != 0 || len(r.Body.List) == 0 {
		return s
	}
	switch r.Body.List[len(r.Body.List)-1].(type) {
	case *ast.ReturnStmt, *ast.BranchStmt: // one element at most (`first`): as a plain for, the generated code's lint calls it a loop that never loops
		return s
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Each" || !isIdent(sel.X, "self") {
		return s
	}
	p := r.For
	id := func(name string) *ast.Ident { return &ast.Ident{NamePos: p, Name: name} }
	elems := func() ast.Expr { return &ast.SelectorExpr{X: id("self"), Sel: id("s")} }
	const i = "rbI_"
	bind := &ast.AssignStmt{Lhs: []ast.Expr{x}, TokPos: p, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.IndexExpr{X: elems(), Lbrack: p, Index: id(i), Rbrack: p}}}
	past := &ast.BinaryExpr{X: id(i), OpPos: p, Op: token.GEQ, Y: &ast.CallExpr{Fun: id("len"), Lparen: p, Args: []ast.Expr{elems()}, Rparen: p}}
	stop := &ast.IfStmt{If: p, Cond: past, Body: &ast.BlockStmt{Lbrace: p, List: []ast.Stmt{&ast.BranchStmt{TokPos: p, Tok: token.BREAK}}, Rbrace: p}}
	r.Body.List = append([]ast.Stmt{stop, bind}, r.Body.List...) // not a loop condition: the generated code's intrange lint would ask for `range len`, which reads the length once
	return &ast.ForStmt{
		For:  p,
		Init: &ast.AssignStmt{Lhs: []ast.Expr{id(i)}, TokPos: p, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.BasicLit{ValuePos: p, Kind: token.INT, Value: "0"}}},
		Post: &ast.IncDecStmt{X: id(i), TokPos: p, Tok: token.INC},
		Body: r.Body,
	}
}
