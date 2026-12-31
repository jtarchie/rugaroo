package compiler

import "github.com/rugaroo-ruby/go-ruby-prism/parser"

// endlessPass are the calls without a block that keep an endless receiver endless.
var endlessPass = map[string]bool{
	"each": true, "each_entry": true, "each_with_index": true, "each_slice": true, "each_cons": true, "with_index": true,
	"each_with_object": true, "with_object": true, "to_enum": true,
}

// calledName is the method a call goes to, where another of the same receiver answers it: an endless size's twin
// (sizeOf), and `Errno::ENOENT.exception("m")`, MRI's other name for an exception class's new (decision 638).
func (c *Compiler) calledName(f *File, recv Type, n parser.Node, name string) string {
	if tc, ok := recv.(TClass); ok && name == "exception" && tc.C.metaOf != nil && !tc.C.metaOf.IsModule && tc.C.metaOf.isSubclassOf(c.classes["Exception"]) && tc.C.lookup(name) == nil {
		return "new"
	}
	return c.sizeOf(f, recv, n, name)
}

// sizeOf is `n.size` where the source says n may never end (`xs.cycle`, `loop`, `1..`, Enumerator.produce): its size is
// then Float::INFINITY, which size's Integer cannot hold, so the call goes to a twin that answers untyped (decision 637).
// Any other size keeps its type.
func (c *Compiler) sizeOf(f *File, recv Type, n parser.Node, name string) string {
	call, ok := n.(*parser.CallNode)
	if !ok || name != "size" || call.Name != name || call.Receiver == nil || call.Arguments != nil || call.Block != nil || f == nil {
		return name
	}
	tc, ok := recv.(TClass)
	if !ok || tc.C.lookup("__size_endless") == nil || !f.endless(call.Receiver) {
		return name
	}
	return "__size_endless"
}

// endless reports a sequence that may have no end, by how its source builds it. A local counts by its one value.
func (f *File) endless(n parser.Node) bool {
	if f.endlessLocals == nil {
		f.endlessLocals = map[parser.Node]bool{}
		if f.Root != nil {
			for read := range localsHolding(f.Root, func(v parser.Node) bool { return endlessNode(v, nil) }) {
				f.endlessLocals[read] = true
			}
		}
	}
	return endlessNode(n, f.endlessLocals)
}

func endlessNode(n parser.Node, locals map[parser.Node]bool) bool {
	switch n := n.(type) {
	case *parser.LocalVariableReadNode:
		return locals[n]
	case *parser.ParenthesesNode:
		body, ok := n.Body.(*parser.StatementsNode)
		return ok && len(body.Body) == 1 && endlessNode(body.Body[0], locals)
	case *parser.RangeNode:
		return n.Right == nil || isInfinity(n.Right)
	case *parser.CallNode:
		args := callArgs(n)
		switch {
		case n.Name == "produce" && isTopConst(n.Receiver, "Enumerator"):
			return true
		case n.Name == "new" && isTopConst(n.Receiver, "Enumerator"):
			return len(args) == 1 && isInfinity(args[0])
		case n.Block != nil:
			return false
		case n.Name == "loop" && kernelRecv(n), n.Receiver != nil && (n.Name == "cycle" || n.Name == "step") && len(args) == 0:
			return true
		case n.Name == "step" && n.Receiver != nil && len(args) == 1: // `1.step(by: 2)`
			kw, ok := args[0].(*parser.KeywordHashNode)
			return ok && len(kw.Elements) == 1 || endlessNode(n.Receiver, locals)
		}
		return endlessPass[n.Name] && n.Receiver != nil && endlessNode(n.Receiver, locals)
	}
	return false
}

// isInfinity is the constant Float::INFINITY.
func isInfinity(n parser.Node) bool {
	p, ok := n.(*parser.ConstantPathNode)
	return ok && derefName(p.Name, "") == "INFINITY" && isTopConst(p.Parent, "Float")
}

// enumMakers are the core calls that answer an Enumerator without a block.
var enumMakers = map[string]bool{
	"each": true, "each_entry": true, "each_with_index": true, "each_slice": true, "each_cons": true, "with_index": true, "each_char": true,
	"each_line": true, "each_byte": true, "each_key": true, "each_value": true, "each_pair": true, "reverse_each": true, "each_index": true,
	"times": true, "upto": true, "downto": true, "cycle": true, "to_enum": true, "enum_for": true, "combination": true, "permutation": true,
	"repeated_combination": true, "repeated_permutation": true, "loop": true,
}

// chainMention reports a call that makes an Enumerator::Chain: `chain`, or `+` on what looks like an Enumerator. A `+`
// on one from elsewhere (a method's result, a parameter) is not seen, and does not compile.
func (f *File) chainMention(n *parser.CallNode) bool {
	if n.Name == "chain" {
		return n.Receiver != nil
	}
	if n.Name != "+" || n.Receiver == nil {
		return false
	}
	if _, local := n.Receiver.(*parser.LocalVariableReadNode); local && f.enumLocals == nil {
		f.enumLocals = map[parser.Node]bool{}
		if f.Root != nil {
			f.enumLocals = localsHolding(f.Root, func(v parser.Node) bool { return makesEnum(v, nil) })
		}
	}
	return makesEnum(n.Receiver, f.enumLocals)
}

func makesEnum(n parser.Node, locals map[parser.Node]bool) bool {
	switch n := n.(type) {
	case *parser.LocalVariableReadNode:
		return locals[n]
	case *parser.ParenthesesNode:
		body, ok := n.Body.(*parser.StatementsNode)
		return ok && len(body.Body) == 1 && makesEnum(body.Body[0], locals)
	case *parser.CallNode:
		if n.Name == "+" && n.Receiver != nil { // `a.each + b.each + c`
			return makesEnum(n.Receiver, locals)
		}
		return n.Block == nil && enumMakers[n.Name] || isTopConst(n.Receiver, "Enumerator") && (n.Name == "new" || n.Name == "produce")
	}
	return false
}
