package compiler

import (
	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// onlyInterpolated reports whether body reads local name, and only as a whole `#{name}` interpolation or the receiver of
// a conversion every object answers (no other call on it, no write): what it holds needs only to_s.
func onlyInterpolated(body parser.Node, name string) bool {
	reads, ok := 0, true
	var walk func(parser.Node, bool)
	walk = func(n parser.Node, interp bool) {
		switch x := n.(type) {
		case nil, *parser.DefNode:
			return
		case *parser.LocalVariableReadNode:
			if x.Name == name && x.Depth == 0 {
				reads++
				ok = ok && interp
			}
			return
		case *parser.LocalVariableWriteNode:
			ok = ok && x.Name != name
		case *parser.LocalVariableOperatorWriteNode:
			ok = ok && x.Name != name
		case *parser.LocalVariableOrWriteNode:
			ok = ok && x.Name != name
		case *parser.LocalVariableAndWriteNode:
			ok = ok && x.Name != name
		case *parser.LocalVariableTargetNode:
			ok = ok && x.Name != name
		case *parser.EmbeddedStatementsNode:
			if x.Statements != nil && len(x.Statements.Body) == 1 {
				if r, isRead := x.Statements.Body[0].(*parser.LocalVariableReadNode); isRead {
					walk(r, true)
					return
				}
			}
		case *parser.CallNode: // `method.to_s` (liquid's Strainer.invokable?): what every object answers
			if r, isRead := x.Receiver.(*parser.LocalVariableReadNode); isRead && universalConversions[x.Name] && x.Block == nil {
				walk(r, true)
				for _, a := range callArgs(x) {
					walk(a, false)
				}
				return
			}
		}
		for _, ch := range n.CompactChildNodes() {
			walk(ch, false)
		}
	}
	walk(body, false)
	return ok && reads > 0
}

// universalConversions are calls every object answers the same way through Kernel, whatever its class.
var universalConversions = map[string]bool{"to_s": true, "inspect": true, "nil?": true, "==": true, "!=": true, "hash": true, "eql?": true, "equal?": true}

// typeTested reports whether body tests local name's class (`case obj when Float ... when String`, `obj.is_a?(X)`,
// `obj.respond_to?(:m)`): a parameter meant to take several classes (liquid's Utils.to_number, decision 331).
func typeTested(body parser.Node, name string) bool {
	isName := func(n parser.Node) bool {
		r, ok := n.(*parser.LocalVariableReadNode)
		return ok && r.Name == name && r.Depth == 0
	}
	return anyNode(body, func(n parser.Node) bool {
		switch x := n.(type) {
		case *parser.CaseNode:
			return isName(x.Predicate)
		case *parser.CallNode:
			return isName(x.Receiver) && (x.Name == "is_a?" || x.Name == "kind_of?" || x.Name == "instance_of?" || x.Name == "respond_to?")
		}
		return false
	})
}
