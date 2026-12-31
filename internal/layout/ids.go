package layout

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"
)

// Every class has a number (decision 82), which the compiler gives in the order the program declares them, so one more class
// of the user's renumbers what comes after it, in every package. Here they are given again: the runtime's first, then each
// gem's, then the user's. A switch over the numbers in a stable package lists the stable classes only; a user's class
// answers there as the stable class most like it does, with its differences by switch, which package main hands the runtime
// at the start.

// idTables are the arrays the runtime indexes by class ID.
var idTables = []string{"rbClassNames", "rbAncestry", "rbClassRefs", "rbKernelInspect"}

type classIDs struct {
	lits   map[*ast.BasicLit]int             // the literals that are IDs, with the ID they had
	arm    map[*ast.BasicLit]*ast.CaseClause // the switch arm a literal is listed in
	unit   []string                          // each class's package, by old ID
	to     []int                             // the new ID, by old
	from   []int                             // the old ID, by new
	base   map[string]int                    // the first new ID of each package's
	stable int                               // how many are the stable packages'
	sites  map[*ast.SwitchStmt]int
	order  []*ast.SwitchStmt // by site
}

func isClassID(e ast.Expr) bool {
	c, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "_ClassID"
}

// readIDs finds the literals that are class IDs.
func (s *splitter) readIDs() {
	ids := &classIDs{lits: map[*ast.BasicLit]int{}, arm: map[*ast.BasicLit]*ast.CaseClause{}, base: map[string]int{}, sites: map[*ast.SwitchStmt]int{}}
	s.ids = ids
	add := func(e ast.Expr) {
		if b, ok := e.(*ast.BasicLit); ok && b.Kind == token.INT {
			ids.lits[b], _ = strconv.Atoi(b.Value)
		}
	}
	all := func(n ast.Node) {
		ast.Inspect(n, func(n ast.Node) bool {
			if e, ok := n.(ast.Expr); ok {
				add(e)
			}
			return true
		})
	}
	for _, d := range s.decls {
		fd, ok := d.node.(*ast.FuncDecl)
		switch n := d.name(); {
		case ok && fd.Body != nil && (fd.Name.Name == "_ClassID" || n == "rbRubyClassID"):
			all(fd.Body)
			continue
		case n == "rbNilClassID" || n == "rbProcClassID" || n == "rbAncestry":
			all(d.node)
			continue
		}
		ast.Inspect(d.node, func(n ast.Node) bool {
			ids.readUse(n, add)
			return true
		})
	}
}

// readUse passes add the literals of n that are class IDs, when n is a switch, a comparison, a descriptor's field or a call that
// takes one.
func (ids *classIDs) readUse(n ast.Node, add func(ast.Expr)) {
	switch n := n.(type) {
	case *ast.SwitchStmt:
		if !isClassID(n.Tag) {
			return
		}
		for _, c := range n.Body.List {
			c := c.(*ast.CaseClause)
			for _, e := range c.List {
				add(e)
				if b, ok := e.(*ast.BasicLit); ok {
					ids.arm[b] = c
				}
			}
		}
	case *ast.BinaryExpr:
		if isClassID(n.X) {
			add(n.Y)
		}
	case *ast.KeyValueExpr:
		if k, ok := n.Key.(*ast.Ident); ok && k.Name == "descID" {
			add(n.Value)
		}
	case *ast.CallExpr:
		if f, ok := n.Fun.(*ast.Ident); ok && f.Name == "rbKindOf" && len(n.Args) == 2 {
			add(n.Args[1])
		}
	}
}

// numberIDs gives the classes their new numbers, once each has its package.
func (s *splitter) numberIDs() {
	ids := s.ids
	n := 0
	for _, id := range ids.lits {
		n = max(n, id+1)
	}
	for _, t := range idTables {
		if d := s.of[s.pkg.Scope().Lookup(t)]; d != nil {
			n = max(n, len(varLit(d).Elts))
		}
	}
	ids.unit = make([]string, n)
	own := func(want func(*decl) bool) {
		for _, d := range s.decls {
			if !want(d) {
				continue
			}
			ast.Inspect(d.node, func(n ast.Node) bool {
				if kv, ok := n.(*ast.KeyValueExpr); ok {
					if k, ok := kv.Key.(*ast.Ident); !ok || k.Name != "descID" {
						return false
					}
				}
				if b, ok := n.(*ast.BasicLit); ok {
					if id, ok := ids.lits[b]; ok && ids.unit[id] == "" {
						ids.unit[id] = d.unit
					}
				}
				return true
			})
		}
	}
	own(func(d *decl) bool { return strings.HasSuffix(d.name(), "_Meta_desc") })
	own(func(d *decl) bool {
		fd, ok := d.node.(*ast.FuncDecl)
		return ok && fd.Name.Name == "_ClassID"
	})
	own(func(d *decl) bool { return d.name() == "rbNilClassID" || d.name() == "rbProcClassID" })
	rank := func(u string) int {
		if s.stable(u) {
			return s.rank[u]
		}
		return len(s.rank) // the user's, in the program's order
	}
	ids.from = make([]int, n)
	for i := range n {
		ids.from[i] = i
	}
	slices.SortStableFunc(ids.from, func(a, b int) int { return rank(ids.unit[a]) - rank(ids.unit[b]) })
	ids.to = make([]int, n)
	for i, old := range ids.from {
		ids.to[old] = i
		u := mainUnit
		if s.stable(ids.unit[old]) {
			u = ids.unit[old]
			ids.stable = i + 1
		}
		if _, ok := ids.base[u]; !ok {
			ids.base[u] = i
		}
	}
}

func (s *splitter) userID(e ast.Expr) bool {
	b, ok := e.(*ast.BasicLit)
	if !ok {
		return false
	}
	id, ok := s.ids.lits[b]
	return ok && !s.stable(s.ids.unit[id])
}

// userIDs reports an arm for the user's classes alone.
func (s *splitter) userIDs(c *ast.CaseClause) bool {
	return len(c.List) > 0 && !slices.ContainsFunc(c.List, func(e ast.Expr) bool { return !s.userID(e) })
}

// siteIDs numbers the switches over class IDs the stable packages keep.
func (s *splitter) siteIDs() {
	for _, d := range s.decls {
		if fd, ok := d.node.(*ast.FuncDecl); !ok || fd.Name.Name == "_ClassID" {
			continue
		}
		if !s.stable(d.unit) || d.hook != "" && !s.stable(d.body) { // or a body's
			continue
		}
		ast.Inspect(d.node, func(n ast.Node) bool {
			if s.drop[n] != token.NoPos || s.lifted[n] != nil {
				return false
			}
			if sw, ok := n.(*ast.SwitchStmt); ok && isClassID(sw.Tag) {
				s.ids.sites[sw] = len(s.ids.order)
				s.ids.order = append(s.ids.order, sw)
			}
			return true
		})
	}
}

// armIDs is an arm's list as a package has it: a stable one the stable classes alone, and with user the others.
func (s *splitter) armIDs(c *ast.CaseClause, stable, user bool) string {
	var ns []int
	for _, e := range c.List {
		b, ok := e.(*ast.BasicLit)
		if !ok {
			continue
		}
		id, ok := s.ids.lits[b]
		if u := s.userID(e); ok && (!stable || !u) && (!user || u) {
			ns = append(ns, s.ids.to[id])
		}
	}
	return joinInts(ns)
}

func joinInts(ns []int) string {
	slices.Sort(ns)
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = strconv.Itoa(n)
	}
	return strings.Join(out, ", ")
}

// userArms is what package main tells the runtime of the user's classes: which stable class each answers as in the stable
// packages' switches, and the switches where it takes another arm, as the site and a class that arm lists (-1: none).
func (s *splitter) userArms() string {
	ids := s.ids
	arm := make([][]int, len(ids.to)) // by new ID, the arm each class takes at each site, 0 for none
	for i := range arm {
		arm[i] = make([]int, len(ids.order))
	}
	one := make([]map[int]int, len(ids.order)) // a stable class of each arm
	for site, sw := range ids.order {
		one[site] = map[int]int{0: -1}
		for i, c := range sw.Body.List {
			for _, e := range c.(*ast.CaseClause).List {
				b, ok := e.(*ast.BasicLit)
				if !ok {
					continue
				}
				id := ids.to[ids.lits[b]]
				arm[id][site] = i + 1
				if old, ok := one[site][i+1]; id < ids.stable && (!ok || id < old) {
					one[site][i+1] = id
				}
			}
		}
	}
	var b strings.Builder
	for id := ids.stable; id < len(arm); id++ {
		like, best := 0, len(ids.order)+1
		for t := range ids.stable {
			diff := 0
			for site, a := range arm[id] {
				if a != arm[t][site] {
					diff++
				}
			}
			if diff < best {
				like, best = t, diff
			}
		}
		fmt.Fprintf(&b, "\t{%d, []int32{", like)
		sep := ""
		for site, a := range arm[id] {
			if a != arm[like][site] {
				fmt.Fprintf(&b, "%s%d, %d", sep, site, one[site][a])
				sep = ", "
			}
		}
		b.WriteString("}},\n")
	}
	return b.String()
}

// writeIDs writes each package's part of the tables by class ID, and the runtime's code that joins them.
func (s *splitter) writeIDs(get func(string) *outFile) {
	ids := s.ids
	scope := s.pkg.Scope()
	rt := get(s.dir(rtUnit) + "0_classes.go")
	if len(ids.order) > 0 {
		s.writeUserClasses(rt, get(s.dir(mainUnit)+"0_classes.go"))
	}
	set := s.freeName("SetIDs")
	used := false
	for _, t := range idTables {
		o := scope.Lookup(t)
		d := s.of[o]
		if d == nil || d.unit != rtUnit {
			continue
		}
		lit := varLit(d)
		elem := string(s.src[s.off(lit.Type.(*ast.ArrayType).Elt.Pos()):s.off(lit.Type.(*ast.ArrayType).Elt.End())])
		parts := map[string][]string{}
		for _, old := range ids.from {
			if old >= len(lit.Elts) {
				continue
			}
			u := ids.unit[old]
			if !s.stable(u) {
				u = mainUnit
			}
			parts[u] = append(parts[u], s.idElement(lit.Elts[old]))
		}
		for u, vs := range parts {
			if u == rtUnit {
				fmt.Fprintf(&rt.body, "\nvar %s = []%s{%s}\n", s.names[o], elem, strings.Join(vs, ", "))
				continue
			}
			used = true
			f := get(s.dir(u) + "0_classes.go")
			s.importUnit(rtUnit, u, f.imports)
			in := s.alias(rtUnit, u)
			fmt.Fprintf(&f.body, "\nvar _ = %s.%s(&%s.%s, %d, []%s{%s})\n", in, set, in, s.names[o], ids.base[u], elem, strings.Join(vs, ", "))
		}
	}
	if used {
		fmt.Fprintf(&rt.body, `
// %[1]s puts a package's classes in a table by class ID, whose first is base, before the program starts.
func %[1]s[T any](table *[]T, base int, of []T) bool {
	if n := base + len(of) - len(*table); n > 0 {
		*table = append(*table, make([]T, n)...)
	}
	copy((*table)[base:], of)
	return true
}
`, set)
	}
}

func (s *splitter) idElement(e ast.Expr) string {
	if l, ok := e.(*ast.CompositeLit); ok { // an ancestry
		ns := make([]int, 0, len(l.Elts))
		for _, e := range l.Elts {
			ns = append(ns, s.ids.to[s.ids.lits[e.(*ast.BasicLit)]])
		}
		return "{" + joinInts(ns) + "}"
	}
	return string(s.src[s.off(e.Pos()):s.off(e.End())])
}

// writeUserClasses writes ArmID, which the stable packages' switches ask, and package main's table for it.
func (s *splitter) writeUserClasses(rt, main *outFile) {
	ids := s.ids
	fmt.Fprintf(&rt.body, `
// ClassIDs is the number of classes of the runtime and the gems. The program's own are numbered from there.
const ClassIDs = %d

// UserClass is how a class of the program's own answers in the switches of this package and the gems: as Like does, but for
// the switches in Not, each followed by a class of the arm it takes there, -1 for none.
type UserClass struct {
	Like int
	Not  []int32
}

// UserClasses is set by package main, by class ID from ClassIDs on.
var UserClasses []UserClass

// ArmID is the class whose arm class id takes in switch site.
func ArmID(site int32, id int) int {
	if id < ClassIDs {
		return id
	}
	return userArm(site, id-ClassIDs)
}

func userArm(site int32, i int) int {
	c := &UserClasses[i]
	for lo, hi := 0, len(c.Not)/2; lo < hi; {
		m := (lo + hi) / 2
		switch at := c.Not[2*m]; {
		case at == site:
			return int(c.Not[2*m+1])
		case at < site:
			lo = m + 1
		default:
			hi = m
		}
	}
	return c.Like
}
`, ids.stable)
	if arms := s.userArms(); arms != "" {
		s.importUnit(rtUnit, mainUnit, main.imports)
		in := s.alias(rtUnit, mainUnit)
		fmt.Fprintf(&main.body, "\nvar _ = func() bool {\n\t%s.UserClasses = userClasses\n\treturn true\n}()\n\nvar userClasses = []%s.UserClass{\n%s}\n", in, in, arms)
	}
}

const labelsVar = "rbFrameLabels" // from a Go function's name to its Ruby label, for backtraces

func isTable(o types.Object) bool {
	return o != nil && (slices.Contains(idTables, o.Name()) || o.Name() == labelsVar)
}
