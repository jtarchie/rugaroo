package layout

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

// method is a free function written as a method of its first parameter.
type method struct {
	typ  types.Object // the receiver's type
	name string
}

// methods finds the functions the compiler wrote free only because a method can be overridden or asked for through an
// interface: Billing_Invoice_Split(self *Billing_Invoice) becomes (self *Billing_Invoice) Split(). A name the program asks any
// type for, or the type already has, is left alone, so no type gains a method some code could notice. A gem's stay as they
// are: which names are asked for depends on the user's code, and a gem's text must not.
func (s *splitter) methods() {
	asked := map[string]bool{}
	ast.Inspect(s.file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.InterfaceType:
			for _, m := range n.Methods.List {
				for _, id := range m.Names {
					asked[id.Name] = true
				}
			}
		case *ast.SelectorExpr:
			asked[n.Sel.Name] = true
		}
		return true
	})
	for _, d := range s.decls {
		fd, ok := d.node.(*ast.FuncDecl)
		if !ok || fd.Recv != nil || fd.Type.TypeParams != nil || fd.Body == nil || d.hook != "" || d.owner == "" || s.stable(d.unit) || d.objs[0] == nil {
			continue
		}
		ps := fd.Type.Params.List
		if len(ps) == 0 || len(ps[0].Names) != 1 || ps[0].Names[0].Name != "self" {
			continue
		}
		star, ok := ps[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		id, ok := star.X.(*ast.Ident)
		if !ok {
			continue
		}
		t := s.info.Uses[id]
		if t == nil || s.of[t] == nil || s.of[t].unit != d.unit {
			continue
		}
		name, ok := strings.CutPrefix(fd.Name.Name, t.Name()+"_")
		if !ok || !ast.IsExported(name) || asked[name] {
			continue
		}
		if o, _, _ := types.LookupFieldOrMethod(types.NewPointer(t.Type()), true, s.pkg, name); o != nil {
			continue
		}
		s.meth[d.objs[0]] = method{typ: t, name: name}
	}
}

// rewrite is the edits of a node that is more than a name: a call of a function that is now a method, and an accessor that
// returns its own receiver (self._Foo().x is self.x). It reports the identifiers it consumed.
func (s *splitter) rewrite(n ast.Node, gone map[*ast.Ident]bool) []edit {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return nil
	}
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok && len(call.Args) == 0 && s.returnsSelf(sel) {
		gone[sel.Sel] = true
		return []edit{{s.off(sel.X.End()), s.off(call.End()), ""}}
	}
	id, ok := call.Fun.(*ast.Ident)
	if !ok || len(call.Args) == 0 {
		return nil
	}
	m, ok := s.meth[s.info.Uses[id]]
	if !ok {
		return nil
	}
	recv := call.Args[0]
	if call.Ellipsis != token.NoPos && len(call.Args) == 1 {
		return nil
	}
	open, end := "", ""
	switch x := recv.(type) {
	case *ast.Ident:
		if x.Name == "nil" {
			return nil // (*T).M(nil), as ident writes it
		}
	case *ast.SelectorExpr, *ast.CallExpr, *ast.IndexExpr, *ast.ParenExpr:
	default:
		open, end = "(", ")"
	}
	gone[id] = true
	next := call.Rparen
	if len(call.Args) > 1 {
		next = call.Args[1].Pos()
	}
	return []edit{{s.off(call.Pos()), s.off(recv.Pos()), open}, {s.off(recv.End()), s.off(next), end + "." + m.name + "("}}
}

// returnsSelf reports x._T where x is a *T whose _T returns its receiver.
func (s *splitter) returnsSelf(sel *ast.SelectorExpr) bool {
	t := s.info.Types[sel.X].Type
	p, ok := t.(*types.Pointer)
	if !ok {
		return false
	}
	n, ok := p.Elem().(*types.Named)
	if !ok || n.Obj().Pkg() != s.pkg || sel.Sel.Name != "_"+n.Obj().Name() {
		return false
	}
	o, _, _ := types.LookupFieldOrMethod(p, true, s.pkg, sel.Sel.Name)
	d := s.of[o]
	if d == nil || d.recv != n.Obj() {
		return false
	}
	body := d.node.(*ast.FuncDecl).Body
	if len(body.List) != 1 {
		return false
	}
	r, ok := body.List[0].(*ast.ReturnStmt)
	if !ok || len(r.Results) != 1 {
		return false
	}
	id, ok := r.Results[0].(*ast.Ident)
	return ok && id.Name == "self"
}
