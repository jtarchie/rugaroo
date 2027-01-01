package compiler

import "github.com/rugaroo-ruby/go-ruby-prism/parser"

// A `catch(:tag) { }` whose tag and every throw's are written as Symbols answers its block's value or what a `throw :tag, v` of the
// program passes (decision 666). The type graph joins those in the tag's slot; the call is then untyped only where they are.

func throwSlot(tag string) string { return "th:" + tag }

// catchTag is the literal Symbol a catch or throw names.
func catchTag(n *parser.CallNode) (string, bool) {
	ca := callArgs(n)
	if !kernelRecv(n) || len(ca) == 0 {
		return "", false
	}
	s, ok := ca[0].(*parser.SymbolNode)
	if !ok {
		return "", false
	}
	return s.Unescaped.Value, true
}

// openThrows reports a program whose throws are not all in sight: one names its tag by a value, is sent by name, or a method is called catch or throw.
func (c *Compiler) openThrows() bool {
	return c.throwsOpen.get(func() bool {
		for _, f := range c.allCode() {
			if anyNode(f.Root, func(x parser.Node) bool {
				switch x := x.(type) {
				case *parser.DefNode:
					return x.Name == "throw" || x.Name == "catch"
				case *parser.SymbolNode:
					return x.Unescaped.Value == "throw" || x.Unescaped.Value == "catch"
				case *parser.StringNode:
					return x.Unescaped.Value == "throw"
				case *parser.CallNode:
					if x.Name != "throw" {
						return false
					}
					_, lit := catchTag(x)
					return !lit || len(callArgs(x)) > 2
				}
				return false
			}) {
				return true
			}
		}
		return false
	})
}

// flowThrow joins what a throw passes into its tag's slot.
func (g *typeGraph) flowThrow(n *parser.CallNode, args []Type) {
	tag, ok := catchTag(n)
	if n.Name != "throw" || !ok || g.c.openThrows() {
		return
	}
	var v Type = TNil{}
	if len(args) == 2 {
		v = args[1]
		if v == nil && g.resolved {
			v = TAny{}
		}
	}
	g.flow(throwSlot(tag), v)
}

// catchType is the type of a catch with a literal tag, t where it has none better.
func (g *typeGraph) catchType(m *Method, n *parser.CallNode, b *parser.BlockNode, t Type) Type {
	if !g.c.typesCatch(m.File, n) {
		return t
	}
	tag, _ := catchTag(n)
	thrown := g.read(throwSlot(tag))
	v := g.blockVals[b]
	if diverges(lastStmts(b.Body)) {
		v = thrown
	}
	if !g.resolved && (v == nil || holdsUnknown(v) || thrown != nil && holdsUnknown(thrown)) {
		return tgUnknown
	}
	if v == nil {
		v = TAny{}
	}
	if thrown != nil {
		v = g.join(v, thrown)
	}
	if !g.c.catchable(v) {
		v = nil
	}
	g.catches[callKey(m.File, n)] = v
	if v == nil {
		return t
	}
	return v
}

func lastStmts(n parser.Node) *parser.StatementsNode {
	st, _ := n.(*parser.StatementsNode)
	return st
}

// leavesEarly reports a `next` in a catch's block: a value the block's last statement does not show.
func leavesEarly(body parser.Node) bool {
	return anyNode(body, func(x parser.Node) bool { _, next := x.(*parser.NextNode); return next })
}

// catchable reports a type the untyped value of a catch converts to without a copy: a number, a Symbol, a Boolean or an object of a
// class of the program's own, or nil.
func (c *Compiler) catchable(t Type) bool {
	tc, ok := stripOpt(t).(TClass)
	if !ok || len(tc.Args) > 0 || tc.C.metaOf != nil || tc.C.template != nil {
		return false
	}
	switch tc.C.RubyName {
	case "Integer", "Float", "Symbol", "Boolean":
		return true
	}
	return tc.C.File != nil && !tc.C.File.isPrelude() && !c.gemFile(tc.C.File)
}

func catchKey(f *File, n *parser.CallNode) pendingKey { return pendingKey("catch:" + callKey(f, n)) }

// typesCatch reports a catch whose value the type graph may know.
func (c *Compiler) typesCatch(f *File, n *parser.CallNode) bool {
	b, ok := n.Block.(*parser.BlockNode)
	if !ok || n.Name != "catch" || b.Body == nil || f == nil || f.isPrelude() {
		return false
	}
	_, ok = catchTag(n)
	return ok && !leavesEarly(b.Body) && !c.openThrows()
}

// caughtType is the type the last solve gave catch n, nil for none. A program with no parameter to infer has had no solve: this asks for one.
func (f *fctx) caughtType(n *parser.CallNode) Type {
	if n.Name != "catch" || f.stmtCall == n || !f.c.typesCatch(f.f, n) {
		return nil
	}
	t, out := f.c.pendingType(catchKey(f.f, n), f.f)
	if out != pendTyped {
		return nil
	}
	return t
}
