package compiler

import (
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// lowerBlankModules is f's source with each `m = Module.new` given methods of its own right after it (faraday-retry's exception matcher)
//
//	m = Module.new
//	(class << m; self; end).class_eval do define_method(:===) { |e| list.include?(e.class) } end
//
// written as an instance of a hidden Module subclass holding the locals the blocks read, on the same lines (decision 624); nil when there is none.
func lowerBlankModules(f *File) []byte {
	var edits []textEdit
	anyNode(f.Root, func(n parser.Node) bool {
		d, ok := n.(*parser.DefNode)
		if !ok || d.Body == nil {
			return false
		}
		anyNode(d.Body, func(x parser.Node) bool {
			st, ok := x.(*parser.StatementsNode)
			if !ok {
				return false
			}
			for i := 0; i+1 < len(st.Body); i++ {
				edits = append(edits, blankModule(f, d, st.Body[i], st.Body[i+1])...)
			}
			return false
		})
		return false
	})
	if len(edits) == 0 {
		return nil
	}
	return []byte(editText(f, parser.Location{Length: len(f.Src)}, edits))
}

// blankModule is the two edits for first (`m = Module.new`) and second, which defines methods on m alone; nil for anything else.
func blankModule(f *File, d *parser.DefNode, first, second parser.Node) []textEdit {
	w, ok := first.(*parser.LocalVariableWriteNode)
	if !ok {
		return nil
	}
	call, isModule := anonClassCall(w.Value)
	if call == nil || !isModule || call.Block != nil || len(callArgs(call)) > 0 {
		return nil
	}
	defs := singletonDefsOf(second, w.Name)
	if len(defs) == 0 {
		return nil
	}
	var caps []string
	for _, def := range defs {
		for _, u := range dmUses(def.Block.(*parser.BlockNode)) {
			if u.write || u.name == w.Name {
				return nil
			}
			if !slices.Contains(caps, u.name) {
				caps = append(caps, u.name)
			}
		}
	}
	end := endOf(second)
	if anyNode(d.Body, func(x parser.Node) bool { // a captured local written later: the methods would see it
		return x.GetLocation().StartOffset > end && slices.Contains(caps, writtenLocal(x))
	}) {
		return nil
	}
	var b strings.Builder
	at := second.GetLocation().StartOffset
	pad := func(to int) { // the lines passed over
		b.WriteString(strings.Repeat("\n", strings.Count(string(f.Src[at:to]), "\n")))
		at = to
	}
	b.WriteString(w.Name + " = Class.new(Module) { ")
	if len(caps) > 0 {
		b.WriteString("def initialize(" + strings.Join(caps, ", ") + "); super(); ")
		for _, c := range caps {
			b.WriteString("@__" + c + " = " + c + "; ")
		}
		b.WriteString("end; ")
	}
	for _, def := range defs {
		blk := def.Block.(*parser.BlockNode)
		name, _ := symbolName(callArgs(def)[0])
		b.WriteString("def " + name)
		if bp, ok := blk.Parameters.(*parser.BlockParametersNode); ok && bp.Parameters != nil {
			b.WriteString("(" + f.text(bp.Parameters.Location) + ")")
		}
		b.WriteString("; ")
		for _, c := range caps {
			b.WriteString(c + " = @__" + c + "; ")
		}
		body := blk.Body.GetLocation()
		pad(body.StartOffset)
		b.WriteString(blockAsMethodBody(f, blk))
		at = body.StartOffset + body.Length
		b.WriteString("; end; ")
	}
	pad(end)
	b.WriteString("}.new(" + strings.Join(caps, ", ") + ")")
	loc := second.GetLocation()
	return []textEdit{{w.Location, "nil"}, {loc, b.String()}}
}

// singletonDefsOf is the `define_method(:name) { }` calls (or the one define_singleton_method) n makes on local m and nothing else, each with a
// literal name and a block with a plain parameter list and body.
func singletonDefsOf(n parser.Node, m string) []*parser.CallNode {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Receiver == nil {
		return nil
	}
	blk, ok := call.Block.(*parser.BlockNode)
	if !ok || blk.Body == nil {
		return nil
	}
	var defs []*parser.CallNode
	switch {
	case call.Name == "define_singleton_method" && isLocalRead(call.Receiver, m):
		defs = append(defs, call)
	case call.Name == "class_eval" && blk.Parameters == nil && len(callArgs(call)) == 0 && singletonOf(call.Receiver, m):
		st, ok := blk.Body.(*parser.StatementsNode)
		if !ok {
			return nil
		}
		for _, x := range st.Body {
			c, ok := x.(*parser.CallNode)
			if !ok || c.Name != "define_method" || c.Receiver != nil {
				return nil
			}
			defs = append(defs, c)
		}
	}
	for _, c := range defs {
		b, ok := c.Block.(*parser.BlockNode)
		if !ok || b.Body == nil || len(callArgs(c)) != 1 {
			return nil
		}
		if _, plain := b.Parameters.(*parser.BlockParametersNode); b.Parameters != nil && !plain {
			return nil
		}
		if _, ok := b.Body.(*parser.StatementsNode); !ok {
			return nil
		}
		if _, ok := symbolName(callArgs(c)[0]); !ok {
			return nil
		}
	}
	return defs
}

// singletonOf reports `m.singleton_class` or `(class << m; self; end)`.
func singletonOf(n parser.Node, m string) bool {
	switch n := n.(type) {
	case *parser.ParenthesesNode:
		st, ok := n.Body.(*parser.StatementsNode)
		return ok && len(st.Body) == 1 && singletonOf(st.Body[0], m)
	case *parser.CallNode:
		return n.Name == "singleton_class" && isLocalRead(n.Receiver, m)
	case *parser.SingletonClassNode:
		st, ok := n.Body.(*parser.StatementsNode)
		return ok && len(st.Body) == 1 && isSelfNode(st.Body[0]) && isLocalRead(n.Expression, m)
	}
	return false
}

// writtenLocal is the local x assigns, or "".
func writtenLocal(x parser.Node) string {
	switch w := x.(type) {
	case *parser.LocalVariableWriteNode:
		return w.Name
	case *parser.LocalVariableOperatorWriteNode:
		return w.Name
	case *parser.LocalVariableOrWriteNode:
		return w.Name
	case *parser.LocalVariableAndWriteNode:
		return w.Name
	case *parser.LocalVariableTargetNode:
		return w.Name
	}
	return ""
}
