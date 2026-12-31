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

// enumPairs are the blockless iterators whose Enumerator gives its block two values.
var enumPairs = map[string]bool{"each_with_index": true, "with_index": true, "each_with_object": true, "with_object": true}

// lowerMultiYield gives the blocks of `xs.each_with_index.map { |x| }` the element MRI does: rugaroo's Enumerator holds
// the pair, so `|x|` becomes `|x, |` and `|*a|` takes the pair's own Array (decision 58). A local holding nothing but
// such Enumerators (`e = xs.each_with_index; e.map { |x| }`) is read as one. It also calls
// `xs.each_slice(2).each { }` as `xs.each_slice(2) { }`, which answers xs. A file that defines the iterator itself keeps
// its calls.
func lowerMultiYield(root parser.Node) {
	defs := map[string]bool{}
	var calls []*parser.CallNode
	enums := false
	walkNode(root, func(n parser.Node) (bool, bool) {
		switch v := n.(type) {
		case *parser.DefNode:
			defs[v.Name] = true
		case *parser.CallNode:
			if v.Block != nil && v.Receiver != nil {
				calls = append(calls, v)
			}
			enums = enums || v.Block == nil && enumPairs[v.Name]
		}
		return false, true
	})
	var pairs map[parser.Node]bool
	if enums {
		pairs = localsHolding(root, func(v parser.Node) bool { return isEnumPairs(v, defs) })
	}
	for _, n := range calls {
		if pairs[n.Receiver] && (multiYieldNames[n.Name] || n.Name == "each") && n.Arguments == nil {
			pairBlock(n)
			continue
		}
		r, ok := n.Receiver.(*parser.CallNode)
		if !ok || r.Block != nil || defs[r.Name] {
			continue
		}
		if n.Name == "each" && n.Arguments == nil && r.Receiver != nil && (eachReceivers[r.Name] || r.Name == "gsub" && len(callArgs(r)) == 1) && !n.IsSAFE_NAVIGATION() && !r.IsSAFE_NAVIGATION() {
			n.Name, n.Receiver, n.Arguments, n.MessageLoc = r.Name, r.Receiver, r.Arguments, r.MessageLoc
			continue
		}
		if multiYieldCall(n) {
			pairBlock(n)
		}
	}
}

// pairBlock rewrites the block of a call whose receiver yields two values.
func pairBlock(n *parser.CallNode) {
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

// localsHolding are the reads of locals every write of which stores a value is accepts: each local with the scope it
// lives in, as a block sees its method's locals, and a parameter of that name is a write of something else.
func localsHolding(root parser.Node, is func(value parser.Node) bool) map[parser.Node]bool {
	type local struct {
		scope *parser.Node
		name  string
	}
	type scope struct {
		at     *parser.Node
		parent *scope
	}
	holds := map[local]bool{} // absent: never written
	reads := map[parser.Node]local{}
	var walk func(n parser.Node, s *scope)
	walk = func(n parser.Node, s *scope) {
		if name, depth, write := localUse(n); name != "" {
			at := s
			for range depth {
				if at.parent == nil {
					break
				}
				at = at.parent
			}
			l := local{at.at, name}
			if !write {
				reads[n] = l
			} else {
				w, plain := n.(*parser.LocalVariableWriteNode)
				was, seen := holds[l]
				holds[l] = plain && is(w.Value) && (was || !seen)
			}
		}
		switch n := n.(type) {
		case *parser.DefNode, *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode, *parser.ProgramNode:
			s = &scope{at: new(parser.Node)}
		case *parser.BlockNode, *parser.LambdaNode, *parser.ForNode:
			if _, isFor := n.(*parser.ForNode); !isFor {
				s = &scope{at: new(parser.Node), parent: s}
			}
		}
		if p := paramName(n); p != "" {
			holds[local{s.at, p}] = false
		}
		for _, k := range n.CompactChildNodes() {
			walk(k, s)
		}
	}
	walk(root, &scope{at: new(parser.Node)})
	out := map[parser.Node]bool{}
	for n, l := range reads {
		if holds[l] {
			out[n] = true
		}
	}
	return out
}

// paramName is the name n declares as a parameter or a block-local, "" when it declares none.
func paramName(n parser.Node) string {
	switch n := n.(type) {
	case *parser.RequiredParameterNode:
		return n.Name
	case *parser.OptionalParameterNode:
		return n.Name
	case *parser.RequiredKeywordParameterNode:
		return n.Name
	case *parser.OptionalKeywordParameterNode:
		return n.Name
	case *parser.BlockLocalVariableNode:
		return n.Name
	case *parser.RestParameterNode:
		return derefName(n.Name, "")
	case *parser.KeywordRestParameterNode:
		return derefName(n.Name, "")
	case *parser.BlockParameterNode:
		return derefName(n.Name, "")
	}
	return ""
}

// isEnumPairs reports `xs.each_with_index`, `xs.each_char.with_index(1)`, `xs.each_with_object([])` without a block.
func isEnumPairs(n parser.Node, defs map[string]bool) bool {
	c, ok := n.(*parser.CallNode)
	return ok && c.Block == nil && c.Receiver != nil && enumPairs[c.Name] && !defs[c.Name] && !c.IsSAFE_NAVIGATION()
}

// multiYieldCall reports `xs.each_with_index.map` or `xs.each.with_index.map`, whose block is given two values.
func multiYieldCall(n *parser.CallNode) bool {
	r, ok := n.Receiver.(*parser.CallNode)
	if !ok || !multiYieldNames[n.Name] || n.Arguments != nil || r.Block != nil || r.Receiver == nil {
		return false
	}
	if r.Name == "with_index" {
		return len(callArgs(r)) < 2
	}
	return r.Name == "each_with_index" && r.Arguments == nil || (r.Name == "each_with_object" || r.Name == "with_object") && len(callArgs(r)) == 1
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
