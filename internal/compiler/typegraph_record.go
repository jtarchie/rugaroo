package compiler

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// The record shapes of infer_record.go while the graph is still being solved: `opts = {stack: []}.merge(opts)` then
// `@stack = opts[:stack]` types @stack from what the calls pass, so that the values the ivar flows on to are typed too.
// A parameter's shape is one slot per key, so a method that read a key is evaluated again when a call widens it.

func shapeSlot(k pendingKey, field string) string    { return "o:" + string(recKey(k, field)) }
func shapeOptSlot(k pendingKey, field string) string { return "o:" + string(recOptKey(k, field)) }
func shapeBadSlot(k pendingKey) string               { return "o:" + string(recBadKey(k)) }
func shapeKeysSlot(k pendingKey) string              { return "o:" + string(recMarkKey(k)) }

// recUse is what a def does with one local, as far as a record's shape goes.
type recUse struct {
	only   bool // recordOnly
	writes []*parser.LocalVariableWriteNode
}

type recUseKey struct {
	body parser.Node
	name string
}

func (g *typeGraph) recUseOf(body parser.Node, name string) *recUse {
	key := recUseKey{body, name}
	if u := g.recUses[key]; u != nil {
		return u
	}
	u := &recUse{only: recordOnly(body, name)}
	walkNode(body, func(x parser.Node) (bool, bool) {
		if w, ok := x.(*parser.LocalVariableWriteNode); ok && w.Name == name {
			u.writes = append(u.writes, w)
		}
		return false, true
	})
	if g.recUses == nil {
		g.recUses = map[recUseKey]*recUse{}
	}
	g.recUses[key] = u
	return u
}

// recRead is `opts[:key]` or `opts.fetch(:key)` of a gem's local with a record's shape, as code generation types it
// (fctx.recRead, recAbsent).
func (g *typeGraph) recRead(m *Method, n *parser.CallNode) (Type, bool) {
	if n.Block != nil || n.Name != "[]" && n.Name != "fetch" || m.Node == nil || m.File == nil || !g.c.gemFile(m.File) {
		return nil, false
	}
	r, ok := n.Receiver.(*parser.LocalVariableReadNode)
	args := callArgs(n)
	if !ok || len(args) != 1 {
		return nil, false
	}
	k, ok := args[0].(*parser.SymbolNode)
	if !ok {
		return nil, false
	}
	shape, known := g.recOfLocal(m, r.Name, map[string]recShape{})
	if !known {
		return tgUnknown, true // no call evaluated yet
	}
	if shape == nil {
		return nil, false
	}
	fld, has := shape[k.Unescaped.Value]
	switch {
	case !has && n.Name == "[]":
		return TNil{}, true
	case !has, fld.typ != nil && (isAny(stripOpt(fld.typ)) || isVoid(fld.typ)):
		return nil, false
	case fld.typ == nil:
		if g.resolved {
			return nil, false
		}
		return tgUnknown, true
	case fld.opt && n.Name == "[]" && !isNil(fld.typ):
		return optOf(fld.typ), true
	}
	return fld.typ, true
}

// recOfNode is fctx.recOfNode in the graph; known is false while a parameter it depends on has had no call.
func (g *typeGraph) recOfNode(m *Method, n parser.Node, seen map[string]recShape) (shape recShape, known bool) {
	switch n := n.(type) {
	case *parser.ParenthesesNode:
		if st := soleStmt(n.Body); st != nil {
			return g.recOfNode(m, st, seen)
		}
	case *parser.HashNode:
		return g.recOfLiteral(m, n.Elements), true
	case *parser.KeywordHashNode:
		return g.recOfLiteral(m, n.Elements), true
	case *parser.LocalVariableReadNode:
		return g.recOfLocal(m, n.Name, seen)
	case *parser.CallNode:
		if args := callArgs(n); n.Name == "merge" && n.Receiver != nil && len(args) == 1 && n.Block == nil {
			a, ka := g.recOfNode(m, n.Receiver, seen)
			b, kb := g.recOfNode(m, args[0], seen)
			return recMergeWith(a, b, g.recJoinType), ka && kb
		}
	}
	return nil, true
}

func (g *typeGraph) recJoinType(a, b Type) Type { return g.joinAll([]Type{a, b}) }

func (g *typeGraph) recOfLiteral(m *Method, elements []parser.Node) recShape {
	out := recShape{}
	for _, el := range elements {
		a, ok := el.(*parser.AssocNode)
		if !ok {
			return nil
		}
		k, ok := a.Key.(*parser.SymbolNode)
		if !ok {
			return nil
		}
		out[k.Unescaped.Value] = recField{typ: g.eval(m, a.Value)}
	}
	return out
}

func (g *typeGraph) recOfLocal(m *Method, name string, seen map[string]recShape) (shape recShape, known bool) {
	if s, ok := seen[name]; ok {
		return s, true
	}
	use := g.recUseOf(m.Node.Body, name)
	if !use.only {
		return nil, true
	}
	var out recShape
	isParam := false
	for _, p := range m.Params {
		if p.Name != name {
			continue
		}
		isParam = true
		if p.Rest || p.Keyword || p.KwRest || p.Pending == "" {
			return nil, true
		}
		s, ok := g.recOfParam(p.Pending)
		if !ok || s == nil {
			return nil, ok
		}
		out = s
	}
	if !isParam && len(use.writes) == 0 {
		return nil, true
	}
	seen[name] = out
	for i, w := range use.writes {
		if m.File.trailingAnnotation(w) != "" {
			return nil, true
		}
		s, ok := g.recOfNode(m, w.Value, seen)
		if !ok || s == nil {
			return nil, ok
		}
		if i == 0 && (!isParam || len(use.writes) == 1 && firstStatement(m.Node.Body, w)) {
			out = s
		} else {
			out = recJoinWith(out, s, g.recJoinType)
		}
	}
	seen[name] = out
	return out, true
}

// recOfParam is the shape the calls evaluated so far give parameter k.
func (g *typeGraph) recOfParam(k pendingKey) (shape recShape, known bool) {
	g.read(shapeKeysSlot(k))
	a := g.recs[k]
	if a == nil || a.calls == 0 {
		return nil, g.resolved
	}
	if g.read(shapeBadSlot(k)) != nil || a.bad || g.c.strGem[k] {
		return nil, true
	}
	out := recShape{}
	for name := range a.seen {
		out[name] = recField{typ: g.read(shapeSlot(k, name)), opt: g.read(shapeOptSlot(k, name)) != nil}
	}
	return out, true
}

// shapeChanged re-queues the methods that read parameter k's shape after a call that added a key, lacked one, or
// passed no literal.
func (g *typeGraph) shapeChanged(k pendingKey, a *recAcc) {
	yes := g.cls("Boolean")
	if a.bad {
		g.flow(shapeBadSlot(k), yes)
		return
	}
	names := make([]Type, 0, len(a.seen))
	for _, name := range slices.Sorted(maps.Keys(a.seen)) {
		names = append(names, yes)
		if a.seen[name] < a.calls {
			g.flow(shapeOptSlot(k, name), yes)
		}
	}
	n := g.node(shapeKeysSlot(k))
	if t := (TTuple{Elems: names}); n.t == nil || !typeEq(n.t, t) {
		n.t = t
		for _, r := range n.order {
			g.enqueue(r)
		}
	}
}

// storedBack reports a gem's write to an ivar of an untyped value read back out of a container, which says nothing new
// of an ivar with typed writes: they are what the program put in (decision 392). An ivar only such writes reach is untyped.
func (g *typeGraph) storedBack(m *Method, name string, v Type) bool {
	if v == nil || !isAny(v) || m.File == nil || !g.c.gemFile(m.File) {
		return false
	}
	if !g.resolved {
		return true
	}
	t := g.read(ivarSlot(g.ivarOwner(m), name))
	return t != nil && !isNil(t)
}

// fieldSlot is what field i of the Array literal a lambda's body ends in holds, k being the slot of its result.
func fieldSlot(k string, i int) string { return "e:" + strconv.Itoa(i) + ":" + k }

// lastLiteral is the Array literal body ends in when nothing leaves body earlier: `lambda { ...; [found, el, re] }`.
func lastLiteral(body parser.Node) *parser.ArrayNode {
	st, ok := body.(*parser.StatementsNode)
	if !ok || len(st.Body) == 0 {
		return nil
	}
	lit, ok := st.Body[len(st.Body)-1].(*parser.ArrayNode)
	if !ok || slices.ContainsFunc(lit.Elements, isSplat) {
		return nil
	}
	if leaves := walkNode(body, func(x parser.Node) (bool, bool) {
		switch x.(type) {
		case *parser.ReturnNode, *parser.NextNode:
			return true, false
		}
		return false, true
	}); leaves {
		return nil
	}
	return lit
}

// flowFields types the fields of the Array literal body ends in one by one, for a caller that unpacks it: joined, one
// untyped field makes them all untyped, and a tuple holds none (decision 22).
func (g *typeGraph) flowFields(m *Method, k string, body parser.Node) {
	lit := lastLiteral(body)
	if lit == nil {
		return
	}
	for i, e := range lit.Elements {
		g.flow(fieldSlot(k, i), g.eval(m, e))
	}
}

// fieldsOf is each field of n's value, a call of a lambda flowFields typed, as `a, b, c = f.call(x)` unpacks it into
// want targets; nil when n is no such call.
func (g *typeGraph) fieldsOf(m *Method, n parser.Node, want int) []Type {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Receiver == nil || call.Name != "call" && call.Name != "()" {
		return nil
	}
	f, ok := stripOpt(g.eval(m, call.Receiver)).(TFunc)
	if !ok || f.Src == "" {
		return nil
	}
	out := make([]Type, want)
	found := false
	for i := range out {
		out[i] = g.read(fieldSlot(g.lambdaRet(f.Src), i))
		found = found || out[i] != nil
	}
	if !found || slices.Contains(out, nil) {
		return nil
	}
	return out
}

// answering is the members of a gem's union that have a method of n's name: on any other the call raises
// NoMethodError, so it has no value to join. All of them when none has it.
func (g *typeGraph) answering(m *Method, n *parser.CallNode, members []Type) []Type {
	if m.File == nil || !g.c.gemFile(m.File) {
		return members
	}
	out := make([]Type, 0, len(members))
	for _, mem := range members {
		if tc, ok := mem.(TClass); ok && tc.C.metaOf == nil && tc.C.lookup(n.Name) == nil && tc.C.lookup("method_missing") == nil && g.universalRet(m, n) == nil {
			continue
		}
		out = append(out, mem)
	}
	if len(out) == 0 {
		return members
	}
	return out
}

// constGetOf is the class or module whose constant n looks up, `Converter` of `Converter.const_get(name)`; nil when n
// is no such call.
func (g *typeGraph) constGetOf(m *Method, n parser.Node) *Class {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != "const_get" || len(callArgs(call)) != 1 {
		return nil
	}
	switch call.Receiver.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
	default:
		return nil
	}
	if tc, ok := g.eval(m, call.Receiver).(TClass); ok {
		return tc.C.metaOf
	}
	return nil
}

// answersWithin reports whether a constant found through mod may answer a call with cm. A class method answers only for
// its own class and those under it, one of which must be inside mod or at the top level, where const_get also looks.
func (g *typeGraph) answersWithin(mod *Class, cm *Method) bool {
	if cm.Owner == nil || cm.Owner.metaOf == nil {
		return true // a constant may hold any object
	}
	for _, cls := range g.c.classList {
		if cls.meta == nil || strings.Contains(cls.RubyName, "::") && !strings.HasPrefix(cls.RubyName, mod.RubyName+"::") {
			continue
		}
		if e := cls.meta.lookup(cm.Name); e != nil && e.M == cm {
			return true
		}
	}
	return false
}

// noteNamedSend notes a gem's send whose name is a value (`send(mname, el)`, `send(@dispatcher[el.type], el)`), with
// arguments its method would take.
func (g *typeGraph) noteNamedSend(m *Method, n *parser.CallNode, ca []parser.Node) {
	if g.namedSends == nil {
		g.namedSends = map[*parser.CallNode]*File{}
	}
	if len(ca) < 2 || m.File == nil || !g.c.gemFile(m.File) || g.namedSends[n] != nil {
		return
	}
	if _, _, ok := namePattern(ca[0]); !ok {
		g.namedSends[n] = m.File
	}
}

// nameSends bounds the names of the noted sends once their receivers are typed (decision 509's walk), so that their
// arguments type the methods they reach as a written name's do (decision 353). It reports whether it bounded any: the
// methods holding them are queued again.
func (g *typeGraph) nameSends() bool {
	if len(g.namedSends) == 0 {
		return false
	}
	saved := g.c.sendNames
	g.c.sendNames = nil
	defer func() { g.c.sendNames = saved }() // code generation walks again, with the whole solve's types
	for n, f := range g.namedSends {
		names, ok := g.c.boundedSendNames(f, callArgs(n)[0])
		if !ok {
			continue
		}
		set := setOf(names...)
		if g.sendNames == nil {
			g.sendNames = map[*parser.CallNode]func(string) bool{}
		}
		g.sendNames[n] = func(name string) bool { return set[name] }
	}
	if g.sendNames == nil {
		return false
	}
	for _, m := range g.methods {
		g.enqueue(m)
	}
	return true
}
