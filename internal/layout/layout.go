// Package layout turns the one Go file rugaroo generates into a module of packages: the runtime (what prelude/ declares) in
// internal/rt, one package per top-level Ruby namespace, and package main, with one Go file per Ruby file (decision 597).
//
// It works on the finished text: a declaration moves whole, its bytes unchanged but for the names that must be qualified
// or exported, so the code that runs is the code the single file has.
package layout

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	rtUnit   = "rt"
	mainUnit = "main"
	rtDir    = "internal/rt"
)

// ErrSinglePackage is why a program cannot be split; Split then returns package main alone, still one file per Ruby file.
var ErrSinglePackage = errors.New("cannot be split into packages")

var lineRE = regexp.MustCompile(`(?m)^//line (.+):(\d+)$`)

type decl struct {
	node       ast.Decl
	start, end int // its bytes, comments before it included
	pos        int // where the declaration itself starts
	objs       []types.Object
	recv       types.Object // a method's receiver type
	file       string       // the Ruby (or prelude/go) file it comes from
	ownLine    bool         // it carries its own //line
	owner      string       // the user class it belongs to
	unit       string       // the package it lands in
	hook       string       // the variable its body moved behind, when it reaches a package above its own
	body       string       // the package that body is in
	user       *userPart    // the part of the body that package main puts before it
	index      int
}

type splitter struct {
	src     []byte
	module  string
	fset    *token.FileSet
	tf      *token.File
	file    *ast.File
	info    *types.Info
	pkg     *types.Package
	decls   []*decl
	of      map[types.Object]*decl
	classes []string                // user classes' Go names, longest first
	from    map[string]string       // a user class's Ruby file
	core    map[string]string       // a prelude class's Ruby file (CoreFiles)
	merged  map[string]string       // a namespace that shares another's package
	names   map[types.Object]string // new names of package-level objects
	member  map[string]string       // new names of fields and methods
	locals  map[string]bool         // every local name in the program: a package name or type must not meet one
	idents  map[string]string       // a unit's import name
	api     *api                    // a library's public API; nil for a program
	meth    map[types.Object]method // free functions written as methods
	uses    map[*ast.Ident]bool     // selector idents

	lists map[*ast.KeyValueExpr]bool // descriptors' subclass lists; true when package main sets it (tables.go)
	wide  map[*ast.Ident]bool        // parameter types written any
	anon  map[string]string          // an anonymous class's gem namespace
	gems  map[string]bool            // packages of gem code alone
	lits  map[string][]string        // each package's string literals

	rank    map[string]int             // the stable packages, each after those it imports (stable.go)
	drop    map[ast.Node]token.Pos     // what a stable package's text leaves out, up to where
	partial map[*ast.CompositeLit]bool // raised lists that keep some of their elements below
	lifted  map[ast.Node]*lift         // closures a hook makes
	chunks  []chunk                    // the parts of main's body that are other packages'
	lines   [][]int                    // the //line comments
	ids     *classIDs                  // the class IDs; nil for one package
	below   map[string]bool            // every local name in the stable packages

	named map[ast.Node][]*decl          // deps' answers while the packages are chosen; nil when what they leave out may change
	sets  map[*decl][]*ast.KeyValueExpr // the lists of each descriptor package main sets
}

// Split lays src out under the module path. The result maps a file's path in the module to its text; go.mod is the caller's.
// When the program cannot be split it is laid out as package main alone and the error, an ErrSinglePackage, says why.
// core is CoreFiles' answer.
func Split(src []byte, module string, core map[string]string) (map[string][]byte, error) {
	out, err := split(src, module, core, false, nil)
	if err == nil {
		return out, nil
	}
	whole, werr := split(src, module, core, true, nil)
	if werr != nil {
		return nil, werr
	}
	return whole, fmt.Errorf("%w: %w", ErrSinglePackage, err)
}

// SplitPackages is Split for a caller that has another use for a program that cannot be split: the error alone says why.
func SplitPackages(src []byte, module string, core map[string]string) (map[string][]byte, error) {
	out, err := split(src, module, core, false, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSinglePackage, err)
	}
	return out, nil
}

// Library lays out src, compiled as a library, for other Go code to import: the generated packages under internal/ and, over
// them, packages with each public class and method in plain Go types.
func Library(src []byte, module string, core map[string]string) (map[string][]byte, error) {
	a, err := readAPI(src)
	if err != nil {
		return nil, err
	}
	return split(src, module, core, false, a)
}

func split(src []byte, module string, core map[string]string, single bool, a *api) (map[string][]byte, error) {
	s := &splitter{api: a, src: src, core: core, module: module, fset: token.NewFileSet(), of: map[types.Object]*decl{}, merged: map[string]string{}, from: map[string]string{},
		names: map[types.Object]string{}, member: map[string]string{}, locals: map[string]bool{}, idents: map[string]string{}, uses: map[*ast.Ident]bool{}, meth: map[types.Object]method{},
		lists: map[*ast.KeyValueExpr]bool{}, wide: map[*ast.Ident]bool{}, anon: map[string]string{},
		drop: map[ast.Node]token.Pos{}, lifted: map[ast.Node]*lift{}, partial: map[*ast.CompositeLit]bool{}, below: map[string]bool{}, sets: map[*decl][]*ast.KeyValueExpr{}}
	f, err := parser.ParseFile(s.fset, "main.go", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("layout: %w", err)
	}
	s.file, s.tf = f, s.fset.File(f.Pos())
	for _, im := range f.Imports {
		if im.Path.Value == `"C"` && !single {
			return nil, errors.New("the program uses cgo")
		}
	}
	s.check()
	s.collect()
	s.own()
	s.coreFiles()
	if single {
		for _, d := range s.decls {
			d.unit = mainUnit
		}
		return s.write()
	}
	s.anonymousClasses()
	s.subclassLists()
	s.widen()
	s.readIDs()
	err = s.assign()
	if err != nil {
		return nil, err
	}
	s.siteIDs()
	s.raiseLists()
	s.loadChunks()
	s.shareLiterals()
	s.methods()
	s.rename()
	return s.write()
}

// stubs answers every import with an empty package: the output must not need the modules' sources (gen runs without a go
// command), and only the program's own names matter here. What a type from another package hides is found by name instead.
type stubs map[string]*types.Package

func (m stubs) Import(p string) (*types.Package, error) {
	if m[p] == nil {
		m[p] = types.NewPackage(p, packageName(p))
		m[p].MarkComplete()
	}
	return m[p], nil
}

// packageName is what an import path's package calls itself.
func packageName(p string) string {
	b := path.Base(p)
	if majorRE.MatchString(b) { // math/rand/v2
		b = path.Base(path.Dir(p))
	}
	return strings.TrimPrefix(b, "go-")
}

var majorRE = regexp.MustCompile(`^v\d+$`)

func (s *splitter) check() {
	s.info = &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}
	conf := types.Config{Importer: stubs{}, Error: func(error) {}}
	s.pkg, _ = conf.Check("main", s.fset, []*ast.File{s.file}, s.info) // errors are the stubs' missing names
	ast.Inspect(s.file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			s.uses[sel.Sel] = true
		}
		return true
	})
	defer s.fill()
	for id, o := range s.info.Defs {
		if o != nil && o.Parent() != s.pkg.Scope() && !isMember(o) {
			s.locals[id.Name] = true
		}
	}
}

// fill resolves by name what the checker left alone: it does not look inside an expression a stub made invalid.
func (s *splitter) fill() {
	imports := map[string]types.Object{}
	for _, im := range s.file.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil || im.Name != nil && im.Name.Name == "_" {
			continue
		}
		pkg := types.NewPackage(p, packageName(p))
		n := pkg.Name()
		if im.Name != nil {
			n = im.Name.Name
		}
		imports[n] = types.NewPkgName(im.Pos(), s.pkg, n, pkg)
	}
	ast.Inspect(s.file, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || s.uses[id] || s.info.Uses[id] != nil || s.locals[id.Name] {
			return true
		}
		if _, def := s.info.Defs[id]; def {
			return true
		}
		if o := s.pkg.Scope().Lookup(id.Name); o != nil {
			s.info.Uses[id] = o
		} else if o := imports[id.Name]; o != nil {
			s.info.Uses[id] = o
		}
		return true
	})
}

func isMember(o types.Object) bool {
	switch o := o.(type) {
	case *types.Var:
		return o.IsField()
	case *types.Func:
		return o.Signature().Recv() != nil
	}
	return false
}

func (s *splitter) off(p token.Pos) int { return s.tf.Offset(p) }

// collect cuts the file into its declarations, each with the comments before it.
func (s *splitter) collect() {
	prev := s.off(s.file.Name.End())
	inherited := ""
	for _, n := range s.file.Decls {
		if g, ok := n.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			prev = s.off(g.End())
			continue
		}
		d := &decl{node: n, start: prev, end: s.off(n.End()), pos: s.off(n.Pos()), index: len(s.decls)}
		// a comment on the declaration's last line belongs to it
		if nl := bytes.IndexByte(s.src[d.end:], '\n'); nl >= 0 && bytes.HasPrefix(bytes.TrimSpace(s.src[d.end:d.end+nl]), []byte("//")) {
			d.end += nl
		}
		prev = d.end
		gap := s.src[d.start:d.pos]
		if m := lineRE.FindAllSubmatch(gap, -1); m != nil {
			inherited, d.ownLine = string(m[len(m)-1][1]), true
		}
		d.file = inherited
		switch n := n.(type) {
		case *ast.FuncDecl:
			o := s.info.Defs[n.Name]
			d.objs = append(d.objs, o)
			if n.Recv != nil {
				d.recv = s.recvType(n.Recv.List[0].Type)
			}
		case *ast.GenDecl:
			for _, sp := range n.Specs {
				switch sp := sp.(type) {
				case *ast.TypeSpec:
					d.objs = append(d.objs, s.info.Defs[sp.Name])
				case *ast.ValueSpec:
					for _, id := range sp.Names {
						d.objs = append(d.objs, s.info.Defs[id])
					}
				}
			}
		}
		if m := lineRE.FindAllSubmatch(s.src[d.pos:d.end], -1); m != nil { // the lines inside move what follows
			inherited = string(m[len(m)-1][1])
		}
		s.decls = append(s.decls, d)
		for _, o := range d.objs {
			if o != nil && o.Name() != "_" {
				s.of[o] = d
			}
		}
	}
}

func (s *splitter) recvType(e ast.Expr) types.Object {
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.Ident:
			return s.info.Uses[x]
		default:
			return nil
		}
	}
}

func isPrelude(file string) bool {
	return file == "" || strings.HasPrefix(file, "prelude/") || file == "prelude.rb"
}

// name is a declaration's first name; a method's is its receiver's.
func (d *decl) name() string {
	if d.recv != nil {
		return d.recv.Name()
	}
	if len(d.objs) > 0 && d.objs[0] != nil {
		return d.objs[0].Name()
	}
	return "_"
}

// own finds the user classes and gives each declaration made for one its owner. A class is known by its metaclass type (X_Meta),
// which every class and module has; it is the prelude's when anything of its name comes from there.
func (s *splitter) own() {
	metas := map[string]bool{}
	for _, d := range s.decls {
		if n, ok := strings.CutSuffix(d.name(), "_Meta"); ok && d.recv == nil {
			metas[n] = true
		}
	}
	prelude, user, own := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, d := range s.decls {
		if !d.ownLine {
			continue
		}
		n := strings.TrimPrefix(d.name(), "New")
		for _, c := range prefixes(n) {
			switch {
			case isPrelude(d.file) && (metas[c] || c == n):
				prelude[c] = true
			case !isPrelude(d.file) && (metas[c] || c == n && d.isType()):
				c = strings.TrimSuffix(strings.TrimSuffix(c, "_Self"), "_Meta")
				user[c] = true
				// its own declaration says best where it is; of the files it only names, one that says its gem: an
				// autoloaded file (rack's lint.rb) has no path
				if s.from[c] == "" || c == n || !own[c] && gemOf(s.from[c]) == "" && gemOf(d.file) != "" {
					s.from[c] = d.file
				}
				own[c] = own[c] || c == n
			}
		}
	}
	for c := range user {
		if c != "" && !prelude[c] {
			s.classes = append(s.classes, c)
		}
	}
	slices.SortFunc(s.classes, func(a, b string) int { return len(b) - len(a) })
	for _, d := range s.decls {
		d.owner = s.ownerOf(d.name())
		switch {
		case d.name() == "main":
			if m := lineRE.FindSubmatch(s.src[d.pos:d.end]); m != nil {
				d.file = string(m[1])
			}
		case d.ownLine:
		case d.owner != "": // plumbing the compiler wrote for a class goes with the class
			d.file = s.from[d.owner]
		case !isPrelude(d.file):
			d.file = ""
		}
	}
}

func (d *decl) isType() bool {
	g, ok := d.node.(*ast.GenDecl)
	return ok && g.Tok == token.TYPE
}

// prefixes are n's leading segments: A_B_C is A, A_B, A_B_C.
func prefixes(n string) []string {
	var out []string
	for i := range len(n) {
		if n[i] == '_' && i > 0 {
			out = append(out, n[:i])
		}
	}
	return append(out, n)
}

// classPrefixes stand before a class's name in the names of what the compiler writes for it.
var classPrefixes = []string{"rbSet_", "rbSend_", "super_", "New"}

func (s *splitter) ownerOf(n string) string {
	if c := s.classIn(n); c != "" {
		return c
	}
	for _, p := range classPrefixes {
		if rest, ok := strings.CutPrefix(n, p); ok {
			return s.classIn(rest)
		}
	}
	return ""
}

// classIn is the user class a name starts with: Foo, FooI, Foo_Bar.
func (s *splitter) classIn(n string) string {
	for _, c := range s.classes {
		if rest, ok := strings.CutPrefix(n, c); ok && (rest == "" || rest == "I" || rest[0] == '_') {
			return c
		}
	}
	return ""
}

// deps calls f for each package-level declaration n names.
func (s *splitter) deps(n ast.Node, f func(*decl)) {
	if n == nil {
		return
	}
	if s.named != nil {
		ds, ok := s.named[n]
		if !ok {
			seen := map[*decl]bool{}
			s.eachDep(n, func(d *decl) {
				if !seen[d] {
					seen[d], ds = true, append(ds, d)
				}
			})
			s.named[n] = ds
		}
		for _, d := range ds {
			f(d)
		}
		return
	}
	s.eachDep(n, f)
}

// eachDep is deps, once for each time n names one.
func (s *splitter) eachDep(n ast.Node, f func(*decl)) {
	ast.Inspect(n, func(n ast.Node) bool {
		if s.drop[n] != token.NoPos || s.lifted[n] != nil {
			return false
		}
		if kv, ok := n.(*ast.KeyValueExpr); ok {
			if _, list := s.lists[kv]; list {
				return false
			}
		}
		if id, ok := n.(*ast.Ident); ok && !s.wide[id] {
			if o := s.info.Uses[id]; o != nil && o.Parent() == s.pkg.Scope() {
				if d := s.of[o]; d != nil {
					f(d)
				}
			}
		}
		return true
	})
}

// surface is the part of a declaration that must be nameable where it lives: all of it but a function's body.
func (d *decl) surface() []ast.Node {
	fd, ok := d.node.(*ast.FuncDecl)
	if !ok {
		return []ast.Node{d.node}
	}
	out := []ast.Node{fd.Type}
	if fd.Recv != nil {
		out = append(out, fd.Recv)
	}
	return out
}

func root(class string) string { r, _, _ := strings.Cut(class, "_"); return r }

// gemRE is the gem a file comes from: an installed gem's lib/, or one rugaroo vendors.
var gemRE = regexp.MustCompile(`(?:/gems/([^/]+)-\d[^/]*|^vendored/([^/]+))/`)

func gemOf(file string) string {
	m := gemRE.FindStringSubmatch(file)
	if m == nil {
		return ""
	}
	return m[1] + m[2]
}

// unitOf is a class's package: its gem's, or its namespace's when it is one (a module or class with classes inside).
// A class alone at the top level is the program's own, in package main.
func (s *splitter) unitOf(class string) string {
	u := gemOf(s.from[class])
	if r := root(class); u == "" {
		u = mainUnit // an anonymous class's name (rbAnon...) is no namespace
		switch {
		case s.anon[class] != "":
			u = cmp.Or(gemOf(s.from[s.anon[class]]), u)
		case s.namespace(r):
			u = r
		}
	}
	return s.mergedUnit(u)
}

// namespace reports a top-level module or class with classes inside.
func (s *splitter) namespace(r string) bool {
	return ast.IsExported(r) && slices.ContainsFunc(s.classes, func(c string) bool { return strings.HasPrefix(c, r+"_") && len(c) > len(r)+1 })
}

func (s *splitter) mergedUnit(u string) string {
	for s.merged[u] != "" && s.merged[u] != u {
		u = s.merged[u]
	}
	return u
}

// assign gives each declaration its package. Classes go to their namespace's; what the prelude declares, and tables and
// dispatchers over every class, to the runtime unless a type of theirs is a user's. Namespaces that need each other share a
// package, and one that needs package main is part of it.
func (s *splitter) assign() error {
	s.named = map[ast.Node][]*decl{}
	defer func() { s.named = nil }()
	for {
		for _, d := range s.decls {
			if d.recv == nil {
				d.unit = s.firstUnit(d)
			}
		}
		for changed := true; changed; {
			changed = false
			for _, d := range s.decls {
				if u := s.lift(d); u != d.unit {
					d.unit, changed = u, true
				}
			}
		}
		if !s.mergeCycles() {
			s.order()
			s.numberIDs()
			s.raiseDispatchers()
			g := s.reach()
			s.named = nil // a hook leaves parts of a body out
			return s.hooks(g)
		}
	}
}

// firstUnit is a declaration's package by where it comes from.
func (s *splitter) firstUnit(d *decl) string {
	n := d.name()
	switch r := root(n); {
	case n == "main":
		return mainUnit
	case d.owner != "":
		return s.unitOf(d.owner)
	case !d.ownLine || isPrelude(d.file) || s.reopens(d):
		return rtUnit
	case gemOf(d.file) != "":
		return s.mergedUnit(gemOf(d.file))
	case r != n && s.namespace(r): // a namespace's constant
		return s.mergedUnit(r)
	}
	return mainUnit
}

// lift is the package d must be in given where the others are: a method its type's, and a runtime declaration whose own
// types are a package's that package, or main when they are several's.
func (s *splitter) lift(d *decl) string {
	if d.recv != nil {
		if r := s.of[d.recv]; r != nil {
			return r.unit
		}
		return d.unit
	}
	u := d.unit
	if u != rtUnit {
		return u
	}
	for _, n := range d.surface() {
		s.deps(n, func(x *decl) {
			switch {
			case x.unit == "" || x.unit == rtUnit || x.unit == u:
			case u == rtUnit:
				u = x.unit
			default:
				u = mainUnit
			}
		})
	}
	return u
}

// reopens reports a function a reopened prelude class got from user code (String_Shout): it stays with its class.
func (s *splitter) reopens(d *decl) bool {
	if _, ok := d.node.(*ast.FuncDecl); !ok {
		return false
	}
	for _, c := range prefixes(strings.TrimPrefix(d.name(), "New")) {
		if o := s.pkg.Scope().Lookup(c); o != nil && c != d.name() {
			if x := s.of[o]; x != nil && x.isType() && s.ownerOf(c) == "" {
				return true
			}
		}
	}
	return false
}

// mergeCycles joins the namespaces of one import cycle and reports whether it joined any.
func (s *splitter) mergeCycles() bool {
	s.gems = s.gemUnits()
	g := map[string]map[string]bool{}
	for _, d := range s.decls {
		if d.unit == rtUnit {
			continue
		}
		if g[d.unit] == nil {
			g[d.unit] = map[string]bool{}
		}
		if s.canHook(d) && d.owner == "" && d.unit != mainUnit { // its body can move up
			for _, n := range d.surface() {
				s.deps(n, func(x *decl) { g[d.unit][x.unit] = true })
			}
			continue
		}
		s.needs(d, func(x *decl) { g[d.unit][x.unit] = true })
	}
	merged := false
	for u := range g { // no package can import main, whether or not main names it back
		if u != mainUnit && g[u][mainUnit] {
			s.merged[u], merged = mainUnit, true
		}
	}
	if merged {
		return true
	}
	for _, c := range components(g) {
		if len(c) < 2 {
			continue
		}
		into := slices.Min(c)
		if slices.Contains(c, mainUnit) {
			into = mainUnit
		}
		for _, u := range c {
			if u != into {
				s.merged[u], merged = into, true
			}
		}
	}
	return merged
}

func components(g map[string]map[string]bool) [][]string {
	idx, low, on := map[string]int{}, map[string]int{}, map[string]bool{}
	var stack []string
	var out [][]string
	var visit func(string)
	visit = func(v string) {
		idx[v] = len(idx) + 1
		low[v] = idx[v]
		stack, on[v] = append(stack, v), true
		for _, w := range slices.Sorted(maps.Keys(g[v])) {
			if idx[w] == 0 {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if on[w] {
				low[v] = min(low[v], idx[w])
			}
		}
		if low[v] == idx[v] {
			i := slices.Index(stack, v)
			out = append(out, slices.Clone(stack[i:]))
			for _, w := range stack[i:] {
				on[w] = false
			}
			stack = stack[:i]
		}
	}
	for _, v := range slices.Sorted(maps.Keys(g)) {
		if idx[v] == 0 {
			visit(v)
		}
	}
	return out
}

// canHook: a function whose body can run from a variable: not a generic one.
func (s *splitter) canHook(d *decl) bool {
	fd, ok := d.node.(*ast.FuncDecl)
	if !ok || fd.Body == nil || fd.Type.TypeParams != nil {
		return false
	}
	if fd.Recv != nil {
		if d.recv == nil {
			return false
		}
		n, ok := d.recv.Type().(*types.Named)
		return ok && n.TypeParams() == nil
	}
	return true
}

// above reports whether package a may import b.
func (s *splitter) reach() map[string]map[string]bool {
	g := map[string]map[string]bool{}
	for _, d := range s.decls {
		if g[d.unit] == nil {
			g[d.unit] = map[string]bool{rtUnit: true}
		}
		if d.owner != "" || d.unit == mainUnit {
			s.needs(d, func(x *decl) { g[d.unit][x.unit] = true })
		} else {
			for _, n := range d.surface() {
				s.deps(n, func(x *decl) { g[d.unit][x.unit] = true })
			}
		}
	}
	return g
}

// hooks moves up the body of each function that names a package its own may not import: the runtime's few switches over every
// class (rbClassOf, rbUnbox), which the closed world only knows at the top. A body goes no higher than it must, so that only
// what names the user's code is package main's.
func (s *splitter) hooks(g map[string]map[string]bool) error {
	seen := map[string]bool{}
	name := func(h string) string {
		for seen[h] {
			h += "_"
		}
		seen[h] = true
		return h
	}
	for _, d := range s.decls {
		if d.unit == mainUnit {
			continue
		}
		reaches := func(u string) bool { return u == d.unit || d.unit != rtUnit && g[d.unit][u] }
		above := func(n ast.Node) bool {
			for u := range s.unitsOf(n, d.unit) {
				if !reaches(u) {
					return true
				}
			}
			return false
		}
		if !above(d.node) && (d.unit != rtUnit || !alwaysHook[s.show(d)]) {
			continue
		}
		if !s.canHook(d) {
			if d.unit != rtUnit || !s.liftClosures(d, above) {
				up := s.firstAbove(d.node, reaches)
				if up == nil {
					continue // class IDs alone, which any package can name
				}
				return fmt.Errorf("%s (package %s) needs %s (package %s) and is not a plain function", s.show(d), d.unit, s.show(up), up.unit)
			}
			s.nameLifts(d, name)
			continue
		}
		for _, n := range d.surface() {
			if out := s.firstAbove(n, reaches); out != nil {
				return fmt.Errorf("the signature of %s (package %s) names %s (package %s)", s.show(d), d.unit, s.show(out), out.unit)
			}
		}
		d.hook = name(s.hookName(d))
		s.placeBody(d)
	}
	return nil
}

// placeBody says where a hooked function's body goes: to the package that may name all it does, but for the arms that know the
// user's classes, which go to package main when they can be asked first. A gem's arms are not split off the runtime's the same
// way: each value of the runtime's would be asked about twice (4% of a Sinatra request), and a gem does not change.
func (s *splitter) placeBody(d *decl) {
	d.body = mainUnit
	if !s.stable(d.unit) {
		return
	}
	body := d.node.(*ast.FuncDecl).Body
	d.body = s.lower(s.unitsOf(body, d.unit))
	if d.body == mainUnit && !d.ownLine && s.splitBody(d) {
		d.body = s.lower(s.unitsOf(body, d.unit))
	}
}

func (s *splitter) hookName(d *decl) string {
	h := "Hook"
	if d.recv != nil {
		h += upper(strings.TrimLeft(d.recv.Name(), "_"))
	}
	return h + upper(strings.TrimLeft(strings.TrimPrefix(d.objs[0].Name(), "rb"), "_"))
}

// firstAbove is a declaration n names in a package reaches refuses, or nil.
func (s *splitter) firstAbove(n ast.Node, reaches func(string) bool) *decl {
	var up *decl
	s.deps(n, func(x *decl) {
		if up == nil && !reaches(x.unit) {
			up = x
		}
	})
	return up
}

func (s *splitter) show(d *decl) string {
	if d.recv != nil {
		return d.recv.Name() + "." + d.objs[0].Name()
	}
	return d.name()
}

func upper(n string) string {
	r, w := utf8.DecodeRuneInString(n)
	return string(unicode.ToUpper(r)) + n[w:]
}

// exported is n's exported form. X marks a name that started with an underscore, which only the compiler writes.
func exported(n string) string {
	switch {
	case ast.IsExported(n), n == "_":
		return n
	case n[0] == '_':
		return "X" + n
	}
	return upper(n)
}

// home is the package a use of an identifier is compiled in: a hooked function's body, a raised list, a lifted closure and a
// part of main are not in their declaration's.
func (s *splitter) home(d *decl, p token.Pos) string {
	if d.hook != "" && p >= d.node.(*ast.FuncDecl).Body.Pos() {
		if d.user != nil && d.user.has(p) {
			return mainUnit
		}
		return d.body
	}
	if s.raised(d, p) {
		return mainUnit
	}
	for n, l := range s.lifted {
		if p >= n.Pos() && p < n.End() {
			return l.unit
		}
	}
	if d.name() == "main" && len(s.chunks) > 0 {
		if c := s.chunkAt(p); c != nil {
			return c.unit
		}
	}
	return d.unit
}

func (s *splitter) declAt(p token.Pos) *decl {
	o := s.off(p)
	i, ok := slices.BinarySearchFunc(s.decls, o, func(d *decl, o int) int {
		if d.end <= o {
			return -1
		}
		if d.start > o {
			return 1
		}
		return 0
	})
	if !ok {
		return nil
	}
	return s.decls[i]
}

// rename picks the names. A package-level name loses its namespace where the package says it (Billing_Invoice is
// billing.Invoice) and is exported when another package uses it; a field or method name is one name program-wide, since an
// interface may ask any type for it.
func (s *splitter) rename() {
	crossed, where := s.crossings()
	if s.api != nil { // the wrappers name them from another package
		for n := range s.apiNames() {
			if o := s.pkg.Scope().Lookup(n); o != nil {
				crossed[o] = true
			}
		}
	}
	s.renameMembers(where)
	s.renameTop(crossed)
	s.nameUnits()
}

// crossings are the package-level names used outside their package, and each field or method name's packages: where it is
// declared and where it is used.
func (s *splitter) crossings() (map[types.Object]bool, map[string]map[string]bool) {
	crossed := map[types.Object]bool{}
	where := map[string]map[string]bool{}
	at := func(n, u string) {
		if where[n] == nil {
			where[n] = map[string]bool{}
		}
		where[n][u] = true
	}
	for _, d := range s.decls {
		s.crossHook(d, crossed)
		if lit := varLit(d); lit != nil && slices.ContainsFunc(lit.Elts, func(e ast.Expr) bool { return s.raised(d, e.Pos()) }) {
			crossed[d.objs[0]] = true // package main sets its list
		}
		ast.Inspect(d.node, func(n ast.Node) bool {
			if lit, ok := n.(*ast.CompositeLit); ok {
				s.positional(lit, func(f *types.Var) {
					at(f.Name(), s.home(d, lit.Pos()))
					if x := s.declAt(f.Pos()); x != nil {
						at(f.Name(), x.unit)
					}
				})
			}
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			o := s.info.Uses[id]
			if o == nil {
				o = s.info.Defs[id]
			}
			u := s.home(d, id.Pos())
			switch {
			case o == nil:
				if s.uses[id] {
					at(id.Name, u)
				}
				s.crossParent(id, u, crossed)
			case o.Parent() == s.pkg.Scope():
				if x := s.of[o]; x != nil && x.unit != u {
					crossed[o] = true
				}
			case o.Pkg() == s.pkg && isMember(o):
				s.crossEmbedded(o, u, crossed)
				at(id.Name, u)
				if x := s.declAt(o.Pos()); x != nil {
					at(id.Name, x.unit)
				}
			}
			return true
		})
	}
	return crossed, where
}

// crossEmbedded adds the type of an embedded field used in unit u: the field is named after its type, which is exported for it.
func (s *splitter) crossEmbedded(o types.Object, u string, crossed map[types.Object]bool) {
	if v, ok := o.(*types.Var); !ok || !v.Embedded() {
		return
	}
	if t := s.pkg.Scope().Lookup(o.Name()); t != nil && s.of[t] != nil && s.of[t].unit != u {
		crossed[t] = true
	}
}

// parent is the type a selector the checker left alone names as an embedded field (x.super_Foo_), or nil.
func (s *splitter) parent(id *ast.Ident) types.Object {
	if !s.uses[id] || !strings.HasPrefix(id.Name, "super_") {
		return nil
	}
	if t := s.pkg.Scope().Lookup(id.Name); t != nil && s.of[t] != nil && s.of[t].isType() {
		return t
	}
	return nil
}

func (s *splitter) crossParent(id *ast.Ident, u string, crossed map[types.Object]bool) {
	if t := s.parent(id); t != nil && s.of[t].unit != u {
		crossed[t] = true
	}
}

// crossHook adds the types of a hooked function's signature: main writes it again.
func (s *splitter) crossHook(d *decl, crossed map[types.Object]bool) {
	if d.hook == "" {
		return
	}
	for _, n := range d.surface() {
		ast.Inspect(n, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				if o := s.info.Uses[id]; o != nil && o.Parent() == s.pkg.Scope() {
					crossed[o] = true
				}
			}
			return true
		})
	}
}

func (s *splitter) renameMembers(where map[string]map[string]bool) {
	members := map[string]bool{}
	for n := range where {
		members[n] = true
	}
	for _, m := range s.meth {
		members[m.name] = true
	}
	for _, n := range slices.Sorted(maps.Keys(where)) {
		below := false // a stable package's names do not wait for another to use them
		for u := range where[n] {
			below = below || s.stable(u)
		}
		if ast.IsExported(n) || !below && len(where[n]) < 2 || n == "error" || n == "_" {
			continue
		}
		e := exported(n)
		if goMethods[e] {
			e += "_"
		}
		for members[e] {
			e += "_"
		}
		members[e] = true
		s.member[n] = e
	}
}

// goMethods are the names Go's libraries look for on a value: no field or method becomes one.
var goMethods = map[string]bool{
	"As": true, "Close": true, "Error": true, "Flush": true, "Format": true, "GoString": true, "Is": true, "Len": true, "Less": true, "Read": true,
	"ReadFrom": true, "String": true, "Swap": true, "Temporary": true, "Timeout": true, "Unwrap": true, "Write": true, "WriteString": true, "WriteTo": true,
}

func (s *splitter) renameTop(crossed map[types.Object]bool) {
	taken := map[string]map[string]bool{}
	scope := s.pkg.Scope()
	for _, n := range scope.Names() {
		if d := s.of[scope.Lookup(n)]; d != nil {
			if taken[d.unit] == nil {
				taken[d.unit] = map[string]bool{}
			}
			taken[d.unit][n] = true
		}
	}
	for _, n := range scope.Names() {
		o := scope.Lookup(n)
		d := s.of[o]
		if d == nil || n == "main" {
			continue
		}
		out := crossed[o] || s.stable(d.unit) // a stable package's names do not wait for another to use them
		e := s.strip(n, d)
		if out {
			e = exported(e)
		}
		if e == n {
			continue
		}
		if taken[d.unit][e] || s.locals[e] || types.Universe.Lookup(e) != nil {
			e = n
			if out {
				e = exported(n)
			}
			for e != n && (taken[d.unit][e] || s.locals[e]) {
				e += "_"
			}
		}
		taken[d.unit][e] = true
		s.names[o] = e
	}
}

// nameUnits picks each package's name.
func (s *splitter) nameUnits() {
	s.idents[mainUnit] = mainUnit
	if s.api != nil {
		s.idents[mainUnit] = "program"
	}
	for id, o := range s.info.Defs { // a local of the user's does not rename a package for the others: alias
		if o != nil && s.locals[id.Name] && !s.below[id.Name] && o.Parent() != s.pkg.Scope() && !isMember(o) {
			if d := s.declAt(id.Pos()); d != nil && s.stable(s.home(d, id.Pos())) {
				s.below[id.Name] = true
			}
		}
	}
	for _, d := range s.decls {
		if s.idents[d.unit] != "" {
			continue
		}
		id := ident(d.unit)
		if token.IsKeyword(id) || types.Universe.Lookup(id) != nil || id == "main" && d.unit != mainUnit {
			id += "pkg"
		}
		for s.below[id] || s.importName(id) || d.unit != rtUnit && id == rtUnit || slices.Contains(slices.Collect(maps.Values(s.idents)), id) {
			id += "pkg"
		}
		s.idents[d.unit] = id // the runtime keeps rt as its package's name and is imported under this one
	}
}

// alias is the name package in imports unit under: its own, unless a local of the user's code has it.
func (s *splitter) alias(unit, in string) string {
	id := s.idents[unit]
	if s.stable(in) {
		return id
	}
	for s.locals[id] || id != s.idents[unit] && slices.Contains(slices.Collect(maps.Values(s.idents)), id) {
		id += "pkg"
	}
	return id
}

// positional calls f for each field a literal without keys sets (rbIvar{"@x", v, false, false}): it names them all.
func (s *splitter) positional(lit *ast.CompositeLit, f func(*types.Var)) {
	if len(lit.Elts) == 0 {
		return
	}
	if _, keyed := lit.Elts[0].(*ast.KeyValueExpr); keyed {
		return
	}
	t := s.info.Types[lit].Type
	if t == nil {
		return
	}
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	if st, ok := t.Underlying().(*types.Struct); ok {
		for v := range st.Fields() {
			if v.Pkg() == s.pkg {
				f(v)
			}
		}
	}
}

func (s *splitter) importName(n string) bool {
	for _, im := range s.file.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		if im.Name != nil && im.Name.Name == n || packageName(p) == n {
			return true
		}
	}
	return false
}

// ident is a package name for a gem or namespace, as Go writes them: lower case, no punctuation.
func ident(unit string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, unit)
}

// strip drops the namespace a package's name already says.
func (s *splitter) strip(n string, d *decl) string {
	r := root(cmp.Or(d.owner, n))
	if d.unit == rtUnit || d.unit == mainUnit {
		return n
	}
	ns := r + "_"
	if ident(r) != ident(d.unit) { // a gem's other namespace
		return n
	}
	for _, p := range []string{"", "New", "super_", "rbSet_"} {
		if rest, ok := strings.CutPrefix(n, p+ns); ok && rest != "" && unicode.IsUpper(rune(rest[0])) {
			return p + rest
		}
	}
	return n
}
