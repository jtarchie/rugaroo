package compiler

import (
	"cmp"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A nil slot (decision 625) is an unannotated method whose own body answers nothing (empty, nil, or only a raise) and
// which other definitions override: the hook and the abstract method of Ruby. Each unannotated override infers its own
// return, and a definition's return is the join of what any definition a call to it can reach answers, which is how the
// type graph types that call (callOn).

// slotRoot is the definition the unannotated override m takes its signature from, through each unannotated one between;
// m itself when it overrides none.
func slotRoot(m *Method) *Method {
	for m.inherited != nil && m.inherited != m && m.inherited.inferRet && !m.retTentative && m.inferRet {
		m = m.inherited
	}
	return m
}

// slotDepth is how many definitions lie between m and its slot's root.
func slotDepth(m *Method) int {
	n := 0
	for r := slotRoot(m); m != r; m = m.inherited {
		n++
	}
	return n
}

// slotOpens reports a def whose nil value is no answer for its overrides: unannotated, overridden, the program's own or
// one the program overrides (a gem's overrides of its own are typeAbstracts'), and called somewhere for its value.
func (c *Compiler) slotOpens(m *Method) bool {
	if m.Kind != kindDef || m.Owner == nil || m.Node == nil || m.File.isPrelude() || m.Iterator || m.generic() || m.superBridge || m.hintRet != nil || m.retTentative {
		return false
	}
	defs := c.slotDefs(m)
	return len(defs) > 1 && slices.ContainsFunc(defs, func(d *Method) bool { return d.File != nil && c.userFile(d.File) }) && c.overrideRead(slotName(m))
}

// inferFromRoot infers the slot m is an override in from its root, reporting whether that typed m.
func (c *Compiler) inferFromRoot(m *Method) bool {
	if m.solving { // a body reads its own nil slot: settle types it
		slotRoot(m).recursed = true
		c.errorf(m.File, m.Node, "method %s is recursive; annotate its return type (`# @rbs return: T`)", m.Name)
	}
	r := slotRoot(m)
	if r == m || r.inferring || r.Ret != nil && r.slotOwn == nil {
		return false
	}
	r.Ret = nil
	c.inferRet(r)
	return m.Ret != nil
}

// slotName is the name m is called by: a def a prepended module's copy replaced has a hidden one (decision 199).
func slotName(m *Method) string {
	for _, o := range m.Owner.MethodList {
		if o.superTarget == m {
			return slotName(o)
		}
	}
	return m.Name
}

// slotDefs are the definitions a call to m on a value of its class or module can run, m's own first.
func (c *Compiler) slotDefs(m *Method) []*Method { return slotDefsIn(m, c.inheritors(m.Owner)) }

// slotDefsIn is slotDefs given the inheritors of m's class.
func slotDefsIn(m *Method, inheritors []*Class) []*Method {
	out := []*Method{m}
	name := slotName(m)
	for _, k := range inheritors {
		if e := k.lookup(name); e != nil && !k.isTemplate() && !slices.Contains(out, e.M) {
			out = append(out, e.M)
		}
	}
	return out
}

// inheritors are cls and the classes and modules that have it as an ancestor. The answer is kept once link has fixed the
// classes, as long as none is added: codegen asks for every method (8% of a Sinatra suite's compile).
func (c *Compiler) inheritors(cls *Class) []*Class {
	if !cls.shapeFixed {
		return c.findInheritors(cls)
	}
	if c.inheritedAt != len(c.classList) {
		c.inherited, c.inheritedAt = map[*Class][]*Class{}, len(c.classList)
	}
	out, ok := c.inherited[cls]
	if !ok {
		out = c.findInheritors(cls)
		c.inherited[cls] = out
	}
	return slices.Clip(out)
}

func (c *Compiler) findInheritors(cls *Class) []*Class {
	out := []*Class{cls}
	for _, k := range c.classList {
		if k != cls && k.isSubclassOf(cls) {
			out = append(out, k)
		}
	}
	return out
}

// overrideRead reports that something may read the result of a call to name. One nothing reads keeps its nil slot, so
// `setup` and `teardown` hooks cost no conversions.
func (c *Compiler) overrideRead(name string) bool {
	if c.env.Library {
		return true
	}
	if c.slotReads == nil {
		c.slotReads = c.collectSlotReads()
	}
	return c.slotReads[name] > 0 || c.slotReads["super "+name] > 0 || c.slotReads[anyName] > 0
}

// anyName is the key collectSlotReads marks for a call whose method name only the run knows.
const anyName = "send *"

func (c *Compiler) collectSlotReads() map[string]int {
	reads := map[string]int{}
	for _, n := range implicitNames {
		reads[n] = 1
	}
	for _, cls := range c.classList {
		if cls.File == nil || cls.File.isPrelude() { // a core or library method's name: its callers may be Go helpers
			for _, m := range cls.MethodList {
				if m.File == nil || m.File.isPrelude() {
					reads[m.Name] = 1
				}
			}
		}
	}
	var roots []parser.Node
	for _, f := range c.codeFiles() {
		if f != nil && f.Root != nil && !f.isPrelude() {
			roots = append(roots, f.Root)
		}
	}
	for _, m := range c.userMethods() { // one parsed apart from its file (a class_eval of source)
		if m.Node != nil {
			roots = append(roots, m.Node)
		}
	}
	for _, root := range roots {
		callsUsed(root, reads)
		walkNode(root, func(x parser.Node) (bool, bool) {
			switch x := x.(type) {
			case *parser.SymbolNode:
				reads[x.Unescaped.Value] = 1
			case *parser.StringNode:
				reads[x.Unescaped.Value] = 1
			case *parser.CallOperatorWriteNode:
				reads[x.ReadName] = 1
			case *parser.CallOrWriteNode:
				reads[x.ReadName] = 1
			case *parser.CallAndWriteNode:
				reads[x.ReadName] = 1
			case *parser.CallNode:
				if as := callArgs(x); reflectiveCalls[x.Name] && x.Name != "const_get" && x.Name != "define_method" && len(as) > 0 {
					switch as[0].(type) {
					case *parser.SymbolNode, *parser.StringNode:
					default:
						reads[anyName] = 1
					}
				}
			}
			return false, true
		})
	}
	return reads
}

// slotSolve is one nil slot being typed.
type slotSolve struct {
	c    *Compiler
	root *Method
	name string
	defs []*Method        // root and the unannotated overrides that take their signature from it
	own  map[*Method]Type // what each one's body answers; nil: never returns, or not known yet
}

// solveSlot types root, whose own body answers ret, and every unannotated override of it when that is a nil slot, and
// reports whether it was. noReturns: nothing the body returns was found, as when it only raises.
func (c *Compiler) solveSlot(root *Method, ret Type, noReturns bool) bool {
	if root.voidRet != nil {
		return c.solveVoid(root, ret, noReturns)
	}
	if !isNil(ret) || !c.slotOpens(root) {
		return false
	}
	c.solveDefs(root, ret, noReturns)
	return true
}

// solveDefs types the slot of root, whose own body answers ret.
func (c *Compiler) solveDefs(root *Method, ret Type, noReturns bool) {
	s := &slotSolve{c: c, root: root, name: slotName(root), own: map[*Method]Type{}}
	if !noReturns || root.Node.Body == nil || !endsInRaise(root.Node.Body) {
		s.own[root] = ret
	}
	var others []*Method
	for _, m := range c.slotDefs(root) {
		if m == root || m.Kind == kindDef && slotRoot(m) == root {
			s.defs = append(s.defs, m)
		} else {
			others = append(others, m)
		}
	}
	slices.SortStableFunc(s.defs, func(a, b *Method) int { return cmp.Compare(slotDepth(a), slotDepth(b)) }) // a super's target first
	root.slotOwn = ret
	for _, m := range s.defs {
		m.solving = true
		if m != root {
			m.Ret, m.slotOwn = nil, nil
		}
	}
	done := false
	defer func() {
		for _, m := range s.defs {
			m.solving = false
			if !done {
				m.Ret, m.slotOwn = nil, nil
			}
		}
	}()
	for _, m := range others {
		c.inferRet(m)
		m.ownRet = m.ownRet || m.inferRet
	}
	root.recursed = false
	err := s.bodies(false)
	if err != nil {
		if !root.recursed {
			panic(*err)
		}
		s.settle()
	}
	s.finish()
	done = true
}

// bodies infers each override's own value. With drop, a statement that fails (it needs a value of the slot nothing has
// typed yet) drops out, as in a recursive method's first pass (decision 355).
func (s *slotSolve) bodies(drop bool) *compileError {
	for _, m := range s.defs {
		if m == s.root {
			continue
		}
		var t Type
		err := catchCompileError(func() { t = s.c.slotBody(m, drop) })
		if err != nil {
			switch {
			case s.root.recursed && !s.c.gemFile(m.File):
				return err
			case s.c.round: // as retFailed's
				t, m.retWhy = s.c.awaited(pendRound), "body fails with its parameters untyped (inference round)"
			case s.c.gemFile(m.File):
				t, m.retWhy = TAny{}, "body does not compile under its nil slot"
			default:
				return err
			}
		}
		s.own[m] = t
		m.slotOwn = t
		if t == nil && !drop {
			m.slotOwn = TNil{}
		}
	}
	return nil
}

// settle types a slot whose overrides call it (`def eval = @l.eval + @r.eval`): the first pass takes the values that do
// not need it, then each pass types the bodies against the last one's answer until it stands.
func (s *slotSolve) settle() {
	c := s.c
	var fresh []*Method
	for _, m := range c.inferredMethods() {
		if m.Ret == nil && !m.solving {
			fresh = append(fresh, m)
		}
	}
	err := s.bodies(true)
	if err != nil {
		panic(*err)
	}
	for range 5 {
		if s.joined(s.root) == nil {
			break
		}
		for _, m := range s.defs {
			if m.Ret = s.joined(m); m.Ret == nil {
				m.Ret = s.joined(s.root)
			}
		}
		for _, m := range fresh { // typed against the last answer
			m.Ret = nil
		}
		was := make(map[*Method]string, len(s.own))
		for m, t := range s.own {
			was[m] = typeString(t)
		}
		err = s.bodies(false)
		if err != nil {
			panic(*err)
		}
		same := true
		for m, t := range s.own {
			same = same && was[m] == typeString(t)
		}
		if same {
			return
		}
	}
	c.errorf(s.root.File, s.root.Node, "%s answers nothing itself, and what its overrides return depends on calling it; annotate its return type (`# @rbs return: T`, or `untyped`)", methodLabel(s.root))
}

// joined is what a call to m may answer: its own value and that of each definition below it. nil: nothing is known.
func (s *slotSolve) joined(m *Method) Type {
	defs := s.c.slotDefs(m)
	if e := m.Owner.lookup(s.name); e == nil || e.M != m { // only a prepended copy's super reaches it
		defs = defs[:1]
	}
	if len(defs) == 1 {
		return s.own[m]
	}
	var out Type
	for _, d := range defs {
		t, in := s.own[d]
		if !in && !slices.Contains(s.defs, d) {
			t = d.Ret
		}
		switch {
		case t == nil && (in || slices.Contains(s.defs, d)):
			continue
		case isVoid(t):
			t = TNil{}
		case mentionsSelf(t):
			t = subst(t, map[string]Type{"Self": TClass{C: d.Owner}})
		}
		if out == nil {
			out = t
		} else {
			out = joinUnion(out, t)
		}
	}
	return out
}

// finish gives each definition its return: the join below it, so an adapter turns the narrower value of an override into
// the slot's (decision 8). Where no adapter fits (a block, a rest
// parameter, a module's override of a module's method), all of them take the root's.
func (s *slotSolve) finish() {
	uniform := slices.ContainsFunc(s.defs, func(m *Method) bool {
		return m != s.root && m.Owner.IsModule || m.Block != nil || slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest })
	})
	rets := make([]Type, len(s.defs))
	for i, m := range s.defs {
		t := s.joined(m)
		if uniform {
			t = s.joined(s.root)
		}
		if t == nil {
			t = TNil{}
		}
		rets[i] = t
	}
	if s.root.voidRet != nil && !slices.ContainsFunc(rets, func(t Type) bool { return !isNil(t) }) { // nothing to answer after all
		for _, m := range s.defs {
			m.Ret, m.slotOwn, m.ownRet = TNil{}, nil, s.root.inherited != nil
		}
		return
	}
	for i, m := range s.defs {
		m.Ret, m.ownRet = rets[i], !uniform || s.root.voidRet != nil && s.root.inherited != nil // over a core method's void slot, which none of them fit
	}
}

// slotBody is the type the body of m, an override of a nil slot, returns; nil when it only raises, or with drop when
// nothing it returns is known.
func (c *Compiler) slotBody(m *Method, drop bool) Type {
	was := m.inferring
	m.inferring = true
	c.retStack = append(c.retStack, m)
	defer func() { m.inferring = was; c.retStack = c.retStack[:len(c.retStack)-1] }()
	nw := len(c.Warnings)
	defer func() { c.dropWarnings(nw) }() // emitMethod warns for real
	var ts []Type
	c.walkReturns(c.newFctx(m.File, m.Owner, m), drop, &ts)
	if drop {
		return joinReturns(nil, ts)
	}
	if len(ts) == 0 && m.Node.Body != nil && endsInRaise(m.Node.Body) {
		return nil
	}
	return c.joinReturns(m, ts, TNil{})
}

// slotSuper is the value of super into e's method, r: what that body answers, not what the overrides its return was
// widened for do. A nil slot's own is nil.
func (f *fctx) slotSuper(n parser.Node, m *Method, r expr) expr {
	own := m.slotOwn
	if own == nil || m.Ret != nil && typeEq(own, m.Ret) || mentionsSelf(own) || r.noreturn {
		return r
	}
	if isVoid(own) {
		if !noGo(r.x) {
			f.exprStmt(nodeOf(r))
		}
		return expr{x: leaf("nil"), typ: TNil{}}
	}
	if m.Ret == nil { // still being solved
		return withNode(r.x, own)
	}
	boxed := expr{x: f.pinX(f.coerce(n, r, TAny{})), typ: TAny{}}
	return withNode(f.coerce(n, boxed, own), own)
}
