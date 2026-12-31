package layout

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
)

// The tables of the closed world list what every package has, so the package that holds one names those above it. Here each
// takes the entries of its own package only and the rest are added when the program starts, so a package's text does not
// change with the packages above it (#304).

// subclassLists finds the lists of subclasses in the classes' descriptors: a parent's names its children, which their packages
// import it for. deps leaves them out, and raiseLists moves those that name a package above to package main.
func (s *splitter) subclassLists() {
	for _, d := range s.decls {
		lit := varLit(d)
		if lit == nil {
			continue
		}
		if t, ok := lit.Type.(*ast.Ident); !ok || t.Name != "rbClassDesc" {
			continue
		}
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			if k, ok := kv.Key.(*ast.Ident); ok && (k.Name == "descSubclasses" || k.Name == "descDescendants") {
				s.lists[kv] = false
			}
		}
	}
}

// varLit is the composite literal a one-variable declaration sets, or nil.
func varLit(d *decl) *ast.CompositeLit {
	g, ok := d.node.(*ast.GenDecl)
	if !ok || g.Tok != token.VAR || len(g.Specs) != 1 {
		return nil
	}
	v, ok := g.Specs[0].(*ast.ValueSpec)
	if !ok || len(v.Values) != 1 {
		return nil
	}
	lit, _ := v.Values[0].(*ast.CompositeLit)
	return lit
}

// raiseLists marks the lists that name a class of a package their own may not import, for package main to set whole: only
// there is the order over all the packages known, which Class#subclasses keeps.
func (s *splitter) raiseLists() {
	if len(s.lists) == 0 {
		return
	}
	defer clear(s.sets)
	g := s.reach()
	for _, d := range s.decls {
		lit := varLit(d)
		if lit == nil || d.unit == mainUnit {
			continue
		}
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if _, list := s.lists[kv]; !ok || !list {
				continue
			}
			above := func(n ast.Node) bool {
				return s.firstAbove(n, func(u string) bool { return u == d.unit || d.unit != rtUnit && g[d.unit][u] }) != nil
			}
			if !above(kv.Value) {
				continue
			}
			s.lists[kv] = true
			if l, ok := kv.Value.(*ast.CompositeLit); ok && s.stable(d.unit) { // its text keeps what is not above it, whatever is
				s.keepBelow(l, above)
			}
		}
	}
}

// keepBelow drops the elements of a raised list that name a package above, when some do not.
func (s *splitter) keepBelow(l *ast.CompositeLit, above func(ast.Node) bool) {
	drops := map[ast.Node]token.Pos{}
	for i, e := range l.Elts {
		if above(e) {
			to := l.Rbrace
			if i+1 < len(l.Elts) {
				to = l.Elts[i+1].Pos()
			}
			drops[e] = to
		}
	}
	if len(drops) < len(l.Elts) {
		s.partial[l] = true
		maps.Copy(s.drop, drops)
	}
}

// raised reports a position inside a list package main sets.
func (s *splitter) raised(d *decl, p token.Pos) bool {
	if len(s.lists) == 0 {
		return false
	}
	return slices.ContainsFunc(s.setLists(d), func(kv *ast.KeyValueExpr) bool { return p >= kv.Pos() && p < kv.End() })
}

// setLists are d's lists that package main sets.
func (s *splitter) setLists(d *decl) []*ast.KeyValueExpr {
	l, ok := s.sets[d]
	if ok {
		return l
	}
	if lit := varLit(d); lit != nil {
		for _, e := range lit.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok && s.lists[kv] {
				l = append(l, kv)
			}
		}
	}
	s.sets[d] = l
	return l
}

// cut is the edit that takes a raised list out of its descriptor.
func (s *splitter) cut(d *decl, kv *ast.KeyValueExpr) edit {
	lit := varLit(d)
	next := lit.Rbrace
	if i := slices.Index(lit.Elts, ast.Expr(kv)); i+1 < len(lit.Elts) {
		next = lit.Elts[i+1].Pos()
	}
	return edit{s.off(kv.Pos()), s.off(next), ""}
}

// writeLists writes package main's init that sets the raised lists.
func (s *splitter) writeLists(hooks *hookFiles) {
	var b bytes.Buffer
	imports := map[string]bool{}
	for _, d := range s.decls {
		lit := varLit(d)
		if lit == nil {
			continue
		}
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok || !s.lists[kv] {
				continue
			}
			key := kv.Key.(*ast.Ident).Name
			fmt.Fprintf(&b, "\t%s.%s = %s\n", s.qualified(d.objs[0], mainUnit, imports), cmp.Or(s.member[key], key),
				s.text(s.off(kv.Value.Pos()), s.off(kv.Value.End()), d, mainUnit, imports))
		}
	}
	if b.Len() > 0 {
		f := hooks.of(mainUnit)
		maps.Copy(f.imports, imports)
		f.body.WriteString("\n// The subclasses of classes in the packages below, newest first over the whole program.\nfunc init() {\n" + b.String() + "}\n")
	}
}

// gemUnits is the packages that hold gem code alone. A class whose //line says no gem is one's when its namespace is.
func (s *splitter) gemUnits() map[string]bool {
	gems := map[string]bool{}
	for _, c := range s.classes {
		u := s.unitOf(c)
		was, seen := gems[u]
		gems[u] = s.gemClass(c) && (was || !seen)
	}
	for _, d := range s.decls { // a gem of functions alone
		if _, seen := gems[d.unit]; !seen && d.unit == s.mergedUnit(gemOf(d.file)) {
			gems[d.unit] = true
		}
	}
	gems[mainUnit] = false
	return gems
}

func (s *splitter) gemClass(c string) bool {
	return gemOf(s.from[c]) != "" || gemOf(s.from[root(c)]) != "" || s.anon[c] != ""
}

// anonymousClasses finds the gem namespace each anonymous class (Class.new, Struct.new) goes with: the one every named class of
// its file is in. The //line of a file a gem autoloads has no path that names the gem.
func (s *splitter) anonymousClasses() {
	roots := map[string]string{} // by file; "" when its classes are in several
	for _, d := range s.decls {
		if !d.ownLine || d.owner == "" || anonymous(d.owner) {
			continue
		}
		r := root(d.owner)
		if in, ok := roots[d.file]; ok && in != r || gemOf(s.from[r]) == "" {
			r = ""
		}
		roots[d.file] = r
	}
	for _, c := range s.classes {
		if anonymous(c) && roots[s.from[c]] != "" {
			s.anon[c] = roots[s.from[c]]
		}
	}
}

func anonymous(class string) bool {
	return strings.HasPrefix(class, "RbMacro") || strings.HasPrefix(class, "RbAnon")
}

// needs calls f for each declaration the import graph has d's package import for d. A gem's function whose body alone names the
// user's code (a switch over a class's subclasses) does not import it: its body moves to package main (hooks).
func (s *splitter) needs(d *decl, f func(*decl)) {
	if d.owner == "" || !s.gems[d.unit] || !s.canHook(d) {
		s.deps(d.node, f)
		return
	}
	users := map[string]bool{}
	for _, n := range d.surface() {
		s.deps(n, func(x *decl) { users[x.unit] = true })
	}
	s.deps(d.node, func(x *decl) {
		if s.gems[x.unit] || x.unit == rtUnit || users[x.unit] {
			f(x)
		}
	})
}

// widen finds the parameters of gem functions typed as a user class's interface, which inference gave a setter only the user's
// class is passed to, and writes them any where that changes nothing: the function is only ever called, and does no more with
// the parameter than store or return it as any. The value is the same one, and the call's own conversion stays.
func (s *splitter) widen() {
	params := map[types.Object][]*ast.Ident{} // the types to widen, by function
	for _, d := range s.decls {
		fd, ok := d.node.(*ast.FuncDecl)
		if !ok || fd.Recv != nil || fd.Body == nil || gemOf(d.file) == "" {
			continue
		}
		for _, p := range fd.Type.Params.List {
			t, ok := p.Type.(*ast.Ident)
			if !ok || len(p.Names) != 1 {
				continue
			}
			x := s.of[s.info.Uses[t]]
			if x == nil || !x.isType() || x.owner == "" || s.gemClass(x.owner) || !types.IsInterface(x.objs[0].Type()) {
				continue
			}
			if s.onlyStored(fd, s.info.Defs[p.Names[0]]) {
				params[d.objs[0]] = append(params[d.objs[0]], t)
			}
		}
	}
	if len(params) == 0 {
		return
	}
	called := map[*ast.Ident]bool{}
	ast.Inspect(s.file, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fun := c.Fun
		switch x := fun.(type) {
		case *ast.IndexExpr:
			fun = x.X
		case *ast.IndexListExpr:
			fun = x.X
		}
		if id, ok := fun.(*ast.Ident); ok {
			called[id] = true
		}
		return true
	})
	for id, o := range s.info.Uses {
		if params[o] != nil && !called[id] {
			delete(params, o)
		}
	}
	for _, ps := range params {
		for _, t := range ps {
			s.wide[t] = true
		}
	}
}

// onlyStored reports that fd only assigns v to places typed any.
func (s *splitter) onlyStored(fd *ast.FuncDecl, v types.Object) bool {
	if v == nil {
		return false
	}
	ok := map[*ast.Ident]bool{}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if a, is := n.(*ast.AssignStmt); is && a.Tok == token.ASSIGN && len(a.Lhs) == len(a.Rhs) {
			for i, r := range a.Rhs {
				if id, is := r.(*ast.Ident); is && isAny(s.info.Types[a.Lhs[i]].Type) {
					ok[id] = true
				}
			}
		}
		return true
	})
	all := true
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if id, is := n.(*ast.Ident); is && s.info.Uses[id] == v && !ok[id] {
			all = false
		}
		return all
	})
	return all
}

func isAny(t types.Type) bool {
	if t == nil {
		return false
	}
	if _, ok := t.(*types.TypeParam); ok {
		return false
	}
	i, ok := t.Underlying().(*types.Interface)
	return ok && i.Empty()
}

const (
	litsVar   = "rbStringLits" // the string literals of the Ruby program
	frozenVar = "rbFrozenLits" // the set of them String#frozen? asks
)

// shareLiterals gives each package the literals of rbStringLits its own code spells. The runtime and the gems take only what
// reads as a Ruby literal there (a String constant), so that the user's code using a word their Go has too (a method's name)
// does not change them. What no package claims is package main's.
func (s *splitter) shareLiterals() {
	table := s.of[s.pkg.Scope().Lookup(litsVar)]
	if table == nil || s.pkg.Scope().Lookup(frozenVar) == nil || table.unit == mainUnit {
		return
	}
	lit := varLit(table)
	if lit == nil {
		return
	}
	listed := map[string]bool{}
	for _, e := range lit.Elts {
		listed[e.(*ast.BasicLit).Value] = true
	}
	s.lits = map[string][]string{}
	in := map[string]map[string]bool{}
	claimed := map[string]bool{}
	claim := func(u, l string) {
		if in[u] == nil {
			in[u] = map[string]bool{}
		}
		in[u][l], claimed[l] = true, true
	}
	for _, d := range s.decls {
		if d == table {
			continue
		}
		ast.Inspect(d.node, func(n ast.Node) bool {
			b, ok := n.(*ast.BasicLit)
			if !ok || b.Kind != token.STRING || !listed[b.Value] {
				return true
			}
			u := s.home(d, b.Pos())
			if own := u == rtUnit || s.gems[u]; !own || s.rubyLiteral(d, b) {
				claim(u, b.Value)
			}
			return true
		})
	}
	for _, e := range lit.Elts { // the table's order
		l := e.(*ast.BasicLit).Value
		if !claimed[l] {
			claim(mainUnit, l)
		}
		for u, ls := range in {
			if ls[l] {
				s.lits[u] = append(s.lits[u], l)
			}
		}
	}
}

// rubyLiteral reports a literal of a method from a Ruby file whose type is String.
func (s *splitter) rubyLiteral(d *decl, b *ast.BasicLit) bool {
	if !d.ownLine || strings.HasPrefix(d.file, "prelude/go/") {
		return false
	}
	n, ok := s.info.Types[b].Type.(*types.Named)
	return ok && n.Obj().Name() == "String" && n.Obj().Pkg() == s.pkg
}

// writeLiterals writes the runtime's table with its own literals, and in every other package a variable that adds the
// package's: Go sets a package's variables in the order of its files, so this one, in the first, is before any code that could ask.
func (s *splitter) writeLiterals(get func(string) *outFile) {
	scope := s.pkg.Scope()
	name := func(n string) string { return cmp.Or(s.names[scope.Lookup(n)], n) }
	add := "AddLiterals"
	for scope.Lookup(add) != nil || slices.ContainsFunc(scope.Names(), func(n string) bool { return s.names[scope.Lookup(n)] == add }) {
		add += "_"
	}
	rt := get(s.dir(rtUnit) + "literals.go")
	rt.imports[`"unsafe"`] = true
	fmt.Fprintf(&rt.body, `
// %[1]s adds a package's string literals to the runtime's own, before the program starts.
func %[1]s(lits []string) bool {
	for _, l := range lits {
		%[2]s[%[3]s{unsafe.StringData(l), len(l)}] = struct{}{} //nolint:gosec // identity only
	}
	return true
}

var %[4]s = [...]string{%[5]s}
`, add, name(frozenVar), name("rbStrID"), name(litsVar), lines(s.lits[rtUnit]))
	for u, lits := range s.lits {
		if u == rtUnit {
			continue
		}
		f := get(s.dir(u) + "0_literals.go")
		s.importUnit(rtUnit, u, f.imports)
		fmt.Fprintf(&f.body, "\nvar _ = %s.%s([]string{%s})\n", s.alias(rtUnit, u), add, lines(lits))
	}
}

// lines is one literal a line, so that a changed one is one line of a diff.
func lines(lits []string) string {
	if len(lits) == 0 {
		return ""
	}
	return "\n\t" + strings.Join(lits, ",\n\t") + ",\n"
}
