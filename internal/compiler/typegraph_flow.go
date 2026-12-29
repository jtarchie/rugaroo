package compiler

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// RUGAROO_FLOW_LOCALS_MEASURE (count|1) reports, on stderr, what typing each local per assignment (the version reaching a read) would gain: `count` leaves the solve as it is, `1` lets a read answer its reaching version so the gain cascades (a what-if: pair it with RUGAROO_TYPEGRAPH_STOP).
// ponytail: unset, g.fl is nil and every hook returns at once; nothing uses the versions yet, so codegen is the same.

type flowPos struct {
	f   *File
	off int
}

type flowSite struct {
	m    *Method
	slot string
	base Type // what the read answers today
	ver  Type // the reaching version, nil when none
	why  string
}

type flowWriteRec struct {
	s   string
	any bool
}

type flowInfo struct {
	captured map[string]bool // written in a block or lambda it is not local to
	maxWrite map[string]int  // the last write's offset
}

type flowLocals struct {
	use     bool // reads answer versions
	ver     map[string]Type
	why     map[string]string // why a local has no (typed) version here
	noVer   map[string]int    // written in a loop being walked
	skip    int               // inside a class body: another scope sharing the method
	infos   map[*Method]*flowInfo
	written map[parser.Node][]string
	sites   map[flowPos]*flowSite
	recvAt  map[flowPos]bool
	writes  map[string]map[int]flowWriteRec
}

func newFlowLocals() *flowLocals {
	mode := os.Getenv("RUGAROO_FLOW_LOCALS_MEASURE")
	if mode == "" {
		return nil
	}
	return &flowLocals{use: mode != "count", ver: map[string]Type{}, why: map[string]string{}, noVer: map[string]int{}, infos: map[*Method]*flowInfo{}, written: map[parser.Node][]string{}, sites: map[flowPos]*flowSite{}, recvAt: map[flowPos]bool{}, writes: map[string]map[int]flowWriteRec{}}
}

func (g *typeGraph) flowKey(name string) string {
	if a, ok := g.shadowed[name]; ok {
		return a
	}
	return name
}

func flowNil(n parser.Node) bool { return n == nil || reflect.ValueOf(n).IsNil() }

// flowChildren is a node's children in the same scope of locals.
func flowChildren(n parser.Node) []parser.Node {
	switch x := n.(type) {
	case *exprNode:
		if flowNil(x.Node) {
			return nil
		}
		return []parser.Node{x.Node}
	case *classStmt:
		if len(x.scope) == 0 && !flowNil(x.Node) {
			return []parser.Node{x.Node}
		}
		return nil
	case *constInit:
		if x.k == nil || flowNil(x.k.Value) {
			return nil
		}
		return []parser.Node{x.k.Value}
	case *loadFile, *parser.DefNode, *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
		return nil
	}
	return n.CompactChildNodes()
}

func flowWriteName(n parser.Node) (string, bool) {
	switch x := n.(type) {
	case *parser.LocalVariableWriteNode:
		return x.Name, true
	case *parser.LocalVariableOperatorWriteNode:
		return x.Name, true
	case *parser.LocalVariableOrWriteNode:
		return x.Name, true
	case *parser.LocalVariableAndWriteNode:
		return x.Name, true
	case *parser.LocalVariableTargetNode:
		return x.Name, true
	}
	return "", false
}

func flowBlockLocals(n parser.Node) ([]string, bool) {
	switch x := n.(type) {
	case *parser.BlockNode:
		return x.Locals, true
	case *parser.LambdaNode:
		return x.Locals, true
	}
	return nil, false
}

// writtenIn is the locals of the scope n is in that n writes: a nested block's own locals are left out.
func (fl *flowLocals) writtenIn(n parser.Node) []string {
	if flowNil(n) {
		return nil
	}
	if w, ok := fl.written[n]; ok {
		return w
	}
	seen := map[string]bool{}
	var out []string
	var walk func(n parser.Node, hide map[string]bool)
	walk = func(n parser.Node, hide map[string]bool) {
		if flowNil(n) {
			return
		}
		if name, ok := flowWriteName(n); ok && !hide[name] && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
		if ls, ok := flowBlockLocals(n); ok && len(ls) > 0 {
			hide = maps.Clone(hide)
			if hide == nil {
				hide = map[string]bool{}
			}
			for _, l := range ls {
				hide[l] = true
			}
		}
		for _, c := range flowChildren(n) {
			walk(c, hide)
		}
	}
	walk(n, nil)
	fl.written[n] = out
	return out
}

func (fl *flowLocals) info(m *Method) *flowInfo {
	if in := fl.infos[m]; in != nil {
		return in
	}
	in := &flowInfo{captured: map[string]bool{}, maxWrite: map[string]int{}}
	fl.infos[m] = in
	var walk func(n parser.Node, depth int, locals []string)
	walk = func(n parser.Node, depth int, locals []string) {
		if flowNil(n) {
			return
		}
		if name, ok := flowWriteName(n); ok {
			in.maxWrite[name] = max(in.maxWrite[name], n.GetLocation().StartOffset)
			if depth > 0 && !slices.Contains(locals, name) {
				in.captured[name] = true
			}
		}
		if ls, ok := flowBlockLocals(n); ok {
			depth, locals = depth+1, ls
		}
		for _, c := range flowChildren(n) {
			walk(c, depth, locals)
		}
	}
	if m.Node != nil {
		walk(m.Node.Body, 0, nil)
	}
	return in
}

// kill leaves the key present and nil: absent is a local not written yet, whose narrowing still holds at a join.
func (fl *flowLocals) kill(key, why string) {
	fl.ver[key] = nil
	fl.why[key] = why
}

func (g *typeGraph) flowOn() bool { return g.fl != nil && g.fl.skip == 0 }

func (g *typeGraph) flowReset() {
	if g.fl != nil {
		g.fl.ver, g.fl.why, g.fl.noVer, g.fl.skip = map[string]Type{}, map[string]string{}, map[string]int{}, 0
	}
}

// flowScope walks another scope's statements (a class body) with the versions set aside.
func (g *typeGraph) flowScope() func() {
	if g.fl == nil {
		return func() {}
	}
	g.fl.skip++
	return func() { g.fl.skip-- }
}

func (g *typeGraph) flowKill(n parser.Node, why string) {
	if !g.flowOn() {
		return
	}
	for _, name := range g.fl.writtenIn(n) {
		g.fl.kill(g.flowKey(name), why)
	}
}

// flowLoop: a local written in a loop has one type through the loop and after it, until its next write outside.
func (g *typeGraph) flowLoop(n parser.Node) func() {
	if !g.flowOn() {
		return func() {}
	}
	fl := g.fl
	keys := make([]string, 0, 4)
	for _, name := range fl.writtenIn(n) {
		k := g.flowKey(name)
		keys = append(keys, k)
		fl.kill(k, "written in a loop")
		fl.noVer[k]++
	}
	return func() {
		for _, k := range keys {
			fl.noVer[k]--
			fl.kill(k, "written in a loop")
		}
	}
}

// flowBlock: a closure runs later and again, so an outer local keeps its version only when no write follows the block.
func (g *typeGraph) flowBlock(m *Method, start int) func() {
	if !g.flowOn() {
		return func() {}
	}
	fl := g.fl
	old := fl.ver
	in := fl.info(m)
	nv := make(map[string]Type, len(old))
	for k, t := range old {
		name, _, _ := strings.Cut(k, "@")
		if in.maxWrite[name] > start {
			fl.why[k] = "read in a closure, written after it"
			nv[k] = nil
			continue
		}
		nv[k] = t
	}
	fl.ver = nv
	return func() { fl.ver = old }
}

func (g *typeGraph) flowHasRetry(n parser.Node) bool {
	found := false
	var walk func(n parser.Node)
	walk = func(n parser.Node) {
		if flowNil(n) || found {
			return
		}
		if _, ok := n.(*parser.RetryNode); ok {
			found = true
			return
		}
		for _, c := range flowChildren(n) {
			walk(c)
		}
	}
	walk(n)
	return found
}

type flowBranch struct {
	g    *typeGraph
	nar  map[string]Type
	keys []string
	name map[string]string
	pre  map[string]Type
	ends []map[string]Type
}

// flowBranch opens a join: arms are the alternatives that may write.
func (g *typeGraph) flowBranch(arms ...parser.Node) *flowBranch {
	if !g.flowOn() {
		return nil
	}
	b := &flowBranch{g: g, pre: maps.Clone(g.fl.ver), nar: g.nar, name: map[string]string{}}
	for _, a := range arms {
		for _, name := range g.fl.writtenIn(a) {
			if k := g.flowKey(name); !slices.Contains(b.keys, k) {
				b.keys = append(b.keys, k)
				b.name[k] = name
			}
		}
	}
	return b
}

func (b *flowBranch) arm(div bool, f func() Type) Type {
	if b == nil {
		return f()
	}
	b.g.fl.ver = maps.Clone(b.pre)
	t := f()
	if !div {
		b.ends = append(b.ends, b.g.fl.ver)
	}
	return t
}

// fall is the path that takes no arm.
func (b *flowBranch) fall() {
	if b != nil {
		b.ends = append(b.ends, b.pre)
	}
}

func (b *flowBranch) done() {
	if b == nil {
		return
	}
	g, fl := b.g, b.g.fl
	fl.ver = maps.Clone(b.pre)
	if len(b.ends) == 0 || len(b.keys) == 0 {
		return
	}
	why := g.joinWhy
	for _, k := range b.keys {
		var j Type
		missing, typedSide := false, false
		for _, e := range b.ends {
			t, written := e[k]
			if !written { // an arm that does not write it: what the branch started with
				t = b.nar[b.name[k]]
			}
			if _, isF := t.(TFunc); t == nil || isF { // a lambda's join aliases its slots: not while only measuring
				missing = true
				break
			}
			typedSide = typedSide || !flowAny(t)
			if j == nil {
				j = t
			} else {
				j = g.join(j, t)
			}
		}
		switch {
		case missing:
			fl.ver[k] = nil
			if fl.why[k] == "" {
				fl.why[k] = "a side of a branch has no version"
			}
		case flowAny(j) && typedSide:
			fl.ver[k] = j
			fl.why[k] = "merged at a branch join with an untyped side"
		default:
			fl.ver[k] = j
			if !flowAny(j) {
				delete(fl.why, k)
			}
		}
	}
	g.joinWhy = why
	if fl.use && len(g.nar) > 0 { // a narrowing ended by a write in an arm does not come back after the branch
		var nar map[string]Type
		for _, k := range b.keys {
			if _, ok := g.nar[b.name[k]]; ok {
				if nar == nil {
					nar = maps.Clone(g.nar)
				}
				delete(nar, b.name[k])
			}
		}
		if nar != nil {
			g.nar = nar
		}
	}
}

func flowDiverges(n parser.Node) bool {
	switch x := n.(type) {
	case *parser.StatementsNode:
		return diverges(x)
	case *parser.ElseNode:
		return diverges(x.Statements)
	}
	return false
}

func (g *typeGraph) flowWrite(m *Method, name string, v Type, off int) {
	if !g.flowOn() {
		return
	}
	fl := g.fl
	key := g.flowKey(name)
	if g.resolved {
		slot := g.localSlot(m, name)
		if fl.writes[slot] == nil {
			fl.writes[slot] = map[int]flowWriteRec{}
		}
		if v != nil {
			fl.writes[slot][off] = flowWriteRec{s: tgString(v), any: flowAny(v)}
		}
	}
	switch {
	case fl.info(m).captured[name]:
		fl.kill(key, "written in a closure")
	case fl.noVer[key] > 0:
		fl.kill(key, "written in a loop")
	case v == nil:
		fl.kill(key, "value not known")
	default:
		fl.ver[key] = v
		if flowAny(v) {
			fl.why[key] = "an untyped value assigned"
		} else {
			delete(fl.why, key)
		}
	}
}

// flowOpWrite is `x ||= v`, `x &&= v` (v the value alone) or `x += v` (v the operator's result).
func (g *typeGraph) flowOpWrite(m *Method, n parser.Node, name string, val parser.Node, v Type) {
	if !g.flowOn() {
		return
	}
	g.flowKill(val, "written in a conditional value")
	off := n.GetLocation().StartOffset
	if _, ok := n.(*parser.LocalVariableOperatorWriteNode); ok {
		g.flowWrite(m, name, v, off)
		return
	}
	cur, has := g.fl.ver[g.flowKey(name)]
	if _, isF := cur.(TFunc); !has || cur == nil || v == nil || isF {
		why := g.fl.why[g.flowKey(name)]
		g.flowWrite(m, name, nil, off)
		if why != "" {
			g.fl.why[g.flowKey(name)] = why
		}
		if g.resolved && v != nil {
			g.fl.writes[g.localSlot(m, name)][off] = flowWriteRec{s: tgString(v), any: flowAny(v)}
		}
		return
	}
	if _, ok := n.(*parser.LocalVariableOrWriteNode); ok {
		if o, ok := cur.(TOpt); ok {
			cur = o.Elem
		}
		if isNil(cur) {
			g.flowWrite(m, name, v, off)
			return
		}
	}
	why := g.joinWhy
	j := g.join(cur, v)
	g.joinWhy = why
	g.flowWrite(m, name, j, off)
}

func (g *typeGraph) flowRecv(m *Method, n parser.Node) {
	if g.fl == nil || m.File == nil || flowNil(n) {
		return
	}
	if r, ok := n.(*parser.LocalVariableReadNode); ok {
		g.fl.recvAt[flowPos{m.File, r.Location.StartOffset}] = true
	}
}

func flowAny(v Type) bool { return isAny(stripOpt(v)) }

func flowTyped(v Type) bool { return v != nil && !holdsUnknown(v) && !flowAny(v) }

func (g *typeGraph) flowRead(m *Method, n *parser.LocalVariableReadNode) Type {
	last := g.last
	base := g.localRead(m, n)
	fl := g.fl
	if fl.skip > 0 {
		return base
	}
	if _, ok := g.nar[n.Name]; ok {
		return base
	}
	if n.Name == blockName(m) && m.Owner != nil {
		return base
	}
	key := g.flowKey(n.Name)
	v := fl.ver[key]
	why := fl.why[key]
	if flowTyped(v) && base != nil && holdsUnion(v) && !holdsUnion(base) { // the slot left a use out (decision 150)
		v, why = nil, "the join is a union the slot demoted"
	}
	if v != nil && holdsUnknown(v) {
		v, why = nil, "an empty literal filled later"
	}
	if g.resolved && m.File != nil {
		fl.sites[flowPos{m.File, n.Location.StartOffset}] = &flowSite{m: m, slot: g.localSlot(m, n.Name), base: base, ver: v, why: why}
	}
	if fl.use && flowTyped(v) {
		g.last = last
		return v
	}
	return base
}

func (g *typeGraph) flowBucket(m *Method) int {
	switch {
	case m.File.isPrelude():
		return 2
	case g.c.gemFile(m.File):
		return 0
	}
	return 1
}

type flowCount struct{ reads, recv [3]int }

func (c *flowCount) add(b int, recv bool) {
	c.reads[b]++
	if recv {
		c.recv[b]++
	}
}

func (c *flowCount) String() string {
	return fmt.Sprintf("reads %d (gem %d, user %d, core %d); receivers %d (gem %d, user %d, core %d)", c.reads[0]+c.reads[1]+c.reads[2], c.reads[0], c.reads[1], c.reads[2], c.recv[0]+c.recv[1]+c.recv[2], c.recv[0], c.recv[1], c.recv[2])
}

func (g *typeGraph) flowReport() { //nolint:cyclop,funlen,gocognit // a measurement's report
	fl := g.fl
	if fl == nil {
		return
	}
	var all, versioned, gainAny, gainAnyMulti, gainNil, gainUnion, nilVer, fallback, fallbackTyped flowCount
	reasons := map[string]*[2]flowCount{}
	methods := map[*Method]int{}
	typedWrite := func(slot string) bool {
		for _, w := range fl.writes[slot] {
			if !w.any && w.s != "nil" {
				return true
			}
		}
		return false
	}
	for pos, s := range fl.sites {
		b, recv := g.flowBucket(s.m), fl.recvAt[pos]
		all.add(b, recv)
		if s.ver != nil {
			versioned.add(b, recv)
		}
		baseAny := s.base == nil || isAny(s.base)
		typed := flowTyped(s.ver) && !isNil(s.ver)
		switch {
		case baseAny && typed:
			gainAny.add(b, recv)
			if len(fl.writes[s.slot]) > 1 {
				gainAnyMulti.add(b, recv)
			}
			if show := os.Getenv("RUGAROO_FLOW_LOCALS_SITES"); show != "" && strings.Contains(s.slot, show) {
				fmt.Fprintf(os.Stderr, "rugaroo: flow site: %s %s recv=%v writes=%d version %s\n", srcPos{pos.f, pos.f.line(pos.off)}, s.slot, recv, len(fl.writes[s.slot]), tgString(s.ver))
			}
			if recv {
				methods[s.m]++
			}
		case baseAny && s.ver != nil && isNil(s.ver):
			nilVer.add(b, recv)
		case baseAny:
			why := s.why
			if why == "" {
				why = "no write reaches it (a parameter, a block parameter)"
			}
			if reasons[why] == nil {
				reasons[why] = &[2]flowCount{}
			}
			fallback.add(b, recv)
			reasons[why][0].add(b, recv)
			if typedWrite(s.slot) {
				fallbackTyped.add(b, recv)
				reasons[why][1].add(b, recv)
			}
		case isOpt(s.base) && typed && !isOpt(s.ver):
			gainNil.add(b, recv)
		case holdsUnion(s.base) && typed && !holdsUnion(s.ver):
			gainUnion.add(b, recv)
		}
	}
	mode := "count"
	if fl.use {
		mode = "use"
	}
	out := func(f string, a ...any) { fmt.Fprintf(os.Stderr, "rugaroo: flow locals: "+f+"\n", a...) }
	out("mode %s: local read sites: %s", mode, &all)
	out("with a version reaching: %s", &versioned)
	out("untyped -> typed: %s", &gainAny)
	out("  of those, the local has 2+ write sites: %s", &gainAnyMulti)
	out("nilable -> non-nil: %s", &gainNil)
	out("union -> one class: %s", &gainUnion)
	out("untyped -> nil version: %s", &nilVer)
	out("untyped, no typed version: %s", &fallback)
	out("  of those, the local has a typed write: %s", &fallbackTyped)
	rs := slices.Sorted(maps.Keys(reasons))
	for _, r := range rs {
		out("  reason %q: %s", r, &reasons[r][0])
		out("    with a typed write: %s", &reasons[r][1])
	}
	locals, multi, mixed := 0, 0, 0
	for _, ws := range fl.writes {
		kinds := map[string]bool{}
		anyW, typedW := false, false
		for _, w := range ws {
			kinds[w.s] = true
			anyW, typedW = anyW || w.any, typedW || !w.any
		}
		locals++
		if len(kinds) > 1 {
			multi++
			if anyW && typedW {
				mixed++
			}
		}
	}
	out("locals written: %d; with 2+ writes of different types: %d (untyped and typed mixed: %d)", locals, multi, mixed)
	ms := slices.Collect(maps.Keys(methods))
	sort.Slice(ms, func(i, j int) bool {
		if methods[ms[i]] != methods[ms[j]] {
			return methods[ms[i]] > methods[ms[j]]
		}
		return walkKey(ms[i]) < walkKey(ms[j])
	})
	for _, m := range ms[:min(len(ms), 10)] {
		out("top receivers gained: %d %s (%s)", methods[m], walkKey(m), srcPos{m.File, m.File.line(m.Node.Location.StartOffset)})
	}
}
