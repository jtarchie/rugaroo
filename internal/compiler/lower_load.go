package compiler

import (
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// lowerLoadStatements rewrites, in the statements a file and its class bodies run as they load, two forms that say in a
// roundabout way what a plain statement does (decision 613):
//
//	%w[date set].each { |f| require f }    is   require "date"; require "set"
//	(Failed = Class.new(Error)).name       is   Failed = Class.new(Error); Failed.name
//	m = Module.new { ... }; include m      is   include Module.new { ... }
func lowerLoadStatements(n parser.Node) {
	switch n := n.(type) {
	case *parser.ProgramNode:
		if n.Statements != nil {
			n.Statements.Body = lowerLoadList(n.Statements.Body, true)
		}
	case *parser.ModuleNode:
		lowerLoadBody(n.Body)
	case *parser.ClassNode:
		lowerLoadBody(n.Body)
	}
}

func lowerLoadBody(n parser.Node) {
	if st, ok := n.(*parser.StatementsNode); ok && st != nil {
		st.Body = lowerLoadList(st.Body, false)
	}
}

func lowerLoadList(in []parser.Node, top bool) []parser.Node {
	out := make([]parser.Node, 0, len(in))
	for i, st := range in {
		lowerLoadStatements(st)
		if w, ok := st.(*parser.LocalVariableWriteNode); ok && i+1 < len(in) && mixesInOnly(w, in[i+1:]) {
			mix := *in[i+1].(*parser.CallNode) //nolint:forcetypeassert // mixesInOnly matched it
			args := *mix.Arguments
			args.Arguments = []parser.Node{w.Value}
			mix.Arguments = &args
			in[i+1] = &mix
			continue
		}
		call, ok := st.(*parser.CallNode)
		if !ok {
			out = append(out, st)
			continue
		}
		if top {
			if reqs := eachRequire(call); reqs != nil {
				out = append(out, reqs...)
				continue
			}
		}
		if w := parenConstWrite(call.Receiver); w != nil {
			read := *call
			read.Receiver = &parser.ConstantReadNode{Location: w.NameLoc, Name: w.Name}
			out = append(out, w, &read)
			continue
		}
		out = append(out, st)
	}
	return out
}

// mixesInOnly reports a local that names a Module.new for the include, extend or prepend right after it and nothing else.
func mixesInOnly(w *parser.LocalVariableWriteNode, rest []parser.Node) bool {
	if made, isModule := anonClassCall(w.Value); made == nil || !isModule {
		return false
	}
	mix, ok := rest[0].(*parser.CallNode)
	if !ok || mix.Receiver != nil || mix.Block != nil || mix.Name != "include" && mix.Name != "extend" && mix.Name != "prepend" ||
		len(callArgs(mix)) != 1 || !isLocalRead(callArgs(mix)[0], w.Name) {
		return false
	}
	for _, st := range rest[1:] {
		if anyNode(st, func(n parser.Node) bool {
			switch n := n.(type) { // `m ||= x` reads it too
			case *parser.LocalVariableOrWriteNode:
				return n.Name == w.Name
			case *parser.LocalVariableAndWriteNode:
				return n.Name == w.Name
			case *parser.LocalVariableOperatorWriteNode:
				return n.Name == w.Name
			}
			return isLocalRead(n, w.Name)
		}) {
			return false
		}
	}
	return true
}

// parenConstWrite is the constant assignment that is all of a parenthesized expression, nil for anything else.
func parenConstWrite(n parser.Node) *parser.ConstantWriteNode {
	p, ok := n.(*parser.ParenthesesNode)
	if !ok {
		return nil
	}
	st, ok := p.Body.(*parser.StatementsNode)
	if !ok || st == nil || len(st.Body) != 1 {
		return nil
	}
	w, _ := st.Body[0].(*parser.ConstantWriteNode)
	return w
}

// eachRequire is the requires `[literal, ...].each { |f| require f }` runs, f alone or inside a String
// (`require_relative "adapters/#{f}"`); nil when the call is anything else.
func eachRequire(call *parser.CallNode) []parser.Node {
	names, ok := call.Receiver.(*parser.ArrayNode)
	blk, isBlock := call.Block.(*parser.BlockNode)
	if !ok || !isBlock || call.Name != "each" || call.Arguments != nil || len(names.Elements) == 0 {
		return nil
	}
	bp, ok := blk.Parameters.(*parser.BlockParametersNode)
	if !ok || bp.Parameters == nil || len(bp.Parameters.Requireds) != 1 || len(bp.Parameters.CompactChildNodes()) != 1 {
		return nil
	}
	p, ok := bp.Parameters.Requireds[0].(*parser.RequiredParameterNode)
	st, isStmts := blk.Body.(*parser.StatementsNode)
	if !ok || !isStmts || st == nil || len(st.Body) != 1 {
		return nil
	}
	req, ok := st.Body[0].(*parser.CallNode)
	if !ok || req.Receiver != nil || req.Block != nil || req.Name != "require" && req.Name != "require_relative" || len(callArgs(req)) != 1 {
		return nil
	}
	out := make([]parser.Node, 0, len(names.Elements))
	for _, e := range names.Elements {
		name, ok := e.(*parser.StringNode)
		if !ok {
			return nil
		}
		path, ok := textWith(callArgs(req)[0], p.Name, name.Unescaped.Value)
		if !ok {
			return nil
		}
		arg := *name
		arg.Unescaped.Value = path
		one, args := *req, *req.Arguments
		args.Arguments = []parser.Node{&arg}
		one.Arguments = &args
		out = append(out, &one)
	}
	return out
}

// textWith is the String n makes where local name holds val: the local itself, or a String interpolating only it.
func textWith(n parser.Node, name, val string) (string, bool) {
	if isLocalRead(n, name) {
		return val, true
	}
	str, ok := n.(*parser.InterpolatedStringNode)
	if !ok {
		return "", false
	}
	var b strings.Builder
	for _, part := range str.Parts {
		switch part := part.(type) {
		case *parser.StringNode:
			b.WriteString(part.Unescaped.Value)
		case *parser.EmbeddedStatementsNode:
			if part.Statements == nil || len(part.Statements.Body) != 1 || !isLocalRead(part.Statements.Body[0], name) {
				return "", false
			}
			b.WriteString(val)
		default:
			return "", false
		}
	}
	return b.String(), true
}
