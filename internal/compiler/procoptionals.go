package compiler

import (
	"go/ast"
	"go/token"
	"reflect"
	"slices"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// noteOptional records the If that gives a block's optional parameter name its default.
func (f *File) noteOptional(n *parser.IfNode, name string) {
	if f.optDefaults == nil {
		f.optDefaults = map[*parser.IfNode]string{}
	}
	f.optDefaults[n] = name
}

// noteOptional records, for an optional block parameter bound to a value of type t, the test that no value was given.
// Only a type that holds nil needs it: any other value is nil only when it is missing.
func (f *fctx) noteOptional(p blockParam, t Type, missing ast.Expr) {
	if !p.Opt {
		return
	}
	if f.optMissing == nil {
		f.optMissing = map[string]ast.Expr{}
	}
	delete(f.optMissing, p.Name)
	if isAny(t) || isOpt(t) || isNil(t) {
		f.optMissing[p.Name] = missing
	}
}

// noteYielded is noteOptional for a parameter each yield gives a value; a Proc's call passes nil for a missing one.
func (f *fctx) noteYielded(n parser.Node, p blockParam, t Type) {
	if !isProcCall(n) && !isLambdaCall(n) {
		f.noteOptional(p, t, ast.NewIdent("false"))
	}
}

// pastEnd is `i >= len(xs)`.
func pastEnd(xs ast.Expr, i int) ast.Expr {
	return &ast.BinaryExpr{X: goCall("len", "", xs), Op: token.LEQ, Y: intLit(strconv.Itoa(i))}
}

// optionalGiven emits a block parameter's default where the binding knows whether a value was given: `|a, b = 3|` over
// [1, nil] keeps the nil (decision 641).
func (f *fctx) optionalGiven(n parser.Node) bool {
	i, isIf := n.(*parser.IfNode)
	name, ok := f.f.optDefaults[i]
	if !isIf || !ok {
		return false
	}
	missing, ok := f.optMissing[name]
	if !ok {
		return false
	}
	delete(f.optMissing, name)
	if id, ok := missing.(*ast.Ident); ok && id.Name == "false" {
		return true
	}
	f.openIf(nil, missing)
	f.indent++
	f.genStmts(i.Statements, tail{})
	f.indent--
	f.closeBlock()
	return true
}

// lowerProcOptionals gives each proc or lambda literal with an optional parameter one rest and MRI's split of it
// (lowerProcArgs), so its calls may leave the argument out and pass nil for it (decision 641). A proc keeps its typed
// parameters where that cannot tell: one held by a local whose every use is a call with literal values.
func (f *File) lowerProcOptionals() {
	keep := map[parser.Node]bool{}
	frame := func(body parser.Node) { optionalProcsKept(body, keep) }
	frame(f.Root.Statements)
	walkFrames(f.Root.Statements, frame)
	anyNode(f.Root, func(n parser.Node) bool {
		ps := procLitParams(n)
		if ps == nil || keep[n] || len(ps.Optionals) == 0 && (len(ps.Posts) == 0 || !isLambdaCall(n)) {
			return false
		}
		switch x := n.(type) {
		case *parser.LambdaNode:
			b := &parser.BlockNode{Location: x.Location, Parameters: x.Parameters, Body: x.Body, Locals: x.Locals}
			if f.lowerArgList(b, true) {
				x.Parameters, x.Body, x.Locals = b.Parameters, b.Body, b.Locals
			}
		case *parser.CallNode:
			f.lowerArgList(x.Block.(*parser.BlockNode), x.Name == "lambda") //nolint:forcetypeassert // procLitParams
		}
		return false
	})
}

// optionalProcsKept adds the procs of one frame whose optional parameters are nil only when missing: the value of a local
// written once, which only calls read, each passing Numbers, Strings, Symbols or true and false.
func optionalProcsKept(body parser.Node, keep map[parser.Node]bool) {
	if body == nil || reflect.ValueOf(body).IsNil() {
		return
	}
	held := map[string]parser.Node{}
	bad := map[string]bool{}
	frameNodes(body, func(n, parent parser.Node, _ int) {
		switch x := n.(type) {
		case *parser.LocalVariableWriteNode:
			if ps := procLitParams(x.Value); ps == nil || len(ps.Optionals) == 0 || isLambdaCall(x.Value) || held[x.Name] != nil {
				bad[x.Name] = true
			}
			held[x.Name] = x.Value
		case *parser.LocalVariableReadNode:
			c, ok := parent.(*parser.CallNode)
			if !ok || c.Receiver != n || c.Block != nil || !procRunNames[c.Name] || len(callArgs(c)) == 0 || slices.ContainsFunc(callArgs(c), func(a parser.Node) bool { return !scalarLiteral(a) }) {
				bad[x.Name] = true
			}
		default:
			if name := writtenLocal(n); name != "" {
				bad[name] = true
			}
		}
	})
	for name, v := range held {
		if !bad[name] {
			keep[v] = true
		}
	}
}

// scalarLiteral is a literal that is neither nil nor an Array.
func scalarLiteral(n parser.Node) bool {
	switch n.(type) {
	case *parser.IntegerNode, *parser.FloatNode, *parser.StringNode, *parser.InterpolatedStringNode, *parser.SymbolNode, *parser.TrueNode, *parser.FalseNode:
		return true
	}
	return false
}
