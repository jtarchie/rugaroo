package compiler

import (
	"context"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// condConsts takes a load-time if, unless or case whose arms assign constants and only the run can decide (decision 638):
// `case ENV["X"] when "a" then K = 1 else K = 2 end`. Where every arm ends in the same `K = v` it answers `K = case ...`,
// an ordinary constant. Else it declares each constant, typed by all its values and guarded, as an arm that assigns it
// may not run (MRI's NameError), and answers n itself, whose arms assign them where it runs. ok is false when n assigns
// no constant, or declares something else too, which a condition cannot guard in a closed world.
func (c *Compiler) condConsts(f *File, n parser.Node, scope []*Class) (parser.Node, bool) {
	if f.isPrelude() {
		return nil, false
	}
	var writes []*parser.ConstantWriteNode
	if !c.armWrites(f, n, scope, &writes) || len(writes) == 0 {
		return nil, false
	}
	if name, v, ok := liftArms(n); ok && len(bodyLocalsIn(n)) == 0 && c.consts[qualify(scope, name)] == nil && c.classes[qualify(scope, name)] == nil {
		return &parser.ConstantWriteNode{Location: n.GetLocation(), Name: name, NameLoc: writes[0].NameLoc, Value: v, OperatorLoc: writes[0].OperatorLoc}, true
	}
	for _, w := range writes {
		full := qualify(scope, w.Name)
		if prev := c.consts[full]; prev != nil && prev.File != f {
			c.errorf(f, w, "constant %s is already defined", full)
		}
		first := c.consts[full] == nil
		c.addConst(f, w, w.Name, scope)
		k := c.constList[len(c.constList)-1]
		k.inBody, k.inArm = true, true
		if first {
			k.guarded = true
		} else {
			c.consts[full].inArm = true
		}
	}
	return n, true
}

// armWrites appends the constants n's arms assign to out; false when an arm or a condition declares anything else.
func (c *Compiler) armWrites(f *File, n parser.Node, scope []*Class, out *[]*parser.ConstantWriteNode) bool {
	arms, conds := condArms(n)
	if arms == nil || slices.ContainsFunc(conds, declares) {
		return false
	}
	for _, st := range arms {
		for _, s := range statements(st) {
			switch s := s.(type) {
			case *parser.ConstantWriteNode:
				if call, _ := c.valueClassAt(f, s.Value, scope); call != nil || declares(s.Value) {
					return false
				}
				if call, _ := anonClassCall(s.Value); call != nil {
					return false
				}
				*out = append(*out, s)
			case *parser.IfNode, *parser.UnlessNode, *parser.CaseNode:
				if declares(s) && !c.armWrites(f, s, scope, out) {
					return false
				}
			default:
				if declares(s) {
					return false
				}
			}
		}
	}
	return true
}

// condArms are the arms of an if (its elsifs' too), unless or case, nil where there is none, and its conditions.
func condArms(n parser.Node) (arms []*parser.StatementsNode, conds []parser.Node) {
	switch n := n.(type) {
	case *parser.IfNode:
		arms, conds = []*parser.StatementsNode{n.Statements}, []parser.Node{n.Predicate}
		switch s := n.Subsequent.(type) {
		case *parser.IfNode:
			a, cs := condArms(s)
			return append(arms, a...), append(conds, cs...)
		case *parser.ElseNode:
			return append(arms, s.Statements), conds
		}
		return append(arms, nil), conds
	case *parser.UnlessNode:
		arms = []*parser.StatementsNode{n.Statements, nil}
		if n.ElseClause != nil {
			arms[1] = n.ElseClause.Statements
		}
		return arms, []parser.Node{n.Predicate}
	case *parser.CaseNode:
		if n.Predicate != nil {
			conds = append(conds, n.Predicate)
		}
		for _, w := range n.Conditions {
			wn, ok := w.(*parser.WhenNode)
			if !ok {
				return nil, nil
			}
			arms, conds = append(arms, wn.Statements), append(conds, wn.Conditions...)
		}
		if n.ElseClause == nil {
			return append(arms, nil), conds
		}
		return append(arms, n.ElseClause.Statements), conds
	}
	return nil, nil
}

// liftArms is n with the `K = v` each of its arms ends in replaced by v, when all assign one K and no other constant.
func liftArms(n parser.Node) (string, parser.Node, bool) {
	arms, _ := condArms(n)
	name, last := "", map[*parser.StatementsNode]*parser.StatementsNode{}
	for _, st := range arms {
		body := statements(st)
		if len(body) == 0 || slices.ContainsFunc(body[:len(body)-1], declares) {
			return "", nil, false
		}
		w, ok := body[len(body)-1].(*parser.ConstantWriteNode)
		if !ok || name != "" && w.Name != name {
			return "", nil, false
		}
		name = w.Name
		last[st] = &parser.StatementsNode{Location: st.Location, Body: append(slices.Clone(body[:len(body)-1]), w.Value)}
	}
	return name, withArms(n, last), true
}

// withArms is a copy of n with each arm replaced by to's.
func withArms(n parser.Node, to map[*parser.StatementsNode]*parser.StatementsNode) parser.Node {
	orElse := func(e *parser.ElseNode) *parser.ElseNode {
		cp := *e
		cp.Statements = to[e.Statements]
		return &cp
	}
	switch n := n.(type) {
	case *parser.IfNode:
		cp := *n
		cp.Statements = to[n.Statements]
		switch s := n.Subsequent.(type) {
		case *parser.IfNode:
			cp.Subsequent = withArms(s, to)
		case *parser.ElseNode:
			cp.Subsequent = orElse(s)
		}
		return &cp
	case *parser.UnlessNode:
		cp := *n
		cp.Statements, cp.ElseClause = to[n.Statements], orElse(n.ElseClause)
		return &cp
	case *parser.CaseNode:
		cp := *n
		cp.Conditions = slices.Clone(n.Conditions)
		for i, w := range n.Conditions {
			wn := *w.(*parser.WhenNode) //nolint:forcetypeassert // condArms checked
			wn.Statements = to[wn.Statements]
			cp.Conditions[i] = &wn
		}
		cp.ElseClause = orElse(n.ElseClause)
		return &cp
	}
	return n
}

// bodyLocalsIn are the locals n assigns.
func bodyLocalsIn(n parser.Node) map[string]bool {
	out := map[string]bool{}
	anyNode(n, func(x parser.Node) bool {
		if name := writtenLocal(x); name != "" {
			out[name] = true
		}
		return false
	})
	return out
}

// collectCondConsts is condConsts for a class body's statement n, placing what it answers: one constant, or the
// statement that assigns several.
func (c *Compiler) collectCondConsts(ctx context.Context, f *File, n parser.Node, scope []*Class, locals map[string]bool) bool {
	m, ok := c.condConsts(f, n, scope)
	if !ok {
		return false
	}
	if w, one := m.(*parser.ConstantWriteNode); one {
		c.collectBodyConst(ctx, f, w, scope, locals)
	} else {
		c.classBodyNode(ctx, f, m, scope, true)
	}
	return true
}

// placeTopCondConsts does the same at the top level, where one constant goes back on the queue as if written so.
func (c *Compiler) placeTopCondConsts(ctx context.Context, f *File, n parser.Node, queue []parser.Node) []parser.Node {
	if _, ok := n.(*parser.ConstantWriteNode); ok {
		return append([]parser.Node{n}, queue...)
	}
	c.scanAnon(ctx, f, n, nil)
	c.addMainStmt(f, n)
	return queue
}

// constOrWrite is a load-time `X ||= v`, which Ruby reads as `defined?(X) && X || X = v`: the write itself when nothing the
// program knows is X yet, nil when X surely holds a value, and else a write under that condition (decision 638). X is found
// as any constant is, in the scopes around and the ancestors too, so a write there adds none here.
func (c *Compiler) constOrWrite(f *File, n *parser.ConstantOrWriteNode, scope []*Class) parser.Node {
	w := &parser.ConstantWriteNode{Location: n.Location, Name: n.Name, NameLoc: n.NameLoc, Value: n.Value, OperatorLoc: n.OperatorLoc}
	cls, k := c.lookupName(scope, n.Name)
	if cls == nil && k == nil && len(scope) > 0 {
		cls, k = c.inheritedConst(scope[len(scope)-1], n.Name)
	}
	switch {
	case cls != nil:
		return nil
	case k == nil:
		return w
	case !k.inArm && !slices.ContainsFunc(k.rewrites, func(r *Const) bool { return !alwaysTruthy(r.Value) }) && alwaysTruthy(k.Value):
		return nil
	case k.RubyName != qualify(scope, n.Name) || k.File != f:
		if c.gemFile(f) {
			return nil
		}
		c.errorf(f, n, "%s ||= ...: %s, assigned at %s:%d, may be nil or false, which only the run knows; write `%s = ...` under your own condition", n.Name, k.RubyName, k.File.Name, k.Line, n.Name)
	}
	read := &parser.ConstantReadNode{Location: n.NameLoc, Name: n.Name}
	return &parser.UnlessNode{Location: n.Location,
		Predicate:  &parser.AndNode{Location: n.NameLoc, Left: &parser.DefinedNode{Location: n.NameLoc, Value: read}, Right: read},
		Statements: &parser.StatementsNode{Location: n.Location, Body: []parser.Node{w}}}
}

// inheritedConst looks name up in cls's superclasses and included modules while they are still names (before link).
func (c *Compiler) inheritedConst(cls *Class, name string) (*Class, *Const) {
	for _, inc := range cls.Includes {
		mod := inc.Mod
		if mod == nil && inc.ref.node != nil {
			_ = catchCompileError(func() { mod = c.resolveClassRef(&inc.ref) })
		}
		if mod == nil {
			continue
		}
		if k, v := c.classes[mod.RubyName+"::"+name], c.consts[mod.RubyName+"::"+name]; k != nil || v != nil {
			return k, v
		}
	}
	sup := cls.Super
	if sup == nil && cls.superRef != nil {
		_ = catchCompileError(func() { sup = c.resolveClassRef(cls.superRef) })
	}
	if sup == nil {
		return nil, nil
	}
	if k, v := c.classes[sup.RubyName+"::"+name], c.consts[sup.RubyName+"::"+name]; k != nil || v != nil {
		return k, v
	}
	return c.inheritedConst(sup, name)
}

// alwaysTruthy reports a value its syntax alone shows is neither nil nor false.
func alwaysTruthy(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.StringNode, *parser.InterpolatedStringNode, *parser.SymbolNode, *parser.IntegerNode, *parser.FloatNode, *parser.TrueNode,
		*parser.ArrayNode, *parser.HashNode, *parser.RangeNode, *parser.RegularExpressionNode, *parser.LambdaNode:
		return true
	case *parser.CallNode:
		return n.Name == "new" || n.Name == "freeze" && n.Receiver != nil && alwaysTruthy(n.Receiver)
	}
	return false
}
