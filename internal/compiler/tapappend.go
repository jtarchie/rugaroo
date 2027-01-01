package compiler

import "github.com/rugaroo-ruby/go-ruby-prism/parser"

// tapAppends rewrites a gem's `prefix(i).tap { |s| s << item }` to `prefix(i).then { |s| s << item; s }`, the same value:
// a String is a value here, so the one tap answers would miss what its block appends (amazing_print; decisions 405, 665).
func tapAppends(root *parser.ProgramNode) {
	if root == nil {
		return
	}
	walkNode(root, func(n parser.Node) (bool, bool) {
		if call, ok := n.(*parser.CallNode); ok && call.Name == "tap" && len(callArgs(call)) == 0 {
			if param := appendedParam(call); param != "" {
				blk := call.Block.(*parser.BlockNode)          //nolint:forcetypeassert // appendedParam's
				body := blk.Body.(*parser.StatementsNode).Body //nolint:forcetypeassert // appendedParam's
				call.Name = "then"
				blk.Body = &parser.StatementsNode{Location: blk.Body.GetLocation(), Body: append(body[:len(body):len(body)], &parser.LocalVariableReadNode{Location: blk.ClosingLoc, Name: param})}
			}
		}
		return false, true
	})
}

// appendedParam is the one parameter of call's block when the block appends to it and only falls off its end, and what
// call is on is a new String or a call's answer. "" otherwise.
func appendedParam(call *parser.CallNode) string {
	switch r := call.Receiver.(type) {
	case *parser.StringNode, *parser.InterpolatedStringNode:
	case *parser.CallNode:
		if len(callArgs(r)) == 0 { // an attribute, perhaps: what it holds would miss the append
			return ""
		}
	default:
		return ""
	}
	blk, ok := call.Block.(*parser.BlockNode)
	if !ok {
		return ""
	}
	param := soleParam(blk)
	if _, sts := blk.Body.(*parser.StatementsNode); param == "" || !sts {
		return ""
	}
	appends := false
	if anyNode(blk.Body, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.NextNode, *parser.BreakNode, *parser.ReturnNode:
			return true
		case *parser.LocalVariableWriteNode:
			return n.Name == param
		case *parser.CallNode:
			appends = appends || strAppendFamily[n.Name] && isLocalRead(n.Receiver, param)
		}
		return false
	}) || !appends {
		return ""
	}
	return param
}
