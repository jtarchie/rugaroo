package compiler

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Copies of a method called with Strings of different encodings (#150, decision 657): `len_of("é".b)` and `len_of("é")`
// run two Go functions of one body, each parameter read in the encoding its callers give it. The walk makes them first
// (walkDef runs a def's body once more for each), so what a copy passes on may ask for a copy in turn.

const (
	encRounds    = 4  // walks after which a plan that still changes is dropped
	encCopiesPer = 3  // copies of one method: more encodings than that read as before
	encCopiesAll = 32 // and of a program's
)

// encPlan is the copies of a program's methods and the calls that run them.
type encPlan struct {
	copies map[strKey][]string // by def, the names of its copies
	calls  map[strKey]string   // by call, the copy it runs
}

func (p encPlan) same(q encPlan) bool {
	return maps.Equal(p.calls, q.calls) && maps.EqualFunc(p.copies, q.copies, slices.Equal[[]string])
}

// copyOf is the walk's def of a copy.
func (s *strFlow) copyOf(d *sfDef, name string) *sfDef {
	if c := s.bin.copied[d][name]; c != nil {
		return c
	}
	c := &sfDef{node: d.node, file: d.file, kws: map[string]int{}, rest: d.rest, owner: d.owner, copy: name}
	c.ret = s.place(sfPlace{kind: sfRet, name: s.places[d.ret].name, file: d.file, node: d.node, def: c, param: -1})
	if s.bin.copied[d] == nil {
		s.bin.copied[d] = map[string]*sfDef{}
	}
	s.bin.copied[d][name] = c
	return c
}

// encPlanFrom is the copies the solved encodings ask for: of a method one call gives a String in another encoding than
// UTF-8, which its parameter, shared with other calls, is not read in.
func (s *strFlow) encPlanFrom(encs map[int]string) encPlan {
	base := map[*sfDef]*sfDef{} // a copy's def as written
	for d, cs := range s.bin.copied {
		for _, c := range cs {
			base[c] = d
		}
	}
	type want struct {
		def  *sfDef
		name string
	}
	asks := map[strKey]want{}
	for _, c := range s.bin.calls {
		if len(c.user) == 0 && len(c.bound) != 1 || slices.ContainsFunc(c.raw, isSplat) || c.ctor {
			continue
		}
		var d *sfDef
		if len(c.user) == 1 {
			d = c.user[0]
		}
		for b := range c.bound {
			d = b
		}
		if d == nil {
			continue
		}
		if base[d] != nil {
			d = base[d]
		}
		if d.copy != "" || !s.encCopyable(d) {
			continue
		}
		var name strings.Builder
		differs := false
		for i := range min(len(c.args), len(d.params)) {
			enc := s.encOf(encs, c.args[i], func(p int) int { return p })
			if enc == "" || enc == encUTF8 {
				continue
			}
			name.WriteString("_" + strconv.Itoa(i) + strings.NewReplacer("-", "", "_", "").Replace(enc))
			differs = differs || encs[s.find(d.params[i])] != enc
		}
		if differs {
			asks[c.key] = want{d, "__enc" + name.String() + "_"}
		}
	}
	made := map[*sfDef][]string{}
	all := 0
	plan := encPlan{copies: map[strKey][]string{}, calls: map[strKey]string{}}
	keys := slices.SortedFunc(maps.Keys(asks), func(a, b strKey) int {
		return strings.Compare(a.file+a.copy, b.file+b.copy)*4 + min(1, max(-1, a.off-b.off))*2 + min(1, max(-1, a.len-b.len))
	})
	for _, k := range keys {
		w := asks[k]
		if !slices.Contains(made[w.def], w.name) {
			if len(made[w.def]) == encCopiesPer || all == encCopiesAll || s.bin.copied[w.def][w.name] != nil && !s.encUsed(s.bin.copied[w.def][w.name], encs) {
				continue
			}
			made[w.def] = append(made[w.def], w.name)
			all++
		}
		plan.calls[k] = w.name
	}
	for d, names := range made {
		slices.Sort(names)
		plan.copies[strKeyOf(d.file, d.node)] = names
	}
	return plan
}

// encUsed: the copy d reads a String in its encoding where UTF-8 would answer something else, or hands it on.
func (s *strFlow) encUsed(d *sfDef, encs map[int]string) bool {
	foreign := func(places []int) bool {
		return encMark{enc: s.encOf(encs, places, func(p int) int { return p })}.foreign()
	}
	if ret := s.find(d.ret); foreign([]int{ret}) || s.places[ret].elem != 0 && foreign([]int{s.places[ret].elem}) || s.places[ret].key != 0 && foreign([]int{s.places[ret].key}) {
		return true
	}
	for _, c := range s.bin.calls {
		if c.key.copy != d.copy || !encWithin(c.n, d.node) || c.file != d.file {
			continue
		}
		if foreign(c.recv) && (!encSafe[c.n.Name] || encCompares[c.n.Name] || encJoins[c.n.Name] || c.n.Name == "encode") {
			return true
		}
		if !encWriters[c.n.Name] && slices.ContainsFunc(c.args, foreign) {
			return true
		}
	}
	for _, p := range s.bin.pairs {
		if p[0].copy == d.copy && (foreign(s.bin.vals[p[0]]) || foreign(s.bin.vals[p[1]])) {
			return true
		}
	}
	return false
}

// encWriters write a String's bytes as they are.
var encWriters = setOf("puts", "print", "write", "<<", "binwrite", "syswrite", "raise")

func encWithin(n, in parser.Node) bool {
	a, b := n.GetLocation(), in.GetLocation()
	return a.StartOffset >= b.StartOffset && a.StartOffset < b.StartOffset+b.Length
}

// encCopyable: every caller of d is a call the walk follows, no other def shares its name, and its Go is one plain function.
func (s *strFlow) encCopyable(d *sfDef) bool {
	n := d.node
	if len(s.defs[n.Name]) != 1 || d.rest || n.Name == "initialize" || slices.Contains(s.attrs, d) || !isIdentName(n.Name) || strings.HasSuffix(n.Name, "=") {
		return false
	}
	if s.bin.symbols[n.Name] || s.bin.supers[n.Name] || n.Parameters != nil && (n.Parameters.Block != nil || n.Parameters.KeywordRest != nil) || containsYield(n.Body) {
		return false
	}
	m := s.c.methodOf(n)
	return m != nil && copyableMethod(m)
}

func containsYield(n parser.Node) bool {
	return n != nil && anyNode(n, func(x parser.Node) bool { _, ok := x.(*parser.YieldNode); return ok })
}

func copyableMethod(m *Method) bool {
	return len(m.TypeParams) == 0 && !m.Iterator && m.Block == nil && m.Kind == kindDef && m.poison == "" && (m.Owner == nil || m.Owner.metaOf != nil || m.Owner.isStruct() && !m.Owner.IsModule)
}

// methodOf is the method the program's def n made.
func (c *Compiler) methodOf(n *parser.DefNode) *Method {
	if m := c.topDefs[n.Name]; m != nil && m.Node == n {
		return m
	}
	for _, k := range c.classList {
		if m := k.Methods[n.Name]; m != nil && m.Node == n && m.Owner == k {
			return m
		}
		if k.meta != nil {
			if m := k.meta.Methods[n.Name]; m != nil && m.Node == n {
				return m
			}
		}
	}
	return nil
}

// addEncCopies adds the plan's copies beside their methods, which inference has typed.
func (c *Compiler) addEncCopies() {
	if len(c.encPlan.copies) == 0 {
		return
	}
	add := func(list []*Method, methods map[string]*Method) []*Method {
		for _, m := range list {
			if m.Node == nil || m.File == nil || m.File.isPrelude() || !copyableMethod(m) {
				continue
			}
			for _, name := range c.encPlan.copies[strKeyOf(m.File, m.Node)] {
				if methods[name+m.Name] != nil { // a metaclass is listed both ways
					continue
				}
				cp := *m
				cp.Name, cp.GoName, cp.encCopy, cp.aliasOf = name+m.Name, m.GoName+name, name, m.Name
				methods[cp.Name] = &cp
				list = append(list, &cp)
			}
		}
		return list
	}
	c.topDefList = add(c.topDefList, c.topDefs)
	for _, k := range c.classList {
		k.MethodList = add(k.MethodList, k.Methods)
		if k.meta != nil {
			k.meta.MethodList = add(k.meta.MethodList, k.meta.Methods)
		}
	}
}

// encCopyFor is the copy of e's method the call n runs, or e.
func (f *fctx) encCopyFor(n parser.Node, e *entry) *entry {
	if len(f.c.encPlan.calls) == 0 || f.c.binNodes == nil || f.f == nil {
		return e
	}
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != e.M.Name {
		return e
	}
	k := strKeyOf(f.f, call)
	if f.m != nil {
		k.copy = f.m.encCopy
	}
	name := f.c.encPlan.calls[k]
	if name == "" {
		return e
	}
	cp := f.c.topDefs[name+e.M.Name]
	if e.M.Owner != nil {
		cp = e.M.Owner.Methods[name+e.M.Name]
	}
	if cp == nil { // a pass before the copies are made
		return e
	}
	c := *e
	c.M = cp
	return &c
}

// shownName is the name m has in Ruby.
func shownName(m *Method) string {
	if m.encCopy != "" {
		return m.aliasOf
	}
	return m.Name
}
