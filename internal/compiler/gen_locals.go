package compiler

import (
	"fmt"
	"go/ast"
	"maps"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// hoistLocals declares, at the top of a Ruby scope's Go body, the locals
// of that scope that sameScopeLocal found outside their Go block: a block's
// are fresh for each call, as in Ruby.
func (f *fctx) hoistLocals(scope int) {
	if f.pass != 2 {
		return
	}
	if scope == methodScope {
		for _, name := range slices.Sorted(maps.Keys(f.ivarBufs)) {
			f.varDecl(ivarBuf(name), "[]byte", nil)
		}
	}
	for _, li := range sortedLocals(f.locals) {
		if li.scope == scope && li.appended && !isOutBuf(f.appendBufRef(li.name)) { // an out parameter appends through its caller's buffer
			f.varDecl(appendBuf(li.name), "[]byte", nil)
			if li.plusBuf {
				f.discardStmt(goIdentOr(appendBuf(li.name)))
			}
		}
		if li.scope != scope || !li.hoist || li.noHoist || li.typ == nil {
			continue
		}
		f.varDecl(goLocalName(li.name), f.c.goType(li.typ), nil)           // one only ever nil is an any: its assignments expect a declaration (decision 244)
		if (f.lenient() || isNil(li.typ)) && goLocalName(li.name) != "_" { // a gem arm that does not compile (decision 244) may have been its only reader; a nil one is read as nil itself
			f.discardStmt(goIdentOr(goLocalName(li.name)))
		}
	}
}

// isOutBuf reports whether ref, an appendBufRef, is an out parameter's buffer (p.b).
func isOutBuf(ref ast.Expr) bool {
	s, ok := ref.(*ast.SelectorExpr)
	return ok && s.Sel.Name == "b"
}

func (f *fctx) declareLocal(name string, typ Type) *local {
	key := f.localKey(name)
	info := f.locals[key]
	if info == nil {
		info = &localInfo{declBlock: f.block, declRuby: f.rbScope, typ: typ}
		f.locals[key] = info
	}
	if dv := f.declVersion; dv != nil && dv.key == key {
		info.ver = dv
	}
	if info.declPass != f.pass || !isAncestorBlock(info.declRuby, f.rbScope) {
		// or the Ruby scope it was declared in is not this one's ancestor: its block is being generated again in another
		// Go scope (a condition compiled twice, an arm per receiver class), and the reads that follow are this copy's
		// (rubocop-ast's nested any-order matchers; decision 444)
		info.declPass = f.pass
		info.declBlock, info.declRuby = f.block, f.rbScope
	}
	if !f.declBin && f.pass < 2 { // a block param, rescue var or other binding: not known binary (decision 352)
		info.text = true
	}
	if info.noHoist {
		// block params are fresh per block; never share analysis
		info.declBlock = f.block
		info.typ = typ
		info.hoist = false
	} else if f.pass < 2 && info.typ != nil && !info.annotated {
		if j, ok := join(info.typ, typ); ok {
			info.typ = j
		}
	}
	goName := goLocalName(key.name) // a version's own name (decision 507)
	if f.pass == 2 && info.typ != nil {
		typ = info.typ
	}
	v := &local{name: name, goName: goName, typ: typ, info: info}
	f.scope.vars[name] = v
	return v
}

func (f *fctx) noteUnused(v *local) {
	info := v.owner()
	// `|_, v|`: Go's blank needs no use. A gem's read may sit in a branch that raises instead (decision 252): used too.
	// A local only ever nil is read as the literal nil (genLocalRead), so nothing else may name it.
	if f.pass == 2 && info != nil && (info.reads == 0 || f.lenient() || isNil(v.typ)) && v.goName != "_" {
		f.discardStmt(goIdentOr(v.goName))
	}
}

func (f *fctx) readLocal(n *parser.LocalVariableReadNode) *local {
	v := f.visibleLocal(n.Name)
	if v == nil {
		v = f.sameScopeLocal(n.Name)
	}
	if v == nil && f.m != nil && n.Name == f.m.BlockParam {
		f.errorf(n, "the block parameter &%s can only be called (%s.call) or passed on (&%s)", n.Name, n.Name, n.Name)
	}
	if v == nil {
		f.errorf(n, "undefined local %s", n.Name)
	}
	info := f.localInfo(n.Name)
	if info != nil {
		info.reads++
		if !isAncestorBlock(info.declBlock, f.block) {
			info.hoist = true
		}
	}
	return v
}

// assignLocal emits `x := v` / `x = v` and returns the local.
// gemVoidValue is a gem's void value as an assignment's: `last_value = yield x` into a block the gem's sig says is void
// (prime's each) runs the call and assigns nil (decisions 119, 410).
func (f *fctx) gemVoidValue(val expr) expr {
	if isVoid(val.typ) && !isNil(val.typ) && f.lenient() {
		return f.voidAsNil(val)
	}
	return val
}

// noteLoopWrite records a write of type t to what key names, for the loop reNarrowLoop is probing.
func (f *fctx) noteLoopWrite(key string, t Type) {
	if ws, ok := f.loopWrites[key]; ok {
		f.loopWrites[key] = append(ws, t)
	}
}

// narrowGemResult is `g = f.then { ... } #: Promises::Future`, where the gem's method was inferred to answer a superclass of
// it: only the gem's author could say more, so the annotation is checked when it runs, as on an untyped value (decision 664).
func (f *fctx) narrowGemResult(n parser.Node, val expr, ann Type) expr {
	from, to := classOf(val.typ), classOf(ann)
	if from == nil || to == nil || isOpt(val.typ) || from == to || !from.isStruct() || from.File == nil || !f.c.gemFile(from.File) || !to.isSubclassOf(from) {
		return val
	}
	return withNode(f.coerce(n, withNode(f.coerce(n, val, TAny{}), TAny{}), ann), ann)
}

func (f *fctx) assignLocal(n parser.Node, name string, val expr, annotated Type) expr {
	val = notKnownYet(val) // it widens nothing this round
	val = f.gemVoidValue(val)
	if annotated == nil && f.wideRefined[f.localKey(name)] {
		val = f.wideValue(n, name, val)
	}
	existing := f.visibleLocal(name)
	if existing == nil {
		existing = f.sameScopeLocal(name)
	}
	info := f.localInfo(name)
	annotated = f.promotedType(name, val, annotated)
	val = f.narrowGemResult(n, val, annotated)
	var typ Type
	switch {
	case annotated != nil:
		typ = annotated
	case existing != nil && existing.base == nil:
		typ = existing.typ
	default:
		typ = val.typ
		if isNil(typ) && info != nil && info.typ != nil {
			typ = info.typ
		}
	}
	narrowed := existing != nil && existing.base != nil
	f.noteLoopWrite(name, val.typ)
	if e, ok := f.rebindOrView(n, name, info, existing, val, annotated); ok {
		return e
	}
	if narrowed {
		existing = existing.base
	}
	if isNil(typ) && f.pass == 2 && f.lenient() {
		typ = TAny{} // gem code: a local only ever nil is untyped (decision 183)
	}
	if isNil(typ) && f.pass == 2 { // a local only ever nil is a NilClass, its calls nil's own (decision 361)
		typ = f.cls("NilClass")
	}
	if existing == nil {
		f.noteAnyOrigin(n, name, val)
		return f.declareAssign(n, name, typ, val, annotated)
	}
	if e, ok := f.rebindFuncLocal(name, existing, val, annotated); ok {
		return e
	}
	f.noteAnyOrigin(n, name, val)
	f.widenParam(name, info, existing, val)
	if info != nil {
		f.noteReassign(n, name, info, existing, val)
	}
	target := existing.typ
	if isNil(target) && f.pass == 2 && !isNil(val.typ) && !isVoid(val.typ) { // its reads are the literal nil (genLocalRead)
		f.errorf(n, "%s is typed as only ever nil and is given %s here; annotate its first assignment (`#: T?`)", name, val.typ)
	}
	if f.pass < 2 && info != nil && !info.annotated && (!isOpt(val.typ) && !isOpt(info.typ) || isNil(target)) {
		target = info.typ // the join so far: `x = B.new; x = C.new` makes x their common superclass, decided by pass 2; a T? into a T local stays an error (decision 20)
	}
	f.assignTo(goExpr(existing.goName), f.coerce(n, val, target))
	if narrowed {
		f.unnarrow(name)
		if isOpt(existing.typ) && typeEq(stripOpt(existing.typ), val.typ) { // a T? local given a T stays narrowed
			f.applyNarrow([]narrowInfo{{local: existing, typ: stripOpt(existing.typ)}})
			return withDeref(goExpr(existing.goName), existing.typ, expr{typ: stripOpt(existing.typ), stmt: true, done: true})
		}
	}
	if e, ok := f.narrowLeafAssign(existing, val, narrowed); ok {
		return e
	}
	if e, ok := f.narrowAssign(existing, val); ok {
		return e
	}
	return f.narrowSet(existing, val)
}

// rebindFuncLocal: a gem rebinds its block parameter to what the block's call returned (`task = ScheduledTask.execute(&task)`):
// a new Go variable of the value's type takes the name from here on.
func (f *fctx) rebindFuncLocal(name string, existing *local, val expr, annotated Type) (expr, bool) {
	if !f.lenient() || f.pass != 2 || annotated != nil || existing.base != nil || isNil(val.typ) || isAny(val.typ) || isNilIdent(val.x) || isFuncOrOptFunc(val.typ) || !isFuncOrOptFunc(existing.typ) {
		return expr{}, false
	}
	v := &local{name: name, goName: f.newTmp(), typ: val.typ, info: existing.info}
	f.scope.vars[name] = v
	f.define(goExpr(v.goName), nodeOf(val))
	f.discardStmt(goIdentOr(v.goName))
	return expr{x: goExpr(v.goName), typ: v.typ, stmt: true, done: true}, true
}

// rebindOrView: a write that starts a new version of the local (decision 507), else one into a narrowAssign view.
func (f *fctx) rebindOrView(n parser.Node, name string, info *localInfo, existing *local, val expr, annotated Type) (expr, bool) {
	if e, ok := f.rebindLocal(n, name, existing, val, annotated); ok {
		return e, true
	}
	return f.reassignView(n, name, info, existing, val, annotated)
}

// reassignView writes a narrowAssign view's class again: the view stays, its var takes the value too (decision 283).
func (f *fctx) reassignView(n parser.Node, name string, info *localInfo, view *local, val expr, annotated Type) (expr, bool) {
	if view == nil || view.base == nil || !view.assigned || !typeEq(view.typ, val.typ) || annotated != nil {
		return expr{}, false
	}
	if info != nil {
		f.noteReassign(n, name, info, view.base, val)
	}
	f.assignTo(goExpr(view.goName), f.coerce(n, val, view.typ))
	f.assignTo(goExpr(view.base.goName), f.coerce(n, expr{x: goExpr(view.goName), typ: view.typ}, view.base.typ))
	f.discardStmt(goIdentOr(view.base.goName)) // later reads may all go through the view
	return expr{x: goExpr(view.goName), typ: view.typ, stmt: true, done: true}, true
}

// narrowLeafAssign: a leaf class's C? local (a nil-able *C, decision 360) given a C is not nil until its next write, so
// calls on it need no NoMethodError guard (decision 371). Not when a block writes it, as for narrowAssign.
func (f *fctx) narrowLeafAssign(v *local, val expr, narrowed bool) (expr, bool) {
	if narrowed || !leafOpt(v.typ) || !typeEq(stripOpt(v.typ), val.typ) || f.m == nil || f.m.Node == nil || f.c.blockWritesLocal(f.m.Node.Body, v.name, f.isParam(v.name)) {
		return expr{}, false
	}
	f.applyNarrow([]narrowInfo{{local: v, typ: val.typ}})
	return expr{x: goExpr(v.goName), typ: val.typ, stmt: true, done: true}, true
}

// narrowAssign: `x = v` into a union local, v of one class that fits it, leaves x that class until its next write
// or the end of the scope (`src = Pathname(src)` with src: String | Pathname, then `src.dirname`), one Go assertion
// here instead of a type switch or a dynamic call at each use (decision 283). Not when a block or lambda writes x,
// which would leave the view stale.
func (f *fctx) narrowAssign(v *local, val expr) (expr, bool) {
	u, ok := v.typ.(TUnion)
	if !ok || isAny(val.typ) || isNil(val.typ) || isUnion(val.typ) || isOpt(val.typ) || !fitsValue(val, u) {
		return expr{}, false
	}
	if _, cls := val.typ.(TClass); !cls || f.m == nil || f.m.Node == nil || writtenInBlock(f.m.Node.Body, v.name, false) {
		return expr{}, false
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), &ast.TypeAssertExpr{X: goExpr(v.goName), Type: f.c.goTypeX(val.typ)})
	f.discardStmt(goIdentOr(tmp))
	f.applyNarrow([]narrowInfo{{local: v, typ: val.typ, code: goExpr(tmp), assigned: true}})
	return expr{x: goExpr(tmp), typ: val.typ, stmt: true, done: true}, true
}

// blockWritesLocal is writtenInBlock for the scope's own local name: a block before name's first assignment outside
// blocks (or its parameter) writes a block-local of its own, by Ruby's scoping, so only later blocks count.
func (c *Compiler) blockWritesLocal(body parser.Node, name string, param bool) bool {
	k := blockWriteKey{body, name, param}
	if r, ok := c.blockWrites[k]; ok {
		return r
	}
	if c.blockWrites == nil {
		c.blockWrites = map[blockWriteKey]bool{}
	}
	r := blockWritesLocal(body, name, param)
	c.blockWrites[k] = r // the Ragel lexer's one method asked once per call in it: 30% of the parser gem's compile
	return r
}

type blockWriteKey struct {
	body  parser.Node
	name  string
	param bool
}

func blockWritesLocal(body parser.Node, name string, param bool) bool {
	first := -1
	if param {
		first = 0
	} else {
		walkNode(body, func(x parser.Node) (bool, bool) {
			switch x.(type) {
			case *parser.BlockNode, *parser.LambdaNode, *parser.DefNode:
				return false, false
			}
			if at := x.GetLocation().StartOffset; writtenLocal(x) == name && (first < 0 || at < first) {
				first = at
			}
			return false, true
		})
	}
	if first < 0 {
		return writtenInBlock(body, name, false)
	}
	return walkNode(body, func(x parser.Node) (bool, bool) {
		switch x.(type) {
		case *parser.DefNode:
			return false, false
		case *parser.BlockNode, *parser.LambdaNode:
			return x.GetLocation().StartOffset > first && writtenInBlock(x, name, false), false
		}
		return false, true
	})
}

// isParam reports whether name is a parameter of the method being generated.
func (f *fctx) isParam(name string) bool {
	return f.m != nil && (name == f.m.BlockParam || slices.ContainsFunc(f.m.Params, func(p Param) bool { return p.Name == name }))
}

// writtenInBlock reports an assignment to local name inside a block or lambda of n.
func writtenInBlock(n parser.Node, name string, inBlock bool) bool {
	switch n.(type) {
	case nil, *parser.DefNode:
		return false
	case *parser.BlockNode, *parser.LambdaNode:
		inBlock = true
	}
	if inBlock && writtenLocal(n) == name {
		return true
	}
	for _, ch := range n.CompactChildNodes() {
		if writtenInBlock(ch, name, inBlock) {
			return true
		}
	}
	return false
}

// widenParam notes a gem method's param given what its type does not hold (`rebuild = ".#{rebuild}"` for an Integer):
// from the next pass on the body works on a copy of the join, or untyped (decision 241).
func (f *fctx) widenParam(name string, info *localInfo, existing *local, val expr) {
	if info == nil || !info.param || !f.lenient() || isVoid(val.typ) || isNil(val.typ) || isAny(existing.typ) {
		return
	}
	if val.provisional { // a round's untyped result of a method still awaiting its own parameters: the next round types it (decision 358)
		return
	}
	// an untyped value fits any type by assertion, which fails when the guess from a default was wrong
	// (`level = :FATAL; level = const_get(level)`): an unsigned param takes it untyped
	// a Hash[untyped, V] into a Hash[Symbol, V] param fits by a converted copy, which fails on another key (exec3's
	// `options = options.merge(FD => fd)`): the param widens to the Hash of untyped keys (decision 256)
	keysWider := hashKeysWider(existing.typ, val.typ)
	// fits lets any non-class type through, so a T? is judged by its T (`rebuild = (".#{rebuild}" if x)`, decision 281)
	if fitsValue(expr{typ: stripOpt(val.typ), lit: val.lit}, existing.typ) && (!isAny(val.typ) || f.m == nil || f.m.declared) && !keysWider {
		return
	}
	w, ok := join(existing.typ, val.typ)
	if !ok {
		w = TAny{}
	}
	if keysWider {
		w = val.typ
	}
	if f.paramWiden == nil {
		f.paramWiden = map[string]Type{}
	}
	f.paramWiden[name] = w
	if f.c.env.UntypedReport != "" {
		if f.paramWidenWhy == nil {
			f.paramWidenWhy = map[string]string{}
		}
		f.paramWidenWhy[name] = "was " + typeString(existing.typ) + ", reassigned " + typeString(val.typ)
	}
	info.typ, existing.typ = w, w
}

// noteReassign records another assignment of a local: where it happens and the join of what it holds.
func (f *fctx) noteReassign(n parser.Node, name string, info *localInfo, existing *local, val expr) {
	info.noteBin(f.pass, n, val)
	if !isAncestorBlock(info.declBlock, f.block) {
		info.hoist = true
	}
	wide := false
	if f.pass < 2 && !info.annotated && !val.provisional { // spinel's bottom: the next round types it (decision 358)
		if hashKeysWider(info.typ, val.typ) && f.lenient() { // `opts = opts.merge(198 => io)`: the Hash of untyped keys (decision 257)
			info.typ = val.typ
		} else if j, ok := untypedOver(info.typ, val.typ, true, writesContainerLit(n)); ok && !f.lenient() { // `x = [1]; x = list` with list Array[untyped] (decision 536)
			info.typ, wide = j, true
		} else if j, ok := join(info.typ, val.typ); ok {
			if isAny(j) && !isAny(info.typ) {
				f.noteAnyJoin(n, name)
			}
			info.typ = j
		} else if !isVoid(val.typ) && f.lenient() { // a gem's local holding Array[Formula] and Array[Formula | Keg]: untyped (decision 233)
			f.setAnyOrigin(name, f.localWhy(n, name, "mixed: "+typeString(info.typ)+" / "+typeString(val.typ)))
			info.typ = TAny{}
		} else if !isVoid(val.typ) {
			info.noteWhole(val.typ, f.lenient())
			f.errorf(n, "%s is assigned both %s and %s", name, info.typ, val.typ)
		}
	}
	if f.pass == 2 || wide || isNil(val.typ) || f.lenient() && !typeEq(existing.typ, info.typ) && !isVoid(val.typ) { // wide: discovery's ivar write after it must see the untyped elements too
		existing.typ = info.typ // `s = "a"; s = nil` widens s to String? (decision 14); a gem's retyped local reads untyped (241)
	}
}

// noteWhole: a container assigned to a local first written `[]` or `{}` says what that literal holds, as a store into it
// does (`last = []; 3.times { last = sorted(xs) }`): emptyRefinements types it, or the mismatch stands (decision 629).
func (li *localInfo) noteWhole(t Type, gem bool) {
	have, ok1 := stripOpt(li.typ).(TClass)
	got, ok2 := stripOpt(t).(TClass)
	if gem || !li.open || li.seeded || !ok1 || !ok2 || have.C != got.C || len(got.Args) == 0 || len(got.Args) > 2 {
		return
	}
	for i, a := range got.Args {
		li.elems[i] = append(li.elems[i], a)
	}
}

// writesContainerLit: the write stores an Array or Hash literal, which can take any instantiation.
func writesContainerLit(n parser.Node) bool {
	w, ok := n.(*parser.LocalVariableWriteNode)
	return !ok || isContainerLit(w.Value)
}

// narrowSet: a maybe-unset local is T? only for the paths that skip its assignments, so after one it is non-nil.
func (f *fctx) narrowSet(v *local, val expr) expr {
	if info := v.owner(); f.pass == 1 && isNil(v.typ) && info != nil && info.typ != nil { // `a = b = 5` of a b that was nil: a takes b's type so far
		return expr{x: goExpr(v.goName), typ: info.typ, stmt: true, done: true}
	}
	if !f.unset[f.localKey(v.name)] || !isOpt(v.typ) || isOpt(val.typ) || isVoid(val.typ) || isAny(val.typ) {
		return expr{x: goExpr(v.goName), typ: v.typ, stmt: true, done: true}
	}
	nw := narrowInfo{local: v, typ: stripOpt(v.typ)}
	f.applyNarrow([]narrowInfo{nw})
	return withDeref(goExpr(v.goName), v.typ, expr{typ: nw.typ, stmt: true, done: true})
}

// declareAssign emits the first assignment of a local.
func (f *fctx) declareAssign(n parser.Node, name string, typ Type, val expr, annotated Type) expr {
	prev := f.localInfo(name)
	hoisted := f.pass == 2 && prev != nil && prev.hoist
	f.declBin = val.bin
	v := f.declareLocal(name, typ)
	f.declBin = false
	info := v.info
	info.noteBin(f.pass, n, val)
	switch {
	case annotated != nil:
		info.annotated = true
		info.typ = annotated
	case f.pass < 2:
		info.typ = typ
		if j, ok := join(info.typ, val.typ); ok {
			info.typ = j
		}
		if f.unset[f.localKey(name)] && !isVoid(info.typ) {
			info.typ = optOf(info.typ) // a path that skips this reads nil (decision 14)
		}
	}
	if f.pass == 2 {
		v.typ = info.typ
	} else if t := f.laterTyped[f.localKey(name)]; t != nil && f.laterHeld && annotated == nil && isNil(v.typ) {
		v.typ = t
	}
	if v.typ == nil && f.pass == 2 && f.lenient() && isVoid(val.typ) && !isNil(val.typ) && !val.stmt && !noGo(val.x) { // a gem's `result = super(*mods)` of a void method (Module#include): the call runs, the local is nil
		f.emitExprStmt(n, val)
		val = expr{x: leaf("nil"), typ: TNil{}}
		v.typ, info.typ = TAny{}, TAny{}
	}
	f.checkVoidUse(n, val)
	code := f.coerce(n, val, v.typ)
	if val.lit && typeEq(val.typ, v.typ) {
		code = callOf(f.c.goTypeX(v.typ), code)
	}
	if v.typ == nil {
		f.errorf(n, "internal: local %s has no type (its value: %s)", name, goRender(code))
	}
	switch {
	case hoisted:
		f.assignTo(goExpr(v.goName), code)
	case isIdent(code, "nil"):
		f.varDecl(v.goName, f.c.goType(v.typ), nil)
	case f.concreteInit(val, code, v.typ), isAny(v.typ) && !isAny(val.typ):
		// concreteInit, or an untyped local seeded with a typed value: `:=`
		// would give the local the value's Go type; later writes need goType
		f.varDecl(v.goName, f.c.goType(v.typ), code)
	case v.goName == "_": // `_, err = capture_io { }`: Go's blank declares nothing
		f.discardStmt(code)
	default:
		f.define(goExpr(v.goName), code)
	}
	f.noteUnused(v)
	return f.narrowSet(v, val)
}

// concreteInit reports whether code, the coerced first value of a local of
// type t, has a Go type other than the interface goType(t): `:=` would then
// give the local the concrete type (*X, *X_Meta, Integer) and a later
// assignment of a subclass, another class object or another value fails.
func (f *fctx) concreteInit(val expr, code ast.Expr, t Type) bool {
	gt := f.c.goType(t)
	if cls, ok := t.(TClass); gt != "any" && (!ok || !cls.C.isStruct()) {
		return false
	}
	if !sameSrc(code, val.x) && !val.lit { // coerce converted it to gt
		return false
	}
	return val.classObj || val.ctor || f.c.goType(val.typ) != gt
}

type namedInfo struct {
	localKey
	*localInfo
}

func sortedLocals(m map[localKey]*localInfo) []namedInfo {
	out := make([]namedInfo, 0, len(m))
	for k, v := range m {
		out = append(out, namedInfo{k, v})
	}
	// deterministic order
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].name < out[j-1].name; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// renameReassignedParams: a gem block's top-level `p = v` of its own param p starts a new local for the rest of the
// block (`env = env.to_s` turns a Symbol param into a String), as a block param's Go type is fixed by the block's
// signature. Ruby reads the same values, unless a closure made before the write captured p: then nothing is renamed
// (decision 241).
func renameReassignedParams(b *parser.BlockNode, params []string) {
	st, ok := b.Body.(*parser.StatementsNode)
	if !ok {
		return
	}
	for i, n := range st.Body {
		w, ok := n.(*parser.LocalVariableWriteNode)
		if !ok || w.Depth != 0 || !slices.Contains(params, w.Name) || slices.ContainsFunc(st.Body[:i], func(x parser.Node) bool { return capturesLocal(x, w.Name) }) {
			continue
		}
		old, fresh := w.Name, fmt.Sprintf("%s__r%d", w.Name, i)
		w.Name = fresh
		for _, later := range st.Body[i+1:] {
			renameLocal(later, old, fresh)
		}
		b.Locals = append(b.Locals, fresh)
	}
}

// capturesLocal reports a block or lambda inside n that reads or writes the local name.
func capturesLocal(n parser.Node, name string) bool {
	found := false
	var walk func(parser.Node, bool)
	walk = func(n parser.Node, inBlock bool) {
		if found || n == nil {
			return
		}
		switch n.(type) {
		case *parser.BlockNode, *parser.LambdaNode:
			inBlock = true
		}
		if use, _, _ := localUse(n); use != "" {
			found = inBlock && use == name
		}
		for _, ch := range n.CompactChildNodes() {
			walk(ch, inBlock)
		}
	}
	walk(n, false)
	return found
}

// renameLocal renames the local old to fresh in n, leaving scopes that declare their own old (a block param, a def).
func renameLocal(n parser.Node, old, fresh string) {
	walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.DefNode:
			return false, false
		case *parser.BlockNode:
			if slices.Contains(x.Locals, old) {
				return false, false
			}
		case *parser.LambdaNode:
			if slices.Contains(x.Locals, old) {
				return false, false
			}
		}
		if p, _, _ := localRef(x); p != nil && *p == old {
			*p = fresh
		}
		return false, true
	})
}

// hashKeysWider: v is a Hash of untyped keys where t is a Hash of typed ones (a gem's merge of another kind of key):
// a converted copy back to t fits by type but fails on such a key (decisions 256, 257).
func hashKeysWider(t, v Type) bool {
	vc, ok := v.(TClass)
	if !ok || !isClass(vc, "Hash") || !isAny(vc.Args[0]) {
		return false
	}
	tc, ok := stripOpt(t).(TClass)
	return ok && isClass(tc, "Hash") && !isAny(tc.Args[0])
}

// isFuncOrOptFunc is a block (Proc) type, optional or not.
func isFuncOrOptFunc(t Type) bool {
	_, ok := stripOpt(t).(TFunc)
	return ok
}
