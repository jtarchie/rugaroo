package compiler

import (
	"reflect"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// lowerShiftWrites writes `x <<= v` as the `x = x << v` it stands for, on a local, an ivar, and an attribute or an element
// of a plain receiver (#163): a String appended to in place is then followed as any `x << v` is (decision 543). `x <<= 8`, a shift
// of bits, stays.
func lowerShiftWrites(root parser.Node) {
	shiftChildren(reflect.ValueOf(root))
}

// shiftChildren lowers the nodes held in the fields of the node ptr points at.
func shiftChildren(ptr reflect.Value) {
	child := func(v reflect.Value) {
		if v.IsNil() {
			return
		}
		n, _ := v.Interface().(parser.Node)
		shiftChildren(reflect.ValueOf(n))
		if w := shiftWrite(n); w != nil {
			v.Set(reflect.ValueOf(w))
		}
	}
	for i := range ptr.Elem().NumField() {
		v := ptr.Elem().Field(i)
		switch {
		case !v.CanSet():
		case v.Type().Implements(nodeType_):
			child(v)
		case v.Kind() == reflect.Slice && v.Type().Elem().Implements(nodeType_):
			for j := range v.Len() {
				child(v.Index(j))
			}
		}
	}
}

// shiftWrite is `x <<= v` as `x = x << v`, nil for any other node.
func shiftWrite(n parser.Node) parser.Node {
	shift := func(op parser.Location, read, v parser.Node) parser.Node { // its Location is `<<= v`, which no other node has
		at := v.GetLocation()
		loc := parser.Location{StartOffset: op.StartOffset, Length: at.StartOffset + at.Length - op.StartOffset}
		return &parser.CallNode{Location: loc, Receiver: read, Name: "<<", MessageLoc: &op, Arguments: &parser.ArgumentsNode{Location: at, Arguments: []parser.Node{v}}}
	}
	bits := func(v parser.Node) bool { _, ok := v.(*parser.IntegerNode); return ok }
	switch n := n.(type) {
	case *parser.LocalVariableOperatorWriteNode:
		if n.BinaryOperator == "<<" && !bits(n.Value) {
			return &parser.LocalVariableWriteNode{Location: n.Location, Name: n.Name, Depth: n.Depth, NameLoc: n.NameLoc, OperatorLoc: n.BinaryOperatorLoc,
				Value: shift(n.BinaryOperatorLoc, &parser.LocalVariableReadNode{Location: n.NameLoc, Name: n.Name, Depth: n.Depth}, n.Value)}
		}
	case *parser.InstanceVariableOperatorWriteNode:
		if n.BinaryOperator == "<<" && !bits(n.Value) {
			return &parser.InstanceVariableWriteNode{Location: n.Location, Name: n.Name, NameLoc: n.NameLoc, OperatorLoc: n.BinaryOperatorLoc,
				Value: shift(n.BinaryOperatorLoc, &parser.InstanceVariableReadNode{Location: n.NameLoc, Name: n.Name}, n.Value)}
		}
	case *parser.CallOperatorWriteNode:
		if n.BinaryOperator != "<<" || bits(n.Value) || n.IsSAFE_NAVIGATION() {
			return nil
		}
		recv := func() parser.Node {
			return rewriteLocals(n.Receiver, noScope, func(x parser.Node) parser.Node { return x })
		}
		loc := n.Location
		switch n.Receiver.(type) {
		case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.SelfNode, *parser.ConstantReadNode:
			loc.Length = n.BinaryOperatorLoc.StartOffset - loc.StartOffset // `o.x `
			read := &parser.CallNode{Location: loc, Receiver: recv(), Name: n.ReadName, MessageLoc: n.MessageLoc}
			return &parser.CallNode{Location: n.Location, Receiver: recv(), Name: n.WriteName, MessageLoc: n.MessageLoc,
				Arguments: &parser.ArgumentsNode{Location: n.Value.GetLocation(), Arguments: []parser.Node{shift(n.BinaryOperatorLoc, read, n.Value)}}}
		}
	case *parser.IndexOperatorWriteNode:
		if n.BinaryOperator != "<<" || bits(n.Value) || n.IsSAFE_NAVIGATION() || n.Block != nil || n.Arguments == nil || len(n.Arguments.Arguments) != 1 || !plainKey(n.Arguments.Arguments[0]) {
			return nil
		}
		copied := func(x parser.Node) parser.Node {
			return rewriteLocals(x, noScope, func(x parser.Node) parser.Node { return x })
		}
		switch n.Receiver.(type) {
		case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.ConstantReadNode:
			key := n.Arguments.Arguments[0]
			loc := n.Location
			loc.Length = n.BinaryOperatorLoc.StartOffset - loc.StartOffset // `h[k] `
			read := &parser.CallNode{Location: loc, Receiver: copied(n.Receiver), Name: "[]", Arguments: &parser.ArgumentsNode{Location: key.GetLocation(), Arguments: []parser.Node{copied(key)}}}
			return &parser.CallNode{Location: n.Location, Receiver: copied(n.Receiver), Name: "[]=",
				Arguments: &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: []parser.Node{copied(key), shift(n.BinaryOperatorLoc, read, n.Value)}}}
		}
	}
	return nil
}

// plainKey: a key that reading twice reads alike.
func plainKey(n parser.Node) bool {
	switch n.(type) {
	case *parser.SymbolNode, *parser.StringNode, *parser.IntegerNode, *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode:
		return true
	}
	return false
}
