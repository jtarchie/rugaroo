package compiler

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// RUGAROO_TYPEGRAPH spike: does Crystal-style propagation with a cheap evaluator agree with codegen-driven inference?

// tgNode is one slot of the graph: a parameter, a return, a local, an ivar or a yield.
type tgNode struct {
	from    string // file:line of the first typed flow into a parameter slot
	t       Type
	readers map[*Method]bool
	order   []*Method // readers in the order they first read: a map's order would make the work list, and so the solve, differ run to run
	evals   int
	differ  bool // its flows are not all one type, nil aside
}

type typeGraph struct {
	blockVals      map[*parser.BlockNode]Type // what each literal block last evaluated to, for catchType
	catches        map[string]Type            // each typed catch by callKey, nil where its value stays untyped
	dynSends       map[*parser.CallNode]*File // sends on an untyped receiver that may write an attr (deadwriters.go)
	named          map[string]namedRead       // the ivars read by name (namedivartypes.go)
	mixed          map[mixedKey][]*Method     // overriders' answer for a module, while the class list is mixedN long
	mixedN         int
	c              *Compiler
	solving        bool              // lambdas joined in one slot alias each other only while the graph solves
	shadowed       map[string]string // a block parameter's name to its own slot's while the block's body is walked: `|x|` is the block's x, not the method's local
	joinWhy        string            // the report's: why the last join gave untyped
	nodes          map[string]*tgNode
	queue          []*Method
	queued         map[*Method]bool
	evals          map[*Method]int
	cur            *Method
	gaps           map[string]int
	blkSelf        Type // self inside a literal block whose method rebinds it (`[self: C]`), else nil
	methods        []*Method
	last           string             // the latest gap: why the next slot to turn untyped did (a guess, for the report)
	whyAny         map[string]string  // each untyped slot's
	bodies         map[string]*Method // a class body inside a top-level body, as a method of the class's metaclass
	callWhy        map[*parser.CallNode]string
	symBlocks      map[*parser.BlockArgumentNode]*parser.BlockNode // blockOf's block for each `&:name`
	rewrites       map[*parser.CallNode]parser.Node                // call0: lastMatchRewrite's node for a call
	implicitParams map[parser.Node]*parser.ParametersNode          // blockParams' list for each `_1` or `it` block
	lastMatchIn    map[*Method]bool                                // matchSet: whether a method's frame reads $~
	inInit         map[string]bool                                 // class+ivar: initialize assigns it
	resolved       bool
	writers        map[string][]*Method
	blockSeen      map[*parser.BlockNode]bool // blocks a call rule walked, in the call being evaluated
	uses           map[string]Type            // RUGAROO_TYPEGRAPH_CHECK: each gem call's argument by "file:line\tparameter key"
	at             string                     // file:line of the statement being evaluated (the report)
	lambdas        map[lambdaSrc]int          // lambda literals seen: how many parameters each takes
	lambdaArgc     map[lambdaSrc]map[int]bool
	lamAlias       map[lambdaSrc]lambdaSrc
	lamSlots       map[lambdaSrc]int                                  // per root: the most parameters one of its lambdas has
	looseLams      map[lambdaSrc]bool                                 // roots of lambdas that hold a proc: a call may pass fewer arguments
	forwards       map[*Method]string                                 // forwardedRest's answers
	lamSplats      map[lambdaSrc]bool                                 // roots of aliased lambdas, one of which splits a lone Array (decision 546)
	lamIn          map[lambdaSrc]*Method                              // the method each lambda literal is written in
	preludePending map[*Method]bool                                   // core methods with parameters typed from use that a call reached
	recs           map[pendingKey]*recAcc                             // options-Hash shapes the calls of each parameter pass
	gemKey         map[pendingKey]bool                                // parameters of gem methods
	nar            map[string]Type                                    // what a nil check or an is_a? holds for a local or ivar at this point of the walk
	unset          map[*Method]map[*parser.LocalVariableReadNode]bool // unsetReads, per method
	namedSends     map[*parser.CallNode]*File                         // a gem's sends whose name is not written in the call
	sendNames      map[*parser.CallNode]func(name string) bool        // the names nameSends bounded each of them to
	recUses        map[recUseKey]*recUse                              // what a def does with a local that may be a record
	readRecv       map[*parser.CallNode]Type                          // the receiver of each call without arguments, as last evaluated (fillReader)
	kills          []tgKill                                           // narrowings a write ended since the method's walk began, innermost construct last
	loops          []map[string]Type                                  // what was known at each enclosing loop or block body's start
	seen           *tgRecord                                          // RUGAROO_CODEGEN_CHECK only
	lits           []bool                                             // the call flowArgs binds: which positional arguments are Array literals (decision 538)
	idle           []bool                                             // the call flowArgs binds: which arguments no call reaches (idleArgs)
	litArg, lit    bool                                               // flowParam's argument is one; the flow into its p: slot is
	fresh          map[pendingKey]bool                                // parameters litParam typed
}

// tgKill is a local or ivar whose narrowing a write ended; fixed when a block wrote it, which may run any time later.
type tgKill struct {
	name  string
	fixed bool
}

// tgRecord: the settled graph's node values, callees and slots, so RUGAROO_CODEGEN_CHECK can say where codegen parts from it.
type tgRecord struct {
	vals   map[parser.Node]Type
	callee map[*parser.CallNode]*Method
	slots  map[string]Type
}

const tgMaxDepth = 6 // containers nested deeper are untyped

const tgMaxSteps = 50 // evaluations a method on average before the solve is reported as not settling (rubocop: under 4)

const tgMaxEvals = 40 // a method re-evaluated this often widens its slots to untyped: a finite lattice in practice

// fillFromGraph gives every parameter typed from use the graph's type: untyped where the graph has a gap, nothing
// where no call reached it (the final compile then treats it as the rounds' uncalled parameter).
func (c *Compiler) fillFromGraph(inf *inference) {
	g, took, steps := c.solveTypeGraph()
	inf.callRecv, inf.recvKey, inf.RecvAt, inf.recvUsed, inf.recvMiss, inf.recvBad = c.callRecv, c.recvKey, nil, nil, nil, false // the final pass looks these up afresh
	if inf.Types == nil {
		inf.Types = map[pendingKey]Type{}
	}
	typed, untyped := 0, 0
	inf.fresh, inf.mixable = nil, nil
	for _, m := range g.pendingMethods() {
		for _, p := range m.Params {
			pt := g.param(p.Pending, false)
			if p.Pending == "" || pt == nil {
				continue
			}
			t := c.paramResult(inf, m, p.Pending, pt)
			if isAny(t) && m.File != nil && !m.File.isPrelude() && !c.gemFile(m.File) {
				untyped++ // user code: left for the compiler, which warns that no call types it (decision 146)
				g.noteWhy(inf, p.Pending)
				delete(inf.Types, p.Pending) // a demoted solve's earlier type must not stand (decision 538)
				continue
			}
			g.noteMixable(inf, p.Pending, t)
			if isAny(t) {
				untyped++
				g.noteWhy(inf, p.Pending)
			} else {
				typed++
			}
			if n := g.nodes[paramSlot(p.Pending)]; n != nil && n.from != "" {
				if inf.From == nil {
					inf.From = map[pendingKey]string{}
				}
				inf.From[p.Pending] = n.from
			}
			if holdsUnion(t) && m.File != nil && !c.gemFile(m.File) {
				inf.graphUnions = true
			}
			inf.Types[p.Pending] = t
		}
	}
	if len(g.fresh) > 0 {
		inf.fresh = maps.Clone(g.fresh)
	}
	g.fillLambdas(inf)
	for k, t := range g.catches {
		if key := pendingKey("catch:" + k); t == nil {
			delete(inf.Types, key)
		} else {
			inf.Types[key] = t
		}
	}
	g.fillShapes(inf)
	g.dump(inf)
	for k, n := range g.nodes { // a stored block's self, from where it ran
		if key, ok := strings.CutPrefix(k, "s:"); ok && n.t != nil && complete(n.t) && !holdsAny(n.t) {
			inf.Types[pendingKey(key)] = n.t
		}
	}
	inf.ModIvars = g.modIvars()
	inf.ClassVars = g.classVars()
	inf.OpenIvars = g.openIvars()
	inf.NamedIvars = g.namedIvars()
	inf.NilIvars = g.nilIvars()
	inf.DeadWriters = g.deadWriters()
	inf.OverrideRets = g.overrideRets()
	inf.Rets = g.ownRets()
	blocks := g.fillBlocks(inf)
	if g.seen != nil {
		g.seen.slots = map[string]Type{}
		for k, n := range g.nodes {
			g.seen.slots[k] = n.t
		}
		inf.seen = g.seen
	}
	if c.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: typegraph only: %d block parameters; ", blocks)
		fmt.Fprintf(os.Stderr, "rugaroo: typegraph only: %d parameters typed, %d untyped, %d evaluations, %v\n", typed, untyped, steps, took.Round(time.Millisecond))
	}
}

// openStrParams leaves the gem parameters a user's mutable String reaches untyped, so it goes in by reference (decision 618).
func (g *typeGraph) openStrParams() {
	for k := range g.c.strGem {
		if k == "" {
			continue
		}
		g.node(paramSlot(k)).t = TAny{}
		g.whyAny[paramSlot(k)] = "it takes a mutable String (decision 618)"
	}
}

func (c *Compiler) solveTypeGraph() (*typeGraph, time.Duration, int) {
	c.callRecv, c.recvKey, c.sendNames = map[*parser.CallNode]Type{}, map[string]Type{}, nil // a solve after a repair retypes receivers: the name sets follow it
	g := &typeGraph{c: c, nodes: map[string]*tgNode{}, queued: map[*Method]bool{}, evals: map[*Method]int{}, gaps: map[string]int{}, whyAny: map[string]string{}, bodies: map[string]*Method{}, callWhy: map[*parser.CallNode]string{}, inInit: map[string]bool{}, blockSeen: map[*parser.BlockNode]bool{}, blockVals: map[*parser.BlockNode]Type{}, catches: map[string]Type{}, lambdas: map[lambdaSrc]int{}, lamSlots: map[lambdaSrc]int{}, lambdaArgc: map[lambdaSrc]map[int]bool{}, lamAlias: map[lambdaSrc]lambdaSrc{}, lamIn: map[lambdaSrc]*Method{}, preludePending: map[*Method]bool{}, recs: map[pendingKey]*recAcc{}, gemKey: map[pendingKey]bool{}, fresh: map[pendingKey]bool{}}
	if c.env.CodegenCheck {
		g.seen = &tgRecord{vals: map[parser.Node]Type{}, callee: map[*parser.CallNode]*Method{}}
	}
	pendingFiles := map[*File]bool{} // core-library files written in Ruby with parameters typed from use (prism.rb): their bodies call each other
	for _, m := range c.allMethods() {
		if m.File != nil && m.File.isPrelude() && slices.ContainsFunc(m.Params, func(p Param) bool { return p.Pending != "" }) {
			pendingFiles[m.File] = true
		}
	}
	for _, m := range c.allMethods() {
		if m.File != nil && c.gemFile(m.File) {
			for _, p := range m.Params {
				if p.Pending != "" {
					g.gemKey[p.Pending] = true
				}
			}
		}
		if m.Owner != nil && m.Owner.isTemplate() { // a template is never compiled: its instances are (decision 308)
			continue
		}
		if m.Kind == kindDef && m.Node != nil && m.Node.Body != nil && m.File != nil && (!m.File.isPrelude() || pendingFiles[m.File]) {
			g.methods = append(g.methods, m)
			g.enqueue(m)
		}
	}
	_, bodies := c.mainBodies()
	for i, b := range bodies { // the program's top level calls into its methods: without it their parameters see no arguments
		if len(b.stmts) == 0 || b.f == nil {
			continue
		}
		loc := b.stmts[0].GetLocation()
		mm := &Method{Name: fmt.Sprintf("<main %d>", i), Kind: kindDef, Node: &parser.DefNode{Location: loc, Body: &parser.StatementsNode{Location: loc, Body: b.stmts}}}
		mm.File = b.f
		g.methods = append(g.methods, mm)
		g.enqueue(mm)
	}
	start := time.Now()
	steps := 0
	if c.infer != nil {
		for k := range c.infer.GraphForce {
			g.node(paramSlot(k)).t = TAny{}
			g.whyAny[paramSlot(k)] = "its method did not compile with it typed"
		}
	}
	g.openStrParams()
	g.solving = true
	defer func() { g.solving, g.shadowed = false, nil }()
	run := func() {
		for len(g.queue) > 0 {
			m := g.queue[0]
			g.queue = g.queue[1:]
			g.queued[m] = false
			g.evals[m]++
			g.evalMethod(m)
			steps++
			g.watch(steps)
		}
	}
	run()
	if g.nameSends() {
		run()
	}
	g.uses = checkUses()
	g.resolved = true // what is still not known is untyped from here on, as the rounds' last phase has it
	for _, m := range g.methods {
		g.enqueue(m)
	}
	run()
	took := time.Since(start)
	for _, m := range g.pendingMethods() { // each parameter's slot now holds its final type, dynamic uses joined in
		for _, p := range m.Params {
			if t := g.param(p.Pending, false); p.Pending != "" && t != nil {
				g.settle(p.Pending, t)
			}
		}
	}
	return g, took, steps
}

// allMethods includes the top level's defs, which no class holds.
func (c *Compiler) allMethods() []*Method {
	out := slices.Clone(c.topDefList)
	for _, cls := range c.classList {
		out = append(out, cls.MethodList...)
	}
	return out
}

func (g *typeGraph) enqueue(m *Method) {
	if !g.queued[m] {
		g.queued[m] = true
		g.queue = append(g.queue, m)
	}
}

func (g *typeGraph) node(k string) *tgNode {
	n := g.nodes[k]
	if n == nil {
		n = &tgNode{readers: map[*Method]bool{}}
		g.nodes[k] = n
	}
	return n
}

// read registers the reader so a later change to the slot re-evaluates it, as Crystal's observers do.
func (g *typeGraph) read(k string) Type {
	n := g.node(k)
	if g.cur != nil && !n.readers[g.cur] {
		n.readers[g.cur] = true
		n.order = append(n.order, g.cur)
	}
	return n.t
}

// flow joins t into slot k; a change re-queues every method that read k.
func (g *typeGraph) flow(k string, t Type) {
	if t == nil {
		return
	}
	if isVoid(t) { // a call for its effect, used as a value: nil
		t = TNil{}
	}
	t = g.closeTemplate(t)
	g.markNonLit(k)
	t = g.stableGem(k, t)
	if g.noOptStore(k) { // its callers pass the element without nil: a T? stored or passed in is checked at run time
		t = stripArgOpts(t)
	}
	if typeDepth(t) > tgMaxDepth { // a type that nests as it flows round a cycle (`f([x])` from f): untyped, or it never settles
		g.last = "a type nested deeper than " + strconv.Itoa(tgMaxDepth)
		t = TAny{}
	}
	n := g.node(k)
	if n.t == nil && g.at != "" && strings.HasPrefix(k, "p:") && !isAny(t) && !isNil(t) {
		n.from = g.at // the first call that typed it, for a mismatch's message
	}
	g.show(k, t)
	if n.t != nil && g.noUnion(k) {
		if j := g.join(n.t, t); holdsUnion(j) && !holdsUnion(n.t) && !holdsUnion(t) {
			return // demoted (decision 150): a use with no common class is left out, its call reports the mismatch
		}
	}
	n.differ = n.differ || n.t != nil && !isNil(n.t) && !isNil(t) && !typeEq(stripOpt(n.t), stripOpt(t))
	var nt Type
	switch {
	case n.t == nil:
		nt = t
	case n.evals > tgMaxEvals:
		nt = TAny{}
	default:
		nt = g.slotJoin(k, n.t, t)
	}
	if n.t != nil && typeEq(nt, n.t) && holdsUnknown(nt) == holdsUnknown(n.t) {
		return
	}
	if isAny(nt) && !isAny(t) && g.joinWhy != "" {
		g.last, g.joinWhy = g.joinWhy, ""
	}
	if isAny(nt) && !isUnknown(nt) && g.whyAny[k] == "" {
		if g.last == "" {
			g.last = "two types with no join: " + tgString(n.t) + " and " + tgString(t)
		}
		if n.evals > tgMaxEvals {
			g.last = "changed too often"
		}
		g.whyAny[k] = g.last + " @" + g.at
	}
	n.t = nt
	n.evals++
	for _, m := range n.order {
		g.enqueue(m)
	}
}

// stableGem is t, or untyped where RUGAROO_STABLE_GEMS is set and t would name a class of the program's own in a gem's parameter.
func (g *typeGraph) stableGem(k string, t Type) Type {
	if !g.c.env.StableGems || len(k) < 3 || !g.gemKey[pendingKey(k[2:])] || !typeHolds(t, inUnions|inProcs, g.ownClass) {
		return t
	}
	g.last = "it is the program's own class (decision 636)"
	return TAny{}
}

// ownClass reports a class of the program's own files, or its class object.
func (g *typeGraph) ownClass(t Type) bool {
	c := classOf(t)
	return c != nil && c.File != nil && !c.File.isPrelude() && !g.c.gemFile(c.File)
}

// settle makes t parameter k's final type, noting a literal union (decision 538) in place of its p: join.
func (g *typeGraph) settle(k pendingKey, t Type) {
	n := g.node(paramSlot(k))
	if g.litParam(k, n.t, false) != nil {
		g.fresh[k] = true
	}
	n.t = t
}

func paramSlot(k pendingKey) string  { return "p:" + string(k) }
func dynSlot(k pendingKey) string    { return "d:" + string(k) }
func mixedSlot(k pendingKey) string  { return "x:" + string(k) }
func weakSlot(k pendingKey) string   { return "w:" + string(k) }
func litSlot(k pendingKey) string    { return "f:" + string(k) }
func nonLitSlot(k pendingKey) string { return "n:" + string(k) }

// litParam: the f: union for a parameter only Array literals reach, where the p: join went untyped (decision 538).
func (g *typeGraph) litParam(k pendingKey, s Type, read bool) Type {
	if s == nil || isAny(s) || g.c.infer != nil && (g.c.infer.NoUnion[k] || g.c.infer.NoFresh[k]) {
		return nil
	}
	f := g.peek(litSlot(k), read)
	if f == nil || g.peek(nonLitSlot(k), read) != nil || g.peek(dynSlot(k), read) != nil || !holdsUnion(f) || holdsUnion(s) {
		return nil
	}
	return f
}

// markNonLit notes a use of a parameter that is not an Array literal passed straight in (its n: slot).
func (g *typeGraph) markNonLit(k string) {
	if !g.lit && (strings.HasPrefix(k, "p:") || strings.HasPrefix(k, "w:")) {
		g.flow("n:"+k[2:], TNil{})
	}
}

// slotJoin is the join for slot k: an f: slot keeps literals' element unions.
func (g *typeGraph) slotJoin(k string, a, b Type) Type {
	if strings.HasPrefix(k, "f:") {
		return g.litJoin(a, b)
	}
	return g.join(a, b)
}

// litJoin keeps plain-class element unions that tgJoin would make untyped, since a fresh literal is never a copy (decision 538).
func (g *typeGraph) litJoin(a, b Type) Type {
	ca, ok1 := a.(TClass)
	cb, ok2 := b.(TClass)
	if ok1 && ok2 && ca.C == cb.C && ca.C.RubyName == "Array" && len(ca.Args) == 1 && len(cb.Args) == 1 {
		if j := g.join(ca.Args[0], cb.Args[0]); plainMembers(j) {
			return TClass{C: ca.C, Args: []Type{j}}
		}
	}
	return g.join(a, b)
}

// plainMembers: t is a plain class, nil, or a union (or optional) of them.
func plainMembers(t Type) bool {
	ms := []Type{stripOpt(t)}
	if u, ok := ms[0].(TUnion); ok {
		ms = u.Members
	}
	for _, m := range ms {
		switch m := m.(type) {
		case TNil:
		case TClass:
			if len(m.Args) > 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// literalArgs marks which arguments of a call from program code to a program method are Array literals (no splat).
func (g *typeGraph) literalArgs(m, callee *Method, n *parser.CallNode, args []Type) []bool {
	if !g.userCode(m) || !g.userCode(callee) || len(callArgs(n)) != len(args) { // args not the node's own: no position to trust
		return nil
	}
	var lits []bool
	for i, a := range callArgs(n) {
		if an, ok := a.(*parser.ArrayNode); ok && len(an.Elements) > 0 && !slices.ContainsFunc(an.Elements, isSplat) {
			if lits == nil {
				lits = make([]bool, len(callArgs(n)))
			}
			lits[i] = true
		}
	}
	return lits
}

func (g *typeGraph) userCode(m *Method) bool {
	return m != nil && m.File != nil && !m.File.isPrelude() && !g.c.gemFile(m.File)
}

// param is a parameter's type from its uses: what static calls pass, widened by what dynamic calls of its name pass.
// Dynamic calls alone never type it: they may be meant for another class's method (decision 331).
func (g *typeGraph) param(k pendingKey, read bool) Type {
	var s, d Type
	if read {
		s, d = g.read(paramSlot(k)), g.read(dynSlot(k))
	} else {
		if n := g.nodes[paramSlot(k)]; n != nil {
			s = n.t
		}
		if n := g.nodes[dynSlot(k)]; n != nil {
			d = n.t
		}
	}
	if f := g.litParam(k, s, read); f != nil {
		s = f
	}
	if g.gemKey[k] {
		s = g.withOwn(k, s, read)
	}
	if s == nil && g.resolved { // only uses holding untyped: a user parameter's type (decision 447), a gem's untyped (361)
		if read {
			s = g.read(weakSlot(k))
		} else if n := g.nodes[weakSlot(k)]; n != nil {
			s = n.t
		}
		if a := g.recs[k]; s != nil && g.gemKey[k] && a != nil && !a.bad && a.calls > 0 {
			s = TAny{} // an options Hash read by key: its record shape types the reads, on an untyped Hash (infer_record.go)
		}
	}
	if g.resolved && s != nil {
		s = g.widenedByUses(k, s, read)
		if g.c.infer != nil && g.c.infer.Mixed[k] {
			s = g.widenedByMixed(k, s, read)
		}
		if isAny(s) {
			return s
		}
	}
	switch {
	case s == nil && d != nil && g.resolved:
		if g.whyAny[paramSlot(k)] == "" {
			g.whyAny[paramSlot(k)] = "only dynamic calls of its name pass it a type"
		}
		return TAny{}
	case s == nil || d == nil:
		return s
	}
	return g.join(s, d)
}

// withOwn is s, what the callers of a gem's method pass as k, widened by what the method assigns to it.
func (g *typeGraph) withOwn(k pendingKey, s Type, read bool) Type {
	var own Type
	if read {
		own = g.read(ownSlot(k))
	} else if n := g.nodes[ownSlot(k)]; n != nil {
		own = n.t
	}
	switch {
	case own == nil:
		return s
	case s != nil:
		return g.join(s, own)
	case !g.resolved:
		return nil
	}
	if g.whyAny[paramSlot(k)] == "" {
		g.whyAny[paramSlot(k)] = "only its own method's assignments type it, and no call"
	}
	return TAny{}
}

// walkKey names m across compiles, where its *Method does not last.
func walkKey(m *Method) string {
	if m.Node == nil || m.File == nil {
		return ""
	}
	owner := ""
	if m.Owner != nil {
		owner = m.Owner.Name
	}
	return m.File.posKey(m.Node.Location.StartOffset) + owner + "#" + m.Name
}

func retSlot(m *Method) string { return "r:" + walkKey(m) }

func (g *typeGraph) localSlot(m *Method, name string) string {
	if a, ok := g.shadowed[name]; ok {
		name = a
	}
	return "l:" + walkKey(m) + ":" + name
}

// shadow gives the block parameters among ps slots of their own until the returned func runs.
func (g *typeGraph) shadow(ps []parser.Node) func() {
	oldS, oldN := g.shadowed, g.nar
	sh, nar := maps.Clone(g.shadowed), maps.Clone(g.nar)
	if sh == nil {
		sh = map[string]string{}
	}
	for _, r := range ps {
		if rp, ok := r.(*parser.RequiredParameterNode); ok {
			sh[rp.Name] = rp.Name + "@" + strconv.Itoa(rp.Location.StartOffset)
			delete(nar, rp.Name)
		}
	}
	g.shadowed, g.nar = sh, nar
	mark := len(g.kills)
	return func() {
		g.shadowed = oldS
		kept := g.kills[:mark]
		for _, k := range g.kills[mark:] { // a write to the block's own parameter is not one to the method's local of that name
			if sh[k.name] == oldS[k.name] {
				kept = append(kept, k)
			}
		}
		g.kills = kept
		g.leave(oldN, mark, nil)
	}
}

// ivarSlot is one slot for an ivar across a class's hierarchy: a subclass reads what its base's initialize wrote.
func ivarSlot(cls *Class, name string) string {
	var owner *Class
	for k := cls; k != nil && !k.universal; k = k.Super {
		if k.Ivars[name] != nil {
			owner = k // the field discovery declared (declareIvar): two sibling hierarchies under one base (Racc::Parser's parsers) are two fields
		}
		if k.IsModule {
			break
		}
	}
	if owner != nil {
		return "i:" + owner.Name + name
	}
	for cls.Super != nil && !cls.Super.universal && !cls.IsModule {
		cls = cls.Super
	}
	return "i:" + cls.Name + name
}
func yieldSlot(m *Method, i int) string { return "y:" + walkKey(m) + ":" + strconv.Itoa(i) }

// evalMethod is one pass over m's body: its locals, ivar writes, calls' arguments and returns flow into their slots.
func (g *typeGraph) evalMethod(m *Method) {
	if m.attrWriter && len(m.Params) == 1 && m.Params[0].Pending != "" { // an attr writer no call reaches writes nothing (decision 445)
		g.cur = m
		reached := g.param(m.Params[0].Pending, true) != nil // a reader: the first call re-queues it
		g.cur = nil
		if !reached {
			return
		}
	}
	if g.evals[m] > tgMaxEvals {
		g.flow(retSlot(m), TAny{})
		return
	}
	g.cur, g.nar, g.kills, g.loops = m, nil, g.kills[:0], g.loops[:0]
	defer func() { g.cur = nil }()
	for _, p := range m.Params {
		if p.Pending == "" && p.Type != nil {
			g.flow(g.localSlot(m, p.Name), p.Type)
		}
		if p.Pending != "" && p.Default != nil { // a default types its parameter when no call passes it
			if dt := g.eval(m, p.Default); dt != nil && holdsAny(dt) && !isAny(dt) {
				g.flow(weakSlot(p.Pending), dt) // `opts = {}`: holds nothing typed, so no use that types it (decision 361)
			} else {
				g.flow(paramSlot(p.Pending), dt)
			}
			if !p.Rest && !p.Keyword && !p.KwRest && g.evals[m] == 1 {
				g.noteShape(m, p.Pending, p.Default)
			}
		}
	}
	v := g.eval(m, m.Node.Body)
	g.flow(retSlot(m), v)
}

// paramType is a parameter's type as the graph sees it: its slot when typed from use, else its signature's.
func (g *typeGraph) paramType(m *Method, name string) Type {
	for _, p := range m.Params {
		if p.Name == name || strings.TrimLeft(p.Name, "*&") == name {
			return g.paramValue(p)
		}
	}
	return nil
}

func (g *typeGraph) paramValue(p Param) Type {
	t := p.Type
	if p.Pending != "" {
		t = g.param(p.Pending, true)
		if t == nil && g.resolved && !p.Rest { // no call types it: the compiled parameter is untyped, and so is what it reaches
			g.last = "parameter no call reaches"
			t = TAny{}
		}
	}
	if !p.Rest || p.KwRest {
		return t
	}
	if t == nil { // `*args` is an Array of what the slot holds
		t = tgUnknown
	}
	if tc, ok := t.(TClass); p.Pending == "" && ok && tc.C.RubyName == "Array" {
		return t
	}
	return TClass{C: g.c.classes["Array"], Args: []Type{t}}
}

func (g *typeGraph) self(m *Method) Type {
	if g.blkSelf != nil {
		return g.blkSelf
	}
	if m.Owner == nil { // the top level's self is main, an Object
		return TClass{C: g.c.classes["Object"]}
	}
	return TClass{C: m.Owner}
}

// ivarOwner is the class whose instance variables m's code reads here: self's, inside a block a signature rebinds self for.
func (g *typeGraph) ivarOwner(m *Method) *Class {
	if t, ok := g.blkSelf.(TClass); ok {
		return t.C
	}
	return m.Owner
}

// bindBlockSelf makes callee's `[self: C]` the self of the literal block n gives it, and answers what undoes that.
func (g *typeGraph) bindBlockSelf(m, callee *Method, n *parser.CallNode) func() {
	if callee.Block == nil || callee.Block.Self == nil || callee.Block.SelfPending != "" || mentionsVar(callee.Block.Self) {
		return func() {}
	}
	saved := g.blkSelf
	g.blkSelf = blockSelfAt(callee, g.receiver(m, n))
	return func() { g.blkSelf = saved }
}

// receiver is the type call n is made on: self when it names none.
func (g *typeGraph) receiver(m *Method, n *parser.CallNode) Type {
	if n.Receiver == nil {
		return g.self(m)
	}
	return g.eval(m, n.Receiver)
}

func (g *typeGraph) gap(n parser.Node) Type {
	return g.gapOf(strings.TrimPrefix(fmt.Sprintf("%T", n), "*parser."))
}

func (g *typeGraph) gapOf(why string) Type {
	g.gaps[why]++
	g.last = why
	return TAny{}
}

func (g *typeGraph) cls(name string) Type { return TClass{C: g.c.classes[name]} }

func (g *typeGraph) joinAll(ts []Type) Type {
	var out Type
	for _, t := range ts {
		if t == nil {
			continue
		}
		if out == nil {
			out = t
			continue
		}
		out = g.join(out, t)
	}
	return out
}

var tgUnknown = TAny{Unknown: true} // an empty literal's element: whatever is stored in it later

// tgJoin is join with containers joined part by part, so `[]` and an Array of Foo are an Array of Foo.
func (g *typeGraph) join(a, b Type) Type {
	if fa, ok := a.(TFunc); ok { // `block || :<=.to_proc`: the block a call site gave keeps its identity
		if fb, ok := b.(TFunc); ok && (fa.Src == "") != (fb.Src == "") && fa.Curry == fb.Curry {
			if fa.Src == "" {
				return fb
			}
			return fa
		}
	}
	if j, ok := g.tupleJoin(a, b); ok {
		return j
	}
	if fa, ok := a.(TFunc); ok && fa.Src != "" && g.solving {
		if fb, ok := b.(TFunc); ok && fb.Src != "" && fa.Curry == fb.Curry { // two lambdas one slot holds are one function type (the compiler's procAlias)
			return TFunc{Proc: true, Src: g.alias(fa.Src, fb.Src), Ret: TAny{}, Curry: fa.Curry}
		}
	}
	ca, ok1 := a.(TClass)
	cb, ok2 := b.(TClass)
	if ok1 && ok2 && ca.C == cb.C && len(ca.Args) == len(cb.Args) && len(ca.Args) > 0 {
		args := make([]Type, len(ca.Args))
		for i := range args {
			args[i] = g.partJoin(ca.Args[i], cb.Args[i])
		}
		return TClass{C: ca.C, Args: args}
	}
	oa, ok1 := a.(TOpt)
	ob, ok2 := b.(TOpt)
	if ok1 || ok2 {
		if !ok1 {
			oa.Elem = a
		}
		if !ok2 {
			ob.Elem = b
		}
		if !isNil(oa.Elem) && !isNil(ob.Elem) {
			return optOf(g.join(oa.Elem, ob.Elem))
		}
	}
	if j, ok := join(a, b); ok {
		if u, isU := stripOpt(j).(TUnion); isU && slices.ContainsFunc(u.Members, holdsAny) {
			g.joinWhy = "a union with a member holding untyped: " + tgString(a) + " and " + tgString(b)
			return TAny{} // a union member holding untyped is a Go type no value of another instantiation matches
		}
		return j
	}
	return TAny{}
}

func (g *typeGraph) eval(m *Method, n parser.Node) Type {
	t := g.eval0(m, n)
	if g.c.strLooseOn && isClass(t, "String") {
		if _, ok := g.c.strSites[strKeyOf(m.File, n)]; ok {
			t = TAny{} // a mutable String the typed analysis refused (decision 619)
		}
	}
	if isClass(stripOpt(t), "String") && g.c.ownStrLeaves(m.File, n) {
		g.last = "a gem's new String, shared with whoever holds it"
		t = TAny{}
	}
	if g.c.strLooseOn && m.File != nil && !m.File.isPrelude() && !g.c.gemFile(m.File) && makesHeld(n) {
		t, _ = looseHeldType(t)
	}
	if g.seen != nil && g.resolved && n != nil {
		g.seen.vals[n] = t
	}
	return t
}

func (g *typeGraph) eval0(m *Method, n parser.Node) Type { //nolint:cyclop,gocyclo,funlen,gocognit,maintidx // one case per node kind, as the codegen's
	if n == nil || reflect.ValueOf(n).IsNil() { // prism leaves an absent else or body as a nil pointer in the interface
		return TNil{}
	}
	switch n := n.(type) {
	case *parser.StatementsNode:
		return g.stmts(m, n, false)
	case *parser.BeginNode:
		v := g.eval(m, n.Statements)
		for r := n.RescueClause; r != nil; r = r.Subsequent {
			if lv, ok := r.Reference.(*parser.LocalVariableTargetNode); ok { // `rescue E => e`: the first class named, else StandardError
				et := g.cls("StandardError")
				if len(r.Exceptions) > 0 {
					if t, ok := g.eval(m, r.Exceptions[0]).(TClass); ok && t.C.metaOf != nil {
						et = TClass{C: t.C.metaOf}
					}
				}
				g.flow(g.localSlot(m, lv.Name), et)
			}
			v = g.joinAll([]Type{v, g.eval(m, r.Statements)})
		}
		if n.EnsureClause != nil {
			g.eval(m, n.EnsureClause.Statements)
		}
		return v
	case *parser.ParenthesesNode:
		return g.eval(m, n.Body)
	case *parser.IntegerNode:
		return g.cls("Integer")
	case *parser.FloatNode:
		return g.cls("Float")
	case *parser.StringNode, *parser.InterpolatedStringNode, *parser.XStringNode:
		if in, ok := n.(*parser.InterpolatedStringNode); ok {
			for _, p := range in.Parts {
				if e, ok := p.(*parser.EmbeddedStatementsNode); ok {
					g.eval(m, e.Statements)
				}
			}
		}
		return g.cls("String")
	case *parser.SymbolNode, *parser.InterpolatedSymbolNode:
		return g.cls("Symbol")
	case *parser.NilNode:
		return TNil{}
	case *parser.TrueNode, *parser.FalseNode:
		return g.cls("Boolean")
	case *parser.SelfNode:
		return g.self(m)
	case *parser.ArrayNode:
		var ts []Type
		for _, e := range n.Elements {
			if sp, ok := e.(*parser.SplatNode); ok { // `[*xs, y]`: xs' elements
				ts = append(ts, elemOf(g.eval(m, sp.Expression)))
				continue
			}
			ts = append(ts, g.eval(m, e))
		}
		if len(n.Elements) == 0 {
			return TClass{C: g.c.classes["Array"], Args: []Type{tgUnknown}}
		}
		if tt, ok := tupleOf(n, ts); ok {
			if g.c.sharedArray(m.File, n) {
				return TClass{C: g.c.classes["Array"], Args: []Type{joinAllUnion(ts)}}
			}
			return tt
		}
		if g.c.pairLiteral(m.File, n, ts) {
			return TTuple{Elems: slices.Clone(ts)}
		}
		if slices.ContainsFunc(ts, func(t Type) bool { return t == nil || isUnknown(t) }) {
			if !g.resolved && len(ts) >= 2 && len(ts) <= 3 && !slices.ContainsFunc(n.Elements, isSplat) {
				return tgUnknown // a pair-shaped literal read as Array now would join the pair it becomes into untyped for good
			}
			// an element not known yet must not drop out of the literal's type: the Array would be one of its other
			// elements' class, and the late value converted to it at run time
			return TClass{C: g.c.classes["Array"], Args: []Type{tgUnknown}}
		}
		return TClass{C: g.c.classes["Array"], Args: []Type{tgKnown(g.joinAll(ts))}}
	case *parser.SplatNode: // an argument: where its elements land is the call's business (untypeParams)
		g.eval(m, n.Expression)
		return TAny{}
	case *parser.BlockArgumentNode:
		g.eval(m, n.Expression)
		return TAny{}
	case *parser.HashNode:
		var ks, vs []Type
		for _, e := range n.Elements {
			if a, ok := e.(*parser.AssocNode); ok {
				ks, vs = append(ks, g.eval(m, a.Key)), append(vs, g.eval(m, a.Value))
			}
		}
		if len(n.Elements) == 0 {
			return TClass{C: g.c.classes["Hash"], Args: []Type{tgUnknown, tgUnknown}}
		}
		vt := tgKnown(g.partJoinAll(vs))
		if slices.ContainsFunc(vs, func(t Type) bool { return t == nil || isUnknown(t) }) {
			vt = tgUnknown // as an Array literal's: a value not known yet is not left out
		}
		return TClass{C: g.c.classes["Hash"], Args: []Type{tgKnown(g.joinAll(ks)), vt}}
	case *parser.LocalVariableWriteNode:
		v := g.eval(m, n.Value)
		if at := g.annotated(m, n); at != nil { // `x = [...] #: Array[untyped]`: the annotation is the local's type
			if vc, ok := v.(TClass); ok && g.seen != nil && classOf(at) == vc.C { // and the value's: `Queue.new #: Queue[T]` is built as a Queue[T]
				g.seen.vals[n.Value] = at
			}
			v = at
		}
		g.flow(g.localSlot(m, n.Name), v)
		g.assigned(n.Name, v, g.read(g.localSlot(m, n.Name)))
		g.reassigned(m, n.Name, v)
		g.widenAlias(m, n, v)
		if isNil(v) { // `foo(obj = nil)`: the value is the local's, a nil of its type (as code generation types it)
			if t := g.read(g.localSlot(m, n.Name)); t != nil {
				return t
			}
		}
		return v
	case *parser.LocalVariableOperatorWriteNode, *parser.LocalVariableOrWriteNode, *parser.LocalVariableAndWriteNode:
		var name string
		var val parser.Node
		switch x := n.(type) {
		case *parser.LocalVariableOperatorWriteNode:
			name, val = x.Name, x.Value
		case *parser.LocalVariableOrWriteNode:
			name, val = x.Name, x.Value
		case *parser.LocalVariableAndWriteNode:
			name, val = x.Name, x.Value
		}
		v := g.eval(m, val)
		if op, ok := n.(*parser.LocalVariableOperatorWriteNode); ok { // `x += v`: the operator's result
			v = g.send(m, &parser.CallNode{Location: op.Location, Name: op.BinaryOperator}, g.eval(m, &parser.LocalVariableReadNode{Location: op.Location, Name: name}), []Type{v})
		}
		g.flow(g.localSlot(m, name), v)
		if _, or := n.(*parser.LocalVariableOrWriteNode); !or { // `x ||= v` leaves a narrowed x as it is: afterStmt has its rule
			g.assigned(name, v, g.read(g.localSlot(m, name)))
		}
		g.reassigned(m, name, v)
		return g.read(g.localSlot(m, name))
	case *parser.LocalVariableReadNode:
		t := g.localRead(m, n)
		if _, narrowed := g.nar[n.Name]; !narrowed && t != nil && !isUnknown(t) && !isAny(t) && !isVoid(t) && g.unsetRead(m, n) {
			return optOf(t) // a path reaches this read before any assignment: Ruby reads nil (decision 14)
		}
		return t
	case *parser.ItLocalVariableReadNode: // the block's `it` parameter (blockParams)
		return g.read(g.localSlot(m, "it"))
	case *parser.InstanceVariableWriteNode:
		v := g.eval(m, n.Value)
		if m.Owner != nil {
			if (!storageCall(n.Value) || !g.storedBack(m, n.Name, v)) && (!isAny(v) || !castsMember(m)) {
				g.flow(ivarSlot(g.ivarOwner(m), n.Name), v)
			}
			g.assigned(n.Name, nil, nil)
			return g.ivarWritten(m.Owner, n.Name, v, v)
		}
		return v
	case *parser.InstanceVariableOrWriteNode:
		v := g.eval(m, n.Value)
		if m.Owner != nil {
			g.flow(ivarSlot(g.ivarOwner(m), n.Name), v)
			return g.ivarWritten(m.Owner, n.Name, g.read(ivarSlot(g.ivarOwner(m), n.Name)), v)
		}
		return v
	case *parser.InstanceVariableReadNode:
		if m.Owner == nil {
			return TAny{}
		}
		if t, ok := g.nar[n.Name]; ok {
			return t
		}
		if t := g.namedIvar(g.ivarOwner(m), n.Name); t != nil {
			return t
		}
		if t := g.ivar(g.ivarOwner(m), n.Name); t != nil {
			return t
		}
		if iv := g.c.findIvar(g.ivarOwner(m), n.Name); iv != nil && iv.Type != nil && !isAny(iv.Type) && g.annotatedIvar(iv) { // an annotation, which no write types
			return g.c.strPlain(iv.Type)
		}
		return nil
	case *parser.IfNode:
		g.eval(m, n.Predicate)
		if g.isANever(m, n.Predicate) { // codegen does not compile the branch: typing it fed impossible values in (decision 404)
			if n.Subsequent == nil {
				return TNil{}
			}
			return g.eval(m, n.Subsequent)
		}
		pos, neg := g.facts(m, n.Predicate)
		t := g.under(pos, func() Type { return g.branch(m, n.Statements) })
		var e Type = TNil{}
		if n.Subsequent != nil {
			e = g.under(neg, func() Type { return g.branch(m, n.Subsequent) })
		}
		return g.joinAll([]Type{t, e})
	case *parser.ElseNode:
		return g.eval(m, n.Statements)
	case *parser.UnlessNode:
		g.eval(m, n.Predicate)
		pos, neg := g.facts(m, n.Predicate)
		t := g.under(neg, func() Type { return g.branch(m, n.Statements) })
		var e Type = TNil{}
		if n.ElseClause != nil {
			e = g.under(pos, func() Type { return g.branch(m, n.ElseClause) })
		}
		return g.joinAll([]Type{t, e})
	case *parser.AndNode:
		l := g.eval(m, n.Left)
		pos, _ := g.facts(m, n.Left)
		r := g.under(pos, func() Type { return g.eval(m, n.Right) })
		return g.joinAll([]Type{l, r})
	case *parser.OrNode:
		l := g.eval(m, n.Left)
		if o, ok := l.(TOpt); ok {
			l = o.Elem
		}
		_, neg := g.facts(m, n.Left)
		r := g.under(neg, func() Type { return g.eval(m, n.Right) })
		return g.joinAll([]Type{l, r})
	case *parser.LambdaNode:
		return g.lambda(m, n, g.blockParams(n.Parameters), n.Body)
	case *exprNode: // a node the compiler already typed in a rewrite
		if n.e.typ != nil {
			return n.e.typ
		}
		return g.eval(m, n.Node)
	case *parser.RescueModifierNode:
		a := g.eval(m, n.Expression)
		b := g.eval(m, n.RescueExpression)
		return g.joinAll([]Type{a, b})
	case *parser.NumberedReferenceReadNode, *parser.BackReferenceReadNode, *parser.DefinedNode:
		return TOpt{Elem: g.cls("String")}
	case *parser.SourceFileNode:
		return g.cls("String")
	case *parser.SourceLineNode:
		return g.cls("Integer")
	case *parser.ClassVariableWriteNode:
		v := g.eval(m, n.Value)
		g.flow(g.cvarSlot(m, n.Name), v)
		return v
	case *parser.ClassVariableOrWriteNode:
		g.flow(g.cvarSlot(m, n.Name), g.eval(m, n.Value))
		return g.read(g.cvarSlot(m, n.Name))
	case *parser.ClassVariableAndWriteNode:
		g.flow(g.cvarSlot(m, n.Name), g.eval(m, n.Value))
		return g.read(g.cvarSlot(m, n.Name))
	case *parser.ClassVariableReadNode:
		return g.read(g.cvarSlot(m, n.Name))
	case *parser.InstanceVariableAndWriteNode:
		v := g.eval(m, n.Value)
		if m.Owner != nil {
			g.flow(ivarSlot(g.ivarOwner(m), n.Name), v)
			return g.read(ivarSlot(g.ivarOwner(m), n.Name))
		}
		return v
	case *parser.CallOperatorWriteNode:
		return g.attrUpdate(m, n.Receiver, n.IsSAFE_NAVIGATION(), n.ReadName, n.WriteName, n.BinaryOperator, n.Value)
	case *parser.CallOrWriteNode:
		return g.attrUpdate(m, n.Receiver, n.IsSAFE_NAVIGATION(), n.ReadName, n.WriteName, "", n.Value)
	case *parser.CallAndWriteNode:
		return g.attrUpdate(m, n.Receiver, n.IsSAFE_NAVIGATION(), n.ReadName, n.WriteName, "", n.Value)
	case *parser.IndexOperatorWriteNode:
		return g.indexUpdate(m, n.Receiver, n.Arguments, n.BinaryOperator, n.Value)
	case *parser.IndexOrWriteNode:
		return g.indexUpdate(m, n.Receiver, n.Arguments, "", n.Value)
	case *parser.IndexAndWriteNode:
		return g.indexUpdate(m, n.Receiver, n.Arguments, "", n.Value)
	case *parser.SuperNode:
		var args []Type
		if n.Arguments != nil {
			for _, a := range n.Arguments.Arguments {
				args = append(args, g.eval(m, a))
			}
		}
		return g.super(m, n, args)
	case *parser.ForwardingSuperNode:
		var args []Type
		for _, p := range m.Params {
			if !p.Keyword && !p.KwRest && !p.Rest && !strings.HasPrefix(p.Name, "&") {
				args = append(args, g.paramType(m, p.Name))
			}
		}
		return g.super(m, n, args)
	case *parser.WhileNode:
		g.eval(m, n.Predicate)
		g.loopBody(m, n.Statements, false)
		return TNil{}
	case *parser.UntilNode:
		g.eval(m, n.Predicate)
		g.loopBody(m, n.Statements, false)
		return TNil{}
	case *parser.CaseNode:
		subj := g.eval(m, n.Predicate)
		var ts []Type
		for _, w := range n.Conditions {
			if wn, ok := w.(*parser.WhenNode); ok {
				for _, c := range wn.Conditions {
					g.caseEqq(m, c, subj)
				}
				ts = append(ts, g.under(g.whenFacts(m, n.Predicate, wn), func() Type { return g.eval(m, wn.Statements) }))
			}
		}
		if n.ElseClause != nil {
			ts = append(ts, g.eval(m, n.ElseClause))
		} else {
			ts = append(ts, TNil{})
		}
		return g.joinAll(ts)
	case *parser.ReturnNode:
		if n.Arguments != nil && len(n.Arguments.Arguments) == 1 {
			g.flow(retSlot(m), g.eval(m, n.Arguments.Arguments[0]))
		} else {
			g.flow(retSlot(m), TNil{})
		}
		return nil
	case *parser.YieldNode:
		if m.packsYield {
			t := TTuple{}
			for _, a := range n.Arguments.Arguments {
				t.Elems = append(t.Elems, g.eval(m, a))
			}
			g.flow(yieldSlot(m, 0), t)
		} else if n.Arguments != nil {
			for i, a := range n.Arguments.Arguments {
				g.flow(yieldSlot(m, i), g.eval(m, a))
			}
		}
		return TAny{}
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		var k *Class
		if _, bare := n.(*parser.ConstantReadNode); bare { // lexical scope first: PrismCompiler's `Range = ::Parser::Source::Range` shadows core Range
			k = g.lookupClass(m, n)
		}
		if k == nil {
			k = g.c.classes[strings.TrimPrefix(constName(n), "::")] // `::Kramdown::Utils::StringScanner`
		}
		if k == nil {
			k = g.lookupClass(m, n)
		}
		if k != nil && k.meta != nil {
			return TClass{C: k.meta}
		}
		if t := g.read("k:" + constName(n)); t != nil {
			return eraseUnknownIf(g.resolved, t)
		}
		if _, k := g.lookupConstVal(m, n); k != nil {
			if k.File != nil && k.File.isPrelude() && (k.Type != nil || k.ann != "") { // the core library's constants are declared (ARGF's `#: ARGFClass`, read before codegen resolved it)
				return g.c.constType(k)
			}
			t := g.read("k:" + k.RubyName)
			if t == nil && g.resolved {
				return g.gapOf("constant never typed: " + k.RubyName)
			}
			return t
		}
		return g.gapOf("constant " + constName(n))
	case *parser.CallNode:
		return g.call(m, n)
	case *classStmt: // a class body's statement: self is the class, constants resolve from its scope
		if len(n.scope) == 0 {
			return g.eval(m, n.Node)
		}
		return g.eval(g.bodyOf(m, n.scope, n.file), n.Node)
	case *constInit: // a constant's value, read back by name; one assigned in a class body resolves names from there
		if len(n.k.Scope) > 0 && n.k.File != nil {
			m = g.bodyOf(m, n.k.Scope, n.k.File)
		}
		v := g.eval(m, n.k.Value)
		g.flow("k:"+n.k.RubyName, v)
		return v
	case *loadFile: // the required file's own top level is a body of its own
		return TNil{}
	case *parser.ClassNode:
		return g.eval(m, n.Body)
	case *parser.ModuleNode:
		return g.eval(m, n.Body)
	case *parser.DefNode, *parser.AliasMethodNode, *parser.UndefNode:
		return g.cls("Symbol")
	case *parser.MultiWriteNode:
		var v Type
		if sp, ok := n.Value.(*parser.SplatNode); ok { // `a, b = *env`: env's elements by position
			v = g.eval(m, sp.Expression)
		} else {
			v = g.eval(m, n.Value)
		}
		var each []Type
		if an, ok := n.Value.(*parser.ArrayNode); ok && len(an.Elements) == len(n.Lefts) && !slices.ContainsFunc(an.Elements, isSplat) {
			each = make([]Type, len(an.Elements)) // `a, b = x, y`: each target its own value
			for i, e := range an.Elements {
				each[i] = g.eval(m, e)
			}
		}
		if each == nil && n.Rest == nil {
			each = g.fieldsOf(m, n.Value, len(n.Lefts))
		}
		g.destructure(m, v, each, n.Lefts, n.Rest, n.Rights)
		return v
	case *parser.InstanceVariableOperatorWriteNode:
		v := g.eval(m, n.Value)
		if m.Owner != nil {
			g.flow(ivarSlot(g.ivarOwner(m), n.Name), v)
			return g.ivarWritten(m.Owner, n.Name, g.read(ivarSlot(g.ivarOwner(m), n.Name)), v)
		}
		return v
	case *parser.RangeNode:
		var ends []Type // the endpoints that are written: `(1..)` and `(1..nil)` are a Range[Integer], as genRange has them
		for _, p := range []parser.Node{nilEndsOff(n).Left, nilEndsOff(n).Right} {
			if p != nil {
				ends = append(ends, g.eval(m, p))
			}
		}
		if len(ends) == 0 {
			ends = []Type{TAny{}} // `nil..nil`
		}
		return TClass{C: g.c.classes["Range"], Args: []Type{tgKnown(g.joinAll(ends))}}
	case *parser.KeywordHashNode: // `f(a: 1)` or `["a" => 10]`: a Hash like a literal's, keys typed as they are written
		var ks, vs []Type
		for _, e := range n.Elements {
			a, ok := e.(*parser.AssocNode)
			if !ok {
				g.eval(m, e)
				return TClass{C: g.c.classes["Hash"], Args: []Type{TAny{}, TAny{}}} // a `**h` splat: its keys are h's
			}
			ks, vs = append(ks, g.eval(m, a.Key)), append(vs, g.eval(m, a.Value))
		}
		return TClass{C: g.c.classes["Hash"], Args: []Type{tgKnown(g.joinAll(ks)), tgKnown(g.partJoinAll(vs))}}
	case *parser.NextNode: // `next v` as a block's last statement is its value
		if n.Arguments != nil && len(n.Arguments.Arguments) == 1 {
			return g.eval(m, n.Arguments.Arguments[0])
		}
		return nil
	case *parser.BreakNode:
		return nil
	case *parser.GlobalVariableWriteNode: // `$kept = grow(s)`: a slot of its own, as an ivar's
		v := g.eval(m, n.Value)
		if at := g.annotated(m, n); at != nil {
			v = at
		}
		g.flow("g:"+n.Name, v)
		return v
	case *parser.GlobalVariableOrWriteNode:
		g.flow("g:"+n.Name, g.eval(m, n.Value))
		return g.read("g:" + n.Name)
	case *parser.GlobalVariableOperatorWriteNode:
		g.flow("g:"+n.Name, g.eval(m, n.Value))
		return g.read("g:" + n.Name)
	case *parser.GlobalVariableReadNode:
		if t := g.read("g:" + n.Name); t != nil && !g.resolved {
			return t
		}
		return g.gapOf("global " + n.Name) // a global is anyone's to write (a library, another file): untyped where read
	case *parser.RegularExpressionNode, *parser.InterpolatedRegularExpressionNode:
		return g.cls("Regexp")
	}
	switch n := n.(type) {
	case *parser.CaseMatchNode:
		subj := g.eval(m, n.Predicate)
		for _, in := range n.Conditions {
			if in, ok := in.(*parser.InNode); ok {
				p, _, _ := splitGuard(in.Pattern)
				g.patEqq(m, p, subj)
			}
		}
	case *parser.MatchPredicateNode:
		g.patEqq(m, n.Pattern, g.eval(m, n.Value))
	case *parser.MatchRequiredNode:
		g.patEqq(m, n.Pattern, g.eval(m, n.Value))
	}
	for _, child := range n.CompactChildNodes() { // a node kind with no rule: what it holds still runs (its calls pass arguments)
		g.eval(m, child)
	}
	return g.gap(n)
}

func (g *typeGraph) unsetRead(m *Method, n *parser.LocalVariableReadNode) bool {
	if m.Node == nil {
		return false
	}
	u, ok := g.unset[m]
	if !ok {
		if g.unset == nil {
			g.unset = map[*Method]map[*parser.LocalVariableReadNode]bool{}
		}
		u = unsetReads(m)
		g.unset[m] = u
	}
	return u[n]
}

// localRead is a local's type where it is read: a narrowing, a parameter's type, else its slot.
func (g *typeGraph) localRead(m *Method, n *parser.LocalVariableReadNode) Type {
	if t, ok := g.nar[n.Name]; ok {
		return t
	}
	if n.Name == blockName(m) && m.Owner != nil { // the method's own &block: a Proc whose self is where it runs (decision 164)
		var src lambdaSrc
		if m.Block != nil {
			src = m.Block.Src // its calls type the block given to m (expr_blockfwd's keys)
		}
		return TFunc{Proc: true, Ret: TAny{}, SelfPending: selfKey(m), Src: src}
	}
	if _, shadowed := g.shadowed[n.Name]; !shadowed {
		if t := g.paramType(m, n.Name); t != nil {
			return t
		}
	}
	if t := g.read(g.localSlot(m, n.Name)); t != nil {
		return t
	}
	if g.resolved { // nothing typed it (a block parameter the graph does not follow): untyped, not absent
		return g.gapOf("local nothing typed")
	}
	return nil
}

// call reads prelude signatures but never prelude bodies: the core library is typed by its RBS, as Crystal's is by its source.
func (g *typeGraph) call(m *Method, n *parser.CallNode) Type {
	b, hasBlock := n.Block.(*parser.BlockNode)
	if hasBlock {
		delete(g.blockSeen, b)
	}
	t := g.pRet(m, n, g.call0(m, n))
	if hasBlock && n.Name == "loop" && kernelRecv(n) && isVoid(t) {
		if v := g.breakValues(m, b.Body); v != nil {
			t = v
		}
	}
	if hasBlock {
		t = g.catchType(m, n, b, t)
	}
	if g.c.gemFreshSite(m.File, n) && isClass(t, "String") { // a mutable String, held untyped (decision 618)
		g.last = "a gem's new String, shared with whoever holds it"
		t = TAny{}
	}
	if ca := callArgs(n); len(ca) > 0 && isAssignName(n.Name) { // `a[i] = v` and `x.attr = v` are v, whatever the writer returns
		t = g.eval(m, ca[len(ca)-1])
	}
	if isAny(t) {
		g.callWhy[n] = g.last
	}
	if hasBlock && !g.blockSeen[b] { // a block no rule walked (an untyped receiver, a method the graph does not know): its body still runs
		g.blockUntyped(m, b)
	}
	return t
}

// breakValues is the join of what the breaks out of a `loop do ... end` with this body pass, nil when none passes a value.
func (g *typeGraph) breakValues(m *Method, body parser.Node) Type {
	if body == nil || !blockBreaksValue(body) {
		return nil
	}
	var ts []Type
	if blockBreaks(body) {
		ts = append(ts, TNil{})
	}
	walkNode(body, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.BreakNode:
			if x.Arguments != nil && len(x.Arguments.Arguments) == 1 {
				ts = append(ts, g.eval(m, x.Arguments.Arguments[0]))
			} else if x.Arguments != nil {
				ts = append(ts, TClass{C: g.c.classes["Array"], Args: []Type{TAny{}}})
			}
			return false, false
		case *parser.WhileNode, *parser.UntilNode, *parser.ForNode, *parser.BlockNode, *parser.LambdaNode:
			return false, false
		}
		return false, !opensScope(x)
	})
	return g.joinAll(ts)
}

// blockName is the name of m's `&block` parameter, "" when it has none.
func blockName(m *Method) string {
	if m.Node == nil || m.Node.Parameters == nil || m.Node.Parameters.Block == nil || amperParam(m.Node.Parameters).Name == nil {
		return ""
	}
	return *amperParam(m.Node.Parameters).Name
}

func (g *typeGraph) call0(m *Method, n *parser.CallNode) Type {
	if t, ok := g.byShape(m, n); ok {
		return t
	}
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok && selfEvals[n.Name] && ba.Expression != nil { // `x.instance_eval(&blk)`: blk's self is x
		if f, ok := stripOpt(g.eval(m, ba.Expression)).(TFunc); ok && f.SelfPending != "" {
			self := g.self(m)
			if n.Receiver != nil {
				self = g.eval(m, n.Receiver)
			}
			g.flow(selfSlot(f.SelfPending), self)
		}
	}
	if b, ok := n.Block.(*parser.BlockNode); ok && n.Receiver == nil && (n.Name == "lambda" || n.Name == "proc") && len(callArgs(n)) == 0 {
		g.blockSeen[b] = true
		return g.lambda(m, n, g.blockParams(b.Parameters), b.Body)
	}
	if ft, ok := g.procOfBlockArg(m, n); ok {
		return ft
	}
	if r, ok := n.Receiver.(*parser.LocalVariableReadNode); ok && r.Name == blockName(m) && (n.Name == "call" || n.Name == "()" || n.Name == "[]" || n.Name == "yield") {
		g.callOwnBlock(m, callArgs(n))
		g.last = "a block's value"
		return TAny{}
	}
	if t, ok := g.pendingChain(m, n); ok {
		return t
	}
	var recv Type
	if n.Receiver != nil {
		recv = g.eval(m, n.Receiver)
	}
	ca := callArgs(n)
	args := make([]Type, 0, len(ca))
	for _, a := range ca {
		args = append(args, g.eval(m, a))
	}
	if t, ok := g.safeNav(m, n, recv, args); ok {
		return t
	}
	recv = g.numbersRecv(m, n, recv)
	g.flowThrow(n, args)
	if n.Receiver == nil {
		if d := g.c.topDefs[n.Name]; d != nil && (m.Owner == nil || m.Owner.lookup(n.Name) == nil) { // a top-level def is a private method of every object
			return g.invoke(m, d, args, n)
		}
		recv = g.self(m)
	}
	g.noteRecv(m, n, recv)
	return g.matchSet(m, n, g.send(m, n, recv, args))
}

// pendingChain is `xs.map!.with_index { }`, whose Enumerator::Pending has no with_index: the one call withIndexChain makes of it.
func (g *typeGraph) pendingChain(m *Method, n *parser.CallNode) (Type, bool) {
	call, inner := indexedChain(n)
	if call == nil {
		return nil, false
	}
	rc, ok := stripOpt(g.eval(m, inner.Receiver)).(TClass)
	if !ok {
		return nil, false
	}
	pend, ok := rc.C.lookup("__"+overloadBase(inner.Name)+"_enum"), rc.C.lookup(call.Name) != nil
	if !ok || pend == nil || !isClass(pend.M.Ret, "Enumerator::Pending") {
		return nil, false
	}
	return g.send(m, call, rc, []Type{g.eval(m, callArgs(call)[0])}), true
}

// noteRecv records the receiver classes decision 509's name walk and decision 583's ivar marks resolve n to, by node
// and by callKey (a file parsed again in the next pass has new nodes at the same places).
func (g *typeGraph) noteRecv(m *Method, n *parser.CallNode, recv Type) {
	if n.Arguments == nil && n.Block == nil {
		if g.readRecv == nil {
			g.readRecv = map[*parser.CallNode]Type{}
		}
		g.readRecv[n] = recv
	}
	if !g.resolved || recv == nil {
		return
	}
	seen := recv
	if old, ok := g.c.callRecv[n]; ok {
		seen = g.join(old, recv)
	}
	g.c.callRecv[n] = seen
	if m.File != nil {
		k := callKey(m.File, n)
		if old, ok := g.c.recvKey[k]; ok {
			seen = g.join(old, seen)
		}
		g.c.recvKey[k] = seen
	}
}

// matchSet is t, or matchSetType's answer when m's frame reads $~: code generation compiles its `=~` as a match that sets it.
func (g *typeGraph) matchSet(m *Method, n *parser.CallNode, t Type) Type {
	mt := g.c.matchSetType(n)
	if mt == nil || m.Node == nil || m.Node.Body == nil {
		return t
	}
	keeps, ok := g.lastMatchIn[m]
	if !ok {
		if g.lastMatchIn == nil {
			g.lastMatchIn = map[*Method]bool{}
		}
		keeps = defReadsLastMatch(m.Node)
		g.lastMatchIn[m] = keeps
	}
	if keeps {
		return mt
	}
	return t
}

// universalRet is universalType for a call without a block: what code generation answers whatever the value holds.
func (g *typeGraph) universalRet(m *Method, n *parser.CallNode) Type {
	if n.Block != nil {
		return nil
	}
	if g.c.keepsToS(m.File, n) {
		return TAny{}
	}
	return g.c.universalType(n.Name, len(callArgs(n)))
}

// send is a call of n's name on a value of type recv, whatever syntax made it.
func (g *typeGraph) send(m *Method, n *parser.CallNode, recv Type, args []Type) Type {
	if recv == nil {
		return nil
	}
	if n.Name == "class" && n.Block == nil && len(args) == 0 && !isUnknown(recv) { // answered from the type alone, as genClassOf does
		if t := g.c.classOfType(recv, m.Owner); t != nil {
			return t
		}
	}
	if o, ok := recv.(TOpt); ok {
		recv = o.Elem
	}
	if t := g.fieldCopy(recv, n, args); t != nil {
		args = []Type{t}
	}
	switch r := recv.(type) {
	case TStrBuf:
		panic(strBufUnhandled("send"))
	case TUnion:
		ts := make([]Type, 0, len(r.Members))
		for _, mem := range g.answering(m, n, r.Members) {
			ts = append(ts, g.callOn(m, n, mem, args))
		}
		return g.joinAll(ts)
	case TClass:
		return g.callOn(m, n, r, args)
	case TAny:
		if r.Unknown { // typed once what it holds is: this method is re-evaluated then
			return tgUnknown
		}
		g.dynCall(m, n, args)
		if t := g.universalRet(m, n); t != nil {
			return t
		}
		return g.gapOf("call on untyped " + g.rootOf(m, n.Receiver))
	case TFunc:
		if t, ok := g.callCurry(r, n.Name, args, g.curryLiteral(m, n), slices.ContainsFunc(callArgs(n), isSplat)); ok {
			return t
		}
		if r.Curry.on() { // a call the compiler refuses
			return g.gapOf("a curried Proc's " + n.Name)
		}
		if t, ok := g.callLambda(r, n.Name, args, slices.ContainsFunc(callArgs(n), isSplat)); ok {
			return t
		}
	case TNil:
		if nc := g.c.classes["NilClass"]; nc != nil && nc.lookup(n.Name) != nil {
			return g.callOn(m, n, TClass{C: nc}, args)
		}
		if !g.resolved { // only nil so far: its other writes may not have been walked yet
			return tgUnknown
		}
	case TTuple: // a pair answers Array's methods on the Array of its fields
		if i, ok := tupleField(r, n.Name, callArgs(n), n.Block != nil); ok { // but a field read is that field
			return r.Elems[i]
		}
		return g.callOn(m, n, TClass{C: g.c.classes["Array"], Args: []Type{tgKnown(g.partJoinAll(r.Elems))}}, args)
	case TOpt, TVar, TVoid:
	}
	if t, ok := intrinsic(g, m, n, recv); ok {
		return t
	}
	return g.gapOf("call on " + strings.TrimPrefix(fmt.Sprintf("%T", recv), "compiler."))
}

func (g *typeGraph) callOn(m *Method, n *parser.CallNode, recv Type, args []Type) Type {
	n = g.c.spreadIter(recv, n)
	if name := g.c.calledName(m.File, recv, n, n.Name); name != n.Name {
		call := *n
		call.Name, n = name, &call
	}
	if n.Block == nil && heldByClass(n, recv, n.Name) {
		return TAny{}
	}
	t := g.callOn0(m, n, recv, args)
	if !g.resolved && t != nil && holdsUntyped(t) && holdsUnknown(recv) { // `{}.sort_by { }.to_h` before anything is stored: not known yet, not untyped for good
		return tgUnknown
	}
	if k := heldMaker(recv, n.Name); k != nil { // `MyTime.at(0)` is a MyTime
		return TClass{C: k}
	}
	if rc, ok := recv.(TClass); ok && rc.C.hashBase { // `St.new([1]) | [2]` is an St
		if e := rc.C.lookup(n.Name); e != nil && mergesHeld(rc.C, e) {
			return rc
		} else if e != nil && answersSelf(rc.C, e) {
			return optOf(rc)
		}
	}
	if unnamedClass(recv, n.Name) {
		return TOpt{Elem: TClass{C: g.c.classes["String"]}}
	}
	if rc, ok := recv.(TClass); ok && n.Name == "new" && rc.C.metaOf != nil { // `Sub.new` through a base's own `self.new` is a Sub
		if tc, ok := stripOpt(t).(TClass); ok && tc.C != rc.C.metaOf && rc.C.metaOf.isSubclassOf(tc.C) {
			g.construct(m, rc.C.metaOf, n, args)
			t = TClass{C: rc.C.metaOf}
		}
		return hashBaseArgs(t)
	}
	return t
}

// hashBaseArgs is a new Hash or Array subclass with the arguments it leaves out untyped, as goTypeNewType builds it.
func hashBaseArgs(t Type) Type {
	tc, ok := t.(TClass)
	if !ok || !tc.C.hashBase || len(tc.Args) >= len(tc.C.TypeParams) {
		return t
	}
	tc.Args = slices.Concat(tc.Args, slices.Repeat([]Type{TAny{}}, len(tc.C.TypeParams)-len(tc.Args)))
	return tc
}

func (g *typeGraph) callOn0(m *Method, n *parser.CallNode, recv Type, args []Type) Type { //nolint:gocognit,cyclop // the receiver kinds in the order the compiler tries them
	if t, ok := intrinsic(g, m, n, recv); ok {
		return t
	}
	rc, ok := recv.(TClass)
	if !ok {
		return TAny{}
	}
	if kind, ft, typed := methodFn(rc); typed && n.Block == nil { // a Method's call answers F's result
		if t := g.c.methodValue(kind, ft, n.Name); t != nil {
			return t
		}
	}
	if m.Owner != nil {
		if t, ok := g.c.selfEnumType(m, m.Owner, m.File, n); ok { // the method's own `to_enum`: an Enumerator of what it yields
			return t
		}
	}
	if ca := callArgs(n); (n.Name == "send" || n.Name == "public_send" || n.Name == "__send__") && len(ca) > 0 && len(args) == len(ca) {
		return g.sendByName(m, n, rc, ca, args)
	}
	if ix, ok := valueIndexNew(rc.C.metaOf, n); ok {
		return g.callOn(m, ix, recv, args)
	}
	if w := structIndexWriter(rc, n.Name, callArgs(n)); w != "" && len(args) == 2 {
		twin, targs := *n, *n.Arguments
		targs.Arguments = targs.Arguments[1:]
		twin.Name, twin.Arguments = w, &targs
		return g.callOn(m, &twin, recv, args[1:])
	}
	if rc.C.metaOf != nil && n.Name == "new" {
		if _, splat, _ := dataKeywords(rc.C.metaOf, callArgs(n)); splat {
			twin := *n
			twin.Name = "__pos_new"
			return g.callOn(m, &twin, recv, args)
		}
	}
	ownNew := false
	if e := rc.C.lookup("new"); e != nil && e.Owner != nil && e.Owner.metaOf != nil && e.M.File != nil && e.M.File.isPrelude() { // the core class's own `def self.new` (Hash, OptionParser) // a class with its own `def self.new` (OptionParser): a call like any other
		ownNew = true
	}
	if rc.C.metaOf != nil && rc.C.metaOf.IsModule && rc.C.lookup("new") != nil { // a module has no other `new` than its own (Faraday.new, which answers a Connection)
		ownNew = true
	}
	if rc.C.metaOf != nil && n.Name == "new" && !ownNew { // Foo.new: initialize's parameters, an instance
		inst := rc.C.metaOf
		if inst.isTemplate() { // the instance the compiler built for these arguments (decision 308)
			ic := g.instanceFor(m, inst, args, n)
			if ic == nil { // an open `X.new`: later calls bind its arguments (decision 310)
				return TClass{C: inst, Args: slices.Repeat([]Type{tgUnknown}, len(inst.TypeParams))}
			}
			inst = ic
		}
		g.construct(m, inst, n, args)
		targs := make([]Type, len(inst.TypeParams)) // Hash.new, Array.new: what they hold is what is stored later
		for i := range targs {
			targs[i] = tgUnknown
		}
		out := TClass{C: inst, Args: targs}
		if b, ok := n.Block.(*parser.BlockNode); ok { // `Foo.new do |x| ... end`: initialize's block
			g.newBlock(m, b, inst, out)
		}
		return out
	}
	if rc.C.isTemplate() {
		return g.templateCall(m, n, rc, args)
	}
	e := rc.C.lookup(n.Name)
	if e == nil && rc.C.RubyName == "String" && (stringMutators[n.Name] || strings.HasSuffix(n.Name, "!") && rc.C.lookup(strings.TrimSuffix(n.Name, "!")) != nil) {
		if n.Name == "<<" || n.Name == "concat" || n.Name == "replace" || n.Name == "prepend" || n.Name == "insert" || n.Name == "force_encoding" {
			return recv
		}
		return TOpt{Elem: recv} // a bang method answers nil when it changed nothing
	}
	if plain, bang := strings.CutSuffix(n.Name, "!"); e == nil && bang && rc.C.lookup(plain) != nil { // `xs.sort!`: the compiler rebinds the plain method's result
		return g.callOn(m, &parser.CallNode{Location: n.Location, Name: plain, Block: n.Block, Arguments: n.Arguments}, recv, args)
	}
	if e == nil && rc.C.IsModule { // a module's self is whichever class includes it
		var ts []Type
		for _, inc := range moduleIncluders(rc.C, nil) {
			if !inc.IsModule && inc.lookup(n.Name) != nil {
				ts = append(ts, g.callOn(m, n, TClass{C: inc}, args))
			}
		}
		if len(ts) > 0 {
			return g.joinAll(ts)
		}
	}
	if e == nil {
		if t, ok := g.descendantCall(m, n, rc.C, args); ok {
			return t
		}
		return g.gapOf("no method " + rc.C.RubyName + "#" + n.Name)
	}
	if e.M.File != nil && !e.M.File.isPrelude() && e.M.Kind == kindDef && e.M.Node != nil {
		ts := []Type{g.invoke(m, e.M, args, n)}
		for _, o := range g.overriders(rc.C, n.Name, e.Owner) { // a subclass's own definition may be the one that runs
			ts = append(ts, g.invoke(m, o, args, n))
		}
		return g.joinAll(ts)
	}
	if n.Block == nil && g.c.overCoreVoid(rc.C, e.M, n.Name) {
		g.last = "an override answers a value where the core method declares none"
		return TAny{}
	}
	if t, ok := g.attrCall(e, args); ok {
		return t
	}
	if t, ok := g.numericMix(rc, n.Name, args); ok {
		return t
	}
	if t, ok := g.userCoerce(m, n, rc, args); ok {
		return t
	}
	if len(args) == 1 && args[0] != nil && n.Block == nil && mixableOp(rc, n.Name) && complete(rc) && complete(args[0]) && !holdsUnknown(rc) && !holdsUnknown(args[0]) {
		if t, ok := g.c.mixedContainer(rc, args[0], n.Name, g.c.pruneGems && g.c.gemFile(m.File)); ok {
			return t
		}
	}
	if untyped, ok := g.c.numAnyOp(e.M, rc.C); ok && untyped && n.Block == nil && slices.ContainsFunc(args, func(t Type) bool { return isAny(t) && !isUnknown(t) }) {
		return TAny{}
	}
	if n.Name == "clamp" && n.Block == nil && numLevel(rc.C) >= 0 && slices.ContainsFunc(args, func(t Type) bool { return numLevel(classOf(t)) >= 0 && classOf(t) != rc.C }) {
		return TAny{} // a bound of another number class is answered itself (numericTower)
	}
	if w, ok := g.flattenWiden(m, n, rc); ok {
		recv, rc = w, w
	}
	if w, ok := g.floatWiden(m, n, rc, args, e); ok {
		if n.Name == "fetch" {
			return w.Args[len(w.Args)-1]
		}
		recv, rc = w, w
	}
	if slices.ContainsFunc(e.M.Params, func(p Param) bool { return p.Pending != "" }) { // a core method typed from use (Observable#add_observer)
		g.preludePending[e.M] = true
		g.flowArgs(e.M, positionalFor(e.M, n, args), false)
	}
	if lt := literalTwin(e.M, rc.C, callArgs(n), m.File); lt != nil && !strings.HasPrefix(e.M.Name, "__") { // a literal argument's own overload, as code generation picks it first
		e = lt
	} else {
		e = g.twin(rc, e, n, positional(n, args))
	}
	env := map[string]Type{"Self": recv}
	open := false
	for i, tp := range rc.C.TypeParams {
		switch {
		case i >= len(rc.Args): // a bare `Hash` in a signature
			env[tp] = TAny{}
		case isUnknown(rc.Args[i]): // an empty literal's: the arguments say what it holds
			open = true
		default:
			env[tp] = rc.Args[i]
		}
	}
	for _, k := range slices.Sorted(maps.Keys(e.Env)) { // the owner's type variables in terms of the receiver's (Enumerable's E for a Hash)
		if t := subst(e.Env[k], env); !mentionsVar(t) {
			env[k] = t
		} // else left for the arguments to bind; what they do not is not known (below)
	}
	if e.M.SelfType != nil && complete(recv) && !holdsUnknown(recv) { // `# @self Array[[K, V]]`: the receiver binds the method's K and V, as callEnv has it (decision 92)
		if senv := maps.Clone(env); unify(e.M.SelfType, recv, senv) { // one that does not fit is another overload's (selfOverload): it binds nothing
			env = senv
		}
	}
	bindArgs(e.M.Params, args, env)
	if open {
		g.fill(m, n, rc, env)
	} else if containerMutators[n.Name] {
		g.widen(m, n, rc, e.M, args)
	}
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok && e.M.Block != nil { // `&block` handed to a core method: its block signature is what this method yields
		if r, ok := ba.Expression.(*parser.LocalVariableReadNode); ok && r.Name == blockName(m) {
			ps := e.M.Block.Params
			if tt, ok := firstType(ps).(TTuple); ok && len(ps) == 1 { // Hash#each yields one [K, V]: a block takes it as two
				ps = tt.Elems
			}
			for i, bp := range ps {
				if t := subst(bp, env); !mentionsVar(t) {
					g.flow(yieldSlot(m, i), t)
				}
			}
		}
	}
	if b := g.blockOf(n, e.M.Block); b != nil {
		benv := env
		if open && !g.resolved { // `{}.each { |k, v| }` before anything is stored: what it yields is not known yet either
			benv = openEnv(rc.C, e, maps.Clone(env))
		}
		bt := g.block(m, b, e.M.Block, benv)
		if isFold(n) && bt != nil && !holdsUnknown(bt) {
			if pair, ok := foldedPair(recv); ok && !holdsUnknown(pair) && !typeEq(bt, pair) { // pairFold: the accumulator is untyped
				g.block(m, b, &BlockSig{Params: []Type{TAny{}, e.M.Block.Params[1]}, Ret: TAny{}}, benv)
				return TAny{}
			}
		}
		bt = g.foldReturn(n, e.M.Block, bt, env, func() Type { return g.block(m, b, e.M.Block, benv) })
		if e.M.Block.Ret != nil && bt != nil {
			unify(e.M.Block.Ret, bt, env)
		}
	}
	if t, ok := g.c.iterEnumType(e.M, recv, len(positional(n, args)), n.Block != nil, env); ok && !mentionsVar(t) && !holdsUnknown(t) {
		return t // `xs.each_with_index` without a block: an Enumerator of what the block would take
	}
	if n.Block != nil && coreEach(e.M) && !slices.Contains(rc.C.ancestors(), g.c.classes["Enumerator"]) {
		if b, ok := n.Block.(*parser.BlockNode); ok && b.Body != nil && blockBreaks(b.Body) && !isUnknown(recv) && !isAny(recv) {
			return optOf(recv)
		}
		return recv // its value is its receiver (decision 365)
	}
	ret := e.M.Ret
	if at, _, ok := g.arm(e.M, callArgs(n), positional(n, args)); ok {
		ret = at
	}
	if ret == nil {
		return g.gapOf("prelude method without a return")
	}
	for _, tp := range rc.C.TypeParams {
		if _, ok := env[tp]; !ok && open {
			env[tp] = tgUnknown
		}
	}
	if open && !g.resolved { // `{}.find { }`: its [K, V] is not known yet, not an untyped pair
		env = openEnv(rc.C, e, env)
	}
	out := subst(ret, env)
	if mentionsVar(out) && (n.Name == "new" || strings.HasPrefix(n.Name, "__new")) { // `Hash.new(d)`: what no argument binds, later stores do
		out = untypeVarsTo(out, tgUnknown)
	}
	if mentionsVar(out) { // a method's own type variable nothing bound (a block returning untyped): that part is untyped, the container still typed
		out = untypeVars(out)
	}
	if mentionsVar(out) {
		return g.gapOf("unbound type variable in " + rc.C.RubyName + "#" + n.Name)
	}
	if o, ok := out.(TOpt); !ok || !isUnknown(o.Elem) || g.resolved { // an `E?` of a value not known yet stays optional until the solve is over
		out = flatOptType(out)
	}
	if t, ok := g.c.raisesType(n.Name, callArgs(n), out, func(a parser.Node) *Class { return g.classRef(m, a) }); ok {
		out = t
	}
	if isAny(out) {
		g.last = "untyped signature of " + e.Owner.RubyName + "#" + n.Name
	}
	return out
}

// openEnv binds what env leaves of an open receiver's type parameters to not known yet, and the owner's variables in
// terms of them (Enumerable's E for a Hash), before the fixed point (decision 524).
func openEnv(cls *Class, e *entry, env map[string]Type) map[string]Type {
	for _, tp := range cls.TypeParams {
		if _, ok := env[tp]; !ok {
			env[tp] = tgUnknown
		}
	}
	for _, k := range slices.Sorted(maps.Keys(e.Env)) {
		if _, ok := env[k]; !ok {
			if t := subst(e.Env[k], env); !mentionsVar(t) {
				env[k] = t
			}
		}
	}
	return env
}

// splitYield is what a block of n parameters takes of a yield of ps: one yielded pair or Array spreads over them, a
// type variable bound to a pair included (Hash#sort_by's E, decision 524).
func splitYield(ps []Type, n int, env map[string]Type) []Type {
	if len(ps) != 1 || n < 2 {
		return ps
	}
	if t := subst(ps[0], env); !mentionsVar(t) {
		ps = []Type{t}
	}
	if tt, ok := ps[0].(TTuple); ok { // `|k, v|` over one yielded pair
		return tt.Elems
	}
	if at, ok := ps[0].(TClass); ok && at.C.RubyName == "Array" && len(at.Args) == 1 {
		return slices.Repeat([]Type{at.Args[0]}, n) // `each_cons(2) { |a, b| }`: the yielded Array's elements
	}
	return ps
}

// block evaluates a block literal with its parameters typed from the method's block signature, and answers its value.
func (g *typeGraph) block(m *Method, b *parser.BlockNode, sig *BlockSig, env map[string]Type) Type {
	g.blockSeen[b] = true
	if bp := g.blockParams(b.Parameters); bp != nil {
		defer g.shadow(bp.Requireds)()
		ps := splitYield(sig.Params, len(bp.Requireds), env)
		for i, r := range bp.Requireds {
			if rp, ok := r.(*parser.RequiredParameterNode); ok && i < len(ps) {
				t := subst(ps[i], env)
				if mentionsVar(t) {
					t = TAny{}
				}
				if !g.resolved && holdsUnknown(t) { // a pair of parts not known yet is not known yet as a whole (decision 523)
					t = tgUnknown
				}
				g.flow(g.localSlot(m, rp.Name), t)
			}
		}
	}
	v := g.loopBody(m, b.Body, true)
	g.blockVals[b] = v
	return v
}

// blockOf is the block a core method's call gives it: the literal one, or for `&:name` the block Ruby makes of the
// Symbol, `{ |x, *args| x.name(*args) }` with the signature's parameter count (decision 241), so the same rules type it.
func (g *typeGraph) blockOf(n *parser.CallNode, sig *BlockSig) *parser.BlockNode {
	if sig == nil {
		return nil
	}
	if b, ok := n.Block.(*parser.BlockNode); ok {
		return b
	}
	ba, ok := n.Block.(*parser.BlockArgumentNode)
	if !ok {
		return nil
	}
	sym, ok := ba.Expression.(*parser.SymbolNode)
	if !ok || len(sig.Params) == 0 {
		return nil
	}
	if b := g.symBlocks[ba]; b != nil {
		return b
	}
	loc := ba.Location
	name := func(i int) string { return fmt.Sprintf("sym%d_%d_", loc.StartOffset, i) }
	ps := &parser.ParametersNode{Location: loc}
	call := &parser.CallNode{Location: loc, Name: sym.Unescaped.Value, Receiver: &parser.LocalVariableReadNode{Location: loc, Name: name(0)}}
	var args []parser.Node
	for i := range sig.Params {
		ps.Requireds = append(ps.Requireds, &parser.RequiredParameterNode{Location: loc, Name: name(i)})
		if i > 0 {
			args = append(args, &parser.LocalVariableReadNode{Location: loc, Name: name(i)})
		}
	}
	if len(args) > 0 {
		call.Arguments = &parser.ArgumentsNode{Location: loc, Arguments: args}
	}
	b := &parser.BlockNode{Location: loc, Parameters: &parser.BlockParametersNode{Location: loc, Parameters: ps}, Body: &parser.StatementsNode{Location: loc, Body: []parser.Node{call}}}
	if g.symBlocks == nil {
		g.symBlocks = map[*parser.BlockArgumentNode]*parser.BlockNode{}
	}
	g.symBlocks[ba] = b
	return b
}

// invoke is a call of a program method: each argument flows into its parameter, the result is its return slot.
func (g *typeGraph) invoke(m, callee *Method, args []Type, n *parser.CallNode) Type {
	if g.seen != nil && g.resolved {
		g.seen.callee[n] = callee
	}
	if fwd, ok := g.forwardedArgs(m, callee, n, args); ok {
		g.flowArgs(callee, fwd, false)
	} else if slices.ContainsFunc(callArgs(n), isSplat) { // a splat's elements land where the graph does not follow
		g.untypeParams(callee)
	} else {
		g.lits, g.idle = g.literalArgs(m, callee, n, args), g.idleArgs(m, callee, n, args)
		g.flowArgs(callee, positionalFor(callee, n, args), false)
		g.lits, g.idle = nil, nil
		g.noteShapes(m, callee, n)
	}
	g.flowKeywords(m, callee, callArgs(n), false)
	if b, ok := n.Block.(*parser.BlockNode); ok {
		g.blockSeen[b] = true
		unshadow := func() {}
		if bp := g.blockParams(b.Parameters); bp != nil {
			unshadow = g.shadow(bp.Requireds)
			g.flowBlockParams(m, callee, args, n, bp)
		}
		unbind := g.bindBlockSelf(m, callee, n)
		g.loopBody(m, b.Body, true)
		unbind()
		unshadow()
	}
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok { // `&block` handed on: what the callee yields, this method's block receives
		if r, ok := ba.Expression.(*parser.LocalVariableReadNode); ok && r.Name == blockName(m) {
			for i := range 6 {
				if t := g.read(yieldSlot(callee, i)); t != nil {
					g.flow(yieldSlot(m, i), t)
				}
			}
		}
	}
	if r, ok := sigRet(callee); ok {
		if isAny(r) {
			g.last = "declared untyped return"
		}
		return r
	}
	t := g.returns(callee)
	if isAny(t) {
		g.last = "return of a program method: " + g.whyAny[retSlot(callee)]
	}
	return t
}

// flowBlockParams gives a literal block's parameters what its call passes them: the types the call's overload or the
// receiver's own classes fix, else what callee yields.
func (g *typeGraph) flowBlockParams(m, callee *Method, args []Type, n *parser.CallNode, bp *parser.ParametersNode) {
	_, fixed, _ := g.arm(callee, callArgs(n), args)
	if fixed == nil && callee.Block != nil && callee.Block.Self != nil && callee.Block.SelfPending == "" {
		fixed = g.c.blockParamsAt(callee, g.receiver(m, n))
	}
	for i, r := range bp.Requireds {
		rp, ok := r.(*parser.RequiredParameterNode)
		if !ok {
			continue
		}
		if i < len(fixed) {
			g.flow(g.localSlot(m, rp.Name), fixed[i])
			continue
		}
		if t := g.read(yieldSlot(callee, i)); t != nil {
			g.flow(g.localSlot(m, rp.Name), t)
		}
	}
}

// flowArgs binds positional arguments as Ruby does: the leading parameters, then the post ones from the end, the rest
// between. dyn is a call on an untyped receiver: it types what it passes and never untypes (noteDynUse).
func (g *typeGraph) flowArgs(callee *Method, args []Type, dyn bool) {
	var lead, posts []Param
	var rest *Param
	for i, p := range callee.Params {
		switch {
		case p.Keyword || p.KwRest || strings.HasPrefix(p.Name, "&"):
		case p.Rest:
			rest = &callee.Params[i]
		case p.Post:
			posts = append(posts, p)
		default:
			lead = append(lead, p)
		}
	}
	firstPost := max(len(args)-len(posts), 0)
	var extra []Type
	for i, a := range args {
		var p Param
		switch {
		case i >= firstPost && i-firstPost < len(posts):
			p = posts[i-firstPost]
		case i < len(lead):
			p = lead[i]
		default:
			if a == nil && g.resolved && !dyn {
				a = TAny{}
			}
			extra = append(extra, a)
			continue
		}
		if !dyn && i < len(g.idle) && g.idle[i] {
			continue
		}
		g.litArg = !dyn && i < len(g.lits) && g.lits[i]
		g.flowParam(callee, p, a, dyn)
		g.litArg = false
	}
	if rest != nil {
		g.noteForwarded(callee, extra, dyn)
	}
	if rest != nil && rest.Pending != "" && len(extra) > 0 {
		if e := g.joinAll(extra); e != nil && !dyn {
			g.flow(paramSlot(rest.Pending), e)
		} else if e != nil && (g.resolved || !isAny(e)) {
			g.flow(dynSlot(rest.Pending), e)
		}
	}
}

func (g *typeGraph) untypeParams(callee *Method) {
	g.loseForwarded(callee)
	for _, p := range callee.Params {
		if p.Pending != "" && !p.Keyword {
			g.flow(paramSlot(p.Pending), TAny{})
		}
	}
}

// dynCall is a call on an untyped receiver in gem code, or in a program that uses one: its typed arguments are uses of
// every gem method of the name (`conn.post("", { query: q })` on an untyped conn, where the one typed call passes a String).
func (g *typeGraph) dynCall(m *Method, n *parser.CallNode, args []Type) {
	if m.File == nil || m.File.isPrelude() {
		return
	}
	g.noteDynSend(m, n)
	// an explicit receiver other than self cannot reach a private method: MRI raises NoMethodError, the dispatcher rbPrivateMethod
	_, selfRecv := n.Receiver.(*parser.SelfNode)
	unreachable := func(cm *Method) bool { return cm.Private && n.Receiver != nil && !selfRecv && n.Name != "new" } // new reaches the private initialize
	if si := slices.IndexFunc(callArgs(n), isSplat); si >= 0 {
		for _, cm := range g.c.gemMethodsNamed(n.Name) {
			if !unreachable(cm) {
				g.dynSplat(cm, args, si)
			}
		}
		return
	}
	pos := positional(n, args)
	if ivar, ok := strings.CutSuffix(n.Name, "="); ok && len(pos) == 1 && pos[0] != nil && !isAny(pos[0]) && !holdsUnknown(pos[0]) {
		for _, w := range g.attrWriters()[n.Name] { // `x.value = v` on an untyped x writes every class's @value
			if !g.c.gemFile(m.File) && !g.c.gemFile(w.File) {
				continue // the program's own classes keep the types its typed writes give them
			}
			g.flow(ivarSlot(w.Owner, "@"+ivar), pos[0])
			if len(w.Params) == 1 && w.Params[0].Pending != "" {
				g.flow(dynSlot(w.Params[0].Pending), pos[0])
			}
		}
	}
	name := n.Name
	if name == "new" {
		// `klass.new(...)` on an untyped class may be any constructor of that many arguments. Joining every such call's
		// classes into every constructor would untype them all, so only a nil it passes is taken: the parameter is nilable
		// (kramdown's StringScanner.new(source, nil) over a `line = 1` default). ponytail: another class passed this way
		// is checked where the constructor converts it, as the rounds had it.
		name, pos = "initialize", nilsOnly(pos)
	}
	within := g.constGetOf(m, n.Receiver)
	for _, cm := range g.c.gemMethodsNamed(name) {
		if unreachable(cm) || within != nil && !g.answersWithin(within, cm) {
			continue
		}
		np := 0
		rest := false
		for _, p := range cm.Params {
			rest = rest || p.Rest
			if !p.Keyword && !p.KwRest && !p.Rest && !strings.HasPrefix(p.Name, "&") {
				np++
			}
		}
		if len(pos) <= np || rest {
			g.flowArgs(cm, pos, true)
		}
		g.flowKeywords(m, cm, callArgs(n), true) // `x.captures(n, named: true)` is a use of every captures' `named:`
	}
}

// dynSplat is a dynamic call that may reach cm with a splat as its argument si: the arguments before it land by
// position, and where the splat's elements land is not known, so every parameter from there on is untyped once the
// graph has settled (noteDynSplat), a rest before it and what follows that rest included.
func (g *typeGraph) dynSplat(cm *Method, args []Type, si int) {
	g.loseForwarded(cm)
	from := si
	for i, p := range cm.Params {
		if p.Rest && !p.KwRest {
			from = min(from, i)
		}
	}
	for i := 0; i < from && i < len(cm.Params) && i < len(args); i++ {
		if p := cm.Params[i]; !p.Keyword && !p.KwRest && !strings.HasPrefix(p.Name, "&") {
			g.flowParam(cm, p, args[i], true)
		}
	}
	for i := from; g.resolved && i < len(cm.Params); i++ {
		if p := cm.Params[i]; p.Pending != "" && !p.Keyword && !p.KwRest {
			g.flow(dynSlot(p.Pending), TAny{})
		}
	}
}

// returns is what m's body answers, as the graph has it so far. An empty body (`def note; end`) is not walked: nil.
func (g *typeGraph) returns(m *Method) Type {
	if m.Node != nil && m.Node.Body == nil && g.c.userFile(m.File) {
		return TNil{}
	}
	return g.read(retSlot(m))
}

// overriders are the definitions of name a call on a cls may run, other than from's: its subclasses', and in the
// program's own files those of the classes a module is mixed into (decision 625).
func (g *typeGraph) overriders(cls *Class, name string, from *Class) []*Method {
	out := overriders(cls, name, from, nil)
	if !cls.IsModule {
		return out
	}
	if g.mixed == nil || g.mixedN != len(g.c.classList) {
		g.mixed, g.mixedN = map[mixedKey][]*Method{}, len(g.c.classList)
	}
	key := mixedKey{cls, name}
	ms, ok := g.mixed[key]
	if !ok {
		for _, k := range g.c.inheritors(cls)[1:] {
			if e := k.lookup(name); e != nil && e.Owner != from && e.M.Kind == kindDef && e.M.Node != nil && e.M.File != nil && g.c.userFile(e.M.File) && !slices.Contains(ms, e.M) {
				ms = append(ms, e.M)
			}
		}
		g.mixed[key] = ms
	}
	for _, m := range ms {
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// ownRets are the settled, fully typed returns of the program's own unannotated methods, for inferRecursive.
func (g *typeGraph) ownRets() typeMap[string] {
	var out typeMap[string]
	for _, m := range g.methods {
		if !m.inferRet || m.File == nil || !g.c.userFile(m.File) {
			continue
		}
		t := g.read(retSlot(m))
		if t == nil || !complete(t) || holdsAny(t) || isNil(t) {
			continue
		}
		if out == nil {
			out = typeMap[string]{}
		}
		out[walkKey(m)] = t
	}
	return out
}

type mixedKey struct {
	mod  *Class
	name string
}

// overrideRets are the types the unannotated overrides of each gem's inferred method answer, untyped where they have no
// join: mustermann's Pattern#match makes a SimpleMatch, and RegexpBased's answers Regexp#match's MatchData (decision 650).
func (g *typeGraph) overrideRets() typeMap[string] {
	var out typeMap[string]
	for _, k := range g.c.classList {
		if k.IsModule || !g.c.gemFile(k.File) || len(k.Subclasses) == 0 {
			continue
		}
		for _, m := range k.MethodList {
			if m.Kind != kindDef || !m.inferRet || m.Node == nil || !g.c.gemFile(m.File) {
				continue
			}
			var ret Type
			for _, o := range overriders(k, m.Name, k, nil) {
				t := eraseUnknown(g.read(retSlot(o)))
				if !o.inferRet || t == nil || isNil(t) || !complete(t) {
					continue
				}
				if ret == nil {
					ret = t
				} else if j, ok := join(ret, t); ok {
					ret = j
				} else {
					ret = TAny{}
				}
			}
			if ret != nil {
				if out == nil {
					out = typeMap[string]{}
				}
				out[walkKey(m)] = ret
			}
		}
	}
	return out
}

// overriders are the definitions of name in cls's subclasses, other than from's.
func overriders(cls *Class, name string, from *Class, out []*Method) []*Method {
	for _, sub := range cls.Subclasses {
		if e := sub.lookup(name); e != nil && e.Owner == sub && sub != from && e.M.Kind == kindDef && e.M.Node != nil && !slices.Contains(out, e.M) {
			out = append(out, e.M)
		}
		out = overriders(sub, name, from, out)
	}
	return out
}

// super is a call of the definition m overrides, with args.
func (g *typeGraph) super(m *Method, n parser.Node, args []Type) (t Type) {
	if m.Owner == nil {
		return g.gap(n)
	}
	var e *entry
	func() {
		defer func() { _ = recoverGraph(recover()) }() // inheritedSig reports what it cannot resolve as a compile error
		e = g.c.superSig(m)
	}()
	if e == nil && m.Owner.Super != nil { // a definition a module of the superclass brings
		e = m.Owner.Super.lookup(m.Name)
	}
	if e == nil {
		if m.Name == "initialize" {
			return TNil{}
		}
		if m.isClassNew() {
			return g.superNew(m, n, args)
		}
		return g.gap(n)
	}
	if isSynthNew(e) && m.isClassNew() {
		return g.superNew(m, n, args)
	}
	if e.M.File != nil && !e.M.File.isPrelude() && e.M.Kind == kindDef && e.M.Node != nil {
		if sn, ok := n.(*parser.SuperNode); ok && sn.Arguments != nil {
			args = positionalFor(e.M, &parser.CallNode{Location: sn.Location, Name: m.Name, Arguments: sn.Arguments}, args)
		}
		g.flowArgs(e.M, args, false)
		g.superKeywords(m, e.M, n)
		if r, ok := sigRet(e.M); ok {
			return r
		}
		return g.returns(e.M)
	}
	if e.M.Ret != nil && !mentionsVar(e.M.Ret) {
		return e.M.Ret
	}
	return TAny{}
}

// superNew is super into Class#new (fctx.superNew): its arguments reach the initialize of each class self may be.
func (g *typeGraph) superNew(m *Method, n parser.Node, args []Type) Type {
	call := &parser.CallNode{Location: n.GetLocation(), Name: "new"}
	switch s := n.(type) {
	case *parser.SuperNode:
		call.Arguments = s.Arguments
	case *parser.ForwardingSuperNode:
		an := &parser.ArgumentsNode{Location: s.Location}
		for _, p := range m.Params {
			if !p.Keyword && !p.KwRest && !p.Rest && !strings.HasPrefix(p.Name, "&") {
				an.Arguments = append(an.Arguments, &parser.LocalVariableReadNode{Name: p.Name, Location: s.Location})
			}
		}
		call.Arguments = an
	}
	family := []*Class{m.Owner.metaOf}
	for i := 0; i < len(family); i++ {
		g.construct(m, family[i], call, args)
		family = append(family, family[i].Subclasses...)
	}
	return TClass{C: m.Owner.metaOf}
}

// attrUpdate is `recv.name op= value`: a read, the operator, a write.
func (g *typeGraph) attrUpdate(m *Method, recvN parser.Node, safe bool, read, write, op string, val parser.Node) Type {
	var recv Type
	if recvN != nil {
		recv = g.eval(m, recvN)
	} else {
		recv = g.self(m)
	}
	if safe { // `a&.b += v` runs on what is not nil, and answers nil otherwise (genSafeWrite)
		if isNil(recv) {
			return TNil{}
		}
		if inner := splitNil(recv); inner != nil {
			recv = inner
		} else {
			safe = false
		}
	}
	loc := val.GetLocation()
	cur := g.send(m, &parser.CallNode{Location: loc, Name: read}, recv, nil)
	res := g.combine(m, loc, cur, op, g.eval(m, val))
	g.send(m, &parser.CallNode{Location: loc, Name: write}, recv, []Type{res})
	if safe && res != nil && !isAny(res) {
		return optOf(res)
	}
	return res
}

// indexUpdate is `recv[args] op= value`.
func (g *typeGraph) indexUpdate(m *Method, recvN parser.Node, an *parser.ArgumentsNode, op string, val parser.Node) Type {
	recv := g.eval(m, recvN)
	var args []Type
	if an != nil {
		for _, a := range an.Arguments {
			args = append(args, g.eval(m, a))
		}
	}
	loc := val.GetLocation()
	cur := g.send(m, &parser.CallNode{Location: loc, Name: "[]"}, recv, args)
	res := g.combine(m, loc, cur, op, g.eval(m, val))
	set := &parser.CallNode{Location: loc, Name: "[]="}
	if g.userCode(m) && op != "" && overValues(recv, res) {
		set.Receiver = recvN // what the variable holds widens (overDefault)
	}
	g.send(m, set, recv, append(slices.Clone(args), res))
	return res
}

// overValues reports Hash type t, whose values are typed, given one of type v, of another class.
func overValues(t, v Type) bool {
	h, ok := stripOpt(t).(TClass)
	if !ok || h.C.RubyName != "Hash" || len(h.Args) != 2 || v == nil || isOpt(v) || isNil(v) || isVoid(v) || isUnknown(v) || holdsAny(v) || h.Args[1] == nil || isUnknown(h.Args[1]) || holdsAny(h.Args[1]) {
		return false
	}
	return !fits(v, h.Args[1]) && (!isClass(h.Args[1], "Float") || !isClass(v, "Integer")) // an Integer among Floats is decision 652's
}

// combine is the value of `cur op= v`: the operator's result, or for `||=` and `&&=` either side.
func (g *typeGraph) combine(m *Method, loc parser.Location, cur Type, op string, v Type) Type {
	if op != "" {
		return g.send(m, &parser.CallNode{Location: loc, Name: op}, cur, []Type{v})
	}
	if o, ok := cur.(TOpt); ok {
		cur = o.Elem
	}
	if isNil(cur) {
		cur = nil
	}
	return g.joinAll([]Type{cur, v})
}

// under evaluates f with more known about some locals and ivars.
func (g *typeGraph) under(add map[string]Type, f func() Type) Type {
	if len(add) == 0 {
		return f()
	}
	old, mark := g.nar, len(g.kills)
	g.narrow(add)
	defer func() { g.leave(old, mark, nil) }()
	return f()
}

// destructure flows a multiple assignment's value v into its targets as code generation's destructureInto splits it:
// nil makes every target nil and a rest an empty Array of untyped (decision 244), an Array's rest is that Array.
func (g *typeGraph) destructure(m *Method, v Type, each []Type, lefts []parser.Node, rest parser.Node, rights []parser.Node) {
	tt, tuple := stripOpt(v).(TTuple)
	mid := len(tt.Elems) - len(lefts) - len(rights) // the fields a rest takes; negative when a pair is too short to split by position
	for i, t := range lefts {
		et := elemOf(v)
		switch {
		case each != nil:
			et = each[i]
		case v == nil:
			et = nil
		case isNil(v):
			et = TNil{}
		case tuple && i < len(tt.Elems) && rest == nil: // a pair unpacks by position
			et = tt.Elems[i]
		}
		g.target(m, t, et)
	}
	for j, t := range rights {
		et := elemOf(v)
		switch {
		case v == nil:
			et = nil
		case isNil(v):
			et = TNil{}
		case tuple && mid >= 0 && !isOpt(v):
			et = tt.Elems[len(lefts)+mid+j]
		}
		g.target(m, t, et)
	}
	if sp, ok := rest.(*parser.SplatNode); ok && v != nil {
		rt := Type(TClass{C: g.c.classes["Array"], Args: []Type{TAny{}}})
		if ac, ok := stripOpt(v).(TClass); ok && ac.C.RubyName == "Array" && len(ac.Args) == 1 {
			rt = ac
		} else if tuple && mid > 0 && !isOpt(v) {
			rt = TClass{C: g.c.classes["Array"], Args: []Type{joinOrAny(tt.Elems[len(lefts) : len(lefts)+mid])}}
		}
		g.target(m, sp.Expression, rt)
	}
}

// target is one target of a multiple assignment given et; a nested `(a, b)` splits it again.
func (g *typeGraph) target(m *Method, t parser.Node, et Type) {
	switch lw := t.(type) {
	case *parser.LocalVariableTargetNode:
		g.flow(g.localSlot(m, lw.Name), et)
		g.assigned(lw.Name, nil, nil)
		g.reassigned(m, lw.Name, et)
	case *parser.InstanceVariableTargetNode:
		if m.Owner != nil && !g.storedBack(m, lw.Name, et) {
			g.flow(ivarSlot(g.ivarOwner(m), lw.Name), et)
		}
		if m.Owner != nil {
			g.assigned(lw.Name, nil, nil)
		}
	case *parser.GlobalVariableTargetNode:
		g.flow("g:"+lw.Name, et)
	case *parser.MultiTargetNode:
		g.destructure(m, et, nil, lw.Lefts, lw.Rest, lw.Rights)
	}
}

// stmts evaluates a statement list; what was known before it holds again after it, less what a write in it ended.
func (g *typeGraph) stmts(m *Method, n *parser.StatementsNode, branch bool) Type {
	var last Type = TNil{}
	old, mark := g.nar, len(g.kills)
	for _, s := range n.Body {
		if m.File != nil {
			g.at = srcPos{m.File, m.File.line(s.GetLocation().StartOffset)}.String()
		}
		last = g.eval(m, s)
		g.afterStmt(m, s)
	}
	if branch {
		g.leave(old, mark, n)
	} else {
		g.leave(old, mark, nil)
	}
	return last
}

// branch evaluates an if or unless branch, the one construct that may put back a narrowing it ended (decision 357).
func (g *typeGraph) branch(m *Method, n parser.Node) Type {
	switch x := n.(type) {
	case *parser.StatementsNode:
		if x != nil {
			return g.stmts(m, x, true)
		}
	case *parser.ElseNode:
		if x != nil && x.Statements != nil {
			return g.stmts(m, x.Statements, true)
		}
	}
	return g.eval(m, n)
}

// loopBody evaluates a loop's or a block's body; a block may run any time later, so no branch puts back what it wrote.
func (g *typeGraph) loopBody(m *Method, body parser.Node, block bool) Type {
	mark := len(g.kills)
	g.loops = append(g.loops, g.nar)
	v := g.eval(m, body)
	g.loops = g.loops[:len(g.loops)-1]
	for i := mark; block && i < len(g.kills); i++ {
		g.kills[i].fixed = true
	}
	return v
}

// leave makes old what is known again, less each narrowing a write since mark ended, as code generation's unnarrow
// drops the view in every enclosing scope. A branch st (leaveBranch's rule, decision 357) puts one back when it never
// falls through or ends with the same narrowing again, unless it can jump out of a loop the narrowing began outside.
func (g *typeGraph) leave(old map[string]Type, mark int, st *parser.StatementsNode) {
	now := g.nar
	g.nar = old
	if len(g.kills) == mark {
		return
	}
	var ends, jumps bool
	if st != nil {
		ends = terminates(st)
		jumps = len(g.loops) > 0 && anyNode(st, func(x parser.Node) bool {
			switch x.(type) {
			case *parser.BreakNode, *parser.NextNode, *parser.RedoNode, *parser.RetryNode:
				return true
			}
			return false
		})
	}
	kept := g.kills[:mark]
	var nar map[string]Type
	for _, k := range g.kills[mark:] {
		ot, in := old[k.name]
		if !in {
			kept = append(kept, k)
			continue
		}
		if st != nil && !k.fixed {
			nt, again := now[k.name]
			again = ends || again && typeEq(nt, ot)
			outer, began := g.loopStart()[k.name]
			if again && (!jumps || !began || !typeEq(outer, ot)) {
				continue
			}
		}
		if nar == nil {
			nar = maps.Clone(old)
		}
		delete(nar, k.name)
		kept = append(kept, k)
	}
	g.kills = kept
	if nar != nil {
		g.nar = nar
	}
}

// loopStart is what was known where the innermost loop or block body began.
func (g *typeGraph) loopStart() map[string]Type {
	if len(g.loops) == 0 {
		return nil
	}
	return g.loops[len(g.loops)-1]
}

func (g *typeGraph) narrow(add map[string]Type) {
	if len(add) == 0 {
		return
	}
	nar := maps.Clone(g.nar)
	if nar == nil {
		nar = map[string]Type{}
	}
	maps.Copy(nar, add)
	g.nar = nar
}

// assigned: a write ends what was known of the local; a value that is not nil makes a nilable local its type.
func (g *typeGraph) assigned(name string, v, slot Type) {
	g.kills = append(g.kills, tgKill{name: name})
	_, had := g.nar[name]
	o, opt := slot.(TOpt)
	switch {
	case opt && v != nil && !isOpt(v) && !isNil(v) && !isAny(v):
		g.narrow(map[string]Type{name: o.Elem})
	case had:
		nar := maps.Clone(g.nar)
		delete(nar, name)
		g.nar = nar
	}
}

func varKey(n parser.Node) string {
	switch n := n.(type) {
	case *parser.LocalVariableReadNode:
		return n.Name
	case *parser.InstanceVariableReadNode:
		return n.Name
	}
	return ""
}

// facts is what holds of locals and ivars where pred is truthy, and where it is falsy.
func (g *typeGraph) facts(m *Method, pred parser.Node) (pos, neg map[string]Type) { //nolint:cyclop // one case per predicate form
	if pred == nil || reflect.ValueOf(pred).IsNil() {
		return nil, nil
	}
	merge := func(a, b map[string]Type) map[string]Type {
		if len(a) == 0 {
			return b
		}
		out := maps.Clone(a)
		maps.Copy(out, b)
		return out
	}
	switch p := pred.(type) {
	case *parser.ParenthesesNode:
		if st := soleStmt(p.Body); st != nil {
			return g.facts(m, st)
		}
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode:
		if o, ok := g.eval(m, p).(TOpt); ok {
			return map[string]Type{varKey(p): o.Elem}, nil
		}
	case *parser.LocalVariableWriteNode:
		if t := g.read(g.localSlot(m, p.Name)); t != nil && !isAny(t) && !isNil(t) {
			return map[string]Type{p.Name: stripOpt(t)}, nil
		}
	case *parser.AndNode:
		lp, _ := g.facts(m, p.Left)
		rp, _ := g.facts(m, p.Right)
		return merge(lp, rp), nil
	case *parser.OrNode:
		_, ln := g.facts(m, p.Left)
		_, rn := g.facts(m, p.Right)
		return nil, merge(ln, rn)
	case *parser.CallNode:
		k := varKey(p.Receiver)
		args := callArgs(p)
		switch {
		case p.Name == "!" && p.Receiver != nil:
			a, b := g.facts(m, p.Receiver)
			return b, a
		case k == "":
		case p.Name == "nil?" && len(args) == 0:
			if o, ok := g.eval(m, p.Receiver).(TOpt); ok {
				return nil, map[string]Type{k: o.Elem}
			}
		case (p.Name == "==" || p.Name == "!=") && len(args) == 1 && isNilLit(args[0]):
			if o, ok := g.eval(m, p.Receiver).(TOpt); ok {
				if p.Name == "==" {
					return nil, map[string]Type{k: o.Elem}
				}
				return map[string]Type{k: o.Elem}, nil
			}
		case (p.Name == "is_a?" || p.Name == "kind_of?") && len(args) == 1:
			if t := g.instanceOf(m, args[0]); t != nil {
				return g.isAFact(m, p.Receiver, k, t)
			}
		case p.Name == "instance_of?" && len(args) == 1:
			if t := g.instanceOf(m, args[0]); t != nil && !g.looseStrFact(m, g.eval(m, p.Receiver), t) {
				return map[string]Type{k: t}, nil
			}
		}
	}
	return nil, nil
}

// isAFact is `x.is_a?(C)`'s facts for the variable k that x reads: not known yet while x is (decision 524).
func (g *typeGraph) isAFact(m *Method, recv parser.Node, k string, t Type) (pos, neg map[string]Type) {
	cur := g.eval(m, recv)
	if isUnknown(cur) && !g.resolved {
		return map[string]Type{k: tgUnknown}, nil
	}
	if g.looseStrFact(m, cur, t) || g.heldFact(m, cur, t) {
		return nil, nil
	}
	p, n := isAFacts(cur, t)
	if n != nil {
		return map[string]Type{k: p}, map[string]Type{k: n}
	}
	return map[string]Type{k: p}, nil
}

// looseStrFact: an untyped value found to be a String may be a mutable one, so it stays untyped (decision 619).
func (g *typeGraph) looseStrFact(m *Method, cur, t Type) bool {
	return g.c.strLooseOn && m.File != nil && !m.File.isPrelude() && cur != nil && isAny(stripOpt(cur)) && !isUnknown(cur) && isClass(t, "String")
}

// heldFact: an untyped value found to be a core class the program subclasses may be the subclass, so it stays untyped (decision 632).
func (g *typeGraph) heldFact(m *Method, cur, t Type) bool {
	tc := classOf(t)
	return m.File != nil && !m.File.isPrelude() && tc != nil && cur != nil && (isAny(stripOpt(cur)) || isAbstract(stripOpt(cur))) && !isUnknown(cur) && g.c.manyGoTypes(tc)
}

// isANever is `x.is_a?(C)` on a variable whose known class or union of classes holds nothing that can be a C (decision 404).
func (g *typeGraph) isANever(m *Method, pred parser.Node) bool {
	p, ok := pred.(*parser.CallNode)
	if !ok || !isIsA(p) || varKey(p.Receiver) == "" {
		return false
	}
	t, ok := g.instanceOf(m, p.Arguments.Arguments[0]).(TClass)
	if !ok {
		return false
	}
	cur := g.eval(m, p.Receiver)
	return cur != nil && !isUnknown(cur) && cannotBeA(cur, t.C)
}

// isAFacts is what `x.is_a?(C)` tells of x, whose type is cur: true, the members of cur that are a C (a member
// above C is a C; nothing of cur is a C, plain C); false, for a union, the members that are not, nil when none can
// be ruled out. An untyped x is a C when true and unknown when false, as before.
func isAFacts(cur, t Type) (pos, neg Type) {
	tc := classOf(t)
	if tc == nil || len(t.(TClass).Args) > 0 {
		return t, nil
	}
	members := []Type{stripOpt(cur)}
	if u, ok := stripOpt(cur).(TUnion); ok {
		members = u.Members
	}
	var in, out []Type
	for _, mem := range members {
		mc := classOf(mem)
		switch {
		case isNil(mem):
			out = append(out, mem)
		case mc != nil && (mc.isSubclassOf(tc) || bignumAsInteger(mc, tc)):
			in = append(in, mem)
		case mc != nil && tc.isSubclassOf(mc):
			in = append(in, t)
			out = append(out, mem)
		default:
			out = append(out, mem)
		}
	}
	if isOpt(cur) {
		out = append(out, TNil{})
	}
	pos = t
	classless := slices.ContainsFunc(members, func(mem Type) bool { return !isNil(mem) && classOf(mem) == nil }) // a tuple is an Array
	if len(in) > 0 && !tc.IsModule && !tc.universal && !classless && !slices.ContainsFunc(members, holdsAny) {   // a subclass of a member may include a module the member does not
		pos = unionOf(in...)
	}
	if _, ok := stripOpt(cur).(TUnion); ok && len(out) < len(members)+boolInt(isOpt(cur)) && len(out) > 0 && !slices.ContainsFunc(out, holdsAny) {
		neg = unionOf(out...)
	}
	return pos, neg
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// instanceOf is the type of an instance of the class constant n names; nil when n is not one.
func (g *typeGraph) instanceOf(m *Method, n parser.Node) Type {
	tc, ok := g.eval(m, n).(TClass)
	if !ok || tc.C.metaOf == nil {
		return nil
	}
	inst := tc.C.metaOf
	args := make([]Type, len(inst.TypeParams))
	for i := range args {
		args[i] = TAny{}
	}
	return TClass{C: inst, Args: args}
}

// caseEqq is the `cond === subj` a `when` or a value pattern runs (fctx.caseEqq): a Proc's parameter, or the parameter
// of a `===` the program wrote, takes the subject (decision 627).
func (g *typeGraph) caseEqq(m *Method, cond parser.Node, subj Type) {
	switch c := cond.(type) {
	case nil, *parser.NilNode, *parser.TrueNode, *parser.FalseNode, *parser.IntegerNode, *parser.FloatNode, *parser.StringNode,
		*parser.SymbolNode, *parser.RegularExpressionNode:
		return
	case *parser.SplatNode:
		t := g.eval(m, c.Expression)
		if tt, ok := t.(TTuple); ok {
			for _, e := range tt.Elems {
				g.runEqq(m, cond, e, subj)
			}
			return
		}
		g.runEqq(m, cond, elemOf(t), subj)
		return
	}
	g.runEqq(m, cond, g.eval(m, cond), subj)
}

func (g *typeGraph) runEqq(m *Method, cond parser.Node, t, subj Type) {
	if t = stripOpt(t); t == nil {
		return
	}
	switch k := t.(type) {
	case TUnion:
		for _, u := range k.Members {
			g.runEqq(m, cond, u, subj)
		}
		return
	case TFunc:
	case TClass:
		if e := k.C.lookup("==="); e == nil || e.M.File == nil || e.M.File.isPrelude() {
			return
		}
	default:
		return
	}
	g.send(m, &parser.CallNode{Location: cond.GetLocation(), Name: "==="}, t, []Type{subj})
}

// patEqq runs each value pattern of p on what it is asked about: subj, or an element of it, whose type is not followed.
func (g *typeGraph) patEqq(m *Method, p parser.Node, subj Type) {
	parts := func(ps ...parser.Node) {
		for _, p := range ps {
			g.patEqq(m, p, TAny{})
		}
	}
	switch p := p.(type) {
	case nil, *parser.LocalVariableTargetNode, *parser.ImplicitNode, *parser.AssocSplatNode, *parser.NoKeywordsParameterNode, *parser.ImplicitRestNode, *parser.SplatNode:
	case *parser.AlternationPatternNode:
		g.patEqq(m, p.Left, subj)
		g.patEqq(m, p.Right, subj)
	case *parser.CapturePatternNode:
		g.patEqq(m, p.Value, subj)
	case *parser.ParenthesesNode:
		g.patEqq(m, p.Body, subj)
	case *parser.PinnedVariableNode:
		g.caseEqq(m, p.Variable, subj)
	case *parser.PinnedExpressionNode:
		g.caseEqq(m, p.Expression, subj)
	case *parser.ArrayPatternNode:
		if p.Constant != nil {
			g.caseEqq(m, p.Constant, subj)
		}
		parts(p.Requireds...)
		parts(p.Posts...)
	case *parser.FindPatternNode:
		if p.Constant != nil {
			g.caseEqq(m, p.Constant, subj)
		}
		parts(p.Requireds...)
	case *parser.HashPatternNode:
		if p.Constant != nil {
			g.caseEqq(m, p.Constant, subj)
		}
		for _, e := range p.Elements {
			if a, ok := e.(*parser.AssocNode); ok {
				parts(a.Value)
			}
		}
	default:
		g.caseEqq(m, p, subj)
	}
}

// whenFacts: `case x when Foo` holds x as a Foo in that branch.
func (g *typeGraph) whenFacts(m *Method, subject parser.Node, w *parser.WhenNode) map[string]Type {
	k := varKey(subject)
	if k == "" || len(w.Conditions) != 1 {
		return nil
	}
	if t := g.instanceOf(m, w.Conditions[0]); t != nil && ownEqq(classOf(t)) == nil && !g.looseStrFact(m, g.eval(m, subject), t) && !g.heldFact(m, g.eval(m, subject), t) {
		return map[string]Type{k: t}
	}
	return nil
}

// afterStmt carries past a statement what it settled: `return unless x`, `raise if x.nil?`, `x ||= v`.
func (g *typeGraph) afterStmt(m *Method, s parser.Node) {
	switch s := s.(type) {
	case *parser.IfNode:
		if s.Subsequent == nil && diverges(s.Statements) {
			_, neg := g.facts(m, s.Predicate)
			g.narrow(neg)
		}
	case *parser.UnlessNode:
		if s.ElseClause == nil && diverges(s.Statements) {
			pos, _ := g.facts(m, s.Predicate)
			g.narrow(pos)
		}
	case *parser.LocalVariableOrWriteNode:
		if o, ok := g.read(g.localSlot(m, s.Name)).(TOpt); ok && g.neverNil(m, s.Value) {
			g.narrow(map[string]Type{s.Name: o.Elem})
		}
	case *parser.InstanceVariableOrWriteNode:
		if m.Owner == nil {
			return
		}
		if o, ok := g.read(ivarSlot(g.ivarOwner(m), s.Name)).(TOpt); ok && g.neverNil(m, s.Value) {
			g.narrow(map[string]Type{s.Name: o.Elem})
		}
	}
}

func (g *typeGraph) neverNil(m *Method, n parser.Node) bool {
	t := g.eval(m, n)
	return t != nil && !isOpt(t) && !isNil(t) && !isAny(t)
}

// diverges reports a branch that never falls out of its end.
func diverges(st *parser.StatementsNode) bool {
	if st == nil || len(st.Body) == 0 {
		return false
	}
	switch l := st.Body[len(st.Body)-1].(type) {
	case *parser.ReturnNode, *parser.NextNode, *parser.BreakNode:
		return true
	case *parser.CallNode:
		return l.Receiver == nil && (l.Name == "raise" || l.Name == "fail" || l.Name == "exit" || l.Name == "abort" || l.Name == "throw")
	}
	return false
}

// flowKeywords passes a call's `name: value` arguments to the keyword parameters of the same name, and what a `**h`
// holds to every keyword parameter the call does not name; dyn is a call on an untyped receiver, which may reach
// callee (dynCall).
func (g *typeGraph) flowKeywords(m, callee *Method, args []parser.Node, dyn bool) {
	for _, a := range args {
		kh, ok := a.(*parser.KeywordHashNode)
		if !ok {
			continue
		}
		named := map[string]bool{}
		for _, e := range kh.Elements {
			as, ok := e.(*parser.AssocNode)
			if !ok {
				continue
			}
			sym, ok := as.Key.(*parser.SymbolNode)
			if !ok {
				continue
			}
			named[sym.Unescaped.Value] = true
			for _, p := range callee.Params {
				if p.Keyword && p.Pending != "" && p.Name == sym.Unescaped.Value {
					g.flowParam(callee, p, g.eval(m, as.Value), dyn)
				}
			}
		}
		for _, e := range kh.Elements {
			if sp, ok := e.(*parser.AssocSplatNode); ok && sp.Value != nil {
				g.flowSplat(callee, named, g.eval(m, sp.Value), dyn)
			}
		}
	}
}

// flowSplat passes the values of a `**h` of type h to callee's keyword parameters outside named: any of them may be in it.
func (g *typeGraph) flowSplat(callee *Method, named map[string]bool, h Type, dyn bool) {
	if h == nil && !g.resolved || isNil(h) {
		return
	}
	v := Type(TAny{})
	if hc, ok := stripOpt(h).(TClass); ok && hc.C.RubyName == "Hash" && len(hc.Args) == 2 {
		v = hc.Args[1]
	} else if holdsUnknown(h) && !g.resolved {
		return
	}
	for _, p := range callee.Params {
		switch {
		case !p.Keyword || p.Pending == "" || named[p.Name]:
		case !dyn && otherClass(p.Default, v): // `**{before: "a"}` beside `children: []`: nothing says h holds children, nor that it does not
			g.last = "**splat of another type than the default"
			g.flow(paramSlot(p.Pending), TAny{})
		case isAny(v) && !dyn: // not left out of the join as an untyped argument is: `size: 1` would make a `size: 2.5` in h an Integer
			g.last = "untyped **splat"
			g.flow(paramSlot(p.Pending), v)
		default:
			g.flowParam(callee, p, v, dyn)
		}
	}
}

// otherClass reports a literal default of another class than v, a known class: only numbers of two classes join.
func otherClass(def parser.Node, v Type) bool {
	want := ""
	switch def.(type) {
	case *parser.ArrayNode:
		want = "Array"
	case *parser.HashNode:
		want = "Hash"
	case *parser.StringNode, *parser.InterpolatedStringNode:
		want = "String"
	case *parser.SymbolNode:
		want = "Symbol"
	case *parser.IntegerNode, *parser.FloatNode:
		want = "Integer"
	case *parser.TrueNode, *parser.FalseNode:
		want = "Boolean"
	}
	c := classOf(stripOpt(v))
	return want != "" && c != nil && !c.IsModule && !c.universal && c.RubyName != want && (want != "Integer" || numLevel(c) < 0)
}

// superKeywords passes the keywords of a super in m, or for a bare super m's own, to callee's.
func (g *typeGraph) superKeywords(m, callee *Method, n parser.Node) {
	if sn, ok := n.(*parser.SuperNode); ok {
		if sn.Arguments != nil {
			g.flowKeywords(m, callee, sn.Arguments.Arguments, false)
		}
		return
	}
	named := map[string]bool{}
	for _, own := range m.Params {
		if !own.Keyword {
			continue
		}
		named[own.Name] = true
		for _, p := range callee.Params {
			if p.Keyword && p.Pending != "" && p.Name == own.Name {
				g.flowParam(callee, p, g.paramType(m, own.Name), false)
			}
		}
	}
	for _, own := range m.Params {
		if own.KwRest {
			g.flowSplat(callee, named, g.paramType(m, strings.TrimLeft(own.Name, "*&")), false)
		}
	}
}

// methodObj is `recv.method(:name)` or `cls.instance_method(:name)` with a literal name: a Method[F] or
// UnboundMethod[F], F built by code generation's methodSig from the parameters as the graph types them. nil when it
// is not one (the receiver's own `method`, a name not found): the call is typed like any other.
func (g *typeGraph) methodObj(m *Method, n *parser.CallNode) Type {
	unbound, ok := methodObjName(n.Name)
	ca := callArgs(n)
	if !ok || n.Block != nil || len(ca) != 1 || literalName(ca[0]) == "" {
		return nil
	}
	lit := literalName(ca[0])
	recv, self := g.self(m), true
	if n.Receiver != nil {
		_, self = n.Receiver.(*parser.SelfNode)
		recv = g.eval(m, n.Receiver)
	}
	if recv == nil || isUnknown(recv) {
		return nil
	}
	anyMethod := func(c string) Type { return TClass{C: g.c.classes[c], Args: []Type{TAny{}}} }
	if !unbound && !self && methodDyn(recv, g.c.pruneGems && m.File != nil && g.c.gemFile(m.File)) {
		return anyMethod("Method")
	}
	rc, ok := recv.(TClass)
	if !ok || rc.C.lookup(n.Name) != nil || g.c.topDefs[n.Name] != nil { // the receiver's own `method`
		return nil
	}
	var selfT Type
	if unbound {
		if rc.C.metaOf == nil || len(rc.C.metaOf.TypeParams) > 0 {
			return nil
		}
		rc = rc.C.metaOf.instance()
		selfT = rc
	}
	e := rc.C.lookup(lit)
	if e == nil || g.c.topOverKernel(e, lit) {
		if td := g.c.topDefs[lit]; td != nil {
			e = &entry{M: td}
		}
	}
	if e == nil {
		return nil
	}
	if unbound {
		return g.methodOf("UnboundMethod", e, rc, selfT)
	}
	fe, twins := methodFnOf(e)
	if twins {
		return anyMethod("Method")
	}
	mt := g.methodOf("Method", fe, rc, nil)
	if tc, ok := mt.(TClass); ok && fe != e { // F is the shortest overload's
		if ft, ok := tc.Args[0].(TFunc); ok {
			ft.Opt = optC
			tc.Args[0] = ft
		}
	}
	return mt
}

// byShape is a call typed from how it is written, before its receiver is looked at: a Method value, and what code
// generation rewrites (rewriteOf), typed as what it is compiled as.
func (g *typeGraph) byShape(m *Method, n *parser.CallNode) (Type, bool) {
	if t := g.methodObj(m, n); t != nil {
		return t, true
	}
	if t, ok := g.recRead(m, n); ok {
		return t, true
	}
	if rw := g.rewriteOf(n); rw != nil {
		return g.eval(m, rw), true
	}
	return nil, false
}

// methodOf is a Method or UnboundMethod of e taken from a recv: F from the parameters as the graph types them.
func (g *typeGraph) methodOf(kind string, e *entry, rc TClass, selfT Type) Type {
	env := receiverEnv(e, expr{typ: rc})
	ret, declared := sigRet(e.M)
	if !declared {
		rets := []Type{g.returns(e.M)}
		for _, o := range g.overriders(rc.C, e.M.Name, e.Owner) {
			if r, ok := sigRet(o); ok {
				rets = append(rets, r)
			} else {
				rets = append(rets, g.returns(o))
			}
		}
		if ret = g.joinAll(rets); ret == nil && !g.resolved {
			return tgUnknown
		}
	}
	ft := methodSig(e.M, selfT, func(p Param) Type {
		if p.Pending != "" {
			return g.paramValue(p)
		}
		return subst(p.Type, env)
	}, subst(ret, env))
	if slices.ContainsFunc(ft.Params, func(t Type) bool { return t == nil }) {
		return tgUnknown
	}
	return TClass{C: g.c.classes[kind], Args: []Type{ft}}
}

// bodyOf is the method standing for a class body's statements run from m: self is the class, names resolve from scope.
func (g *typeGraph) bodyOf(m *Method, scope []*Class, file *File) *Method {
	cls := scope[len(scope)-1]
	key := m.Name + " in " + cls.Name
	bm := g.bodies[key]
	if bm == nil {
		bm = &Method{Name: key, Kind: kindDef, Node: m.Node, Scope: scope, Owner: cls.meta}
		bm.File = file
		g.bodies[key] = bm
	}
	return bm
}

// blockParams is a block's or lambda's parameter list, nil for none. A block of `_1`, `_2` or `it` has the list it
// stands for (`|_1, _2|`, `|it|`), as code generation binds it (blockParamNames).
func (g *typeGraph) blockParams(p parser.Node) *parser.ParametersNode {
	var names []string
	switch p := p.(type) {
	case *parser.BlockParametersNode:
		return p.Parameters
	case *parser.NumberedParametersNode:
		for i := 1; i <= int(p.Maximum); i++ {
			names = append(names, "_"+strconv.Itoa(i))
		}
	case *parser.ItParametersNode:
		names = []string{"it"}
	default:
		return nil
	}
	if ps := g.implicitParams[p]; ps != nil {
		return ps
	}
	loc := p.GetLocation()
	ps := &parser.ParametersNode{Location: loc}
	for _, name := range names {
		ps.Requireds = append(ps.Requireds, &parser.RequiredParameterNode{Location: loc, Name: name})
	}
	if g.implicitParams == nil {
		g.implicitParams = map[parser.Node]*parser.ParametersNode{}
	}
	g.implicitParams[p] = ps
	return ps
}

// rewriteOf is the expression code generation compiles call n as (lastMatchRewrite), the same node each time; nil for none.
func (g *typeGraph) rewriteOf(n *parser.CallNode) parser.Node {
	rw, ok := g.rewrites[n]
	if !ok {
		if g.rewrites == nil {
			g.rewrites = map[*parser.CallNode]parser.Node{}
		}
		if rw = lastMatchRewrite(n); rw == nil {
			rw = g.c.mixedLit(n)
		}
		g.rewrites[n] = rw
	}
	return rw
}

// lookupClass resolves a constant by the method's lexical scope, as Ruby does; a non-class constant is nil here.
func (g *typeGraph) lookupClass(m *Method, n parser.Node) (k *Class) {
	defer func() {
		if recoverGraph(recover()) { // lookupConst reports an unknown name as a compile error: the graph only skips it
			k = nil
		}
	}()
	k, _ = g.c.lookupConst(m.File, n, m.Scope)
	return k
}

// classRef is the class a constant argument names, as code generation resolves it; nil for a name it cannot.
func (g *typeGraph) classRef(m *Method, n parser.Node) (k *Class) {
	defer func() {
		if recoverGraph(recover()) {
			k = nil
		}
	}()
	return g.c.classRefIn(m.File, m.Scope, n)
}

// elemOf is what one target of a multiple assignment from v holds.
func elemOf(v Type) Type {
	if tc, ok := v.(TClass); ok && tc.C.RubyName == "Array" && len(tc.Args) == 1 {
		return tc.Args[0]
	}
	if tt, ok := v.(TTuple); ok && len(tt.Elems) > 0 {
		return joinAllUnion(tt.Elems)
	}
	if isUnknown(v) { // what a value not known yet holds is not known yet either, not untyped for good
		return v
	}
	return TAny{}
}

// lookupConstVal is a value constant n names from m's scope, so a constant assigned in another file is one slot.
func (g *typeGraph) lookupConstVal(m *Method, n parser.Node) (cls *Class, k *Const) {
	defer func() {
		if recoverGraph(recover()) {
			cls, k = nil, nil
		}
	}()
	return g.c.lookupConst(m.File, n, m.Scope)
}

// annotatedIvar: only a declared type stands without a write; a discovered one is the compiler's answer, not an input.
func (g *typeGraph) annotatedIvar(iv *Ivar) bool {
	return iv.Owner != nil && iv.Owner.File != nil && iv.Owner.File.isPrelude()
}

// positional drops the trailing keyword hash a call's argument list ends with: it is not a positional argument.
func positional(n *parser.CallNode, args []Type) []Type {
	ca := callArgs(n)
	if len(ca) > 0 && len(args) == len(ca) {
		if _, kw := ca[len(ca)-1].(*parser.KeywordHashNode); kw {
			return args[:len(args)-1]
		}
	}
	return args
}

// intrinsic is what the codegen answers for a name with no method entry (raise, is_a?, class, ...); false for any other name.
func intrinsic(g *typeGraph, m *Method, n *parser.CallNode, recv Type) (Type, bool) {
	if x := marshalCopy(n); x != nil { // a deep copy is what it copies
		if t := g.eval(m, x); t == nil || !isAny(t) {
			return t, true
		}
	}
	if t := g.universalRet(m, n); t != nil { // the same whatever the receiver is
		return t, true
	}
	switch name := n.Name; name {
	case "raise", "fail", "exit", "abort", "throw":
		return nil, true
	case "__dir__":
		return g.cls("String"), true
	case "__method__", "__callee__":
		return TOpt{Elem: g.cls("Symbol")}, true
	case "instance_of?", "eql?", "frozen?", "block_given?", "===": // not `=~`: a class's own answers by its signature (String's is Integer?)
		return g.cls("Boolean"), true
	case "freeze", "dup", "clone", "itself", "tap":
		return recv, true
	case "to_proc":
		if tc, ok := recv.(TClass); ok && tc.C.RubyName == "Symbol" {
			return TFunc{Proc: true, Params: []Type{TAny{}}, Rest: true, Ret: TAny{}}, true
		}
	}
	return nil, false
}

// attrCall reads or writes the ivar an attr reader or writer stands for, so it is the ivar's slot and not a signature.
func (g *typeGraph) attrCall(e *entry, args []Type) (Type, bool) {
	if ivar, ok := strings.CutSuffix(e.M.Name, "="); ok && e.M.Kind == kindAttrWriter && len(args) == 1 {
		g.flow(ivarSlot(e.Owner, "@"+ivar), args[0])
		if len(e.M.Params) == 1 && e.M.Params[0].Pending != "" { // the writer's parameter is a parameter like any other
			a := args[0]
			if a == nil && g.resolved {
				a = TAny{}
			}
			if a != nil && (g.resolved || !holdsUnknown(a)) {
				g.flow(paramSlot(e.M.Params[0].Pending), eraseUnknown(a))
			}
		}
		return args[0], true
	}
	if e.M.Kind != kindAttrReader {
		return nil, false
	}
	if !e.M.inferRet && e.M.Ret != nil && !mentionsVar(e.M.Ret) { // a signature declares it
		if isAny(e.M.Ret) {
			g.last = "attr declared untyped: " + e.Owner.RubyName + "#" + e.M.Name
		}
		return e.M.Ret, true
	}
	if t := g.ivar(e.Owner, "@"+e.M.Name); t != nil {
		return t, true
	}
	if e.M.Ret != nil && !mentionsVar(e.M.Ret) {
		return e.M.Ret, true
	}
	return nil, true
}

// tgKnown stands not-known-yet for a part nothing has typed yet: a type holds no nil part, and the part is typed by
// the time the graph settles (or untyped then).
func tgKnown(t Type) Type {
	if t == nil {
		return tgUnknown
	}
	return t
}

// complete reports a type with no nil part anywhere, which unify and String may then read.
func complete(t Type) bool {
	return !typeHolds(t, inUnions, func(t Type) bool {
		if isStrBuf(t) {
			panic(strBufUnhandled("complete"))
		}
		c, ok := t.(TClass)
		return t == nil || ok && len(c.Args) != len(c.C.TypeParams)
	})
}

func tgString(t Type) string {
	if t == nil {
		return "(none)"
	}
	if !complete(t) {
		return "(incomplete)"
	}
	if isUnknown(t) {
		return "(not known yet)"
	}
	if holdsUnknown(t) {
		return typeString(t) + " (parts not known yet)"
	}
	return typeString(t)
}

// rootOf says where an untyped receiver came from, one step back: the report's work list.
func (g *typeGraph) rootOf(m *Method, n parser.Node) string {
	switch n := n.(type) {
	case nil:
		return "compound assignment"
	case *parser.LocalVariableReadNode:
		for _, p := range m.Params {
			if strings.TrimLeft(p.Name, "*&") == n.Name {
				switch {
				case p.Pending == "":
					return "parameter declared untyped"
				case strings.HasPrefix(p.Name, "&"):
					return "block parameter"
				}
				return "parameter typed from use: " + g.whyAny[paramSlot(p.Pending)]
			}
		}
		return "local: " + g.whyAny[g.localSlot(m, n.Name)]
	case *parser.InstanceVariableReadNode:
		if m.Owner == nil {
			return "ivar at the top level"
		}
		return "ivar: " + g.whyAny[ivarSlot(g.ivarOwner(m), n.Name)]
	case *parser.CallNode:
		if w := g.callWhy[n]; !strings.HasPrefix(w, "call on untyped") {
			return "result of " + n.Name + ": " + w
		}
		return g.rootOf(m, n.Receiver) // a chain: what its first receiver was
	case *parser.SelfNode:
		return "self"
	}
	return strings.TrimPrefix(fmt.Sprintf("%T", n), "*parser.")
}

// fill: a call that stores into an empty literal held by a local or an ivar (`@xs << x`, `h[k] = v`) types what the
// variable holds, as the compiler's open containers do.
func (g *typeGraph) fill(m *Method, n *parser.CallNode, rc TClass, env map[string]Type) {
	args := slices.Clone(rc.Args)
	changed := false
	for i, tp := range rc.C.TypeParams {
		if t, ok := env[tp]; ok && isUnknown(args[i]) && t != nil && !holdsUnknown(t) && complete(t) && !mentionsVar(t) && !isNil(t) {
			args[i], changed = t, true
		}
	}
	if !changed {
		return
	}
	t := TClass{C: rc.C, Args: args}
	switch r := n.Receiver.(type) {
	case *parser.LocalVariableReadNode:
		for _, p := range m.Params {
			if strings.TrimLeft(p.Name, "*&") == r.Name {
				switch {
				case p.Pending == "":
				case p.Rest && len(args) == 1: // a rest parameter's slot is what it holds
					g.flow(paramSlot(p.Pending), args[0])
				case !p.Rest:
					g.flow(paramSlot(p.Pending), t)
				}
				return
			}
		}
		g.flow(g.localSlot(m, r.Name), t)
	case *parser.InstanceVariableReadNode:
		if m.Owner != nil {
			g.flow(ivarSlot(g.ivarOwner(m), r.Name), t)
		}
	case *parser.CallNode:
		g.fillReader(r, t)
	case *parser.ClassVariableReadNode:
		if g.c.openClassVar(m.Owner, m.Scope, r.Name) != nil {
			g.flow(g.cvarSlot(m, r.Name), TClass{C: rc.C, Args: g.cvarElems(args)})
		}
	case *parser.ConstantReadNode, *parser.ConstantPathNode: // an empty constant its uses fill (decision 671)
		if _, k := g.lookupConstVal(m, r); k != nil && g.c.openClassVars()[k.RubyName] == k {
			if g.c.gemFile(k.File) {
				args = g.cvarElems(args)
			}
			for i, t := range args { // a Proc or a mutable String is held untyped, as in a class variable
				if holdsFunc(t) || holdsStrBuf(t) {
					args = slices.Clone(args)
					args[i] = TAny{}
				}
			}
			g.flow("k:"+k.RubyName, TClass{C: rc.C, Args: args})
		}
	}
}

// ivar is an ivar's type where it is read: what was written to it, and nil unless initialize assigns it (Crystal's
// rule and the compiler's).
func (g *typeGraph) ivar(cls *Class, name string) Type {
	if t := g.declaredIvar(cls, name); t != nil {
		return t
	}
	t := g.read(ivarSlot(cls, name))
	if t == nil || isAny(t) || isOpt(t) || isNil(t) || g.setInInit(cls, name) {
		return t
	}
	return optOf(t)
}

// declaredIvar is the ivar's type where code generation declared it, nil where the graph's slot is the type.
func (g *typeGraph) declaredIvar(cls *Class, name string) Type {
	iv := g.c.findIvar(cls, name)
	if iv == nil || iv.Type == nil || holdsAny(iv.Type) {
		return nil
	}
	ivt := g.c.strPlain(iv.Type)
	if !complete(ivt) { // a container discovery left open is the graph's to fill
		return nil
	}
	// discovery ran before any parameter was typed: what the graph sees written joins in, unless the graph's own
	// view is the weaker one (an untyped part discovery knows better)
	s := g.read(ivarSlot(cls, name))
	if g.read("sw:"+ivarSlot(cls, name)) != nil { // a computed send may be its attr writer: untyped
		return TAny{}
	}
	if t, ok := untypedOver(ivt, s, true, false); ok && !holdsUnknown(s) { // discovery's Array[Integer] from `c ? [2, 5] : list` read the untyped rest param as not yet known (decision 536)
		return t
	}
	if isOpt(ivt) && g.c.userFile(cls.File) && g.c.ivarInitFirst[ivarKey{iv.Owner, name}] && !g.c.nilIvars[ivarKey{iv.Owner, name}] {
		// discovery read @x before initialize's `@x = x` typed it, as x was not typed yet: nothing stored nil. Left T?,
		// it went round for good: `Num.new(v)` gave initialize the T? it read back (decision 629). A nil the graph sees joins in.
		ivt = stripOpt(ivt)
	}
	if s == nil || holdsAny(s) || holdsUnknown(s) {
		return ivt
	}
	return g.join(ivt, s)
}

// ivarWritten: codegen converts the stored value to a declared ivar's type and the expression is the ivar, so callers see that type, non-nil when what was stored is (expr_vars.go's ivarWritten; decision 512).
func (g *typeGraph) ivarWritten(cls *Class, name string, def, stored Type) Type {
	t := g.declaredIvar(cls, name)
	if t == nil || isAny(t) {
		return def
	}
	if stored != nil && !isOpt(stored) && !isNil(stored) && !isAny(stored) {
		return stripOpt(t)
	}
	return t
}

func (g *typeGraph) setInInit(cls *Class, name string) bool {
	key := cls.Name + name
	if v, ok := g.inInit[key]; ok {
		return v
	}
	found := false
	if e := cls.lookup("initialize"); e != nil && e.M.Node != nil && e.M.Node.Body != nil {
		var walk func(n parser.Node)
		walk = func(n parser.Node) {
			if found || n == nil || reflect.ValueOf(n).IsNil() {
				return
			}
			switch w := n.(type) {
			case *parser.InstanceVariableWriteNode:
				found = found || w.Name == name
			case *parser.InstanceVariableOrWriteNode:
				found = found || w.Name == name
			case *parser.InstanceVariableTargetNode:
				found = found || w.Name == name
			}
			for _, c := range n.CompactChildNodes() {
				walk(c)
			}
		}
		walk(e.M.Node.Body)
		found = found && !slices.Contains(g.c.skippedIvars(e.M.Owner), name)
	}
	g.inInit[key] = found
	return found
}

// arm is the overload of m a call takes, by armOf's rule on the types solved so far, with its return and what it gives
// the call's block; ok is false when m has none, none fits, or an argument is not typed yet.
// ponytail: literal-value arms (decision 12) are matched by class only.
func (g *typeGraph) arm(m *Method, args []parser.Node, types []Type) (ret Type, block []Type, ok bool) {
	if len(m.arms) == 0 {
		return nil, nil, false
	}
	defer func() {
		if recoverGraph(recover()) { // resolveType reports an unknown name as a compile error
			ret, block, ok = nil, nil, false
		}
	}()
	known := true
	arm, sc := g.c.armOf(m, args, func(i int, t rbs.Type, sc typeScope) bool {
		pt := g.c.resolveType(t, sc)
		if i >= len(types) || types[i] == nil || !complete(types[i]) || holdsAny(types[i]) {
			known = known && i < len(types) && isAny(types[i])
			return !takesAny(m.arms[len(m.arms)-1])
		}
		return mentionsVar(pt) || isAny(pt) || fits(types[i], pt)
	})
	if arm == nil {
		return nil, nil, false
	}
	if known {
		block = g.c.armBlockParams(m, arm, sc)
	}
	return g.c.resolveType(arm.Return, sc), block, true
}

// twin is twinFor after the `@self` form the receiver's type picks (`compact` on an Array[T?] is `__compact_opt`), by
// code generation's own rule (selfTwin).
func (g *typeGraph) twin(rc TClass, e *entry, n *parser.CallNode, args []Type) *entry {
	if !strings.HasPrefix(e.M.Name, "__") && complete(rc) && !holdsUnknown(rc) {
		if r := g.c.selfTwin(e.M, rc.C, "__"+overloadBase(e.M.Name)+"_", rc, len(args), n.Block != nil); r != nil {
			return r
		}
	}
	return twinFor(rc.C, e, n, args)
}

// twinFor is the prelude definition a call's shape picks: `first` with no argument is `__first_0`, `each` with no
// block `__each_enum`; e itself when the class has no such twin.
func twinFor(cls *Class, e *entry, n *parser.CallNode, args []Type) *entry {
	argc := len(args)
	base := "__" + overloadBase(e.M.Name) + "_"
	switch { // a block the method does not take, or none where it takes one: code generation's own choice, made first
	case n.Block != nil && e.M.Block == nil:
		if r := manyTwin(e.M, cls, callArgs(n), true); r != nil {
			return r
		}
		if r := blockOverload(cls, base, argc); r != nil {
			return r
		}
		return e
	case n.Block == nil && e.M.Block != nil:
		if r := blocklessOverload(e.M, cls, base, argc); r != nil {
			return r
		}
	}
	if argc >= 1 && classTwins(e.M.Name) && !slices.ContainsFunc(callArgs(n), isSplat) { // `xs[1..2]` is `__idx_range` (decision 12)
		if isAny(args[0]) && !isUnknown(args[0]) {
			if r := cls.lookup(base + "dyn"); r != nil { // `time - json["at"]` (decision 610)
				return r
			}
		}
		if c, ok := stripOpt(args[0]).(TClass); ok {
			if r := cls.lookup(base + twinName(c.C)); r != nil && argc >= requiredArgs(r.M) && argc <= len(r.M.Params) {
				return r
			}
		}
	}
	if r := manyTwin(e.M, cls, callArgs(n), false); r != nil {
		return r
	}
	if argc < requiredArgs(e.M) || argc > len(e.M.Params) && !slices.ContainsFunc(e.M.Params, func(p Param) bool { return p.Rest }) {
		if r := cls.lookup(base + strconv.Itoa(argc)); r != nil { // a count the method cannot take: `__<name>_<count>`
			return r
		}
	}
	return e
}

// partJoin joins what a container holds: values of unrelated classes make it untyped, where a variable would hold
// their union.
func (g *typeGraph) partJoin(a, b Type) Type {
	j := g.join(a, b)
	if isUnion(stripOpt(j)) && !isUnion(stripOpt(a)) && !isUnion(stripOpt(b)) && (!isNumeric(stripOpt(a)) || !isNumeric(stripOpt(b))) {
		return TAny{}
	}
	return j
}

func (g *typeGraph) partJoinAll(ts []Type) Type {
	var out Type
	for _, t := range ts {
		switch {
		case t == nil:
		case out == nil:
			out = t
		default:
			out = g.partJoin(out, t)
		}
	}
	return out
}

// castsMember is a generated Struct/Data method that stores an untyped value as the member's own type, which its typed
// writes decide: every such class has them, used or not, and they made each member untyped.
func castsMember(m *Method) bool {
	return m.valueGen && (m.Name == "[]=" || m.Name == "__kw_initialize")
}

// attrWriters indexes the program's attr writers by name.
func (g *typeGraph) attrWriters() map[string][]*Method {
	if g.writers == nil {
		g.writers = map[string][]*Method{}
		for _, cls := range g.c.classList {
			for _, m := range cls.MethodList {
				if m.Kind == kindAttrWriter && m.Owner == cls && (m.File == nil || !m.File.isPrelude()) {
					g.writers[m.Name] = append(g.writers[m.Name], m)
				}
			}
		}
	}
	return g.writers
}

// holdsVoid reports a type with a void part, which Go has no type for; a Proc's result may be void.
func holdsVoid(t Type) bool {
	return typeHolds(t, inUnions|inProcParams, func(t Type) bool {
		if isStrBuf(t) {
			panic(strBufUnhandled("holdsVoid"))
		}
		_, ok := t.(TVoid)
		return ok
	})
}

// sendByName is `send(name, args)` on a known class: a literal name is that call, a name with a literal prefix or
// suffix (`"convert_#{type}"`) reaches the class's matching methods, whose parameters its arguments type (decision
// 353). The result of a computed send is untyped.
func (g *typeGraph) sendByName(m *Method, n *parser.CallNode, rc TClass, ca []parser.Node, args []Type) Type {
	if lit := literalName(ca[0]); lit != "" {
		return g.callOn(m, &parser.CallNode{Location: n.Location, Name: lit, Block: n.Block}, rc, args[1:])
	}
	g.last = "computed send"
	g.noteNamedSend(m, n, ca)
	pre, suf, ok := namePattern(ca[0])
	bounded := g.sendNames[n]
	if ok = ok || bounded != nil; ok && bounded == nil {
		bounded = func(name string) bool { return namePat{pre, suf}.match(name) }
	}
	optionalOnly := !ok // decision 423: a wholly computed name in user code types only defaulted parameters
	if optionalOnly && (len(args) == 1 || m.File == nil || g.c.gemFile(m.File)) {
		return TAny{}
	}
	if slices.ContainsFunc(ca[1:], func(a parser.Node) bool {
		switch a.(type) {
		case *parser.SplatNode, *parser.KeywordHashNode, *parser.BlockArgumentNode, *parser.ForwardingArgumentsNode:
			return true
		}
		return false
	}) {
		return TAny{}
	}
	seen := map[*Method]bool{}
	var walk func(k *Class)
	walk = func(k *Class) {
		for _, e := range k.methodSet() {
			cm := e.M
			if seen[cm] || bounded != nil && !bounded(cm.Name) {
				continue
			}
			seen[cm] = true
			g.sendReaches(k, cm, args[1:], optionalOnly)
		}
		for _, sub := range k.Subclasses {
			walk(sub)
		}
	}
	walk(rc.C)
	return TAny{}
}

// holdsUntyped reports whether t is or contains untyped other than not known yet.
func holdsUntyped(t Type) bool {
	return typeHolds(t, inUnions, func(t Type) bool {
		if isStrBuf(t) {
			panic(strBufUnhandled("holdsUntyped"))
		}
		return isAny(t) && !isUnknown(t)
	})
}

func eraseUnknownIf(resolved bool, t Type) Type {
	if resolved {
		return eraseUnknown(t)
	}
	return t
}

// reassigned: a parameter assigned in its body holds that value too (`args += extra`, `opts = defaults.merge(opts)`).
func (g *typeGraph) reassigned(m *Method, name string, v Type) {
	for _, p := range m.Params {
		if p.Pending == "" || strings.TrimLeft(p.Name, "*") != name || v == nil || !g.resolved && holdsUnknown(v) {
			continue
		}
		v = eraseUnknown(v)
		if p.Rest {
			v = elemOf(v)
		}
		if _, proc := stripOpt(v).(TFunc); proc && g.gemKey[p.Pending] { // `observer = block` beside callers' objects (concurrent-ruby's observer sets; decision 664)
			g.flow(ownSlot(p.Pending), v)
			continue
		}
		if holdsAny(v) && !isAny(v) { // as a call's argument holding untyped: left out of the join
			if !g.gemKey[p.Pending] { // it alone would type a parameter no call does
				g.flow(weakSlot(p.Pending), v)
			}
			continue
		}
		if g.gemKey[p.Pending] {
			g.flow(ownSlot(p.Pending), v)
			continue
		}
		g.flow(paramSlot(p.Pending), v)
	}
}

// ownSlot holds what a gem's method assigns to its own parameter. It widens what callers pass and says nothing with no
// caller: racc's `__send__(method_id, vals, stack, vals[0])` passes anything as the `result` that `result = Node.new` writes.
func ownSlot(k pendingKey) string { return "ow:" + string(k) }

// newBlock evaluates the block given to Foo.new: its parameters are what initialize's signature or its yields pass.
func (g *typeGraph) newBlock(m *Method, b *parser.BlockNode, inst *Class, self Type) {
	g.blockSeen[b] = true
	e := inst.lookup("initialize")
	switch {
	case e != nil && e.M.Block != nil && (e.M.File == nil || e.M.File.isPrelude()):
		g.block(m, b, e.M.Block, map[string]Type{"Self": self})
		return
	case e != nil && e.M.Node != nil:
		if bp := g.blockParams(b.Parameters); bp != nil {
			defer g.shadow(bp.Requireds)()
			for i, r := range bp.Requireds {
				if rp, ok := r.(*parser.RequiredParameterNode); ok {
					if t := g.read(yieldSlot(e.M, i)); t != nil {
						g.flow(g.localSlot(m, rp.Name), t)
					}
				}
			}
		}
	}
	g.loopBody(m, b.Body, true)
}

// blockUntyped walks a block whose parameters nothing types: untyped once the graph has settled.
func (g *typeGraph) blockUntyped(m *Method, b *parser.BlockNode) {
	g.blockSeen[b] = true
	if bp := g.blockParams(b.Parameters); bp != nil {
		defer g.shadow(bp.Requireds)()
	}
	if bp := g.blockParams(b.Parameters); bp != nil && g.resolved {
		for _, r := range bp.Requireds {
			if rp, ok := r.(*parser.RequiredParameterNode); ok {
				g.flow(g.localSlot(m, rp.Name), TAny{})
			}
		}
	}
	g.loopBody(m, b.Body, true)
}

// untypeVars replaces each type variable left in t by untyped.
func untypeVars(t Type) Type { return untypeVarsTo(t, TAny{}) }

// untypeVarsTo replaces each type variable left in t by to, outside unions and Procs.
func untypeVarsTo(t, to Type) Type {
	switch t.(type) {
	case TStrBuf:
		panic(strBufUnhandled("untypeVarsTo"))
	case TVar:
		return to
	case TFunc, TUnion:
		return t
	case TAny, TClass, TNil, TOpt, TTuple, TVoid:
	}
	t = mapParts(t, func(p Type) Type { return untypeVarsTo(p, to) })
	if o, ok := t.(TOpt); ok {
		return optOf(o.Elem)
	}
	return t
}

// isAssignName reports a writer's name (`x=`, `[]=`), not a comparison's.
func isAssignName(name string) bool {
	switch name {
	case "==", "!=", "<=", ">=", "===":
		return false
	}
	return strings.HasSuffix(name, "=")
}

// pendingMethods are the methods whose parameters the graph types: the ones it walks, and the attr writers, which
// have no body to walk.
func (g *typeGraph) pendingMethods() []*Method {
	out := slices.Clone(g.methods)
	for m := range g.preludePending {
		out = append(out, m)
	}
	for _, ws := range g.attrWriters() {
		out = append(out, ws...)
	}
	return out
}

// lamRoot is the lambda whose slots src shares.
func (g *typeGraph) lamRoot(src lambdaSrc) lambdaSrc {
	for {
		to, ok := g.lamAlias[src]
		if !ok {
			return src
		}
		src = to
	}
}

// alias makes two lambdas share parameter and result slots; what the absorbed one held flows into the other's.
func (g *typeGraph) alias(a, b lambdaSrc) lambdaSrc {
	x, y := g.lamRoot(a), g.lamRoot(b)
	if x == y {
		return x
	}
	if y < x {
		x, y = y, x
	}
	g.lamAlias[y] = x
	if g.looseLams[y] {
		g.looseLams[x] = true
	}
	g.lamSlots[x] = max(g.lamSlots[x], g.lamSlots[y])
	if g.c.procSplat[x] || g.c.procSplat[y] || g.lamSplats[x] || g.lamSplats[y] { // a call of either may split its lone Array
		if g.lamSplats == nil {
			g.lamSplats = map[lambdaSrc]bool{}
		}
		g.lamSplats[x] = true
	}
	for i := range 8 {
		if n := g.nodes["la:"+string(y)+strconv.Itoa(i)]; n != nil && n.t != nil {
			g.flow("la:"+string(x)+strconv.Itoa(i), n.t)
		}
	}
	if n := g.nodes["lr:"+string(y)]; n != nil {
		g.flow("lr:"+string(x), n.t)
		for _, r := range n.order {
			g.enqueue(r)
		}
	}
	for _, src := range slices.Sorted(maps.Keys(g.lamIn)) { // the literals now read other slots; sorted, so the work list is one order
		if g.lamRoot(src) == x {
			g.enqueue(g.lamIn[src])
		}
	}
	return x
}

func (g *typeGraph) lambdaArg(src lambdaSrc, i int) string {
	return "la:" + string(g.lamRoot(src)) + strconv.Itoa(i)
}
func (g *typeGraph) lambdaRet(src lambdaSrc) string { return "lr:" + string(g.lamRoot(src)) }

// lambda is a lambda literal in m: a value whose calls type its parameters and whose body types its calls. The type
// carries only where it was written; its parameters and result live in slots keyed by that.
func (g *typeGraph) lambda(m *Method, n parser.Node, params *parser.ParametersNode, body parser.Node) Type {
	if m.File == nil {
		return g.gapOf("lambda outside a file")
	}
	src := lambdaSrcAt(m.File, n.GetLocation().StartOffset)
	np := 0
	if params != nil {
		defer g.shadow(params.Requireds)()
		for i, r := range params.Requireds {
			rp, ok := r.(*parser.RequiredParameterNode)
			if !ok {
				continue
			}
			np = i + 1
			t := g.read(g.lambdaArg(src, i))
			if t == nil && g.resolved {
				t = TAny{}
			}
			g.flow(g.localSlot(m, rp.Name), t)
		}
	}
	if isProcCall(n) {
		if g.looseLams == nil {
			g.looseLams = map[lambdaSrc]bool{}
		}
		g.looseLams[g.lamRoot(src)] = true
	}
	if procSplats(n, params) {
		g.c.noteProcSplat(src)
	}
	g.lambdas[src] = max(g.lambdas[src], np)
	g.lamSlots[g.lamRoot(src)] = max(g.lamSlots[g.lamRoot(src)], np)
	g.lamIn[src] = m
	old, mark := g.nar, len(g.kills)
	g.nar = nil
	v := g.loopBody(m, body, true)
	g.flowFields(m, g.lambdaRet(src), body)
	g.leave(old, mark, nil)
	if v == nil && g.resolved {
		v = TNil{}
	}
	g.flow(g.lambdaRet(src), v)
	return TFunc{Proc: true, Src: src, Ret: TAny{}} // Ret only so the type prints: the result is the slot's
}

// flowLambdaArgs flows a call's arguments into the literal's parameter slots; a splatting literal's lone argument is
// split across its parameters, so every slot is untyped (decision 546).
func (g *typeGraph) flowLambdaArgs(f TFunc, args []Type) {
	if root := g.lamRoot(f.Src); len(args) == 1 && (g.c.procSplat[f.Src] || g.c.procSplat[root] || g.lamSplats[root]) {
		for i := range g.lamSlots[root] {
			g.flow(g.lambdaArg(f.Src, i), TAny{})
		}
		return
	}
	for i, a := range args {
		if a == nil && g.resolved {
			a = TAny{}
		}
		if a != nil && (g.resolved || !holdsUnknown(a)) {
			g.flow(g.lambdaArg(f.Src, i), eraseUnknown(a))
		}
	}
}

// callLambda is `f.call(args)`, `f.(args)`, `f[args]` on a lambda the graph saw written.
func (g *typeGraph) callLambda(f TFunc, name string, args []Type, splat bool) (Type, bool) {
	if name != "call" && name != "()" && name != "[]" && name != "yield" && name != "===" {
		return nil, false
	}
	if f.SelfPending != "" && g.cur != nil { // `blk.call`: a stored block runs with the caller's self
		g.flow(selfSlot(f.SelfPending), g.self(g.cur))
	}
	if f.Src == "" { // a function type the compiler declared (a discovered ivar, a signature): its result is declared
		if f.Ret == nil || mentionsVar(f.Ret) || holdsVoid(f.Ret) {
			return g.gapOf("a function type with no result"), true
		}
		return f.Ret, true
	}
	if splat { // `f.call(v, *rest)`: any count, and which value lands where is not known (the compiler's variadic block)
		if g.lambdaArgc[f.Src] == nil {
			g.lambdaArgc[f.Src] = map[int]bool{}
		}
		g.lambdaArgc[f.Src][maxStoredBlockArgs+1] = true
		for i := range g.lambdas[f.Src] {
			g.flow(g.lambdaArg(f.Src, i), TAny{})
		}
		t := g.read(g.lambdaRet(f.Src))
		if t == nil {
			return tgUnknown, true
		}
		return t, true
	}
	g.flowLambdaArgs(f, args)
	if g.looseLams[g.lamRoot(f.Src)] { // a proc binds nil to a missing argument
		for i := len(args); i < g.lamSlots[g.lamRoot(f.Src)]; i++ {
			g.flow(g.lambdaArg(f.Src, i), TNil{})
		}
	}
	if f.Src.storedBlock() { // a stored block: as many parameters as its calls pass
		g.lambdas[f.Src] = max(g.lambdas[f.Src], len(args))
	}
	if g.lambdaArgc[f.Src] == nil {
		g.lambdaArgc[f.Src] = map[int]bool{}
	}
	g.lambdaArgc[f.Src][len(args)] = true
	return g.lambdaResult(f)
}

// lambdaResult is what a call of the lambda f names answers.
func (g *typeGraph) lambdaResult(f TFunc) (Type, bool) {
	t := g.read(g.lambdaRet(f.Src))
	if t == nil {
		if g.resolved {
			return g.gapOf("lambda whose body nothing typed"), true
		}
		return tgUnknown, true
	}
	if isAny(t) {
		g.last = "a lambda's untyped result"
	}
	return t, true
}

// holdsFunc reports a type with a lambda part: the graph's lambda types name a source, not a Go signature.
func holdsFunc(t Type) bool {
	return typeHolds(t, inUnions, func(t Type) bool {
		if isStrBuf(t) {
			panic(strBufUnhandled("holdsFunc"))
		}
		_, ok := t.(TFunc)
		return ok
	})
}

// tupleOf is the compiler's rule for a mixed literal (decision 22): two or three elements, not all of one type, none
// nil or untyped, are a tuple.
func tupleOf(n *parser.ArrayNode, ts []Type) (Type, bool) {
	if slices.ContainsFunc(n.Elements, isSplat) || !tupleTypes(ts) {
		return nil, false
	}
	return TTuple{Elems: slices.Clone(ts)}, true
}

// annotated is the type a `#: T` comment on a local's assignment declares, nil when there is none.
func (g *typeGraph) annotated(m *Method, n parser.Node) (t Type) {
	if m.File == nil {
		return nil
	}
	a := strings.TrimSpace(m.File.trailingAnnotation(n))
	if a == "" {
		return nil
	}
	defer func() {
		if recoverGraph(recover()) {
			t = nil
		}
	}()
	rt, err := rbs.ParseType(a)
	if err != nil {
		return nil
	}
	return g.c.resolveType(rt, typeScope{class: m.Owner, lex: m.Scope, methodTPs: m.TypeParams, srcPos: srcPos{m.File, m.File.line(n.GetLocation().StartOffset)}})
}

// tupleJoin joins two values when either is a pair: pairs of one shape element by element, a pair with anything else
// untyped, since a pair is a Go struct no other type's value fits.
func (g *typeGraph) tupleJoin(a, b Type) (Type, bool) {
	_, ta := stripOpt(a).(TTuple)
	_, tb := stripOpt(b).(TTuple)
	if !ta && !tb || typeEq(stripOpt(a), stripOpt(b)) || isNil(a) || isNil(b) || isUnknown(a) || isUnknown(b) {
		return nil, false
	}
	if j, ok := g.joinTuples(stripOpt(a), stripOpt(b)); ok {
		if isOpt(a) || isOpt(b) {
			return optOf(j), true
		}
		return j, true
	}
	g.joinWhy = "a pair joined with another type: " + tgString(a) + " and " + tgString(b)
	return TAny{}, true
}

// tgJoinTuples joins pairs element by element as tgJoin joins containers: [S, Array[String]] and [S, Array[untyped]] are one pair (decision 523).
func (g *typeGraph) joinTuples(a, b Type) (Type, bool) {
	ta, ok1 := a.(TTuple)
	tb, ok2 := b.(TTuple)
	if !ok1 || !ok2 || len(ta.Elems) != len(tb.Elems) {
		return nil, false
	}
	out := make([]Type, len(ta.Elems))
	for i, x := range ta.Elems {
		y := tb.Elems[i]
		j := g.join(x, y)
		if isAny(j) || isUnion(stripOpt(j)) && !isUnion(stripOpt(x)) && !isUnion(stripOpt(y)) {
			return nil, false
		}
		out[i] = j
	}
	return TTuple{Elems: out}, true
}

// fillLambdas gives each lambda literal's parameters the graph's types, under the compiler's own keys.
func (g *typeGraph) fillLambdas(inf *inference) {
	for src, n := range g.lambdas { // a lambda's parameters are typed by its calls, under the compiler's own keys
		for i := range n {
			t := TAny{}
			nd := g.nodes[g.lambdaArg(src, i)]
			if nd == nil || nd.t == nil {
				continue // no call reaches it: the compiler's own warning says so
			}
			at := eraseUnknown(nd.t)
			if !complete(at) || mentionsVar(at) || isNil(at) || holdsVoid(at) || holdsFunc(at) {
				at = t
			}
			inf.Types[src.arg(i)] = at
		}
		for other, ks := range g.lambdaArgc { // a call through any alias counts for each literal
			if g.lamRoot(other) == g.lamRoot(src) {
				for k := range ks {
					inf.Types[src.argc(k)] = TNil{}
				}
			}
		}
	}
}

// fillBlocks gives each method's block parameters what the method yields; the count filled.
func (g *typeGraph) fillBlocks(inf *inference) int {
	seen := map[pendingKey]Type{}
	blocks := 0
	for _, m := range g.methods { // what each method yields types its block's parameters (decision 146's keys)
		if m.Block == nil {
			continue
		}
		for i, k := range m.Block.Pending {
			if k == "" {
				continue
			}
			var t Type = TAny{}
			if n := g.nodes[yieldSlot(m, i)]; n != nil && n.t != nil {
				t = eraseUnknown(n.t)
			}
			if !complete(t) || mentionsVar(t) || isNil(t) || holdsVoid(t) {
				t = TAny{}
			}
			if prev, ok := seen[k]; ok { // overrides share their base's block key: their yields join
				t = g.join(prev, t)
				if !complete(t) || holdsVoid(t) || holdsFunc(t) {
					t = TAny{}
				}
			}
			seen[k] = t
			inf.Types[k] = t
			blocks++
		}
	}
	return blocks
}

// positionalFor is the positional arguments callee receives: a trailing `k: v` hash is one of them when callee takes
// no keywords, as Ruby passes it (`new_block_el(*args)` called with `level: 1`).
func positionalFor(callee *Method, n *parser.CallNode, args []Type) []Type {
	if slices.ContainsFunc(callee.Params, func(p Param) bool { return p.Keyword || p.KwRest }) {
		return positional(n, args)
	}
	return args
}

// bindArgs binds in env the type variables of params to what each known argument at its position holds.
func bindArgs(params []Param, args []Type, env map[string]Type) {
	for i, p := range params {
		if p.Type == nil || p.Keyword || p.KwRest {
			continue
		}
		last := i
		if p.Rest { // `push(*items)`: each remaining argument is one of them
			last = len(args) - 1
		}
		for j := i; j <= last && j < len(args); j++ {
			if args[j] != nil && complete(args[j]) && !holdsUnknown(args[j]) {
				pt := p.Type
				if o, ok := pt.(TOpt); ok && !isOpt(args[j]) && !isNil(args[j]) { // `(?V?)` given a V
					pt = o.Elem
				}
				unify(pt, args[j], env)
			}
		}
	}
}

// containerMutators store into their receiver: what they are given widens what a variable holding it holds.
var containerMutators = map[string]bool{"push": true, "<<": true, "append": true, "unshift": true, "prepend": true,
	"insert": true, "[]=": true, "store": true, "add": true, "concat": true, "merge!": true, "update": true}

// widen is a store into a typed container a local or ivar holds: the arguments' own binding of the container's type
// variables flows into the variable, so a second push of another type widens it as the compiler's open containers do.
func (g *typeGraph) widen(m *Method, n *parser.CallNode, rc TClass, callee *Method, args []Type) {
	env := map[string]Type{}
	bindArgs(callee.Params, args, env)
	if strings.HasPrefix(callee.Name, "__idxset") && rc.C.RubyName == "Array" && len(args) > 0 { // `a[1..2] = v` splices v
		for _, t := range spliced(args[len(args)-1]) {
			if len(rc.C.TypeParams) == 1 && t != nil && !isUnknown(t) {
				g.fill(m, n, TClass{C: rc.C, Args: []Type{tgUnknown}}, envOf(rc.C, []Type{t}))
			}
		}
		return
	}
	targs := make([]Type, len(rc.C.TypeParams))
	bound := false
	for i, tp := range rc.C.TypeParams {
		if t, ok := env[tp]; ok && t != nil && !mentionsVar(t) {
			targs[i], bound = t, true
			continue
		}
		targs[i] = tgUnknown
	}
	if bound {
		g.fill(m, n, TClass{C: rc.C, Args: slices.Repeat([]Type{tgUnknown}, len(targs))}, envOf(rc.C, targs))
	}
}

// spliced is what an Array assignment to a range puts in: an Array's elements, else the value.
func spliced(v Type) []Type {
	if t, ok := v.(TTuple); ok {
		return t.Elems
	}
	if t, ok := v.(TClass); ok && t.C.RubyName == "Array" && len(t.Args) == 1 {
		return t.Args
	}
	return []Type{v}
}

func envOf(cls *Class, args []Type) map[string]Type {
	env := map[string]Type{}
	for i, tp := range cls.TypeParams {
		if i < len(args) && !isUnknown(args[i]) {
			env[tp] = args[i]
		}
	}
	return env
}

var selfEvals = map[string]bool{"instance_eval": true, "instance_exec": true, "class_eval": true, "module_eval": true,
	"class_exec": true, "module_exec": true}

func selfSlot(k pendingKey) string { return "s:" + string(k) }

// noOptStore reports a parameter slot whose container's elements are narrowed to what its callers pass (decision 537).
func (g *typeGraph) noOptStore(k string) bool {
	key, ok := strings.CutPrefix(k, "p:")
	return ok && g.c.infer != nil && g.c.infer.NoOptStore[pendingKey(key)]
}

// noUnion reports a parameter slot whose union broke its method's body (decision 150).
func (g *typeGraph) noUnion(k string) bool {
	key, ok := strings.CutPrefix(k, "p:")
	return ok && g.c.infer != nil && g.c.infer.NoUnion[pendingKey(key)]
}

// checkUnionBodies tries the body of each user method with a union-typed parameter under the graph's types, and
// demotes the unions of one that does not compile, as a round's collectUses does.
func (c *Compiler) checkUnionBodies() {
	for _, m := range c.userMethods() {
		if c.gemFile(m.File) || !slices.ContainsFunc(m.Params, func(p Param) bool { return p.Pending != "" && holdsUnion(p.Type) }) {
			continue
		}
		err := catchCompileError(func() {
			c.inferRet(m)
			if m.Owner == nil {
				c.emitTopDef(m)
			} else {
				c.emitMethod(m)
			}
		})
		c.out.Reset()
		if err != nil {
			c.demoteUnions(m)
		}
	}
}

// show is RUGAROO_TYPEGRAPH_SHOW: each type flowing into a slot whose key holds the text (or one of `|`-separated texts), with where and why.
func (g *typeGraph) show(k string, t Type) {
	show := os.Getenv("RUGAROO_TYPEGRAPH_SHOW")
	if show == "" || g.cur == nil || !slices.ContainsFunc(strings.Split(show, "|"), func(s string) bool { return strings.Contains(k, s) }) {
		return
	}
	fmt.Fprintf(os.Stderr, "rugaroo: typegraph flow %s <- %s in %s @%s [%s]\n", k, tgString(t), walkKey(g.cur), g.at, g.last)
}

// noteWhy gives RUGAROO_UNTYPED_REPORT the graph's reason for an untyped parameter.
func (g *typeGraph) noteWhy(inf *inference, k pendingKey) {
	if inf.why == nil {
		inf.why = map[pendingKey]string{}
	}
	r, _, _ := strings.Cut(g.whyAny[paramSlot(k)], " @")
	if r == "" {
		r = "no typed use reached it"
	}
	inf.why[k] = "the type graph left it untyped: " + r
}

var mixedArith = map[string]bool{"+": true, "-": true, "*": true, "/": true, "%": true, "**": true, "modulo": true, "fdiv": true, "div": true}

// userCoerce is the compiler's userCoerce (decision 545): a number's operator given an object whose user class defines
// coerce calls it with the number, so its parameter is typed from this call, and the operator runs on the pair.
func (g *typeGraph) userCoerce(m *Method, n *parser.CallNode, rc TClass, args []Type) (Type, bool) {
	if numLevel(rc.C) < 0 || len(args) != 1 || args[0] == nil || n.Block != nil || !coerceOp(n.Name, true) {
		return nil, false
	}
	ac, ok := stripOpt(args[0]).(TClass)
	if !ok || ac.C.IsModule || numLevel(ac.C) >= 0 {
		return nil, false
	}
	ce := ac.C.lookup("coerce")
	if ce == nil || ce.M.File == nil || ce.M.File.isPrelude() || ce.M.Kind != kindDef || ce.M.Node == nil {
		return nil, false
	}
	g.flowArgs(ce.M, []Type{rc}, false)
	var pt Type
	if r, ok := sigRet(ce.M); ok {
		pt = r
	} else {
		pt = g.read(retSlot(ce.M))
	}
	if tt, ok := pt.(TTuple); ok && len(tt.Elems) == 2 {
		return g.callOn0(m, n, tt.Elems[0], []Type{tt.Elems[1]}), true
	}
	if at, ok := pt.(TClass); ok && at.C.RubyName == "Array" && len(at.Args) == 1 && numLevel(classOf(at.Args[0])) >= 0 {
		return g.callOn0(m, n, at.Args[0], []Type{at.Args[0]}), true
	}
	return TAny{}, true
}

// numericMix is the compiler's numericMix: Integer and Float operands give a Float (div an Integer), an Integer or Float
// with a union of them gives that union.
func (g *typeGraph) numericMix(rc TClass, name string, args []Type) (Type, bool) {
	if name == "clamp" && len(args) == 1 && args[0] != nil && isNumeric(rc) && clampMixes(args[0], rc) {
		return TAny{}, true
	}
	if !mixedArith[name] || len(args) != 1 || args[0] == nil || !isNumeric(rc) {
		return nil, false
	}
	a := stripOpt(args[0])
	if !isNumeric(a) || typeEq(a, rc) {
		return nil, false
	}
	if name == "div" {
		return g.cls("Integer"), true
	}
	if isClass(a, "Float") || isClass(rc, "Float") {
		if isUnion(a) {
			return a, true
		}
		return g.cls("Float"), true
	}
	if isUnion(a) {
		return a, true
	}
	return nil, false
}

// instanceFor is the instance of template tmpl a `tmpl.new(args)` in m builds, when the compiler made one: a helper's is
// its outer instance's arguments (decision 311), else what initialize's parameters bind from the arguments.
func (g *typeGraph) instanceFor(m *Method, tmpl *Class, args []Type, n *parser.CallNode) *Class {
	if tmpl.helperOf != nil && m.Owner != nil {
		if targs := helperArgs(tmpl, m.Owner); targs != nil {
			return g.inst(tmpl, targs, m)
		}
	}
	e := tmpl.lookup("initialize")
	if e == nil {
		return nil
	}
	env := map[string]Type{}
	pos := positionalFor(e.M, n, args)
	for i, p := range e.M.Params {
		if i < len(pos) && p.Type != nil && pos[i] != nil && complete(pos[i]) && !holdsUnknown(pos[i]) {
			unify(p.Type, pos[i], env)
		}
	}
	targs := make([]Type, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		t, ok := env[tp]
		if !ok || mentionsVar(t) {
			return nil
		}
		targs[i] = t
	}
	return g.inst(tmpl, targs, m)
}

// inst is tmpl's instance at args; one the compile has not made is requested, and the graph's pass runs again with it
// (decision 308's restart).
func (g *typeGraph) inst(tmpl *Class, args []Type, m *Method) (ic *Class) {
	if ic = g.c.insts[instKey(tmpl, args)]; ic != nil {
		return ic
	}
	defer func() {
		if recoverGraph(recover()) { // instOf reports polymorphic recursion as a compile error: the graph only skips it
			ic = nil
		}
	}()
	var at srcPos
	if m.File != nil && m.Node != nil {
		at = srcPos{m.File, m.File.line(m.Node.Location.StartOffset)}
	}
	return g.c.instOf(tmpl, args, at)
}

// templateCall is a call on a value typed as a template: its instance's method once the arguments are closed; on an
// open one, the call's arguments bind the template's parameters into the variable that holds it (decision 310).
func (g *typeGraph) templateCall(m *Method, n *parser.CallNode, rc TClass, args []Type) Type {
	if len(rc.Args) == len(rc.C.TypeParams) && !slices.ContainsFunc(rc.Args, func(a Type) bool { return a == nil || holdsUnknown(a) || !complete(a) }) {
		if ic := g.inst(rc.C, rc.Args, m); ic != nil {
			return g.callOn(m, n, TClass{C: ic}, args)
		}
		return g.gapOf("no instance yet " + instKey(rc.C, rc.Args))
	}
	e := rc.C.lookup(n.Name)
	if e == nil {
		return g.gapOf("no method " + rc.C.RubyName + "#" + n.Name)
	}
	env := map[string]Type{}
	pos := positionalFor(e.M, n, args)
	for i, p := range e.M.Params {
		if i < len(pos) && p.Type != nil && pos[i] != nil && complete(pos[i]) && !holdsUnknown(pos[i]) {
			unify(p.Type, pos[i], env)
		}
	}
	if len(rc.Args) != len(rc.C.TypeParams) {
		rc.Args = slices.Repeat([]Type{tgUnknown}, len(rc.C.TypeParams))
	}
	g.fill(m, n, rc, env)
	return tgUnknown
}

// construct passes `inst.new(args)`'s arguments to initialize when its parameters are the graph's to type.
func (g *typeGraph) construct(m *Method, inst *Class, n *parser.CallNode, args []Type) {
	e := inst.lookup("initialize")
	if e == nil || e.M.File == nil || e.M.File.isPrelude() && !slices.ContainsFunc(e.M.Params, func(p Param) bool { return p.Pending != "" }) {
		return
	}
	if e.M.File.isPrelude() {
		g.preludePending[e.M] = true
	}
	if kw, _, ok := dataKeywords(inst, callArgs(n)); ok && kw != nil {
		call := *n
		call.Arguments = &parser.ArgumentsNode{Location: n.Location, Arguments: kw}
		n, args = &call, []Type{nil}
	}
	if fwd, ok := g.forwardedArgs(m, e.M, n, args); ok {
		g.flowArgs(e.M, fwd, false)
	} else if slices.ContainsFunc(callArgs(n), isSplat) {
		g.untypeParams(e.M)
	} else {
		g.lits, g.idle = g.literalArgs(m, e.M, n, args), g.idleArgs(m, e.M, n, args)
		g.flowArgs(e.M, positionalFor(e.M, n, args), false)
		g.lits, g.idle = nil, nil
		g.noteShapes(m, e.M, n)
	}
	g.flowKeywords(m, e.M, callArgs(n), false)
}

// recAcc is what the calls of one parameter pass as an options Hash (infer_record.go's record shapes): how many
// calls, whether one passed no literal shape, and how many calls had each field (its type is in shapeSlot).
type recAcc struct {
	calls int
	bad   bool
	seen  map[string]int
	done  map[parser.Node]bool // values counted: a method evaluated again must not count them again
}

func (g *typeGraph) shapeAcc(k pendingKey) *recAcc {
	a := g.recs[k]
	if a == nil {
		a = &recAcc{seen: map[string]int{}, done: map[parser.Node]bool{}}
		g.recs[k] = a
	}
	return a
}

// noteShapes records the shape of each positional argument of n for callee's parameters.
func (g *typeGraph) noteShapes(m, callee *Method, n *parser.CallNode) {
	var pos []Param
	for _, p := range callee.Params {
		if !p.Keyword && !p.KwRest && !strings.HasPrefix(p.Name, "&") {
			pos = append(pos, p)
		}
	}
	ca := callArgs(n)
	if len(ca) > 0 && slices.ContainsFunc(callee.Params, func(p Param) bool { return p.Keyword || p.KwRest }) {
		if _, kw := ca[len(ca)-1].(*parser.KeywordHashNode); kw { // keywords, not a positional Hash
			ca = ca[:len(ca)-1]
		}
	}
	for i, an := range ca {
		if i >= len(pos) || pos[i].Rest {
			break
		}
		if p := pos[i]; p.Pending != "" {
			g.addShape(m, p.Pending, an)
		}
	}
}

// noteShape records a parameter's default as one use of its shape.
func (g *typeGraph) noteShape(m *Method, k pendingKey, def parser.Node) {
	g.addShape(m, k, def)
}

// addShape counts one value passed to a parameter: a Hash literal with Symbol-literal keys gives its fields; anything
// else means the shape is not to be trusted.
func (g *typeGraph) addShape(m *Method, k pendingKey, an parser.Node) {
	a := g.shapeAcc(k)
	first := !a.done[an]
	if first {
		a.done[an] = true
		a.calls++
		defer g.shapeChanged(k, a)
	}
	var elems []parser.Node
	switch h := an.(type) {
	case *parser.HashNode:
		elems = h.Elements
	case *parser.KeywordHashNode:
		elems = h.Elements
	default:
		a.bad = true
		return
	}
	for _, e := range elems {
		as, ok := e.(*parser.AssocNode)
		if !ok {
			a.bad = true
			return
		}
		sym, ok := as.Key.(*parser.SymbolNode)
		if !ok {
			a.bad = true
			return
		}
		name := sym.Unescaped.Value
		g.flow(shapeSlot(k, name), g.eval(m, as.Value))
		if first {
			a.seen[name]++
		}
	}
}

// fillShapes writes the record keys code generation reads (paramShape): the mark, each field's type, optional fields.
func (g *typeGraph) fillShapes(inf *inference) {
	for _, m := range g.pendingMethods() {
		for _, p := range m.Params {
			a := g.recs[p.Pending]
			if p.Pending == "" || a == nil || a.calls == 0 {
				continue
			}
			if a.bad || g.c.strGem[p.Pending] { // or a key's value is a mutable String, held untyped (decision 618)
				inf.Types[recBadKey(p.Pending)] = g.cls("Boolean")
				continue
			}
			inf.Types[recMarkKey(p.Pending)] = g.cls("Boolean")
			inf.graphShapes = true
			for name := range a.seen {
				t := eraseUnknown(g.node(shapeSlot(p.Pending, name)).t)
				if t == nil || !complete(t) || mentionsVar(t) || holdsVoid(t) || holdsFunc(t) {
					t = TAny{}
				}
				inf.Types[recKey(p.Pending, name)] = t
				if a.seen[name] < a.calls {
					inf.Types[recOptKey(p.Pending, name)] = g.cls("Boolean")
				}
			}
		}
	}
}

// splitNil is the rest of a nilable type or a union holding nil; nil for any other type.
func splitNil(t Type) Type {
	switch t := t.(type) {
	case TOpt:
		return t.Elem
	case TUnion:
		if slices.ContainsFunc(t.Members, isNil) {
			return unionOf(slices.DeleteFunc(slices.Clone(t.Members), isNil)...)
		}
	case TAny, TClass, TFunc, TNil, TStrBuf, TTuple, TVar, TVoid: // no part that is nil
	}
	return nil
}

// safeNav is `x&.y` as genSafeNav types it: on a nilable receiver (or a union holding nil) the call on the rest, made
// nilable (nil when that call gives nothing); on any other receiver a plain call.
func (g *typeGraph) safeNav(m *Method, n *parser.CallNode, recv Type, args []Type) (Type, bool) {
	if n.Receiver == nil || !n.IsSAFE_NAVIGATION() {
		return nil, false
	}
	if _, sym := n.Block.(*parser.BlockArgumentNode); sym || n.Name == "freeze" || n.Name == "clone" {
		g.noteRecv(m, n, recv) // markFreezers asks
	}
	if isNil(recv) {
		return TNil{}, true
	}
	inner := splitNil(recv)
	if inner == nil {
		return nil, false
	}
	t := g.send(m, n, inner, args)
	switch {
	case t == nil || isAny(t):
		return t, true
	case isVoid(stripOpt(t)) || isNil(stripOpt(t)):
		return TNil{}, true
	}
	return optOf(t), true
}

// sendReaches passes a send's arguments to cm, one of the methods its name may be: all of them for a pattern name, for
// a wholly computed one only the defaulted parameters (decision 423), and an attr writer's ivar untyped.
func (g *typeGraph) sendReaches(k *Class, cm *Method, args []Type, optionalOnly bool) {
	if len(args) > len(cm.Params) || slices.ContainsFunc(cm.Params[:len(args)], func(p Param) bool { return p.Rest || p.Keyword || p.KwRest }) {
		return
	}
	switch {
	case optionalOnly && (cm.Kind == kindAttrWriter || cm.attrWriter) && len(args) == 1: // it may be `value=`: what it writes is unknown
		g.flow("sw:"+ivarSlot(k, attrIvar(cm.Name)), TAny{})
		g.flow(ivarSlot(k, attrIvar(cm.Name)), TAny{})
		if len(cm.Params) == 1 && cm.Params[0].Pending != "" {
			g.flow(paramSlot(cm.Params[0].Pending), TAny{})
		}
	case optionalOnly:
		for i, a := range args {
			if p := cm.Params[i]; p.Pending != "" && p.Default != nil && a != nil {
				g.flow(paramSlot(p.Pending), a)
			}
		}
	default:
		g.flowArgs(cm, args, false)
	}
}

// paramResult is the type a parameter's graph type pt becomes for code generation: untyped where Go has no type for
// it, a gem's container of untyped values untyped as the rounds left it (decisions 361, 447), a final pass's widening
// kept.
func (c *Compiler) paramResult(inf *inference, m *Method, k pendingKey, pt Type) Type {
	if m.attrWriter && isNil(pt) && c.userFile(m.File) { // `pt.x = nil` is its only call: resolvePending waits for the ivar's type (decision 358)
		return pt
	}
	t := eraseUnknown(pt)
	if !complete(t) || mentionsVar(t) || isNil(t) || holdsVoid(t) || holdsFunc(t) {
		t = TAny{}
	}
	if w, ok := inf.GraphKeep[k]; ok {
		t = w
	}
	return t
}

// closeTemplate is t with a template at closed arguments as its instance (decision 308), and one at arguments not
// known yet as not known: what code generation names is the instance.
func (g *typeGraph) closeTemplate(t Type) Type {
	switch x := t.(type) {
	case TStrBuf:
		panic(strBufUnhandled("closeTemplate"))
	case TOpt:
		e := g.closeTemplate(x.Elem)
		if isUnknown(e) {
			return e
		}
		return optOf(e)
	case TClass:
		if x.C.isTemplate() && len(x.Args) == len(x.C.TypeParams) {
			if slices.ContainsFunc(x.Args, holdsUnknown) {
				return tgUnknown
			}
			if !slices.ContainsFunc(x.Args, func(a Type) bool { return holdsAny(a) || !complete(a) }) {
				if ic := g.c.insts[instKey(x.C, x.Args)]; ic != nil {
					return TClass{C: ic}
				}
			}
		}
	case TAny, TFunc, TNil, TTuple, TUnion, TVar, TVoid:
	}
	return t
}

// callOwnBlock is `block.call(args)` on m's own &block: a yield of args, and a call of the stored block whose keys
// type the block a caller gives (expr_blockfwd).
func (g *typeGraph) callOwnBlock(m *Method, ca []parser.Node) {
	var src lambdaSrc
	if m.Block != nil && m.Block.Src.storedBlock() {
		src = m.Block.Src
	}
	splat := slices.ContainsFunc(ca, isSplat)
	for i, a := range ca {
		t := g.eval(m, a)
		g.flow(yieldSlot(m, i), t)
		if src != "" && t != nil && !splat {
			g.flow(g.lambdaArg(src, i), t)
		}
	}
	if src == "" {
		return
	}
	if g.lambdaArgc[src] == nil {
		g.lambdaArgc[src] = map[int]bool{}
	}
	if slices.ContainsFunc(ca, isSplat) { // `task.call(*args)`: any count (the compiler's variadic block)
		g.lambdaArgc[src][maxStoredBlockArgs+1] = true
		return
	}
	g.lambdas[src] = max(g.lambdas[src], len(ca))
	g.lambdaArgc[src][len(ca)] = true
}

// peek is a slot's type, registering the method being evaluated as a reader when read is set.
func (g *typeGraph) peek(k string, read bool) Type {
	if read {
		return g.read(k)
	}
	if n := g.nodes[k]; n != nil {
		return n.t
	}
	return nil
}

// widenedByUses is a parameter's typed-use join s against its uses holding untyped: for a gem parameter the program's
// own call passes a container of untyped values, that container (as the final pass widens one for a gem's call); and
// untyped where such a use is of another class, which no conversion fits.
func (g *typeGraph) widenedByUses(k pendingKey, s Type, read bool) Type {
	sc, typed := stripOpt(s).(TClass)
	if w := g.peek(weakSlot(k), read); w != nil && !isNil(s) && holdsFunc(w) && !holdsFunc(s) && !holdsAny(s) {
		g.whyAny[paramSlot(k)] = "a call passes a Proc, another a " + tgString(s)
		return TAny{}
	}
	// A gem's own call counts as the program's does: the slot keeps a type the call passed before its parts were
	// known to be untyped, so the typed join alone would be narrower than what that call passes now.
	for _, slot := range []string{"u:" + string(k), weakSlot(k)} {
		w := g.peek(slot, read)
		if w == nil || slot == weakSlot(k) && !g.gemKey[k] {
			continue
		}
		if wc, ok := stripOpt(w).(TClass); !typed || !ok || sc.C != wc.C {
			return TAny{}
		}
		opt := isOpt(s) || isOpt(w)
		s = eraseUnknown(stripOpt(w))
		if opt {
			s = optOf(s)
		}
	}
	return s
}

// widenedByMixed is s, the type of a program parameter a final pass found too narrow (mixedRepair), with the containers its calls
// pass that hold untyped (mixedSlot): `f({ a: "x" })` and `f({ a: "x", b: 1 })` make it Hash[Symbol, untyped], alone or as a
// member of a union. Only a parameter the final pass asks for: the graph has untyped parts where code generation knows better.
func (g *typeGraph) widenedByMixed(k pendingKey, s Type, read bool) Type {
	w := g.peek(mixedSlot(k), read)
	if w == nil {
		return s
	}
	var mixed []Type
	switch t := stripOpt(w).(type) {
	case TUnion:
		mixed = t.Members
	default:
		mixed = []Type{t}
	}
	for _, t := range mixed {
		if tc, ok := t.(TClass); ok {
			s = g.widenContainer(s, tc)
		}
	}
	return s
}

// noteMixable notes a parameter of type t that widenedByMixed would widen.
func (g *typeGraph) noteMixable(inf *inference, k pendingKey, t Type) {
	if !isAny(t) && !typeEq(g.widenedByMixed(k, t, false), t) {
		inf.mixable = append(inf.mixable, k)
	}
}

// widenContainer is s with its container of w's class joined with w part by part.
func (g *typeGraph) widenContainer(s Type, w TClass) Type {
	return widenArgs(s, w, func(own, a Type) Type { return eraseUnknown(g.partJoin(own, a)) })
}

// flowParam is one argument a for parameter p of callee: a static call's into the parameter's join (or beside it when
// it holds untyped), a dynamic call's into the uses that only widen.
func (g *typeGraph) flowParam(callee *Method, p Param, a Type, dyn bool) {
	lit := g.litArg
	g.litArg = false
	if a == nil && dyn {
		return // a dynamic call's argument the graph has nothing for: no use
	}
	if a == nil && g.resolved { // a value nothing typed, passed all the same: the parameter cannot be narrower than it
		a = g.gapOf("argument nothing typed")
	}
	if o, ok := a.(TOpt); ok && isAny(o.Elem) { // a nilable untyped value is an untyped value
		a = o.Elem
	}
	if holdsUnknown(a) { // an empty literal nothing filled: not a use yet, and untyped once everything settled
		if !g.resolved {
			return
		}
		a = eraseUnknown(a)
	}
	g.noteUse(p, a, dyn)
	switch {
	case p.Pending == "":
	case !dyn && a != nil && holdsAny(a) && !g.c.strLooseOn && (!isAny(a) || callee.File != nil && !g.c.gemFile(callee.File)):
		g.flow(weakSlot(p.Pending), a) // a use holding untyped is left out of the join (joinUses); a gem's wholly untyped one untypes
		g.flowMixed(callee, p, a)
		if g.gemKey[p.Pending] && g.cur != nil && (g.cur.File == nil || !g.c.gemFile(g.cur.File)) {
			g.flow("u:"+string(p.Pending), a) // from the program's own code, where the final pass widens nothing (noteWidenPending)
		}
	case !dyn:
		if isAny(a) && !isUnknown(a) && g.cur != nil { // the report's root: which caller passed it untyped, and why that was
			g.last = "untyped argument (" + g.last + ")"
		}
		g.flowStatic(p.Pending, a, lit)
	case a != nil && (g.resolved || !isAny(a)): // an untyped value counts once everything settled
		g.flow(dynSlot(p.Pending), a)
	}
}

// flowMixed keeps a container holding untyped, left out of program parameter p's join, for widenedByMixed.
func (g *typeGraph) flowMixed(callee *Method, p Param, a Type) {
	if !g.userCode(callee) || isAny(a) {
		return
	}
	if tt, ok := stripOpt(a).(TTuple); ok { // two pairs of unlike shapes would join as untyped
		a = TClass{C: g.c.classes["Array"], Args: []Type{tgKnown(g.partJoinAll(tt.Elems))}}
	}
	g.flow(mixedSlot(p.Pending), a)
}

// flowStatic is a static call's argument into p:, and into f: too when it is an Array literal (decision 538).
func (g *typeGraph) flowStatic(k pendingKey, a Type, lit bool) {
	g.lit = lit
	g.flow(paramSlot(k), a)
	g.lit = false
	if lit {
		g.flow(litSlot(k), a)
	}
}

// nilsOnly keeps of a call's arguments only that one may be nil.
func nilsOnly(args []Type) []Type {
	out := make([]Type, len(args))
	for i, t := range args {
		if t != nil && (isNil(t) || isOpt(t)) {
			out[i] = TNil{}
		}
	}
	return out
}

// checkUses is the record RUGAROO_TYPEGRAPH_CHECK fills, nil without it.
func checkUses() map[string]Type {
	if os.Getenv("RUGAROO_TYPEGRAPH_CHECK") == "" {
		return nil
	}
	return map[string]Type{}
}

// noteUse records, for the check, the settled type a gem's static call passes: the last evaluation's.
func (g *typeGraph) noteUse(p Param, a Type, dyn bool) {
	if !dyn && g.resolved && g.uses != nil && p.Pending != "" && a != nil && g.gemKey[p.Pending] {
		g.uses[g.at+"\t"+string(p.Pending)] = a
	}
}

// watch stops a solve that does not settle, naming where: a rule under which a slot never stops changing.
func (g *typeGraph) watch(steps int) {
	if steps > tgMaxSteps*(len(g.methods)+200) {
		panic(g.runaway(steps))
	}
}

// runaway reports a solve that does not settle: the methods evaluated most, where a slot keeps changing.
func (g *typeGraph) runaway(steps int) string {
	ms := slices.Clone(g.methods)
	slices.SortStableFunc(ms, func(a, b *Method) int { return g.evals[b] - g.evals[a] })
	var b strings.Builder
	fmt.Fprintf(&b, "rugaroo: the type graph did not settle in %d evaluations of %d methods; evaluated most:", steps, len(ms))
	for _, m := range ms[:min(len(ms), 10)] {
		fmt.Fprintf(&b, "\n  %d %s#%s", g.evals[m], m.Owner.RubyName, m.Name)
	}
	return b.String()
}

// dump is RUGAROO_TYPEGRAPH_DUMP=path: every slot's type and each parameter's final type (P:), sorted, so two
// compilers' solves of a program diff as text. RUGAROO_TYPEGRAPH_STOP=1 exits after the first solve, before any code
// is generated: seconds on a program whose compile takes minutes (the flow trace too).
func (g *typeGraph) dump(inf *inference) {
	if path := os.Getenv("RUGAROO_TYPEGRAPH_DUMP"); path != "" {
		lines := make([]string, 0, len(g.nodes)+len(inf.Types))
		for k, n := range g.nodes {
			if n.t != nil {
				lines = append(lines, k+"\t"+tgString(n.t))
			}
		}
		for k, t := range inf.Types {
			lines = append(lines, "P:"+string(k)+"\t"+tgString(t))
		}
		slices.Sort(lines)
		err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600) //nolint:gosec // the developer's own path
		if err != nil {
			fmt.Fprintln(os.Stderr, "rugaroo: "+err.Error())
		}
	}
	g.check(inf)
	if os.Getenv("RUGAROO_TYPEGRAPH_STOP") != "" {
		if g.c.env.PruneDebug {
			g.c.dumpSendNames()
		}
		os.Exit(0)
	}
}

// check is RUGAROO_TYPEGRAPH_CHECK=1: each gem call whose settled argument is wider than the parameter it reaches, so
// the call converts at run time and raises on a value that does not fit. A slot only grows, so a rule that sets a use
// aside can leave the parameter narrower than a call: this finds it in the solve, not in the built program.
func (g *typeGraph) check(inf *inference) {
	var bad []string
	for site, a := range g.uses {
		at, k, _ := strings.Cut(site, "\t")
		if pt := inf.Types[pendingKey(k)]; pt != nil && narrowerThan(pt, a) {
			bad = append(bad, fmt.Sprintf("rugaroo: typegraph check: %s passes %s to %s typed %s", at, tgString(a), k, tgString(pt)))
		}
	}
	slices.Sort(bad)
	for _, l := range bad {
		fmt.Fprintln(os.Stderr, l)
	}
	if g.uses != nil {
		fmt.Fprintf(os.Stderr, "rugaroo: typegraph check: %d of %d gem call arguments are wider than their parameter\n", len(bad), len(g.uses))
	}
}

// narrowerThan is whether parameter type p is typed where argument a is untyped: a itself, or a part of the same
// container class.
func narrowerThan(p, a Type) bool {
	p, a = stripOpt(p), stripOpt(a)
	if isAny(p) || isNil(a) {
		return false
	}
	if isAny(a) {
		return true
	}
	pc, ok1 := p.(TClass)
	ac, ok2 := a.(TClass)
	if !ok1 || !ok2 || pc.C != ac.C || len(pc.Args) != len(ac.Args) {
		return false
	}
	for i := range pc.Args {
		if narrowerThan(pc.Args[i], ac.Args[i]) {
			return true
		}
	}
	return false
}

// isProcMaker is a receiverless or `Kernel.` `proc`, or `Proc.new` (codegen's genKernelCall and genSpecialClassCall).
func (g *typeGraph) isProcMaker(n *parser.CallNode) bool {
	if n.Receiver == nil || isTopConst(n.Receiver, "Kernel") {
		return n.Name == "proc"
	}
	return isTopConst(n.Receiver, "Proc") && n.Name == "new"
}

// procOfBlockArg is `proc(&p)` / `Proc.new(&p)` of a Proc: p's own type (decision 47).
func (g *typeGraph) procOfBlockArg(m *Method, n *parser.CallNode) (Type, bool) {
	ba, ok := n.Block.(*parser.BlockArgumentNode)
	if !ok || ba.Expression == nil || len(callArgs(n)) != 0 || !g.isProcMaker(n) {
		return nil, false
	}
	ft, ok := stripOpt(g.eval(m, ba.Expression)).(TFunc)
	return ft, ok && ft.Proc
}
