package compiler

import (
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// forwardSlot holds what callers pass as the i-th argument of m's rest parameter, where m only hands that on
// (forwardedRest): one type per position, which the Array the parameter is cannot keep.
func forwardSlot(m *Method, i int) string { return "fw:" + walkKey(m) + ":" + strconv.Itoa(i) }

// forwardLost is set where a caller's arguments do not land by position.
func forwardLost(m *Method) string { return "fw:" + walkKey(m) + ":lost" }

// forwardedRest is the rest parameter of a gem's method whose every use is a `*args` of a call: parser's
// `def push_literal(*args)`, which gives them to `Literal.new(self, *args)`. "" where there is none.
func (g *typeGraph) forwardedRest(m *Method) string {
	if name, ok := g.forwards[m]; ok {
		return name
	}
	name := ""
	if m.Node != nil && m.Node.Body != nil && m.File != nil && g.c.gemFile(m.File) {
		for _, p := range m.Params {
			if p.Rest && !p.KwRest && onlySplatted(m.Node.Body, p.Name) {
				name = p.Name
			}
		}
	}
	if g.forwards == nil {
		g.forwards = map[*Method]string{}
	}
	g.forwards[m] = name
	return name
}

// onlySplatted reports that body names the local only as `*name` among a call's arguments.
func onlySplatted(body parser.Node, name string) bool {
	splats, names := 0, 0
	walkNode(body, func(n parser.Node) (bool, bool) {
		switch n := n.(type) {
		case *parser.CallNode:
			for _, a := range callArgs(n) {
				if isLocalSplat(a, name) {
					splats++
				}
			}
		case *parser.LocalVariableReadNode:
			if n.Name == name {
				names++
			}
		case *parser.LocalVariableWriteNode:
			if n.Name == name {
				names += 2
			}
		case *parser.LocalVariableTargetNode:
			if n.Name == name {
				names += 2
			}
		case *parser.LocalVariableOperatorWriteNode:
			if n.Name == name {
				names += 2
			}
		case *parser.LocalVariableOrWriteNode:
			if n.Name == name {
				names += 2
			}
		case *parser.LocalVariableAndWriteNode:
			if n.Name == name {
				names += 2
			}
		case *parser.ForwardingSuperNode: // passes the parameter without naming it
			names += 2
		}
		return false, true
	})
	return splats > 0 && splats == names
}

func isLocalSplat(n parser.Node, name string) bool {
	sp, ok := n.(*parser.SplatNode)
	if !ok {
		return false
	}
	r, ok := sp.Expression.(*parser.LocalVariableReadNode)
	return ok && r.Name == name
}

// noteForwarded records the arguments extra a caller's rest parameter takes, by position.
func (g *typeGraph) noteForwarded(callee *Method, extra []Type, dyn bool) {
	if g.forwardedRest(callee) == "" {
		return
	}
	for i, a := range extra {
		if a == nil {
			if !g.resolved || dyn {
				continue
			}
			a = TAny{}
		}
		g.flow(forwardSlot(callee, i), a)
	}
}

// forwardedArgs are the positional arguments of m's call n of callee, whose last is m's forwarded rest parameter; false
// where its elements' places are not known.
func (g *typeGraph) forwardedArgs(m, callee *Method, n *parser.CallNode, args []Type) ([]Type, bool) {
	rest, nodes := g.forwardedRest(m), callArgs(n)
	if rest == "" || len(nodes) == 0 || len(args) < len(nodes)-1 || !isLocalSplat(nodes[len(nodes)-1], rest) {
		return nil, false
	}
	for _, a := range nodes[:len(nodes)-1] {
		if _, kw := a.(*parser.KeywordHashNode); kw || isSplat(a) {
			return nil, false
		}
	}
	lead := 0
	for _, p := range callee.Params {
		switch {
		case p.Rest || p.Post || p.Keyword || p.KwRest:
			return nil, false
		case !strings.HasPrefix(p.Name, "&"):
			lead++
		}
	}
	if g.read(forwardLost(m)) != nil {
		return nil, false
	}
	out, known := append([]Type(nil), args[:len(nodes)-1]...), 0
	for i := 0; len(out) < lead; i++ {
		t := g.read(forwardSlot(m, i))
		if t != nil {
			known = len(out) + 1
		}
		out = append(out, t)
	}
	if known == 0 {
		return nil, !g.resolved // nobody calls m: what it passes on is untyped, as its other parameters are
	}
	return out[:known], true
}

// loseForwarded notes a call of m whose arguments' places are not known.
func (g *typeGraph) loseForwarded(m *Method) {
	if g.forwardedRest(m) != "" {
		g.flow(forwardLost(m), TAny{})
	}
}
