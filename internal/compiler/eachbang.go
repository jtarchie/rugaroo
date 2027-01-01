package compiler

import "github.com/rugaroo-ruby/go-ruby-prism/parser"

// eachBang is `words.each(&:capitalize!)` on an Array of Strings as `words.map!(&:capitalize)`: a String is a value here,
// so the edit each makes of its own copy would be lost (zeitwerk's `name.split("_").each(&:capitalize!).join`; decision
// 665). In the program's own code only an Array just made, whose Strings nothing else holds.
func (f *fctx) eachBang(n *parser.CallNode) *parser.CallNode {
	if n.Name != "each" || n.Receiver == nil || len(callArgs(n)) != 0 || f.f == nil || f.f.isPrelude() {
		return n
	}
	name := blockBang(n.Block)
	if name == "" || !f.lenient() && !f.freshContainer(n.Receiver) {
		return n
	}
	recv, ok := f.ownType(n.Receiver).(TClass)
	if !ok || recv.C.RubyName != "Array" || len(recv.Args) != 1 || !isClass(recv.Args[0], "String") {
		return n
	}
	call, loc := *n, n.Block.GetLocation()
	call.Name = "map!"
	call.Block = &parser.BlockArgumentNode{Location: loc, Expression: &parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: strBangPlain(name)}}}
	return &call
}

// blockBang is the in-place String edit, given nothing, that is all block does to its parameter: `&:strip!` or
// `{ |s| s.strip! }`. "" for any other block.
func blockBang(block parser.Node) string {
	name := ""
	switch b := block.(type) {
	case *parser.BlockArgumentNode:
		if sym, ok := b.Expression.(*parser.SymbolNode); ok {
			name, _ = symbolName(sym)
		}
	case *parser.BlockNode:
		call, ok := soleStmt(b.Body).(*parser.CallNode)
		if p := soleParam(b); ok && p != "" && isLocalRead(call.Receiver, p) && len(callArgs(call)) == 0 && call.Block == nil && !call.IsSAFE_NAVIGATION() {
			name = call.Name
		}
	}
	if strBangs[name] == "" || name == "bytesplice" {
		return ""
	}
	return name
}

// soleParam is the name of block's one plain parameter, "" when it takes anything else.
func soleParam(b *parser.BlockNode) string {
	bp, ok := b.Parameters.(*parser.BlockParametersNode)
	if !ok || bp.Parameters == nil || len(bp.Parameters.Requireds) != 1 || len(bp.Parameters.CompactChildNodes()) != 1 {
		return ""
	}
	p, ok := bp.Parameters.Requireds[0].(*parser.RequiredParameterNode)
	if !ok {
		return ""
	}
	return p.Name
}
