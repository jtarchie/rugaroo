package compiler

import (
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

func isIsA(n *parser.CallNode) bool {
	return (n.Name == "is_a?" || n.Name == "kind_of?") && n.Arguments != nil && len(n.Arguments.Arguments) == 1
}

// isACheck renders `recv.is_a?(C)` as a Go bool: a constant when the static
// type decides it, otherwise a type assertion.
func (f *fctx) isACheck(n parser.Node, recv expr, classNode parser.Node) ast.Expr {
	cls := f.classRef(classNode)
	if c, ok := f.ownIsA(n, recv, classNode, cls != nil); ok {
		return c
	}
	if cls == nil {
		// a class value: its class object answers at run time (decision 76)
		k := f.genExpr(classNode, nil)
		_, self := classNode.(*parser.SelfNode)
		switch t := k.typ.(type) {
		case TAny:
		case TVar:
			if !self || f.owner == nil || f.owner.metaOf == nil { // `value.is_a?(self)` in a class method: the class it is called on
				f.errorf(classNode, "is_a? needs a class or module, not %s", k.typ)
			}
		case TClass:
			if !t.C.isSubclassOf(f.c.classes["Module"]) {
				f.errorf(classNode, "is_a? needs a class or module, not %s", k.typ)
			}
		default:
			f.errorf(classNode, "is_a? needs a class or module, not %s", k.typ)
		}
		return callOf(ast.NewIdent("rbIsInstanceOf"), f.coerce(classNode, k, TAny{}), f.coerce(n, recv, TAny{}))
	}
	c := f.isA(n, recv, cls)
	if isIdent(c, "true") || isIdent(c, "false") {
		f.discard(recv)
	}
	return c
}

// ownIsA is recv.is_a?(k) where a program class defines is_a? itself (Mustermann's AST nodes take a Symbol,
// `node.is_a?(:splat)`; decision 603): its method when recv is one, asked at run time for an untyped recv and a k that is
// no class constant, which Object's is_a? would refuse.
func (f *fctx) ownIsA(n parser.Node, recv expr, k parser.Node, isConst bool) (ast.Expr, bool) {
	own := f.c.isaClasses()
	if len(own) == 0 {
		return nil, false
	}
	if e := f.resolve(recv.typ, "is_a?"); e != nil && !e.M.File.isPrelude() {
		return callOf(id("rbTruthy"), f.coerce(n, f.callEntry(n, e, recv, []parser.Node{k}, nil), TAny{})), true
	}
	if isConst || !isAny(recv.typ) {
		return nil, false
	}
	v, arg := f.newTmp(), f.newTmp()
	f.define(goExpr(v), f.coerce(n, recv, TAny{}))
	f.define(goExpr(arg), f.coerce(k, f.genExpr(k, nil), TAny{}))
	body := make([]ast.Stmt, 0, len(own)+1)
	for _, cls := range own {
		t := TClass{C: cls}
		call := f.callEntry(n, cls.lookup("is_a?"), expr{x: id("o"), typ: t}, []parser.Node{&exprNode{Node: k, e: expr{x: goExpr(arg), typ: TAny{}}}}, nil)
		is := define([]ast.Expr{id("o"), id("ok")}, &ast.TypeAssertExpr{X: goExpr(v), Type: f.c.goTypeX(t)})
		body = append(body, ifThen(is, id("ok"), retX(callOf(id("rbTruthy"), f.coerce(n, call, TAny{})))))
	}
	return callOf(blockLit("() bool", append(body, retX(callOf(id("rbIsInstanceOf"), goExpr(arg), goExpr(v))))...)), true
}

// isaClasses are the topmost program classes with an is_a? of their own.
func (c *Compiler) isaClasses() []*Class {
	if c.isaOwners == nil {
		c.isaOwners = []*Class{}
		for _, cls := range c.classList {
			if m := cls.Methods["is_a?"]; m != nil && cls.metaOf == nil && !cls.IsModule && !m.File.isPrelude() {
				c.isaOwners = append(c.isaOwners, cls)
			}
		}
	}
	return c.isaOwners
}

// unionIsA is is_a?(cls) on a union (decision 150), decided per member:
// true when every member is a cls, false when none can be, else a test of
// the members that are (or may be, a subclass of a member) a cls.
func (f *fctx) unionIsA(n parser.Node, recv expr, u TUnion, cls *Class) ast.Expr {
	var tests []string
	all := true
	for _, m := range u.Members {
		mc := classOf(m)
		if mc != nil {
			mc = f.c.shownClass(mc) // a stand-in, or a Bignum, answers as its shown class (decisions 372, 576)
		}
		if _, ok := m.(TTuple); ok {
			mc = f.c.classes["Array"]
		}
		switch {
		case memberIsA(mc, cls):
			tests = append(tests, f.c.goType(m))
			continue
		case mc != nil && !cls.IsModule && cls.isSubclassOf(mc):
			tests = append(tests, f.c.isAGoType(cls))
		case mc != nil && cls.IsModule && mc.includedBelow(cls):
			f.errorf(n, "is_a?(%s) on %s cannot be checked: rugaroo has no runtime record of included modules", cls.RubyName, m)
		}
		all = false
	}
	switch {
	case all:
		return leaf("true")
	case len(tests) == 0:
		return leaf("false")
	}
	code := f.pinX(recv.x)
	parts := make([]ast.Expr, 0, len(tests))
	for _, g := range slices.Compact(tests) {
		parts = append(parts, callOf(&ast.IndexExpr{X: id("rbIsA"), Index: goExpr(g)}, code))
	}
	return &ast.ParenExpr{X: opChain(parts, token.LOR)}
}

func (f *fctx) isA(n parser.Node, recv expr, cls *Class) ast.Expr {
	if cls.universal { // every value, nil included, is an Object
		return leaf("true")
	}
	if isStrBuf(recv.typ) { // a mutable String is a String, known statically: no runtime check may box the pointer (decision 543)
		return goExpr(strconv.FormatBool(f.c.classes["String"].isSubclassOf(cls)))
	}
	if c, ok := f.markerIsAX(recv, cls); ok {
		return c
	}
	if isClass(recv.typ, "Bignum") { // an Integer to Ruby (decision 372)
		recv.typ = f.cls("Integer")
	}
	t := recv.typ
	if o, ok := t.(TOpt); ok {
		recv.x = f.pinX(recv.x)
		inner := f.isA(n, withDeref(recv.x, o, expr{typ: o.Elem}), cls)
		return &ast.ParenExpr{X: &ast.BinaryExpr{X: optNotNil(recv.x, o), Op: token.LAND, Y: inner}}
	}
	if isNil(t) {
		return leaf("false")
	}
	if u, ok := t.(TUnion); ok {
		return f.unionIsA(n, recv, u, cls)
	}
	if c, ok := f.numericIsA(recv, cls); ok {
		return c
	}
	if tc, ok := t.(TClass); ok && tc.C.shownAs != "" { // a stand-in answers as its shown class (decision 576)
		t = TClass{C: f.c.shownClass(tc.C)}
	}
	if cls.IsModule {
		if c, ok := f.runtimeModuleIsA(recv, cls); ok {
			return c
		}
		return goExpr(f.moduleIsA(n, t, cls))
	}
	if v, ok := t.(TVar); ok && v.Name == "Self" && f.owner != nil {
		t = TClass{C: f.owner}
		if f.owner.IsModule || f.owner.universal { // self is some includer, or any object in an Object reopening: ask it at run time
			t = TAny{}
		}
	}
	if isAbstract(t) && !srcIs(recv.x, f.selfCode) {
		t = TAny{}
	}
	switch t := t.(type) {
	case TStrBuf: // a mutable String is a String (decision 543)
		return goExpr(strconv.FormatBool(f.c.classes["String"].isSubclassOf(cls)))
	case TClass:
		switch {
		case t.C.isSubclassOf(cls) || f.c.answersAs(t.C, cls):
			return leaf("true")
		case cls.isStruct() && t.C.isStruct() && cls.isSubclassOf(t.C):
			return callOf(&ast.IndexExpr{X: ast.NewIdent("rbIsA"), Index: f.c.goTypeX(TClass{C: cls})}, recv.x)
		}
		return leaf("false")
	case TTuple:
		return goExpr(strconv.FormatBool(cls.RubyName == "Array"))
	case TAny, TVar: // a generic T is some value known at run time, as untyped is (Self was resolved above)
		return f.anyIsA(recv, cls)
	case TVoid: // a void call's value is nil
		f.voidAsNil(recv)
		return leaf("false")
	case TFunc, TNil, TOpt, TUnion: // handled before the switch
	}
	f.errorf(n, "is_a? on %s is not supported", t)
	return nil
}

// anyIsA is is_a?(cls) on a value only the run time knows; a Bignum is an Integer to Ruby (decision 372).
func (f *fctx) anyIsA(recv expr, cls *Class) ast.Expr {
	if f.c.wideInteger(cls) {
		code := f.pinX(recv.x)
		return &ast.ParenExpr{X: &ast.BinaryExpr{X: callOf(&ast.IndexExpr{X: ast.NewIdent("rbIsA"), Index: leaf("Integer")}, code), Op: token.LOR, Y: callOf(&ast.IndexExpr{X: ast.NewIdent("rbIsA"), Index: ast.NewIdent("Bignum")}, code)}}
	}
	f.testsAny(cls)
	tests := append([]string{f.c.isAGoType(cls)}, f.c.heldTypes(cls)...)
	if f.keepsHeld(cls) {
		tests = append(tests, f.c.standIns(cls)...)
	}
	if f.c.hasSharedStrs() && f.c.classes["String"].isSubclassOf(cls) { // a mutable String is a String (decision 618)
		tests = append(tests, "*StrBuf")
	}
	if len(tests) == 1 {
		return callOf(&ast.IndexExpr{X: ast.NewIdent("rbIsA"), Index: goExpr(tests[0])}, recv.x)
	}
	code := f.pinX(recv.x)
	parts := make([]ast.Expr, len(tests))
	for i, g := range tests {
		parts[i] = callOf(&ast.IndexExpr{X: ast.NewIdent("rbIsA"), Index: goExpr(g)}, code)
	}
	return &ast.ParenExpr{X: opChain(parts, token.LOR)}
}

// testsAny records that the program tests a value against generic core class cls's _Any interface, so the pruner keeps
// the method that answers it: dropped, `when Array` matched no Array and is_a?(Array) matched everything.
func (f *fctx) testsAny(cls *Class) {
	if len(cls.TypeParams) == 0 || cls.GoType == "" || cls.File == nil || !cls.File.isPrelude() || f.f == nil || f.f.isPrelude() {
		return
	}
	if f.c.anyTested == nil {
		f.c.anyTested = map[string]bool{}
	}
	f.c.anyTested[cls.Name] = true
	for _, k := range f.c.classList {
		if goParents[k.Name] == cls.Name {
			f.c.anyTested[k.Name] = true
		}
	}
}

// heldSubs are the program's subclasses of core class cls, which embed its Go value (decision 202): no cls to Go, so a
// test for cls lists them, and a value found to be a cls keeps its own type, not cls's (decision 632).
func heldSubs(cls *Class) []*Class {
	out := slices.Clone(cls.numericUsers)
	for _, k := range cls.Subclasses { // one with subclasses is a family, whose interface covers those too
		if heldAs(k, cls) {
			out = append(out, k)
		}
	}
	return out
}

// numericUser: k is the program's `class X < Numeric`, or below one, and num is Numeric.
func numericUser(k, num *Class) bool {
	return slices.ContainsFunc(num.numericUsers, k.isSubclassOf)
}

// memberIsA: a value of class mc, a union's member, is a cls.
func memberIsA(mc, cls *Class) bool {
	return mc != nil && (mc.isSubclassOf(cls) || numericUser(mc, cls) || bignumAsInteger(mc, cls))
}

// bignumAsInteger: a Bignum is an Integer to Ruby, though no Go type or subclass says so (decision 372).
func bignumAsInteger(mc, cls *Class) bool {
	return mc.Name == "Bignum" && cls.Name == "Integer"
}

// keepsHeld: a value of a type only the run knows, found to be a cls, stays untyped, as it may be the program's subclass,
// whose class and own methods cls's Go type would lose. The prelude's own code wants only the core value.
func (f *fctx) keepsHeld(cls *Class) bool {
	return f.f != nil && !f.f.isPrelude() && (f.c.manyGoTypes(cls) || !f.lenient() && !cls.IsModule && len(f.c.standIns(cls)) > 0)
}

// goParents are the core classes whose MRI superclass is a Go type of its own here, which a @go_type class cannot extend.
var goParents = map[string]string{"Enumerator_Lazy": "Enumerator", "Enumerator_Chain": "Enumerator", "Enumerator_ArithmeticSequence": "Enumerator", "SizedQueue": "Queue"}

// answersAs reports k, a core class that is no cls to Go, whose values are one to Ruby.
func (c *Compiler) answersAs(k, cls *Class) bool {
	if k.shownAs != "" {
		return c.shownClass(k).isSubclassOf(cls)
	}
	return goParents[k.Name] != "" && cls.Name == goParents[k.Name]
}

// standIns are the Go types whose values answer as a cls without being one (`# @shown_as`, decision 576): a blockless
// `xs.map` is an Enumerator and an Enumerable.
func (c *Compiler) standIns(cls *Class) []string {
	if cls.universal {
		return nil
	}
	var out []string
	for _, k := range c.classList {
		if len(k.TypeParams) > 0 && c.answersAs(k, cls) {
			out = append(out, k.anyName())
		}
	}
	return out
}

// manyGoTypes: a value that is a cls may have a Go type other than cls's: the program's subclass, or a Bignum for Integer (decision 372).
func (c *Compiler) manyGoTypes(cls *Class) bool {
	return len(heldSubs(cls)) > 0 || c.wideInteger(cls)
}

// wideInteger: cls is Integer in a program whose integers grow into Bignums.
func (c *Compiler) wideInteger(cls *Class) bool {
	return cls.Name == "Integer" && c.classes["Bignum"] != nil
}

// heldTypes are the Go types a test for cls lists beside cls's own; none for a generic cls, whose _Any interface they
// answer through the value they embed.
func (c *Compiler) heldTypes(cls *Class) []string {
	if len(cls.TypeParams) > 0 {
		return nil
	}
	subs := heldSubs(cls)
	out := make([]string, len(subs))
	for i, k := range subs {
		out[i] = c.isAGoType(k)
	}
	return out
}

// coreAssert is a prelude Go body's read of an untyped argument as a core value: `o, ok := rbUnbox(other).(String)`.
var coreAssert = regexp.MustCompile(`(ok :?= )(rbUnbox\([a-z_]+(?:\[\d\])?\)|other)\.\((\*?[A-Z]\w*)\)`)

// readsHeld is a prelude Go body whose reads of a core value also take the program's subclasses of it, by the value they
// embed (`"q".eql?(MyString.new("q"))`; decision 632). A program without one keeps the body as it is.
func (c *Compiler) readsHeld(body string) string {
	if len(c.heldGo) == 0 || !strings.Contains(body, "rbUnbox(") && !strings.Contains(body, "other.(") {
		return body
	}
	body = coreAssert.ReplaceAllStringFunc(body, func(s string) string {
		m := coreAssert.FindStringSubmatch(s)
		if !c.heldGo[m[3]] {
			return s
		}
		return m[1] + "rbHeldAs[" + m[3] + "](" + m[2] + ")"
	})
	if c.heldGo["String"] { // Regexp#=== and what a match reads, a String or a Symbol
		body = strings.Replace(body, "switch rbUnbox(other).(type) {\n    case String, Symbol:", "if _, ok := rbHeldAs[String](other); ok { return Boolean(rbMatches(self, string(rbAs[String](other, \"String\")))) }; switch rbUnbox(other).(type) {\n    case String, Symbol:", 1)
		body = strings.Replace(body, "switch s := rbUnbox(v).(type) { // a String? held untyped", "if s, ok := rbHeldAs[String](rbUnbox(v)); ok { return string(s), true }; switch s := rbUnbox(v).(type) { // a String? held untyped", 1)
	}
	return body
}

// unaskedConvs takes out of the prelude's Go the asking for to_str and to_ary that no object of the program can answer, so
// a program without them pays nothing for it (decision 420).
func (c *Compiler) unaskedConvs() *strings.Replacer {
	if c.programDefines("method_missing") {
		return strings.NewReplacer()
	}
	out := []string{`got = rbMissingConv(v, "to_str")`, "got = nil", `got = rbMissingConv(v, "to_ary")`, "got = nil"}
	if !c.programDefines("to_str") && !c.programDefines("to_path") {
		out = append(out, " := rbImplicitConv[String](v)", " := rbNoStr()")
	}
	if !c.programDefines("to_str") {
		out = append(out, " := rbCheckStr(v)", " := rbNoStr()")
	}
	if !c.programDefines("to_ary") {
		out = append(out, " := rbCheckAry(v)", " := rbNoAry()", " := rbCheckAry(x)", " := rbNoAry()")
	}
	for _, name := range numConvs {
		if !c.programDefines(name) {
			out = append(out, " := rbObj"+goMethodName(name)+"(", " := rbNoObj(")
		}
	}
	return strings.NewReplacer(out...)
}

// numConvs are what Integer(), Float(), Rational(), Complex() and format ask of an object (prelude/go/numconv.go).
var numConvs = []string{"to_int", "to_i", "to_f", "to_r", "to_c"}

// markHeldGo records the core classes whose Go value a subclass in the program embeds, and has the prelude's helpers read those too.
func (c *Compiler) markHeldGo() {
	c.heldGo = map[string]bool{}
	for _, cls := range c.classList {
		if cls.metaOf == nil && len(cls.TypeParams) == 0 && cls.GoType != "" && len(heldSubs(cls)) > 0 {
			c.heldGo[c.goType(TClass{C: cls})] = true
		}
	}
	unasked := c.unaskedConvs()
	for i := range c.verbatim {
		c.verbatim[i].code = c.readsHeld(c.verbatim[i].code)
		c.verbatim[i].code = unasked.Replace(c.verbatim[i].code)
		if c.loaded[preludeLibs["__hash_identity"]] {
			c.verbatim[i].code = strings.Replace(c.verbatim[i].code, "\tif idx.plain || idx.str {\n", "\tif idx.ident { return rbIdentKey(k), 0, false }; if idx.plain || idx.str {\n", 1) // rbKeyIndex#find (decision 444)
		}
	}
}

// markerIsAX is is_a? for TrueClass, FalseClass and NilClass, which have no instances of their own: the Boolean or nil value decides.
func (f *fctx) markerIsAX(recv expr, cls *Class) (ast.Expr, bool) {
	name := cls.RubyName
	t := recv.typ
	if u, ok := t.(TUnion); ok {
		return unionMarkerIsA(recv.x, u, name)
	}
	if name == "Proc" {
		if ft, ok := t.(TFunc); ok && ft.Proc {
			return id("true"), true
		}
		if isAny(t) || isAbstract(t) {
			return callOf(id("rbIsProc"), f.coerce(nil, recv, TAny{})), true
		}
		return id("false"), true
	}
	if name != "TrueClass" && name != "FalseClass" && name != "NilClass" {
		return nil, false
	}
	if name == "NilClass" {
		switch {
		case isNil(t):
			return id("true"), true
		case isOpt(t):
			return &ast.ParenExpr{X: optIsNil(recv.x, t)}, true
		case isAny(t) || isAbstract(t):
			return &ast.ParenExpr{X: isNilX(callOf(id("rbUnbox"), f.coerce(nil, recv, TAny{})))}, true
		}
		return id("false"), true
	}
	isBool := func(x ast.Expr) ast.Expr {
		if name == "TrueClass" {
			return callOf(id("bool"), x)
		}
		return notX(callOf(id("bool"), x))
	}
	switch {
	case isClass(t, "Boolean"):
		return isBool(recv.x), true
	case isClass(stripOpt(t), "Boolean"):
		return &ast.ParenExpr{X: &ast.BinaryExpr{X: &ast.BinaryExpr{X: recv.x, Op: token.NEQ, Y: id("nil")}, Op: token.LAND, Y: isBool(&ast.StarExpr{X: recv.x})}}, true
	case isAny(t) || isAbstract(t):
		return callOf(id("rbIsBool"), f.coerce(nil, recv, TAny{}), id(strconv.FormatBool(name == "TrueClass"))), true
	}
	return id("false"), true
}

// unionMarkerIsA is markerIsA on a union (decision 150): a test of the
// value when a member can be one, else false.
func unionMarkerIsA(code ast.Expr, u TUnion, name string) (ast.Expr, bool) {
	has := func(p func(Type) bool) bool { return slices.ContainsFunc(u.Members, p) }
	switch name {
	case "NilClass":
		if has(isNil) {
			return &ast.ParenExpr{X: isNilX(code)}, true
		}
	case "TrueClass", "FalseClass":
		if has(func(m Type) bool { return isClass(m, "Boolean") }) {
			return callOf(id("rbIsBool"), code, id(strconv.FormatBool(name == "TrueClass"))), true
		}
	case "Proc":
		if has(func(m Type) bool { ft, ok := m.(TFunc); return ok && ft.Proc }) {
			return callOf(id("rbIsProc"), code), true
		}
	default:
		return nil, false
	}
	return id("false"), true
}

// isAGoType is the Go type an untyped value is asserted to for is_a?(cls).
func (c *Compiler) isAGoType(cls *Class) string {
	if len(cls.TypeParams) > 0 && cls.hashBase { // a gem's `class X < Hash` (bindata's SanitizedParameters): its instances hold untyped values
		return c.goType(TClass{C: cls, Args: anyTypes(len(cls.TypeParams))})
	}
	if len(cls.TypeParams) > 0 {
		return cls.anyName()
	}
	return c.goType(TClass{C: cls})
}

func anyTypes(n int) []Type {
	out := make([]Type, n)
	for i := range out {
		out[i] = TAny{}
	}
	return out
}

// numericIsA is is_a?(Numeric) on a value whose class only the run time knows (untyped, a module type,
// a type variable): the class ancestry table answers, as for Module#=== (decision 142).
func (f *fctx) numericIsA(recv expr, cls *Class) (ast.Expr, bool) {
	if tc := classOf(recv.typ); tc != nil && numericUser(tc, cls) {
		return leaf("true"), true
	}
	if !f.c.isNumericMod(cls) || !f.numericAtRunTime(recv.typ) {
		return nil, false
	}
	return callOf(id("rbKindOf"), recv.x, intLit(strconv.Itoa(f.c.classID(cls)))), true
}

// numericAtRunTime: whether a value of static type t is a Numeric is decided at run time.
func (f *fctx) numericAtRunTime(t Type) bool {
	if v, ok := t.(TVar); ok && v.Name == "Self" && f.owner != nil && !f.owner.IsModule {
		t = TClass{C: f.owner}
	}
	switch t := t.(type) {
	case TStrBuf:
		return false // a leaf, as nil is (decision 543, §10.6)
	case TAny, TUnion, TVar: // a union's member is chosen at run time
		return true
	case TClass:
		return isAbstract(t) && !t.C.isSubclassOf(f.c.classes["Numeric"])
	case TFunc, TNil, TOpt, TTuple, TVoid: // statically never a Numeric (T? is unwrapped before)
	}
	return false
}

func (c *Compiler) isNumericMod(cls *Class) bool { return cls != nil && cls == c.classes["Numeric"] }

// runtimeModuleIsA is `x.is_a?(mod)` where x's static type cannot decide it (untyped, or a class some subclass of
// which includes mod): a switch on x's class ID over the closed world's classes that include mod (decision 228).
func (f *fctx) runtimeModuleIsA(recv expr, mod *Class) (ast.Expr, bool) {
	t := stripOpt(recv.typ)
	if v, ok := t.(TVar); ok && v.Name == "Self" && f.owner != nil {
		t = TClass{C: f.owner}
	}
	c, ok := t.(TClass)
	if mod.universal || isNil(t) || ok && (c.C.isSubclassOf(mod) || !c.C.includedBelow(mod)) {
		return nil, false // decided by the static type (moduleIsA)
	}
	if !ok && !isAny(t) {
		return nil, false
	}
	if f.c.modIsA == nil {
		f.c.modIsA = map[*Class]bool{}
	}
	f.c.modIsA[mod] = true // emitted with the program's tail (emitModIsA): a body is being written now
	return callOf(id("rbHasIsA_"+mod.Name), f.coerce(nil, recv, TAny{})), true
}

// moduleIsA decides `x.is_a?(mod)` for a module mod and x of static type t.
// There is no runtime record of included modules, so it is "true" or "false"
// when t's class decides it, and a compile error when t is untyped or a
// subclass of its class includes mod (decision 21).
func (f *fctx) moduleIsA(n parser.Node, t Type, mod *Class) string {
	known := f.moduleKnown(t, mod)
	if known == "" {
		f.errorf(n, "is_a?(%s) on %s cannot be checked: rugaroo has no runtime record of included modules", mod.RubyName, stripOpt(t))
	}
	return known
}

// moduleKnown is moduleIsA's answer, or "" where t does not decide it.
func (f *fctx) moduleKnown(t Type, mod *Class) string {
	t = stripOpt(t)
	if v, ok := t.(TVar); ok && v.Name == "Self" && f.owner != nil {
		t = TClass{C: f.owner}
	}
	if _, ok := t.(TTuple); ok {
		t = TClass{C: f.c.classes["Array"]}
	}
	c, ok := t.(TClass)
	switch {
	case mod.universal || ok && c.C.isSubclassOf(mod):
		return "true"
	case isNil(t):
	case !ok || c.C.includedBelow(mod):
		return ""
	}
	return "false"
}

// narrowIsA renders `x.is_a?(C)` in a condition and narrows x to C inside.
func (f *fctx) narrowIsA(call *parser.CallNode, v *local) (ast.Expr, []narrowInfo) {
	recv := expr{x: goExpr(v.goName), typ: v.typ}
	cond := f.isACheck(call, recv, call.Arguments.Arguments[0])
	cls := f.classRef(call.Arguments.Arguments[0])
	if cls == nil { // a class value: nothing static to narrow to
		return cond, nil
	}
	base := stripOpt(v.typ)
	code := goExpr(v.goName)
	if isOpt(v.typ) {
		code = derefOpt(goExpr(v.goName), v.typ)
	}
	if isIdent(cond, "true") || isIdent(cond, "false") || cls.universal {
		return cond, nil
	}
	if cls == f.c.classes["Proc"] && isAny(base) {
		// a Proc is a Go func (rbIsProc's cases), not the prelude's Proc struct: an untyped value stays untyped
		// (rubocop-ast's `tokens.is_a?(Proc)` on prism's deferred-token lambda; decision 496)
		return cond, nil
	}
	if nw, ok := f.narrowUnion(v, func(m Type) bool { return memberIsA(classOf(m), cls) }); ok {
		return cond, []narrowInfo{nw} // the members that are a cls (decision 150)
	}
	if nw, ok := f.narrowHeld(v, base, code, cls); ok {
		return cond, nw
	}
	if bt, ok := base.(TClass); cls.IsModule || ok && bt.C.isSubclassOf(cls) {
		// the class part is static: all the check can rule out is nil
		if isOpt(v.typ) && !isAny(base) {
			return cond, []narrowInfo{{local: v, typ: base}}
		}
		return cond, nil
	}
	typ := TClass{C: cls}
	for range cls.TypeParams {
		typ.Args = append(typ.Args, TAny{})
	}
	if bt, ok := base.(TClass); ok && !isAbstract(bt) && !cls.isSubclassOf(bt.C) {
		// a String? tested for Regexp: never one, so the branch never runs; its x is cls's zero value, which compiles
		return cond, []narrowInfo{{local: v, typ: typ, code: goZero(f.c.goType(typ))}}
	}
	if len(cls.TypeParams) > 0 {
		if cls.hashBase {
			return cond, []narrowInfo{{local: v, typ: typ, code: assertX(code, f.c.goType(typ))}}
		}
		return cond, []narrowInfo{{local: v, typ: typ, code: callOf(selX(assertX(code, cls.anyName()), "_ToAny")), view: code}}
	}
	if cls.RubyName == "String" && isAny(base) && f.c.hasSharedStrs() {
		if f.lenient() || f.looseOn() {
			return cond, []narrowInfo{{local: v, typ: TAny{}, code: code, isStr: true}} // it may be a mutable String, which a gem's append in the branch must reach (decision 618)
		}
		return cond, []narrowInfo{{local: v, typ: typ, code: rbAsCall("String", code, "String")}}
	}
	return cond, []narrowInfo{{local: v, typ: typ, code: assertX(code, f.c.goType(typ))}}
}

// narrowHeld is narrowIsA for a value only the run knows and Numeric, or a core class the program subclasses: that one stays what it is, or,
// in the prelude's own code, is the core value read out of it (decision 632).
func (f *fctx) narrowHeld(v *local, base Type, code ast.Expr, cls *Class) ([]narrowInfo, bool) {
	_, tv := base.(TVar)
	if tv {
		code = callOf(leaf("any"), code) // a Go type parameter is not an interface: a later type assertion on it would not compile
	}
	switch {
	case f.c.isNumericMod(cls) && !isOpt(v.typ) && f.numericAtRunTime(base) && !f.keepsHeld(cls):
		return []narrowInfo{{local: v, typ: TClass{C: cls}, code: code}}, true
	case !tv && !isAny(base) && !isAbstract(base):
		return nil, false
	case tv && f.keepsHeld(cls):
		return []narrowInfo{{local: v, typ: TAny{}, code: code}}, true
	case f.keepsHeld(cls):
		return nil, true
	case !tv && len(f.c.heldTypes(cls)) > 0:
		t := TClass{C: cls}
		return []narrowInfo{{local: v, typ: t, code: rbAsCall(f.c.goType(t), code, cls.RubyName)}}, true
	}
	return nil, false
}

// moduleCmp is `C < D` (<=, >, >=) on a class or module object: an ancestry test (rbModuleCmp), compiled where the
// receiver is one rather than a Module method every class object would answer through dynamic `<` (decision 255).
func (f *fctx) moduleCmp(t TClass, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if len(args) != 1 || block != nil || name != "<" && name != "<=" && name != ">" && name != ">=" {
		return expr{}, false
	}
	if t.C.metaOf == nil && t.C.RubyName != "Class" && t.C.RubyName != "Module" {
		return expr{}, false
	}
	if t.C.metaOf != nil && t.C.lookup(name) != nil && !t.C.lookup(name).M.File.isPrelude() { // a class's own `self.<`
		return expr{}, false
	}
	a := f.genExpr(args[0], nil)
	code := callOf(id("rbModuleCmp"), f.coerce(nil, recv, TAny{}), f.coerce(args[0], a, TAny{}), id(strconv.FormatBool(name[0] == '>')), id(strconv.FormatBool(len(name) == 2)))
	return expr{x: code, typ: TOpt{Elem: f.cls("Boolean")}}, true
}
