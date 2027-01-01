package compiler

import (
	"cmp"
	"maps"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// refinedIvar is the type iv's stores give the container it was first assigned, or nil.
func (c *Compiler) refinedIvar(iv *Ivar) Type {
	t := refineContainer(iv.Type, iv.open, iv.elems, iv.Owner != nil && c.gemFile(iv.Owner.File))
	if iv.over == nil {
		return t
	}
	if t == nil {
		t = iv.Type
	}
	return withValues(t, iv.over)
}

// refineIvars types an ivar first assigned an unannotated `[]`/`{}` by
// what the class's methods put in it (decision 15), as analyze does for
// locals. A typing is dropped when a dry-run emission of the classes that
// see the ivar fails to compile or adds a conversion; the rest are kept,
// greedily in name order.
func (c *Compiler) refineIvars() {
	c.nilDefer = nil
	var cands []*Ivar
	typed, orig, open := map[*Ivar]Type{}, map[*Ivar]Type{}, map[*Ivar]Type{}
	for range 8 { // one typed ivar can type the next: re-discover with it typed
		n := len(cands)
		for _, cls := range c.classList {
			for _, name := range slices.Sorted(maps.Keys(cls.Ivars)) {
				iv := cls.Ivars[name]
				if t := c.refinedIvar(iv); typed[iv] == nil {
					if t == nil {
						t = c.openIvarType(iv)
						open[iv] = t
					}
					if t == nil {
						continue
					}
					cands = append(cands, iv)
					typed[iv], orig[iv] = t, iv.Type
					iv.Type = t
				}
			}
		}
		if len(cands) == n {
			break
		}
		c.discoverIvars()
	}
	if len(cands) == 0 {
		return
	}
	for _, iv := range cands {
		iv.Type = orig[iv]
	}
	kind, sig := c.refineKind(), refineCands(cands, typed, orig)
	if r := c.refineIn[kind]; r != nil && slices.Equal(r.Cands, sig) && len(r.Accepted) == len(cands) && (r.NilSites == nil || !c.noNilDefer) { // a hit: the same candidates from the same state (decision 433)
		c.replayRefine(r, cands, typed, orig)
		c.noteOpenTyped(cands, r.Accepted)
		c.refineOut[kind] = r
		return
	}
	snap := c.takeRefineSnap()
	c.baseFailed = nil
	base, _ := c.dryRunIvarUsers(cands)
	c.openTrying = open
	defer func() { c.openTrying = nil }()
	attempt := func(d *nilDeferral) (*compileError, bool) {
		c.nilDefer = d
		c.dryTry = true
		convs, err := c.dryRunIvarUsers(cands)
		c.dryTry = false
		ok := err == nil
		for k := range convs {
			ok = ok && base[k]
		}
		return err, ok
	}
	var retry nilRetry
	var set map[*Ivar]bool
	baseline := func(d *nilDeferral) bool { // the candidates untyped
		setIvarTypes(cands, orig, typed, nil)
		err, _ := attempt(d)
		setIvarTypes(cands, orig, typed, set)
		return err == nil
	}
	try := func(s map[*Ivar]bool) bool {
		set = s
		setIvarTypes(cands, orig, typed, set)
		err, ok := attempt(nil)
		ok = c.retryNil(&retry, ok, err, baseline, func(d *nilDeferral) bool { _, ok := attempt(d); return ok })
		if !ok {
			c.nilDefer = nil
		}
		return ok
	}
	salvage(cands, try) // a failed last try leaves the original types
	accepted := make([]bool, len(cands))
	for i, iv := range cands {
		accepted[i] = typeEq(iv.Type, typed[iv])
	}
	c.noteRefineDrops(cands, typed, accepted)
	c.noteOpenTyped(cands, accepted)
	if c.refineOut == nil {
		return
	}
	if rec := c.recordRefine(snap, sig, accepted); rec != nil {
		c.refineOut[kind] = rec
	}
}

// setIvarTypes gives each candidate its typed type when set has it, else its original.
func setIvarTypes(cands []*Ivar, orig, typed map[*Ivar]Type, set map[*Ivar]bool) {
	for _, iv := range cands {
		iv.Type = orig[iv]
		if set[iv] {
			iv.Type = typed[iv]
		}
	}
}

// salvage finds a set of typings that try accepts: all of them, else all
// but one (the usual lone culprit; an untyped baseline may not compile,
// so adding one at a time can fail throughout), else those that pass when
// added one at a time. The last try's state is left applied; the result
// says whether it passed.
func salvage[K comparable](cands []K, try func(map[K]bool) bool) bool {
	set := map[K]bool{}
	for _, k := range cands {
		set[k] = true
	}
	if try(set) {
		return true
	}
	for _, k := range cands {
		delete(set, k)
		if try(set) {
			return true
		}
		set[k] = true
	}
	clear(set)
	for _, k := range cands {
		if set[k] = true; !try(set) {
			delete(set, k)
		}
	}
	return try(set)
}

// dryRunIvarUsers emits, and discards, every method of the classes that
// can see one of ivs, returning the conversion sites and its compile error.
func (c *Compiler) dryRunIvarUsers(ivs []*Ivar) (map[string]bool, *compileError) {
	saved, nw := c.out.String(), len(c.Warnings)
	for _, m := range c.inferredMethods() {
		m.Ret = nil // provisional: may depend on the ivar types being tried
	}
	c.convs = map[string]bool{}
	c.inDryRun = true
	defer func() { c.inDryRun = false }()
	err := catchCompileError(func() {
		for _, cls := range c.classList {
			if !slices.ContainsFunc(ivs, func(iv *Ivar) bool { return cls.isSubclassOf(iv.Owner) }) {
				continue
			}
			for _, m := range cls.MethodList {
				if m.Kind == kindDef {
					c.inferRet(m)
					c.emitMethod(m)
				}
			}
		}
	})
	convs := c.convs
	c.convs = nil
	c.out.Reset()
	c.out.WriteString(saved)
	c.dropWarnings(nw)
	return convs, err
}

// inferReturns re-infers every unannotated return type (decision 36): the
// ones inferred during discoverIvars saw ivars not yet typed.
func (c *Compiler) inferReturns() {
	for _, m := range c.inferredMethods() {
		m.Ret = nil
	}
	for _, m := range c.inferredMethods() {
		c.keepGoing(func() { c.inferRet(m) })
		if m.Ret == nil { // RUGAROO_KEEP_GOING after a body failed: untyped, so the rest still types
			m.Ret = TAny{}
		}
	}
}

func (c *Compiler) inferredMethods() []*Method {
	var out []*Method
	for _, m := range c.topDefList {
		if m.inferRet {
			out = append(out, m)
		}
	}
	for _, cls := range c.classList {
		if cls.isTemplate() {
			continue
		}
		for _, m := range cls.MethodList {
			if m.inferRet {
				out = append(out, m)
			}
		}
	}
	return out
}

// discoverIvars dry-runs struct class method bodies to learn ivar types
// from assignments.
func (c *Compiler) discoverIvars() {
	c.untypedIvars = nil
	c.ivarDeclWhy = "a gem module's ivar, laid out untyped before any body is generated (decision 147): "
	c.declareGemModuleIvars()
	c.ivarDeclWhy = ""
	c.declareComputedIvars()
	c.declareReboundIvars()
	c.markSkippedIvars()
	c.walkIvarClasses()
	for _, d := range c.classBodyLits {
		if k := d.cls.meta; k != nil && c.findIvar(k, d.name) == nil {
			c.declareIvar(k, d.name, c.resolveType(d.rbs, typeScope{class: d.cls, lex: d.scope, srcPos: srcPos{d.cls.File, d.line}}), d.cls.File, d.line)
		}
	}
	for _, k := range slices.SortedFunc(maps.Keys(c.untypedIvars), func(a, b ivarKey) int {
		return cmp.Or(cmp.Compare(a.cls.Name, b.cls.Name), cmp.Compare(a.name, b.name))
	}) {
		if p := c.untypedIvars[k]; c.findIvar(k.cls, k.name) == nil { // no typed write: untyped, as its first write declared it before (decision 392)
			c.ivarDeclWhy = "every write stores a value read back out of untyped storage (an element of an untyped container; decision 392): "
			c.declareIvar(k.cls, k.name, TAny{Unknown: c.unknownNow()}, p.File, p.Line) // in a round, maybe only waiting for a parameter's type
		}
	}
	c.ivarDeclWhy = ""
	c.untypedIvars = nil
	c.ivarDeclWhy = "an attr writer no call types and no other write (decision 445): "
	c.typeUncalledWriters()
	c.ivarDeclWhy = ""
	for _, g := range c.gemNilIvars { // only ever nil in what is compiled (a gem's pruned writes, decision 169; a user's nil-only ivar, 183)
		if c.findIvar(g.cls, g.name) == nil {
			c.warnAt(g.srcPos, "instance variable %s is only ever nil, so it is untyped (`# @rbs %s: T` for static calls; decision 183)", g.name, g.name)
			c.ivarDeclWhy = "only ever assigned nil in what is compiled (decisions 169, 183): "
			c.declareIvar(g.cls, g.name, TAny{Unknown: c.unknownNow()}, g.File, g.Line)
		}
	}
	c.hoistReadIvars()
	c.ivarDeclWhy = "discovery saw no write that types it (the gem's methods only read it, or its writes did not compile; decision 220): "
	c.declareGemClassIvars()
	c.ivarDeclWhy = ""
}

// walkIvarClasses dry-runs every class's methods that name an ivar, so each write declares its ivar.
func (c *Compiler) walkIvarClasses() {
	const walks = 3 // a type crosses one class per walk: Lexer reads LexerStrings' ivars through its methods' results
	c.discovering = true
	for range walks {
		c.widenNilIvars()
		for _, cls := range c.classList {
			for _, iv := range cls.Ivars {
				iv.elems = [2][]Type{} // the last round's, when every ivar has a type
			}
		}
		// class objects first: an instance method's `@cs = self.class.lex_en_start` reads a class-level accessor, whose
		// ivar must have its type by then or @cs is declared untyped for good (Ragel's generated state constants)
		order := slices.Clone(c.classList)
		slices.SortStableFunc(order, func(a, b *Class) int {
			switch {
			case a.metaOf != nil && b.metaOf == nil:
				return -1
			case a.metaOf == nil && b.metaOf != nil:
				return 1
			}
			return 0
		})
		for _, cls := range order {
			module := cls.IsModule && len(cls.TypeParams) == 0 && !cls.universal // a module's ivars are discovered from its own methods too (decision 317)
			if !cls.isStruct() && !cls.hashBase && !module || cls.universal || cls.isTemplate() {
				continue
			}
			ms := append([]*Method(nil), cls.MethodList...)
			for i, m := range ms {
				if m.Name == "initialize" && i > 0 {
					ms[0], ms[i] = ms[i], ms[0]
				}
			}
			for _, m := range ms {
				if m.Kind == kindDef && mentionsIvar(m) {
					_ = catchCompileError(func() { c.discoverMethod(cls, m) }) // a dry run: emitMethod reports errors
				}
			}
		}
		c.discoverBlockIvars()
	}
	c.discovering = false
	c.eraseDiscoveryUnknowns()
}

// discoverBlockIvars dry-runs the class-body calls whose block assigns an ivar: run on an instance (Sinatra's
// `before { @user = ... }`), it may be the ivar's only write (decision 603).
func (c *Compiler) discoverBlockIvars() {
	for _, cs := range c.classStmts {
		writes := anyNode(cs.Node, func(n parser.Node) bool {
			switch n.(type) {
			case *parser.BlockNode, *parser.LambdaNode:
				return anyNode(n, func(x parser.Node) bool { _, w := ivarUse(x); return w })
			}
			return false
		})
		if writes {
			_ = catchCompileError(func() { // a dry run: genClassStmt reports errors
				f := c.classStmtCtx(cs)
				f.discover = true
				f.genBody(cs.Node, nil, tail{}, nil)
			})
		}
	}
}

// eraseDiscoveryUnknowns: discovery's walks read what was not known yet (unknownNow), and an ivar a write of such a
// value declared keeps it past them: after discovery it is untyped. Kept, the flag joins away (`join(nil, unknown)` is
// nil): rubocop-ast's `return if !ast || !comments; @ast_with_comments ||= associate(...)` returned nil to every
// caller (decision 499). A return inferred while discovering read the same values, so it is inferred again.
func (c *Compiler) eraseDiscoveryUnknowns() {
	for _, cls := range c.classList {
		for _, iv := range cls.Ivars {
			iv.Type = eraseUnknown(iv.Type)
		}
	}
	for _, m := range c.inferredMethods() {
		if m.Ret != nil && holdsUnknown(m.Ret) {
			m.Ret = nil
		}
	}
}

// typeUncalledWriters gives each attr writer no call types its ivar's type from the ivar's other writes; with none,
// the writer declares it untyped as before (decision 445).
func (c *Compiler) typeUncalledWriters() {
	for _, m := range slices.SortedFunc(maps.Keys(c.uncalledWriters), func(a, b *Method) int {
		return cmp.Or(cmp.Compare(a.Owner.Name, b.Owner.Name), cmp.Compare(a.Name, b.Name))
	}) {
		k := c.uncalledWriters[m]
		iv := c.findIvar(k.cls, k.name)
		if iv == nil && c.userFile(m.File) && k.cls.isStruct() && len(k.cls.Subclasses) > 0 { // `attr_accessor :id` whose @id only a subclass writes: one field, as hoistReadIvars' (decision 574)
			c.subclassIvar(k.cls, k.name)
			iv = c.findIvar(k.cls, k.name)
		}
		if iv == nil {
			iv = c.declareIvar(k.cls, k.name, TAny{}, m.File, m.File.line(m.Node.GetLocation().StartOffset))
		}
		m.Params[0].Type = iv.Type
	}
	c.uncalledWriters = nil
}

// declareGemClassIvars declares, untyped, each instance variable a gem class's own methods name that discovery left
// without a type (decision 220): before any struct is laid out, as declareGemModuleIvars does for a gem module's.
func (c *Compiler) declareGemClassIvars() {
	if !c.pruneGems {
		return
	}
	for _, cls := range c.classList {
		if cls.IsModule || cls.universal || !cls.isStruct() {
			continue
		}
		for _, m := range cls.MethodList {
			if m.Node == nil || m.File == nil || !c.gemFile(m.File) {
				continue
			}
			c.eachIvarName(m.Node.Body, func(name string, n parser.Node) {
				if c.findIvar(cls, name) == nil {
					c.declareIvar(cls, name, TAny{Unknown: c.unknownNow()}, m.File, m.File.line(n.GetLocation().StartOffset))
				}
			})
		}
	}
}

// eachIvarName calls fn for each instance variable n reads or writes, outside nested defs and class bodies. The nodes
// are found once per body and pass: includerClassWrites asks about every method of every includer for each ivar a
// module names, which walked rubocop's bodies for 4% of its compile.
func (c *Compiler) eachIvarName(n parser.Node, fn func(string, parser.Node)) {
	if n == nil {
		return
	}
	nodes, ok := c.ivarNodes[n]
	if !ok {
		walkNode(n, func(x parser.Node) (bool, bool) {
			if opensScope(x) {
				return false, false
			}
			if name, _ := ivarUse(x); name != "" {
				nodes = append(nodes, x)
			}
			return false, true
		})
		if c.ivarNodes == nil {
			c.ivarNodes = map[parser.Node][]parser.Node{}
		}
		c.ivarNodes[n] = nodes
	}
	for _, x := range nodes {
		name, _ := ivarUse(x)
		fn(name, x)
	}
}

// gemNilIvar is a gem class's ivar discovery saw assigned only nil (decision 169).
// pendingIvar is an ivar discovery has seen only untyped writes to (decision 392): its stand-in and first write.
type pendingIvar struct {
	iv *Ivar
	srcPos
}

// pendingIvar finds cls's (or an ancestor's) stand-in for an ivar only untyped values were written to.
func (c *Compiler) pendingIvar(cls *Class, name string) *Ivar {
	for k := cls; k != nil; k = k.Super {
		if p := c.untypedIvars[ivarKey{k, name}]; p != nil {
			return p.iv
		}
	}
	return nil
}

type gemNilIvar struct {
	cls  *Class
	name string
	srcPos
}

// includerClassWrites reports whether every class that includes mod has a superclass chain assigning name in a def:
// only then is the class's field the one storage (elftools' Dynamic, included by DynamicSegment < Segment).
func (c *Compiler) includerClassWrites(mod *Class, name string) bool {
	any := false
	for _, inc := range mod.includers {
		if inc.IsModule {
			continue
		}
		writes := false
		for k := inc; k != nil && !writes; k = k.Super {
			for _, m := range k.MethodList {
				if m.Node == nil || m.Owner != k {
					continue
				}
				c.eachIvarName(m.Node.Body, func(n string, x parser.Node) {
					if _, w := ivarUse(x); w && n == name {
						writes = true
					}
				})
			}
		}
		if !writes {
			return false
		}
		any = true
	}
	return any
}

// declareGemModuleIvars declares each instance variable a gem module's methods use, untyped unless the last solve typed it (decision 640): its state struct and
// the includers' fields are laid out before any body is generated (decision 147; lenient, decision 172).
func (c *Compiler) declareGemModuleIvars() {
	if !c.pruneGems {
		return
	}
	for _, mod := range c.classList {
		if !mod.IsModule || mod.universal || len(mod.TypeParams) > 0 || mod.File == nil || !c.gemFile(mod.File) {
			continue
		}
		valueIncluded := slices.ContainsFunc(c.classList, func(k *Class) bool {
			return !k.IsModule && (!k.isStruct() || k.universal) && slices.Contains(k.allAncestors(), mod)
		})
		for _, m := range mod.MethodList {
			if m.Node == nil || !c.gemFile(m.File) {
				continue
			}
			c.eachIvarName(m.Node.Body, func(name string, n parser.Node) {
				switch {
				case c.findIvar(mod, name) != nil:
				case c.includerClassWrites(mod, name): // the includer's class keeps it (elftools' Dynamic reading Segment's @offset_from_vma): read by name (decision 324)
				case valueIncluded: // Pathname has no struct to hold it: memoizing recomputes per call (decision 172)
					if mod.scratchIvars == nil {
						mod.scratchIvars = map[string]*Ivar{}
					}
					if mod.scratchIvars[name] == nil {
						mod.scratchIvars[name] = &Ivar{Name: name, Type: TAny{}, Owner: mod, scratch: true}
					}
				default:
					c.declareIvar(mod, name, c.modIvarType(mod, name), m.File, m.File.line(n.GetLocation().StartOffset))
				}
			})
		}
	}
}

// mentionsIvar reports whether m's body names an instance variable or sets one by name: only those bodies tell the
// discovery dry run anything, and brew's two rounds over every body were 29% of its generation CPU.
func mentionsIvar(m *Method) bool {
	if m.ivarUse != nil {
		return *m.ivarUse
	}
	found := false
	if m.Node != nil {
		found = walkNode(m.Node.Body, func(n parser.Node) (bool, bool) {
			if name, _ := ivarUse(n); name != "" {
				return true, false
			}
			call, ok := n.(*parser.CallNode)
			return ok && (call.Name == "instance_variable_set" || call.Name == "instance_variable_get"), true
		})
	}
	m.ivarUse = &found
	return found
}

func (c *Compiler) discoverMethod(cls *Class, m *Method) {
	f := c.newFctx(m.File, cls, m)
	f.discover = true
	f.retVar = "ret_"
	t := tail{kind: tailReturn, typ: m.Ret}
	if m.Iterator {
		t = tail{}
	}
	f.genBody(m.Node.Body, c.paramLocals(m), t, nil)
}

// markSkippedIvars: an ivar of the program's own class that initialize writes on some paths only (`@tls = ctx if cert`),
// or that only other methods write and the class tests for nil, reads nil until then: its write declares it T?
// (decision 670).
func (c *Compiler) markSkippedIvars() {
	for _, cls := range c.classList {
		if !c.ownStruct(cls) {
			continue
		}
		for _, name := range append(c.skippedIvars(cls), c.testedIvars(cls)...) {
			if c.ivarReadFirst == nil {
				c.ivarReadFirst = map[ivarKey]bool{}
			}
			c.ivarReadFirst[ivarKey{cls, name}] = true
		}
	}
}

// ownStruct is a class the program itself defines, whose objects are Go structs.
func (c *Compiler) ownStruct(cls *Class) bool {
	return cls.isStruct() && cls.metaOf == nil && cls.File != nil && !cls.File.isPrelude() && !c.gemFile(cls.File)
}

// skippedIvars are the ivars cls's own initialize writes and may return without writing.
func (c *Compiler) skippedIvars(cls *Class) []string {
	m := cls.Methods["initialize"]
	if m == nil || m.Node == nil || !c.ownStruct(cls) {
		return nil
	}
	var written []string
	walkNode(m.Node.Body, func(n parser.Node) (bool, bool) {
		if name, write := ivarUse(n); write && !slices.Contains(written, name) {
			written = append(written, name)
		}
		return false, !opensScope(n)
	})
	return c.notAssigned(cls, written)
}

// testedIvars are the ivars a method of cls tests for nil and no initialize of cls is sure to write.
func (c *Compiler) testedIvars(cls *Class) []string {
	var tested []string
	for _, m := range cls.MethodList {
		if m.Node == nil || m.Owner != cls || m.Name == "initialize" {
			continue
		}
		walkNode(m.Node.Body, func(n parser.Node) (bool, bool) {
			if name := nilTestedIvar(n); name != "" && !slices.Contains(tested, name) {
				tested = append(tested, name)
			}
			return false, !opensScope(n)
		})
	}
	return c.notAssigned(cls, tested)
}

// notAssigned are the names some path through the initialize cls answers to leaves unwritten.
func (c *Compiler) notAssigned(cls *Class, names []string) []string {
	if len(names) == 0 {
		return nil
	}
	var set []string
	if e := cls.lookup("initialize"); e != nil {
		set = c.ivarsAssigned(cls, e.M, map[ivarInitKey][]string{}, map[*Method]bool{})
	}
	return slices.DeleteFunc(names, func(name string) bool { return slices.Contains(set, name) })
}

// nilTestedIvar is the ivar n tests for nil: `if @x`, `@x ? a : b`, `@x && y`, `@x || y`, `!@x`, `@x.nil?`, `@x&.m`.
func nilTestedIvar(n parser.Node) string {
	var v parser.Node
	switch n := n.(type) {
	case *parser.IfNode:
		v = n.Predicate
	case *parser.UnlessNode:
		v = n.Predicate
	case *parser.AndNode:
		v = n.Left
	case *parser.OrNode:
		v = n.Left
	case *parser.CallNode:
		if n.Name == "nil?" || n.Name == "!" || n.IsSAFE_NAVIGATION() {
			v = n.Receiver
		}
	}
	if r, ok := v.(*parser.InstanceVariableReadNode); ok {
		return r.Name
	}
	return ""
}

// initWrites: a non-nil ivar initialize's statements set is no read-first nil for methods initialize cannot run (decision 394).
type initWrites struct {
	cls         *Class
	ivars, runs map[string]bool
}

func (c *Compiler) initWritesOf(cls *Class) *initWrites {
	if w := c.initWrites[cls]; w != nil {
		return w
	}
	w := &initWrites{cls: cls, ivars: map[string]bool{}, runs: map[string]bool{"initialize": true}}
	if c.initWrites == nil {
		c.initWrites = map[*Class]*initWrites{}
	}
	c.initWrites[cls] = w
	for k := cls; k != nil; k = k.Super {
		w.run(k.Methods["initialize"])
	}
	w.settle(cls.Methods["initialize"], map[*Method]bool{})
	return w
}

// find is the method name self calls in cls.
func (w *initWrites) find(name string) *Method {
	for k := w.cls; k != nil; k = k.Super {
		if m := k.Methods[name]; m != nil {
			return m
		}
	}
	return nil
}

// run notes every method m can call on self, transitively.
func (w *initWrites) run(m *Method) {
	if m == nil || m.Node == nil {
		return
	}
	walkNode(m.Node.Body, func(n parser.Node) (bool, bool) {
		if call, ok := n.(*parser.CallNode); ok && selfCall(call) && !w.runs[call.Name] {
			w.runs[call.Name] = true
			w.run(w.find(call.Name))
		}
		return false, !opensScope(n)
	})
}

// settle notes the ivars m's statements set to a non-nil value, and those of the self calls that are statements.
func (w *initWrites) settle(m *Method, seen map[*Method]bool) {
	if m == nil || m.Node == nil || seen[m] {
		return
	}
	seen[m] = true
	body, ok := m.Node.Body.(*parser.StatementsNode)
	if !ok {
		return
	}
	for _, st := range body.Body {
		switch st := st.(type) {
		case *parser.InstanceVariableWriteNode:
			var names []string
			var v parser.Node = st
			for iw, ok := v.(*parser.InstanceVariableWriteNode); ok; iw, ok = v.(*parser.InstanceVariableWriteNode) {
				names, v = append(names, iw.Name), iw.Value // `@a = @b = 0` writes both
			}
			if nonNilValue(v) { // `@tree = opts[:tree]` may store nil: a read after it may see nil
				for _, name := range names {
					w.ivars[name] = true
				}
			}
		case *parser.CallNode:
			if st.Receiver == nil && st.Block == nil {
				w.settle(w.find(st.Name), seen)
			}
		}
	}
}

// nonNilValue is a value that is never nil: a literal other than nil, or a constant's `new`.
func nonNilValue(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.IntegerNode, *parser.FloatNode, *parser.StringNode, *parser.InterpolatedStringNode, *parser.SymbolNode,
		*parser.TrueNode, *parser.FalseNode, *parser.ArrayNode, *parser.HashNode:
		return true
	case *parser.CallNode:
		switch n.Receiver.(type) {
		case *parser.ConstantReadNode, *parser.ConstantPathNode:
			return n.Name == "new"
		}
	}
	return false
}

// selfCall is a call on self, implicit or explicit.
func selfCall(n *parser.CallNode) bool {
	_, self := n.Receiver.(*parser.SelfNode)
	return n.Receiver == nil || self
}

// hoistReadIvars gives a class that reads an ivar only its subclasses write (minitest's outer describe's teardown,
// `@io.close if @io`, over nested describes that open it) the subclass's field, nilable: in its own instances it is
// nil, as in MRI (decision 574).
func (c *Compiler) hoistReadIvars() {
	for _, cls := range c.classList {
		if !cls.isStruct() || len(cls.Subclasses) == 0 {
			continue
		}
		for _, m := range cls.MethodList {
			d := m.Node
			if d == nil || m.Owner != cls || d.Body == nil {
				continue
			}
			walkNode(d.Body, func(n parser.Node) (bool, bool) {
				if r, ok := n.(*parser.InstanceVariableReadNode); ok && c.findIvar(cls, r.Name) == nil {
					c.subclassIvar(cls, r.Name)
				}
				return false, !opensScope(n)
			})
		}
	}
}
