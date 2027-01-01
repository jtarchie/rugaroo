package compiler

import (
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// defMacro is a gem's class-body call on a def whose method only renames it or changes who may call it: zeitwerk's
// `internal def x`, whose body is `private name; mangled = "__#{name}"; alias_method mangled, name; public mangled`.
// The def and those calls, the name written in, are collected as the class body's own (decision 665).
func (c *Compiler) defMacro(f *File, cls *Class, n *parser.CallNode) ([]parser.Node, bool) {
	args := callArgs(n)
	if n.Receiver != nil || n.Block != nil || len(args) != 1 || !c.gemFile(f) {
		return nil, false
	}
	def, ok := args[0].(*parser.DefNode)
	if !ok || def.Receiver != nil {
		return nil, false
	}
	macro := c.extendedDef(cls, n.Name)
	if macro == nil || macro.Parameters == nil {
		return nil, false
	}
	body, ok := macro.Body.(*parser.StatementsNode)
	ps := macro.Parameters
	if !ok || len(ps.Requireds) != 1 || len(ps.Optionals)+len(ps.Posts)+len(ps.Keywords) > 0 || ps.Rest != nil || ps.Block != nil {
		return nil, false
	}
	p, ok := ps.Requireds[0].(*parser.RequiredParameterNode)
	if !ok {
		return nil, false
	}
	names := map[string]string{p.Name: def.Name} // the macro's locals, each a name
	out := []parser.Node{def}
	for _, st := range body.Body {
		switch st := st.(type) {
		case *parser.LocalVariableWriteNode:
			s, ok := nameText(st.Value, names)
			if !ok {
				return nil, false
			}
			names[st.Name] = s
		case *parser.CallNode:
			call, ok := macroNames(st, n.Location, names)
			if !ok {
				return nil, false
			}
			out = append(out, call)
			if call.Name == "alias_method" { // boot saw the alias too: made once, here
				if cls.macroAlias == nil {
					cls.macroAlias = map[string]bool{}
				}
				made, _ := symbolName(callArgs(call)[0])
				cls.macroAlias[made] = true
			}
		default:
			return nil, false
		}
	}
	return out, true
}

// extendedDef is the gem method a class-body call of name on cls runs: cls's own class method, or one of a module cls
// extends. nil when none is known.
func (c *Compiler) extendedDef(cls *Class, name string) *parser.DefNode {
	if d := c.singletonInChain(cls, name); d != nil {
		if c.gemFile(d.file) {
			return d.node
		}
		return nil
	}
	for i := len(cls.extends) - 1; i >= 0; i-- {
		r := cls.extends[i].ref
		if r.node == nil {
			continue
		}
		if mod, _ := c.lookupConst(r.file, r.node, r.scope); mod != nil {
			if m := mod.Methods[name]; m != nil && m.Node != nil && c.gemFile(m.File) {
				return m.Node
			}
		}
	}
	return nil
}

// nameText is n, a local, a literal or a String built of them, as the name it holds.
func nameText(n parser.Node, names map[string]string) (string, bool) {
	switch n := n.(type) {
	case *parser.LocalVariableReadNode:
		s, ok := names[n.Name]
		return s, ok
	case *parser.StringNode:
		return n.Unescaped.Value, true
	case *parser.SymbolNode:
		return symbolName(n)
	case *parser.InterpolatedStringNode:
		var b strings.Builder
		for _, part := range n.Parts {
			if e, ok := part.(*parser.EmbeddedStatementsNode); ok {
				if part = nil; e.Statements != nil {
					part = soleStmt(e.Statements)
				}
			}
			s, ok := nameText(part, names)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		}
		return b.String(), true
	}
	return "", false
}

// macroNames is st, `private name` or `alias_method new, name`, with each name written in, as a call at loc.
func macroNames(st *parser.CallNode, loc parser.Location, names map[string]string) (*parser.CallNode, bool) {
	switch st.Name {
	case "private", "public", "protected", "alias_method":
	default:
		return nil, false
	}
	args := callArgs(st)
	if st.Receiver != nil || st.Block != nil || len(args) == 0 {
		return nil, false
	}
	syms := make([]parser.Node, len(args))
	for i, a := range args {
		s, ok := nameText(a, names)
		if !ok {
			return nil, false
		}
		syms[i] = &parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: s}}
	}
	return &parser.CallNode{Location: loc, Name: st.Name, Arguments: &parser.ArgumentsNode{Location: loc, Arguments: syms}}, true
}

// cvarChain is a class body's `@@a = @@b = nil` as a write each, nil when n is another write or its value is an object
// the variables would share.
func cvarChain(n *parser.ClassVariableWriteNode) []parser.Node {
	in, ok := n.Value.(*parser.ClassVariableWriteNode)
	if !ok {
		return nil
	}
	end := in.Value
	for {
		w, ok := end.(*parser.ClassVariableWriteNode)
		if !ok {
			break
		}
		end = w.Value
	}
	switch end.(type) {
	case *parser.NilNode, *parser.TrueNode, *parser.FalseNode, *parser.IntegerNode, *parser.SymbolNode:
		own := *n
		own.Value = end
		return []parser.Node{in, &own}
	}
	return nil
}
