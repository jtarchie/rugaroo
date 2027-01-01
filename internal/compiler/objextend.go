package compiler

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A gem's run-time `extend M` on an object sets a flag ivar; each def M overrides checks it first (decision 324).

// extSite is one `extend M` in an instance method of cls, or a gem's `container.extend(M)` of an object of cls.
type extSite struct {
	cls  *Class
	m    *Method
	call *parser.CallNode
	mod  *Class
}

// collectObjectExtends finds the gem's receiverless `extend M` calls in instance methods.
func (c *Compiler) collectObjectExtends(ctx context.Context) {
	var sites []extSite
	for _, cls := range slices.Clone(c.classList) {
		if cls.IsModule || cls.metaOf != nil {
			continue
		}
		for _, m := range slices.Clone(cls.MethodList) {
			if m.Node == nil || m.File == nil || !c.gemFile(m.File) {
				continue
			}
			anyNode(m.Node.Body, func(n parser.Node) bool {
				call, ok := n.(*parser.CallNode)
				if !ok || call.Name != "extend" || call.Block != nil || len(callArgs(call)) != 1 {
					return false
				}
				mod, _ := c.lookupName(append(slices.Clip(m.Scope), cls), constName(callArgs(call)[0]))
				if mod != nil && mod.IsModule && mod.File != nil && c.gemFile(mod.File) {
					on := cls
					if call.Receiver != nil {
						on = c.heldClass(cls, call.Receiver)
					}
					if on != nil {
						sites = append(sites, extSite{cls: on, m: m, call: call, mod: mod})
					}
				}
				return false
			})
		}
	}
	for k, s := range sites {
		c.keepGoing(func() { c.compileObjectExtend(ctx, k, s) })
	}
}

// heldClass is the gem class whose `new` is all cls assigns to the ivar recv reads, by name or through its reader
// (mime-types' `@container = container || MIME::Types.new`), or nil (decision 664).
func (c *Compiler) heldClass(cls *Class, recv parser.Node) *Class {
	var ivar string
	switch r := recv.(type) {
	case *parser.InstanceVariableReadNode:
		ivar = r.Name
	case *parser.CallNode:
		rd := cls.Methods[r.Name]
		switch {
		case r.Receiver != nil || r.Arguments != nil:
		case rd == nil || rd.Kind == kindAttrReader: // link declares some readers
			ivar = "@" + r.Name
		case rd.Node != nil: // a reader given as a def
			if iv, ok := soleStmt(rd.Node.Body).(*parser.InstanceVariableReadNode); ok {
				ivar = iv.Name
			}
		}
	}
	if ivar == "" {
		return nil
	}
	var held *Class
	same := true
	for _, om := range cls.MethodList {
		if om.Node == nil {
			continue
		}
		anyNode(om.Node.Body, func(n parser.Node) bool {
			w, ok := n.(*parser.InstanceVariableWriteNode)
			if !ok || w.Name != ivar {
				return false
			}
			v := w.Value
			if or, ok := v.(*parser.OrNode); ok {
				v = or.Right
			}
			var k *Class
			if call, ok := v.(*parser.CallNode); ok && call.Name == "new" && call.Receiver != nil {
				k, _ = c.lookupName(append(slices.Clip(om.Scope), cls), constName(call.Receiver))
			}
			same = same && k != nil && (held == nil || held == k)
			held = k
			return false
		})
	}
	if !same || held == nil || held.IsModule || held.File == nil || !c.gemFile(held.File) {
		return nil
	}
	return held
}

func (c *Compiler) compileObjectExtend(ctx context.Context, k int, s extSite) {
	flag := fmt.Sprintf("@__rugaroo_ext_%d", k)
	top := s.cls
	for _, mm := range s.mod.MethodList {
		if mm.Node == nil || mm.Node.Receiver != nil || mm.File == nil {
			continue
		}
		var host *Class
		for h := s.cls; h != nil; h = c.superclassOf(h) {
			if om := h.Methods[mm.Name]; om != nil && om.Node != nil && om.File != nil && c.gemFile(om.File) {
				host = h
				break
			}
		}
		if host == nil { // nothing to override: the module's def, for this class's objects
			c.addSynthDefsIn(ctx, mm.File, mm.Node, s.cls, mm.File.text(mm.Node.Location), c.nestingOf(s.mod), visibleName(mm)) // its constants are the module's
			continue
		}
		if s.cls.isSubclassOf(host) || host != s.cls && c.isAncestor(host, top) {
			top = host
		}
		om := host.Methods[mm.Name]
		fwd, ok := defForwardArgs(om.Node)
		if !ok {
			c.warn(om.File, om.Node, "extend %s: %s's parameters cannot be passed on; the def runs as is", s.mod.RubyName, mm.Name)
			continue
		}
		orig := fmt.Sprintf("__rugaroo_orig_%d_%s", k, goMethodName(mm.Name))
		ext := fmt.Sprintf("__rugaroo_ext_%d_%s", k, goMethodName(mm.Name))
		c.addSynthDefs(ctx, om.File, om.Node, host, renamedDef(om.File, om.Node, orig))
		c.addSynthDefsIn(ctx, mm.File, mm.Node, host, superAs(mm.File, mm.Node, ext, orig), c.nestingOf(s.mod))
		c.prependToDef(ctx, host, om, fmt.Sprintf("; if %s; return %s(%s); end", flag, ext, fwd))
		c.keepNames = append(c.keepNames, orig, ext)
	}
	set := fmt.Sprintf("__rugaroo_extset_%d", k)
	hook := ""
	if slices.ContainsFunc(s.mod.singletonDefs, func(d singletonDef) bool { return d.node.Name == "extended" }) {
		hook = "  ::" + s.mod.RubyName + ".extended(self)\n"
	}
	public := ""
	if s.call.Receiver != nil {
		public = set
	}
	c.addSynthDefs(ctx, s.m.File, s.call, top, fmt.Sprintf("def %s\n  %s = true\n%s  self\nend\n", set, flag, hook), public)
	resetMsets(top)
	c.keepNames = append(c.keepNames, set)
	if c.smSites == nil {
		c.smSites = map[*parser.CallNode]*parser.CallNode{}
	}
	c.smSites[s.call] = &parser.CallNode{Location: s.call.Location, Receiver: s.call.Receiver, Name: set}
}

// isAncestor reports whether a is a superclass of b, from the declared superclasses (before link).
func (c *Compiler) isAncestor(a, b *Class) bool {
	for k := c.superclassOf(b); k != nil; k = c.superclassOf(k) {
		if k == a {
			return true
		}
	}
	return false
}

// renamedDef is d's source with its name replaced.
func renamedDef(f *File, d *parser.DefNode, name string) string {
	from, at, to := d.Location.StartOffset, d.NameLoc.StartOffset, d.NameLoc.StartOffset+d.NameLoc.Length
	return string(f.Src[from:at]) + name + string(f.Src[to:from+d.Location.Length])
}

// superAs is d's source renamed, its own `super`s calling orig: what super reaches once the module is folded in.
func superAs(f *File, d *parser.DefNode, name, orig string) string {
	fwd, _ := defForwardArgs(d)
	type edit struct {
		from, to int
		text     string
	}
	var edits []edit
	var walk func(n parser.Node)
	walk = func(n parser.Node) {
		switch n := n.(type) {
		case nil, *parser.DefNode:
			return
		case *parser.ForwardingSuperNode:
			edits = append(edits, edit{n.Location.StartOffset, n.Location.StartOffset + len("super"), orig + "(" + fwd + ")"})
		case *parser.SuperNode:
			text := orig
			if n.LparenLoc == nil && n.Arguments != nil {
				text += " "
			}
			edits = append(edits, edit{n.KeywordLoc.StartOffset, n.KeywordLoc.StartOffset + n.KeywordLoc.Length, text})
		}
		for _, ch := range n.CompactChildNodes() {
			walk(ch)
		}
	}
	walk(d.Body)
	from := d.Location.StartOffset
	var b strings.Builder
	prev := d.NameLoc.StartOffset
	b.Write(f.Src[from:prev])
	b.WriteString(name)
	prev = d.NameLoc.StartOffset + d.NameLoc.Length
	slices.SortFunc(edits, func(a, b edit) int { return a.from - b.from })
	for _, e := range edits {
		b.Write(f.Src[prev:e.from])
		b.WriteString(e.text)
		prev = e.to
	}
	b.Write(f.Src[prev : from+d.Location.Length])
	return b.String()
}

// prependToDef re-reads cls's own def om with pro right after its parameter list.
func (c *Compiler) prependToDef(ctx context.Context, cls *Class, om *Method, pro string) {
	d, f := om.Node, om.File
	at := d.NameLoc.StartOffset + d.NameLoc.Length
	switch {
	case d.RparenLoc != nil:
		at = d.RparenLoc.StartOffset + d.RparenLoc.Length
	case d.Parameters != nil:
		at = d.Parameters.Location.StartOffset + d.Parameters.Location.Length
	}
	from := d.Location.StartOffset
	text := string(f.Src[from:at]) + pro + string(f.Src[at:from+d.Location.Length])
	if d.EqualLoc != nil { // an endless def: its expression becomes a body
		body := d.EqualLoc.StartOffset + d.EqualLoc.Length
		text = string(f.Src[from:at]) + pro + "\n" + string(f.Src[body:from+d.Location.Length]) + "\nend"
	}
	sf, nd := c.synthDef(ctx, f, d, om.Name, text, synthOpt{Origin: originSource, Pin: true})
	c.addDef(sf, cls, nd, om.Private, om.Scope)
}

// visibleName is m's name when m is public: the def copied out of its module keeps that.
func visibleName(m *Method) string {
	if m.Private {
		return ""
	}
	return m.Name
}
