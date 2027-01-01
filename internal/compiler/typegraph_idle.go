package compiler

import "github.com/rugaroo-ruby/go-ruby-prism/parser"

// idleArgs marks which arguments of a gem's call to a gem's method are a parameter of the caller that no call reaches:
// parser's `tokenize(source_buffer)` hands its own to `parse`, and nothing calls tokenize. Such a call says nothing about
// what parse is given, and untyped would be the widest thing to say. It is said where parse's parameter has a default: that
// types it by itself, and a method that looks uncalled may be reached by a name only the run knows (rubocop's on_send hands
// its node to a matcher whose parameter defaults to self).
func (g *typeGraph) idleArgs(m, callee *Method, n *parser.CallNode, args []Type) []bool {
	nodes := callArgs(n)
	if !g.resolved || m.File == nil || callee.File == nil || !g.c.gemFile(m.File) || !g.c.gemFile(callee.File) || len(nodes) != len(args) {
		return nil
	}
	var idle []bool
	for i, a := range nodes {
		r, ok := a.(*parser.LocalVariableReadNode)
		if !ok || !g.idleParam(m, r.Name) || g.defaulted(callee, i) {
			continue
		}
		if idle == nil {
			idle = make([]bool, len(nodes))
		}
		idle[i] = true
	}
	return idle
}

// idleParam reports that nothing the graph knows passes m's parameter name: no typed call, no dynamic one, and no
// assignment or default of its own.
func (g *typeGraph) idleParam(m *Method, name string) bool {
	for _, p := range m.Params {
		if p.Name == name {
			return p.Pending != "" && !p.Rest && !p.Keyword && g.param(p.Pending, true) == nil &&
				g.read(dynSlot(p.Pending)) == nil && g.read(weakSlot(p.Pending)) == nil
		}
	}
	return false
}

// defaulted reports that parameter i of m has a default, in m or in a definition that overrides it: they share one type.
func (g *typeGraph) defaulted(m *Method, i int) bool {
	has := func(d *Method) bool { return i < len(d.Params) && d.Params[i].Default != nil }
	if has(m) || m.Owner == nil {
		return has(m)
	}
	for _, k := range g.c.inheritors(m.Owner) {
		if e := k.lookup(m.Name); e != nil && has(e.M) {
			return true
		}
	}
	return false
}
