package compiler

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A list a gem's class starts empty and leaves to other classes to fill (`tree.children << Element.new(...)`) says nothing
// inside its class. The solve sees every store through the reader, so its element type is used there (decision 658).

// openIvarOf is the gem ivar that a call of reader name on a cls answers, where its elements are not known; else nil.
func (g *typeGraph) openIvarOf(cls *Class, name string) *Ivar {
	e := cls.lookup(name)
	if e == nil || e.Owner == nil || e.Owner.File == nil || !g.c.gemFile(e.Owner.File) {
		return nil
	}
	iv := g.c.findIvar(e.Owner, readerIvar(e.M))
	if iv == nil || !iv.open || !holdsAny(iv.Type) || g.c.keptOpen[iv.Owner.Name+iv.Name] {
		return nil
	}
	return iv
}

// readerIvar is the ivar m answers and does nothing else, "" for any other method.
func readerIvar(m *Method) string {
	if m.Kind == kindAttrReader {
		return "@" + m.Name
	}
	if m.Kind != kindDef || m.Node == nil || len(m.Params) > 0 {
		return ""
	}
	n := m.Node.Body
	if st, ok := n.(*parser.StatementsNode); ok && st != nil && len(st.Body) == 1 {
		n = st.Body[0]
	}
	if iv, ok := n.(*parser.InstanceVariableReadNode); ok {
		return iv.Name
	}
	return ""
}

// fillReader is a store into what reader call r answers: a value of the type the store gives the container.
func (g *typeGraph) fillReader(r *parser.CallNode, t TClass) {
	if r.Arguments != nil || r.Block != nil || r.Receiver == nil {
		return
	}
	recv := stripOpt(g.readRecv[r])
	t.Args = g.cvarElems(t.Args)
	if rc, ok := recv.(TClass); ok {
		if iv := g.openIvarOf(rc.C, r.Name); iv != nil {
			g.flow(ivarSlot(iv.Owner, iv.Name), t)
		}
		return
	}
	if recv == nil && !g.resolved {
		return
	}
	for _, cls := range g.c.classList { // the receiver may be any class with such a reader
		if iv := g.openIvarOf(cls, r.Name); iv != nil && iv.Owner == cls {
			g.flow(ivarSlot(cls, iv.Name), t)
		}
	}
}

// openIvars is the type of each such ivar whose every store the graph typed.
func (g *typeGraph) openIvars() typeMap[string] {
	c := g.c
	if !c.pruneGems {
		return nil
	}
	var out typeMap[string]
	var byName map[string]bool
	for _, cls := range c.classList {
		if cls.IsModule || cls.File == nil || !c.gemFile(cls.File) {
			continue
		}
		for _, iv := range cls.IvarList {
			if iv.Owner != cls || !iv.open || !holdsAny(iv.Type) || c.keptOpen[cls.Name+iv.Name] {
				continue
			}
			slot := ivarSlot(cls, iv.Name)
			t := stripOpt(g.read(slot))
			if t == nil || !holdsParts(t) || holdsAny(t) || holdsUnknown(t) || !complete(t) || g.read("sw:"+slot) != nil {
				continue
			}
			if byName == nil {
				byName = c.ivarsSetByName()
			}
			if byName[iv.Name] {
				continue
			}
			if out == nil {
				out = typeMap[string]{}
			}
			out[cls.Name+iv.Name] = t
		}
	}
	return out
}

// holdsParts reports a container type.
func holdsParts(t Type) bool {
	c, ok := t.(TClass)
	return ok && len(c.Args) > 0
}

// openIvarType is the type the last solve gave iv, nil with none.
func (c *Compiler) openIvarType(iv *Ivar) Type {
	if c.infer == nil || iv.Owner == nil || !iv.open || !holdsAny(iv.Type) {
		return nil
	}
	k := iv.Owner.Name + iv.Name
	t := c.infer.OpenIvars[k]
	if t == nil || c.keptOpen[k] {
		return nil
	}
	if t = c.rehome(t); holdsAny(t) {
		return nil
	}
	if isOpt(iv.Type) {
		t = TOpt{Elem: t}
	}
	return t
}

// vetoOpenIvar notes an ivar typed so whose container the program's Go would copy: Ruby shares it, so a store through one
// name must show through the other. The program is compiled again with those ivars untyped.
func (f *fctx) vetoOpenIvar(n parser.Node, e expr, to Type) {
	c := f.c
	if len(c.openTyped) == 0 || f.pass != 2 || f.probeDepth > 0 || f.discover || c.round || c.inDryRun || to == nil || isVoid(to) || isVoid(e.typ) || isNil(e.typ) {
		return
	}
	if isMarshalCopy(n) { // a copy no one else holds
		return
	}
	if s := f.openStore; s.reads && s.takes(n) { // concat reads what it is given and keeps the elements alone
		return
	}
	from, want := stripOpt(e.typ), stripOpt(to)
	if typeEq(from, want) || isAny(want) {
		return
	}
	for iv, t := range c.openTyped {
		t = stripOpt(t)
		other := from
		switch {
		case typeEq(from, t):
			other = want
		case !typeEq(want, t):
			continue
		}
		if oc, ok := other.(TClass); !isAny(other) && (!ok || oc.C != t.(TClass).C) { //nolint:forcetypeassert // openIvars keeps only containers
			continue
		}
		f.vetoOpen(iv, n, e.typ.String()+" converted to "+to.String())
	}
}

// vetoOpen leaves iv untyped in the next compile.
func (f *fctx) vetoOpen(iv string, n parser.Node, why string) {
	c := f.c
	if slices.Contains(*c.openVetoed, iv) {
		return
	}
	*c.openVetoed = append(*c.openVetoed, iv)
	if c.env.Timing {
		pos := srcPos{File: f.f}
		if n != nil {
			pos.Line = f.f.line(n.GetLocation().StartOffset)
		}
		fmt.Fprintf(os.Stderr, "rugaroo: compiling again with %s untyped (decision 658): %s: %s\n", iv, pos, why)
	}
}

// vetoOpenPoison notes the typed ivars a method that does not compile reads, itself or through a reader: with one typed, an
// edit in place may store what it does not hold (`n.kids.map! { |k| k.name }`).
func (f *fctx) vetoOpenPoison() {
	c := f.c
	if len(c.openTyped) == 0 || !c.ivarsDiscovered || f.m.Node == nil || f.m.Node.Body == nil {
		return
	}
	read := map[string]bool{}
	walkNode(f.m.Node.Body, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.CallNode:
			read["@"+x.Name] = true
		case *parser.InstanceVariableReadNode:
			read[x.Name] = true
		}
		return false, true
	})
	for iv := range c.openTyped {
		if _, name, _ := strings.Cut(iv, "@"); read["@"+name] {
			f.vetoOpen(iv, f.m.Node, f.m.String()+" does not compile")
		}
	}
}

// keepOpen makes the ivars the last compile vetoed untyped; false when it vetoed none.
func (o *options) keepOpen() bool {
	if len(o.openVetoed) == 0 {
		return false
	}
	if o.KeptOpen == nil {
		o.KeptOpen = map[string]bool{}
	}
	for _, k := range o.openVetoed {
		o.KeptOpen[k] = true
	}
	o.strReset()
	return true
}

// noteOpenTyped keeps which accepted candidates openIvarType typed, for vetoOpenIvar.
func (c *Compiler) noteOpenTyped(cands []*Ivar, accepted []bool) {
	c.openTyped = nil
	for i, iv := range cands {
		k := iv.Owner.Name + iv.Name
		if accepted[i] && c.infer != nil && c.infer.OpenIvars[k] != nil {
			if c.openTyped == nil {
				c.openTyped = map[string]Type{}
			}
			c.openTyped[k] = iv.Type
			*c.openUsed = append(*c.openUsed, k)
		}
	}
}

// marshalCopy is x of `Marshal.load(Marshal.dump(x))`, Ruby's deep copy; nil for any other call.
func marshalCopy(n *parser.CallNode) parser.Node {
	arg := func(n parser.Node, name string) parser.Node {
		call, ok := n.(*parser.CallNode)
		if !ok || call.Name != name || call.Block != nil || len(callArgs(call)) != 1 || isSplat(callArgs(call)[0]) {
			return nil
		}
		k, ok := call.Receiver.(*parser.ConstantReadNode)
		if !ok || k.Name != "Marshal" {
			return nil
		}
		return callArgs(call)[0]
	}
	if d := arg(n, "load"); d != nil {
		return arg(d, "dump")
	}
	return nil
}

func isMarshalCopy(n parser.Node) bool {
	if a, ok := n.(*assignedArg); ok {
		n = a.Node
	}
	call, ok := unparen(n).(*parser.CallNode)
	return ok && marshalCopy(call) != nil
}

// deepCopy is a gem's `Marshal.load(Marshal.dump(x))` of a container: x's type, as the graph has it. No one else holds
// the copy, so taking its parts to that type shares nothing.
func (f *fctx) deepCopy(n *parser.CallNode) (expr, bool) {
	x := marshalCopy(n)
	if x == nil || !f.lenient() || f.copying == n {
		return expr{}, false
	}
	t := f.probeType(x, nil)
	if t == nil || !holdsParts(t) || holdsAny(t) || holdsStrBuf(t) || holdsFunc(t) {
		return expr{}, false
	}
	defer func(old *parser.CallNode) { f.copying = old }(f.copying)
	f.copying = n
	return expr{x: rbAsCall(f.c.goType(t), xOf(f.genExpr(n, nil)), t.String()), typ: t}, true
}

// copiesField reports `a.x = b.x`, a deep copy of b.x or some of its elements: a field given what the same field holds elsewhere.
func copiesField(n *parser.CallNode) bool {
	args := callArgs(n)
	name, ok := strings.CutSuffix(n.Name, "=")
	if !ok || len(args) != 1 {
		return false
	}
	v := unparen(args[0])
	if call, ok := v.(*parser.CallNode); ok {
		if x := marshalCopy(call); x != nil {
			v = x
		}
	}
	call, ok := v.(*parser.CallNode)
	for ok && keepsElements[call.Name] && call.Receiver != nil {
		call, ok = unparen(call.Receiver).(*parser.CallNode)
	}
	return ok && call.Name == name && call.Receiver != nil && call.Arguments == nil && call.Block == nil
}

// keepsElements answer a list of some of the receiver's own elements.
var keepsElements = setOf("reject", "select", "filter", "dup", "clone", "compact", "uniq", "reverse", "sort", "sort_by", "rotate", "shuffle",
	"take", "drop", "take_while", "drop_while")

// fieldCopy is the type of the value n copies from an untyped object's field into the same one of recv: the field's own
// type, as the write says nothing new of it. nil where n is no such call on a list decision 658 types.
func (g *typeGraph) fieldCopy(recv Type, n *parser.CallNode, args []Type) Type {
	if len(args) != 1 || args[0] == nil || !isAny(args[0]) || !copiesField(n) {
		return nil
	}
	name := strings.TrimSuffix(n.Name, "=")
	var iv *Ivar
	recvs := []Type{recv}
	if u, ok := recv.(TUnion); ok {
		recvs = u.Members
	}
	for _, r := range recvs {
		if rc, ok := r.(TClass); ok && iv == nil {
			iv = g.openIvarOf(rc.C, name)
		}
	}
	if iv == nil && isAny(recv) {
		for _, cls := range g.c.classList {
			if x := g.openIvarOf(cls, name); x != nil && iv != nil && x != iv {
				return nil // whose field it is, is not known
			} else if x != nil {
				iv = x
			}
		}
	}
	if iv == nil {
		return nil
	}
	if t := g.read(ivarSlot(iv.Owner, iv.Name)); t != nil {
		return t
	}
	return tgUnknown
}

// openStore is a store into a list the graph typed from all its stores: what it converts, the graph has proven, though code
// generation knows the value as untyped. So a trial compile does not hold the conversion against the typing. A conversion of
// the list itself may copy one that Ruby shares, which vetoOpenIvar looks for in the final pass.
type openStore struct {
	vals  []parser.Node // the values stored
	reads bool          // the call takes the elements out of the list it is given
}

func (s openStore) takes(n parser.Node) bool { return n != nil && slices.Contains(s.vals, n) }

// openIvarStore is n, a write of iv.
func (f *fctx) openIvarStore(n parser.Node, iv *Ivar) openStore {
	if f.c.openTrying[iv] == nil {
		return openStore{}
	}
	return openStore{vals: []parser.Node{n}}
}

// openCallStore is n, a call of a method that stores args in a list of type recv, where that list is such an ivar's, read as
// `@list` or through its reader.
func (f *fctx) openCallStore(n parser.Node, recv Type, name string, args []parser.Node) openStore {
	call, ok := n.(*parser.CallNode)
	if !ok || !f.lenient() {
		return openStore{}
	}
	var ivar string
	switch r := unparen(call.Receiver).(type) {
	case *parser.InstanceVariableReadNode:
		ivar = r.Name
	case *parser.CallNode:
		if r.Arguments == nil && r.Block == nil {
			ivar = "@" + r.Name
		}
	}
	reads := name == "concat" || name == "replace"
	for iv, t := range f.c.openTrying {
		if t != nil && iv.Name == ivar && typeEq(stripOpt(t), recv) {
			return openStore{vals: args, reads: reads}
		}
	}
	if reads && len(f.c.openTyped) > 0 {
		return openStore{vals: args, reads: true}
	}
	return openStore{}
}

// openList reports the type of a list the graph typed from its stores.
func (c *Compiler) openList(t Type) bool {
	for _, o := range c.openTyped {
		if typeEq(stripOpt(o), t) {
			return true
		}
	}
	for _, o := range c.openTrying {
		if o != nil && typeEq(stripOpt(o), t) {
			return true
		}
	}
	return false
}
