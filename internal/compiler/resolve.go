package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"
)

// resolver follows go/parser/resolver.go (The Go Authors, BSD license), quirks included: the pruner and the import scan read Ident.Obj, which a tree built as nodes lacks.
type resolver struct {
	pkg        *ast.Scope //nolint:staticcheck // the parser's own types: prune.go reads them
	depth      int        // of the innermost open scope; 0 is pkg
	names      map[string][]scoped
	opened     []int        // len(log) at each open scope
	log        []string     // names declared in open scopes, innermost last
	labels     []*ast.Scope //nolint:staticcheck // the parser's own types: prune.go reads them
	targets    [][]*ast.Ident
	unresolved []*ast.Ident
}

// scoped is a name's object in the scope at depth: a stack per name instead of an ast.Scope map per block, which was most of the resolver's allocation.
type scoped struct {
	obj   *ast.Object //nolint:staticcheck // the parser's own types: prune.go reads them
	depth int
}

// where a declaration goes: the innermost scope, the package or the function's labels.
const (
	inTop = iota
	inPkg
	inLabels
)

var unresolvedObj = new(ast.Object) //nolint:staticcheck // the parser's own types: prune.go reads them

// resolveFile sets Obj on every identifier of f, and f's Scope and Unresolved, from f.Decls alone.
func resolveFile(f *ast.File) {
	pkg := ast.NewScope(nil)
	r := &resolver{pkg: pkg, names: map[string][]scoped{}}
	for _, d := range f.Decls {
		ast.Walk(r, d)
	}
	i := 0
	for _, id := range r.unresolved {
		id.Obj = pkg.Lookup(id.Name)
		if id.Obj == nil {
			r.unresolved[i] = id
			i++
		}
	}
	f.Scope, f.Unresolved = pkg, r.unresolved[:i]
}

func (r *resolver) open() {
	r.depth++
	r.opened = append(r.opened, len(r.log))
}

func (r *resolver) close() {
	n := len(r.opened) - 1
	for _, name := range r.log[r.opened[n]:] {
		s := r.names[name]
		r.names[name] = s[:len(s)-1]
	}
	r.log, r.opened = r.log[:r.opened[n]], r.opened[:n]
	r.depth--
}

// insert is ast.Scope.Insert on the innermost scope: the object already declared there, or nil after declaring obj.
func (r *resolver) insert(obj *ast.Object) *ast.Object { //nolint:staticcheck // the parser's own types: prune.go reads them
	if r.depth == 0 {
		return r.pkg.Insert(obj)
	}
	s := r.names[obj.Name]
	if n := len(s); n > 0 && s[n-1].depth == r.depth {
		return s[n-1].obj
	}
	r.names[obj.Name] = append(s, scoped{obj, r.depth})
	r.log = append(r.log, obj.Name)
	return nil
}

func (r *resolver) lookup(name string) *ast.Object { //nolint:staticcheck // the parser's own types: prune.go reads them
	if s := r.names[name]; len(s) > 0 {
		return s[len(s)-1].obj
	}
	return r.pkg.Lookup(name)
}

// openLabels opens a function's label scope, made when it declares the first.
func (r *resolver) openLabels() {
	r.labels = append(r.labels, nil)
	r.targets = append(r.targets, nil)
}

func (r *resolver) closeLabels() {
	n := len(r.targets) - 1
	for _, id := range r.targets[n] {
		if l := r.labels[n]; l != nil {
			id.Obj = l.Lookup(id.Name)
		}
	}
	r.targets, r.labels = r.targets[:n], r.labels[:n]
}

func (r *resolver) declare(decl, data any, where int, kind ast.ObjKind, ids ...*ast.Ident) {
	for _, id := range ids {
		if id.Obj != nil {
			panic(fmt.Sprintf("rugaroo: resolve: %s declared twice", id.Name))
		}
		obj := ast.NewObj(kind, id.Name)
		obj.Decl, obj.Data = decl, data
		if _, ok := decl.(*ast.Ident); !ok { // a receiver's type parameter is in scope but never an identifier's object
			id.Obj = obj
		}
		if id.Name == "_" {
			continue
		}
		switch where {
		case inTop:
			r.insert(obj)
		case inPkg:
			r.pkg.Insert(obj)
		case inLabels:
			n := len(r.labels) - 1
			if r.labels[n] == nil {
				r.labels[n] = ast.NewScope(nil)
			}
			r.labels[n].Insert(obj)
		}
	}
}

func (r *resolver) shortVarDecl(decl *ast.AssignStmt) {
	for _, x := range decl.Lhs {
		id, ok := x.(*ast.Ident)
		if !ok {
			continue
		}
		obj := ast.NewObj(ast.Var, id.Name)
		obj.Decl = decl
		id.Obj = obj
		if id.Name != "_" {
			if alt := r.insert(obj); alt != nil {
				id.Obj = alt
			}
		}
	}
}

func (r *resolver) resolve(id *ast.Ident, collect bool) {
	if id.Obj != nil {
		panic(fmt.Sprintf("rugaroo: resolve: %s resolved twice", id.Name))
	}
	if id.Name == "_" {
		return
	}
	if obj := r.lookup(id.Name); obj != nil {
		if _, ok := obj.Decl.(*ast.Ident); !ok {
			id.Obj = obj
		}
		return
	}
	if collect {
		id.Obj = unresolvedObj
		r.unresolved = append(r.unresolved, id)
	}
}

func (r *resolver) exprs(list []ast.Expr) {
	for _, x := range list {
		ast.Walk(r, x)
	}
}

func (r *resolver) stmts(list []ast.Stmt) {
	for _, s := range list {
		ast.Walk(r, s)
	}
}

func (r *resolver) resolveList(list *ast.FieldList) {
	if list == nil {
		return
	}
	for _, f := range list.List {
		if f.Type != nil {
			ast.Walk(r, f.Type)
		}
	}
}

func (r *resolver) declareList(list *ast.FieldList, kind ast.ObjKind) {
	if list == nil {
		return
	}
	for _, f := range list.List {
		r.declare(f, nil, inTop, kind, f.Names...)
	}
}

func (r *resolver) funcType(t *ast.FuncType) {
	r.resolveList(t.Params)
	r.resolveList(t.Results)
	r.declareList(t.Params, ast.Var)
	r.declareList(t.Results, ast.Var)
}

func (r *resolver) body(b *ast.BlockStmt) {
	if b == nil {
		return
	}
	r.openLabels()
	defer r.closeLabels()
	r.stmts(b.List)
}

func (r *resolver) recv(recv *ast.FieldList) {
	if recv == nil || len(recv.List) == 0 {
		return
	}
	typ := recv.List[0].Type
	if ptr, ok := typ.(*ast.StarExpr); ok {
		typ = ptr.X
	}
	var decl, res []ast.Expr
	switch t := typ.(type) {
	case *ast.IndexExpr:
		decl, res = []ast.Expr{t.Index}, append(res, t.X)
	case *ast.IndexListExpr:
		decl, res = t.Indices, append(res, t.X)
	default:
		res = append(res, typ)
	}
	for _, x := range decl {
		if id, _ := x.(*ast.Ident); id != nil {
			r.declare(x, nil, inTop, ast.Typ, id)
		} else {
			res = append(res, x)
		}
	}
	for _, x := range res {
		if x != nil {
			ast.Walk(r, x)
		}
	}
	for _, f := range recv.List[1:] {
		if f.Type != nil {
			ast.Walk(r, f.Type)
		}
	}
}

//nolint:cyclop,gocognit // one case per node kind that opens a scope or declares, as the parser's pass has them
func (r *resolver) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.Ident:
		r.resolve(n, true)
	case *ast.FuncLit:
		r.open()
		defer r.close()
		r.funcType(n.Type)
		r.body(n.Body)
	case *ast.SelectorExpr:
		ast.Walk(r, n.X)
	case *ast.StructType:
		r.open()
		defer r.close()
		r.resolveList(n.Fields)
		r.declareList(n.Fields, ast.Var)
	case *ast.FuncType:
		r.open()
		defer r.close()
		r.funcType(n)
	case *ast.CompositeLit:
		if n.Type != nil {
			ast.Walk(r, n.Type)
		}
		for _, e := range n.Elts {
			kv, _ := e.(*ast.KeyValueExpr)
			if kv == nil {
				ast.Walk(r, e)
				continue
			}
			if id, _ := kv.Key.(*ast.Ident); id != nil { // a key may be a field name: tried, never collected
				r.resolve(id, false)
			} else {
				ast.Walk(r, kv.Key)
			}
			ast.Walk(r, kv.Value)
		}
	case *ast.InterfaceType:
		r.open()
		defer r.close()
		r.resolveList(n.Methods)
		r.declareList(n.Methods, ast.Fun)
	case *ast.LabeledStmt:
		r.declare(n, nil, inLabels, ast.Lbl, n.Label)
		ast.Walk(r, n.Stmt)
	case *ast.AssignStmt:
		r.exprs(n.Rhs)
		if n.Tok == token.DEFINE {
			r.shortVarDecl(n)
		} else {
			r.exprs(n.Lhs)
		}
	case *ast.BranchStmt:
		if n.Tok != token.FALLTHROUGH && n.Label != nil {
			d := len(r.targets) - 1
			r.targets[d] = append(r.targets[d], n.Label)
		}
	case *ast.BlockStmt:
		r.open()
		defer r.close()
		r.stmts(n.List)
	case *ast.IfStmt:
		r.open()
		defer r.close()
		if n.Init != nil {
			ast.Walk(r, n.Init)
		}
		ast.Walk(r, n.Cond)
		ast.Walk(r, n.Body)
		if n.Else != nil {
			ast.Walk(r, n.Else)
		}
	case *ast.CaseClause:
		r.exprs(n.List)
		r.open()
		defer r.close()
		r.stmts(n.Body)
	case *ast.SwitchStmt:
		r.open()
		defer r.close()
		if n.Init != nil {
			ast.Walk(r, n.Init)
		}
		if n.Tag != nil {
			if n.Init != nil {
				r.open()
				defer r.close()
			}
			ast.Walk(r, n.Tag)
		}
		if n.Body != nil {
			r.stmts(n.Body.List)
		}
	case *ast.TypeSwitchStmt:
		if n.Init != nil {
			r.open()
			defer r.close()
			ast.Walk(r, n.Init)
		}
		r.open()
		defer r.close()
		ast.Walk(r, n.Assign)
		if n.Body != nil {
			r.stmts(n.Body.List)
		}
	case *ast.CommClause:
		r.open()
		defer r.close()
		if n.Comm != nil {
			ast.Walk(r, n.Comm)
		}
		r.stmts(n.Body)
	case *ast.SelectStmt:
		if n.Body != nil {
			r.stmts(n.Body.List)
		}
	case *ast.ForStmt:
		r.open()
		defer r.close()
		if n.Init != nil {
			ast.Walk(r, n.Init)
		}
		if n.Cond != nil {
			ast.Walk(r, n.Cond)
		}
		if n.Post != nil {
			ast.Walk(r, n.Post)
		}
		ast.Walk(r, n.Body)
	case *ast.RangeStmt:
		r.open()
		defer r.close()
		ast.Walk(r, n.X)
		r.rangeVars(n)
		ast.Walk(r, n.Body)
	case *ast.GenDecl:
		r.genDecl(n)
	case *ast.FuncDecl:
		r.open()
		defer r.close()
		r.recv(n.Recv)
		if n.Type.TypeParams != nil {
			r.declareList(n.Type.TypeParams, ast.Typ)
			r.resolveList(n.Type.TypeParams)
		}
		r.resolveList(n.Type.Params)
		r.resolveList(n.Type.Results)
		r.declareList(n.Recv, ast.Var)
		r.declareList(n.Type.Params, ast.Var)
		r.declareList(n.Type.Results, ast.Var)
		r.body(n.Body)
		if n.Recv == nil && n.Name.Name != "init" {
			r.declare(n, nil, inPkg, ast.Fun, n.Name)
		}
	default:
		return r
	}
	return nil
}

func (r *resolver) rangeVars(n *ast.RangeStmt) {
	var lhs []ast.Expr
	if n.Key != nil {
		lhs = append(lhs, n.Key)
	}
	if n.Value != nil {
		lhs = append(lhs, n.Value)
	}
	if len(lhs) == 0 {
		return
	}
	if n.Tok != token.DEFINE {
		r.exprs(lhs)
		return
	}
	for _, x := range lhs {
		if _, ok := ast.Unparen(x).(*ast.Ident); !ok {
			ast.Walk(r, x)
		}
	}
	r.shortVarDecl(&ast.AssignStmt{Lhs: lhs, Tok: token.DEFINE, TokPos: n.TokPos, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.RANGE, X: n.X}}})
}

func (r *resolver) genDecl(n *ast.GenDecl) {
	if n.Tok == token.CONST || n.Tok == token.VAR {
		kind := ast.Con
		if n.Tok == token.VAR {
			kind = ast.Var
		}
		for i, spec := range n.Specs {
			vs, _ := spec.(*ast.ValueSpec)
			r.exprs(vs.Values)
			if vs.Type != nil {
				ast.Walk(r, vs.Type)
			}
			r.declare(vs, i, inTop, kind, vs.Names...)
		}
	}
	if n.Tok == token.TYPE {
		for _, spec := range n.Specs {
			ts, _ := spec.(*ast.TypeSpec)
			r.declare(ts, nil, inTop, ast.Typ, ts.Name)
			if ts.TypeParams != nil {
				r.open()
				defer r.close()
				r.declareList(ts.TypeParams, ast.Typ)
				r.resolveList(ts.TypeParams)
			}
			ast.Walk(r, ts.Type)
		}
	}
}

// resolveCheck reports where resolveFile and the parser disagree on f, and leaves f as the parser resolved it.
func resolveCheck(fset *token.FileSet, f *ast.File) (report string, differ int) {
	type bound struct {
		id  *ast.Ident
		obj *ast.Object //nolint:staticcheck // the parser's own types: prune.go reads them
	}
	var was []bound
	ast.Inspect(f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			was = append(was, bound{id, id.Obj})
			id.Obj = nil
		}
		return true
	})
	scope, unres := f.Scope, f.Unresolved
	resolveFile(f)
	same := func(a, b *ast.Object) bool { //nolint:staticcheck // the parser's own types: prune.go reads them
		if a == nil || b == nil {
			return a == b
		}
		if a.Kind != b.Kind || a.Name != b.Name {
			return false
		}
		if x, ok := a.Decl.(*ast.AssignStmt); ok {
			y, ok := b.Decl.(*ast.AssignStmt)
			return ok && x.TokPos == y.TokPos
		}
		return a.Decl == b.Decl
	}
	diff := 0
	var out strings.Builder
	for _, w := range was {
		if !same(w.obj, w.id.Obj) {
			if diff < 8 {
				fmt.Fprintf(&out, "  %s %s: parser %v, resolver %v\n", fset.Position(w.id.Pos()), w.id.Name, w.obj, w.id.Obj)
			}
			diff++
		}
		w.id.Obj = w.obj
	}
	scopeDiff := 0
	for name, obj := range scope.Objects {
		if !same(obj, f.Scope.Objects[name]) {
			scopeDiff++
		}
	}
	head := fmt.Sprintf("resolve check: %d identifiers, %d differ; scope %d names (resolver %d), %d differ; unresolved %d (resolver %d)\n", len(was), diff, len(scope.Objects), len(f.Scope.Objects), scopeDiff, len(unres), len(f.Unresolved))
	differ = diff + scopeDiff
	if len(unres) != len(f.Unresolved) {
		differ++
	}
	f.Scope, f.Unresolved = scope, unres
	return head + out.String(), differ
}
