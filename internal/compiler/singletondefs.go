package compiler

import (
	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// lowerSingletonDefs gives a fresh object's `def x.m` its own anonymous class, which the closed world compiles (decision 364).
func lowerSingletonDefs(n parser.Node) {
	if n == nil {
		return
	}
	if st, ok := n.(*parser.StatementsNode); ok && st != nil {
		st.Body = singletonDefs(st.Body)
	}
	for _, ch := range n.CompactChildNodes() {
		lowerSingletonDefs(ch)
	}
}

// singletonDefs moves each `def x.m` after x's fresh `C.new` into that object's anonymous class.
func singletonDefs(body []parser.Node) []parser.Node {
	type fresh struct {
		call *parser.CallNode
		defs *parser.StatementsNode
	}
	live := map[string]*fresh{}
	for i, s := range body {
		if d, ok := s.(*parser.DefNode); ok && d.Receiver != nil {
			if fr := live[varName(d.Receiver)]; fr != nil && varName(d.Receiver) != "" {
				if fr.defs == nil {
					fr.defs = &parser.StatementsNode{Location: d.Location}
					blk := &parser.BlockNode{Location: d.Location, Body: fr.defs}
					super := fr.call.Receiver
					fr.call.Receiver = &parser.CallNode{Location: fr.call.Location, Receiver: &parser.ConstantReadNode{Location: super.GetLocation(), Name: "Class"},
						Name: "new", Arguments: &parser.ArgumentsNode{Location: super.GetLocation(), Arguments: []parser.Node{super}}, Block: blk}
				}
				d.Receiver = nil
				fr.defs.Body = append(fr.defs.Body, d)
				body[i] = &parser.SymbolNode{Location: d.Location, Unescaped: parser.RubyString{Value: d.Name}} // a def's value
				continue
			}
		}
		name, value := writeOf(s)
		if name == "" {
			continue
		}
		delete(live, name)
		if c, ok := value.(*parser.CallNode); ok && c.Name == "new" && c.Block == nil && isConstNode(c.Receiver) {
			live[name] = &fresh{call: c}
		}
	}
	return body
}

// varName is a local or ivar read's name, or "".
func varName(n parser.Node) string {
	switch r := n.(type) {
	case *parser.LocalVariableReadNode:
		return r.Name
	case *parser.InstanceVariableReadNode:
		return r.Name
	}
	return ""
}

// writeOf is a statement's plain local or ivar write: the name and value, or "".
func writeOf(n parser.Node) (string, parser.Node) {
	switch w := n.(type) {
	case *parser.LocalVariableWriteNode:
		return w.Name, w.Value
	case *parser.InstanceVariableWriteNode:
		return w.Name, w.Value
	}
	return "", nil
}

// lowerBlockParamWrites gives a def that reassigns its `&b` a local of its own for b, so `yield` keeps calling the block (decision 364).
func lowerBlockParamWrites(n parser.Node) {
	if n == nil {
		return
	}
	if d, ok := n.(*parser.DefNode); ok && d.Parameters != nil && d.Parameters.Block != nil && amperParam(d.Parameters).Name != nil && d.Body != nil {
		b := *amperParam(d.Parameters).Name
		if writesLocal(d.Body, b) {
			shadow := b + "_rugaroo"
			renameLocal(d.Body, b, shadow)
			d.Locals = append(d.Locals, shadow)
			init := &parser.LocalVariableWriteNode{Location: d.Body.GetLocation(), Name: shadow, NameLoc: d.Body.GetLocation(), Value: &parser.LocalVariableReadNode{Location: d.Body.GetLocation(), Name: b}}
			prependToBody(d, init)
		}
	}
	for _, ch := range n.CompactChildNodes() {
		lowerBlockParamWrites(ch)
	}
}

// omittedArg is the intrinsic that tells whether the caller left out positional parameter i.
const omittedArg = "__rugaroo_omitted"

// lowerDefaultWrites gives a parameter default that writes a local (`def set(option, value = (not_set = true))`, how a
// def tells an omitted argument from a given one) its value alone, and the body `not_set = value if <value was omitted>`
// first: the local is nil when the argument is given, as in MRI (decision 603).
func lowerDefaultWrites(n parser.Node) {
	if n == nil {
		return
	}
	if d, ok := n.(*parser.DefNode); ok && d.Parameters != nil && d.Body != nil {
		var init []parser.Node
		for i, p := range d.Parameters.Optionals {
			opt, ok := p.(*parser.OptionalParameterNode)
			if !ok {
				continue
			}
			if ret, v := returnDefault(opt.Value); ret != nil { // `opts = nil || (return self)`: the body's first statement, when the argument was left out
				loc := ret.Location
				opt.Value = &parser.ParenthesesNode{Location: loc, Body: &parser.StatementsNode{Location: loc, Body: []parser.Node{v}}} // not a literal: the callee counts its arguments
				init = append(init, &parser.IfNode{Location: loc, Predicate: omittedCall(loc, len(d.Parameters.Requireds)+i),
					Statements: &parser.StatementsNode{Location: loc, Body: []parser.Node{ret}}})
				continue
			}
			paren, ok := opt.Value.(*parser.ParenthesesNode)
			if !ok {
				continue
			}
			st, ok := paren.Body.(*parser.StatementsNode)
			if !ok || len(st.Body) == 0 {
				continue
			}
			omitted := func(w *parser.LocalVariableWriteNode, v parser.Node) parser.Node { // `w = v if <the argument was left out>`
				loc := w.Location
				return &parser.LocalVariableWriteNode{Location: loc, Name: w.Name, NameLoc: w.NameLoc, Value: &parser.IfNode{Location: loc, Predicate: omittedCall(loc, len(d.Parameters.Requireds)+i),
					Statements: &parser.StatementsNode{Location: loc, Body: []parser.Node{v}}}}
			}
			for len(st.Body) > 1 { // `opts = (positional = false; OPTS)`: a flag, then the value
				w, ok := st.Body[0].(*parser.LocalVariableWriteNode)
				if !ok || !literalDefault(w.Value) {
					break
				}
				init, st.Body = append(init, omitted(w, w.Value)), st.Body[1:]
			}
			if w, ok := st.Body[0].(*parser.LocalVariableWriteNode); ok && len(st.Body) == 1 {
				st.Body[0] = w.Value
				init = append(init, omitted(w, &parser.LocalVariableReadNode{Location: w.Location, Name: opt.Name}))
			}
		}
		if len(init) > 0 {
			prependToBody(d, init...)
		}
	}
	for _, ch := range n.CompactChildNodes() {
		lowerDefaultWrites(ch)
	}
}

// omittedCall asks whether the call left out argument i.
func omittedCall(loc parser.Location, i int) parser.Node {
	return &parser.CallNode{Location: loc, Name: omittedArg, Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{
		&parser.IntegerNode{Location: loc, Value: int64(i)}}}}
}

// returnDefault is the return a parameter default always runs, `(return v)` or `nil || (return v)`, and the value left
// in its place; nil when the default is another.
func returnDefault(n parser.Node) (*parser.ReturnNode, parser.Node) {
	if or, ok := n.(*parser.OrNode); ok {
		switch or.Left.(type) {
		case *parser.NilNode, *parser.FalseNode:
			ret, _ := returnDefault(or.Right)
			return ret, or.Left
		}
		return nil, nil
	}
	if paren, ok := n.(*parser.ParenthesesNode); ok {
		if st, ok := paren.Body.(*parser.StatementsNode); ok && len(st.Body) == 1 {
			n = st.Body[0]
		}
	}
	if ret, ok := n.(*parser.ReturnNode); ok {
		return ret, &parser.NilNode{Location: ret.Location}
	}
	return nil, nil
}

// prependToBody puts init before d's first statement.
func prependToBody(d *parser.DefNode, init ...parser.Node) {
	switch body := d.Body.(type) {
	case *parser.StatementsNode:
		body.Body = append(init, body.Body...)
	case *parser.BeginNode:
		if body.Statements != nil {
			body.Statements.Body = append(init, body.Statements.Body...)
		}
	}
}

// lowerEmbeddedVars spells an interpolated `#$1` or `#@x` as the `#{$1}` it is.
func lowerEmbeddedVars(n parser.Node) {
	if n == nil {
		return
	}
	var parts []parser.Node
	switch n := n.(type) {
	case *parser.InterpolatedStringNode:
		parts = n.Parts
	case *parser.InterpolatedSymbolNode:
		parts = n.Parts
	case *parser.InterpolatedXStringNode:
		parts = n.Parts
	case *parser.InterpolatedRegularExpressionNode:
		parts = n.Parts
	}
	for i, p := range parts {
		if v, ok := p.(*parser.EmbeddedVariableNode); ok {
			parts[i] = &parser.EmbeddedStatementsNode{Location: v.Location, OpeningLoc: v.OperatorLoc, ClosingLoc: v.OperatorLoc,
				Statements: &parser.StatementsNode{Location: v.Location, Body: []parser.Node{v.Variable}}}
		}
	}
	for _, ch := range n.CompactChildNodes() {
		lowerEmbeddedVars(ch)
	}
}

// freshBangs are the bang methods whose value, on an object nothing else holds, is the plain method's.
var freshBangs = map[string]string{"slice!": "slice", "map!": "map", "collect!": "collect"}

// freshCalls answer a new Array or String each time.
var freshCalls = setOf("dup", "split", "map", "collect", "select", "reject", "keys", "values", "sort", "sort_by", "caller", "chars", "bytes", "lines", "scan")

// lowerFreshBangs spells a bang method on a new object, whose change nothing else can see, as the plain one
// (`secret.dup.force_encoding(enc).slice!(0, 32)`, `caller(1).map! { }`), which an immutable String has and which may
// answer another element type (decision 603).
func lowerFreshBangs(n parser.Node) {
	if n == nil {
		return
	}
	if call, ok := n.(*parser.CallNode); ok && freshBangs[call.Name] != "" && isFresh(call.Receiver) && (call.Block != nil || call.Arguments != nil) {
		call.Name = freshBangs[call.Name]
	}
	for _, ch := range n.CompactChildNodes() {
		lowerFreshBangs(ch)
	}
}

func isFresh(n parser.Node) bool {
	call, ok := n.(*parser.CallNode)
	return ok && (freshCalls[call.Name] || call.Name == "force_encoding" && isFresh(call.Receiver))
}
