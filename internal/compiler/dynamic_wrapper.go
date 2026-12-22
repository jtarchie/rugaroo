package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// nilKernelBody is the wrapper body for nil held untyped calling a public Kernel/Object method (`nil.should`): nil has no Go methods to assert.
func (c *Compiler) nilKernelBody(name string) []ast.Stmt {
	obj := c.classes["Object"]
	e := obj.lookup(name)
	if e == nil || e.M.Private || e.M.generic() || e.M.Block != nil || name == "initialize" {
		return nil
	}
	return c.dynWrapperBodyOrWarn(obj, e, name)
}

// privateKernelBody is nilKernelBody for a private Kernel function (`format`, `Integer`): the body a receiverless-style call
// (`method(:format)`, `send`) on nil, a bare Object or a Proc runs (decision 141).
func (c *Compiler) privateKernelBody(name string) []ast.Stmt {
	obj := c.classes["Object"]
	e := obj.lookup(name)
	if e == nil || !e.M.Private || e.M.generic() || e.M.Block != nil || name == "initialize" || rubyPrivate[name] {
		return nil
	}
	return c.dynWrapperBodyOrWarn(obj, e, name)
}

// dynWrapper is one class's wrapper for a name, before emission.
type dynWrapper struct {
	cls     *Class
	e       *entry
	private bool
	body    []ast.Stmt
}

// dynArm is a wrapper body shared by the classes in ids: self is recv
// asserted to iface, or recv itself when iface is empty.
type dynArm struct {
	ids     []string
	iface   string
	body    []ast.Stmt
	private bool
	members []dynWrapper
	undo    func() // restores members[0]'s body, which a one-member arm emits as its own wrapper
}

// seqNames are the whole-array methods a dynamic call answers through the untyped view (decision 236), by the helper
// that answers them: one body for every element type. The block-taking ones (decision 302) were per-shape wrappers,
// each naming its Enumerable chain once per element type (brew: 393 Array shapes).
var seqNames = viewHelpers(map[string][]string{
	"rbViewCall": {"sort", "sort!", "reverse", "reverse!", "compact", "include?", "index", "find_index", "rindex",
		"count", "max", "min", "join", "uniq", "uniq!", "+", "-", "difference", "&", "intersection", "intersect?", "|", "union", "*",
		"delete", "delete_at", "concat", "replace", "fill", "insert", "rotate", "take", "drop", "assoc", "rassoc", "flatten", "flatten!", "transpose"},
	"rbViewBlockCall": {"each", "each_entry", "each_with_index", "each_index", "reverse_each", "each_slice", "each_cons", "cycle",
		"first", "select", "filter", "find_all", "reject", "select!", "filter!", "keep_if", "reject!", "delete_if", "map!", "collect!",
		"find", "detect", "rfind", "inject", "reduce", "each_with_object", "sort_by", "sort_by!", "max_by", "min_by",
		"take_while", "drop_while", "bsearch", "bsearch_index", "filter_map"},
	"rbViewPredicate": {"all?", "any?", "none?", "one?"},
	"rbViewSum":       {"sum"},
	"rbViewCore": {"length", "size", "empty?", "frozen?", "to_a", "entries", "deconstruct", "itself", "dup", "clear", "[]",
		"slice", "at", "fetch", "fetch_values", "dig", "last", "[]=", "<<", "push", "append", "unshift", "prepend", "pop",
		"shift", "shuffle", "shuffle!", "sample"},
	"rbViewGrep": {"grep", "grep_v"},
})

func viewHelpers(by map[string][]string) map[string]string {
	out := map[string]string{}
	for fn, names := range by {
		for _, n := range names {
			out[n] = fn
		}
	}
	return out
}

// hashViewNames are the whole-hash methods a dynamic call answers through the Hash view (decisions 236, 302), by helper.
var hashViewNames = viewHelpers(map[string][]string{
	"rbHashViewCall": {"merge", "merge!", "update", "except", "slice", "to_h", "compact", "compact!", "flatten", "value?",
		"has_value?", "key", "replace", "<", "<=", ">", ">="},
	"rbHashViewBlockCall": {"each", "each_pair", "each_entry", "each_key", "each_value", "each_with_index", "each_slice",
		"each_cons", "cycle", "select", "filter", "reject", "select!", "filter!", "keep_if", "reject!", "delete_if", "count",
		"find", "detect", "inject", "reduce", "each_with_object", "transform_values!"},
	"rbHashViewPredicate": {"all?", "any?", "none?", "one?"},
})

// dynPinned names wrappers Go code asserts for by method (rbCmp's DynOp_cmp,
// the dispatchers' fallbacks): each class keeps its own. (rbToJson asserts
// DynToJson only after ToJson(...any), the signature of every prelude to_json.)
var dynPinned = map[string]bool{"<=>": true, "method_missing": true, "respond_to_missing?": true}

// dynWrappers splits name's wrappers into those emitted per class and the
// arms shared by two or more classes. Growing with definitions, not with
// classes × names, is what keeps a program of many classes buildable
// (decision 85).
// includedEntry is name's method from one of cls's included modules, the last include first, with the include's type
// arguments bound, or nil.
func (c *Compiler) includedEntry(cls *Class, name string) *entry {
	for i := len(cls.Includes) - 1; i >= 0; i-- {
		inc := cls.Includes[i]
		if inc.Mod == nil {
			continue
		}
		if e := inc.Mod.lookup(name); e != nil {
			env := map[string]Type{}
			for j, p := range inc.Mod.TypeParams {
				if j < len(inc.Args) {
					env[p] = inc.Args[j]
				}
			}
			return &entry{M: e.M, Owner: e.Owner, Env: composeEnv(e.Env, env), Entry: cls}
		}
	}
	return nil
}

func (c *Compiler) dynWrappers(name string) ([]dynWrapper, []*dynArm) {
	var own, ws []dynWrapper
	var bare []*Class // struct classes that answer name with no wrapper of their own
	arms := map[string]*dynArm{}
	var keys []string
	for _, cls := range c.classList {
		e, private := c.dynEntry(cls, name)
		if e == nil && !cls.IsModule && !cls.universal && cls.lookup(name) != nil {
			// the own method cannot be called dynamically (Array#to_h is generic over its pairs' types): an included
			// module's answers, as MRI's would for the elements it gets (Enumerable#to_h, decision 194)
			if alt := c.includedEntry(cls, name); alt != nil && !alt.M.generic() && (alt.M.Block == nil || c.dynBlockable(name, alt.M)) && !growsTypeParams(cls, alt) {
				e, private = alt, alt.M.Private && !rubyPrivate[name]
			}
		}
		w := dynWrapper{cls: cls, e: e, private: private}
		if e != nil {
			w.body = c.dynWrapperBodyOrWarn(cls, e, name)
		}
		if len(w.body) == 0 {
			if cls.isStruct() && cls.lookup(name) != nil {
				bare = append(bare, cls)
			}
			continue
		}
		c.freeCall(cls, e, w.body)
		ws = append(ws, w)
	}
	asserted := c.dynAsserted(name)
	for _, w := range ws {
		// the owner joins its subclasses' arm unless Go reaches the wrapper by method, on it or promoted to a class below that has none (decision 505)
		ownerArm := w.cls == w.e.Owner && !asserted && !slices.ContainsFunc(bare, func(b *Class) bool { return b.isSubclassOf(w.cls) })
		iface, undo, ok := c.dynShareable(w, name, ownerArm)
		if !ok {
			own = append(own, w)
			continue
		}
		key := fmt.Sprintf("%t\x00%s\x00%s", w.private, iface, stmtsKey(w.body))
		a := arms[key]
		if a == nil {
			a = &dynArm{iface: iface, body: w.body, private: w.private, undo: undo}
			arms[key] = a
			keys = append(keys, key)
		}
		a.ids = append(a.ids, strconv.Itoa(c.classID(w.cls)))
		a.members = append(a.members, w)
	}
	var shared []*dynArm
	for _, k := range keys {
		if a := arms[k]; len(a.members) > 1 {
			shared = append(shared, a)
		} else {
			a.undo()
			own = append(own, a.members[0])
		}
	}
	return own, shared
}

// dynAsserted: Go code asserts name's wrapper by method (rbConv's DynToInt, rbHashViewArg's DynToHash, const_missing, a numeric tower's coerce), so a subclass in a shared arm answers it through its owner's promoted wrapper.
func (c *Compiler) dynAsserted(name string) bool {
	return name == "const_missing" || name == "coerce" || towerOps[name] || c.goCalled()["Dyn"+goMethodName(name)]
}

// freeCall rewrites a wrapper's forwarder call of a Kernel method (`self.Sleep(`) into the free func over
// `any` (`Kernel_Sleep[any](self, `): one instantiation for every class, and no selector or interface
// literal naming the method, which would keep the forwarder on every reached class (decision 121). Only a
// universal owner: a named constraint's free func (`Module_Name[ModuleI]`) is not the method a metaclass's
// synth `Name()` overrides in Go, and a module constraint (`Comparable_Self[Self]`) needs the concrete class.
func (c *Compiler) freeCall(cls *Class, e *entry, body []ast.Stmt) {
	var calls []*ast.CallExpr
	walkStmts(body, false, func(n ast.Node) {
		if call, ok := n.(*ast.CallExpr); ok && selfMethod(call, e.M.GoName) != nil {
			calls = append(calls, call)
		}
	})
	if len(calls) == 0 || c.isDirectMethod(e.M) {
		return
	}
	targ := "any"
	if !e.Owner.universal {
		targ = c.ownerIface(cls, e)
		if targ == "" {
			return
		}
	}
	fun := ast.Expr(id(freeFuncName(e.M)))
	if !c.plainSelf(e.M) {
		fun = &ast.IndexExpr{X: fun, Index: typeX(targ)}
	}
	for _, call := range calls {
		call.Fun, call.Args = fun, append([]ast.Expr{call.Fun.(*ast.SelectorExpr).X}, call.Args...)
	}
}

// selfMethod is the self of a call self.name(...), or nil.
func selfMethod(call *ast.CallExpr, name string) *ast.Ident {
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == name {
		if x, ok := sel.X.(*ast.Ident); ok && x.Name == "self" {
			return x
		}
	}
	return nil
}

// ownerIface is the interface a struct class's wrapper instantiates an inherited class body with, as its forwarder
// does (decision 209): the owner's, which every class below it implements, so no forwarder is selected. "" for a
// module (its constraint may name Self), a generic owner, a wrapper on a primitive, or a class object: a metaclass
// answers Module's and Class's methods through Go-level overrides (synth Name, decision 121) that a promoted wrapper
// of its parent's would bypass.
func (c *Compiler) ownerIface(cls *Class, e *entry) string {
	if !cls.isStruct() || len(cls.TypeParams) > 0 || cls.metaOf != nil || e.Owner.IsModule || !e.Owner.isStruct() || len(e.Owner.TypeParams) > 0 || e.Owner.isSubclassOf(c.classes["Module"]) {
		return ""
	}
	return e.Owner.objType()
}

// dynGenerated: e comes from the prelude, or is a metaclass's generated
// new/name/to_s/inspect, not a method a user file defines.
func (c *Compiler) dynGenerated(e *entry) bool {
	return e.M.Kind == kindSynth || e.M.File != nil && e.M.File.isPrelude()
}

var selfIdent = regexp.MustCompile(`\bself\b`)

// re compiles pattern once per compile: dynShareable's per-owner and per-class patterns repeat for every wrapper.
func (c *Compiler) re(pattern string) *regexp.Regexp {
	if r, ok := c.reCache[pattern]; ok {
		return r
	}
	if c.reCache == nil {
		c.reCache = map[string]*regexp.Regexp{}
	}
	r := regexp.MustCompile(pattern)
	c.reCache[pattern] = r
	return r
}

// dynShareable is w's body with nothing particular to its class, and the
// interface its self must satisfy: a struct class (it has a _ClassID) reaching
// a prelude or generated method whose body only calls that method on self, or passes self
// to a universal owner's free func, whose Self is any. It edits w.body in place; undo restores it.
func (c *Compiler) dynShareable(w dynWrapper, name string, ownerArm bool) (iface string, undo func(), ok bool) {
	cls, e := w.cls, w.e
	if !c.shareableClass(w, name) {
		return "", nil, false
	}
	body := w.body
	s := &shareScan{consumed: map[*ast.Ident]bool{}}
	if e.Owner.universal {
		if u := unboxLeafSelf(cls, body); u != nil {
			s.undos = append(s.undos, u)
		}
	}
	walkStmts(body, false, func(n ast.Node) {
		if call, ok := n.(*ast.CallExpr); ok {
			s.calls = append(s.calls, call)
		}
	})
	if e.Owner.universal {
		s.anyTypeArg(c.goType(TClass{C: cls}))
		s.anyTypeArg(c.recvType(cls))
	}
	s.cut(func(call *ast.CallExpr) bool { return typeArg(call) == "any" })
	// a plain free func of the owner (its overloads too: Kernel___Sleep0) takes self as any or the owner's interface (decision 210)
	plain := func(call *ast.CallExpr) bool { return plainOwnerFunc(call.Fun, e.Owner.Name+"_") }
	if e.Owner.universal {
		s.cut(plain)
	}
	if oi := c.ownerIface(cls, e); oi != "" && (s.cut(func(call *ast.CallExpr) bool { return typeArg(call) == goRender(typeX(oi)) }) || s.cut(plain)) {
		iface = oi // self is recv asserted to the owner's interface
		s.cut(plain)
	} else if oi == "" && !e.Owner.universal && !e.Owner.IsModule && e.Owner.isStruct() && len(e.Owner.TypeParams) == 0 && c.plainSelf(e.M) && s.cut(plain) {
		// a class object's body already calls the owner's plain func (Module_ConstGet(self, ...)): the same text serves every metaclass
		iface = e.Owner.objType()
	}
	if mod := e.Owner; iface == "" && c.moduleArm(cls, e) && s.instAt(freeFuncName(e.M), &ast.IndexExpr{X: goExpr(mod.selfName()), Index: ast.NewIdent("any")}) {
		// a module method's body over the constraint itself (decision 208), the same for every includer (decision
		// 234): self asserted to the constraint. Dispatched or not: a private one was a wrapper on each includer, and an
		// instantiation of the module's body per includer's interface (decision 485)
		iface = mod.selfName() + "[any]"
	}
	if !w.private && iface == "" && s.cutRecv(e.M.GoName) {
		env := composeEnv(e.Env, nil)
		env["Self"] = c.selfTypeFor(*e, cls)
		ps, ret := c.sig(e.M, env)
		iface = fmt.Sprintf("interface{ %s(%s) %s }", e.M.GoName, ps, ret)
	}
	names := c.re(`\b` + regexp.QuoteMeta(cls.Name) + `(I|_Meta|_class)?\b`) // the class's own Go names, not a substring (rbArity holds an A)
	// an owner's own wrapper is a Go method promoted to every struct below it, compiled per class and never called: its body names it only as its subclasses' bodies do, so it shares their arm (decision 505); Module's `<=>` too, though Go asserts DynOp_cmp, as rbCmpFailed answers a class object without it (decision 506)
	ownName := !ownerArm && !c.moduleCmp(e.M) && (anyText(body, names.MatchString) || names.MatchString(iface))
	if s.selfLeft(body) || ownName {
		s.undo()
		return "", nil, false
	}
	return iface, s.undo, true
}

// shareScan is dynShareable's walk of a body: its calls, the selfs a sharing pattern takes, and the edits made.
type shareScan struct {
	calls    []*ast.CallExpr
	consumed map[*ast.Ident]bool
	undos    []func()
}

func (s *shareScan) undo() {
	for i := len(s.undos) - 1; i >= 0; i-- {
		s.undos[i]()
	}
}

// cut takes the self of each call match holds for whose first argument starts with a self not yet taken.
func (s *shareScan) cut(match func(*ast.CallExpr) bool) (hit bool) {
	for _, call := range s.calls {
		if self := selfFirst(call); self != nil && !s.consumed[self] && match(call) {
			s.consumed[self], hit = true, true
		}
	}
	return hit
}

// cutRecv takes the receiver of each self.name(...) not yet taken.
func (s *shareScan) cutRecv(name string) (hit bool) {
	for _, call := range s.calls {
		if self := selfMethod(call, name); self != nil && !s.consumed[self] {
			s.consumed[self], hit = true, true
		}
	}
	return hit
}

// anyTypeArg makes each F[t](self...) F[any](self...).
func (s *shareScan) anyTypeArg(t string) {
	t = goRender(typeX(t))
	for _, call := range s.calls {
		if typeArg(call) == t {
			ix := call.Fun.(*ast.IndexExpr)
			old := ix.Index
			ix.Index = id("any")
			s.undos = append(s.undos, func() { ix.Index = old })
		}
	}
}

// instAt makes each free[...](self...) free[cons](self...), taking its self.
func (s *shareScan) instAt(free string, cons ast.Expr) (hit bool) {
	for _, call := range s.calls {
		if x, ok := instOf(call, free); ok && selfFirst(call) != nil {
			old := call.Fun
			call.Fun = &ast.IndexExpr{X: x, Index: cons}
			s.undos = append(s.undos, func() { call.Fun = old })
			s.consumed[selfFirst(call)], hit = true, true
		}
	}
	return hit
}

// selfLeft: body still names self where no pattern took it (a literal or comment saying self counts, as in its text).
func (s *shareScan) selfLeft(body []ast.Stmt) bool {
	left := anyText(body, func(t string) bool { return t != "self" && selfIdent.MatchString(t) })
	walkStmts(body, false, func(n ast.Node) {
		if x, ok := n.(*ast.Ident); ok && x.Name == "self" && !s.consumed[x] {
			left = true
		}
	})
	return left
}

// typeArg is the rendered type argument of a call F[T](self...), "" for any other call.
func typeArg(call *ast.CallExpr) string {
	if ix, ok := call.Fun.(*ast.IndexExpr); ok && selfFirst(call) != nil {
		return goRender(ix.Index)
	}
	return ""
}

// moduleArm reports a module method whose wrapper body can take the module's constraint as Self, the same for every
// includer: dispatched (decision 234), or by decision 208's condition (decision 485).
func (c *Compiler) moduleArm(cls *Class, e *entry) bool {
	mod := e.Owner
	if !mod.IsModule || mod.universal || len(mod.TypeParams) > 0 {
		return false
	}
	return c.dispatchable(mod, e.M) || !sigMentions(e.M, cls) && !c.constraintNamesSelf(mod)
}

// selfFirst is the self a call's first argument starts with (F(self, ...), F(self.x)), or nil.
func selfFirst(call *ast.CallExpr) *ast.Ident {
	if len(call.Args) == 0 {
		return nil
	}
	x := call.Args[0]
	for {
		switch y := x.(type) {
		case *ast.Ident:
			if y.Name == "self" {
				return y
			}
			return nil
		case *ast.SelectorExpr:
			x = y.X
		case *ast.CallExpr:
			x = y.Fun
		case *ast.IndexExpr:
			x = y.X
		case *ast.IndexListExpr:
			x = y.X
		case *ast.SliceExpr:
			x = y.X
		case *ast.TypeAssertExpr:
			x = y.X
		case *ast.BinaryExpr:
			x = y.X
		default:
			return nil
		}
	}
}

// plainOwnerFunc: fun names lit followed by one or more word characters (Kernel_Sleep for lit Kernel_).
func plainOwnerFunc(fun ast.Expr, lit string) bool {
	var name string
	switch f := fun.(type) {
	case *ast.Ident:
		name = f.Name
	case *ast.SelectorExpr:
		name = f.Sel.Name
	}
	rest, ok := strings.CutPrefix(name, lit)
	if !ok || rest == "" {
		return false
	}
	for i := range len(rest) {
		if !isASCIIWord(rest[i]) {
			return false
		}
	}
	return true
}

// instOf is the name node of a call free[A, ...](...) whose type arguments hold no brackets.
func instOf(call *ast.CallExpr, free string) (ast.Expr, bool) {
	var x ast.Expr
	var idx []ast.Expr
	switch f := call.Fun.(type) {
	case *ast.IndexExpr:
		x, idx = f.X, []ast.Expr{f.Index}
	case *ast.IndexListExpr:
		x, idx = f.X, f.Indices
	default:
		return nil, false
	}
	if n, ok := x.(*ast.Ident); !ok || n.Name != free {
		return nil, false
	}
	for _, t := range idx {
		if strings.Contains(goRender(t), "]") {
			return nil, false
		}
	}
	return x, true
}

// unboxLeafSelf: self is never nil, so a leaf's `-> self` needs no rbPtrAny and shares one [any] arm (decision 398); nil when no edit.
func unboxLeafSelf(cls *Class, body []ast.Stmt) func() {
	if !cls.leaf() || len(body) == 0 {
		return nil
	}
	ret, ok := body[len(body)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return nil
	}
	box, ok := ret.Results[0].(*ast.CallExpr)
	if !ok || len(box.Args) != 1 || box.Ellipsis.IsValid() {
		return nil
	}
	if f, ok := box.Fun.(*ast.IndexExpr); !ok || !isIdent(f.X, "rbPtrAny") || !isIdent(f.Index, cls.Name) {
		return nil
	}
	in, ok := box.Args[0].(*ast.CallExpr)
	if !ok || len(in.Args) != 1 || in.Ellipsis.IsValid() || !isIdent(in.Args[0], "self") {
		return nil
	}
	if f, ok := in.Fun.(*ast.IndexExpr); !ok {
		return nil
	} else if star, ok := f.Index.(*ast.StarExpr); !ok || !isIdent(star.X, cls.Name) {
		return nil
	}
	ret.Results[0] = in
	return func() { ret.Results[0] = box }
}

// walkStmts calls fn on every node of list (func literal bodies unless skipFuncs): ast.Inspect panics on commentStmt, notedStmt, leadStmt.
func walkStmts(list []ast.Stmt, skipFuncs bool, fn func(ast.Node)) {
	for _, s := range list {
		walkGo(s, skipFuncs, fn)
	}
}

func walkGo(n ast.Node, skipFuncs bool, fn func(ast.Node)) {
	ast.Inspect(n, func(x ast.Node) bool {
		if x == nil {
			return false
		}
		fn(x)
		switch x := x.(type) {
		case *commentStmt:
			return false
		case *notedStmt:
			walkGo(x.Stmt, skipFuncs, fn)
			return false
		case *leadStmt:
			walkGo(x.Stmt, skipFuncs, fn)
			return false
		case *ast.FuncLit:
			if !skipFuncs {
				walkGo(x.Type, skipFuncs, fn)
				walkGo(x.Body, skipFuncs, fn)
			}
			return false
		case *ast.BlockStmt:
			walkStmts(x.List, skipFuncs, fn)
			return false
		case *ast.CaseClause:
			for _, e := range x.List {
				walkGo(e, skipFuncs, fn)
			}
			walkStmts(x.Body, skipFuncs, fn)
			return false
		case *ast.LabeledStmt:
			walkGo(x.Label, skipFuncs, fn)
			walkGo(x.Stmt, skipFuncs, fn)
			return false
		}
		return true
	})
}

// anyText reports whether pred holds for a name, literal or comment of list: what a scan of its text would see.
func anyText(list []ast.Stmt, pred func(string) bool) bool {
	hit := false
	walkStmts(list, false, func(n ast.Node) {
		if hit {
			return
		}
		switch n := n.(type) {
		case *ast.Ident:
			hit = pred(n.Name)
		case *ast.BasicLit:
			hit = pred(n.Value)
		case *commentStmt:
			hit = pred(n.text)
		case *notedStmt:
			hit = pred(n.note)
		case *leadStmt:
			hit = slices.ContainsFunc(n.lead, pred)
		}
	})
	return hit
}

// stmtsKey is list as printed: the text two wrapper bodies share an arm by.
func stmtsKey(list []ast.Stmt) string {
	out, err := printBody(list, 4*stmtsSize(list)+8)
	if err != nil {
		panic(fmt.Sprintf("rugaroo: printing a wrapper body: %v", err))
	}
	return out
}

// shareableClass: a struct class, or a generic class whose wrapper body is a universal owner's naming none of its type
// parameters (the same text for every instantiation, so one arm instead of a case per element type in _DynGenN, #96).
func (c *Compiler) shareableClass(w dynWrapper, name string) bool {
	cls := w.cls
	if dynPinned[name] && !c.moduleCmp(w.e.M) {
		return false
	}
	if len(cls.TypeParams) > 0 {
		return w.e.Owner.universal && !mentionsIdent(w.body, cls.TypeParams)
	}
	return cls.isStruct()
}

// emitDynArms emits the shared arms: one switch on the receiver's class ID, so only the classes that reach the method
// take it. A class resolves the name one way, so the public and private arms' IDs are disjoint; a private arm serves
// only a call that may reach private methods (decision 485: one switch, where two cost every public receiver of a
// name with private arms a second assertion).
func dynArms(arms []*dynArm) []ast.Stmt {
	cases := slices.Clone(arms)
	slices.SortStableFunc(cases, func(a, b *dynArm) int { // public first, as when they were two switches
		switch {
		case a.private == b.private:
			return 0
		case b.private:
			return -1
		}
		return 1
	})
	if len(cases) == 0 {
		return nil
	}
	recv, self, ok, cid := id("recv"), id("self"), id("ok"), id("id")
	arm := func(a *dynArm) []ast.Stmt {
		body := a.body
		switch {
		case a.iface != "":
			return []ast.Stmt{ifThen(define(xs(self, ok), &ast.TypeAssertExpr{X: recv, Type: typeX(a.iface)}), ok, body...)}
		case anyText(body, selfIdent.MatchString):
			return append([]ast.Stmt{define(xs(self), recv)}, body...)
		}
		return body
	}
	clauses := make([]ast.Stmt, 0, len(cases)+1)
	for _, a := range cases {
		ids := make([]ast.Expr, len(a.ids))
		for i, s := range a.ids {
			ids[i] = intLit(s)
		}
		body := arm(a)
		if a.private {
			body = []ast.Stmt{ifThen(nil, &ast.BinaryExpr{X: id("how"), Op: token.NEQ, Y: id("rbCall")}, body...)}
		}
		clauses = append(clauses, caseOf(ids, body...))
	}
	clauses = append(clauses, caseOf(nil)) // default: gocritic rejects a one-case switch; Go compiles the cases to a binary search
	return []ast.Stmt{ifThen(define(xs(cid, ok), &ast.TypeAssertExpr{X: recv, Type: typeX("interface{ _ClassID() int }")}), ok,
		&ast.SwitchStmt{Tag: methodCall(cid, "_ClassID"), Body: &ast.BlockStmt{List: clauses}})}
}

// dynWrapperBodyOrWarn is cls's wrapper body for e, or "" with a warning
// when its types cannot cross `any`: calling it dynamically raises
// NoMethodError.
func (c *Compiler) dynWrapperBodyOrWarn(cls *Class, e *entry, name string) (body []ast.Stmt) {
	defer func() {
		if r := recover(); r != nil {
			ce, ok := r.(compileError)
			if !ok {
				panic(r)
			}
			if ce.proof && c.strMut != nil { // a mutable String parameter a dynamic call would bind a plain String to: code D, never a wrapper that raises
				if c.dynEvery { // eager: refused only if pruning keeps the wrapper
					body = textStmts(c.strDynLateBody(c.strDynErr(e.M, "it is called on an untyped receiver")))
					return
				}
				c.strDynRefuse(e.M, "it is called on an untyped receiver")
			}
			c.warn(nil, nil, "%s#%s cannot be called dynamically: %s", cls.RubyName, name, ce.Error())
			body = nil
		}
	}()
	return c.dynWrapperBody(cls, e)
}

// emitDynWrapper emits cls's DynName (_DynName for a private method).
func (c *Compiler) emitDynWrapper(cls *Class, e *entry, name string, private bool, body []ast.Stmt) {
	prefix := "Dyn"
	if private {
		prefix = "_Dyn"
	}
	if cls.RubyName == "Boolean" {
		body = c.boolMarkerBody(name, prefix, body)
	}
	c.funcDecl(funcHead("(self "+c.recvType(cls)+")", prefix+goMethodName(name), "", "args ...any", "any"), nodesBody(body...))
	c.dynWrapped[cls] = append(c.dynWrapped[cls], dynWrapped{name: name, goName: prefix + goMethodName(name), own: !e.M.File.isPrelude()})
}

// boolMarkerBody is Boolean's wrapper body for name when the program reopens TrueClass or FalseClass with it: true and
// false answer their own class's method, as a static call does (markerCall, decision 241), not Object's (Homebrew's
// `false.present?` through an untyped value was true; decision 291).
func (c *Compiler) boolMarkerBody(name, prefix string, body []ast.Stmt) []ast.Stmt {
	var out []ast.Stmt
	for _, side := range []struct {
		cls  string
		cond ast.Expr
	}{{"TrueClass", id("self")}, {"FalseClass", notX(id("self"))}} {
		k := c.classes[side.cls]
		if k == nil {
			continue
		}
		if m := k.Methods[name]; m != nil && m.File != nil && !m.File.isPrelude() {
			nilOf := callOf(&ast.ParenExpr{X: &ast.StarExpr{X: id(k.Name)}}, id("nil"))
			out = append(out, ifThen(nil, side.cond, retX(spreadCall(selX(nilOf, prefix+goMethodName(name)), id("args")))))
		}
	}
	return append(out, body...)
}

func (c *Compiler) dynWrapperBody(cls *Class, e *entry) []ast.Stmt {
	m := e.M
	file := cls.File
	if m.File != nil {
		file = m.File // default arguments are read from the method's source
	}
	f := c.newFctx(file, cls, nil)
	f.lex = m.Scope
	f.locals = map[localKey]*localInfo{}
	f.scope = &scope{vars: map[string]*local{}}
	f.pass = 2
	f.indent = 1
	f.implicitCall = true // the method may be private: method_missing, or one send reaches
	f.plainCalls = cls.isStruct()
	recv := expr{x: ast.NewIdent("self"), typ: cls.instance()}
	if cls.metaOf != nil || cls.isStruct() {
		recv.typ = TClass{C: cls}
		if e.Owner.IsModule && !e.Owner.universal && e.Entry != nil && e.Entry != cls && e.Entry.isStruct() && c.constraintNamesSelf(e.Owner) {
			// the module body is instantiated at its includer, as cls's forwarder is (selfTypeFor): the includer's
			// methods return its interface, which a subclass's Self would not satisfy (decision 217)
			recv.typ = TClass{C: e.Entry}
		}
	}
	env := composeEnv(e.Env, nil)
	for _, p := range cls.TypeParams {
		env[p] = TVar{Name: p}
	}
	for _, p := range m.TypeParams { // a block-taking generic (`Mutex#synchronize`'s T) called dynamically: untyped (decision 243)
		env[p] = TAny{}
	}
	env["Self"] = recv.typ
	cls.containerEnv(env)
	c.emitDynCall(f, e, recv, env, true)
	return textStmts(f.buf.String()) // gen's statement tree still holds text leaves, which the wrapper's analyses cannot see into
}

// emitDynCall emits a call to e from an `args ...any` list: MRI's arity check, each argument converted (TypeError), then the typed call, one arm per count of optional arguments; mix adds the numeric coercion arms, which name the receiver `self`.
func (c *Compiler) emitDynCall(f *fctx, e *entry, recv expr, env map[string]Type, mix bool) {
	m := e.M
	if m.postCount() > 0 {
		if c.emitDynPostCall(f, e, recv, env) {
			return
		}
		f.exprStmt(goCall("panic", "", goCall("NewArgumentError", "", goCall("Ref", "", goCall("String", "", strLit("rugaroo: "+m.String()+" takes post parameters, which a call on an untyped value cannot pass (decision 23)"))))))
		return
	}
	var req, opt int
	var rest *Param
	for i := range m.Params {
		p := &m.Params[i]
		switch {
		case p.Keyword:
		case p.Rest:
			rest = p
		case p.Default != nil:
			opt++
		default:
			req++
		}
	}
	c.dynBlockTwin(f, e, recv, env)
	blk := c.dynCallBlock(f, m, env)
	c.dynBlocklessEnum(f, e, recv)
	var kwh *exprNode // the call's keywords, passed on as **kwh (#51)
	if m.hasKeywords() {
		f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("kwh"), ast.NewIdent("args")}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("rbDyn_kw", "", ast.NewIdent("args"), intLit(strconv.Itoa(req)))}})
		kwh = &exprNode{e: expr{x: ast.NewIdent("kwh"), typ: TClass{C: c.classes["Hash"], Args: []Type{TClass{C: c.classes["Symbol"]}, TAny{}}}}}
	}
	maxArgs := req + opt
	if rest != nil {
		maxArgs = -1
	}
	c.dynWideClassOverloads(f, e, recv, req, maxArgs)
	c.dynArityOverloads(f, e, recv, env, req, maxArgs)
	f.exprStmt(goCall("rbArity", "", goCall("len", "", ast.NewIdent("args")), intLit(strconv.Itoa(req)), intLit(strconv.Itoa(maxArgs))))
	if mix && rest == nil && opt == 0 {
		c.dynTwinsAndNumbers(f, e, recv, env)
	}
	if rest == nil {
		c.dynClassOverloads(f, e, recv, req, opt)
	}
	if m.Name == "<=>" && len(m.Params) == 1 && req == 1 {
		if t, ok := subst(m.Params[0].Type, env).(TClass); ok { // MRI's <=> answers nil for an incomparable argument
			f.openIf(convOK(c.goType(t)), &ast.UnaryExpr{Op: token.NOT, X: ast.NewIdent("ok")})
			f.emitStmtIn("\t", &ast.ReturnStmt{Results: []ast.Expr{ast.NewIdent("nil")}})
			f.closeBlock()
		}
	}
	c.emitHashKeyMiss(f, m, env, req)
	c.emitFetchDefault(f, m, env)
	call := func(k int, withRest bool) {
		nodes := make([]parser.Node, 0, k+1)
		for i := range k {
			t := subst(m.Params[i].Type, env)
			nodes = append(nodes, &exprNode{e: expr{x: c.dynArg(t, i), typ: t}})
		}
		if withRest {
			t := subst(rest.Type, env)
			code := fmt.Sprintf("rbRest[%s](args, %d, %q)...", c.goType(t), k, t.String())
			if isAny(t) {
				code = fmt.Sprintf("args[%d:]...", k) // untyped takes anything, nil included
			}
			nodes = append(nodes, &exprNode{e: expr{x: goExpr(code), typ: t}})
		}
		if kwh != nil {
			nodes = append(nodes, &parser.KeywordHashNode{Elements: []parser.Node{&parser.AssocSplatNode{Value: kwh}}})
		}
		if m.Iterator && blk != nil {
			c.dynIterCall(f, e, recv, env, nodes)
			return
		}
		f.emitDynReturn(f.callEntry(&parser.NilNode{}, e, recv, nodes, blk))
	}
	if opt == 0 {
		call(req, rest != nil)
		return
	}
	f.openSwitch(nil, goCall("len", "", ast.NewIdent("args")))
	for k := req; k < req+opt; k++ {
		f.caseClause(intLit(strconv.Itoa(k)))
		f.indent++
		call(k, false)
		f.indent--
	}
	f.caseClause(nil)
	f.indent++
	call(req+opt, rest != nil)
	f.indent--
	f.closeBlock()
}

// dynArityOverloads routes an argument count the method does not take to its decision-12 `__<name>_<count>`, as a typed call does.
func (c *Compiler) dynArityOverloads(f *fctx, e *entry, recv expr, env map[string]Type, req, maxArgs int) {
	m, cls := e.M, classOf(recv.typ)
	prefix := "__" + overloadBase(m.Name) + "_"
	if strings.HasPrefix(m.Name, "__") && strings.HasSuffix(m.Name, "_0") {
		prefix = strings.TrimSuffix(m.Name, "0") // dynEntry's block-less twin: `all?(Integer)` still takes `__all_q_1`
	} else if cls == nil || strings.HasPrefix(m.Name, "__") {
		return
	}
	if cls == nil {
		return
	}
	for _, x := range cls.methodSet() {
		k, ok := strings.CutPrefix(x.M.Name, prefix)
		if !ok {
			continue // before Atoi: its failure allocates an error for every other method of the class
		}
		n, err := strconv.Atoi(k)
		tw := x.M
		// a count the method itself takes is the twin's only when the method needs a block and the call brought none
		// (`enum.none?` where a dynamic `none? { }` made the block form the wrapper's: Enumerable#__none_q_0; decision 444)
		blockless := err == nil && m.Block != nil && !m.Block.Optional && n >= req && (maxArgs < 0 || n <= maxArgs)
		if err != nil || !blockless && n >= req && (maxArgs < 0 || n <= maxArgs) || tw.generic() || tw.Block != nil || len(tw.Params) != n || tw.hasKeywords() {
			continue
		}
		c.resolveMethod(tw)
		if slices.ContainsFunc(tw.Params, func(p Param) bool { return p.Rest || p.Default != nil }) {
			continue
		}
		envT := maps.Clone(env) // the overload's owner params (Enumerable's E) in the class's terms
		for k, v := range x.Env {
			envT[k] = subst(v, env)
		}
		nodes := make([]parser.Node, n)
		for i := range n {
			t := subst(tw.Params[i].Type, envT)
			nodes[i] = &exprNode{e: expr{x: c.dynArg(t, i), typ: t}}
		}
		if blockless {
			f.openIf(nil, &ast.BinaryExpr{X: &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.EQL, Y: intLit(strconv.Itoa(n))}, Op: token.LAND, Y: &ast.BinaryExpr{X: ast.NewIdent("blk_"), Op: token.EQL, Y: ast.NewIdent("nil")}})
		} else {
			f.openIf(nil, &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.EQL, Y: intLit(strconv.Itoa(n))})
		}
		f.indent++
		f.emitDynReturn(f.callEntry(&parser.NilNode{}, cls.lookup(tw.Name), recv, nodes, nil))
		f.indent--
		f.closeBlock()
	}
}

// emitDynReturn ends a Dyn wrapper arm with res boxed as untyped; a void call runs, then returns nil unless it never returns.
func (f *fctx) emitDynReturn(res expr) {
	if !isVoid(res.typ) {
		f.returnStmt(f.coerceX(&parser.NilNode{}, res, TAny{}))
		return
	}
	if res.src() != "" {
		f.exprStmt(nodeOf(res))
	}
	if !res.noreturn {
		f.returnStmt(ast.NewIdent("nil"))
	}
}

// rbDynFn is the Go name of the dispatcher for Ruby method name.
func rbDynFn(name string) string { return "rbDyn" + goMethodName(name) }

// dynClassOverloads picks a decision-12 overload by its first argument's run-time class, as a typed call picks it by
// the static one: `x.gsub(/re/, s)` on an untyped String is `__gsub_regexp`, not gsub's (String, String).
// With optional params (Time.utc's), each argument count calls the twin with that many, so its defaults run (decision 416).
func (c *Compiler) dynClassOverloads(f *fctx, e *entry, recv expr, req, opt int) {
	m, cls := e.M, classOf(recv.typ)
	if cls == nil || len(m.Params) == 0 || strings.HasPrefix(m.Name, "__") {
		return
	}
	prefix := "__" + overloadBase(m.Name) + "_"
	for _, x := range cls.methodSet() {
		tw := x.M
		// a twin shorter than the method stands for the counts it takes, where the method's own extra parameters are
		// optional: `s.byteslice(a...b)` is `__byteslice_range`, byteslice's (Integer, ?Integer) aside (decision 496)
		short := len(tw.Params) < len(m.Params) && len(tw.Params) >= max(req, 1)
		if !strings.HasPrefix(tw.Name, prefix) || tw.generic() || tw.Block != nil || len(tw.Params) != len(m.Params) && !short {
			continue
		}
		c.resolveMethod(tw)
		env := composeEnv(x.Env, nil)
		cls.containerEnv(env) // a Set subclass's E is untyped
		t, ok := subst(tw.Params[0].Type, env).(TClass)
		if !ok || typeEq(t, subst(m.Params[0].Type, env)) {
			continue
		}
		te := cls.lookup(tw.Name)
		if req == 0 { // `s.lines` with no argument: args[0] would panic before any count guard
			f.openIf(nil, &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.GTR, Y: intLit("0")})
			f.indent++
		}
		f.openIf(define(xs(id("x"), id("ok")), c.dynClassTest(t)), ast.NewIdent("ok"))
		f.indent++
		nodes := []parser.Node{&exprNode{e: expr{x: ast.NewIdent("x"), typ: t}}}
		for i := 1; i < len(tw.Params); i++ {
			pt := tw.Params[i].Type
			nodes = append(nodes, &exprNode{e: expr{x: c.dynArg(pt, i), typ: pt}})
		}
		switch {
		case short:
			f.openIf(nil, &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.EQL, Y: intLit(strconv.Itoa(len(tw.Params)))})
			f.indent++
			f.emitDynReturn(f.callEntry(&parser.NilNode{}, te, recv, nodes, nil))
			f.indent--
			f.closeBlock()
		case opt == 0:
			f.emitDynReturn(f.callEntry(&parser.NilNode{}, te, recv, nodes, nil))
		default:
			for k := max(req, 1); k <= req+opt; k++ {
				f.openIf(nil, &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.EQL, Y: intLit(strconv.Itoa(k))})
				f.indent++
				f.emitDynReturn(f.callEntry(&parser.NilNode{}, te, recv, nodes[:k], nil))
				f.indent--
				f.closeBlock()
			}
		}
		f.indent--
		f.closeBlock()
		if req == 0 {
			f.indent--
			f.closeBlock()
		}
	}
}

// convOK is `_, ok := rbConv[goType](args[0])`.
func convOK(goType string) ast.Stmt {
	return define(xs(id("_"), id("ok")), callOf(&ast.IndexExpr{X: id("rbConv"), Index: typeX(goType)}, &ast.IndexExpr{X: id("args"), Index: intLit("0")}))
}

// dynClassTest is the Go test that args[0] is a t, for an overload picked by class: a generic instantiation converts
// (a gem's Range of untyped bounds is String#slice's Range[Integer]: ruby-macho's LCStr, decision 325).
func (c *Compiler) dynClassTest(t TClass) ast.Expr {
	if len(t.Args) > 0 {
		return callOf(&ast.IndexExpr{X: ast.NewIdent("rbConv"), Index: goExpr(c.goType(t))}, &ast.IndexExpr{X: ast.NewIdent("args"), Index: &ast.BasicLit{Kind: token.INT, Value: "0"}})
	}
	return &ast.TypeAssertExpr{X: &ast.IndexExpr{X: ast.NewIdent("args"), Index: &ast.BasicLit{Kind: token.INT, Value: "0"}}, Type: goExpr(c.goType(t))}
}

// dynTwinsAndNumbers picks a twin by the argument's class (`xs * ","` is
// Array#*'s String twin) and, on a number, mixes the numeric classes.
func (c *Compiler) dynTwinsAndNumbers(f *fctx, e *entry, recv expr, env map[string]Type) {
	cls := classOf(recv.typ)
	if cls == nil {
		return
	}
	if numLevel(cls) < 0 {
		c.dynNumericTwins(f, cls, e, recv)
		return
	}
	c.dynNumericTwins(f, cls, e, expr{x: ast.NewIdent("self"), typ: TClass{C: cls}})
	c.dynNumericMix(f, e, env)
	c.dynNumericTower(f, cls, e, env)
}

// dynNumericMix emits a number wrapper's answer to an argument of another
// number class, as numericMix compiles typed calls: Comparable's methods
// run on rbNum, and an Integer's own operator with a Float is redone by
// its Float, whose wrappers widen Integer arguments (rbAs).
func (c *Compiler) dynNumericMix(f *fctx, e *entry, env map[string]Type) {
	m := e.M
	if len(m.Params) == 0 {
		return
	}
	for _, p := range m.Params {
		if numLevel(classOf(subst(p.Type, env))) < 0 {
			return
		}
	}
	cond := ast.Expr(callOf(ast.NewIdent("rbNumMixed"), ast.NewIdent("self"), ast.NewIdent("args")))
	var ret ast.Expr
	switch {
	case m.Owner == c.classes["Comparable"]:
		args := make([]ast.Expr, len(m.Params))
		for i := range args {
			args[i] = c.dynArg(TAny{}, i)
		}
		cond, ret = callOf(ast.NewIdent("rbNumOther"), ast.NewIdent("self"), ast.NewIdent("args")), f.rbNumCall(nil, m, ast.NewIdent("self"), args).x
	case isClass(env["Self"], "Integer") && !slices.ContainsFunc(m.Params, func(p Param) bool { return !isNumeric(subst(p.Type, env)) }):
		if fe, private := c.dynEntry(c.classes["Float"], m.Name); fe == nil || private {
			return
		}
		ret = spreadCall(&ast.SelectorExpr{X: callOf(ast.NewIdent("Float"), ast.NewIdent("self")), Sel: ast.NewIdent("Dyn" + goMethodName(m.Name))}, ast.NewIdent("args"))
	default:
		return
	}
	f.openIf(nil, cond)
	f.emitStmtIn("\t", &ast.ReturnStmt{Results: []ast.Expr{ret}})
	f.closeBlock()
}

// dynNumericTwins is decision 12's choice of a `__<op>_<class>` twin by the argument's class, made at run time for a number's one-argument method.
func (c *Compiler) dynNumericTwins(f *fctx, cls *Class, e *entry, recv expr) {
	m := e.M
	if len(m.Params) != 1 || !classTwins(m.Name) {
		return
	}
	open := false
	for _, name := range append(slices.Clone(numTower), "String") {
		k := c.classes[name]
		if k == nil {
			continue
		}
		tw := cls.lookup("__" + overloadBase(m.Name) + "_" + snake(k.RubyName))
		if tw == nil || tw.M.generic() || tw.M.Block != nil || len(tw.M.Params) != 1 {
			continue
		}
		if !open {
			f.openTypeSwitch("x", &ast.IndexExpr{X: ast.NewIdent("args"), Index: intLit("0")}) // one type per case: the pruner keeps a case only when its class is kept (no Rational code without a Rational)
			open = true
		}
		t := TClass{C: k}
		f.caseClause(goIdentOr(c.goType(t)))
		f.indent++
		f.emitDynReturn(f.callEntry(&parser.NilNode{}, tw, recv, []parser.Node{&exprNode{e: expr{x: ast.NewIdent("x"), typ: t}}}, nil))
		f.indent--
	}
	if open {
		f.caseClause(nil) // gocritic rejects a one-case switch
		f.closeBlock()
	}
}

// dynNumericTower is numericTower at run time: an argument of another number class the parameter does not take is coerced with self up the tower (rbNumCoerce), and the method sent again.
func (c *Compiler) dynNumericTower(f *fctx, cls *Class, e *entry, env map[string]Type) {
	m := e.M
	if len(m.Params) != 1 || !towerOps[m.Name] && !coerceBitOps[m.Name] || !typeEq(subst(m.Params[0].Type, env), TClass{C: cls}) {
		return
	}
	// a bit operator's only fallback is an object's coerce: with none in the program, the branch would be empty (staticcheck SA4006)
	if !towerOps[m.Name] && !c.ownCoerce() {
		return
	}
	f.openIf(convOK(c.goType(TClass{C: cls})), &ast.UnaryExpr{Op: token.NOT, X: ast.NewIdent("ok")})
	gn := "Dyn" + c.dynGoName(m.Name)
	if towerOps[m.Name] {
		f.emitStmtIn("\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("x"), ast.NewIdent("y"), ast.NewIdent("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("rbNumCoerce", "", ast.NewIdent("self"), &ast.IndexExpr{X: ast.NewIdent("args"), Index: intLit("0")})}}, Cond: ast.NewIdent("ok"), Body: &ast.BlockStmt{}})
		// x's own wrapper, not the rbDyn dispatcher, which a pinned wrapper (DynOp_cmp) would keep in every program
		f.emitTreeIn("\t\t", ifThen(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("r"), ast.NewIdent("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: ast.NewIdent("x"), Type: dynIface(gn)}}}, ast.NewIdent("ok"), &ast.ReturnStmt{Results: []ast.Expr{methodCall(ast.NewIdent("r"), gn, ast.NewIdent("y"))}}))
		f.emitStmtIn("\t\t", &ast.ExprStmt{X: goCall("panic", "", goCall("rbNoMethod", "", strLit(m.Name), ast.NewIdent("x"), ast.NewIdent("false")))})
		f.closeBlock()
	}
	if c.ownCoerce() { // an object's coerce (bindata's primitives answer it through method_missing), as MRI's
		c.noteDyn("coerce")
		c.noteRespond("coerce") // method_missing asks respond_to?(:coerce) of what it delegates to
		f.emitStmtIn("\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("_"), ast.NewIdent("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: &ast.IndexExpr{X: ast.NewIdent("args"), Index: intLit("0")}, Type: dynIface("DynCoerce")}}}, Cond: binX(ast.NewIdent("ok"), token.LOR, goCall("rbHasMissing", "", &ast.IndexExpr{X: ast.NewIdent("args"), Index: intLit("0")})), Body: &ast.BlockStmt{}})
		f.emitStmtIn("\t\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("p")}, Tok: token.DEFINE, Rhs: []ast.Expr{selX(goCall("rbToAry", "", goCall("rbDynCoerce", "", ast.NewIdent("rbCall"), &ast.IndexExpr{X: ast.NewIdent("args"), Index: intLit("0")}, ast.NewIdent("self"))), "s")}}, Cond: &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("p")), Op: token.EQL, Y: intLit("2")}, Body: &ast.BlockStmt{}})
		f.emitTreeIn("\t\t\t", ifThen(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("r"), ast.NewIdent("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: &ast.IndexExpr{X: ast.NewIdent("p"), Index: intLit("0")}, Type: dynIface(gn)}}}, ast.NewIdent("ok"), &ast.ReturnStmt{Results: []ast.Expr{methodCall(ast.NewIdent("r"), gn, &ast.IndexExpr{X: ast.NewIdent("p"), Index: intLit("1")})}}))
		f.closeBlock()
		f.closeBlock()
	}
	f.closeBlock()
}

// emitHashKeyMiss: a dynamic Hash lookup whose key cannot be one of its keys misses (bindata's `choices[nil]`).
func (c *Compiler) emitHashKeyMiss(f *fctx, m *Method, env map[string]Type, req int) {
	miss, ok := hashKeyMiss[m.Name]
	if !ok || m.Owner != c.classes["Hash"] || req < 1 {
		return
	}
	t := subst(m.Params[0].Type, env)
	if isAny(t) {
		return
	}
	if m.Name == "[]" {
		miss = "rbUnbox(Opt(Hash_Default[" + c.goType(env["K"]) + ", " + c.goType(env["V"]) + "](self)))"
	}
	f.openIf(convOK(c.goType(t)), &ast.UnaryExpr{Op: token.NOT, X: ast.NewIdent("ok")})
	f.emitStmtIn("\t", &ast.ReturnStmt{Results: []ast.Expr{goExpr(miss)}})
	f.closeBlock()
}

// emitFetchDefault: a dynamic `h.fetch(k, default)` whose default is not the Hash's V (concurrent-ruby's
// `opts.fetch(:auto_terminate, true)` on a Hash[Symbol, Integer]) answers the value or that default, as MRI's does
// (decision 374).
func (c *Compiler) emitFetchDefault(f *fctx, m *Method, env map[string]Type) {
	if m.Name != "fetch" || m.Owner != c.classes["Hash"] || len(m.Params) != 2 || isAny(env["V"]) || isAny(env["K"]) {
		return
	}
	f.openIf(nil, &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.EQL, Y: intLit("2")})
	f.emitStmtIn("\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("_"), ast.NewIdent("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{callOf(&ast.IndexExpr{X: ast.NewIdent("rbConv"), Index: goExpr(c.goType(env["V"]))}, goCall("rbArg", "", ast.NewIdent("args"), intLit("1")))}}, Cond: &ast.BinaryExpr{X: &ast.UnaryExpr{Op: token.NOT, X: ast.NewIdent("ok")}, Op: token.LAND, Y: &ast.BinaryExpr{X: goCall("rbArg", "", ast.NewIdent("args"), intLit("1")), Op: token.NEQ, Y: ast.NewIdent("nil")}}, Body: &ast.BlockStmt{}})
	f.emitStmtIn("\t\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("k"), ast.NewIdent("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{callOf(&ast.IndexExpr{X: ast.NewIdent("rbConv"), Index: goExpr(c.goType(env["K"]))}, &ast.IndexExpr{X: ast.NewIdent("args"), Index: intLit("0")})}}, Cond: ast.NewIdent("ok"), Body: &ast.BlockStmt{}}) // a key of another type misses: the default, as MRI's
	f.emitTreeIn("\t\t\t", ifThen(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("v"), ast.NewIdent("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{methodCall(ast.NewIdent("self"), "rbGet", ast.NewIdent("k"))}}, ast.NewIdent("ok"), &ast.ReturnStmt{Results: []ast.Expr{ast.NewIdent("v")}}))
	f.closeBlock()
	f.emitStmtIn("\t\t", &ast.ReturnStmt{Results: []ast.Expr{goCall("rbArg", "", ast.NewIdent("args"), intLit("1"))}})
	f.closeBlock()
	f.closeBlock()
}

// ownCoerce reports a non-prelude class defining coerce or method_missing: only its objects can answer an Integer
// operator's coerce call (decision 324), so other programs keep no coerce dispatcher.
func (c *Compiler) ownCoerce() bool {
	if c.coerceOwned == nil {
		v := slices.ContainsFunc(c.classList, func(k *Class) bool {
			return k.File != nil && !k.File.isPrelude() && (k.Methods["coerce"] != nil || k.Methods["method_missing"] != nil)
		})
		c.coerceOwned = &v
	}
	return *c.coerceOwned
}

// hashKeyMiss is what a Hash lookup answers on a dynamic call whose key cannot be one of its keys.
var hashKeyMiss = map[string]string{"[]": "nil", "key?": "Boolean(false)", "include?": "Boolean(false)", "has_key?": "Boolean(false)",
	"member?": "Boolean(false)", "delete": "nil", "dig": "nil"}

// dynArg converts argument i to type t. Past the first it is read through
// rbArg: gosec's G602 tracks the argument count of each call site, and a
// dispatcher branch for more arguments than one site passes (Logger's
// one-argument `write` against REXML's two) reads past it, though rbArity
// has already ruled that branch out.
func (c *Compiler) dynArg(t Type, i int) ast.Expr {
	arg := ast.Expr(&ast.IndexExpr{X: ast.NewIdent("args"), Index: intLit(strconv.Itoa(i))})
	if i > 0 {
		arg = callOf(ast.NewIdent("rbArg"), ast.NewIdent("args"), intLit(strconv.Itoa(i)))
	}
	switch t := t.(type) {
	case TStrBuf:
		panic(compileError{proof: true, msg: strDynMsg("", "it is called on an untyped receiver")})
	case TAny:
		return arg
	case TOpt:
		return c.optOf(t.Elem, arg)
	case TUnion:
		return callOf(goExpr(c.unionFn(t)), arg)
	case TClass, TFunc, TNil, TTuple, TVar, TVoid: // converted and checked by rbAs below
	}
	return callOf(&ast.IndexExpr{X: ast.NewIdent("rbAs"), Index: goExpr(c.goType(t))}, arg, strLit(t.String()))
}

// emitDynPostCall is a Dyn wrapper's call of a method with post parameters (concurrent-ruby's `evaluate_to(*args,
// block)`, decision 254): the leading parameters from the front of args, the posts from the back, the rest between.
// Only required, rest and post parameters, no keywords or block; false for any other shape.
func (c *Compiler) emitDynPostCall(f *fctx, e *entry, recv expr, env map[string]Type) bool {
	m := e.M
	if m.Block != nil || m.hasKeywords() || m.calleeDefaults {
		return false
	}
	var lead, post []Param
	var rest *Param
	for i := range m.Params {
		p := &m.Params[i]
		switch {
		case p.Keyword || p.KwRest || p.Default != nil:
			return false
		case p.Rest:
			rest = p
		case p.Post:
			post = append(post, *p)
		default:
			lead = append(lead, *p)
		}
	}
	maxArgs := len(lead) + len(post)
	if rest != nil {
		maxArgs = -1
	}
	f.exprStmt(goCall("rbArity", "", goCall("len", "", ast.NewIdent("args")), intLit(strconv.Itoa(len(lead)+len(post))), intLit(strconv.Itoa(maxArgs))))
	arg := func(t Type, idx ast.Expr) parser.Node {
		code := ast.Expr(&ast.IndexExpr{X: ast.NewIdent("args"), Index: idx})
		if !isAny(t) {
			code = callOf(&ast.IndexExpr{X: ast.NewIdent("rbAs"), Index: goExpr(c.goType(t))}, code, strLit(t.String()))
		}
		return &exprNode{e: expr{x: code, typ: t}}
	}
	nodes := make([]parser.Node, 0, len(m.Params))
	for i, p := range lead {
		nodes = append(nodes, arg(subst(p.Type, env), intLit(strconv.Itoa(i))))
	}
	if rest != nil {
		t := subst(rest.Type, env)
		end := binX(goCall("len", "", id("args")), token.SUB, intLit(strconv.Itoa(len(post))))
		code := ast.Expr(callOf(&ast.IndexExpr{X: id("rbRest"), Index: typeX(c.goType(t))}, &ast.SliceExpr{X: id("args"), High: end}, intLit(strconv.Itoa(len(lead))), strLit(t.String())))
		if isAny(t) {
			code = &ast.SliceExpr{X: id("args"), Low: intLit(strconv.Itoa(len(lead))), High: end}
		}
		code = &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: goExpr(c.goType(t))}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: code}}}}}
		nodes = append(nodes, &parser.SplatNode{Expression: &exprNode{e: expr{x: code, typ: TClass{C: c.classes["Array"], Args: []Type{t}}}}})
	}
	for j, p := range post {
		nodes = append(nodes, arg(subst(p.Type, env), binX(goCall("len", "", id("args")), token.SUB, intLit(strconv.Itoa(len(post)-j)))))
	}
	f.emitDynReturn(f.callEntry(&parser.NilNode{}, e, recv, nodes, nil))
	return true
}

// dynWideClassOverloads is dynClassOverloads for a twin taking another count of arguments than its method
// (String#[]'s `__idx_regexp(re, capture = 0)` beside `[](i)`, decision 254): chosen by the first argument's class
// and the count, before the method's own arity check would reject the call.
func (c *Compiler) dynWideClassOverloads(f *fctx, e *entry, recv expr, req, maxArgs int) {
	m, cls := e.M, classOf(recv.typ)
	if cls == nil || len(m.Params) == 0 || strings.HasPrefix(m.Name, "__") || maxArgs < 0 { // no rest: each arm is guarded by count
		return // (an optional parameter too: kramdown's untyped `value.split(/re/, -1)` is __split_regexp)
	}
	if slices.ContainsFunc(m.Params, func(p Param) bool { return p.Keyword }) {
		return
	}
	prefix := "__" + overloadBase(m.Name) + "_"
	for _, x := range cls.methodSet() {
		tw := x.M
		if !strings.HasPrefix(tw.Name, prefix) || tw.generic() || tw.Block != nil || len(tw.Params) == len(m.Params) || tw.hasKeywords() {
			continue
		}
		c.resolveMethod(tw)
		treq, tmax := arity(tw)
		if tmax < 0 || treq < 1 || treq == req && tmax == req {
			continue
		}
		env := composeEnv(x.Env, nil)
		cls.containerEnv(env)
		if !cls.IsModule {
			env["Self"] = TClass{C: cls} // a module twin's Range[self] (Comparable's __clamp_1)
		}
		t, ok := subst(tw.Params[0].Type, env).(TClass)
		if !ok || typeEq(t, subst(m.Params[0].Type, env)) {
			continue
		}
		te := cls.lookup(tw.Name)
		f.openIf(nil, &ast.BinaryExpr{X: &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.GEQ, Y: intLit(strconv.Itoa(treq))}, Op: token.LAND, Y: &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.LEQ, Y: intLit(strconv.Itoa(tmax))}})
		f.emitStmtIn("\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("x"), ast.NewIdent("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{c.dynClassTest(t)}}, Cond: ast.NewIdent("ok"), Body: &ast.BlockStmt{}})
		f.indent += 2
		for k := treq; k <= tmax; k++ { // one `if` per count: gocritic rejects a one-case switch
			nodes := []parser.Node{&exprNode{e: expr{x: ast.NewIdent("x"), typ: t}}}
			for i := 1; i < k; i++ {
				pt := subst(tw.Params[i].Type, env)
				nodes = append(nodes, &exprNode{e: expr{x: c.dynArg(pt, i), typ: pt}})
			}
			f.openIf(nil, &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.EQL, Y: intLit(strconv.Itoa(k))})
			f.indent++
			f.emitDynReturn(f.callEntry(&parser.NilNode{}, te, recv, nodes, nil))
			f.indent--
			f.closeBlock()
		}
		f.indent -= 2
		f.closeBlock()
		f.closeBlock()
	}
}

// dynBlocklessEnum: a block method called dynamically with no block and no arguments answers its `__<name>_enum`
// twin, as a typed call does: rubocop's `node.each_ancestor(:class, :module).reverse_each.with_object([])` on the
// Enumerator each_ancestor returns. Without it the wrapper yielded to the missing block (decision 497).
func (c *Compiler) dynBlocklessEnum(f *fctx, e *entry, recv expr) {
	m, cls := e.M, classOf(recv.typ)
	if m.Block == nil || m.Block.Optional || cls == nil || strings.HasPrefix(m.Name, "__") {
		return
	}
	tw := cls.lookup("__" + overloadBase(m.Name) + "_enum")
	if tw == nil || tw.M.Block != nil || tw.M.generic() || len(tw.M.Params) != 0 || len(cls.TypeParams) > 0 && growsTypeParams(cls, tw) {
		return // a twin answering a bigger generic (each_with_index's Enumerator[[E, Integer]]) is a Go instantiation cycle
	}
	f.openIf(nil, &ast.BinaryExpr{X: &ast.BinaryExpr{X: ast.NewIdent("blk_"), Op: token.EQL, Y: ast.NewIdent("nil")}, Op: token.LAND, Y: &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("args")), Op: token.EQL, Y: intLit("0")}})
	f.indent++
	f.emitDynReturn(f.callEntry(&parser.NilNode{}, tw, recv, nil, nil))
	f.indent--
	f.closeBlock()
}
