package layout

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// The runtime's package and the gems' are the stable ones: an edit of the program's own code leaves their text alone, so Go
// does not build them again. What the closed world writes into them that knows the user's classes moves up to package main: the
// arm of a switch (splitBody), a class's entry in a table (ids.go), a function only the user's code calls (raiseDispatchers).
// What package main would hold that knows none of them moves down (lower, loadChunks).

// stable reports a package that must not change with the user's code.
func (s *splitter) stable(unit string) bool { return unit == rtUnit || s.gems[unit] }

// dynUnit holds the dispatchers only user code calls, when a package below main is among the callers.
const dynUnit = "dyn"

// alwaysHook are the runtime's switches over every class or method name of the program. Each is a hook whether or not the
// program adds an arm today, so that the first class or method that does changes package main alone.
var alwaysHook = map[string]bool{
	"rbClassOf": true, "rbMDumpObjGen": true, "rbMLoadObjGen": true, "rbSendByName": true, "rbResponds_byName": true, "Object_Meta._Consts": true,
}

// byName are the ones whose arms call every dispatcher: an arm goes where its dispatcher does.
var byName = map[string]bool{"rbSendByName": true, "rbResponds_byName": true}

// raiseDispatchers takes the dispatchers of names only user code calls or defines (rbDynWave, rbRespondsWave) out of the
// runtime: to package main, or to a package of their own when one below main calls them. One that a class of the runtime or a
// gem has a method for stays, since it is there without the user's code, for a call by name.
func (s *splitter) raiseDispatchers() {
	can := s.dispatchers()
	calls := map[*decl][]*decl{}
	var stay, raise []*decl
	low := false // a package below main calls one
	for _, d := range s.decls {
		if byName[d.name()] {
			continue
		}
		s.deps(d.node, func(x *decl) {
			switch {
			case !can[x] || x == d:
			case can[d]:
				calls[d] = append(calls[d], x)
			case s.stable(d.unit):
				stay = append(stay, x)
			default:
				raise = append(raise, x)
				low = low || d.unit != mainUnit
			}
		})
	}
	methods := map[string]bool{} // of the types' that dispatchers ask for: true for a stable package's
	for _, d := range s.decls {
		if fd, ok := d.node.(*ast.FuncDecl); ok && d.recv != nil {
			n := strings.TrimPrefix(fd.Name.Name, "_")
			methods[n] = methods[n] || s.stable(d.unit)
		}
	}
	for d := range can {
		below, user := s.answers(d, methods)
		if below {
			stay = append(stay, d)
		} else if user {
			raise = append(raise, d)
		}
	}
	reach := func(from []*decl) map[*decl]bool {
		seen := map[*decl]bool{}
		for len(from) > 0 {
			d := from[len(from)-1]
			from = from[:len(from)-1]
			if !seen[d] {
				seen[d] = true
				from = append(from, calls[d]...)
			}
		}
		return seen
	}
	kept := reach(stay)
	for d := range reach(raise) {
		if !kept[d] {
			d.unit = cond(low, dynUnit, mainUnit)
		}
	}
}

// dispatchers are the runtime's functions the compiler writes for one method name.
func (s *splitter) dispatchers() map[*decl]bool {
	can := map[*decl]bool{}
	for _, d := range s.decls {
		fd, ok := d.node.(*ast.FuncDecl)
		if !ok || d.unit != rtUnit || fd.Recv != nil || d.ownLine || byName[d.name()] || strings.HasPrefix(d.file, "prelude/go/") {
			continue
		}
		if isDispatcher(d.name()) {
			can[d] = true
		}
	}
	return can
}

func isDispatcher(fn string) bool {
	return strings.HasPrefix(fn, "rbDyn") || strings.HasPrefix(fn, "rbResponds") || strings.HasPrefix(fn, "rbHas_")
}

// answers reports whether a class of the stable packages, or of the user's, has a method for dispatcher d.
func (s *splitter) answers(d *decl, methods map[string]bool) (below, user bool) {
	if n, ok := strings.CutPrefix(d.name(), "rb"); ok {
		if b, ok := methods[n]; ok {
			below, user = b, !b
		}
	}
	ast.Inspect(d.node, func(n ast.Node) bool {
		if b, ok := n.(*ast.BasicLit); ok {
			if id, ok := s.ids.lits[b]; ok {
				in := s.stable(s.ids.unit[id])
				below, user = below || in, user || !in
			}
		}
		return true
	})
	s.deps(d.node, func(x *decl) {
		below, user = below || s.gems[x.unit], user || !s.stable(x.unit)
	})
	return below, user
}

// order numbers the stable packages, each after the ones it imports. A package may be given code that names any below it.
func (s *splitter) order() {
	g := map[string]map[string]bool{}
	for u, gem := range s.gems {
		if gem {
			g[u] = map[string]bool{}
		}
	}
	for _, d := range s.decls {
		if g[d.unit] != nil {
			s.needs(d, func(x *decl) {
				if g[x.unit] != nil {
					g[d.unit][x.unit] = true
				}
			})
		}
	}
	s.rank = map[string]int{rtUnit: 0}
	for i, c := range components(g) { // each component is one package: the cycles are merged
		s.rank[c[0]] = i + 1
	}
}

// lower is the package for code of unit's that names units: the highest of them when all are stable, else package main.
func (s *splitter) lower(units map[string]bool) string {
	top := rtUnit
	for u := range units {
		r, ok := s.rank[u]
		if !ok {
			return mainUnit
		}
		if r > s.rank[top] {
			top = u
		}
	}
	return top
}

// unitsOf is the packages n names. A class ID names its class's: package main's, for a user's class, when an arm is that
// class's alone.
func (s *splitter) unitsOf(n ast.Node, own string) map[string]bool {
	units := map[string]bool{own: true}
	s.deps(n, func(x *decl) { units[x.unit] = true })
	ast.Inspect(n, func(n ast.Node) bool {
		if s.drop[n] != token.NoPos || s.lifted[n] != nil {
			return false
		}
		switch n := n.(type) {
		case *ast.CaseClause:
			if s.userIDs(n) {
				units[mainUnit] = true
			}
		case *ast.BinaryExpr:
			if isClassID(n.X) && s.userID(n.Y) {
				units[mainUnit] = true
			}
		}
		return true
	})
	return units
}

func (s *splitter) allStable(units map[string]bool) bool {
	for u := range units {
		if !s.stable(u) {
			return false
		}
	}
	return true
}

// userPart is what package main puts in front of a hooked function's body: the arms that name the user's classes.
type userPart struct {
	stmts []ast.Stmt        // the body's statements that hold the arms
	last  []ast.Stmt        // what follows a switch whose arms here do not return
	arms  map[ast.Node]bool // the clauses, or whole statements
	falls bool              // one of them does not return
	drops map[ast.Node]token.Pos
}

// leaves reports that unit's text leaves n out.
func (s *splitter) leaves(n ast.Node, unit string) bool {
	return s.drop[n] != token.NoPos && s.stable(unit)
}

// splitBody gives package main the arms of d's body that know the user's classes, when the body is a sequence of switches (or
// ifs) on what d was given and those arms can be asked first: they match nothing an arm before them does.
func (s *splitter) splitBody(d *decl) bool {
	fd := d.node.(*ast.FuncDecl)
	l := &userPart{arms: map[ast.Node]bool{}, drops: map[ast.Node]token.Pos{}}
	answers := false // a statement above may answer for a value of an arm's
	lastArm := 0
	for i, st := range fd.Body.List {
		if s.allStable(s.unitsOf(st, d.unit)) {
			switch {
			case s.testsID(st): // for a class of its own
			case s.onIDs(st): // writeUserPart sends on what it lists
				l.stmts = append(l.stmts, st)
			default:
				answers = true
			}
			continue
		}
		if answers || l.falls || !s.splitStmt(st, d, l) {
			return false
		}
		l.stmts = append(l.stmts, st)
		lastArm = i
	}
	l.stmts = slices.DeleteFunc(l.stmts, func(st ast.Stmt) bool { return st.Pos() > fd.Body.List[lastArm].Pos() })
	if len(l.arms) == 0 || s.usesOuter(l.stmts, fd.Body.List) {
		return false
	}
	if l.falls {
		l.last = fd.Body.List[lastArm+1:]
		if len(l.stmts) > 1 || s.usesOuter(l.last, fd.Body.List[:lastArm+1]) {
			return false
		}
	}
	maps.Copy(s.drop, l.drops)
	if !s.allStable(s.unitsOf(fd.Body, d.unit)) {
		for n := range l.drops {
			delete(s.drop, n)
		}
		return false
	}
	d.user = l
	return true
}

// has reports a position in one of the arms.
func (l *userPart) has(p token.Pos) bool {
	for n := range l.arms {
		if p >= n.Pos() && p < n.End() {
			return true
		}
	}
	return false
}

// usesOuter reports that one of sts uses a local another statement of the body declares.
func (s *splitter) usesOuter(sts, body []ast.Stmt) bool {
	from := map[types.Object]ast.Stmt{}
	for _, st := range body {
		ast.Inspect(st, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && s.info.Defs[id] != nil {
				from[s.info.Defs[id]] = st
			}
			return true
		})
	}
	outer := false
	for _, st := range sts {
		ast.Inspect(st, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				if in, ok := from[s.info.Uses[id]]; ok && in != st {
					outer = true
				}
			}
			return !outer
		})
	}
	return outer
}

// onIDs reports `if id, ok := x.(interface{ _ClassID() int }); ok { switch id._ClassID() {...} }`.
func (s *splitter) onIDs(st ast.Stmt) bool {
	sw, ok := onlySwitch(st).(*ast.SwitchStmt)
	return ok && isClassID(sw.Tag) && !hasDefault(sw.Body)
}

// testsID reports `if v, ok := x.(interface{ _ClassID() int }); ok && v._ClassID() == N { ... }`.
func (s *splitter) testsID(st ast.Stmt) bool {
	f, ok := st.(*ast.IfStmt)
	if !ok || f.Else != nil {
		return false
	}
	and, ok := f.Cond.(*ast.BinaryExpr)
	if !ok || and.Op != token.LAND {
		return false
	}
	eq, ok := and.Y.(*ast.BinaryExpr)
	return ok && eq.Op == token.EQL && isClassID(eq.X)
}

// onlySwitch is the switch st is, or is an if around.
func onlySwitch(st ast.Stmt) ast.Stmt {
	if f, ok := st.(*ast.IfStmt); ok && f.Else == nil && len(f.Body.List) == 1 {
		st = f.Body.List[0]
	}
	switch st.(type) {
	case *ast.SwitchStmt, *ast.TypeSwitchStmt:
		return st
	}
	return nil
}

// hasDefault reports a default arm that does something.
func hasDefault(b *ast.BlockStmt) bool {
	return slices.ContainsFunc(b.List, func(st ast.Stmt) bool {
		c := st.(*ast.CaseClause)
		return c.List == nil && len(c.Body) > 0
	})
}

func (s *splitter) splitStmt(st ast.Stmt, d *decl, l *userPart) bool {
	if f, ok := st.(*ast.IfStmt); ok && onlySwitch(st) == nil { // if v, ok := x.(*User); ok { return ... }
		if f.Else != nil || !returns(f.Body.List) {
			return false
		}
		l.arms[st], l.drops[st] = true, st.End()
		return true
	}
	var body *ast.BlockStmt
	var head []ast.Node
	sw := onlySwitch(st)
	if f, ok := st.(*ast.IfStmt); ok {
		head = append(head, f.Init, f.Cond)
	}
	ids := false
	switch sw := sw.(type) {
	case *ast.SwitchStmt:
		if sw.Init != nil || sw.Tag == nil {
			return false
		}
		body, ids = sw.Body, isClassID(sw.Tag)
		head = append(head, sw.Tag)
	case *ast.TypeSwitchStmt:
		if sw.Init != nil {
			return false
		}
		body = sw.Body
		head = append(head, sw.Assign)
	default:
		return false
	}
	for _, h := range head {
		if h != nil && !s.allStable(s.unitsOf(h, d.unit)) {
			return false
		}
	}
	return s.splitClauses(body, ids, sw != st, d, l)
}

func (s *splitter) splitClauses(body *ast.BlockStmt, ids, inIf bool, d *decl, l *userPart) bool {
	var before []*types.Interface // what the arms before it match by
	for i, c := range body.List {
		c := c.(*ast.CaseClause)
		next := body.Rbrace
		if i+1 < len(body.List) {
			next = body.List[i+1].Pos()
		}
		if s.allStable(s.unitsOf(c, d.unit)) {
			for _, e := range c.List {
				if t := s.info.Types[e]; t.IsType() && types.IsInterface(t.Type) {
					before = append(before, t.Type.Underlying().(*types.Interface))
				}
			}
			continue
		}
		if c.List == nil || !ids && !s.canGoFirst(c, before) {
			return false
		}
		l.arms[c] = true
		if s.dropElements(c, d, l) {
			continue
		}
		l.drops[c] = next
		if !returns(c.Body) && !missOnly(c.Body) {
			if inIf {
				return false
			}
			l.falls = true
		} else if missOnly(c.Body) && hasDefault(body) {
			return false
		}
	}
	return true
}

// canGoFirst reports that the arms before c, by the interfaces they ask for, match no value c does, and that c matches
// only the user's.
func (s *splitter) canGoFirst(c *ast.CaseClause, before []*types.Interface) bool {
	for _, e := range c.List {
		t := s.info.Types[e]
		if !t.IsType() {
			continue // a constant
		}
		if len(c.List) > 1 {
			return false
		}
		all := []types.Type{t.Type}
		if is, ok := t.Type.Underlying().(*types.Interface); ok {
			all = nil
			for _, d := range s.decls {
				if !d.isType() || d.objs[0] == nil || types.IsInterface(d.objs[0].Type()) {
					continue
				}
				if p := types.NewPointer(d.objs[0].Type()); types.Implements(p, is) {
					if s.stable(d.unit) {
						return false
					}
					all = append(all, p)
				}
			}
		}
		for _, t := range all {
			if slices.ContainsFunc(before, func(is *types.Interface) bool { return types.Implements(t, is) }) {
				return false
			}
		}
	}
	return true
}

// dropElements handles an arm that lists every constant: package main has all of it, and below only the user's elements go.
func (s *splitter) dropElements(c *ast.CaseClause, d *decl, to *userPart) bool {
	if len(c.Body) != 1 {
		return false
	}
	r, ok := c.Body[0].(*ast.ReturnStmt)
	if !ok || len(r.Results) != 1 {
		return false
	}
	l, ok := r.Results[0].(*ast.CompositeLit)
	if !ok || len(l.Elts) < 2 {
		return false
	}
	return s.dropFrom(l, d, to)
}

// dropFrom drops the user's elements of l, and reports whether any is left.
func (s *splitter) dropFrom(l *ast.CompositeLit, d *decl, to *userPart) bool {
	left := 0
	for i, e := range l.Elts {
		if s.allStable(s.unitsOf(e, d.unit)) {
			left++
			continue
		}
		next := l.Rbrace
		if i+1 < len(l.Elts) {
			next = l.Elts[i+1].Pos()
		}
		to.drops[e] = next
	}
	return left > 0
}

// returns reports a statement list control does not fall out of.
func returns(b []ast.Stmt) bool {
	if len(b) == 0 {
		return false
	}
	switch st := b[len(b)-1].(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.ExprStmt:
		c, ok := st.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		id, ok := c.Fun.(*ast.Ident)
		return ok && id.Name == "panic"
	}
	return false
}

// missOnly reports an arm that is one `if v, ok := x.(T); ok { ... return }`: it falls out only when it has done nothing.
func missOnly(b []ast.Stmt) bool {
	if len(b) != 1 {
		return false
	}
	f, ok := b[0].(*ast.IfStmt)
	return ok && f.Else == nil && returns(f.Body.List)
}

// lift is a closure of a generic runtime function that names a class above it (Timeout.timeout makes the exception class it is
// given). The function cannot be a hook, but the closure can come from one: it is made by a function that is given what it
// captures.
type lift struct {
	hook string
	vars []*types.Var // what it captures
	unit string       // where its body goes
}

// liftClosures finds the closures of d to lift, and reports whether nothing else of it names a package above.
func (s *splitter) liftClosures(d *decl, above func(ast.Node) bool) bool {
	fd, ok := d.node.(*ast.FuncDecl)
	if !ok || fd.Body == nil || slices.ContainsFunc(d.surface(), above) {
		return false
	}
	found := false
	var stack []*ast.FuncLit
	var visit func(ast.Node) bool
	visit = func(n ast.Node) bool {
		f, ok := n.(*ast.FuncLit)
		if !ok {
			return true
		}
		stack = append(stack, f)
		ast.Inspect(f.Body, visit)
		stack = stack[:len(stack)-1]
		if above(f) {
			if vars, ok := s.captures(d, f); ok {
				s.lifted[f] = &lift{vars: vars}
				found = true
			}
		}
		return false
	}
	ast.Inspect(fd.Body, visit)
	return found && !above(fd.Body)
}

// nameLifts names the hooks of d's lifted closures. Their bodies go to package main even when a gem's would do, since a class of
// the user's would move them there.
func (s *splitter) nameLifts(d *decl, name func(string) string) {
	ast.Inspect(d.node, func(n ast.Node) bool {
		l := s.lifted[n]
		if l == nil {
			return true
		}
		delete(s.lifted, n)
		l.hook, l.unit = name(s.hookName(d)+"Func"), mainUnit
		s.lifted[n] = l
		return false
	})
}

// captures is the locals f takes from around it, when it can be given them as arguments: none is written after it is set, or
// has a type only d's type parameters can name.
func (s *splitter) captures(d *decl, f *ast.FuncLit) ([]*types.Var, bool) {
	inside := func(p token.Pos) bool { return p >= f.Pos() && p < f.End() }
	var vars []*types.Var
	ok := true
	ast.Inspect(f, func(n ast.Node) bool {
		id, is := n.(*ast.Ident)
		if !is {
			return true
		}
		switch o := s.info.Uses[id].(type) {
		case *types.TypeName:
			if _, param := o.Type().(*types.TypeParam); param {
				ok = false
			}
		case *types.Var:
			if o.IsField() || o.Parent() == s.pkg.Scope() || o.Pkg() != s.pkg || inside(o.Pos()) || slices.Contains(vars, o) {
				return true
			}
			vars = append(vars, o)
			ok = ok && s.nameable(o.Type())
		}
		return true
	})
	written := map[types.Object]bool{}
	ast.Inspect(d.node, func(n ast.Node) bool {
		var to []ast.Expr
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE {
				to = n.Lhs
			}
		case *ast.IncDecStmt:
			to = []ast.Expr{n.X}
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				to = []ast.Expr{n.X}
			}
		}
		for _, e := range to {
			if id, is := e.(*ast.Ident); is {
				written[s.info.Uses[id]] = true
			}
		}
		return true
	})
	return vars, ok && !slices.ContainsFunc(vars, func(v *types.Var) bool { return written[v] })
}

// nameable reports a type typeText can write.
func (s *splitter) nameable(t types.Type) bool {
	switch t := t.(type) {
	case *types.Pointer:
		return s.nameable(t.Elem())
	case *types.Basic:
		return t.Kind() != types.Invalid
	case *types.Named:
		return t.TypeArgs() == nil && t.Obj().Pkg() == s.pkg && s.of[t.Obj()] != nil
	}
	return isAny(t)
}

func (s *splitter) typeText(t types.Type, unit string, imports map[string]bool) string {
	switch t := t.(type) {
	case *types.Pointer:
		return "*" + s.typeText(t.Elem(), unit, imports)
	case *types.Basic:
		return t.Name()
	case *types.Named:
		return s.qualified(t.Obj(), unit, imports)
	}
	return "any"
}

// writeLifts writes the variables of d's lifted closures beside d and the functions that make them where their bodies go.
func (s *splitter) writeLifts(d *decl, out *outFile, hooks *hookFiles) {
	ast.Inspect(d.node, func(n ast.Node) bool {
		l := s.lifted[n]
		if l == nil {
			return true
		}
		f := n.(*ast.FuncLit)
		sig := func(unit string, imports map[string]bool) string {
			ps := make([]string, len(l.vars))
			for i, v := range l.vars {
				ps[i] = v.Name() + " " + s.typeText(v.Type(), unit, imports)
			}
			return "(" + strings.Join(ps, ", ") + ") " + s.textOf(f.Type, d, unit, imports)
		}
		fmt.Fprintf(&out.body, "\n// %s makes a closure that knows classes above this package.\nvar %s func%s\n", l.hook, l.hook, sig(d.unit, out.imports))
		h := hooks.of(l.unit)
		body := "h" + l.hook[1:]
		up := sig(l.unit, h.imports)
		delete(s.lifted, n) // its own text now
		fmt.Fprintf(&h.body, "\n%sfunc %s%s {\n\treturn %s\n}\n", hiddenLine, body, up, s.textOf(f, d, l.unit, h.imports))
		s.lifted[n] = l
		fmt.Fprintf(hooks.init(l.unit), "\t%s = %s\n", s.hookVar(d, l.hook, l.unit, h.imports), body)
		return false
	})
}

// liftCall is what stands where a lifted closure was.
func (l *lift) call() string {
	args := make([]string, len(l.vars))
	for i, v := range l.vars {
		args[i] = v.Name()
	}
	return l.hook + "(" + strings.Join(args, ", ") + ")"
}

// hookVar is a hook of d's package as unit names it.
func (s *splitter) hookVar(d *decl, hook, unit string, imports map[string]bool) string {
	if d.unit == unit {
		return hook
	}
	s.importUnit(d.unit, unit, imports)
	return s.alias(d.unit, unit) + "." + hook
}

// chunk is a run of main's statements that load the prelude and gems and name nothing of the user's: a function of the
// package they are about, which main calls.
type chunk struct {
	first, last ast.Stmt
	unit        string
	name        string
}

// loadChunks finds them. The first three statements are the program's start (emitMain).
func (s *splitter) loadChunks() {
	const start = 3
	for _, d := range s.decls {
		if fd, ok := d.node.(*ast.FuncDecl); ok && d.name() == "main" && d.unit == mainUnit && len(fd.Body.List) > start {
			s.chunksIn(fd.Body.List[start:], s.userFiles(), map[string]int{})
		}
	}
}

// chunksIn finds the chunks of a block of main's: runs of its statements that are about one Ruby file, and, in a statement
// that is a block with the user's code in it (a file that requires others), that block's.
func (s *splitter) chunksIn(list []ast.Stmt, user map[string]bool, n map[string]int) {
	var first, last ast.Stmt
	var units map[string]bool
	file := ""
	flush := func() {
		if first != nil {
			u := s.lower(units)
			n[u]++
			s.chunks = append(s.chunks, chunk{first, last, u, s.freeName("Load" + strconv.Itoa(n[u]))})
		}
		first = nil
	}
	for _, a := range s.atoms(list, user) {
		in := map[string]bool{rtUnit: true}
		ok := true
		for _, st := range a {
			ok = ok && movable(st) && !s.fromUser(st, user)
			maps.Copy(in, s.unitsOf(st, rtUnit))
		}
		if !ok || !s.allStable(in) || s.usesAround(a) {
			flush()
			if b, ok := a[0].(*ast.BlockStmt); ok && len(a) == 1 {
				s.chunksIn(b.List, user, n)
			}
			continue
		}
		f, _ := s.lineAt(s.off(a[0].Pos()))
		if first != nil && f != file {
			flush()
		}
		if first == nil {
			first, units, file = a[0], in, f
		}
		last = a[len(a)-1]
		maps.Copy(units, in)
	}
	flush()
}

// usesAround reports a local of main's declared outside sts.
func (s *splitter) usesAround(sts []ast.Stmt) bool {
	from, to := sts[0].Pos(), sts[len(sts)-1].End()
	found := false
	for _, st := range sts {
		ast.Inspect(st, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				if v, ok := s.info.Uses[id].(*types.Var); ok && v.Pkg() == s.pkg && !v.IsField() && v.Parent() != s.pkg.Scope() && (v.Pos() < from || v.Pos() >= to) {
					found = true
				}
			}
			return !found
		})
	}
	return found
}

// atoms cuts list into runs of statements no local crosses. A user's local may cross: its statements stay in main, and
// usesAround finds a gem's that name it.
func (s *splitter) atoms(list []ast.Stmt, user map[string]bool) [][]ast.Stmt {
	in := map[types.Object]int{}
	end := make([]int, len(list))
	for i, st := range list {
		end[i] = i
		stays := s.fromUser(st, user)
		ast.Inspect(st, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			if o := s.info.Defs[id]; o != nil && !stays {
				in[o] = i
			}
			if j, ok := in[s.info.Uses[id]]; ok && s.info.Uses[id] != nil {
				end[j] = max(end[j], i)
			}
			return true
		})
	}
	var out [][]ast.Stmt
	for i := 0; i < len(list); {
		to := end[i]
		for j := i; j <= to; j++ {
			to = max(to, end[j])
		}
		out = append(out, list[i:to+1])
		i = to + 1
	}
	return out
}

// movable reports a statement that means the same in another function.
func movable(st ast.Stmt) bool {
	ok := true
	ast.Inspect(st, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt, *ast.DeferStmt, *ast.LabeledStmt:
			ok = false
		case *ast.BranchStmt:
			ok = ok && n.Label == nil
		case *ast.CallExpr:
			if id, is := n.Fun.(*ast.Ident); is && id.Name == "recover" {
				ok = false
			}
		}
		return ok
	})
	return ok
}

// userFiles are the Ruby files known not to be a gem's: those with a class of the user's.
func (s *splitter) userFiles() map[string]bool {
	files := map[string]bool{}
	for c, f := range s.from {
		if !s.gemClass(c) {
			files[f] = true
		} else if _, ok := files[f]; !ok {
			files[f] = false
		}
	}
	return files
}

// fromUser reports a statement with a line of the user's files, or of a file nothing says is a gem's.
func (s *splitter) fromUser(st ast.Stmt, user map[string]bool) bool {
	is := func(f string) bool {
		if f != "" && isPrelude(f) || gemOf(f) != "" {
			return false
		}
		u, known := user[f]
		return u || !known
	}
	f, _ := s.lineAt(s.off(st.Pos()))
	if is(f) {
		return true
	}
	for _, m := range lineRE.FindAllSubmatch(s.src[s.off(st.Pos()):s.off(st.End())], -1) {
		if is(string(m[1])) {
			return true
		}
	}
	return false
}

// lineAt is the Ruby file and line //line gives the text at off.
func (s *splitter) lineAt(off int) (string, int) {
	if s.lines == nil {
		s.lines = lineRE.FindAllSubmatchIndex(s.src, -1)
	}
	i, _ := slices.BinarySearchFunc(s.lines, off, func(m []int, off int) int { return cmp.Compare(m[1], off) })
	if i == 0 {
		return "", 0
	}
	m := s.lines[i-1]
	n, _ := strconv.Atoi(string(s.src[m[4]:m[5]]))
	return string(s.src[m[2]:m[3]]), n + strings.Count(string(s.src[m[1]:off]), "\n") - 1
}

// chunkAt is the chunk of main's body a position is in.
func (s *splitter) chunkAt(p token.Pos) *chunk {
	for i := range s.chunks {
		if c := &s.chunks[i]; p >= c.first.Pos() && p < c.last.End() {
			return c
		}
	}
	return nil
}

// writeChunks writes the load functions.
func (s *splitter) writeChunks(d *decl, get func(string) *outFile) {
	for _, c := range s.chunks {
		out := get(s.dir(c.unit) + "0_load.go")
		file, line := s.lineAt(s.off(c.first.Pos()))
		body := s.text(s.off(c.first.Pos()), s.off(c.last.End()), d, c.unit, out.imports)
		fmt.Fprintf(&out.body, "\n%sfunc %s() {\n//line %s:%d\n%s\n}\n", hiddenLine, c.name, file, line, body)
	}
}

// chunkCall is what main has in a chunk's place. The call is on a line backtraces leave out: the function stands for main.
func (s *splitter) chunkCall(c *chunk, imports map[string]bool) string {
	file, line := s.lineAt(s.off(c.last.End()))
	s.importUnit(c.unit, mainUnit, imports)
	return fmt.Sprintf("\n%s%s.%s()\n//line %s:%d", hiddenLine, s.alias(c.unit, mainUnit), c.name, file, line+1)
}

// freeName is n, or n with underscores when the program has it.
func (s *splitter) freeName(n string) string {
	for s.pkg.Scope().Lookup(n) != nil {
		n += "_"
	}
	return n
}
