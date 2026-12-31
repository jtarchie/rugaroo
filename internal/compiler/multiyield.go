package compiler

import (
	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// multiYieldNames hand their block the values their receiver yields as they come, so after `each_with_index` a lone
// `|x|` is the element and `|*a|` is both. The others (select, sort_by, group_by, ...) pack them into one Array.
var multiYieldNames = map[string]bool{"map": true, "collect": true, "flat_map": true, "collect_concat": true, "filter_map": true,
	"any?": true, "all?": true, "none?": true, "one?": true, "count": true, "find_index": true, "take_while": true, "to_h": true, "uniq": true}

// eachReceivers are the core iterators whose blockless Enumerator's `each { }` is the iterator called with that block.
var eachReceivers = map[string]bool{"each_with_index": true, "each_pair": true, "each_slice": true, "each_cons": true, "each_entry": true,
	"each_char": true, "each_byte": true, "each_line": true, "each_key": true, "each_value": true, "each_index": true, "reverse_each": true,
	"times": true, "upto": true, "downto": true}

// lowerMultiYield gives the blocks of `xs.each_with_index.map { |x| }` the element MRI does: rugaroo's Enumerator holds
// the pair, so `|x|` becomes `|x, |` and `|*a|` takes the pair's own Array (decision 58). It also calls
// `xs.each_slice(2).each { }` as `xs.each_slice(2) { }`, which answers xs. A file that defines the iterator itself keeps
// its calls.
func lowerMultiYield(root parser.Node) {
	defs := map[string]bool{}
	var calls []*parser.CallNode
	walkNode(root, func(n parser.Node) (bool, bool) {
		switch v := n.(type) {
		case *parser.DefNode:
			defs[v.Name] = true
		case *parser.CallNode:
			if v.Block != nil && v.Receiver != nil {
				calls = append(calls, v)
			}
		}
		return false, true
	})
	for _, n := range calls {
		r, ok := n.Receiver.(*parser.CallNode)
		if !ok || r.Block != nil || defs[r.Name] {
			continue
		}
		if n.Name == "each" && n.Arguments == nil && r.Receiver != nil && eachReceivers[r.Name] && !n.IsSAFE_NAVIGATION() && !r.IsSAFE_NAVIGATION() {
			n.Name, n.Receiver, n.Arguments, n.MessageLoc = r.Name, r.Receiver, r.Arguments, r.MessageLoc
			continue
		}
		if !multiYieldCall(n) {
			continue
		}
		switch b := n.Block.(type) {
		case *parser.BlockNode:
			firstOfYield(b)
		case *parser.BlockArgumentNode:
			switch x := b.Expression.(type) {
			case *parser.CallNode:
				if pb, ok := x.Block.(*parser.BlockNode); ok && x.Name == "proc" && procLiteral(x) {
					firstOfYield(pb)
				}
			case *parser.SymbolNode:
				n.Block = symbolBlock(b, x.Unescaped.Value, 2)
			}
		}
	}
}

// multiYieldCall reports `xs.each_with_index.map` or `xs.each.with_index.map`, whose block is given two values.
func multiYieldCall(n *parser.CallNode) bool {
	r, ok := n.Receiver.(*parser.CallNode)
	if !ok || !multiYieldNames[n.Name] || n.Arguments != nil || r.Block != nil || r.Receiver == nil {
		return false
	}
	if r.Name == "with_index" {
		_, ok := r.Receiver.(*parser.CallNode)
		return ok && len(callArgs(r)) < 2
	}
	return r.Name == "each_with_index" && r.Arguments == nil
}

// firstOfYield rewrites b's lone parameter for a yield of several values.
func firstOfYield(b *parser.BlockNode) {
	loc := b.Location
	lone := func(name string) {
		b.Parameters = &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc,
			Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: name}}, Rest: &parser.ImplicitRestNode{Location: loc}}}
	}
	switch p := b.Parameters.(type) {
	case *parser.NumberedParametersNode:
		if p.Maximum == 1 {
			lone("_1")
		}
	case *parser.ItParametersNode:
		lone("it")
	case *parser.BlockParametersNode:
		ps := p.Parameters
		if ps == nil || len(ps.Optionals)+len(ps.Posts)+len(ps.Keywords) > 0 || ps.KeywordRest != nil || ps.Block != nil {
			return
		}
		rest, isRest := ps.Rest.(*parser.RestParameterNode)
		switch {
		case ps.Rest == nil && len(ps.Requireds) == 1:
			ps.Rest = &parser.ImplicitRestNode{Location: loc} // `|x|`, and `|(a, b)|` of the element itself
		case isRest && rest.Name != nil && len(ps.Requireds) == 0:
			name, pair := *rest.Name, "__rugaroo_pair"
			ps.Rest = nil
			ps.Requireds = []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: pair}}
			b.Locals = append(b.Locals, pair)
			w := &parser.LocalVariableWriteNode{Location: loc, Name: name, NameLoc: loc, Value: &parser.CallNode{Location: loc, Name: "to_a",
				Receiver: &parser.LocalVariableReadNode{Location: loc, Name: pair}}}
			prependStmt(b, w)
		}
	}
}

// prependStmt puts st first in b's body.
func prependStmt(b *parser.BlockNode, st parser.Node) {
	switch body := b.Body.(type) {
	case nil:
		b.Body = &parser.StatementsNode{Location: b.Location, Body: []parser.Node{st}}
	case *parser.StatementsNode:
		body.Body = append([]parser.Node{st}, body.Body...)
	case *parser.BeginNode:
		if body.Statements == nil {
			body.Statements = &parser.StatementsNode{Location: b.Location}
		}
		body.Statements.Body = append([]parser.Node{st}, body.Statements.Body...)
	}
}
