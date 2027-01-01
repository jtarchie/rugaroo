package compiler

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/printer"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Dynamic dispatch on untyped values, generated from the closed world:
// no reflection. For every method name called on an untyped value there is
// a `rbDynName` dispatcher, and a `DynName(args ...any) any` wrapper on
// every concrete class whose public, non-generic, block-less method has
// that name (`_DynName` when the method is private: only send and
// receiver-less calls reach it). Wrappers check arity, convert arguments to
// the declared types and box the result, reusing the typed call path.

// noteRuntimeFallbacks notes the names prelude helpers call on untyped values whatever the program does.
func (c *Compiler) noteRuntimeFallbacks() {
	c.noteDyn("<=>") // rbCmp falls back to DynOp_cmp, and which instantiations see untyped values is unknown here
	c.noteDyn("+")   // rbViewSum's fallback for elements that are not numbers
	c.noteDyn("===") // the views' grep/count/include-pattern fallbacks
	// rbCheckStr and rbCheckAry ask an object for its text or its Array (join, puts, flatten), Integer() and its like for a number
	for _, name := range append([]string{"to_str", "to_ary", "method_missing", "respond_to_missing?"}, numConvs...) {
		if c.programDefines(name) {
			c.noteDyn(name)
		}
	}
	if c.programDefines("to_path") {
		c.noteDyn("to_path") // rbImplicitConv's path object where a String is wanted, as expr_coerce's static rule
	}
}

// emitDynamic emits the dispatchers that became needed (dynNeeded) and reports whether there were any: with the
// computed-send switches in play (dynAll) nearly every method is noted, and a program reaches few of them. A wrapper
// body notes what it calls (a default argument calling something dynamically), and a name noted that late is needed
// by what noted it, so this runs to a fixed point.
func (c *Compiler) emitDynamic(reached, selected func(string) bool) bool {
	if c.dynLazy == nil {
		c.noteRuntimeFallbacks()
		c.noteForwardNames()
		c.noteDynViewed()
		if c.dynAll {
			for _, name := range c.allMethodNames(!c.dynAllStrict) {
				c.noteDyn(name)
				c.noteRespond(name)
			}
			for _, name := range slices.Clone(c.dynNames) { // a name called on an untyped value may reach a method_missing asking respond_to? of it (bindata's BasePrimitive: `kind.to_i`)
				c.noteRespond(name)
			}
			for _, name := range append(c.objectNames(), "to_int", "to_str") { // rbImplicitConv asks an object's method_missing
				c.noteRespond(name)
			}
		}
		c.dynLazy = map[string]bool{}
		for _, n := range slices.Concat(c.dynNames, c.respondNames) {
			c.dynLazy[n] = true
		}
	}
	c.dynEvery = c.dynEvery || c.dynAll && reached("rbSendByName")
	c.respondEvery = c.respondEvery || c.dynEvery || (c.dynAll || c.respondFwd) && reached("rbResponds_byName") // decision 319: markers only, no wrappers; the eager retry sets both at once
	if !c.dynEvery && c.callable == nil && selected("_Call") {
		c.callable = c.callableNames()
	}
	var emitted []string
	for progress := true; progress; { // each pass in name order, not noting order, which discarded emissions shift (decision 432)
		progress = false
		var dyn, resp []string
		for _, n := range c.dynNames {
			if !c.dynOut[n] && c.dynNeeded(n, reached, selected) {
				dyn = append(dyn, n)
			}
		}
		for _, n := range c.respondNames {
			if !c.respondOut[n] && (c.respondEvery || c.dynNeeded(n, reached, selected)) {
				resp = append(resp, n)
			}
		}
		slices.Sort(dyn)
		slices.Sort(resp)
		for _, n := range dyn { // a wrapper body may note more names: the next pass takes them
			c.dynOut[n] = true
			c.emitDynName(n)
			emitted, progress = append(emitted, n), true
		}
		for _, n := range resp {
			c.respondOut[n] = true
			c.emitRespond(n)
			emitted, progress = append(emitted, n), true
		}
	}
	for _, name := range emitted {
		c.emitMarkers("_Private"+goMethodName(name), c.privateIn(name))
	}
	c.emitDynGen()
	return len(emitted) > 0
}

// dynPrivKey prefixes a private method's _DynGen key: NUL cannot start a Ruby name, where "_" also starts a public `_foo`.
const dynPrivKey = "\x00"

// dynGenCase is one wrapper body of a generic class, keyed by its Ruby name (dynPrivKey + name when private).
type dynGenCase struct{ key, body string }

// emitDynGen emits this batch's wrappers of each generic class as one method switching on the name. Go compiles
// every method of a generic type for each instantiation, so 120 DynX methods on Array[E] were 120 bodies per
// element type (064_observable: 10.1k of 51k compiled functions); the batch number keeps names unique across
// emitNext rounds, and the dispatchers this batch emitted name it. The pruner keeps a case only while its name's
// dispatcher is kept (visitSwitch), as a wrapper method was kept only while selected (decision 209).
func (c *Compiler) emitDynGen() {
	if len(c.dynGen) == 0 {
		return
	}
	gen := fmt.Sprintf("_DynGen%d", c.dynGenRound)
	c.dynGenRound++
	for _, cls := range c.classList {
		cases := c.dynGen[cls]
		if len(cases) == 0 {
			continue
		}
		arms := make([]ast.Stmt, 0, len(cases)+1)
		for _, k := range cases {
			arms = append(arms, caseOf(xs(strLit(k.key)), textStmts(okReturns(k.body))...))
		}
		arms = append(arms, caseOf(nil)) // default: gocritic rejects a one-case switch
		miss := retX(id("nil"), id("false"))
		if cls.copiesContainer() && slices.ContainsFunc(cls.embedder().Super.ancestors(), func(k *Class) bool { return len(c.dynGen[k]) > 0 }) {
			miss = retX(callOf(selX(embeddedSuper(cls, id("self")), gen), id("rbDynName"), id("args"))) // a Hash subclass's keys: this method hides the one Go promotes (decision 606)
		}
		c.decl(funcOf("(self "+c.recvType(cls)+")", gen, "", "rbDynName string, args []any", "(any, bool)",
			&ast.SwitchStmt{Tag: id("rbDynName"), Body: &ast.BlockStmt{List: arms}}, miss), false, "")
	}
	c.dynGen = nil
}

// okReturns rewrites a wrapper body's `return v` (outside closures) to `return v, true`.
func okReturns(body string) string {
	fset := token.NewFileSet()
	f, err := goparser.ParseFile(fset, "", "package p\nfunc _() any {\n"+body+"}\n", 0)
	if err != nil {
		panic(fmt.Sprintf("rugaroo: wrapper body does not parse: %v\n%s", err, body))
	}
	fd, _ := f.Decls[0].(*ast.FuncDecl)
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			n.Results = append(n.Results, leaf("true"))
		}
		return true
	})
	var b strings.Builder
	for _, st := range fd.Body.List {
		b.WriteString("\t\t")
		_ = printer.Fprint(&b, fset, st)
		b.WriteString("\n")
	}
	return b.String()
}

// dynNeeded: name was noted by an emitted body, or kept code calls its dispatcher, asks respond_to? of it, or asserts its wrapper (rbCmp's DynOp_cmp, the json generator's DynToJson).
func (c *Compiler) dynNeeded(name string, reached, selected func(string) bool) bool {
	if c.dynEvery || !c.dynLazy[name] || c.callable[name] {
		return true
	}
	gn := goMethodName(name)
	return reached("rbDyn"+gn) || reached("rbResponds"+gn) || reached("rbHas_Private"+gn) || selected("Dyn"+gn) || selected("_Dyn"+gn)
}

// dynWrapped is one Dyn wrapper emitted on a class; own when a user file defines the method.
// goName is "" for a class a shared arm of the dispatcher serves; arm is that arm when the class is the method's owner (decision 505).
type dynWrapped struct {
	name, goName string
	own          bool
	arm          *dynArm
}

// callByName: what minitest calls by name, tests and the predicates and operators of
// assert_predicate/assert_operator. Only these, because naming a common method
// (to_s, name) here would keep its Dyn wrapper on every class (decision 49).
func callByName(name string) bool {
	_, op := opNames[name]
	return strings.HasPrefix(name, "test_") || strings.HasSuffix(name, "?") || op
}

// callableNames are what the _Call tables switch over: the callByName methods user code defines on user classes, own or inherited. Only their dispatchers go out, where a computed send needs every one.
func (c *Compiler) callableNames() map[string]bool {
	out := map[string]bool{}
	for _, cls := range c.classList {
		if cls.File == nil || cls.File.isPrelude() || !cls.isStruct() || cls.metaOf != nil || len(cls.TypeParams) > 0 {
			continue
		}
		for _, e := range cls.methodSet() {
			if !e.M.File.isPrelude() && callByName(e.M.Name) {
				out[e.M.Name] = true
			}
		}
	}
	return out
}

// emitCallTables gives each user-defined class _Call(name, args...): send
// over the methods user code defined on it, own or inherited. It is the
// narrow alternative to rbSendByName, whose switch over every method name
// keeps the whole prelude in a build; minitest calls tests through it
// (decision 79). Only rbMtCall asks for _Call, so other programs prune it.
func (c *Compiler) emitCallTables() {
	for _, cls := range c.classList {
		if cls.File == nil || cls.File.isPrelude() || !cls.isStruct() || cls.metaOf != nil || len(cls.TypeParams) > 0 {
			continue
		}
		var cases []dynWrapped
		for _, w := range c.dynWrapped[cls] {
			if w.own && callByName(w.name) {
				cases = append(cases, w)
			}
		}
		call := func(w dynWrapped) ast.Expr {
			if w.arm != nil {
				// the owner had its own wrapper to call here before it joined the arm: the arm's body, not rbDynX, which would keep the dispatcher and all its other arms reach in a program of typed assertions (decisions 93, 505)
				param, typ := "_", "any"
				if w.arm.iface != "" {
					typ = w.arm.iface
				}
				if selfIdent.MatchString(w.arm.body) {
					param = "self"
				}
				return callOf(blockLit("("+param+" "+typ+") any", textStmts(w.arm.body)...), id("self"))
			}
			if w.goName == "" {
				return spreadCall(id("rbDyn"+goMethodName(w.name)), id("rbFCall"), id("self"), id("args"))
			}
			return spreadCall(selX(id("self"), w.goName), id("args"))
		}
		var body []ast.Stmt
		switch len(cases) {
		case 0:
		case 1: // gocritic rejects a one-case switch
			body = append(body, ifThen(nil, &ast.BinaryExpr{X: id("name"), Op: token.EQL, Y: strLit(cases[0].name)}, retX(call(cases[0]), id("true"))))
		default: // Go compiles a string switch to a search, not a chain of compares
			arms := make([]ast.Stmt, len(cases))
			for i, w := range cases {
				arms[i] = caseOf(xs(strLit(w.name)), retX(call(w), id("true")))
			}
			body = append(body, &ast.SwitchStmt{Tag: id("name"), Body: &ast.BlockStmt{List: arms}})
		}
		c.decl(funcOf("(self "+c.recvType(cls)+")", "_Call", "", "name string, args ...any", "(any, bool)", append(body, retX(id("nil"), id("false")))...), false, "")
	}
}

// dynEntry is the method a dynamic call of name reaches on cls, if it can
// be called without a block, and whether it is
// private (the dispatchers call method_missing and respond_to_missing?
// whatever their visibility).
func (c *Compiler) dynEntry(cls *Class, name string) (*entry, bool) {
	if cls.IsModule || cls.universal || name == "initialize" {
		return nil, false
	}
	e := cls.lookup(name)
	if e != nil && e.M.Block != nil && !c.dynBlockable(name, e.M) && !c.dynBlockNames[name] && (e.M.Owner == nil || !e.M.Owner.universal) { // not Kernel's open on every class
		if b := blocklessTwin(cls, name); b != nil {
			e = b
		}
	}
	if e == nil || e.M.Block != nil && !c.dynBlockable(name, e.M) {
		return nil, false
	}
	if e.M.generic() && e.M.Block == nil && (e.M.File == nil || e.M.File.isPrelude()) { // a core method's has a form for untyped arguments of its own
		return nil, false
	}
	if len(cls.TypeParams) > 0 && growsTypeParams(cls, e) {
		return nil, false
	}
	if e.Owner != cls && e.Owner.IsModule && cls.containerOwned(e.Owner) && !cls.throughOwnEach(e.M) {
		return nil, false // the embedded base's own module method (Pathname's Comparable): its Self is the base, not cls
	}
	return e, e.M.Private && !rubyPrivate[name] && name != "method_missing"
}

// blocklessTwin is the form a dynamic call without a block takes of a block method no dynamic call passes one: its
// `__name_enum` (net-ftp's `Socket.tcp(host, port)`, decision 416), else decision 12's zero-argument twin
// (`public_send(:all?)` on an Enumerable, ruby/spec's `x.should.all?`, decision 417).
func blocklessTwin(cls *Class, name string) *entry {
	if en := cls.lookup("__" + overloadBase(name) + "_enum"); en != nil && en.M.Block == nil && !en.M.generic() {
		return en
	}
	if z := cls.lookup("__" + overloadBase(name) + "_0"); z != nil && z.M.Block == nil && !z.M.generic() && len(z.M.Params) == 0 {
		return z
	}
	return nil
}

// protectedIn lists the concrete classes on which name is a protected method.
func (c *Compiler) protectedIn(name string) []*Class {
	return c.protectedInMemo.get(c, name, func() []*Class {
		var out []*Class
		for _, cls := range c.classList {
			if cls.IsModule || cls.universal || cls.metaOf != nil {
				continue
			}
			if e := cls.lookup(name); e != nil && e.M.Protected && !e.M.Private {
				out = append(out, cls)
			}
		}
		return out
	})
}

// protectedFrom reports that a call of name written in from's body is refused by a class whose own method of the name is
// protected: none of those methods is from's or an ancestor's (decision 642).
func (c *Compiler) protectedFrom(name string, from *Class) bool {
	in := c.protectedIn(name)
	return len(in) > 0 && !slices.ContainsFunc(in, func(k *Class) bool { return from != nil && from.isSubclassOf(k.lookup(name).M.Owner) })
}

// protectedArm is a dispatcher's first arm where some class's method of the name is protected: a call from outside is
// refused there, as an ordinary one everywhere else.
func (c *Compiler) protectedArm(name string) []ast.Stmt {
	in := c.protectedIn(name)
	if len(in) == 0 {
		return nil
	}
	ids := make([]ast.Expr, len(in))
	for i, k := range in {
		ids[i] = intLit(strconv.Itoa(c.classID(k)))
	}
	refused := []ast.Stmt{panicX(goCall("rbProtectedMethod", "", strLit(name), id("recv")))}
	if slices.ContainsFunc(in, func(k *Class) bool {
		mm := k.lookup("method_missing")
		return mm != nil && mm.M.File != nil && !mm.M.File.isPrelude()
	}) {
		c.noteDyn("method_missing")
		refused = append([]ast.Stmt{ifThen(define(xs(id("r"), id("ok")), &ast.TypeAssertExpr{X: id("recv"), Type: dynIface("DynMethodMissing")}), id("ok"),
			retX(spreadCall(selX(id("r"), "DynMethodMissing"), spreadCall(id("append"), &ast.CompositeLit{Type: typeX("[]any"), Elts: xs(goCall("Symbol", "", strLit(name)))}, id("args")))))}, refused...)
	}
	refuse := &ast.SwitchStmt{Tag: methodCall(id("o"), "_ClassID"), Body: &ast.BlockStmt{List: []ast.Stmt{caseOf(ids, refused...), caseOf(nil)}}}
	return []ast.Stmt{ifThen(nil, &ast.BinaryExpr{X: id("how"), Op: token.EQL, Y: id("rbProtCall")},
		assign(xs(id("how")), id("rbCall")),
		ifThen(define(xs(id("o"), id("ok")), &ast.TypeAssertExpr{X: id("recv"), Type: typeX("interface{ _ClassID() int }")}), id("ok"), refuse))}
}

// privateIn lists the concrete classes on which name is a private method.
func (c *Compiler) privateIn(name string) []*Class {
	return c.privateInMemo.get(c, name, func() []*Class { // asked per dynamic name, twice: 5 CPU-s of brew's gen unmemoized
		var out []*Class
		for _, cls := range c.classList {
			if cls.IsModule || cls.universal {
				continue
			}
			if e := cls.lookup(name); e != nil && e.M.Private {
				out = append(out, cls)
			}
		}
		return out
	})
}

// growsTypeParams reports whether a generic class's method mentions its
// type parameters other than bare (E, E?), as the class itself
// (Array[E] on Array) or as an Array of one (Array[E] on Set). Wrapping such a method instantiates some other
// generic at a type built from E (Hash[E, Integer], Array[[E, Integer]]),
// whose own methods and wrappers can instantiate a bigger one still: a Go
// instantiation cycle.
func growsTypeParams(cls *Class, e *entry) bool {
	own := func(t TClass) bool {
		if t.C != cls || len(t.Args) != len(cls.TypeParams) {
			return false
		}
		for i, a := range t.Args {
			if v, ok := a.(TVar); !ok || v.Name != cls.TypeParams[i] {
				return false
			}
		}
		return true
	}
	// Set#to_a's Array[E] (or a parameterless twin's Enumerator[E] on a class other than Array, Range#__each_entry_enum's:
	// Enumerator's own chain builds Array[Array[E]], so Array's twins answering Enumerator[Array[E]] would never end): an
	// Array or Enumerator of a bare parameter, whose own wrappers already leave out what grows (another class there,
	// Hash[K, V]'s, closes a Go instantiation cycle through its pairs)
	enumOK := len(e.M.Params) == 0 && cls.Name != "Array"
	bareArgs := func(t TClass) bool {
		if t.C.Name != "Array" && (t.C.Name != "Enumerator" || !enumOK) || len(t.Args) != 1 {
			return false
		}
		v, ok := t.Args[0].(TVar)
		return ok && slices.Contains(cls.TypeParams, v.Name)
	}
	var grows func(t Type) bool
	grows = func(t Type) bool {
		switch t := t.(type) {
		case TStrBuf:
			return false // a leaf, as nil is (decision 543, §10.6)
		case TOpt:
			return grows(t.Elem)
		case TTuple:
			return mentionsVar(t)
		case TClass:
			if cls.copiesContainer() && t.C == cls.embedder().Super { // Rack::Headers#update(hash): the Hash a Headers embeds, which is there already
				return false
			}
			return !own(t) && !bareArgs(t) && mentionsVar(t)
		case TUnion: // its package-level rbUnion helper cannot name the class's parameters (Set#merge's Array[E] | Set[E])
			return slices.ContainsFunc(t.Members, grows) || mentionsVar(t)
		case TAny, TFunc, TNil, TVar, TVoid: // no class of its own whose wrappers could grow
		}
		return false
	}
	ts := make([]Type, 0, 1+len(e.M.Params))
	ts = append(ts, e.M.Ret)
	for _, p := range e.M.Params {
		ts = append(ts, p.Type)
	}
	for _, t := range ts {
		if grows(subst(t, e.Env)) {
			return true
		}
	}
	return false
}

// mentionsIdent reports whether Go code names any of idents as a whole word.
func mentionsIdent(code string, idents []string) bool {
	return slices.ContainsFunc(idents, func(id string) bool {
		return regexp.MustCompile(`\b` + regexp.QuoteMeta(id) + `\b`).MatchString(code)
	})
}

func mentionsVar(t Type) bool {
	return typeHolds(t, inUnions|inProcs, func(t Type) bool { _, ok := t.(TVar); return ok })
}

// dynGoName is the Go name of name's dispatcher. Dispatchers are package-level, so a capital or digit that decision 3 merges (`foo_bar`/`fooBar`) collides across classes too
func (c *Compiler) dynGoName(name string) string {
	gn := goMethodName(name)
	if p, ok := c.dynGo[gn]; ok && p != name {
		c.errorf(nil, nil, "`%s` and `%s` both become Go %s, so dynamic calls cannot tell them apart; rename one", p, name, gn)
	}
	c.dynGo[gn] = name
	return gn
}

// sharedStrArm is a dispatcher's answer for a mutable String held untyped (decision 618): an edit changes it in place,
// a method that answers its receiver answers it, and any other reads its text.
func (c *Compiler) sharedStrArm(name, gn string) ast.Stmt {
	s, ok, args := id("s"), id("ok"), id("args")
	arg := goCall("rbAppendArg", "", goExpr("args[0]"))
	body := []ast.Stmt{retX(spreadCall(id("rbDyn"+gn), id("how"), goCall("any", "", methodCall(s, "str")), args))}
	switch name {
	case "<<", "concat", "append_as_bytes":
		if c.strLooseOn {
			body = []ast.Stmt{retX(spreadCall(selX(s, map[bool]string{true: "appBytes", false: "appAll"}[name == "append_as_bytes"]), args))}
			break
		}
		body = []ast.Stmt{&ast.RangeStmt{Key: id("_"), Value: id("a"), Tok: token.DEFINE, X: args,
			Body: &ast.BlockStmt{List: []ast.Stmt{&ast.ExprStmt{X: methodCall(s, "app", goCall("rbAppendArg", "", id("a")))}}}}, retX(s)}
	case "replace":
		body = []ast.Stmt{retX(methodCall(s, "replace", arg))}
	case "clear", "freeze":
		body = []ast.Stmt{retX(methodCall(s, name))}
	case "[]=":
		if !c.strLooseOn { // a gem's is edited where it stands (sharedStringEdit)
			break
		}
		body = []ast.Stmt{retX(spreadCall(selX(s, "setIndex"), args))}
	case "slice!":
		if !c.strLooseOn {
			break
		}
		body = []ast.Stmt{retX(spreadCall(selX(s, "sliceBang"), args))}
	case "insert", "prepend", "setbyte":
		body = []ast.Stmt{retX(spreadCall(selX(s, name), args))}
	case "frozen?":
		body = []ast.Stmt{retX(goCall("Boolean", "", goExpr("s.frozen")))}
	case "clamp", "capitalize": // strRecvKept: MRI's value is s itself when in range, or empty
		same := goExpr("ok && string(r) == string(s.str())")
		if name == "capitalize" {
			same = goExpr("ok && len(r) == 0")
		}
		get := spreadCall(id("rbDyn"+gn), id("how"), goCall("any", "", methodCall(s, "str")), args)
		body = []ast.Stmt{define(xs(id("v")), get), ifThen(define(xs(id("r"), ok), &ast.TypeAssertExpr{X: id("v"), Type: id("String")}), same, retX(s)), retX(id("v"))}
	case "each_byte", "each_char", "each_codepoint", "each_grapheme_cluster", "each_line", "enum_for", "to_enum", "upto": // an Enumerator reads s as it is when asked
		bare := ifThen(define(xs(id("b"), id("_")), goCall("rbPopBlock", "", args)), goExpr("b == nil"),
			panicX(goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit("rugaroo: "+name+" without a block on a String that is appended to through an alias is not supported; call it on a copy (.dup)"))))))
		body = append([]ast.Stmt{bare}, body...)
	case "to_s", "to_str", "itself", "force_encoding":
		body = []ast.Stmt{retX(s)}
	case "object_id", "__id__":
		if !c.strLooseOn {
			break
		}
		body = []ast.Stmt{retX(goCall("rbStrBufID", "", s))}
	case "+@":
		body = []ast.Stmt{retX(methodCall(s, "uplus"))}
	case "clone":
		if c.strLooseOn {
			body = []ast.Stmt{retX(spreadCall(selX(s, "clone"), args))}
			break
		}
		body = []ast.Stmt{ifThen(nil, &ast.BinaryExpr{X: goCall("len", "", args), Op: token.EQL, Y: intLit("0")}, retX(methodCall(s, "copyOf", goExpr("s.frozen")))), body[0]}
	case "dup":
		body = []ast.Stmt{retX(goCall("rbStrBuf", "", methodCall(s, "str")))}
	}
	if kind := strBangs[name]; kind != "" && c.strLooseOn { // the plain method's result replaces the contents, as strBufBang does for a typed one
		plain := strBangPlain(name)
		c.noteDyn(plain)
		delete(c.dynLazy, plain) // called from here only
		value := spreadCall(id("rbDyn"+c.dynGoName(plain)), id("how"), goCall("any", "", methodCall(s, "str")), args)
		body = []ast.Stmt{retX(methodCall(s, "edit", id(strconv.FormatBool(kind == "nil")), value))}
		switch name {
		case "sub!", "gsub!":
			body = []ast.Stmt{retX(methodCall(s, "editSubbed", value, args))}
		case "tr!", "tr_s!":
			body = []ast.Stmt{retX(methodCall(s, "editTred", value, args))}
		}
	}
	return ifThen(define(xs(s, ok), &ast.TypeAssertExpr{X: id("recv"), Type: goExpr("*StrBuf")}), ok, body...)
}

// strObjArm is a dispatcher's answer to a `!` edit of an object of the program's String subclass: the plain method's
// result replaces its text, and the value is the object itself, or nil where nothing changed (decision 662).
func (c *Compiler) strObjArm(name string) ast.Stmt {
	plain, o, ok, was, args := strBangPlain(name), id("o"), id("ok"), id("was"), id("args")
	c.noteDyn(plain)
	delete(c.dynLazy, plain) // called from here only
	value := spreadCall(id("rbDyn"+c.dynGoName(plain)), id("how"), goCall("any", "", was), args)
	return ifThen(define(xs(o, ok), &ast.TypeAssertExpr{X: id("recv"), Type: id("rbStrObj")}), ok,
		define(xs(was), methodCall(o, "rbStrGet")),
		retX(goCall("rbStrObjBang", "", strLit(name), o, value, args)))
}

// dynFallback is a dispatcher's tail before NoMethodError: what a Delegator does not define its object answers, as
// its method_missing does (decisions 294, 295; Homebrew's `dependables.values.map(&:to_a)` of Requirements; a static
// call is decision 118's __getobj__ rewrite instead), then the receiver's own method_missing. Every object has
// Kernel#===, so method_missing is never reached for it.
func (c *Compiler) dynFallback(name, gn string) []ast.Stmt {
	if name == "method_missing" || name == "===" {
		return nil
	}
	recv, args, ok, blk, rest := id("recv"), id("args"), id("ok"), id("blk"), id("rest")
	redo := func(v string, from ast.Expr) ast.Stmt {
		return ifThen(define(xs(id(v), ok), from), ok, retX(spreadCall(id("rbDyn"+gn), id("how"), id(v), args)))
	}
	var out []ast.Stmt
	if c.hasSharedStrs() {
		out = append(out, c.sharedStrArm(name, gn))
	}
	if strings.HasSuffix(name, "!") && strBangs[name] != "" && c.hasStrObjs() {
		out = append(out, c.strObjArm(name))
	}
	if name != "__getobj__" {
		out = append(out, redo("o", goCall("rbDelegateObj", "", recv)))
	}
	// a tuple that reached untyped code as it is (a union member keeps its Go type, decision 150): the Array it is
	out = append(out, redo("t", goCall("rbTupleArray", "", recv)))
	popped := func(body ...ast.Stmt) ast.Stmt {
		return ifThen(define(xs(blk, rest), goCall("rbPopBlock", "", args)),
			&ast.BinaryExpr{X: notNil(blk), Op: token.LAND, Y: &ast.BinaryExpr{X: goCall("len", "", rest), Op: token.EQL, Y: intLit("0")}}, body...)
	}
	yield := methodCall(blk, "fn", recv)
	switch name { // Kernel's block-taking methods on a value whose class defines none of its own (a gem class defines `then`, an Array does not)
	case "then", "yield_self":
		out = append(out, popped(retX(yield)))
	case "tap":
		out = append(out, popped(exprS(yield), retX(recv)))
	}
	delete(c.dynLazy, "method_missing") // the fallback below needs its wrappers
	r := id("r")
	return append(out, ifThen(define(xs(r, ok), &ast.TypeAssertExpr{X: recv, Type: dynIface("DynMethodMissing")}), ok,
		retX(spreadCall(selX(r, "DynMethodMissing"), spreadCall(id("append"), &ast.CompositeLit{Type: typeX("[]any"), Elts: xs(goCall("Symbol", "", strLit(name)))}, args)))))
}

func notNil(x ast.Expr) ast.Expr { return &ast.BinaryExpr{X: x, Op: token.NEQ, Y: id("nil")} }

// selfIs is self := recv and then body, the statements of an arm whose receiver answers as it is.
func selfIs(body string) []ast.Stmt {
	return append([]ast.Stmt{define(xs(id("self")), id("recv"))}, textStmts(body)...)
}

// privateKernelArms are the arms where nil, a bare Object (Object.new, main) or a Proc answers a private
// Kernel/Object function (`format`, `Integer`) for a receiverless-style call (`method(:format)`, `send`), never for a
// plain `recv.format` (how is rbCall; decision 141). kernel is the public body, whose arms already answer there.
func (c *Compiler) privateKernelArms(name, kernel string) []ast.Stmt {
	if kernel != "" {
		return nil
	}
	priv := c.privateKernelBody(name)
	if priv == "" {
		return nil
	}
	recv, ok := id("recv"), id("ok")
	notCall := &ast.BinaryExpr{X: id("how"), Op: token.GTR, Y: id("rbProtCall")}
	var out []ast.Stmt
	_, conv := nilConversions[name]
	_, op := nilOps[name]
	if !conv && !op { // those already answered nil above
		out = append(out, ifThen(nil, &ast.BinaryExpr{X: isNilX(recv), Op: token.LAND, Y: notCall}, selfIs(priv)...))
	}
	bare := &ast.ParenExpr{X: &ast.BinaryExpr{X: ok, Op: token.LOR, Y: goCall("rbIsProc", "", recv)}}
	return append(out, ifThen(define(xs(id("_"), ok), &ast.TypeAssertExpr{X: recv, Type: typeX("*Object")}), &ast.BinaryExpr{X: bare, Op: token.LAND, Y: notCall}, selfIs(priv)...))
}

// emitDynName emits rbDynName(how, recv, args...): the public wrapper, the
// private one unless the call had a receiver (how is rbCall), then
// method_missing, then NoMethodError. Wrappers whose bodies are the same
// for many classes (an inherited prelude method: `self.ToS()`) become one
// arm of the dispatcher, chosen by class ID, instead of a copy per class.
func (c *Compiler) emitDynName(name string) { //nolint:cyclop // the dispatcher's arms, in order
	gn := c.dynGoName(name)
	hidden := len(c.privateIn(name)) > 0
	own, shared := c.dynWrappers(name)
	var genPublic, genPrivate bool
	var views []dynWrapper
	own = slices.DeleteFunc(own, func(w dynWrapper) bool {
		if c.anyViewed(w, name) {
			views = append(views, w)
			return true
		}
		if seqNames[name] != "" && w.cls.Name == "Array" || hashViewNames[name] != "" && w.cls.Name == "Hash" {
			return true // the view answers it (rbViewCall / rbHashViewCall), once for every element type
		}
		if len(w.cls.TypeParams) == 0 || dynPinned[name] || name == "to_json" || strings.Contains(w.body, "//line") {
			return false
		}
		if w.cls.copiesContainer() && w.e != nil && w.e.M.File != nil && (!w.e.M.File.isPrelude() || w.cls.throughOwnEach(w.e.M)) {
			return false // a Hash subclass's own merge, asked before the view answers as the Hash it embeds (decision 606)
		}
		if c.dynGen == nil {
			c.dynGen = map[*Class][]dynGenCase{}
		}
		key := name
		if w.private {
			key, genPrivate = dynPrivKey+name, true
		} else {
			genPublic = true
		}
		c.dynGen[w.cls] = append(c.dynGen[w.cls], dynGenCase{key: key, body: w.body})
		return true
	})
	gen := fmt.Sprintf("_DynGen%d", c.dynGenRound)
	recv, args, ok, r, v := id("recv"), id("args"), id("ok"), id("r"), id("v")
	notCall := &ast.BinaryExpr{X: id("how"), Op: token.GTR, Y: id("rbProtCall")}
	asserted := func(typ string) ast.Stmt { return define(xs(r, ok), &ast.TypeAssertExpr{X: recv, Type: typeX(typ)}) }
	found := func(call ast.Expr) ast.Stmt { return ifThen(define(xs(v, ok), call), ok, retX(v)) }
	// the arms go first: their class IDs are exact, and a class they serve may still embed its parent's DynX, promoted by Go with the parent as self
	body := append(c.protectedArm(name), dynArms(shared)...)
	pubIface, genIface := "interface{ Dyn"+gn+"(...any) any }", "interface{ "+gen+"(string, []any) (any, bool) }"
	genArm := func() ast.Stmt { return found(methodCall(r, gen, strLit(name), args)) }
	// a class's own wrapper first, but not when the views took every one of them
	hasOwn := slices.ContainsFunc(own, func(w dynWrapper) bool { return !w.private })
	if hasOwn || len(views) == 0 {
		body = append(body, ifThen(asserted(pubIface), ok, retX(spreadCall(selX(r, "Dyn"+gn), args))))
	}
	var genCase ast.Stmt
	if genPublic && hashViewNames[name] == "" && len(views) > 0 {
		genCase, genPublic = caseOf(typesX(genIface), genArm()), false
	}
	body = append(body, c.viewArms(name, views, hasOwn, genCase)...)
	if genPublic { // after a Hash's view, which may leave a name to the case of the subclass that embeds it
		body = append(body, ifThen(asserted(genIface), ok, genArm()))
	}
	if procCallNames[name] { // Proc#call's aliases, as the typed path (genProcCall) has them
		body = append(body, ifThen(define(xs(r, ok), goCall("rbDyn_procCall", "", recv, args)), ok, retX(r)))
	}
	if moduleCmpNames[name] { // a class object's ancestry test, as the typed path (moduleCmp) has it: no Module method answers it
		cmp := goCall("rbModuleCmp", "", recv, &ast.IndexExpr{X: args, Index: intLit("0")}, id(strconv.FormatBool(name[0] == '>')), id(strconv.FormatBool(len(name) == 2)))
		body = append(body, ifThen(nil, &ast.BinaryExpr{X: notNil(goCall("rbDescOf", "", recv)), Op: token.LAND, Y: &ast.BinaryExpr{X: goCall("len", "", args), Op: token.EQL, Y: intLit("1")}},
			ifThen(define(xs(r), cmp), notNil(r), retX(&ast.StarExpr{X: r})),
			retX(id("nil"))))
	}
	kernel := c.nilKernelBody(name) // built once: a body that cannot cross any warns
	arity := func(lo, hi int) ast.Stmt {
		return exprS(goCall("rbArity", "", goCall("len", "", args), intLit(strconv.Itoa(lo)), intLit(strconv.Itoa(hi))))
	}
	if m := c.classes["NilClass"].Methods[name]; m != nil && m.File != nil && !m.File.isPrelude() {
		// a reopened NilClass answers nil before Object/Kernel, as markerCall does for a typed nil (decision 281)
		body = append(body, ifThen(nil, isNilX(recv), retX(spreadCall(selX(callOf(&ast.ParenExpr{X: typeX("*NilClass")}, id("nil")), "Dyn"+gn), args))))
	}
	if v, ok := nilConversions[name]; ok {
		body = append(body, ifThen(nil, isNilX(recv), arity(0, 0), retX(goExpr(v))))
	} else if op, ok := nilOps[name]; ok {
		body = append(body, ifThen(nil, isNilX(recv), arity(op.min, op.max), retX(goExpr(op.code))))
	} else if kernel != "" {
		body = append(body, ifThen(nil, isNilX(recv), selfIs(kernel)...))
	}
	if kernel != "" { // a bare Object (Object.new, main) has only Kernel's and Object's methods; so has a Proc, a Go func (decision 241)
		body = append(body, ifThen(define(xs(id("_"), ok), &ast.TypeAssertExpr{X: recv, Type: typeX("*Object")}), &ast.BinaryExpr{X: ok, Op: token.LOR, Y: goCall("rbIsProc", "", recv)}, selfIs(kernel)...))
	}
	body = append(body, c.privateKernelArms(name, kernel)...)
	body = append(body, c.basicObjectArm(name, kernel)...)
	if hidden {
		body = append(body, ifThen(asserted("interface{ _Dyn"+gn+"(...any) any }"), &ast.BinaryExpr{X: ok, Op: token.LAND, Y: notCall}, retX(spreadCall(selX(r, "_Dyn"+gn), args))))
	}
	if genPrivate {
		body = append(body, ifThen(asserted(genIface), &ast.BinaryExpr{X: ok, Op: token.LAND, Y: notCall}, found(methodCall(r, gen, strLit(dynPrivKey+name), args))))
	}
	body = append(body, c.dynFallback(name, gn)...)
	if hidden {
		body = append(body, ifThen(nil, goCall("rbHas_Private"+gn, "", recv), panicX(goCall("rbPrivateMethod", "", strLit(name), recv))))
	}
	c.decl(funcOf("", "rbDyn"+gn, "", "how int, recv any, args ...any", "any", append(body, dynTail(name)...)...), false, "")
	c.emitOwnWrappers(name, own, shared)
}

// emitOwnWrappers emits the wrappers each class of own keeps, and records what a shared arm answers for its members.
func (c *Compiler) emitOwnWrappers(name string, own []dynWrapper, shared []*dynArm) {
	for _, w := range own {
		c.emitDynWrapper(w.cls, w.e, name, w.private, w.body)
	}
	for _, a := range shared { // _Call reaches a shared arm through the dispatcher, the owner by the arm's body
		for _, w := range a.members {
			d := dynWrapped{name: name, own: !c.dynGenerated(w.e)}
			if w.cls == w.e.Owner {
				d.arm = a
			}
			c.dynWrapped[w.cls] = append(c.dynWrapped[w.cls], d)
		}
	}
}

// viewArms are a dispatcher's arms for what answers through a view: an Array or Hash (rbView, rbHashView), and the
// Ranges and Enumerators of views; gen, when not nil, is the case of the other generic classes' wrappers.
func (c *Compiler) viewArms(name string, views []dynWrapper, hasOwn bool, gen ast.Stmt) []ast.Stmt {
	recv, args, ok, r, v, s := id("recv"), id("args"), id("ok"), id("r"), id("v"), id("s")
	found := func(call ast.Expr) ast.Stmt { return ifThen(define(xs(v, ok), call), ok, retX(v)) }
	type arm struct{ iface, fn string }
	var containers []arm
	if fn := seqNames[name]; fn != "" {
		containers = append(containers, arm{"rbView", fn})
	}
	if fn := hashViewNames[name]; fn != "" {
		containers = append(containers, arm{"rbHashView", fn})
	}
	var body, cases []ast.Stmt // cases of one switch over the receiver, for a name that needs one
	for _, a := range containers {
		// Go looks a run of interface cases up at once; alone, an assertion is as fast, but behind another it would make a Range pay for both
		if len(views) > 0 && (len(containers) > 1 || hasOwn) {
			cases = append(cases, caseOf(typesX(a.iface), found(goCall(a.fn, "", strLit(name), r, args))))
			continue
		}
		body = append(body, ifThen(define(xs(s, ok), &ast.TypeAssertExpr{X: recv, Type: id(a.iface)}), ok, found(goCall(a.fn, "", strLit(name), s, args))))
	}
	if len(views) > 0 {
		typed, view := c.anyViewCases(views, name)
		if len(containers) > 1 {
			cases = append(cases, typed...)
		} else {
			cases = append(typed, cases...)
		}
		cases = append(cases, view)
		if gen != nil {
			cases = append(cases, gen)
		}
		body = append(body, typeSwitch("r", recv, append(cases, caseOf(nil))...))
	}
	if len(views) < len(anyViewClasses) && c.emitAnyTwin(name) { // a class whose own wrapper would grow has no view above
		twin := &ast.IndexExpr{X: id(anyTwinFn(name)), Index: id("any")}
		body = append(body, ifThen(define(xs(r, ok), &ast.TypeAssertExpr{X: recv, Type: id("rbSeqViewer")}), ok, found(goCall("rbAnyTwinArm", "", r, twin, args, recv))))
	}
	return body
}

// procCallNames are Proc#call and its aliases: a dispatcher of one of them also calls a Proc held untyped.
var procCallNames = map[string]bool{"call": true, "[]": true, "yield": true, "===": true}

var moduleCmpNames = map[string]bool{"<": true, "<=": true, ">": true, ">=": true}

// dynTail ends a dispatcher: what every receiver answers by Kernel when nothing above did, else NoMethodError.
func dynTail(name string) []ast.Stmt {
	recv, arg := id("recv"), &ast.IndexExpr{X: id("args"), Index: intLit("0")}
	arity := exprS(goCall("rbArity", "", goCall("len", "", id("args")), intLit("1"), intLit("1")))
	switch name {
	case "<=>": // Kernel#<=>: 0 for an equal object, else nil
		return []ast.Stmt{arity, ifThen(nil, goCall("rbEq", "[any]", recv, arg), retX(goCall("Integer", "", intLit("0")))), retX(id("nil"))}
	case "===":
		// Kernel#===: == unless its class defines one.
		// ponytail: a class object held untyped gets ==, not Module#=== (is_a?);
		// needs a generated per-metaclass instance check.
		return []ast.Stmt{arity, retX(goCall("Boolean", "", goCall("rbEq", "[any]", recv, arg)))}
	case "eql?", "equal?":
		// Kernel's, on what defines none: a class object held untyped (the ast gem's `self.class.eql?(other.class)`;
		// decision 497) compares by identity, as rbKeyEql does
		return []ast.Stmt{arity, retX(goCall("Boolean", "", goCall("rbKeyEql", "", recv, arg)))}
	}
	return []ast.Stmt{panicX(goCall("rbNoMethod", "", strLit(name), recv, &ast.BinaryExpr{X: id("how"), Op: token.EQL, Y: id("rbVCall")}))}
}

// basicObjectArm is a dispatcher's arm for a bare BasicObject (BasicObject.new): it answers __id__, which the
// dispatchers' class arms skip (#199).
func (c *Compiler) basicObjectArm(name, kernel string) []ast.Stmt {
	if bo := c.classes["BasicObject"]; kernel == "" || name != "__id__" || bo.Methods[name] == nil {
		return nil
	}
	return []ast.Stmt{ifThen(define(xs(id("_"), id("ok")), &ast.TypeAssertExpr{X: id("recv"), Type: typeX("*BasicObject")}), id("ok"), selfIs(kernel)...)}
}
