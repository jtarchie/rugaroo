package compiler

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// probe runs gen without emitting, restoring the output/temp state after, even when gen panics with a compile error.
func (f *fctx) probe(fn func()) {
	savedBuf, savedTmp, savedCtr, savedIndent := f.buf, f.tmp, f.blockCtr, f.indent
	f.buf = &stmtList{}
	f.probeDepth++
	sc := f.scope
	var had map[string]*local
	if sc != nil {
		had = maps.Clone(sc.vars)
	}
	type declState struct {
		pass        int
		block, ruby string
		hoist       bool
	}
	decls := make(map[localKey]declState, len(f.locals))
	for k, li := range f.locals {
		decls[k] = declState{li.declPass, li.declBlock, li.declRuby, li.hoist}
	}
	// the nesting fn entered: balanced when it returns, left behind when a caller recovers its compile error (an untyped call's retry)
	frames, block, rbScope := len(f.rbFrames), f.block, f.rbScope
	closures, lambdaClosure, loops, begins, rescues, unionArm, retryFlag, retryDepth := f.closures, f.lambdaClosure, f.loops, f.begins, f.rescues, f.unionArm, f.retryFlag, f.retryDepth
	defer func() {
		f.probeDepth--
		f.buf, f.tmp, f.blockCtr, f.indent = savedBuf, savedTmp, savedCtr, savedIndent
		f.rbFrames, f.scope, f.block, f.rbScope = f.rbFrames[:frames], sc, block, rbScope
		f.closures, f.lambdaClosure, f.loops, f.begins, f.rescues, f.unionArm, f.retryFlag, f.retryDepth = closures, lambdaClosure, loops, begins, rescues, unionArm, retryFlag, retryDepth
		for k, li := range f.locals { // the discarded output declared no local: the real run must declare it (not find it "hoisted" from this pass)
			if was, ok := decls[k]; ok {
				li.declPass, li.declBlock, li.declRuby, li.hoist = was.pass, was.block, was.ruby, was.hoist
			} else {
				li.declPass = 0
			}
		}
		restoreScope(sc, had) // locals the discarded output declared (`x = begin v = 1 end`, `xs << (w = 5)`) are not declared yet
	}()
	fn()
}

// probeType is the type n compiles to, without emitting it.
func (f *fctx) probeType(n parser.Node, expected Type) Type {
	var t Type
	f.probe(func() { t = f.genExpr(n, expected).typ })
	return t
}

// analyze runs the local-analysis pass and the emitting pass (decision 13).
// An unannotated `x = []`/`{}` is typed by the join of what later writes
// put in it (x << v, x.push(v), x[i] = v, h[k] = v), re-running pass 1
// until no more locals are typed: one typed literal can type the next.
// A typing that fails to compile or adds a conversion is dropped, and its
// literal stays untyped: an rbAs between instantiations copies, and the
// copy would lose Ruby's aliasing.
// typeTestsWidened reports a param widened since before (not in before) whose type the body tests (`b.is_a? Matrix`,
// `case b`): its old type may have folded a branch dead that its widened copy reaches, as lup's solve (decision 414).
func (f *fctx) typeTestsWidened(before map[string]Type) bool {
	if f.bodyStmts == nil {
		return false
	}
	return anyNode(f.bodyStmts, func(n parser.Node) bool {
		var r parser.Node
		switch x := n.(type) {
		case *parser.CallNode:
			if x.Name == "is_a?" || x.Name == "kind_of?" || x.Name == "instance_of?" {
				r = x.Receiver
			}
		case *parser.CaseNode:
			r = x.Predicate
		}
		lv, ok := r.(*parser.LocalVariableReadNode)
		return ok && f.paramWiden[lv.Name] != nil && before[lv.Name] == nil
	})
}

func (f *fctx) analyze(fresh func(), run func(int)) {
	nw := len(f.c.Warnings)
	if f.openArgs == nil {
		f.openArgs = map[int]localKey{} // before the snapshot: every run below shares it
	}
	f.nilReads, f.nilFlows, f.laterTyped = map[localKey]bool{}, nil, nil
	saved := *f
	nRet := 0
	if f.retTypes != nil {
		nRet = len(*f.retTypes)
	}
	restore := func() { // the return evidence of a run that is redone (untyped, refined) must not join the next's
		*f = saved
		if f.retTypes != nil {
			*f.retTypes = (*f.retTypes)[:nRet]
		}
	}
	f.convs = map[int]bool{}
	orig := catchCompileError(func() { run(1) }) // `[].max` fails until the literal is typed
	for range 4 {                                // a reassigned gem param fails the rest of the run that widened it: again on its widened copy (decision 241)
		if len(f.paramWiden) == len(saved.paramWiden) || orig == nil && !f.typeTestsWidened(saved.paramWiden) {
			break
		}
		w := f.paramWiden
		restore()
		f.paramWiden, saved.paramWiden = w, w
		f.convs = map[int]bool{}
		fresh()
		orig = catchCompileError(func() { run(1) })
	}
	for range 8 { // `prev = cur; cur = i` in a loop: cur read as nil before its write, so prev was typed as only ever nil
		failed := orig != nil && f.c.userFile(f.f) // a gem's locals keep the types they had
		later := f.nilReadTypes(failed)
		if later == nil {
			break
		}
		restore()
		f.laterTyped, saved.laterTyped = later, later
		f.laterHeld = f.laterHeld || failed
		saved.laterHeld = f.laterHeld
		f.convs = map[int]bool{}
		fresh()
		orig = catchCompileError(func() { run(1) })
	}
	for range 8 { // --int-overflow=promote: again with each local a run typed Bignum promoted (decision 372)
		add := f.bignumLocals()
		if len(add) == 0 {
			break
		}
		p := maps.Clone(f.promoted)
		if p == nil { // a method no loop-growth rule promoted (a prelude method's Bignum local)
			p = map[string]bool{}
		}
		maps.Copy(p, add)
		restore()
		f.promoted, saved.promoted = p, p
		f.convs = map[int]bool{}
		fresh()
		orig = catchCompileError(func() { run(1) })
	}
	before := f.convs
	wide := map[localKey]bool{}
	refined, plain := map[localKey]Type{}, map[localKey]Type{} // plain: without decision 652's Float | Integer
	var order []localKey
	for range 8 {
		add := f.emptyRefinements()
		maps.DeleteFunc(add, func(k localKey, t Type) bool { r, ok := refined[k]; return ok && typeEq(r, t) }) // a seeded local's same widening again
		if len(add) == 0 {
			break
		}
		for _, k := range slices.SortedFunc(maps.Keys(add), func(a, b localKey) int { return strings.Compare(a.name, b.name) }) {
			if _, ok := refined[k]; !ok {
				order = append(order, k)
			}
			f.notePlain(k, add[k], wide, plain)
			refined[k] = add[k]
		}
		restore()
		f.refined, f.convs, f.wideRefined = refined, map[int]bool{}, wide
		fresh()
		_ = catchCompileError(func() { run(1) }) // discovery only: try() decides
	}
	var proofErr *compileError // a typing the String alias proof refused: leaving it untyped only moves the error to run time
	attempt := func(set map[localKey]Type, d *nilDeferral) (*compileError, bool) {
		f.c.dropWarnings(nw) // the untyped run's, e.g. dynamic calls on elements
		restore()
		f.refined, f.convs, f.nilDefer, f.wideRefined = set, map[int]bool{}, d, wide
		fresh()
		err := catchCompileError(func() { run(1) })
		if err == nil && !f.newConv(before) {
			err = catchCompileError(func() { run(2) })
			if err == nil {
				return nil, true
			}
		}
		if err != nil && err.proof && proofErr == nil && d == nil { // a decision 440 retry gets past nil errors the typing failed on before
			proofErr = err
		}
		return err, false
	}
	var retry nilRetry
	baseline := func(d *nilDeferral) bool { // the locals untyped
		restore()
		f.convs, f.nilDefer = map[int]bool{}, d
		fresh()
		return catchCompileError(func() { run(1) }) == nil
	}
	try := func(set map[localKey]Type) bool {
		err, ok := attempt(set, nil)
		return f.c.retryNil(&retry, ok, err, baseline, func(d *nilDeferral) bool { _, ok := attempt(set, d); return ok })
	}
	if f.searchWide(wide, order, refined, plain, try) {
		return
	}
	order = slices.DeleteFunc(order, func(k localKey) bool { return plain[k] == nil })
	if len(order) > 0 {
		ok := f.searchLocals(order, plain, try)
		if proofErr != nil { // `rows = ["a"]; rows.each { |r| r << "x" }`: Array[untyped] compiled a `<<` that raised NoMethodError
			panic(*proofErr)
		}
		if ok {
			return
		}
	} else if orig != nil {
		panic(*orig)
	}
	if len(order) > 0 || len(wide) > 0 { // back from the last typing tried
		f.c.dropWarnings(nw)
		restore()
		fresh()
		run(1)
	}
	run(2)
}

func (f *fctx) newConv(before map[int]bool) bool {
	for off := range f.convs {
		if !before[off] {
			return true
		}
	}
	return false
}

// tryClean is try that also drops what fn emitted when it fails: a skipped statement leaves no half-open block.
func (f *fctx) tryClean(fn func()) *compileError {
	out := f.buf
	f.buf = &stmtList{}
	err := f.try(fn)
	if err == nil {
		out.add(f.buf.root())
	}
	f.buf = out
	return err
}

// try is catchCompileError for generation that goes on past the error:
// an error inside a block would leave its closure depth, buffer and scope
// behind, so f is restored (labels excepted: they stay unique).
func (f *fctx) try(fn func()) *compileError {
	saved := *f
	sc := f.scope
	var had map[string]*local
	if sc != nil {
		had = maps.Clone(sc.vars)
	}
	err := catchCompileError(fn)
	if err != nil {
		labels := f.labels
		*f = saved
		f.labels = labels
		restoreScope(sc, had) // a local the failed attempt declared is not declared (`push(*(sw = mk(o)))`, decision 244)
	}
	return err
}

// catchCompileError runs fn, returning the compile error it raised, if any.
func catchCompileError(fn func()) (ce *compileError) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(compileError)
			if !ok {
				panic(r)
			}
			ce = &e
		}
	}()
	fn()
	return nil
}

// emptyRefinements types each open, still untyped local by the join of
// what pass 1 saw put in it. No evidence, or evidence that is or holds
// untyped, leaves it untyped.
func (f *fctx) emptyRefinements() map[localKey]Type {
	out := map[localKey]Type{}
	// in key order: refineTemplate may request generic instances (decision 308), and their order orders main.go
	for _, k := range slices.SortedFunc(maps.Keys(f.locals), func(a, b localKey) int {
		return cmp.Or(cmp.Compare(a.scope, b.scope), strings.Compare(a.name, b.name))
	}) {
		li := f.locals[k]
		if t := li.localWide(); t != nil {
			out[k] = t
			continue
		}
		if li.seeded {
			if li.filled && slices.ContainsFunc(li.elems[0], holdsAny) { // a gem's Array.new(n, 0) given an untyped value holds any class
				if c, ok := stripOpt(li.typ).(TClass); ok {
					out[k] = TClass{C: c.C, Args: []Type{TAny{}}}
				}
				continue
			}
			if t := widenContainer(li.typ, li.elems); t != nil {
				out[k] = t
			}
			continue
		}
		if t := refineContainer(li.typ, li.open, li.elems, f.lenient()); t != nil {
			out[k] = t
		}
		if r, ok := f.refined[k]; ok && li.open {
			if t := rewiden(r, li.elems); t != nil {
				out[k] = t
			}
		}
		if t := f.refineTemplate(li); t != nil {
			out[k] = t
		}
		if li.over != nil {
			t := out[k]
			if t == nil {
				t = f.refined[k]
			}
			if t == nil {
				t = li.typ
			}
			out[k] = withValues(t, li.over)
		}
	}
	return out
}

// widenContainer is a non-empty literal's Array type joined with what was written to it, a union where they differ
// (decision 193); nil when untyped evidence leaves it undecided.
func widenContainer(t Type, elems [2][]Type) Type {
	c, ok := stripOpt(t).(TClass)
	if !ok || len(c.Args) == 0 || len(c.Args) > 2 {
		return nil
	}
	args := make([]Type, len(c.Args))
	for i := range args {
		typed := slices.DeleteFunc(slices.Clone(elems[i]), holdsAny) // as refineContainer: untyped evidence only because the local is (decision 384)
		if len(typed) == 0 {
			return nil
		}
		j := typed[0]
		for _, e := range typed[1:] {
			j = joinUnion(j, e)
		}
		if holdsAny(j) {
			return nil
		}
		args[i] = j
	}
	return TClass{C: c.C, Args: args}
}

// rewiden is an already refined `[]`/`{}` joined with what its refined run put in it, or nil when that adds nothing
// typed: `node, state = stack.pop` re-pushed as `[node, :close]` makes Array[[Node, Symbol]] Array[[Node?, Symbol]].
func rewiden(t Type, elems [2][]Type) Type {
	c, ok := t.(TClass)
	if !ok || len(c.Args) == 0 || len(c.Args) > 2 {
		return nil
	}
	args := slices.Clone(c.Args)
	for i := range args {
		for _, e := range elems[i] {
			if holdsAny(e) {
				continue
			}
			j, ok := join(args[i], e)
			if !ok || holdsAny(j) || isUnion(j) && !isUnion(args[i]) {
				return nil
			}
			args[i] = j
		}
	}
	if slices.EqualFunc(args, c.Args, typeEq) {
		return nil
	}
	return TClass{C: c.C, Args: args}
}

// notePlain sorts local k's refinement t: into wide when decision 652 asks for it, else into plain.
func (f *fctx) notePlain(k localKey, t Type, wide map[localKey]bool, plain map[localKey]Type) {
	if li := f.locals[k]; li != nil && li.wide != nil && typeEq(t, li.localWide()) {
		wide[k] = true
		return
	}
	plain[k] = t
}

// searchWide finds the locals of order that can take Float | Integer (decision 652) beside the others' plain types; one
// that cannot is tried as a container of untyped values, which holds both too. False when there is none, or no typing
// with one compiles.
func (f *fctx) searchWide(widened map[localKey]bool, order []localKey, refined, plain map[localKey]Type, try func(map[localKey]Type) bool) bool {
	wide := slices.DeleteFunc(slices.Clone(order), func(k localKey) bool { return !widened[k] })
	if len(wide) == 0 {
		return false
	}
	trySet := func(typed func(localKey) Type) func(map[localKey]bool) bool {
		return func(set map[localKey]bool) bool {
			if len(set) == 0 {
				return false
			}
			sub := maps.Clone(plain)
			for k := range set {
				sub[k] = typed(k)
			}
			ok := try(sub)
			if f.c.env.InferDebug {
				fmt.Fprintf(os.Stderr, "rugaroo: %s: Float | Integer locals %v: %v\n", f.f.Name, sub, ok)
			}
			return ok
		}
	}
	f.c.noteFloatWiden()
	return salvage(wide, trySet(func(k localKey) Type { return refined[k] })) || salvage(wide, trySet(func(k localKey) Type { return untypedFloats(refined[k]) }))
}

// searchLocals finds the container locals of order that keep their refined types and the body compiling: the set this
// method kept last time first (seededLocals, decision 444), else decision 13's salvage; it records the result and reports
// whether one compiled.
func (f *fctx) searchLocals(order []localKey, refined map[localKey]Type, try func(map[localKey]Type) bool) bool {
	var kept map[localKey]bool // the set the last passing try typed
	trySet := func(set map[localKey]bool) bool {
		sub := map[localKey]Type{}
		for k := range set {
			sub[k] = refined[k]
		}
		if len(sub) == 0 || !try(sub) {
			return false
		}
		kept = maps.Clone(set)
		return true
	}
	ok := f.seededLocals(order, trySet) || salvage(order, trySet)
	f.noteLocalSeed(order, ok, kept)
	return ok
}

// refineContainer is the type an open `[]`/`{}` of type t gets from what
// was put in it, or nil: still typed, or no typed evidence to join.
// Untyped evidence is skipped (`h[k] = h[k] + 1` is untyped only because h
// is): if it really is untyped, the typed run converts it and is rejected.
func refineContainer(t Type, open bool, elems [2][]Type, gem bool) Type {
	c, ok := stripOpt(t).(TClass)
	if !open || !ok || !slices.ContainsFunc(c.Args, isAny) {
		return nil
	}
	args := make([]Type, len(c.Args))
	for i := range args {
		if !isAny(c.Args[i]) { // `Hash.new(0)`: V is the default's, only K is open (decision 344)
			args[i] = c.Args[i]
			continue
		}
		// an untyped value says nothing yet. In gem code a container of untyped too is evidence (parser's `@stack <<
		// Set.new` beside a String?): of a class the element type must hold, and no element type holding it is typed
		// (decision 444). User code skips it as any untyped evidence: a tuple stack's `[k, :open]`, k untyped only while
		// the search runs, would untype the stack (decision 384)
		skip := holdsAny
		if gem {
			skip = func(t Type) bool { return isAny(stripOpt(t)) }
		}
		typed := slices.DeleteFunc(slices.Clone(elems[i]), skip)
		if u := tupleShapes(typed); gem && u != nil {
			args[i] = u // a stack of entries of several shapes (kramdown's `[tree, src, ial]` and `[tree, text_type]`)
			continue
		}
		if len(typed) == 0 && len(elems[i]) > 0 && i == 0 && len(args) == 2 && !slices.ContainsFunc(elems[i], func(t Type) bool { return !isAny(stripOpt(t)) }) {
			args[i] = TAny{} // every key stored is untyped: the keys stay untyped, which says nothing against typing the values
			continue
		}
		if args[i] = joinOrAny(typed); len(typed) == 0 || holdsAny(args[i]) {
			return nil
		}
	}
	if slices.IndexFunc(args, func(t Type) bool { return !isAny(t) }) < 0 {
		return nil
	}
	if isOpt(t) { // a container ivar a gem resets to nil stays optional (decision 410)
		return TOpt{Elem: TClass{C: c.C, Args: args}}
	}
	return TClass{C: c.C, Args: args}
}

// tupleShapes is the element type of a container that holds tuples of more than one length, or tuples beside
// values of a class: the union of one tuple per length (each the field-by-field join of the tuples of that length)
// and of the join of the other values. nil when there is no tuple, when one type holds everything (joinOrAny's
// case), when a length's tuples or the other values do not join, or when the union would have more than four members.
func tupleShapes(ts []Type) Type {
	byLen := map[int]Type{}
	var rest []Type
	for _, t := range ts {
		tt, ok := t.(TTuple)
		if !ok {
			rest = append(rest, t)
			continue
		}
		cur, has := byLen[len(tt.Elems)]
		if !has {
			byLen[len(tt.Elems)] = tt
			continue
		}
		j, ok := joinTuples(cur, tt)
		if !ok {
			return nil
		}
		byLen[len(tt.Elems)] = j
	}
	if len(byLen) == 0 || len(byLen) == 1 && len(rest) == 0 {
		return nil
	}
	members := make([]Type, 0, len(byLen)+1)
	for _, n := range slices.Sorted(maps.Keys(byLen)) {
		members = append(members, byLen[n])
	}
	if len(rest) > 0 {
		other := joinOrAny(rest)
		if holdsAny(other) {
			return nil
		}
		members = append(members, other)
	}
	u := unionOf(members...)
	if ut, ok := stripOpt(u).(TUnion); !ok || len(ut.Members) > 4 {
		return nil
	}
	return u
}

// localSeed is what one of refineIvars' dry-runs kept of a method's local typings (decision 444): the next dry-run of
// the same method tries every typing, then that set, and searches only when both fail. An ivar search is 2n+2 dry-runs
// and each one's local search 2m+2 emissions of the method, which for the parser gem's 5,000-line lexer never ended.
// The real emission always searches.
type localSeed struct {
	order []localKey
	kept  map[localKey]bool // nil: the search kept nothing
}

func (f *fctx) localSeedKey() *Method {
	if !f.c.inDryRun || f.block != "" {
		return nil
	}
	return f.m
}

func (f *fctx) seededLocals(order []localKey, try func(map[localKey]bool) bool) bool {
	m := f.localSeedKey()
	seed, ok := f.c.localSeeds[m]
	if m == nil || !ok || !slices.Equal(seed.order, order) {
		return false
	}
	all := map[localKey]bool{}
	for _, k := range order {
		all[k] = true
	}
	if try(all) {
		return true
	}
	return len(seed.kept) > 0 && len(seed.kept) < len(order) && try(seed.kept)
}

func (f *fctx) noteLocalSeed(order []localKey, ok bool, kept map[localKey]bool) {
	if m := f.localSeedKey(); m != nil {
		if !ok {
			kept = nil
		}
		if f.c.localSeeds == nil {
			f.c.localSeeds = map[*Method]localSeed{}
		}
		f.c.localSeeds[m] = localSeed{order: slices.Clone(order), kept: kept}
	}
}

// nilReadTypes is what the locals this pass read as nil hold in the end, or nil when no local depends on it: one that is
// still only ever nil took such a read's value, or nothing new came since the last time. A pass that failed may have failed
// at the read (`path = nil; each { |x| path = x }; File.exist?(path) if path`), so any new type is worth another (decision 629).
func (f *fctx) nilReadTypes(failed bool) map[localKey]Type {
	later, news := maps.Clone(f.laterTyped), false
	for k := range f.nilReads {
		info := f.locals[k]
		if info == nil || info.typ == nil || isNil(info.typ) || isVoid(info.typ) {
			continue
		}
		if t := optOf(info.typ); later[k] == nil || !typeEq(later[k], t) {
			if later == nil {
				later = map[localKey]Type{}
			}
			later[k], news = t, true
		}
	}
	if !news {
		return nil
	}
	if failed {
		return later
	}
	for _, info := range f.locals {
		if info.typ != nil && isNil(info.typ) {
			return later
		}
	}
	for _, fl := range f.nilFlows { // `b = a; a = i` in a loop, b a String elsewhere: b holds an Integer too
		if from, to := later[fl[0]], f.locals[fl[1]]; from != nil && to != nil && to.typ != nil && !to.annotated && !isVoid(to.typ) && !fits(from, optOf(to.typ)) {
			return later
		}
	}
	return nil
}

func (f *fctx) noteLoopNilFlow(n *parser.LocalVariableWriteNode) {
	if len(f.loops) > 0 || f.closures > 0 {
		f.noteNilFlow(n.Name, n.Value)
	}
}

// noteNilFlow records that value, stored in the local name, reads locals that hold only nil so far, where the read may
// see a later write: in a loop's next turn, or in a multiple assignment that also writes the local it reads.
func (f *fctx) noteNilFlow(name string, value parser.Node) {
	if f.pass != 1 || f.nilReads == nil || value == nil {
		return
	}
	walkNode(value, func(n parser.Node) (bool, bool) {
		if r, ok := n.(*parser.LocalVariableReadNode); ok {
			if k := f.localKey(r.Name); f.nilReads[k] {
				f.nilFlows = append(f.nilFlows, [2]localKey{k, f.localKey(name)})
			}
		}
		return false, !opensScope(n)
	})
}
