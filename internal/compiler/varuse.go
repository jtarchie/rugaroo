package compiler

import "github.com/rugaroo-ruby/go-ruby-prism/parser"

// Which variable a node itself reads or writes. Every pass that asks goes through these, so a write form one of them
// knows (`x &&= v`, a multiple assignment's target) is known to all.

// localRef is the name field of the local n reads or writes, nil when n does neither, and how many blocks out it
// lives. A target is a write from a multiple assignment, a for, a rescue, a pattern or a regexp's named group.
func localRef(n parser.Node) (name *string, depth uint32, write bool) {
	switch n := n.(type) {
	case *parser.LocalVariableReadNode:
		return &n.Name, n.Depth, false
	case *parser.LocalVariableWriteNode:
		return &n.Name, n.Depth, true
	case *parser.LocalVariableTargetNode:
		return &n.Name, n.Depth, true
	case *parser.LocalVariableOperatorWriteNode:
		return &n.Name, n.Depth, true
	case *parser.LocalVariableOrWriteNode:
		return &n.Name, n.Depth, true
	case *parser.LocalVariableAndWriteNode:
		return &n.Name, n.Depth, true
	}
	return nil, 0, false
}

// localUse is localRef with the name itself, "" when n is no local's.
func localUse(n parser.Node) (name string, depth uint32, write bool) {
	p, depth, write := localRef(n)
	if p == nil {
		return "", 0, false
	}
	return *p, depth, write
}

// writtenLocal is the local n assigns, or "".
func writtenLocal(n parser.Node) string {
	if name, _, write := localUse(n); write {
		return name
	}
	return ""
}

// ivarUse is the ivar n reads or writes, "" when it does neither.
func ivarUse(n parser.Node) (name string, write bool) {
	switch n := n.(type) {
	case *parser.InstanceVariableReadNode:
		return n.Name, false
	case *parser.InstanceVariableWriteNode:
		return n.Name, true
	case *parser.InstanceVariableTargetNode:
		return n.Name, true
	case *parser.InstanceVariableOperatorWriteNode:
		return n.Name, true
	case *parser.InstanceVariableOrWriteNode:
		return n.Name, true
	case *parser.InstanceVariableAndWriteNode:
		return n.Name, true
	}
	return "", false
}

// classVarUse is the @@x n reads or writes, "" when it does neither.
func classVarUse(n parser.Node) (name string, write bool) {
	switch n := n.(type) {
	case *parser.ClassVariableReadNode:
		return n.Name, false
	case *parser.ClassVariableWriteNode:
		return n.Name, true
	case *parser.ClassVariableTargetNode:
		return n.Name, true
	case *parser.ClassVariableOperatorWriteNode:
		return n.Name, true
	case *parser.ClassVariableOrWriteNode:
		return n.Name, true
	case *parser.ClassVariableAndWriteNode:
		return n.Name, true
	}
	return "", false
}

// globalUse is the $x n reads or writes, "" when it does neither.
func globalUse(n parser.Node) (name string, write bool) {
	switch n := n.(type) {
	case *parser.GlobalVariableReadNode:
		return n.Name, false
	case *parser.GlobalVariableWriteNode:
		return n.Name, true
	case *parser.GlobalVariableTargetNode:
		return n.Name, true
	case *parser.GlobalVariableOperatorWriteNode:
		return n.Name, true
	case *parser.GlobalVariableOrWriteNode:
		return n.Name, true
	case *parser.GlobalVariableAndWriteNode:
		return n.Name, true
	}
	return "", false
}

// writtenVar is the local, ivar, class variable or global n assigns, or "".
func writtenVar(n parser.Node) string {
	for _, use := range []func(parser.Node) (string, bool){ivarUse, classVarUse, globalUse} {
		if name, write := use(n); write {
			return name
		}
	}
	return writtenLocal(n)
}

// writesConst reports a node that assigns a constant, by name or by path.
func writesConst(n parser.Node) bool {
	switch n.(type) {
	case *parser.ConstantWriteNode, *parser.ConstantTargetNode, *parser.ConstantOperatorWriteNode, *parser.ConstantOrWriteNode, *parser.ConstantAndWriteNode,
		*parser.ConstantPathWriteNode, *parser.ConstantPathTargetNode, *parser.ConstantPathOperatorWriteNode, *parser.ConstantPathOrWriteNode, *parser.ConstantPathAndWriteNode:
		return true
	}
	return false
}
