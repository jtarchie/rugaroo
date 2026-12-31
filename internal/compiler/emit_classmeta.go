package compiler

import (
	"bytes"
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// descLists is the fields of a class object's descriptor that name other class objects: its descendant classes in
// definition order, which is the order MRI's inherited hooks would see them (rugaroo's classes are all declared
// statically; only rbDescendants reads them), its ancestors, and a class's direct subclasses and superclass.
func (c *Compiler) descLists(desc *Class) []ast.Expr {
	var subs []ast.Expr
	for _, k := range c.classList {
		if k != desc && !k.IsModule && k.metaOf == nil && k.meta != nil && k.isSubclassOf(desc) {
			subs = append(subs, classObj(k))
		}
	}
	fields := []ast.Expr{descList("descDescendants", "any", subs)}
	var anc []ast.Expr
	viaPrepend := map[*Class]bool{} // M's own modules come with it, before the class, and are not listed again (decision 444)
	for _, k := range fullAncestors(desc) {
		for i := len(k.prepended) - 1; i >= 0; i-- { // `prepend M` puts M before the class (decision 199)
			for _, m := range fullAncestors(k.prepended[i]) {
				if m.meta != nil && !viaPrepend[m] {
					anc = append(anc, classObj(m))
				}
				viaPrepend[m] = true
			}
		}
		if viaPrepend[k] {
			continue
		}
		if k.meta != nil && (!k.hidden || k == desc) {
			anc = append(anc, classObj(k))
		}
	}
	var latent []ast.Expr // run-time includes boot saw: listed once this object's include call ran (decision 331)
	for k := desc; k != nil && !k.IsModule; k = k.Super {
		for _, inc := range k.Includes {
			if inc.latent && inc.Mod != nil && inc.Mod.meta != nil {
				latent = append(latent, classObj(inc.Mod))
			}
		}
	}
	fields = append(fields, descList("descLatent", "any", latent), descList("descAncestors", "any", anc))
	if desc.IsModule {
		return fields
	}
	// Class#subclasses: the direct ones, newest first as MRI lists them
	var direct []ast.Expr
	for _, k := range slices.Backward(c.classList) {
		if k.Super == desc && k.metaOf == nil && k.meta != nil {
			direct = append(direct, classObj(k))
		}
	}
	fields = append(fields, descList("descSubclasses", "any", direct))
	if desc.Super != nil && desc.Super.meta != nil {
		fields = append(fields, &ast.KeyValueExpr{Key: id("descSuperclass"), Value: classObj(desc.Super)})
	}
	return fields
}

// classObj is a class object as a descriptor names it: the address of its value, which is classVar's value.
func classObj(cls *Class) ast.Expr {
	return &ast.UnaryExpr{Op: token.AND, X: ast.NewIdent(classVar(cls) + "Obj")}
}

// descList is one slice field of a descriptor literal, or nil for an empty one (the zero value reads the same).
func descList(field, elem string, items []ast.Expr) ast.Expr {
	if len(items) == 0 {
		return nil
	}
	return &ast.KeyValueExpr{Key: id(field), Value: &ast.CompositeLit{Type: &ast.ArrayType{Elt: id(elem)}, Elts: items}}
}

// methodEntry is one rbConst of a method table: {"name", nil, inherited}.
func methodEntry(name string, inherited bool) ast.Expr {
	return &ast.CompositeLit{Elts: xs(strLit(name), id("nil"), id(strconv.FormatBool(inherited)))}
}

// fullAncestors is Module#ancestors: k, its modules (last included first,
// each with its own), then its superclass's, through Object, Kernel and
// BasicObject. A module already above keeps that place only, as MRI skips
// re-including it.
func fullAncestors(k *Class) []*Class {
	var all []*Class
	var walk func(k *Class)
	walk = func(k *Class) {
		all = append(all, k)
		for i := len(k.Includes) - 1; i >= 0; i-- {
			if m := k.Includes[i].Mod; m != nil {
				walk(m)
			}
		}
		if k.numericOf != nil { // Numeric, an Object with hidden defaults to Go (decision 632)
			walk(k.numericOf)
		}
		if k.Super != nil && !k.IsModule {
			walk(k.Super)
		}
	}
	walk(k)
	out := make([]*Class, 0, len(all))
	for i, x := range all {
		if !slices.Contains(all[i+1:], x) {
			out = append(out, x)
		}
	}
	return out
}

// descMethodTables is the method-name fields of a class object's descriptor. descMethods is the names of its public
// instance methods, its ancestors' included (decision 77): Object, Kernel and BasicObject are left out; MRI lists
// theirs too. Module#public_instance_methods, instance_methods and method_defined? select it (the last two
// also descProtectedMethods), so the pruner drops the tables from programs that
// don't reflect. descPrivateMethods and descProtectedMethods are its private and protected halves (decisions 181,
// 331: liquid's Strainer.add_filter asks both).
func (c *Compiler) descMethodTables(cls, desc *Class) []ast.Expr {
	fields := c.descSingletonTables(cls, desc)
	if desc == nil {
		return fields
	}
	var pub []ast.Expr
	seen := map[string]bool{}
	for _, k := range desc.ancestors() {
		for _, m := range k.reflected() {
			if seen[m.Name] || m.Name == "initialize" || strings.HasPrefix(m.Name, "__") {
				continue
			}
			if m.Private || m.Protected {
				seen[m.Name] = true // a private or protected redefinition hides an ancestor's public one
				continue
			}
			if desc.RubyName == "Kernel" && kernelModuleNames[m.Name] {
				seen[m.Name] = true // a module function is private on Kernel, as MRI's
				continue
			}
			if desc.specChild && k != desc && strings.HasPrefix(m.Name, "test_") {
				continue // a nested describe runs only its own tests: MRI undefines the rest (nuke_test_methods!)
			}
			seen[m.Name] = true
			pub = append(pub, methodEntry(m.Name, k != desc))
		}
	}
	var privExtra []string
	if desc.RubyName == "Kernel" { // the module functions and hooks MRI defines on Kernel, compiled inline or not reached here
		pub = kernelExtra(pub, seen, "eql? respond_to? frozen? then yield_self")
		privExtra = append(slices.Sorted(maps.Keys(kernelModuleNames)), "initialize_clone", "initialize_dup", "respond_to_missing?")
	}
	return append(fields, descList("descMethods", "rbConst", pub),
		descVisibility(desc, "descPrivateMethods", func(m *Method) bool { return m.Private }, privExtra...),
		descVisibility(desc, "descProtectedMethods", func(m *Method) bool { return m.Protected && !m.Private }))
}

// kernelExtra appends each of names not yet seen, as an own method of Kernel.
func kernelExtra(out []ast.Expr, seen map[string]bool, names string) []ast.Expr {
	for _, n := range strings.Fields(names) {
		if !seen[n] {
			seen[n] = true
			out = append(out, methodEntry(n, false))
		}
	}
	return out
}

// descSingletonTables lists a class object's own public methods (`def self.x`), and Kernel's module functions
// (each Kernel method is callable as `Kernel.x`), for Module#singleton_methods and public_methods(false) (decision 181).
func (c *Compiler) descSingletonTables(cls, desc *Class) []ast.Expr {
	var pub, priv []ast.Expr
	seen := map[string]bool{}
	add := func(ms []*Method, private bool) {
		for _, m := range ms {
			if (m.Private && !private) || m.Node == nil || m.Name == "initialize" || strings.HasPrefix(m.Name, "__") || seen[m.Name] { // m.Node nil: generated (`new`, `name`)
				continue
			}
			seen[m.Name] = true
			pub = append(pub, methodEntry(m.Name, false))
		}
	}
	add(cls.MethodList, false)
	if desc != nil && desc.RubyName == "Kernel" {
		add(desc.MethodList, true)
		pub = kernelExtra(pub, seen, strings.Join(slices.Sorted(maps.Keys(kernelModuleNames)), " "))
	}
	// its private ones (`private_class_method :new`), for a class object's private_methods (matrix's specs, decision 416)
	for _, m := range cls.MethodList {
		if m.Private && m.Name != "initialize" && !strings.HasPrefix(m.Name, "__") {
			priv = append(priv, methodEntry(m.Name, false))
		}
	}
	return []ast.Expr{descList("descSingletonMethods", "rbConst", pub), descList("descPrivateSingletonMethods", "rbConst", priv)}
}

func descVisibility(desc *Class, field string, has func(*Method) bool, extra ...string) ast.Expr {
	var out []ast.Expr
	seen := map[string]bool{}
	listed := map[string]bool{} // an extra name is listed even where a public prelude def of it was seen
	for _, k := range desc.ancestors() {
		for _, m := range k.reflected() {
			if seen[m.Name] {
				continue
			}
			seen[m.Name] = true // a redefinition hides an ancestor's of another visibility
			if has(m) && m.Name != "initialize" && !strings.HasPrefix(m.Name, "__") {
				out = append(out, methodEntry(m.Name, k != desc))
				listed[m.Name] = listed[m.Name] || k == desc
			}
		}
	}
	for _, n := range extra {
		if !listed[n] {
			listed[n] = true
			out = append(out, methodEntry(n, false))
		}
	}
	return descList(field, "rbConst", out)
}

// emitClassMeta gives every Go type that holds a Ruby value its class ID,
// and the program the tables they index: names, and ancestors (the class,
// its superclasses, and every module they include). Class names, is_a? on a
// class value and Module#=== read these instead of reflect (decision 82).
// Each piece is kept only where selected (decision 49).
func (c *Compiler) emitClassMeta() {
	cid := func(name string) int { return c.classID(c.classes[name]) }
	itoa := func(n int) ast.Expr { return intLit(strconv.Itoa(n)) }
	c.decl(constGroup([]string{"rbNilClassID", "rbProcClassID"}, xs(itoa(cid("NilClass")), itoa(cid("Proc")))), false, "")
	names := make([]ast.Expr, 0, len(c.classList))
	ancestry := make([]ast.Expr, 0, len(c.classList))
	refs := make([]ast.Expr, 0, len(c.classList))
	kernelInspect := make([]ast.Expr, 0, len(c.classList))
	for _, cls := range c.classList {
		e := cls.lookup("inspect") // Kernel's: an object's inspect carries a container's rbSeen into its ivars
		kernelInspect = append(kernelInspect, id(strconv.FormatBool((cls.isStruct() || cls.RubyName == "Object") && !cls.IsModule && e != nil && e.Owner == c.classes["Kernel"])))
		names = append(names, strLit(cls.displayName()))
		var ids []ast.Expr
		for _, k := range c.classList {
			if !k.universal && (cls.isSubclassOf(k) || numericUser(cls, k)) {
				ids = append(ids, itoa(c.classID(k)))
			}
		}
		ancestry = append(ancestry, &ast.CompositeLit{Elts: ids})
		refs = append(refs, id(strconv.FormatBool(c.emitClassID(cls))))
	}
	c.decl(varDeclOf("rbClassNames", nil, tableLit("string", names)), true, "")
	c.decl(varDeclOf("rbAncestry", nil, tableLit("[]int", ancestry)), true, "")
	// a table, not a marker method: a _Ref() on every pointer class was 11k of the test programs' functions (decision 89)
	c.decl(varDeclOf("rbClassRefs", nil, tableLit("bool", refs)), true, "")
	c.decl(varDeclOf("rbKernelInspect", nil, tableLit("bool", kernelInspect)), true, "")
	var arms []ast.Stmt // a generic instance is its template to Ruby (decision 308)
	for _, cls := range c.classList {
		if len(cls.instances) > 0 {
			ids := make([]ast.Expr, len(cls.instances))
			for i, inst := range cls.instances {
				ids[i] = itoa(c.classID(inst))
			}
			arms = append(arms, caseOf(ids, retX(itoa(c.classID(cls)))))
		}
	}
	arms = append(arms, &notedStmt{Stmt: caseOf(nil, retX(id("id"))), note: "// gocritic rejects the one-case switch"})
	c.decl(c.funcOf("", "rbRubyClassID", "", "id int", "int", &ast.SwitchStmt{Tag: id("id"), Body: &ast.BlockStmt{List: arms}}), false, "")
	array := c.classID(c.classes["Array"])
	for n := 2; n <= maxTuple; n++ { // every arity, as emitTuples
		tps := make([]string, n)
		for i := range n {
			tps[i] = fmt.Sprintf("T%d", i)
		}
		c.decl(c.funcOf(fmt.Sprintf("(Tuple%d[%s])", n, strings.Join(tps, ", ")), "_ClassID", "", "", "int", retX(itoa(array))), true, "")
	}
}

// emitProcTables emits rbIsProc and rbDyn_procCall last, once kept code has stopped growing: their cases are the Proc types kept code makes (decision 431). Func types carry no methods, so a type switch lists them.
func (c *Compiler) emitProcTables() {
	if procs := c.keptProcs(); len(procs) > 0 {
		arms := make([]ast.Stmt, 0, len(procs)+1)
		for _, p := range procs { // one case each, so the pruner can drop the unused (decision 49)
			arms = append(arms, caseOf(typesX(p), retX(id("true"))))
		}
		arms = append(arms, &notedStmt{Stmt: caseOf(nil, retX(id("false"))), note: "// gocritic rejects the one-case switch pruning can leave"})
		c.decl(c.funcOf("", "rbIsProc", "", "a any", "bool", typeSwitch("", id("a"), arms...)), false, "")
		mark := ast.Expr(id("p"))
		if slices.ContainsFunc(procs, func(p string) bool { return c.procKinds[p] == kindProc|kindLambda }) {
			mark = goCall("rbMarkProc", "", id("p"))
		}
		c.decl(c.funcOf("", "rbProcLit", "[F any]", "p *F", "*F", retX(mark)), false, "")
		c.emitDynProcCall(procs)
		return
	}
	c.decl(c.funcOf("", "rbIsProc", "", "a any", "bool", retX(id("false"))), false, "")
	c.emitDynProcCall(nil)
}

// keptProcs is rbIsProc's cases: rendered Proc types whose shape kept code writes, since no other *func value can exist (decision 431).
func (c *Compiler) keptProcs() []string {
	var out []string
	for _, p := range slices.Sorted(maps.Keys(c.procTypes)) {
		s, ok := c.procShapes[p]
		if !ok {
			s = p
			e, err := goparser.ParseExpr(p)
			if err == nil {
				if st, ok := e.(*ast.StarExpr); ok {
					if ft, ok := st.X.(*ast.FuncType); ok {
						s = funcShape(ft)
					}
				}
			}
			c.procShapes[p] = s
		}
		if c.keptView == nil || c.keptView.keptFunc(s) {
			out = append(out, p)
		}
	}
	return out
}

// emitDynProcCall emits rbDyn_procCall: call on a Proc held untyped, switching over the program's Proc types (amends decision 47).
func (c *Compiler) emitDynProcCall(procs []string) {
	p, args, tru := id("p"), id("args"), id("true")
	popBlock := func(blk ast.Expr, tok token.Token) ast.Stmt {
		return &ast.AssignStmt{Lhs: []ast.Expr{blk, args}, Tok: tok, Rhs: []ast.Expr{goCall("rbPopBlock", "", args)}}
	}
	var popArm []ast.Stmt
	if !c.procBlocks { // in each arm, since pruning can leave none to read args
		popArm = []ast.Stmt{popBlock(id("_"), token.ASSIGN)}
	}
	var arms []ast.Stmt
	for _, ps := range procs {
		t := c.procFuncs[ps]
		fn := &ast.ParenExpr{X: &ast.StarExpr{X: p}}
		if t.Self == nil && t.Rest && len(t.Params) == 1 && isAny(t.Params[0]) && isAny(t.Ret) { // a gem's (*untyped) block (decision 250)
			arms = append(arms, caseOf(typesX(ps), append(slices.Clone(popArm), retX(spreadCall(fn, args), tru))...))
			continue
		}
		if t.Self != nil || slices.ContainsFunc(t.Params, isVoid) || t.Rest && len(t.Params) == 0 {
			continue
		}
		fixed := len(t.Params)
		if t.Rest {
			fixed--
		}
		cargs := make([]ast.Expr, fixed)
		for i, pt := range t.Params[:fixed] {
			cargs[i] = c.dynArg(pt, i)
		}
		least, most := fixed, fixed
		if n, ok := c.procMinArity[ps]; ok { // a gem lambda's optional params, nil when not given (decision 416)
			least = n
		}
		var call ast.Expr = callOf(fn, cargs...)
		if t.Rest { // -> s, *args { } (net-ftp's fixture handlers, decision 416): the rest after the fixed ones
			et := t.Params[fixed]
			call = spreadCall(fn, append(cargs, goCall("rbRest", "["+c.goType(et)+"]", args, intLit(strconv.Itoa(fixed)), strLit(et.String())))...)
			most = -1
		}
		if _, nested := t.Ret.(TFunc); nested && c.procCurried[ps] { // ponytail: a plain lambda of the same Go type takes several too
			given := goCall("len", "", args)
			arms = append(arms, caseOf(typesX(ps), append(slices.Clone(popArm), ifThen(nil, binX(given, token.EQL, intLit("0")), retX(p, tru)),
				ifThen(nil, binX(given, token.EQL, intLit("1")), retX(call, tru)),
				retX(goCall("rbDyn_procCall", "", call, &ast.SliceExpr{X: args, Low: intLit("1")})))...))
			continue
		}
		body := []ast.Stmt{exprS(goCall("rbArity", "", goCall("len", "", args), intLit(strconv.Itoa(least)), intLit(strconv.Itoa(most))))}
		loose := []ast.Stmt{assign(xs(args), goCall("rbProcArgs", "", args, intLit(strconv.Itoa(fixed)), id(strconv.FormatBool(t.Rest))))}
		if len(t.Params) == 0 { // no name to fill: what is given is not read
			loose = nil
		}
		switch isLoose := goCall("rbIsLooseProc", "", p); c.procKinds[ps] {
		case kindLambda:
		case kindProc: // no lambda: a lone Array spreads, extra values go, missing ones are nil
			body = loose
		case kindProc | kindLambda:
			if loose == nil {
				body = []ast.Stmt{ifThen(nil, &ast.UnaryExpr{Op: token.NOT, X: isLoose}, body...)}
				break
			}
			body = []ast.Stmt{&ast.IfStmt{Cond: isLoose, Body: &ast.BlockStmt{List: loose}, Else: &ast.BlockStmt{List: body}}}
		}
		if len(body) > 0 { // else nothing here reads args
			body = append(slices.Clone(popArm), body...)
		}
		switch {
		case isVoid(t.Ret):
			body = append(body, exprS(call), retX(id("nil"), tru))
		case isOpt(t.Ret):
			body = append(body, retX(c.optAny(call, t.Ret), tru))
		default:
			body = append(body, retX(call, tru))
		}
		arms = append(arms, caseOf(typesX(ps), body...))
	}
	arms = append(arms, &notedStmt{Stmt: caseOf(nil, retX(id("nil"), id("false"))), note: "// gocritic rejects the one-case switch pruning can leave"})
	// the call's block, last in args, is no positional argument; a proc written with `&blk` takes it (decision 609)
	body := make([]ast.Stmt, 0, 3)
	if c.procBlocks {
		body = append(body, popBlock(id("blk"), token.DEFINE), &ast.DeferStmt{Call: callOf(callOf(id("rbProcBlockPass"), id("blk")))})
	}
	c.decl(c.funcOf("", "rbDyn_procCall", "", "recv any, args []any", "(any, bool)", append(body, typeSwitch("p", id("recv"), arms...))...), false, "")
}

// emitClassID emits cls's _ClassID and reports whether its values are pointers, whose address is their identity (rbClassRefs: #inspect, object_id).
func (c *Compiler) emitClassID(cls *Class) bool {
	itoa := func(n int) ast.Expr { return intLit(strconv.Itoa(n)) }
	if cls.universal && !cls.IsModule { // Object.new, BasicObject.new and main: heap objects of their own (#56)
		c.decl(c.funcOf("(*"+cls.Name+")", "_ClassID", "", "", "int", retX(itoa(c.classID(cls)))), true, "")
		dup := id("dup")
		body := []ast.Stmt{define(xs(dup), &ast.StarExpr{X: id("self")})}
		if c.objectFlagged(cls) {
			body = append(body, unfrozen(dup))
		}
		c.decl(c.funcOf("(self *"+cls.Name+")", "_Dup", "", "", "any", append(body, retX(addr(dup)))...), true, "")
		return true
	}
	if cls.IsModule || cls.universal || cls.GoType == "" && !cls.isStruct() {
		return false
	}
	recv := c.recvType(cls)
	if cls == c.classes["Boolean"] { // a metaclass shares its class's RubyName, so compare the class itself
		c.decl(c.funcOf("(self Boolean)", "_ClassID", "", "", "int", ifThen(nil, id("self"), retX(itoa(c.classID(c.classes["TrueClass"])))), retX(itoa(c.classID(c.classes["FalseClass"])))), false, "")
		return false
	}
	c.decl(c.funcOf("(self "+recv+")", "_ClassID", "", "", "int", retX(itoa(c.classID(c.shownClass(cls))))), true, "")
	return strings.HasPrefix(recv, "*")
}

// shownClass is the class cls's values answer as (`# @shown_as`, decision 576): Enumerator::Pending's values are
// Enumerators to class, is_a? and instance_of?, while calls still resolve on cls, which defines only what it can do.
func (c *Compiler) shownClass(cls *Class) *Class {
	if cls.shownAs == "" {
		return cls
	}
	if k := c.classes[cls.shownAs]; k != nil {
		return k
	}
	return cls
}

// classID is cls's index in the class list: its ID in the generated tables.
func (c *Compiler) classID(cls *Class) int {
	if cls == nil {
		return -1
	}
	if c.classIDs == nil {
		c.classIDs = make(map[*Class]int, len(c.classList))
		for i, k := range c.classList {
			c.classIDs[k] = i
		}
	}
	return c.classIDs[cls]
}

// noteArgBoxes records a T? box for each concrete type argument: generic code may hold E? (*E) of it.
func (c *Compiler) noteArgBoxes(args []Type) {
	if c.quietTypes {
		return
	}
	for _, a := range args {
		var vars []string
		if freeVars(a, &vars); len(vars) > 0 {
			continue
		}
		switch a.(type) {
		case TStrBuf:
			c.argBoxes["**StrBuf"] = true // opened to its snapshot by rbUnbox
			continue
		case TFunc, TAny, TVoid, TUnion: // a union is any: E? of it is a member set, not a box (decision 150)
			continue
		case TClass, TNil, TOpt, TTuple, TVar: // a concrete argument type: boxed below (nil is skipped there)
		}
		if isNil(a) {
			continue
		}
		c.argBoxes["*"+c.goType(a)] = isOpt(a)
	}
}

// frozenField is the root struct's Kernel#freeze flag: lowercase with a trailing `_`, never an ivar's Go name.
const frozenField = "frozen_"

// namesFreeze reports whether user or gem code names freeze, or make_shareable, at all: a program that does not freezes nothing.
func (c *Compiler) namesFreeze() bool {
	return c.freezeNameMemo.get(func() bool {
		return slices.ContainsFunc(c.allCode(), func(uf *File) bool { // a quick no: freezables looks at the calls
			return bytes.Contains(uf.Src, []byte("freeze")) || bytes.Contains(uf.Src, []byte("make_shareable"))
		})
	})
}

// carriesFrozen reports whether cls is a root struct class holding the freeze flag (rootFields): a call of the program may freeze an instance of it or of a subclass (decision 221).
func (c *Compiler) carriesFrozen(cls *Class) bool {
	return (c.freezables().has(cls) || cls == c.classes["Data"] && c.dataFreeze()) && cls.isStruct() && !cls.universal && !cls.IsModule && !cls.byValue && !cls.hashBase &&
		(cls.Super == nil || cls.Super.universal) && len(cls.TypeParams) == 0
}

// emitFrozenFlag emits rbObjFrozenFlag: the frozen flag of a struct object, through the _FrozenFlag its root class
// declares and every subclass gets by embedding it, or nil for anything else, which Kernel#freeze leaves as it is.
func (c *Compiler) emitFrozenFlag() {
	var body []ast.Stmt
	if c.freezables().all || len(c.freezables().set) > 0 || c.dataFreeze() {
		v, ok := id("v"), id("ok")
		body = append(body, ifThen(define(xs(v, ok), &ast.TypeAssertExpr{X: id("a"), Type: goExpr("interface{ _FrozenFlag() *bool }")}), ok, retX(methodCall(v, "_FrozenFlag"))))
	}
	c.decl(c.funcOf("", "rbObjFrozenFlag", "", "a any", "*bool", append(body, retX(id("nil")))...), false, "")
}

// emitModIsA emits rbHasIsA_Mod for each module runtimeModuleIsA tested an untyped value against: a class-ID switch
// over the classes that include it (decision 228).
func (c *Compiler) emitModIsA() {
	for _, mod := range c.classList {
		if !c.modIsA[mod] {
			continue
		}
		var classes []*Class
		for _, k := range c.classList {
			if !k.IsModule && !k.universal && slices.Contains(k.allAncestors(), mod) {
				classes = append(classes, k)
			}
		}
		c.emitMarkers("IsA_"+mod.Name, classes)
	}
}
