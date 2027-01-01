package compiler

import (
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// noteReboundLambdas marks each lambda a class body hands to a DSL call (bindata's `uint16 :len, value: -> { name.length }`)
// when a gem of the program runs a stored Proc on another object (`instance_exec(&val)`): its receiverless calls go to the
// object that runs it, known only then, or to the class when it is called plainly (decision 664).
func (c *Compiler) noteReboundLambdas() {
	if !c.gemRebindsProc() {
		return
	}
	for _, f := range c.parsed {
		if f.isPrelude() {
			continue
		}
		anyNode(f.Root, func(n parser.Node) bool {
			switch n := n.(type) {
			case *parser.ClassNode:
				c.markDSLLambdas(n.Body)
			case *parser.ModuleNode:
				c.markDSLLambdas(n.Body)
			}
			return false
		})
	}
}

// gemRebindsProc reports a gem's `instance_exec(&x)` or `instance_eval(&x)` of a local that is not the method's own block.
func (c *Compiler) gemRebindsProc() bool {
	for _, f := range c.parsed {
		if f.isPrelude() || !c.gemFile(f) {
			continue
		}
		if anyNode(f.Root, func(n parser.Node) bool {
			d, ok := n.(*parser.DefNode)
			return ok && d.Body != nil && anyNode(d.Body, func(x parser.Node) bool {
				call, ok := x.(*parser.CallNode)
				if !ok || call.Name != "instance_exec" && call.Name != "instance_eval" {
					return false
				}
				ba, ok := call.Block.(*parser.BlockArgumentNode)
				if !ok {
					return false
				}
				lv, ok := ba.Expression.(*parser.LocalVariableReadNode)
				return ok && (d.Parameters == nil || d.Parameters.Block == nil || amperParam(d.Parameters).Name == nil || *amperParam(d.Parameters).Name != lv.Name)
			})
		}) {
			return true
		}
	}
	return false
}

// markDSLLambdas marks the lambdas in the arguments of the receiverless calls that stand in a class body.
func (c *Compiler) markDSLLambdas(body parser.Node) {
	stmts, ok := body.(*parser.StatementsNode)
	if !ok {
		return
	}
	for _, st := range stmts.Body {
		call, ok := st.(*parser.CallNode)
		if !ok || call.Receiver != nil || call.Name == "define_method" || call.Name == "define_singleton_method" {
			continue
		}
		for _, a := range callArgs(call) {
			vals := []parser.Node{a}
			if kw, ok := a.(*parser.KeywordHashNode); ok {
				vals = nil
				for _, e := range kw.Elements {
					if as, ok := e.(*parser.AssocNode); ok {
						vals = append(vals, as.Value)
					}
				}
			}
			for _, v := range vals {
				if l, ok := v.(*parser.LambdaNode); ok && callsSelf(l.Body) {
					if c.reboundProcs == nil {
						c.reboundProcs = map[parser.Node]bool{}
					}
					c.reboundProcs[l] = true
				}
			}
		}
	}
}

// callsSelf reports a receiverless call or self in body, and nothing whose meaning is tied to the class it stands in.
func callsSelf(body parser.Node) bool {
	if body == nil {
		return false
	}
	calls := false
	tied := anyNode(body, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.SelfNode:
			calls = true
		case *parser.CallNode:
			calls = calls || n.Receiver == nil && !slices.Contains([]string{"lambda", "proc", "raise", "puts"}, n.Name)
		case *parser.InstanceVariableReadNode, *parser.InstanceVariableWriteNode, *parser.SuperNode, *parser.ForwardingSuperNode, *parser.YieldNode:
			return true
		}
		return false
	})
	return calls && !tied
}
