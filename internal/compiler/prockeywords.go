package compiler

import (
	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// procKwName is the parameter a keyword-taking Proc literal gets its call's keywords in.
const procKwName = "__kw"

// lowerProcKeywords: a Proc literal with keywords that lowerProcParams left (its calls are not all in view: a constant, a Hash value, an
// argument) takes them as one last Hash, which is how a call on a Proc passes `k: v` (decision 624). Its body starts by checking the Hash's keys as MRI
// does and reading each keyword into its local. ponytail: one keyword must be required, with only required positionals beside them and no &b; the rest stay a compile error.
func (f *File) lowerProcKeywords() {
	anyNode(f.Root, func(n parser.Node) bool {
		ps := procLitParams(n)
		if ps == nil || len(ps.Keywords) == 0 && ps.KeywordRest == nil || ps.Block != nil || ps.Rest != nil || len(ps.Optionals) > 0 || len(ps.Posts) > 0 {
			return false
		}
		pro, required, ok := procKwPrologue(ps)
		if !ok || !required { // the Hash would be an optional parameter, which a Proc called with its own Go type does not have
			return false
		}
		var bp parser.Node // the list as written, for Proc#parameters
		switch x := n.(type) {
		case *parser.LambdaNode:
			bp = x.Parameters
		case *parser.CallNode:
			bp = x.Block.(*parser.BlockNode).Parameters //nolint:forcetypeassert // procLitParams
		}
		if list := asBlockParams(bp); list != nil {
			orig, was := *list, *ps
			orig.Parameters = &was
			if f.procArgsOrig == nil {
				f.procArgsOrig = map[*parser.BlockParametersNode]*parser.BlockParametersNode{}
			}
			f.procArgsOrig[list] = &orig
		}
		ps.Requireds = append(ps.Requireds, &parser.RequiredParameterNode{Location: ps.Location, Name: procKwName})
		ps.Keywords, ps.KeywordRest = nil, nil
		switch x := n.(type) {
		case *parser.LambdaNode:
			x.Locals = append(x.Locals, procKwName)
			x.Body = withPrologue(x.Body, x.Location, pro)
		case *parser.CallNode:
			b := x.Block.(*parser.BlockNode)
			b.Locals = append(b.Locals, procKwName)
			b.Body = withPrologue(b.Body, b.Location, pro)
		}
		return false
	})
}

// procKwPrologue is the statements that check ps's keywords and read them from procKwName, and whether one is required.
func procKwPrologue(ps *parser.ParametersNode) (pro []parser.Node, required, ok bool) {
	loc := ps.Location
	call := func(at parser.Location, name string, args ...parser.Node) parser.Node {
		return &parser.CallNode{Location: at, Name: name, Receiver: &parser.LocalVariableReadNode{Location: at, Name: procKwName},
			Arguments: &parser.ArgumentsNode{Location: at, Arguments: args}}
	}
	sym := func(at parser.Location, name string) parser.Node {
		return &parser.SymbolNode{Location: at, Unescaped: parser.RubyString{Value: name}}
	}
	write := func(at parser.Location, name string, v parser.Node) {
		pro = append(pro, &parser.LocalVariableWriteNode{Location: at, Name: name, NameLoc: at, Value: v})
	}
	var req, opt []parser.Node
	for _, k := range ps.Keywords {
		switch v := k.(type) {
		case *parser.RequiredKeywordParameterNode:
			req = append(req, sym(v.Location, v.Name))
			write(v.Location, v.Name, call(v.Location, "fetch", sym(v.Location, v.Name)))
		case *parser.OptionalKeywordParameterNode:
			opt = append(opt, sym(v.Location, v.Name))
			body := func(n parser.Node) *parser.StatementsNode {
				return &parser.StatementsNode{Location: v.Location, Body: []parser.Node{n}}
			}
			write(v.Location, v.Name, &parser.IfNode{Location: v.Location, Predicate: call(v.Location, "key?", sym(v.Location, v.Name)),
				Statements: body(call(v.Location, "fetch", sym(v.Location, v.Name))),
				Subsequent: &parser.ElseNode{Location: v.Location, Statements: body(v.Value)}})
		default:
			return nil, false, false
		}
	}
	var known parser.Node = &parser.ArrayNode{Location: loc, Elements: opt}
	switch r := ps.KeywordRest.(type) {
	case nil:
	case *parser.KeywordRestParameterNode:
		known = &parser.NilNode{Location: loc}
		if r.Name != nil {
			write(r.Location, *r.Name, call(r.Location, "except", append(append([]parser.Node{}, req...), opt...)...))
		}
	default: // **nil
		return nil, false, false
	}
	check := call(loc, "__check_keywords", &parser.ArrayNode{Location: loc, Elements: req}, known)
	return append([]parser.Node{check}, pro...), len(req) > 0, true
}

// withPrologue is a block's body with pro run before it.
func withPrologue(body parser.Node, loc parser.Location, pro []parser.Node) parser.Node {
	switch b := body.(type) {
	case *parser.StatementsNode:
		b.Body = append(pro, b.Body...)
		return b
	case *parser.BeginNode: // a block with its own rescue or ensure: MRI's keyword errors are raised before it
		return &parser.StatementsNode{Location: loc, Body: append(pro, b)}
	}
	return &parser.StatementsNode{Location: loc, Body: append(pro, &parser.NilNode{Location: loc})}
}
