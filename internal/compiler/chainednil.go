package compiler

import "github.com/rugaroo-ruby/go-ruby-prism/parser"

// splitNilChains rewrites `time = day = month = nil` to `time = (day = (month = nil; nil); nil)`: each local is given nil
// itself, not the value of the next one, whose type may be another (http-cookie's date parser, where day becomes an
// Integer and month a String; decision 665).
func splitNilChains(root *parser.ProgramNode) {
	if root == nil {
		return
	}
	walkNode(root, func(n parser.Node) (bool, bool) {
		if w, ok := n.(*parser.LocalVariableWriteNode); ok && endsNil(w.Value) {
			w.Value = nilChain(w.Value)
		}
		return false, true
	})
}

// endsNil reports a local's write, of nil at the end of its chain.
func endsNil(n parser.Node) bool {
	w, ok := n.(*parser.LocalVariableWriteNode)
	if !ok {
		return false
	}
	_, isNil := w.Value.(*parser.NilNode)
	return isNil || endsNil(w.Value)
}

func nilChain(n parser.Node) parser.Node {
	w, ok := n.(*parser.LocalVariableWriteNode)
	if !ok {
		return n
	}
	w.Value = nilChain(w.Value)
	loc := n.GetLocation()
	return &parser.ParenthesesNode{Location: loc, Body: &parser.StatementsNode{Location: loc, Body: []parser.Node{w, &parser.NilNode{Location: loc}}}}
}
