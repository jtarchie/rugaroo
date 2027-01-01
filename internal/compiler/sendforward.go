package compiler

import (
	"go/ast"
	"maps"
	"slices"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A method_missing(name, *args) that passes its own name on with send (`connection.send(name, *args)`) can only be given
// a name the program calls: one a dispatcher fell through with, one a call compiled to method_missing spells, or one the
// runtime asks for (to_str, to_ary, to_i ...). Each has a dispatcher, so rbSendFwd switches over those and the send does
// not ask for every method in the program (decision 509).

// sendForward is how far rbSendFwd got.
type sendForward struct {
	missing map[string]bool // the names calls compiled to a method_missing spell (callMissing)
	armed   map[string]bool // the names rbSendFwd's links have
	links   int             // how many links are out
	out     bool            // the last one too
	strict  bool            // the program's own code sends one on: a name only the prelude defines counts too (dynAllStrict)
	scanned bool            // open is known
	open    bool            // the program may give a method_missing some other name
}

// missingNames are the names prelude/go asks an object's method_missing for.
var missingNames = append([]string{"to_str", "to_ary", "coerce"}, numConvs...)

// forwardsMissing reports a send whose name operand is the name its own method_missing was called with.
func (f *fctx) forwardsMissing(arg parser.Node) bool {
	rd, ok := arg.(*parser.LocalVariableReadNode)
	if !ok || f.m == nil || f.m.Name != "method_missing" || f.m.Node == nil || f.m.File == nil || f.m.File.isPrelude() {
		return false
	}
	return rd.Name == missingParam(f.m.Node) && !f.c.missingNameOpen()
}

// missingParam is the name d, a method_missing, takes the missed name as; "" when d may hold something else there.
func missingParam(d *parser.DefNode) string {
	if d.Parameters == nil || len(d.Parameters.Requireds) == 0 {
		return ""
	}
	p, ok := d.Parameters.Requireds[0].(*parser.RequiredParameterNode)
	if !ok || anyNode(d.Body, func(n parser.Node) bool {
		q, param := n.(*parser.RequiredParameterNode) // a block's own `name`
		return param && q.Name == p.Name || shadowsLocal(n, p.Name) || writtenLocal(n) == p.Name
	}) {
		return ""
	}
	return p.Name
}

// shadowsLocal reports a block parameter of another kind, or a block-local, called name.
func shadowsLocal(n parser.Node, name string) bool {
	switch n := n.(type) {
	case *parser.OptionalParameterNode:
		return n.Name == name
	case *parser.RequiredKeywordParameterNode:
		return n.Name == name
	case *parser.OptionalKeywordParameterNode:
		return n.Name == name
	case *parser.BlockLocalVariableNode:
		return n.Name == name
	case *parser.RestParameterNode:
		return n.Name != nil && *n.Name == name
	case *parser.KeywordRestParameterNode:
		return n.Name != nil && *n.Name == name
	case *parser.BlockParameterNode:
		return n.Name != nil && *n.Name == name
	}
	return false
}

// missingNameOpen reports that the program may hand a method_missing a name of its own making: it names method_missing
// other than to define it (a call, a Symbol, an alias), or a method_missing gives super another name.
func (c *Compiler) missingNameOpen() bool {
	s := &c.sendFwd
	if s.scanned {
		return s.open
	}
	s.scanned = true
	if c.env.Library { // Go code calls the program's objects by names of its own
		s.open = true
		return true
	}
	s.open = slices.ContainsFunc(c.allCode(), func(file *File) bool {
		return anyNode(file.Root, func(n parser.Node) bool {
			switch n := n.(type) {
			case *parser.CallNode:
				return n.Name == "method_missing"
			case *parser.SymbolNode:
				return n.Unescaped.Value == "method_missing"
			case *parser.StringNode:
				return n.Unescaped.Value == "method_missing"
			case *parser.DefNode:
				return n.Name == "method_missing" && renamesSuper(n)
			}
			return false
		})
	})
	return s.open
}

// renamesSuper reports a method_missing whose super passes on a name other than the one it was given.
func renamesSuper(d *parser.DefNode) bool {
	name := missingParam(d)
	return anyNode(d.Body, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.ForwardingSuperNode:
			return name == "" && d.Parameters != nil && len(d.Parameters.Requireds) > 0 // `*args` alone keeps the name in args, which a write or an edit changes
		case *parser.SuperNode:
			if args := argList(n.Arguments); len(args) > 0 {
				rd, ok := args[0].(*parser.LocalVariableReadNode)
				return !ok || rd.Name != name
			}
		}
		return false
	})
}

// forwardArms are the names rbSendFwd still lacks: the dispatchers kept code calls, and what missing and the runtime spell.
func (c *Compiler) forwardArms(reached func(string) bool) []string {
	var out []string
	for _, n := range slices.Sorted(maps.Keys(c.dynOut)) {
		if n != "method_missing" && !c.sendFwd.armed[n] && (reached("rbDyn"+c.dynGoName(n)) || c.sendFwd.missing[n] || slices.Contains(missingNames, n)) {
			out = append(out, n)
		}
	}
	return out
}

// noteForward asks for the dispatchers of the names no dispatcher call spells, once kept code forwards a missed name.
func (c *Compiler) noteForward(reached func(string) bool) {
	if c.dynEvery || !reached("rbSendFwd") {
		return
	}
	if c.dynLazy == nil && c.sendsAnyName() {
		c.dynAll, c.dynEvery = true, true // as an unbounded send on an untyped receiver
		c.dynAllStrict = c.dynAllStrict || c.sendFwd.strict
		return
	}
	for _, n := range slices.Concat(slices.Sorted(maps.Keys(c.sendFwd.missing)), missingNames) {
		if c.definesMethod(n) {
			c.noteDyn(n)
			delete(c.dynLazy, n)
		}
	}
}

// sendsAnyName reports a computed send that may give a method_missing a name no dispatcher knows: one on an object whose
// class has a method_missing (rbSendOn_C's names are only what C answers), or one that may call method_missing itself.
func (c *Compiler) sendsAnyName() bool {
	for _, names := range c.sendIn {
		if slices.Contains(names, "method_missing") {
			return true
		}
	}
	for _, on := range c.sendOn {
		if c.definesMissing(on) {
			return true
		}
	}
	return false
}

// forwardBatch emits the next of rbSendFwd's links, over the names found since the last, and reports whether there were
// any. A name's dispatcher reaches more code, which calls more names, so the switch is a chain: each link passes what it
// does not know to the next, and emitSendFwd ends it. The links go out before the tables, which list what kept code uses.
func (c *Compiler) forwardBatch(reached func(string) bool) bool {
	if c.dynEvery || c.sendFwd.out || !reached("rbSendFwd") {
		return false
	}
	names := c.forwardArms(reached)
	if len(names) == 0 {
		return false
	}
	c.sendFwdLink(names, retX(spreadCall(id(fwdLink(c.sendFwd.links+1)), id("recv"), id("name"), id("how"), id("args"))))
	return true
}

// emitSendFwd ends the chain, last, when every dispatcher it may name is out: method_missing, then NoMethodError. The
// eager pass has every dispatcher, and rbSendByName over them.
func (c *Compiler) emitSendFwd(reached func(string) bool) {
	c.sendFwd.out = true
	switch {
	case !reached("rbSendFwd"):
	case c.dynEvery:
		c.sendFwdLink(nil, retX(spreadCall(id("rbSendByName"), id("recv"), id("name"), id("how"), id("args"))))
	default:
		c.sendFwdLink(c.forwardArms(reached), sendMissing()...)
	}
}

// fwdLink names the chain's links: rbSendFwd, rbSendFwd1, ...
func fwdLink(i int) string {
	if i == 0 {
		return "rbSendFwd"
	}
	return "rbSendFwd" + strconv.Itoa(i)
}

func (c *Compiler) sendFwdLink(names []string, rest ...ast.Stmt) {
	body := nameCases(names, func(n string) ast.Expr {
		return spreadCall(id("rbDyn"+c.dynGoName(n)), id("how"), id("recv"), id("args"))
	})
	c.decl(c.funcOf("", fwdLink(c.sendFwd.links), "", "recv any, name string, how int, args ...any", "any", append(body, rest...)...), false, "")
	c.sendFwd.links++
	if c.sendFwd.armed == nil {
		c.sendFwd.armed = map[string]bool{}
	}
	for _, n := range names {
		c.sendFwd.armed[n] = true
	}
}

// sendFwdStale: a dispatcher kept since the chain ended is a name it lacks.
func (c *Compiler) sendFwdStale(reached func(string) bool) bool {
	return c.sendFwd.out && !c.dynEvery && reached("rbSendFwd") && (c.sendsAnyName() || len(c.forwardArms(reached)) > 0)
}
