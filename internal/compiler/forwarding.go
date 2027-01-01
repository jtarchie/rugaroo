package compiler

import (
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// isForwardAll reports `def f(...)` with no other parameters.
func isForwardAll(d *parser.DefNode) bool {
	if d == nil || d.Parameters == nil {
		return false
	}
	ps := d.Parameters
	_, ok := ps.KeywordRest.(*parser.ForwardingParameterNode)
	return ok && len(ps.Optionals) == 0 && ps.Rest == nil && len(ps.Posts) == 0 && len(ps.Keywords) == 0
}

// resolveForwarding types `def f(...)` from the one call in its body that
// forwards (`g(...)` on its own class or a top-level def, or `super(...)`):
// f takes g's parameters and block, under their names, its return is
// inferred, and the call's `...` becomes those parameters passed on.
func (c *Compiler) resolveForwarding(m *Method) {
	call, given := c.forwardingCall(m)
	target := c.forwardingTarget(m, call)
	c.resolveMethod(target)
	if target.forwardAll && !c.gemFile(m.File) {
		c.errorf(m.File, call, "def %s(...) forwards to another (...) method; annotate one of them", m.Name)
	}
	m.forwardAll = true
	m.TypeParams = target.TypeParams
	// `def f(a, ...)`: a leads, typed by `# @rbs a: T` or from use (decision 146)
	ann := m.File.annotations(m.Line)
	for _, r := range m.Node.Parameters.Requireds {
		rp, ok := r.(*parser.RequiredParameterNode)
		if !ok {
			c.errorf(m.File, r, "def %s(...): a destructuring leading parameter is not supported", m.Name)
		}
		prm := Param{Name: rp.Name}
		if t := ann[rp.Name+":"]; len(t) > 0 {
			rt, err := rbs.ParseType(t[0])
			if err != nil {
				c.errorf(m.File, m.Node, "%v", err)
			}
			prm.Type = c.resolveType(rt, typeScope{class: m.Owner, lex: m.Scope, srcPos: srcPos{m.File, m.Line}})
		} else {
			c.resolvePending(m, &prm, pendingParam{key: paramKey(m, rp.Name), name: rp.Name})
		}
		m.Params = append(m.Params, prm)
	}
	lead := len(m.Params)
	// `g(x, ...)`: x fills g's first parameter; the rest are f's
	tps := target.Params
	if given > 0 {
		if given > len(tps) || slices.ContainsFunc(tps[:given], func(p Param) bool { return p.Keyword || p.Rest || p.Post || p.Default != nil }) {
			c.errorf(m.File, call, "def %s(...): the arguments before ... must fill %s's leading required parameters", m.Name, target.Name)
		}
		tps = tps[given:]
	}
	for _, p := range tps {
		if p.Default != nil && target.File != m.File && !isPlainLiteral(p.Default) && !sameSource(m.File, target.File) { // a literal means the same in any file
			c.errorf(m.File, call, "def %s(...): %s's defaults are in another file; annotate %s instead", m.Name, target, m.Name)
		}
		m.Params = append(m.Params, p)
	}
	if target.Block != nil {
		b := *target.Block
		m.Block, m.BlockParam = &b, anonBlock
	}
	m.inferRet = true
	if e := c.forwardParent(m); e != nil { // an override keeps its parent's result, as decision 8's slots need it before inference
		c.resolveMethod(e.M)
		m.inherited, m.Ret, m.inferRet = e.M, subst(e.M.Ret, e.Env), e.M.inferRet
	}
	c.forwardArgs(m, call, lead, given)
}

// forwardingCall finds the one call or super in m's body whose last argument
// is `...`, and how many arguments precede it.
func (c *Compiler) forwardingCall(m *Method) (parser.Node, int) {
	var call parser.Node
	given := 0
	anyNode(m.Node.Body, func(n parser.Node) bool {
		var args *parser.ArgumentsNode
		switch n := n.(type) {
		case *parser.CallNode:
			args = n.Arguments
		case *parser.SuperNode:
			args = n.Arguments
		case *parser.DefNode, *parser.BlockNode, *parser.LambdaNode:
			return false
		}
		if args == nil || len(args.Arguments) == 0 {
			return false
		}
		if _, ok := args.Arguments[len(args.Arguments)-1].(*parser.ForwardingArgumentsNode); ok {
			if call != nil {
				c.errorf(m.File, n, "def %s(...) forwards more than once; annotate its signature instead", m.Name)
			}
			call, given = n, len(args.Arguments)-1
		}
		return false
	})
	if call == nil {
		call = zsuperIn(m.Node.Body) // a bare `super` passes on every argument, as `super(...)` does
	}
	if call == nil {
		c.errorf(m.File, m.Node, "def %s(...) needs one call that forwards with (...)", m.Name)
	}
	return call, given
}

// zsuperIn is the first bare `super` in body outside a nested def or lambda, or nil.
func zsuperIn(body parser.Node) parser.Node {
	var found parser.Node
	anyNode(body, func(n parser.Node) bool {
		switch n.(type) {
		case *parser.ForwardingSuperNode:
			if found == nil {
				found = n
			}
		case *parser.DefNode, *parser.LambdaNode:
			return false
		}
		return false
	})
	return found
}

// forwardingTarget is the method call reaches: on m's class (or self), a top-level def, or m's parent for super.
func (c *Compiler) forwardingTarget(m *Method, call parser.Node) *Method {
	var target *Method
	switch n := call.(type) {
	case *parser.CallNode:
		if _, self := n.Receiver.(*parser.SelfNode); n.Receiver != nil && !self {
			return c.forwardingOther(m, n)
		}
		if m.Owner != nil {
			if e := m.Owner.lookup(n.Name); e != nil {
				target = e.M
			}
		}
		if target == nil {
			target = c.topDefs[n.Name]
		}
	case *parser.SuperNode, *parser.ForwardingSuperNode:
		if e := c.forwardParent(m); e != nil {
			target = e.M
		}
	}
	if target == nil || target == m {
		c.errorf(m.File, call, "def %s(...): its forwarding target is not a method rugaroo can see", m.Name)
	}
	return target
}

// isPlainLiteral is a default that needs no scope to evaluate.
func isPlainLiteral(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.ArrayNode:
		return len(n.Elements) == 0
	case *parser.HashNode:
		return len(n.Elements) == 0
	}
	return isLiteral(n)
}

// forwardingOther is the target of `recv.g(...)` on another receiver, from
// the type signatures resolve before bodies are typed: a constant's class
// methods, or an ivar declared with `# @rbs @x: T`.
func (c *Compiler) forwardingOther(m *Method, n *parser.CallNode) *Method {
	cls := m.fwdTarget
	switch r := n.Receiver.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		if k, _ := c.lookupConst(m.File, r, m.Scope); k != nil {
			cls = k.meta
		}
	case *parser.InstanceVariableReadNode:
		if m.Owner != nil && cls == nil {
			if iv := c.findIvar(m.Owner, r.Name); iv != nil {
				if t, ok := stripOpt(iv.Type).(TClass); ok {
					cls = t.C
				}
			}
		}
	case *parser.CallNode: // `resource` with a declared return type (an annotated reader)
		if r.Receiver == nil && r.Arguments == nil && m.Owner != nil {
			if re := m.Owner.lookup(r.Name); re != nil {
				c.resolveMethod(re.M)
				if t, ok := stripOpt(re.M.Ret).(TClass); ok {
					cls = t.C
				}
			}
		}
	}
	var e *entry
	if cls != nil {
		e = cls.lookup(n.Name)
	}
	if e == nil || len(e.Owner.TypeParams) > 0 {
		c.errorf(m.File, n, "def %s(...) forwards to %s, whose type rugaroo does not know before typing bodies: forward to a constant or an ivar declared with `# @rbs @x: T`", m.Name, m.File.text(n.Receiver.GetLocation()))
	}
	return e.M
}

// forwardArgs rewrites call's `...` into m's parameters in Ruby's order:
// positional, *rest, posts, keywords, then the block.
func (c *Compiler) forwardArgs(m *Method, call parser.Node, lead, given int) {
	if _, zsuper := call.(*parser.ForwardingSuperNode); zsuper { // passes m's parameters and block itself
		return
	}
	var pos, posts, kws []parser.Node
	var rest parser.Node
	loc := call.GetLocation()
	var args0 *parser.ArgumentsNode
	switch n := call.(type) {
	case *parser.CallNode:
		args0 = n.Arguments
	case *parser.SuperNode:
		args0 = n.Arguments
	}
	pos = append(pos, args0.Arguments[:given]...) // `g(x, ...)`'s own x
	for _, p := range m.Params[lead:] {
		var a parser.Node = &parser.LocalVariableReadNode{Name: p.Name, Location: loc}
		switch {
		case p.KwRest:
			kws = append(kws, &parser.AssocSplatNode{Value: a, Location: loc})
		case p.Keyword:
			kws = append(kws, &parser.AssocNode{Key: &parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: p.Name}}, Value: a, Location: loc})
		case p.Rest:
			rest = &parser.SplatNode{Expression: a, Location: loc}
		case p.Post:
			posts = append(posts, a)
		default:
			pos = append(pos, a)
		}
	}
	args := pos
	if rest != nil {
		args = append(args, rest)
	}
	args = append(args, posts...)
	if len(kws) > 0 {
		args = append(args, &parser.KeywordHashNode{Elements: kws, Location: loc})
	}
	var blk parser.Node
	if m.Block != nil {
		blk = &parser.BlockArgumentNode{Expression: &parser.LocalVariableReadNode{Name: anonBlock, Location: loc}, Location: loc}
	}
	switch n := call.(type) {
	case *parser.CallNode:
		n.Arguments.Arguments = args
		if n.Block == nil {
			n.Block = blk
		}
	case *parser.SuperNode:
		n.Arguments.Arguments = args
		if n.Block == nil {
			n.Block = blk
		}
	}
}

// sameSource: a generated file that stands for the real one (an instance delegator made for its class, decision 410)
// resolves a copied default's constants as the real file does.
func sameSource(gen, real *File) bool {
	return gen != nil && real != nil && gen.synth && gen.path != "" && gen.path == real.path
}

// forwardsAsRest turns a gem's `def f(a, ...)` that forwards from more than one call (Faraday's RackBuilder#use) into
// `def f(a, *rest, **kw, &blk)` with each `...` passing the three on: no one target gives it a signature. So does one that
// forwards to what only its body's types tell (`self.class::Handler.new(...)`).
func (c *Compiler) forwardsAsRest(f *File, d *parser.DefNode) {
	if !isForwardAll(d) || !c.gemFile(f) {
		return
	}
	var calls []parser.Node
	anyNode(d.Body, func(n parser.Node) bool {
		if args := callArgsNode(n); args != nil && len(args.Arguments) > 0 {
			if _, ok := args.Arguments[len(args.Arguments)-1].(*parser.ForwardingArgumentsNode); ok {
				calls = append(calls, n)
			}
		}
		return false
	})
	// `def method_missing(name, ...) = known?(name) ? self[name] : super` forwards by a bare super alone, which passes the three (bindata)
	if len(calls) == 0 && (d.Name != "method_missing" || zsuperIn(d.Body) == nil) || len(calls) == 1 && !forwardsToExpr(calls[0]) {
		return
	}
	rest, kw, blk := "fwd_rest_", "fwd_kw_", "fwd_blk_"
	loc := d.Location
	d.Parameters.Rest = &parser.RestParameterNode{Location: loc, Name: &rest}
	d.Parameters.KeywordRest = &parser.KeywordRestParameterNode{Location: loc, Name: &kw}
	d.Parameters.Block = &parser.BlockParameterNode{Location: loc, Name: &blk}
	d.Locals = append(d.Locals, rest, kw, blk)
	for _, n := range calls {
		at := n.GetLocation()
		read := func(name string) parser.Node { return &parser.LocalVariableReadNode{Name: name, Location: at} }
		args := callArgsNode(n)
		args.Arguments = append(args.Arguments[:len(args.Arguments)-1], &parser.SplatNode{Expression: read(rest), Location: at},
			&parser.KeywordHashNode{Location: at, Elements: []parser.Node{&parser.AssocSplatNode{Value: read(kw), Location: at}}})
		pass := &parser.BlockArgumentNode{Expression: read(blk), Location: at}
		switch n := n.(type) {
		case *parser.CallNode:
			n.Block = pass
		case *parser.SuperNode:
			n.Block = pass
		}
	}
}

// forwardsToExpr reports `recv.g(...)` on a receiver forwardingOther cannot type before bodies are.
func forwardsToExpr(n parser.Node) bool {
	call, ok := n.(*parser.CallNode)
	if !ok {
		return false
	}
	switch r := call.Receiver.(type) {
	case *parser.ConstantPathNode:
		for p := parser.Node(r); ; {
			path, ok := p.(*parser.ConstantPathNode)
			if !ok {
				_, read := p.(*parser.ConstantReadNode)
				return p != nil && !read
			}
			p = path.Parent
		}
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode: // bindata's `obj_parent.__send__(symbol, ...)`, `@type.__send__(symbol, ...)`
		return true
	case *parser.CallNode:
		return true // `parent.recursively_eval(...)` too: a gem's reader has no declared type to forward by
	}
	return false
}

// callArgsNode is a call's or super's argument list, or nil.
func callArgsNode(n parser.Node) *parser.ArgumentsNode {
	switch n := n.(type) {
	case *parser.CallNode:
		return n.Arguments
	case *parser.SuperNode:
		return n.Arguments
	}
	return nil
}
