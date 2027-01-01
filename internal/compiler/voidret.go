package compiler

import (
	"maps"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// A method annotated `-> void` or `-> nil` that some definition answers a value from, and whose result the program reads
// (decision 630), returns what its bodies return, as one with no annotation does: Ruby does, and a nil in its place would
// say nothing. One whose result nothing reads keeps its annotation and its Go.

// opensVoid reports a def of the program's whose void or nil return is typed from its bodies instead.
func (c *Compiler) opensVoid(m *Method) bool {
	if !declaresVoid(m) {
		return false
	}
	if m.Kind != kindDef || m.Node == nil || m.noReturn || m.Name == "initialize" || m.File.synth || m.File.isPrelude() {
		return false
	}
	var defs []*Method
	if m.Owner != nil {
		defs = c.slotDefs(m)[1:]
	}
	_, void := m.Ret.(TVoid) // Go's func has no result at all, so one that is read answers nil
	if !void && answersNil(m.Node.Body) && !slices.ContainsFunc(defs, func(d *Method) bool { return d.Kind != kindDef || d.Node == nil || !answersNil(d.Node.Body) }) {
		return false
	}
	name := defName(m)
	if m.Iterator { // a call without a block reads no value of it: an Enumerator
		name = withBlock + name
	}
	if !c.nameRead(name) {
		return false
	}
	return c.voidRead(m)
}

// declaresVoid reports a signature, m's own or the one it inherits, that says void or nil; a type parameter bound to nil does not.
func declaresVoid(m *Method) bool {
	if m.Ret == nil || !isVoid(m.Ret) {
		return false
	}
	for ; m != nil; m = m.inherited {
		if m.sig != nil {
			_, void := m.sig.Return.(rbs.Void)
			_, null := m.sig.Return.(rbs.Nil)
			return void || null
		}
	}
	return false
}

// voidRead reports that a call that may run m has its value read, as the type graph's receivers say. The first pass has
// none: it asks for the graph's.
func (c *Compiler) voidRead(m *Method) bool {
	key := voidKey(m)
	if c.infer != nil {
		if open, ok := c.infer.VoidOpen[key]; ok && (open || !c.round) {
			return open
		}
	}
	switch {
	case c.round:
		if c.voidMaybe == nil {
			c.voidMaybe = map[pendingKey][]*Method{}
		}
		c.voidMaybe[key] = append(c.voidMaybe[key], m) // each instance of a generic class has its copy
	case !c.inferDone:
		panic(needInfer{})
	}
	return false
}

func voidKey(m *Method) pendingKey {
	owner := ""
	if m.Owner != nil {
		owner = m.Owner.RubyName
	}
	return pendingKey(m.File.posKey(m.Node.Location.StartOffset) + owner + "#" + m.Name)
}

// decideVoids opens the methods of c.voidMaybe whose value the solved graph's calls read, and reports whether that
// opened any: their own bodies' types then need another solve.
func (c *Compiler) decideVoids(inf *inference) bool {
	if len(c.voidMaybe) == 0 {
		return false
	}
	if inf.VoidOpen == nil {
		inf.VoidOpen = map[pendingKey]bool{}
	}
	w := c.newReadWalk(true)
	w.run()
	read := w.readMethods()
	opened := false
	for k, ms := range c.voidMaybe {
		inf.VoidOpen[k] = slices.ContainsFunc(ms, func(m *Method) bool {
			return read[m]
		})
		opened = opened || inf.VoidOpen[k]
	}
	return opened
}

// openVoid leaves m's return to its bodies, and to the block's value where a body may end in it.
func (c *Compiler) openVoid(m *Method) {
	m.voidRet, m.Ret, m.inferRet, m.Iterator = m.Ret, nil, true, false
	if m.Block != nil && isVoid(m.Block.Ret) && !storesBlock(m) && (m.Name != "each" || forwardsBlock(m) || yieldValueUsed(m.Node.Body, true, c.ampBlockDefs(), c.blockAnswerers())) {
		b := *m.Block // a core method's may be shared
		b.Ret = TAny{}
		b.Optional = b.Optional || forwardsBlock(m) || asksForBlock(m) // whatever the signature says, the body takes a call without one
		m.Block = &b
	}
}

// forwardsBlock reports a def that hands its &block on, to a method that may use its value (prime's `generator.each(&block)`).
func forwardsBlock(m *Method) bool {
	name := blockName(m)
	return name != "" && anyNode(m.Node.Body, func(n parser.Node) bool {
		ba, ok := n.(*parser.BlockArgumentNode)
		if !ok {
			return false
		}
		lr, ok := ba.Expression.(*parser.LocalVariableReadNode)
		return ok && lr.Name == name
	})
}

// storesBlock reports a def that keeps its &block in an instance variable, whose type is the block's as the signature says it.
func storesBlock(m *Method) bool {
	name := blockName(m)
	return name != "" && anyNode(m.Node.Body, func(n parser.Node) bool {
		var v parser.Node
		switch n := n.(type) {
		case *parser.InstanceVariableWriteNode:
			v = n.Value
		case *parser.InstanceVariableOrWriteNode:
			v = n.Value
		default:
			return false
		}
		return anyNode(v, func(x parser.Node) bool {
			lr, ok := x.(*parser.LocalVariableReadNode)
			return ok && lr.Name == name
		})
	})
}

// asksForBlock reports a def that asks `block_given?`.
func asksForBlock(m *Method) bool {
	return anyNode(m.Node.Body, func(n parser.Node) bool {
		cn, ok := n.(*parser.CallNode)
		return ok && cn.Receiver == nil && cn.Name == "block_given?"
	})
}

// answersNil is a body with nothing to answer: empty, or ending in nil.
func answersNil(body parser.Node) bool {
	st, ok := body.(*parser.StatementsNode)
	if body == nil || ok && (st == nil || len(st.Body) == 0) {
		return true
	}
	if !ok {
		return false
	}
	_, isNil := st.Body[len(st.Body)-1].(*parser.NilNode)
	return isNil && !anyNode(body, func(n parser.Node) bool {
		r, ok := n.(*parser.ReturnNode)
		return ok && r.Arguments != nil
	})
}

// defName is the name m is called by.
func defName(m *Method) string {
	if m.Owner == nil {
		return m.Name
	}
	return slotName(m)
}

// nameRead reports that the result of some call to name is read, whatever its receiver, followed through the methods that
// end in such a call: `def go = work` reads work's only where go's is read.
func (c *Compiler) nameRead(name string) bool {
	if c.nameReads == nil {
		w := c.newReadWalk(false)
		w.run()
		c.nameReads = w.readNames()
	}
	return c.nameReads[name] || c.nameReads[anyName]
}

// valuelessHooks are the implicitNames whose result Ruby and the runtime's Go helpers drop.
var valuelessHooks = map[string]bool{
	"initialize": true, "initialize_copy": true, "initialize_dup": true, "initialize_clone": true, "each": true, "call": true,
	"inherited": true, "included": true, "extended": true, "prepended": true, "method_added": true, "singleton_method_added": true,
	"marshal_load": true, "new": true, "allocate": true, "freeze": true, "dup": true, "clone": true,
}

// blockUnread are the core methods that drop what their block answers.
var blockUnread = map[string]bool{
	"each": true, "each_with_index": true, "each_with_object": true, "each_pair": true, "each_key": true, "each_value": true,
	"each_index": true, "each_char": true, "each_line": true, "each_byte": true, "each_entry": true, "each_slice": true,
	"each_cons": true, "reverse_each": true, "times": true, "upto": true, "downto": true, "step": true, "tap": true,
	"loop": true, "cycle": true, "at_exit": true, "assert_raises": true, "assert_output": true, "assert_silent": true,
	"capture_io": true, "capture_subprocess_io": true, "assert_throws": true,
	"describe": true, "it": true, "specify": true, "before": true, "after": true,
}

// specUnread are minitest's expectations on a block (`_ { x.run }.must_raise E`) that drop what it answers.
var specUnread = map[string]bool{"must_raise": true, "must_output": true, "must_be_silent": true, "must_throw": true}

// blockAnswers are the core methods whose result is what their block answers.
var blockAnswers = map[string]bool{
	"synchronize": true, "then": true, "yield_self": true, "instance_eval": true, "instance_exec": true, "class_eval": true,
	"class_exec": true, "catch": true, "open": true, "chdir": true, "timeout": true,
}

// readCtx is what becomes of an expression's value: unread, read, or the answer of the def tail.
type readCtx struct {
	read bool
	tail *parser.DefNode
}

var (
	ctxRead   = readCtx{read: true}
	ctxUnread = readCtx{}
)

// withBlock before a name is that of its calls with a block.
const withBlock = "{} "

// readSite is a place that calls name, or may, and what becomes of the result.
type readSite struct {
	name string
	ctx  readCtx
	file *File
	call *parser.CallNode // whose receiver the graph typed; nil when nothing says which class's method runs
	sup  *parser.DefNode  // the def a super is in
}

// readWalk collects them over the program and its gems.
type readWalk struct {
	c     *Compiler
	typed bool // the graph has the receivers' types
	sites []readSite
	defs  map[string][]*Method // the program's and its gems' methods by the name they are called by
	file  *File
	def   *parser.DefNode

	runnable map[mixedKey][]*Method // callable's answers
	slots    map[*Method][]*Method  // each method's slotDefs
	below    map[*Class][]*Class    // each class's inheritors
	syms     map[string]bool        // the Symbols spelled as values, any of which a block operand may be
	walked   map[*parser.DefNode]bool
	blocks   []readCtx // what becomes of the results of the operands no name walk bounds
}

func (c *Compiler) newReadWalk(typed bool) *readWalk {
	w := &readWalk{c: c, typed: typed, defs: map[string][]*Method{}, runnable: map[mixedKey][]*Method{}, slots: map[*Method][]*Method{}, below: map[*Class][]*Class{}, syms: map[string]bool{}, walked: map[*parser.DefNode]bool{}}
	for _, m := range c.userMethods() {
		w.defs[defName(m)] = append(w.defs[defName(m)], m)
	}
	for _, n := range implicitNames {
		if !valuelessHooks[n] {
			w.sites = append(w.sites, readSite{name: n, ctx: ctxRead})
		}
	}
	return w
}

func (w *readWalk) run() {
	for _, f := range w.c.codeFiles() {
		if f != nil && f.Root != nil && !f.isPrelude() {
			w.file = f
			w.walk(f.Root, ctxUnread)
		}
	}
	for _, m := range w.c.userMethods() {
		if m.Node != nil && m.File != nil && !w.walked[m.Node] { // one parsed apart from its file (a class_eval of source), or that no file has (a delegator)
			w.file = m.File
			w.walk(m.Node, ctxUnread)
		}
	}
	for _, ctx := range w.blocks {
		for _, name := range slices.Sorted(maps.Keys(w.syms)) {
			if len(w.defs[name]) > 0 {
				w.note(name, ctx, nil)
			}
		}
	}
}

// follow calls visit for each site whose value is read, a def's answer being read once visit says that def is.
func (w *readWalk) follow(visit func(s readSite) []*parser.DefNode) {
	tails := map[*parser.DefNode][]readSite{}
	var work []readSite
	for _, s := range w.sites {
		if s.ctx.read {
			work = append(work, s)
		} else {
			tails[s.ctx.tail] = append(tails[s.ctx.tail], s)
		}
	}
	for len(work) > 0 {
		s := work[len(work)-1]
		work = work[:len(work)-1]
		for _, d := range visit(s) {
			work = append(work, tails[d]...)
			delete(tails, d)
		}
	}
}

// readNames are the names of the calls whose value is read.
func (w *readWalk) readNames() map[string]bool {
	reads := map[string]bool{}
	w.follow(func(s readSite) []*parser.DefNode {
		if reads[s.name] {
			return nil
		}
		reads[s.name] = true
		var out []*parser.DefNode
		for _, m := range w.defs[strings.TrimPrefix(s.name, withBlock)] {
			out = append(out, m.Node)
		}
		if s.name == anyName {
			for _, ms := range w.defs {
				for _, m := range ms {
					out = append(out, m.Node)
				}
			}
		}
		return out
	})
	return reads
}

// readMethods are the methods a call whose value is read may run, with each definition a call to one of them may run instead.
func (w *readWalk) readMethods() map[*Method]bool {
	reads := map[*Method]bool{}
	w.follow(func(s readSite) []*parser.DefNode {
		var out []*parser.DefNode
		name, block := strings.CutPrefix(s.name, withBlock)
		visit := func(ms []*Method) {
			for _, m := range ms {
				if !reads[m] && (block || !m.Iterator) && w.runs(m, s) {
					reads[m] = true
					out = append(out, m.Node)
				}
			}
		}
		if name == anyName {
			for _, ms := range w.defs {
				visit(ms)
			}
		} else {
			visit(w.defs[name])
		}
		return out
	})
	return reads
}

// runs reports that s may run m or a definition that shares its slot.
func (w *readWalk) runs(m *Method, s readSite) bool {
	if s.sup != nil {
		return slices.ContainsFunc(w.defs[defName(m)], func(d *Method) bool { return d.Node == s.sup && w.inSlot(m, d) })
	}
	if s.call == nil {
		return true
	}
	classes, known := w.receivers(s)
	if !known {
		return s.call.Receiver != nil || m.Owner == nil || w.c.topDefs[s.name] == nil
	}
	return slices.ContainsFunc(classes, func(k *Class) bool {
		return slices.ContainsFunc(w.callable(k, defName(m)), func(d *Method) bool { return w.inSlot(m, d) })
	})
}

// callable are the definitions a call to name on a k can run.
func (w *readWalk) callable(k *Class, name string) []*Method {
	key := mixedKey{k, name}
	ms, ok := w.runnable[key]
	if ok {
		return ms
	}
	for _, sub := range w.inheritors(k) {
		if e := sub.lookup(name); e != nil && !slices.Contains(ms, e.M) {
			ms = append(ms, e.M)
		}
	}
	w.runnable[key] = ms
	return ms
}

// inSlot reports that d is m or a definition below it.
func (w *readWalk) inSlot(m, d *Method) bool {
	if m == d || m.Owner == nil || d.Owner == nil {
		return m == d
	}
	defs, ok := w.slots[m]
	if !ok {
		defs = slotDefsIn(m, w.inheritors(m.Owner))
		w.slots[m] = defs
	}
	return slices.Contains(defs, d)
}

// inheritors is the compiler's, asked once per class: every call of the program asks it, and each answer walks every class.
func (w *readWalk) inheritors(k *Class) []*Class {
	ks, ok := w.below[k]
	if !ok {
		ks = w.c.inheritors(k)
		w.below[k] = ks
	}
	return ks
}

// receivers are the classes of the receiver of s's call; false when the graph does not know them all.
func (w *readWalk) receivers(s readSite) ([]*Class, bool) {
	if !w.typed {
		return nil, false
	}
	t, ok := w.c.recvKey[callKey(s.file, s.call)]
	if !ok {
		return nil, false
	}
	ts := []Type{stripOpt(t)}
	if u, isU := ts[0].(TUnion); isU {
		ts = u.Members
	}
	var out []*Class
	for _, t := range ts {
		switch t := t.(type) {
		case TClass:
			if t.C.IsModule || t.C.isTemplate() { // self is whichever class includes it
				return nil, false
			}
			out = append(out, t.C)
		case TNil:
		case TTuple:
			out = append(out, w.c.classes["Array"])
		case TStrBuf:
			out = append(out, w.c.classes["String"])
		default:
			return nil, false
		}
	}
	return out, true
}

func (w *readWalk) note(name string, ctx readCtx, call *parser.CallNode) {
	if ctx.read || ctx.tail != nil {
		w.sites = append(w.sites, readSite{name: name, ctx: ctx, file: w.file, call: call})
	}
}

func (w *readWalk) super(ctx readCtx) {
	if w.def != nil && (ctx.read || ctx.tail != nil) {
		w.sites = append(w.sites, readSite{name: w.def.Name, ctx: ctx, file: w.file, sup: w.def},
			readSite{name: withBlock + w.def.Name, ctx: ctx, file: w.file, sup: w.def})
	}
}

func (w *readWalk) children(n parser.Node, ctx readCtx) {
	for _, ch := range n.CompactChildNodes() {
		w.walk(ch, ctx)
	}
}

func (w *readWalk) opt(n parser.Node, ctx readCtx) {
	if n != nil {
		w.walk(n, ctx)
	}
}

func (w *readWalk) list(ns []parser.Node, ctx readCtx) {
	for _, n := range ns {
		w.walk(n, ctx)
	}
}

func (w *readWalk) walk(n parser.Node, ctx readCtx) { //nolint:cyclop,gocyclo // one arm per node that passes its value on
	switch n := n.(type) {
	case nil:
	case *parser.StatementsNode:
		if n == nil {
			return
		}
		for i, s := range n.Body {
			if i < len(n.Body)-1 {
				w.walk(s, ctxUnread)
			} else {
				w.walk(s, ctx)
			}
		}
	case *parser.ProgramNode, *parser.ParenthesesNode, *parser.ElseNode, *parser.EmbeddedStatementsNode, *parser.RescueModifierNode:
		w.children(n, ctx)
	case *parser.DefNode:
		w.walked[n] = true
		outer := w.def
		w.def = n
		if n.Parameters != nil {
			w.children(n.Parameters, ctxRead)
		}
		w.opt(n.Body, readCtx{tail: n})
		w.def = outer
	case *parser.ClassNode:
		w.opt(n.Superclass, ctxRead)
		w.opt(n.Body, ctxUnread)
	case *parser.SingletonClassNode:
		w.walk(n.Expression, ctxRead)
		w.opt(n.Body, ctxUnread)
	case *parser.ModuleNode, *parser.DefinedNode:
		w.children(n, ctxUnread)
	case *parser.LambdaNode:
		outer := w.def
		w.def = nil // its return is its own
		w.children(n, ctxRead)
		w.def = outer
	case *parser.IfNode:
		w.walk(n.Predicate, ctxRead)
		w.branch(n.Statements, ctx)
		w.opt(n.Subsequent, ctx)
	case *parser.UnlessNode:
		w.walk(n.Predicate, ctxRead)
		w.branch(n.Statements, ctx)
		w.elseOf(n.ElseClause, ctx)
	case *parser.CaseNode:
		w.opt(n.Predicate, ctxRead)
		w.list(n.Conditions, ctx)
		w.elseOf(n.ElseClause, ctx)
	case *parser.CaseMatchNode:
		w.opt(n.Predicate, ctxRead)
		w.list(n.Conditions, ctx)
		w.elseOf(n.ElseClause, ctx)
	case *parser.WhenNode:
		w.list(n.Conditions, ctxRead)
		w.branch(n.Statements, ctx)
	case *parser.InNode:
		w.walk(n.Pattern, ctxRead)
		w.branch(n.Statements, ctx)
	case *parser.WhileNode:
		w.walk(n.Predicate, ctxRead)
		w.branch(n.Statements, ctxUnread)
	case *parser.UntilNode:
		w.walk(n.Predicate, ctxRead)
		w.branch(n.Statements, ctxUnread)
	case *parser.ForNode:
		w.walk(n.Collection, ctxRead)
		w.branch(n.Statements, ctxUnread)
	case *parser.BeginNode:
		if n.ElseClause != nil {
			w.branch(n.Statements, ctxUnread)
			w.elseOf(n.ElseClause, ctx)
		} else {
			w.branch(n.Statements, ctx)
		}
		if n.RescueClause != nil {
			w.walk(n.RescueClause, ctx)
		}
		if n.EnsureClause != nil {
			w.branch(n.EnsureClause.Statements, ctxUnread)
		}
	case *parser.RescueNode:
		w.list(n.Exceptions, ctxRead)
		w.branch(n.Statements, ctx)
		if n.Subsequent != nil {
			w.walk(n.Subsequent, ctx)
		}
	case *parser.AndNode:
		w.walk(n.Left, ctxRead)
		w.walk(n.Right, ctx)
	case *parser.OrNode:
		w.walk(n.Left, ctxRead)
		w.walk(n.Right, ctx)
	case *parser.ReturnNode:
		if n.Arguments == nil {
			return
		}
		if len(n.Arguments.Arguments) == 1 && w.def != nil {
			w.walk(n.Arguments.Arguments[0], readCtx{tail: w.def})
			return
		}
		w.children(n, ctxRead)
	case *parser.SuperNode:
		w.super(ctx)
		w.superArgs(n.Arguments, n.Block)
	case *parser.ForwardingSuperNode:
		w.super(ctx)
		if n.Block != nil {
			w.children(n.Block, ctxRead)
		}
	case *parser.CallOperatorWriteNode:
		w.note(n.ReadName, ctxRead, nil)
		w.children(n, ctxRead)
	case *parser.CallOrWriteNode:
		w.note(n.ReadName, ctxRead, nil)
		w.children(n, ctxRead)
	case *parser.CallAndWriteNode:
		w.note(n.ReadName, ctxRead, nil)
		w.children(n, ctxRead)
	case *parser.IndexOperatorWriteNode, *parser.IndexOrWriteNode, *parser.IndexAndWriteNode:
		w.note("[]", ctxRead, nil)
		w.children(n, ctxRead)
	case *parser.AssocNode:
		if _, sym := n.Key.(*parser.SymbolNode); !sym {
			w.walk(n.Key, ctxRead)
		}
		w.walk(n.Value, ctxRead)
		if sym, ok := n.Value.(*parser.SymbolNode); ok && !w.typed { // `after: :finish`: whoever takes it may call it
			w.note(sym.Unescaped.Value, ctxRead, nil)
		}
	case *parser.CallNode:
		w.call(n, ctx)
	case *parser.SymbolNode:
		w.syms[n.Unescaped.Value] = true
	default:
		w.children(n, ctxRead)
	}
}

func (w *readWalk) branch(s *parser.StatementsNode, ctx readCtx) {
	if s != nil {
		w.walk(s, ctx)
	}
}

func (w *readWalk) elseOf(e *parser.ElseNode, ctx readCtx) {
	if e != nil {
		w.branch(e.Statements, ctx)
	}
}

func (w *readWalk) superArgs(args *parser.ArgumentsNode, block parser.Node) {
	if args != nil {
		w.list(args.Arguments, ctxRead)
	}
	if block != nil {
		w.children(block, ctxRead)
	}
}

// call notes a call's own name and the names its arguments give it, each in the place the value ends up.
func (w *readWalk) call(n *parser.CallNode, ctx readCtx) {
	if x, ok := n.Receiver.(*parser.CallNode); ok && specUnread[n.Name] && x.Block != nil {
		if b, ok := x.Block.(*parser.BlockNode); ok {
			w.opt(b.Body, ctxUnread)
		}
	} else {
		w.opt(n.Receiver, ctxRead)
	}
	args := callArgs(n)
	if !strings.HasSuffix(n.Name, "=") || strings.Trim(n.Name, "=<>!~") == "" { // `a.x = v` is v, whatever x= answers
		w.note(n.Name, ctx, n)
		if n.Block != nil {
			w.note(withBlock+n.Name, ctx, n)
		}
	}
	switch n.Name {
	case "send", "public_send", "__send__":
		w.named(args, ctx, n)
	case "method", "public_method", "instance_method", "public_instance_method":
		w.named(args, ctxRead, n)
	case "def_delegator", "def_instance_delegator":
		if len(args) > 1 {
			w.symbols(args[1])
		}
	default:
		if symbolCallers[n.Name] || !w.typed && !declarationCalls[n.Name] && !reflectiveCalls[n.Name] {
			for _, a := range args {
				w.symbols(a)
			}
		}
	}
	for _, a := range args {
		if _, sym := a.(*parser.SymbolNode); !sym || !declarationCalls[n.Name] && !reflectiveCalls[n.Name] {
			w.walk(a, ctxRead)
		}
	}
	blk := ctxRead
	switch {
	case w.takesBlockValue(n):
	case blockUnread[n.Name] || w.typed && w.dropsBlockValue(n):
		blk = ctxUnread
	case blockAnswers[n.Name]:
		blk = ctx
	}
	switch b := n.Block.(type) {
	case *parser.BlockNode:
		w.opt(b.Parameters, ctxRead)
		w.opt(b.Body, blk)
	case *parser.BlockArgumentNode:
		w.blockArgument(b, blk)
	}
}

// blockArgument walks `&x`, whose calls' values go where the call puts its block's.
func (w *readWalk) blockArgument(b *parser.BlockArgumentNode, blk readCtx) {
	if b.Expression == nil {
		return
	}
	if sym, ok := b.Expression.(*parser.SymbolNode); ok {
		w.note(sym.Unescaped.Value, blk, nil)
		return
	}
	if m, ok := b.Expression.(*parser.CallNode); ok && m.Name == "method" {
		w.opt(m.Receiver, ctxRead)
		w.named(callArgs(m), blk, m)
		return
	}
	w.walk(b.Expression, ctxRead)
	if r, ok := b.Expression.(*parser.LocalVariableReadNode); ok && w.def != nil && w.def.Parameters != nil && w.def.Parameters.Block != nil {
		if p := amperParam(w.def.Parameters).Name; p != nil && *p == r.Name { // the caller's block: noted there
			return
		}
	}
	if names, ok := w.namesOf(b.Expression); ok {
		for _, n := range names {
			w.note(n, blk, nil)
		}
	} else if blk != ctxUnread {
		w.blocks = append(w.blocks, blk)
	}
}

// symbolCallers call the methods their Symbols name.
var symbolCallers = map[string]bool{
	"inject": true, "reduce": true, "def_delegators": true,
	"def_instance_delegators": true, "delegate": true, "instance_delegate": true,
}

// takesBlockValue reports that n may run a method of the program's that uses what its block answers.
func (w *readWalk) takesBlockValue(n *parser.CallNode) bool {
	return slices.ContainsFunc(w.defs[n.Name], func(m *Method) bool {
		return (!w.typed || m.Block == nil || !isVoid(m.Block.Ret)) && w.runs(m, readSite{name: n.Name, file: w.file, call: n})
	})
}

// dropsBlockValue reports that n runs only methods of the program's, none of which uses what its block answers.
func (w *readWalk) dropsBlockValue(n *parser.CallNode) bool {
	classes, known := w.receivers(readSite{file: w.file, call: n})
	return len(w.defs[n.Name]) > 0 && (known && len(classes) > 0 || n.Receiver == nil && w.c.topDefs[n.Name] != nil) && !slices.ContainsFunc(classes, func(k *Class) bool {
		e := k.lookup(n.Name)
		return e == nil || e.M.File.isPrelude()
	})
}

// namesOf are the names an operand that is no literal may hold, as decision 509's name walk bounds them.
func (w *readWalk) namesOf(n parser.Node) ([]string, bool) {
	if !w.typed {
		return nil, false
	}
	return w.c.boundedSendNames(w.file, n)
}

// named notes the method a send or method names.
func (w *readWalk) named(args []parser.Node, ctx readCtx, call *parser.CallNode) {
	if len(args) == 0 {
		return
	}
	name, ok := symbolName(args[0])
	if !ok {
		names, bounded := w.namesOf(args[0])
		if !bounded {
			names = []string{anyName}
		}
		for _, n := range names {
			w.note(n, ctx, call)
		}
		return
	}
	w.note(name, ctx, call)
}

// symbols notes the names a call is given as Symbols, alone or in an Array: `inject(:add)`, `delegate [:a, :b]`.
func (w *readWalk) symbols(a parser.Node) {
	switch a := a.(type) {
	case *parser.SymbolNode:
		w.note(a.Unescaped.Value, ctxRead, nil)
	case *parser.ArrayNode:
		for _, e := range a.Elements {
			w.symbols(e)
		}
	}
}

// solveVoid is solveSlot for a def whose void or nil annotation its bodies replace. Its annotation promised no type, so
// what no type holds is untyped rather than an error.
func (c *Compiler) solveVoid(root *Method, ret Type, noReturns bool) bool {
	if root.Owner == nil || len(c.slotDefs(root)) == 1 {
		return false
	}
	if root.generic() || root.superBridge || root.recursed || // its own value depends on what the overrides answer
		catchCompileError(func() { c.solveDefs(root, ret, noReturns) }) != nil {
		c.widenVoid(root)
	}
	return true
}

// widenVoid makes the result of root, and of each override that takes its signature, untyped.
func (c *Compiler) widenVoid(root *Method) {
	defs := []*Method{root}
	if root.Owner != nil {
		defs = c.slotDefs(root)
	}
	for _, m := range defs {
		if m == root || m.Kind == kindDef && slotRoot(m) == root {
			m.Ret, m.slotOwn, m.ownRet = TAny{}, nil, root.inherited != nil
			m.retWhy = "annotated " + typeString(root.voidRet) + ", and its bodies' values have no one type"
		}
	}
}

// joinVoid is joinReturns for such a def.
func joinVoid(ts []Type, ret Type) Type {
	for i, t := range ts {
		if isVoid(t) {
			t = TNil{}
		}
		if i == 0 {
			ret = t
		} else {
			ret = joinUnion(ret, t)
		}
	}
	return ret
}

// overCoreVoid reports that a call to name on a k, whose own method m is the core library's and declared void or nil,
// may run an override of the program's that answers a value: `StringIO#close` over `def close = "closed"`. The core
// method's Go has no result to give, so such a call whose value is read goes by the receiver's class when it runs.
func (c *Compiler) overCoreVoid(k *Class, m *Method, name string) bool {
	if k.universal || !k.isStruct() && !k.IsModule || len(k.Subclasses) == 0 && !k.IsModule || m.File == nil || !m.File.isPrelude() || m.Name == "initialize" || !declaresVoid(m) {
		return false
	}
	return slices.ContainsFunc(c.inheritors(k), func(sub *Class) bool {
		e := sub.lookup(name)
		return e != nil && e.M != m && e.M.File != nil && c.userFile(e.M.File) && (e.M.voidRet != nil || !e.M.inferRet && e.M.Ret != nil && !isVoid(e.M.Ret))
	})
}

// checkVoidUse refuses the value of a call whose Go func has no result: `r = super` in an initialize. decideVoids gives
// every other method whose value is read one.
func (f *fctx) checkVoidUse(n parser.Node, e expr) {
	if _, void := e.typ.(TVoid); !void || f.pass != 2 || f.lenient() || e.noreturn || e.stmt || noGo(e.x) || !endsCall(e) {
		return
	}
	what := "this call"
	if w, ok := n.(*parser.LocalVariableWriteNode); ok {
		n = w.Value
	}
	switch n := n.(type) {
	case *parser.CallNode:
		what = n.Name
	case *parser.SuperNode, *parser.ForwardingSuperNode:
		if e := f.superEntry(); e != nil {
			what = methodLabel(e.M)
		}
	}
	f.errorf(n, "the value of %s cannot be used: its signature says it answers nothing (`-> void`)", what)
}

// readsCoreVoid is overCoreVoid for a call on recv whose value is used.
func (f *fctx) readsCoreVoid(n parser.Node, recv expr, name string, block parser.Node) bool {
	tc, ok := recv.typ.(TClass)
	if !ok || block != nil || f.unreadCall == n {
		return false
	}
	e := tc.C.lookup(name)
	return e != nil && f.c.overCoreVoid(tc.C, e.M, name)
}

// openIfRead opens m where opensVoid says to. A def with no signature that would be a Go iterator, which has no value, is
// a closure where a call with a block reads its value (decision 669).
func (c *Compiler) openIfRead(m *Method) {
	if m.Iterator && m.inferRet && m.Ret == nil && m.Kind == kindDef && m.Node != nil && c.userFile(m.File) {
		m.Iterator = !c.nameRead(withBlock+defName(m)) || !c.voidRead(m)
		return
	}
	if c.opensVoid(m) {
		c.openVoid(m)
	}
}

// joinBody is the type of m's body, whose returns are ts.
func (c *Compiler) joinBody(m *Method, ts []Type, ret Type) Type {
	if m.voidRet != nil {
		return joinVoid(ts, ret)
	}
	return c.joinReturns(m, ts, ret)
}
