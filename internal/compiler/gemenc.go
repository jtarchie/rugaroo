package compiler

import (
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// gemIvarEnc is the encoding of the String a gem's ivar holds, where every write of an ivar of that name in the program is
// nil or an `encode` to that one: parser slices `@slice_source = @source.encode(Encoding::UTF_32LE)` where its source is not
// ASCII. The walk of decision 657 follows the program's own code only.
func (f *fctx) gemIvarEnc(name string) string {
	c := f.c
	if c.gemIvarEncs == nil {
		c.gemIvarEncs = map[string]string{}
		lost := map[string]bool{}
		note := func(iv, enc string) {
			if old := c.gemIvarEncs[iv]; enc == "" || old != "" && old != enc {
				lost[iv] = true
			}
			c.gemIvarEncs[iv] = enc
		}
		for _, file := range c.codeFiles() {
			if file.Root == nil {
				continue
			}
			at := *f
			at.f = file
			walkNode(file.Root, func(n parser.Node) (bool, bool) {
				switch n := n.(type) {
				case *parser.InstanceVariableWriteNode:
					if _, isNil := n.Value.(*parser.NilNode); !isNil {
						note(n.Name, at.encodesTo(n.Value))
					}
				case *parser.InstanceVariableTargetNode:
					lost[n.Name] = true
				case *parser.InstanceVariableOperatorWriteNode:
					lost[n.Name] = true
				case *parser.InstanceVariableOrWriteNode:
					lost[n.Name] = true
				case *parser.InstanceVariableAndWriteNode:
					lost[n.Name] = true
				case *parser.CallNode:
					at.losesEnc(n, lost)
				}
				return false, true
			})
		}
		for iv := range lost {
			delete(c.gemIvarEncs, iv)
		}
	}
	return c.gemIvarEncs[name]
}

// encodesTo is the encoding n's String is in, for `x.encode(Encoding::UTF_32LE)` or its name, and not UTF-8.
func (f *fctx) encodesTo(n parser.Node) string {
	call, ok := unparen(n).(*parser.CallNode)
	if !ok || call.Name != "encode" || call.Receiver == nil || call.Block != nil {
		return ""
	}
	args := callArgs(call)
	if len(args) == 0 {
		return ""
	}
	switch args[0].(type) {
	case *parser.StringNode, *parser.ConstantPathNode:
		if enc := f.encArg(args[0]); enc != encUTF8 {
			return enc
		}
	}
	return ""
}

// losesEnc notes the ivars call n may write or give another encoding.
func (f *fctx) losesEnc(n *parser.CallNode, lost map[string]bool) {
	switch n.Name {
	case "force_encoding", "encode!", "<<", "replace", "concat", "unicode_normalize!":
		if r, ok := n.Receiver.(*parser.InstanceVariableReadNode); ok {
			lost[r.Name] = true
		}
	case "attr_accessor", "attr_writer", "attr", "instance_variable_set":
		for _, a := range callArgs(n) {
			if name := literalName(a); name != "" {
				lost["@"+strings.TrimPrefix(name, "@")] = true
			}
		}
	}
}
