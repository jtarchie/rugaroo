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

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// nilKernelBody is the wrapper body for nil held untyped calling a public Kernel/Object method (`nil.should`): nil has no Go methods to assert.
func (c *Compiler) nilKernelBody(name string) string {
	obj := c.classes["Object"]
	e := obj.lookup(name)
	if e == nil || e.M.Private || e.M.generic() || e.M.Block != nil || name == "initialize" {
		return ""
	}
	return c.dynWrapperBodyOrWarn(obj, e, name)
}

// privateKernelBody is nilKernelBody for a private Kernel function (`format`, `Integer`): the body a receiverless-style call
// (`method(:format)`, `send`) on nil, a bare Object or a Proc runs (decision 141).
func (c *Compiler) privateKernelBody(name string) string {
	obj := c.classes["Object"]
	e := obj.lookup(name)
	if e == nil || !e.M.Private || e.M.generic() || e.M.Block != nil || name == "initialize" || rubyPrivate[name] {
		return ""
	}
	return c.dynWrapperBodyOrWarn(obj, e, name)
}

// dynWrapper is one class's wrapper for a name, before emission.
type dynWrapper struct {
	cls     *Class
	e       *entry
	private bool
	body    string
}

// dynArm is a wrapper body shared by the classes in ids: self is recv
// asserted to iface, or recv itself when iface is empty.
type dynArm struct {
	ids     []string
	iface   string
	body    string
	private bool
	members []dynWrapper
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
	"rbViewCore": {"length", "size", "empty?", "frozen?", "to_a", "to_ary", "entries", "deconstruct", "itself", "dup", "clear", "[]",
		"slice", "at", "fetch", "fetch_values", "dig", "last", "[]=", "<<", "push", "append", "unshift", "prepend", "pop",
		"shift", "shuffle", "shuffle!", "sample"},
	"rbViewGrep": {"grep", "grep_v"},
	"rbViewRows": {"zip", "product", "values_at"},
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
		"find", "detect", "inject", "reduce", "each_with_object", "transform_values!", "transform_keys!"},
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
		if body := c.containerNewBody(cls, e, name); body != "" {
			ws = append(ws, dynWrapper{cls: cls, e: cls.lookup(name), body: body})
			continue
		}
		w := dynWrapper{cls: cls, e: e, private: private}
		if e != nil {
			w.body = c.dynWrapperBodyOrWarn(cls, e, name)
		}
		if w.body == "" {
			if cls.isStruct() && cls.lookup(name) != nil {
				bare = append(bare, cls)
			}
			continue
		}
		w.body = c.freeCall(cls, e, w.body)
		ws = append(ws, w)
	}
	asserted := c.dynAsserted(name)
	for _, w := range ws {
		// the owner joins its subclasses' arm unless Go reaches the wrapper by method, on it or promoted to a class below that has none (decision 505)
		ownerArm := w.cls == w.e.Owner && !asserted && !slices.ContainsFunc(bare, func(b *Class) bool { return b.isSubclassOf(w.cls) })
		iface, body, ok := c.dynShareable(w, name, ownerArm)
		if !ok {
			own = append(own, w)
			continue
		}
		key := fmt.Sprintf("%t\x00%s\x00%s", w.private, iface, body)
		a := arms[key]
		if a == nil {
			a = &dynArm{iface: iface, body: body, private: w.private}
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
			own = append(own, a.members[0])
		}
	}
	return own, shared
}

// containerNewBody is the wrapper of Array.new and Hash.new, generic over elements a call on an untyped class names none
// of: `x.class.new` (diff-lcs) makes an untyped one. "" for any other method.
func (c *Compiler) containerNewBody(cls *Class, e *entry, name string) string {
	if e != nil || name != "new" || cls.metaOf == nil || cls.lookup(name) == nil {
		return ""
	}
	switch cls.metaOf {
	case c.classes["Array"]:
		return "\treturn rbNewArrayDyn(args)\n"
	case c.classes["Hash"]:
		return "\treturn rbNewHashDyn(args)\n"
	}
	return ""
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
func (c *Compiler) freeCall(cls *Class, e *entry, body string) string {
	call := "self." + e.M.GoName + "("
	if !strings.Contains(body, call) || c.isDirectMethod(e.M) {
		return body
	}
	targ := "any"
	if !e.Owner.universal {
		targ = c.ownerIface(cls, e)
		if targ == "" {
			return body
		}
	}
	if c.plainSelf(e.M) {
		targ = ""
	} else {
		targ = "[" + targ + "]"
	}
	body = strings.ReplaceAll(body, call, freeFuncName(e.M)+targ+"(self, ")
	return strings.ReplaceAll(body, "(self, )", "(self)")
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
// to a universal owner's free func, whose Self is any.
func (c *Compiler) dynShareable(w dynWrapper, name string, ownerArm bool) (iface, body string, ok bool) {
	cls, e := w.cls, w.e
	if !c.shareableClass(w, name) {
		return "", "", false
	}
	body = w.body
	if e.Owner.universal {
		body = unboxLeafSelf(cls, body)
		for _, t := range []string{c.goType(TClass{C: cls}), c.recvType(cls)} {
			body = strings.ReplaceAll(body, "["+t+"](self", "[any](self")
		}
	}
	rest := strings.ReplaceAll(body, "[any](self", "")
	// a plain free func of the owner (its overloads too: Kernel___Sleep0) takes self as any or the owner's interface (decision 210)
	plainLit := e.Owner.Name + "_"
	plainMatch := func(s string) bool { _, n := cutPlainSelf(s, plainLit, false); return n > 0 }
	plainCut := func(s string) string { out, _ := cutPlainSelf(s, plainLit, true); return out }
	if regexp.QuoteMeta(e.Owner.Name) != e.Owner.Name { // never for a Ruby constant; keeps the regexp's meaning if a name ever carries metacharacters
		plain := c.re(`\b` + e.Owner.Name + `_\w+\(self\b`)
		plainMatch = plain.MatchString
		plainCut = func(s string) string { return plain.ReplaceAllString(s, "") }
	}
	if e.Owner.universal {
		rest = plainCut(rest)
	}
	if oi := c.ownerIface(cls, e); oi != "" && (strings.Contains(rest, "["+oi+"](self") || plainMatch(rest)) {
		iface, rest = oi, plainCut(strings.ReplaceAll(rest, "["+oi+"](self", "")) // self is recv asserted to the owner's interface
	} else if oi == "" && !e.Owner.universal && !e.Owner.IsModule && e.Owner.isStruct() && len(e.Owner.TypeParams) == 0 && c.plainSelf(e.M) && plainMatch(rest) {
		// a class object's body already calls the owner's plain func (Module_ConstGet(self, ...)): the same text serves every metaclass
		iface, rest = e.Owner.objType(), plainCut(rest)
	}
	if mod := e.Owner; iface == "" && c.moduleArm(cls, e) {
		// a module method's body over the constraint itself (decision 208), the same for every includer (decision
		// 234): self asserted to the constraint. Dispatched or not: a private one was a wrapper on each includer, and an
		// instantiation of the module's body per includer's interface (decision 485)
		inst := c.re(`\b` + regexp.QuoteMeta(freeFuncName(e.M)) + `\[[^\]]*\]\(self\b`)
		if inst.MatchString(body) {
			cons := ast.Expr(&ast.IndexExpr{X: goExpr(mod.selfName()), Index: leaf("any")})
			body = inst.ReplaceAllString(body, freeFuncName(e.M)+"["+goRender(cons)+"](self")
			iface, rest = goRender(cons), inst.ReplaceAllString(rest, "")
		}
	}
	call := "self." + e.M.GoName + "("
	if !w.private && iface == "" && strings.Contains(rest, call) {
		env := composeEnv(e.Env, nil)
		env["Self"] = c.selfTypeFor(*e, cls)
		ps, ret := c.sig(e.M, env)
		iface = fmt.Sprintf("interface{ %s(%s) %s }", e.M.GoName, ps, ret)
		rest = strings.ReplaceAll(rest, call, "")
	}
	names := c.re(`\b` + regexp.QuoteMeta(cls.Name) + `(I|_Meta|_class)?\b`) // the class's own Go names, not a substring (rbArity holds an A)
	// an owner's own wrapper is a Go method promoted to every struct below it, compiled per class and never called: its body names it only as its subclasses' bodies do, so it shares their arm (decision 505); Module's `<=>` too, though Go asserts DynOp_cmp, as rbCmpFailed answers a class object without it (decision 506)
	ownName := !ownerArm && !c.moduleCmp(e.M) && strings.Contains(body+iface, cls.Name) && names.MatchString(body+iface)
	if strings.Contains(rest, "self") && selfIdent.MatchString(rest) || ownName {
		return "", "", false
	}
	return iface, body, true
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

// cutPlainSelf is `\b<lit>\w+\(self\b` removed from s (build) and counted, without the regexp engine: the bodies are scanned once per wrapper.
func cutPlainSelf(s, lit string, build bool) (string, int) {
	var out strings.Builder
	n, last := 0, 0
	for from := 0; ; {
		k := strings.Index(s[from:], lit)
		if k < 0 {
			break
		}
		k += from
		from = k + 1
		if k > 0 && isASCIIWord(s[k-1]) {
			continue // \b before the owner's name
		}
		j := k + len(lit)
		for j < len(s) && isASCIIWord(s[j]) {
			j++
		}
		if j == k+len(lit) || !strings.HasPrefix(s[j:], "(self") {
			continue
		}
		e := j + len("(self")
		if e < len(s) && isASCIIWord(s[e]) {
			continue // \b after self
		}
		if build {
			out.WriteString(s[last:k])
		}
		n++
		last, from = e, e
	}
	if !build || n == 0 {
		return s, n
	}
	out.WriteString(s[last:])
	return out.String(), n
}

// unboxLeafSelf: self is never nil, so a leaf's `-> self` needs no rbPtrAny and shares one [any] arm (decision 398).
func unboxLeafSelf(cls *Class, body string) string {
	box := "return rbPtrAny[" + cls.Name + "]("
	if i := strings.Index(body, box); cls.leaf() && i >= 0 && strings.HasSuffix(body, "[*"+cls.Name+"](self))\n") && strings.Count(body[i:], "\n") == 1 {
		return body[:i] + "return " + body[i+len(box):len(body)-2] + "\n"
	}
	return body
}

// shareableClass: a struct class, or a generic class whose wrapper body is a universal owner's naming none of its type
// parameters (the same text for every instantiation, so one arm instead of a case per element type in _DynGenN, #96).
func (c *Compiler) shareableClass(w dynWrapper, name string) bool {
	cls := w.cls
	if dynPinned[name] && !c.moduleCmp(w.e.M) {
		return false
	}
	if cls.throughOwnEach(w.e.M) { // it calls the class's own Each on self, which no arm's interface names (decision 665)
		return false
	}
	if cls == c.classes["TrueClass"] || cls == c.classes["FalseClass"] { // true and false answer these IDs, and Boolean's own method (frozen?) is theirs, not the Object's this class resolves
		if e := c.classes["Boolean"].lookup(name); e != nil && e.Owner == c.classes["Boolean"] {
			return false
		}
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
		body := textStmts(a.body)
		switch {
		case a.iface != "":
			return []ast.Stmt{ifThen(define(xs(self, ok), &ast.TypeAssertExpr{X: recv, Type: typeX(a.iface)}), ok, body...)}
		case selfIdent.MatchString(a.body):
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
			body = []ast.Stmt{ifThen(nil, &ast.BinaryExpr{X: id("how"), Op: token.GTR, Y: id("rbProtCall")}, body...)}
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
func (c *Compiler) dynWrapperBodyOrWarn(cls *Class, e *entry, name string) (body string) {
	defer func() {
		if r := recover(); r != nil {
			ce, ok := r.(compileError)
			if !ok {
				panic(r)
			}
			if ce.proof && c.strMut != nil { // a mutable String parameter a dynamic call would bind a plain String to: code D, never a wrapper that raises
				if c.dynEvery { // eager: refused only if pruning keeps the wrapper
					body = c.strDynLateBody(c.strDynErr(e.M, "it is called on an untyped receiver"))
					return
				}
				c.strDynRefuse(e.M, "it is called on an untyped receiver")
			}
			if heldMaker(TClass{C: cls}, name) != nil { // `MyHash[...]` where its ivars need initialize (heldMade): refused where the program calls it, nothing to say where it only calls some other `[]`
				return
			}
			c.warn(nil, nil, "%s#%s cannot be called dynamically: %s", cls.RubyName, name, ce.Error())
			body = ""
		}
	}()
	return c.dynWrapperBody(cls, e)
}

// emitDynWrapper emits cls's DynName (_DynName for a private method).
func (c *Compiler) emitDynWrapper(cls *Class, e *entry, name string, private bool, body string) {
	prefix := "Dyn"
	if private {
		prefix = "_Dyn"
	}
	if cls.RubyName == "Boolean" {
		body = c.boolMarkerBody(name, prefix, body)
	}
	c.funcDecl(c.funcHead("(self "+c.recvType(cls)+")", prefix+goMethodName(name), "", "args ...any", "any"), textBody(body))
	c.dynWrapped[cls] = append(c.dynWrapped[cls], dynWrapped{name: name, goName: prefix + goMethodName(name), own: !e.M.File.isPrelude()})
}

// boolMarkerBody is Boolean's wrapper body for name when the program reopens TrueClass or FalseClass with it: true and
// false answer their own class's method, as a static call does (markerCall, decision 241), not Object's (Homebrew's
// `false.present?` through an untyped value was true; decision 291).
func (c *Compiler) boolMarkerBody(name, prefix, body string) string {
	var b strings.Builder
	for _, side := range []struct {
		cls, cond string
	}{{"TrueClass", "self"}, {"FalseClass", "!self"}} {
		k := c.classes[side.cls]
		if k == nil {
			continue
		}
		if m := k.Methods[name]; m != nil && m.File != nil && !m.File.isPrelude() {
			fmt.Fprintf(&b, "\tif %s {\n\t\treturn (*%s)(nil).%s%s(args...)\n\t}\n", side.cond, k.Name, prefix, goMethodName(name))
		}
	}
	return b.String() + body
}

func (c *Compiler) dynWrapperBody(cls *Class, e *entry) string {
	m := e.M
	file := cls.File
	if m.File != nil {
		file = m.File // default arguments are read from the method's source
	}
	// one fctx serves every body, since nothing keeps it once the text is taken; a body generated meanwhile, or after a panic, gets its own
	f := c.wrapFctx
	c.wrapFctx = nil
	if f == nil {
		f = c.newFctx(file, cls, nil)
		f.locals = map[localKey]*localInfo{}
		f.scope = &scope{vars: map[string]*local{}}
	} else {
		root, locals, sc := f.buf.root(), f.locals, f.scope
		clear(root.items)
		*root = stmtList{items: root.items[:0]}
		clear(f.nilGuarded)
		clear(locals)
		clear(sc.vars)
		*sc = scope{vars: sc.vars}
		c.initFctx(f, file, cls, nil, root, f.nilGuarded)
		f.locals, f.scope = locals, sc
	}
	f.lex = m.Scope
	f.pass = 2
	f.indent = 1
	f.implicitCall = true // the method may be private: method_missing, or one send reaches
	f.plainCalls = cls.isStruct()
	f.exactMeta = cls.metaOf != nil
	recv := expr{x: leaf("self"), typ: cls.instance()}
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
	if c.strLooseOn && cls.RubyName == "Range" && cls.metaOf == nil {
		open := &ast.AssignStmt{Lhs: []ast.Expr{leaf("self")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("rbRangeOpen", "", leaf("self"))}}
		switch {
		case !rangeKeeps[m.Name]:
			f.emitStmt(open)
		case rangeCounts[m.Name]:
			f.emitTree(ifThen(nil, &ast.BinaryExpr{X: argsLen, Op: token.GTR, Y: intLit("0")}, open))
		}
	}
	c.emitDynCall(f, e, recv, env, true)
	text := f.buf.textIn(&c.bodyScratch)
	c.wrapFctx = f
	return text
}

// emitDynCall emits a call to e from an `args ...any` list: MRI's arity check, each argument converted (TypeError), then the typed call, one arm per count of optional arguments; mix adds the numeric coercion arms, which name the receiver `self`.
func (c *Compiler) emitDynCall(f *fctx, e *entry, recv expr, env map[string]Type, mix bool) {
	e = printedOf(e)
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
		f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{leaf("kwh"), leaf("args")}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("rbDyn_kw", "", leaf("args"), intLit(strconv.Itoa(req)))}})
		kwh = &exprNode{e: expr{x: leaf("kwh"), typ: TClass{C: c.classes["Hash"], Args: []Type{TClass{C: c.classes["Symbol"]}, TAny{}}}}}
	}
	maxArgs := req + opt
	if rest != nil {
		maxArgs = -1
	}
	c.dynWideClassOverloads(f, e, recv, req, maxArgs)
	c.dynArityOverloads(f, e, recv, env, req, maxArgs)
	f.exprStmt(goCall("rbArity", "", argsLen, intLit(strconv.Itoa(req)), intLit(strconv.Itoa(maxArgs))))
	if mix && rest == nil && opt == 0 {
		c.dynTwinsAndNumbers(f, e, recv, env)
	}
	if rest == nil {
		c.dynClassOverloads(f, e, recv, req, opt, kwh)
	}
	if m.Name == "<=>" && len(m.Params) == 1 && req == 1 {
		if t, ok := subst(m.Params[0].Type, env).(TClass); ok { // MRI's <=> answers nil for an incomparable argument
			conv := "rbConv"
			if len(t.Args) == 0 && len(c.heldTypes(t.C)) > 0 { // a subclass's object compares by the String it embeds (decision 632)
				conv = "rbHeldAs"
			}
			f.openIf(&ast.ExprStmt{X: leaf("_, ok := " + conv + "[" + c.goType(t) + "](" + c.dynArg0() + ")")}, &ast.UnaryExpr{Op: token.NOT, X: leaf("ok")})
			f.emitStmtIn("\t", &ast.ReturnStmt{Results: []ast.Expr{leaf("nil")}})
			f.closeBlock()
		}
	}
	c.emitHashKeyMiss(f, m, env, req)
	c.emitFetchDefault(f, m, env)
	e = dynTwin(e, req, opt, rest != nil || blk != nil)
	m = e.M
	call := func(k int, withRest bool) {
		nodes := make([]parser.Node, 0, k+1)
		for i := range k {
			t := subst(m.Params[i].Type, env)
			nodes = append(nodes, &exprNode{e: expr{x: c.dynArgOf(m, m.Params[i].Type, t, i), typ: t}})
		}
		if withRest {
			t := subst(rest.Type, env)
			code := fmt.Sprintf("args[%d:]...", k) // untyped takes anything, nil included
			if !isAny(t) {
				code = fmt.Sprintf("rbRest[%s](args, %d, %q)...", c.goType(t), k, keptName(m, rest.Type, t))
			}
			nodes = append(nodes, &exprNode{e: expr{x: leaf(code), typ: t}}) // a spread is no expression goExpr could parse
		}
		if kwh != nil {
			nodes = append(nodes, &parser.KeywordHashNode{Elements: []parser.Node{&parser.AssocSplatNode{Value: kwh}}})
		}
		if m.Iterator && blk != nil {
			c.dynIterCall(f, e, recv, env, nodes)
			return
		}
		f.emitDynReturn(enumGiven(m, f.callEntry(&parser.NilNode{}, e, recv, nodes, blk), len(nodes)))
	}
	if opt == 0 {
		call(req, rest != nil)
		return
	}
	f.openSwitch(nil, argsLen)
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
func (c *Compiler) dynArityOverloads(f *fctx, e *entry, recv expr, env map[string]Type, req, maxArgs int) { //nolint:cyclop // one case per form of call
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
		if tw.Name == "__gsub_1" || slices.ContainsFunc(tw.Params, func(p Param) bool { return p.Rest || p.Default != nil }) { // gsub's would keep Enumerator and the run-time Regexp compiler in every program with an untyped gsub
			continue
		}
		envT := maps.Clone(env) // the overload's owner params (Enumerable's E) in the class's terms
		for k, v := range x.Env {
			envT[k] = subst(v, env)
		}
		nodes := make([]parser.Node, n)
		for i := range n {
			t := subst(tw.Params[i].Type, envT)
			nodes[i] = &exprNode{e: expr{x: c.dynArgOf(tw, tw.Params[i].Type, t, i), typ: t}}
		}
		if blockless {
			f.openIf(nil, &ast.BinaryExpr{X: &ast.BinaryExpr{X: argsLen, Op: token.EQL, Y: intLit(strconv.Itoa(n))}, Op: token.LAND, Y: &ast.BinaryExpr{X: leaf("blk_"), Op: token.EQL, Y: leaf("nil")}})
		} else {
			f.openIf(nil, &ast.BinaryExpr{X: argsLen, Op: token.EQL, Y: intLit(strconv.Itoa(n))})
		}
		f.indent++
		if whole := cls.lookup(prefix + "int"); whole != nil && n == 1 && len(whole.M.Params) == 1 { // `x.round(d)` is an Integer for d <= 0 (literalTwin)
			t := TClass{C: c.classes["Integer"]}
			f.openIf(nil, &ast.BinaryExpr{X: c.dynArgOf(tw, t, t, 0), Op: token.LEQ, Y: intLit("0")})
			f.indent++
			f.emitDynReturn(f.callEntry(&parser.NilNode{}, whole, recv, nodes, nil))
			f.indent--
			f.closeBlock()
		}
		f.emitDynReturn(f.callEntry(&parser.NilNode{}, cls.lookup(tw.Name), recv, nodes, nil))
		f.indent--
		f.closeBlock()
	}
	many := cls.lookup(prefix + "many")
	if many == nil || many.M.generic() || m.File == nil || !m.File.isPrelude() {
		return
	}
	c.resolveMethod(many.M) // `l.concat(a, b)`: any other count (manyTwin)
	p := many.M.Params[0]
	envT := maps.Clone(env)
	maps.Copy(envT, composeEnv(many.Env, env))
	t := subst(p.Type, envT)
	f.openIf(nil, &ast.BinaryExpr{X: argsLen, Op: token.NEQ, Y: intLit(strconv.Itoa(req))})
	f.indent++
	rest := expr{x: leaf(fmt.Sprintf("rbRest[%s](args, 0, %q)...", c.goType(t), keptName(many.M, p.Type, t))), typ: t}
	f.emitDynReturn(f.callEntry(&parser.NilNode{}, many, recv, []parser.Node{&exprNode{e: rest}}, nil))
	f.indent--
	f.closeBlock()
}

// enumGiven is made, the Enumerator of a blockless iterator called with one untyped count, showing the Float it was
// given, as enumAsGiven does where the receiver is typed (decision 646).
func enumGiven(m *Method, made expr, nargs int) expr {
	if c := classOf(made.typ); nargs != 1 || len(m.Params) == 0 || isOpt(made.typ) || c == nil || c.RubyName != "Enumerator" ||
		!strings.HasSuffix(m.Name, "_enum") && !chooserTwins[m.Name] || !isClass(stripOpt(m.Params[0].Type), "Integer") {
		return made
	}
	made.x = goCall("rbEnumGiven", "", xOf(made), leaf("args[0]"))
	return made
}

// emitDynReturn ends a Dyn wrapper arm with res boxed as untyped; a void call runs, then returns nil unless it never returns.
func (f *fctx) emitDynReturn(res expr) {
	if !isVoid(res.typ) {
		f.returnStmt(f.coerce(&parser.NilNode{}, res, TAny{}))
		return
	}
	if res.src() != "" {
		f.exprStmt(nodeOf(res))
	}
	if !res.noreturn {
		f.returnStmt(leaf("nil"))
	}
}

// rbDynFn is the Go name of the dispatcher for Ruby method name.
func rbDynFn(name string) string { return "rbDyn" + goMethodName(name) }

// dynClassOverloads picks a decision-12 overload by its first argument's run-time class, as a typed call picks it by
// the static one: `x.gsub(/re/, s)` on an untyped String is `__gsub_regexp`, not gsub's (String, String).
// With optional params (Time.utc's), each argument count calls the twin with that many, so its defaults run (decision 416).
func (c *Compiler) dynClassOverloads(f *fctx, e *entry, recv expr, req, opt int, kwh *exprNode) {
	m, cls := e.M, classOf(recv.typ)
	if cls == nil || len(m.Params) == 0 || strings.HasPrefix(m.Name, "__") {
		return
	}
	prefix := "__" + overloadBase(m.Name) + "_"
	c.dynHashTwins(f, e, recv)
	for _, x := range cls.methodSet() {
		tw := x.M
		if hashTwin(m, tw) {
			continue
		}
		// a twin shorter than the method stands for the counts it takes, where the method's own extra parameters are
		// optional: `s.byteslice(a...b)` is `__byteslice_range`, byteslice's (Integer, ?Integer) aside (decision 496)
		count, own := tw.positionals(), m.positionals() // a keyword (Time.at's in:) is no argument by position
		short := count < own && count >= max(req, 1)
		if !strings.HasPrefix(tw.Name, prefix) || strings.HasPrefix(tw.Name, prefix+"q_") || tw.generic() || tw.Block != nil || count != own && !short { // `__match_q_2` is match?'s, not match's
			continue
		}
		if patternTwins[tw.Name] && !c.dynByUser[m.Name] {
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
			f.openIf(nil, &ast.BinaryExpr{X: argsLen, Op: token.GTR, Y: intLit("0")})
			f.indent++
		}
		f.openIf(&ast.ExprStmt{X: leaf("x, ok := " + goRender(c.dynClassTest(tw, t)))}, leaf("ok"))
		f.indent++
		nodes := []parser.Node{&exprNode{e: expr{x: ast.NewIdent("x"), typ: t}}}
		for i := 1; i < count; i++ {
			pt := tw.Params[i].Type
			nodes = append(nodes, &exprNode{e: expr{x: c.dynArgOf(tw, tw.Params[i].Type, pt, i), typ: pt}})
		}
		twin := func(k int) {
			given := slices.Clip(nodes[:k])
			if kwh != nil && tw.hasKeywords() {
				given = append(given, &parser.KeywordHashNode{Elements: []parser.Node{&parser.AssocSplatNode{Value: kwh}}})
			}
			f.emitDynReturn(f.callEntry(&parser.NilNode{}, te, recv, given, nil))
		}
		switch {
		case short:
			f.openIf(nil, &ast.BinaryExpr{X: argsLen, Op: token.EQL, Y: intLit(strconv.Itoa(count))})
			f.indent++
			twin(count)
			f.indent--
			f.closeBlock()
		case opt == 0:
			twin(count)
		default:
			for k := max(req, 1); k <= min(req+opt, count); k++ {
				f.openIf(nil, &ast.BinaryExpr{X: argsLen, Op: token.EQL, Y: intLit(strconv.Itoa(k))})
				f.indent++
				twin(k)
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

// positionals is how many parameters m takes by position.
func (m *Method) positionals() int {
	n := 0
	for _, p := range m.Params {
		if !p.Keyword {
			n++
		}
	}
	return n
}

// hashTwin reports m's twin by its second argument's class too, a Hash's: `gsub(/re/, hash)` is __gsub_regexp_hash.
func hashTwin(m, tw *Method) bool {
	if len(m.Params) != 2 || len(tw.Params) != 2 || !strings.HasSuffix(tw.Name, "_hash") || !isAny(tw.Params[1].Type) {
		return false
	}
	t, ok := tw.Params[0].Type.(TClass)
	return ok && tw.Name == "__"+overloadBase(m.Name)+"_"+snake(t.C.RubyName)+"_hash"
}

// dynHashTwins routes `x.gsub(re, hash)` on an untyped String to the twin a typed call takes (secondArgOverload).
func (c *Compiler) dynHashTwins(f *fctx, e *entry, recv expr) {
	cls := classOf(recv.typ)
	for _, x := range cls.methodSet() {
		if strings.HasSuffix(x.M.Name, "_hash") {
			c.resolveMethod(x.M)
		}
		if !hashTwin(e.M, x.M) {
			continue
		}
		t := x.M.Params[0].Type.(TClass) //nolint:forcetypeassert // hashTwin
		f.openIf(&ast.ExprStmt{X: leaf("x, ok := " + goRender(c.dynClassTest(x.M, t)))}, leaf("ok && rbHashArg(rbArg(args, 1))"))
		f.indent++
		f.emitDynReturn(f.callEntry(&parser.NilNode{}, cls.lookup(x.M.Name), recv, []parser.Node{&exprNode{e: expr{x: ast.NewIdent("x"), typ: t}}, &exprNode{e: expr{x: leaf("rbArg(args, 1)"), typ: TAny{}}}}, nil))
		f.indent--
		f.closeBlock()
	}
}

// dynArg0 is a wrapper's first argument as a test of its class reads it: a mutable String held untyped is a String
// (decision 618), and `<=>` answered nil for one.
func (c *Compiler) dynArg0() string {
	if c.strLooseOn {
		return "rbUnbox(args[0])"
	}
	return "args[0]"
}

// dynClassTest is the Go test that args[0] is a t, for an overload picked by class: a generic instantiation converts
// (a gem's Range of untyped bounds is String#slice's Range[Integer]: ruby-macho's LCStr, decision 325).
func (c *Compiler) dynClassTest(m *Method, t TClass) ast.Expr {
	if takesIndexRange(m, t) {
		return callOf(leaf("rbIndexRangeOf"), goExpr(c.dynArg0()))
	}
	if len(t.Args) > 0 {
		return callOf(&ast.IndexExpr{X: ast.NewIdent("rbConv"), Index: c.goTypeX(t)}, goExpr(c.dynArg0()))
	}
	if len(c.heldTypes(t.C)) > 0 { // the program's own String is one too, by the String it embeds (decision 632)
		return callOf(&ast.IndexExpr{X: ast.NewIdent("rbHeldAs"), Index: c.goTypeX(t)}, goExpr(c.dynArg0()))
	}
	return &ast.TypeAssertExpr{X: goExpr(c.dynArg0()), Type: c.goTypeX(t)}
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
	c.dynNumericTwins(f, cls, e, expr{x: leaf("self"), typ: TClass{C: cls}})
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
	cond := ast.Expr(callOf(ast.NewIdent("rbNumMixed"), leaf("self"), leaf("args")))
	var ret ast.Expr
	switch {
	case m.Owner == c.classes["Comparable"]:
		args := make([]ast.Expr, len(m.Params))
		for i := range args {
			args[i] = c.dynArg(TAny{}, i)
		}
		cond, ret = callOf(ast.NewIdent("rbNumOther"), leaf("self"), leaf("args")), f.rbNumCall(nil, m, leaf("self"), args).x
	case isClass(env["Self"], "Integer") && !slices.ContainsFunc(m.Params, func(p Param) bool { return !isNumeric(subst(p.Type, env)) }):
		if fe, private := c.dynEntry(c.classes["Float"], m.Name); fe == nil || private {
			return
		}
		ret = spreadCall(&ast.SelectorExpr{X: callOf(leaf("Float"), leaf("self")), Sel: ast.NewIdent("Dyn" + goMethodName(m.Name))}, leaf("args"))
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
		if tw == nil || tw.M.generic() || tw.M.Block != nil || len(tw.M.Params) != 1 || patternTwins[tw.M.Name] && !c.dynByUser[m.Name] {
			continue
		}
		if !open {
			f.openTypeSwitch("x", &ast.IndexExpr{X: leaf("args"), Index: intLit("0")}) // one type per case: the pruner keeps a case only when its class is kept (no Rational code without a Rational)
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
	f.openIf(&ast.ExprStmt{X: leaf("_, ok := rbConv[" + c.goType(TClass{C: cls}) + "](args[0])")}, &ast.UnaryExpr{Op: token.NOT, X: leaf("ok")})
	gn := "Dyn" + c.dynGoName(m.Name)
	if towerOps[m.Name] {
		f.emitStmtIn("\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("x"), ast.NewIdent("y"), leaf("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("rbNumCoerce", "", leaf("self"), &ast.IndexExpr{X: leaf("args"), Index: intLit("0")})}}, Cond: leaf("ok"), Body: &ast.BlockStmt{}})
		// x's own wrapper, not the rbDyn dispatcher, which a pinned wrapper (DynOp_cmp) would keep in every program
		f.emitTreeIn("\t\t", ifThen(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("r"), leaf("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: ast.NewIdent("x"), Type: dynIface(gn)}}}, leaf("ok"), &ast.ReturnStmt{Results: []ast.Expr{methodCall(ast.NewIdent("r"), gn, ast.NewIdent("y"))}}))
		f.emitStmtIn("\t\t", &ast.ExprStmt{X: noMethod(m.Name, ast.NewIdent("x"))})
		f.closeBlock()
	}
	if c.ownCoerce() { // an object's coerce (bindata's primitives answer it through method_missing), as MRI's
		c.noteDyn("coerce")
		c.noteRespond("coerce") // method_missing asks respond_to?(:coerce) of what it delegates to
		f.emitStmtIn("\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{leaf("_"), leaf("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: &ast.IndexExpr{X: leaf("args"), Index: intLit("0")}, Type: dynIface("DynCoerce")}}}, Cond: binX(leaf("ok"), token.LOR, goCall("rbHasMissing", "", &ast.IndexExpr{X: leaf("args"), Index: intLit("0")})), Body: &ast.BlockStmt{}})
		f.emitStmtIn("\t\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("p")}, Tok: token.DEFINE, Rhs: []ast.Expr{selX(goCall("rbToAry", "", goCall("rbDynCoerce", "", ast.NewIdent("rbCall"), &ast.IndexExpr{X: leaf("args"), Index: intLit("0")}, leaf("self"))), "s")}}, Cond: &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("p")), Op: token.EQL, Y: intLit("2")}, Body: &ast.BlockStmt{}})
		f.emitTreeIn("\t\t\t", ifThen(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("r"), leaf("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: &ast.IndexExpr{X: ast.NewIdent("p"), Index: intLit("0")}, Type: dynIface(gn)}}}, leaf("ok"), &ast.ReturnStmt{Results: []ast.Expr{methodCall(ast.NewIdent("r"), gn, &ast.IndexExpr{X: ast.NewIdent("p"), Index: intLit("1")})}}))
		f.closeBlock()
		f.closeBlock()
	}
	f.closeBlock()
}

// emitHashKeyMiss: a dynamic Hash lookup whose key cannot be one of its keys misses (bindata's `choices[nil]`), as a
// Set's does.
func (c *Compiler) emitHashKeyMiss(f *fctx, m *Method, env map[string]Type, req int) {
	miss, ok := hashKeyMiss[m.Name]
	if m.Owner == c.classes["Set"] {
		miss, ok = setMiss[m.Name]
	} else if m.Owner != c.classes["Hash"] {
		return
	}
	if !ok || req < 1 || m.Name == "[]" { // __idx_dyn asks itself: a default proc is no plain miss
		return
	}
	t := subst(m.Params[0].Type, env)
	if isAny(t) {
		return
	}
	f.openIf(&ast.ExprStmt{X: leaf("_, ok := rbKeyConv[" + c.goType(t) + "](" + c.dynArg0() + ")")}, &ast.UnaryExpr{Op: token.NOT, X: leaf("ok")})
	if strings.HasPrefix(m.Name, "delete") { // a frozen one refuses even what would change nothing
		if m.Owner.RubyName == "Hash" {
			f.emitStmtIn("\t", exprS(methodCall(leaf("self"), "rbCheckFrozen")))
		} else if raise := c.frozenCheck(m.Owner, leaf("self")); raise != nil {
			f.emitTreeIn("\t", raise)
		}
	}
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
	f.openIf(nil, &ast.BinaryExpr{X: argsLen, Op: token.EQL, Y: intLit("2")})
	f.emitStmtIn("\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{leaf("_"), leaf("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{callOf(&ast.IndexExpr{X: ast.NewIdent("rbConv"), Index: c.goTypeX(env["V"])}, goCall("rbArg", "", leaf("args"), intLit("1")))}}, Cond: &ast.BinaryExpr{X: &ast.UnaryExpr{Op: token.NOT, X: leaf("ok")}, Op: token.LAND, Y: &ast.BinaryExpr{X: goCall("rbArg", "", leaf("args"), intLit("1")), Op: token.NEQ, Y: leaf("nil")}}, Body: &ast.BlockStmt{}})
	f.emitStmtIn("\t\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("k"), leaf("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{callOf(&ast.IndexExpr{X: ast.NewIdent("rbConv"), Index: c.goTypeX(env["K"])}, goExpr(c.dynArg0()))}}, Cond: leaf("ok"), Body: &ast.BlockStmt{}}) // a key of another type misses: the default, as MRI's
	f.emitTreeIn("\t\t\t", ifThen(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("v"), leaf("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{methodCall(leaf("self"), "rbGet", ast.NewIdent("k"))}}, leaf("ok"), &ast.ReturnStmt{Results: []ast.Expr{ast.NewIdent("v")}}))
	f.closeBlock()
	f.emitStmtIn("\t\t", &ast.ReturnStmt{Results: []ast.Expr{goCall("rbArg", "", leaf("args"), intLit("1"))}})
	f.closeBlock()
	f.closeBlock()
}

// ownCoerce reports a non-prelude class defining coerce or method_missing: only its objects can answer an Integer
// operator's coerce call (decision 324), so other programs keep no coerce dispatcher.
func (c *Compiler) ownCoerce() bool {
	return c.coerceOwned.get(func() bool {
		return slices.ContainsFunc(c.classList, func(k *Class) bool {
			return k.File != nil && !k.File.isPrelude() && (k.Methods["coerce"] != nil || k.Methods["method_missing"] != nil)
		})
	})
}

// hashKeyMiss is what a Hash lookup answers on a dynamic call whose key cannot be one of its keys.
var hashKeyMiss = map[string]string{"[]": "nil", "key?": "Boolean(false)", "include?": "Boolean(false)", "has_key?": "Boolean(false)",
	"member?": "Boolean(false)", "delete": "nil", "dig": "nil"}

// patternTwins compile a String into a Regexp at run time, which keeps the whole translator (a thousand lines): a
// dispatcher has them only where the program's own code calls the name on an untyped value (decision 642).
var patternTwins = map[string]bool{"__match_string": true, "__match_q_string": true}

// setMiss is hashKeyMiss for a Set asked about a value that cannot be one of its elements.
var setMiss = map[string]string{"include?": "Boolean(false)", "member?": "Boolean(false)", "===": "Boolean(false)", "delete": "self", "delete?": "nil"}

// dynArg converts argument i to type t. Past the first it is read through
// rbArg: gosec's G602 tracks the argument count of each call site, and a
// dispatcher branch for more arguments than one site passes (Logger's
// one-argument `write` against REXML's two) reads past it, though rbArity
// has already ruled that branch out.
func (c *Compiler) dynArg(t Type, i int) ast.Expr { return c.dynArgOf(nil, nil, t, i) }

// dynArgOf is dynArg for m's parameter declared as decl.
func (c *Compiler) dynArgOf(m *Method, decl, t Type, i int) ast.Expr {
	var arg ast.Expr
	if i > 0 {
		arg = callOf(leaf("rbArg"), leaf("args"), intLit(strconv.Itoa(i)))
	} else {
		arg = argsAt0
	}
	if readsInt(m, decl) {
		return readInt(decl, arg)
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
	if ordersBy(m, t) {
		return cmpArg(c.goType(t), arg, t)
	}
	return rbAsCall(c.goType(t), arg, t.String())
}

// dynTwin is the `__<name>_dyn` twin that asks its first argument's class itself (`Range#include?`), taken once no twin by
// class has matched (decision 610); e when it has none.
func dynTwin(e *entry, req, opt int, other bool) *entry {
	if req != 1 || opt != 0 || other || strings.HasPrefix(e.M.Name, "__") || e.M.Owner == nil {
		return e
	}
	if e.M.Owner.RubyName == "Hash" && hashKeyMiss[e.M.Name] != "" && e.M.Name != "[]" || e.M.Owner.RubyName == "Set" && setMiss[e.M.Name] != "" {
		return e // emitHashKeyMiss answered
	}
	if tw := e.M.Owner.lookup("__" + overloadBase(e.M.Name) + "_dyn"); tw != nil && tw.M.Owner == e.M.Owner && len(tw.M.Params) == 1 {
		return &entry{M: tw.M, Owner: e.Owner, Env: e.Env, Entry: e.Entry}
	}
	return e
}

// keptName is t's name for rbAs, marked when a *rest parameter declared as decl keeps its Integers (rbAsInt's rule).
func keptName(m *Method, decl, t Type) string {
	if isClass(t, "Integer") && !readsInt(m, decl) {
		return "kept Integer"
	}
	return t.String()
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
	f.exprStmt(goCall("rbArity", "", argsLen, intLit(strconv.Itoa(len(lead)+len(post))), intLit(strconv.Itoa(maxArgs))))
	arg := func(t Type, idx string) parser.Node {
		code := ast.Expr(&ast.IndexExpr{X: leaf("args"), Index: goExpr(idx)})
		if !isAny(t) {
			code = rbAsCall(c.goType(t), code, t.String())
		}
		return &exprNode{e: expr{x: code, typ: t}}
	}
	nodes := make([]parser.Node, 0, len(m.Params))
	for i, p := range lead {
		nodes = append(nodes, arg(subst(p.Type, env), strconv.Itoa(i)))
	}
	if rest != nil {
		t := subst(rest.Type, env)
		code := goExpr(fmt.Sprintf("rbRest[%s](args[:len(args)-%d], %d, %q)", c.goType(t), len(post), len(lead), keptName(m, rest.Type, t)))
		if isAny(t) {
			code = goExpr(fmt.Sprintf("args[%d:len(args)-%d]", len(lead), len(post)))
		}
		code = &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: c.goTypeX(t)}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: code}}}}}
		nodes = append(nodes, &parser.SplatNode{Expression: &exprNode{e: expr{x: code, typ: TClass{C: c.classes["Array"], Args: []Type{t}}}}})
	}
	for j, p := range post {
		nodes = append(nodes, arg(subst(p.Type, env), fmt.Sprintf("len(args)-%d", len(post)-j)))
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
		if !strings.HasPrefix(tw.Name, prefix) || strings.HasPrefix(tw.Name, prefix+"q_") || tw.generic() || tw.Block != nil || len(tw.Params) == len(m.Params) || tw.hasKeywords() {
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
		if tw.Name == "__clamp_1" && tw.Owner == c.classes["Comparable"] && numLevel(cls) >= 0 { // `x.clamp(1..3.5)`, as clampMixed
			f.openIf(nil, &ast.BinaryExpr{X: argsLen, Op: token.EQL, Y: intLit("1")})
			ret := f.rbNumCallOf(nil, tw, []ast.Expr{&ast.CompositeLit{Type: id("rbNum"), Elts: []ast.Expr{leaf("self")}}, goCall("rbNumRange", "", leaf("r"))})
			f.emitTreeIn("\t", ifThen(&ast.AssignStmt{Lhs: []ast.Expr{leaf("r"), leaf("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: goExpr(c.dynArg0()), Type: ast.NewIdent("Range_Any")}}}, leaf("ok"), &ast.ReturnStmt{Results: []ast.Expr{ret.x}}))
			f.closeBlock()
			continue
		}
		f.openIf(nil, &ast.BinaryExpr{X: &ast.BinaryExpr{X: argsLen, Op: token.GEQ, Y: intLit(strconv.Itoa(treq))}, Op: token.LAND, Y: &ast.BinaryExpr{X: argsLen, Op: token.LEQ, Y: intLit(strconv.Itoa(tmax))}})
		f.emitStmtIn("\t", &ast.IfStmt{Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("x"), leaf("ok")}, Tok: token.DEFINE, Rhs: []ast.Expr{c.dynClassTest(tw, t)}}, Cond: leaf("ok"), Body: &ast.BlockStmt{}})
		f.indent += 2
		for k := treq; k <= tmax; k++ { // one `if` per count: gocritic rejects a one-case switch
			nodes := []parser.Node{&exprNode{e: expr{x: ast.NewIdent("x"), typ: t}}}
			for i := 1; i < k; i++ {
				pt := subst(tw.Params[i].Type, env)
				nodes = append(nodes, &exprNode{e: expr{x: c.dynArgOf(tw, tw.Params[i].Type, pt, i), typ: pt}})
			}
			f.openIf(nil, &ast.BinaryExpr{X: argsLen, Op: token.EQL, Y: intLit(strconv.Itoa(k))})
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
	if tw == nil || tw.M.Block != nil || tw.M.generic() {
		return
	}
	req, most := arity(tw.M)
	if len(tw.M.Params) != 0 || len(cls.TypeParams) > 0 && growsTypeParams(cls, tw) {
		// a twin answering a bigger generic (each_with_index's Enumerator[[E, Integer]]) is a Go instantiation cycle: on a
		// Range or Enumerator one copy answers, over the `[any]` view (decision 302)
		if !c.anyViewed(dynWrapper{cls: cls, e: e}, m.Name) || !c.emitAnyTwin(m.Name) {
			return
		}
		n := binX(argsLen, token.LEQ, intLit(strconv.Itoa(most)))
		if req == most {
			n = binX(argsLen, token.EQL, intLit(strconv.Itoa(req)))
		}
		f.openIf(nil, binX(binX(leaf("blk_"), token.EQL, leaf("nil")), token.LAND, n))
		f.emitStmtIn("\t", retX(c.anyTwinCall(m.Name, leaf("self"), leaf("args"), leaf("self"))))
		f.closeBlock()
		return
	}
	f.openIf(nil, &ast.BinaryExpr{X: &ast.BinaryExpr{X: leaf("blk_"), Op: token.EQL, Y: leaf("nil")}, Op: token.LAND, Y: &ast.BinaryExpr{X: argsLen, Op: token.EQL, Y: intLit("0")}})
	f.indent++
	f.emitDynReturn(f.callEntry(&parser.NilNode{}, tw, recv, nil, nil))
	f.indent--
	f.closeBlock()
}
