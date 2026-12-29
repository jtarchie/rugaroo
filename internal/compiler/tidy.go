package compiler

import (
	"go/ast"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// tidyBody is a method's finished statements without what only the way they were written left in them, all of it code
// the Go linters reject (decision 603): a nil guard on a name already guarded, `!(!(x))`, `else { if }`, and a default
// for a parameter nothing reads (a gem's branch that read it did not compile). Nodes may be shared: it copies what it
// changes.
func tidyBody(list []ast.Stmt, params []Param) []ast.Stmt {
	t := &tidier{written: map[string]bool{}, defined: map[string]bool{}}
	for _, p := range params {
		t.defined[goLocalName(p.Name)] = true
	}
	for _, st := range list {
		inspectStmt(st, t.note)
	}
	list = t.list(list, map[string]bool{})
	for _, p := range params {
		if p.Default != nil {
			list = dropUnreadDefault(list, goLocalName(p.Name))
		}
	}
	return list
}

type tidier struct {
	code    []string        // the leaves that hold code, not one name
	written map[string]bool // names assigned, redeclared or whose address is taken: a guard on one says nothing later
	defined map[string]bool // the parameters, and names one `:=` declared: a second is another variable
}

func (t *tidier) note(n ast.Node) {
	name := func(x ast.Expr) {
		if s, ok := identText(x); ok {
			t.written[s] = true
		}
	}
	switch n := n.(type) {
	case *ast.Ident:
		if strings.ContainsAny(n.Name, " &(") {
			t.code = append(t.code, n.Name)
		}
	case *ast.AssignStmt:
		for _, l := range n.Lhs {
			s, ok := identText(l)
			switch {
			case !ok || n.Tok == token.DEFINE && isTemp(s):
			case n.Tok != token.DEFINE || t.defined[s]:
				t.written[s] = true
			default:
				t.defined[s] = true
			}
		}
	case *ast.ValueSpec:
		for _, id := range n.Names {
			t.written[id.Name] = true
		}
	case *ast.UnaryExpr:
		if n.Op == token.AND {
			name(n.X)
		}
	case *ast.RangeStmt:
		name(n.Key)
		name(n.Value)
	case *ast.IncDecStmt:
		name(n.X)
	case *ast.FuncType:
		if n.Params != nil {
			for _, fl := range n.Params.List {
				for _, id := range fl.Names {
					t.written[id.Name] = true
				}
			}
		}
	}
}

// inspectStmt is ast.Inspect over a statement tree with codegen's own nodes in it, which ast.Walk does not know.
func inspectStmt(root ast.Node, see func(ast.Node)) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch n := n.(type) {
		case nil, *commentStmt:
			return false
		case *leadStmt:
			inspectStmt(n.Stmt, see)
			return false
		case *notedStmt:
			inspectStmt(n.Stmt, see)
			return false
		case *closureExpr:
			inspectStmt(n.FuncLit, see)
			return false
		}
		see(n)
		return true
	})
}

// mayWrite: name is written, or a leaf's code may write or shadow it.
func (t *tidier) mayWrite(name string) bool {
	return t.written[name] || slices.ContainsFunc(t.code, func(s string) bool {
		return strings.Contains(s, name) && (strings.Contains(s, "func") || strings.Contains(s, "= ") || strings.Contains(s, "&"+name))
	})
}

// isName: an identifier that is one name, not a leaf holding code.
func isName(s string) bool { return !strings.ContainsAny(s, " .&*([{\"\n") }

// isTemp: a compiler temporary (`t12_`), declared once per function.
func isTemp(s string) bool {
	return len(s) > 2 && s[0] == 't' && strings.HasSuffix(s, "_") && strings.Trim(s[1:len(s)-1], "0123456789") == ""
}

func identText(x ast.Expr) (string, bool) {
	id, ok := x.(*ast.Ident)
	if !ok || id == nil {
		return "", false
	}
	return id.Name, true
}

// list tidies statements that run in order: a guard holds for what follows it and the blocks in that.
func (t *tidier) list(in []ast.Stmt, guarded map[string]bool) []ast.Stmt {
	guarded = maps.Clone(guarded)
	out := make([]ast.Stmt, 0, len(in))
	for _, st := range in {
		if name, ok := nilGuardOf(st); ok && !t.mayWrite(name) {
			if guarded[name] {
				continue
			}
			guarded[name] = true
		}
		out = append(out, t.stmt(st, guarded))
	}
	return out
}

// nilGuardOf is the name st raises NoMethodError on when nil: nilGuard's statement.
func nilGuardOf(st ast.Stmt) (string, bool) {
	i, ok := st.(*ast.IfStmt)
	if !ok || i.Init != nil || i.Else != nil || len(i.Body.List) != 1 {
		return "", false
	}
	cmp, ok := i.Cond.(*ast.BinaryExpr)
	if !ok || cmp.Op != token.EQL {
		return "", false
	}
	name, ok := identText(cmp.X)
	if y, isNil := identText(cmp.Y); !ok || !isNil || y != "nil" {
		return "", false
	}
	e, ok := i.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return "", false
	}
	p, ok := e.X.(*ast.CallExpr)
	if !ok || len(p.Args) != 1 {
		return "", false
	}
	fn, _ := identText(p.Fun)
	raise, ok := p.Args[0].(*ast.CallExpr)
	if !ok || fn != "panic" {
		return "", false
	}
	what, _ := identText(raise.Fun)
	return name, what == "rbNoMethod"
}

func (t *tidier) block(b *ast.BlockStmt, guarded map[string]bool) *ast.BlockStmt {
	if b == nil {
		return nil
	}
	cp := *b
	cp.List = t.list(b.List, guarded)
	return &cp
}

func (t *tidier) stmt(st ast.Stmt, guarded map[string]bool) ast.Stmt {
	switch s := st.(type) {
	case *ast.BlockStmt:
		return t.block(s, guarded)
	case *ast.IfStmt:
		cp := *s
		cp.Cond = unNot(s.Cond)
		cp.Body = t.block(s.Body, guarded)
		if s.Else != nil {
			cp.Else = t.stmt(s.Else, guarded)
			if b, ok := cp.Else.(*ast.BlockStmt); ok {
				if only := onlyIf(b.List); only != nil {
					cp.Else = only
				}
			}
		}
		return &cp
	case *ast.ForStmt:
		cp := *s
		cp.Body = t.block(s.Body, guarded)
		return &cp
	case *ast.RangeStmt:
		cp := *s
		cp.Body = t.block(s.Body, guarded)
		return &cp
	case *ast.SwitchStmt:
		cp := *s
		cp.Body = t.clauses(s.Body, guarded)
		return &cp
	case *ast.TypeSwitchStmt:
		cp := *s
		cp.Body = t.clauses(s.Body, guarded)
		return &cp
	}
	return st
}

func (t *tidier) clauses(b *ast.BlockStmt, guarded map[string]bool) *ast.BlockStmt {
	cp := *b
	cp.List = make([]ast.Stmt, len(b.List))
	for i, st := range b.List {
		cp.List[i] = st
		if cc, ok := st.(*ast.CaseClause); ok {
			c := *cc
			c.Body = t.list(cc.Body, guarded)
			cp.List[i] = &c
		}
	}
	return &cp
}

// unNot is x for `!(!(x))`.
func unNot(c ast.Expr) ast.Expr {
	inner := func(x ast.Expr) (ast.Expr, bool) {
		u, ok := x.(*ast.UnaryExpr)
		if !ok || u.Op != token.NOT {
			return nil, false
		}
		p, ok := u.X.(*ast.ParenExpr)
		if !ok {
			return nil, false
		}
		return p.X, true
	}
	if a, ok := inner(c); ok {
		if b, ok := inner(a); ok {
			return b
		}
	}
	return c
}

// onlyIf is the if without an else a block holds and nothing more: gocritic wants it hung on the else. Its //line goes,
// as an elsif's does.
func onlyIf(list []ast.Stmt) *ast.IfStmt {
	var only *ast.IfStmt
	for _, st := range list {
		if _, ok := st.(*commentStmt); ok {
			continue
		}
		i, ok := st.(*ast.IfStmt)
		if !ok || only != nil || i.Init != nil || i.Else != nil {
			return nil
		}
		only = i
	}
	return only
}

// dropUnreadDefault evaluates parameter name's default for its effects only when nothing else in the body names it; a
// nil one is dropped.
func dropUnreadDefault(list []ast.Stmt, name string) []ast.Stmt {
	at, uses := -1, 0
	count := func(n ast.Node) {
		if id, ok := n.(*ast.Ident); ok && (id.Name == name || !isName(id.Name) && regexp.MustCompile(`\b`+name+`\b`).MatchString(id.Name)) { // a leaf is an identifier that may hold code
			uses++
		}
	}
	for i, st := range list {
		if a := defaultFill(st, name); a != nil && at < 0 {
			at = i
			inspectStmt(a.Rhs[0], count)
			continue
		}
		inspectStmt(st, count)
	}
	if at < 0 || uses > 0 {
		return list
	}
	fill := *list[at].(*ast.IfStmt) //nolint:forcetypeassert // defaultFill matched it
	a := *defaultFill(&fill, name)
	out := append([]ast.Stmt(nil), list...)
	if s, ok := identText(a.Rhs[0]); ok && s == "nil" {
		return append(out[:at], out[at+1:]...)
	}
	a.Lhs = []ast.Expr{ast.NewIdent("_")}
	body := *fill.Body
	body.List = []ast.Stmt{&a}
	fill.Body = &body
	out[at] = &fill
	return out
}

// defaultFill is the assignment in `if rbArgc <= 0 { name = default }`.
func defaultFill(st ast.Stmt, name string) *ast.AssignStmt {
	i, ok := st.(*ast.IfStmt)
	if !ok || i.Else != nil || len(i.Body.List) != 1 {
		return nil
	}
	cond := goRender(i.Cond)
	a, ok := i.Body.List[0].(*ast.AssignStmt)
	if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 || a.Tok != token.ASSIGN || !strings.HasPrefix(cond, "rbArgc <= ") && !strings.HasPrefix(cond, "rbKw&") {
		return nil
	}
	if s, ok := identText(a.Lhs[0]); !ok || s != name {
		return nil
	}
	return a
}
