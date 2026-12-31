package compiler

import (
	"regexp"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// deadWriters are the gems' attr writers nothing in the program reaches: no typed call, no `x.attr = v` on an untyped x,
// no send that may name one and no `:attr=` Symbol. `attr_accessor :request` makes a `request=` most gems never call,
// whose untyped parameter otherwise left @request untyped whatever the gem's own writes store (decision 643).
func (g *typeGraph) deadWriters() map[pendingKey]bool {
	if !g.c.pruneGems {
		return nil
	}
	var out map[pendingKey]bool
	var sent map[string]bool
	var open bool
	for _, cls := range g.c.classList {
		for _, m := range cls.MethodList {
			if !m.attrWriter || len(m.Params) != 1 || m.Params[0].Pending == "" || m.Owner != cls || !g.c.gemFile(m.File) {
				continue
			}
			key := m.Params[0].Pending
			if g.param(key, false) != nil || g.hasType(dynSlot(key)) || g.hasType("sw:"+ivarSlot(cls, "@"+strings.TrimSuffix(m.Name, "="))) {
				continue
			}
			if out == nil {
				var all bool
				if sent, open, all = g.sentNames(); all {
					return nil
				}
				out = map[pendingKey]bool{}
			}
			if !sent[m.Name] && !g.c.symbolLiterals()[m.Name] && (!open || !g.c.spelledWriter(m.Name)) {
				out[key] = true
			}
		}
	}
	return out
}

func (g *typeGraph) hasType(slot string) bool {
	n := g.nodes[slot]
	return n != nil && n.t != nil
}

// noteDynSend notes a send on an untyped receiver that passes a value: the graph has no class to look its method up in.
func (g *typeGraph) noteDynSend(m *Method, n *parser.CallNode) {
	switch n.Name {
	case "send", "public_send", "__send__":
	default:
		return
	}
	if args := callArgs(n); len(args) < 2 && !slices.ContainsFunc(args, isSplat) {
		return
	}
	if g.dynSends == nil {
		g.dynSends = map[*parser.CallNode]*File{}
	}
	g.dynSends[n] = m.File
}

// sentNames are the names the noted sends may call, as decision 509's walk proves them. open: one may call any name the
// program spells or builds, which spelledWriter answers. all: one's own operand builds a writer's name.
func (g *typeGraph) sentNames() (names map[string]bool, open, all bool) {
	saved := g.c.sendNames
	defer func() { g.c.sendNames = saved }() // code generation walks again, with this solve's types
	names = map[string]bool{}
	for n, f := range g.dynSends {
		arg := callArgs(n)[0]
		if name := literalName(arg); name != "" {
			names[name] = true
			continue
		}
		if buildsWriterName(arg) {
			return nil, true, true
		}
		if open || isSplat(arg) {
			open = true
			continue
		}
		bounded, ok := g.c.boundedSendNames(f, arg)
		open = open || !ok
		for _, name := range bounded {
			names[name] = true
		}
	}
	return names, open, open && slices.ContainsFunc(g.c.allCode(), storesWriterName)
}

// spelledWriter reports that the program's text writes `x.attr = v` for writer name: what a method_missing that passes
// its name on may carry. A name only the run knows (a parameter of a request) is not covered: the writer then raises
// where the value does not fit its ivar's type.
func (c *Compiler) spelledWriter(name string) bool {
	assign := assignTo(name)
	return slices.ContainsFunc(c.allCode(), func(f *File) bool { return assign.Match(f.Src) })
}

// buildsWriterName reports a String or Symbol built with a `=` at its end: `"#{key}="`, `key + "="`.
func buildsWriterName(n parser.Node) bool {
	var parts []parser.Node
	switch n := n.(type) {
	case *parser.InterpolatedStringNode:
		parts = n.Parts
	case *parser.InterpolatedSymbolNode:
		parts = n.Parts
	case *parser.CallNode:
		if n.Name == "+" || n.Name == "<<" || n.Name == "concat" {
			parts = callArgs(n)
		}
	}
	if len(parts) == 0 {
		return false
	}
	for i, p := range parts {
		lit, ok := p.(*parser.StringNode)
		switch {
		case !ok && i == len(parts)-1:
			return false
		case ok && i == len(parts)-1:
			return writerTail.MatchString(lit.Unescaped.Value)
		case ok && !wordOnly.MatchString(lit.Unescaped.Value): // a message or a header, no method's name
			return false
		}
	}
	return false
}

var (
	writerTail = regexp.MustCompile(`^\w*=$`)
	wordOnly   = regexp.MustCompile(`^\w*$`)
)

// storesWriterName reports that f builds a writer's name anywhere but as the name a call takes: `send("#{k}=", v)` on a
// receiver the graph typed is a use it saw, where `@setters = names.map { |n| "#{n}=" }` may reach any send.
func storesWriterName(f *File) bool {
	named := map[parser.Node]bool{}
	return anyNode(f.Root, func(n parser.Node) bool {
		if call, ok := n.(*parser.CallNode); ok {
			args := callArgs(call)
			switch {
			case slices.Contains([]string{"send", "public_send", "__send__", "respond_to?", "method_defined?"}, call.Name),
				strings.HasPrefix(call.Name, "define_"): // sinatra's own `define_singleton("#{option}=", setter)` too
				if len(args) > 0 {
					named[args[0]] = true
				}
			case call.Name == "+": // `key + "=" + value`: the name goes on
				if call.Receiver != nil {
					named[call.Receiver] = true
				}
			}
		}
		return !named[n] && buildsWriterName(n)
	})
}
