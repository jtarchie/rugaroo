package compiler

import (
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// evaledSelf is the self a gem method's &block runs with, when all the method does with it is run it on one object
// (decision 654): `instance_eval(&block)` on self, now or later through an instance variable (`@blk = blk`), or passing
// it to `new` or to another method of self that does. It is nil when a use says otherwise, or none says.
func (c *Compiler) evaledSelf(m *Method, seen map[*Method]bool) Type {
	name := blockName(m)
	if seen[m] || name == "" || m.Kind != kindDef || m.Node.Body == nil || m.Owner == nil || m.Owner.IsModule || m.Owner.universal || len(m.Owner.TypeParams) > 0 || !c.gemFile(m.File) {
		return nil
	}
	seen[m] = true
	uses := &blockUses{yields: true, is: func(n parser.Node) bool {
		lr, ok := n.(*parser.LocalVariableReadNode)
		return ok && lr.Name == name
	}}
	uses.scan(m.Node.Body)
	for _, iv := range uses.stored {
		if !c.ivarOnlyEvaled(m, iv) {
			return nil
		}
		uses.evaled = true
	}
	if uses.other {
		return nil
	}
	var self Type
	if uses.evaled {
		self = c.resolveType(rbs.Self{}, typeScope{class: m.Owner, lex: m.Scope, srcPos: srcPos{m.File, m.Line}})
		if m.Name == "initialize" { // `new` passes the block before a subclass's own type is known to it
			self = TClass{C: m.Owner}
		}
	}
	for _, to := range uses.passed {
		t := c.passedSelf(m, to, seen)
		if t == nil || self != nil && !sameType(self, t) {
			return nil
		}
		self = t
	}
	return self
}

// passedSelf is evaledSelf of the method of self that m passes its block to by the name to.
func (c *Compiler) passedSelf(m *Method, to string, seen map[*Method]bool) Type {
	cls := m.Owner
	if to == "new" && cls.metaOf != nil {
		cls, to = cls.metaOf, "initialize"
	}
	e := cls.lookup(to)
	if e == nil || e.M.Owner != cls { // an inherited one's self is its own class's
		return nil
	}
	if e.M.Block != nil && e.M.Block.Self != nil {
		return e.M.Block.Self
	}
	return c.evaledSelf(e.M, seen)
}

// ivarOnlyEvaled reports that nothing but m writes the instance variable iv it keeps its block in, and that its class
// and the subclasses only run it on self.
func (c *Compiler) ivarOnlyEvaled(m *Method, iv string) bool {
	uses, writes := &blockUses{is: func(n parser.Node) bool {
		r, ok := n.(*parser.InstanceVariableReadNode)
		return ok && r.Name == iv
	}}, 0
	for _, o := range methodsBelow(m.Owner) {
		if o.Name == iv[1:] || o.Name == iv[1:]+"=" { // an accessor hands it out
			return false
		}
		if o.Node == nil || o.Node.Body == nil {
			continue
		}
		uses.scan(o.Node.Body)
		anyNode(o.Node.Body, func(n parser.Node) bool {
			switch n := n.(type) {
			case *parser.InstanceVariableWriteNode:
				if n.Name == iv {
					writes++
				}
			case *parser.InstanceVariableOrWriteNode:
				uses.other = uses.other || n.Name == iv
			case *parser.InstanceVariableAndWriteNode:
				uses.other = uses.other || n.Name == iv
			case *parser.InstanceVariableTargetNode:
				uses.other = uses.other || n.Name == iv
			}
			return false
		})
	}
	return writes == 1 && uses.evaled && !uses.other && len(uses.stored) == 0 && len(uses.passed) == 0
}

// methodsBelow is the methods cls and its subclasses define.
func methodsBelow(cls *Class) []*Method {
	out := slices.Clone(cls.MethodList)
	for _, sub := range cls.Subclasses {
		out = append(out, methodsBelow(sub)...)
	}
	return out
}

// blockUses sorts what a body does with a block, which `is` recognizes.
type blockUses struct {
	is     func(parser.Node) bool
	yields bool     // it is the method's own block, which `yield` calls
	evaled bool     // `instance_eval(&b)`, `instance_exec(*args, &b)` on self
	stored []string // `@x = b`
	passed []string // `name(&b)` on self
	other  bool     // any other use
}

func (u *blockUses) scan(body parser.Node) {
	known := map[parser.Node]bool{}
	anyNode(body, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.YieldNode:
			u.other = u.other || u.yields
		case *parser.CallNode:
			ba, ok := n.Block.(*parser.BlockArgumentNode)
			if !ok || !u.is(ba.Expression) || n.Receiver != nil && !isSelf(n.Receiver) {
				break
			}
			known[ba.Expression] = true
			if n.Name == "instance_eval" || n.Name == "instance_exec" {
				u.evaled = true
			} else {
				u.passed = append(u.passed, n.Name)
			}
		case *parser.InstanceVariableWriteNode:
			if u.is(n.Value) {
				known[n.Value] = true
				u.stored = append(u.stored, n.Name)
			}
		case *parser.IfNode:
			known[n.Predicate] = true
		case *parser.UnlessNode:
			known[n.Predicate] = true
		default:
			if u.is(n) && !known[n] {
				u.other = true
			}
		}
		return false
	})
}

// instanceBlocks signs the blocks a gem's class method turns into instance methods (`define_method(name, &block)`,
// itself or in a class method it hands them to) as Sinatra's `get` has them: any values, an instance as self (decision 655).
func (c *Compiler) instanceBlocks(m *Method, sig *rbs.MethodType) {
	if m.Node == nil || m.Node.Parameters == nil || m.Owner == nil || m.Owner.metaOf == nil || !c.gemFile(m.File) {
		return
	}
	block := rbs.Block{Params: []rbs.Param{{Type: rbs.Untyped{}, Kind: rbs.ParamRest}}, Return: rbs.Untyped{}, Optional: true, Self: rbs.Instance{}}
	if name := blockName(m); name != "" && c.becomesMethod(m, name, map[string]bool{}) {
		sig.Block = &block
	}
	for i, p := range m.Node.Parameters.Requireds { // first in the signature too, which names none of them
		r, ok := p.(*parser.RequiredParameterNode)
		if ok && i < len(sig.Params) && c.becomesMethod(m, r.Name, map[string]bool{}) {
			sig.Params[i].Type = rbs.Optional{Elem: rbs.Proc{Params: []rbs.Type{rbs.Untyped{}}, Ret: rbs.Untyped{}, Self: rbs.Instance{}, Rest: true}}
			delete(m.pendingIdx, i)
		}
	}
}

// becomesMethod reports that class method m makes an instance method of its parameter name.
func (c *Compiler) becomesMethod(m *Method, name string, seen map[string]bool) bool {
	key := m.GoName + " " + m.Name + " " + name
	if seen[key] || m.Node == nil || m.Node.Body == nil || m.Owner.metaOf == nil || !c.gemFile(m.File) {
		return false
	}
	seen[key] = true
	is := func(n parser.Node) bool {
		lr, ok := n.(*parser.LocalVariableReadNode)
		return ok && lr.Name == name
	}
	found := false
	walkNode(m.Node.Body, func(n parser.Node) (bool, bool) {
		call, ok := n.(*parser.CallNode)
		if !ok {
			return false, true
		}
		if selfEvals[call.Name] {
			return false, false // another self defines it
		}
		if call.Receiver != nil && !isSelf(call.Receiver) {
			return false, true
		}
		ba, _ := call.Block.(*parser.BlockArgumentNode)
		asBlock := ba != nil && is(ba.Expression)
		if call.Name == "define_method" || call.Name == "__rugaroo_unbound_block" { // the second is generate_method's define_method, instance_method and remove_method as one
			found = found || asBlock
			return found, true
		}
		e := m.Owner.lookup(call.Name)
		if e == nil || e.M.Node == nil || e.M.Node.Parameters == nil || e.M.Owner == nil {
			return false, true
		}
		if asBlock {
			if to := blockName(e.M); to != "" {
				found = found || c.becomesMethod(e.M, to, seen)
			}
		}
		for i, a := range callArgs(call) {
			if is(a) && i < len(e.M.Node.Parameters.Requireds) {
				if p, ok := e.M.Node.Parameters.Requireds[i].(*parser.RequiredParameterNode); ok {
					found = found || c.becomesMethod(e.M, p.Name, seen)
				}
			}
		}
		return found, true
	})
	return found
}
