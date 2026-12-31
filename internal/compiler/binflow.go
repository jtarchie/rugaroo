package compiler

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Decision 352's binary flavor across methods (#150). A program's final pass notes, for each String call of user code,
// what makes its value binary (binFact). When some call makes a binary String, the walk of decision 543 (strFlow) says
// where user code's Strings go, and the expressions whose every origin is a binary String are found from its edges
// (binSolve). If the pass read one of those as text, the program is compiled once more with them marked (binNodes).
// A flow the walk does not follow counts as text, so a value is only ever read as bytes when MRI does.

// binFact is what a call's String result owes its flavor to.
type binFact uint8

const (
	binNever    binFact = iota + 1 // text, or not known
	binAlways                      // `.b`, File.binread, ...: whatever its operands are
	binIfRecv                      // binary when its receiver is: `s.byteslice(0, 2)`, `s[0]`
	binIfJoined                    // `a + b`: when both are, ASCII literals aside
)

// binNote is one program's facts, and what the pass already read as binary.
type binNote struct {
	facts map[strKey]binFact
	read  map[strKey]bool
	made  bool // some call always makes a binary String
}

func (f *fctx) binNoting() bool {
	return f.pass == 2 && !f.c.round && !f.f.isPrelude() && !f.c.gemFile(f.f)
}

// noteBinFact records the fact of the call n to m, whose value is out; two that disagree (one per class of a union) are
// binNever.
func (f *fctx) noteBinFact(n parser.Node, m *Method, args []parser.Node, recv, out expr) {
	if _, ok := n.(*parser.CallNode); !ok || !f.binNoting() || !isClass(stripOpt(out.typ), "String") {
		return
	}
	k := strKeyOf(f.f, n)
	if f.binNoted == k { // by the overload's twin this call ran instead (decision 12)
		return
	}
	f.binNoted = k
	fact := binNever
	twin := "__bin_" + overloadBase(m.Name)
	if t, ok := strings.CutPrefix(m.Name, "__"); ok {
		twin = "__bin_" + t
	}
	str := isClass(stripOpt(recv.typ), "String")
	switch {
	case readAll(m, args):
	case m.binary == 1:
		fact = binAlways
	case m.binary == 2:
		fact = binIfRecv
	case str && m.Name == "+":
		fact = binIfJoined
	case str && m.Owner != nil:
		if e := m.Owner.lookup(twin); e != nil && e.M.binary == 1 {
			fact = binIfRecv
		}
	}
	f.noteFact(n, fact)
	f.c.binNote.made = f.c.binNote.made || fact == binAlways && m.Name != "__new_0"
}

// noteFact records n's fact.
func (f *fctx) noteFact(n parser.Node, fact binFact) {
	if !f.binNoting() {
		return
	}
	b, k := &f.c.binNote, strKeyOf(f.f, n)
	if b.facts == nil {
		b.facts, b.read = map[strKey]binFact{}, map[strKey]bool{}
	}
	if old := b.facts[k]; old != 0 && old != fact {
		fact = binNever
	}
	b.facts[k] = fact
}

// binMark reads n's value as bytes when the flow says every String it may be is binary.
func (f *fctx) binMark(n parser.Node, e expr) expr {
	if f.c.binNodes == nil && !e.bin || n == nil || f.f.isPrelude() {
		return e
	}
	if !e.bin && isClass(stripOpt(e.typ), "String") && !e.lit && f.c.binNodes[strKeyOf(f.f, n)] {
		e.bin = true
	}
	if e.bin && f.binNoting() && f.c.binNote.read != nil {
		f.c.binNote.read[strKeyOf(f.f, n)] = true
	}
	return e
}

// compileBin is a compiled program once more with the binary Strings its flow found marked, when there are any.
func compileBin(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, out []byte, err error) ([]byte, error) {
	nodes := opts.binNodes
	if err != nil || len(nodes) == 0 {
		return out, err
	}
	warnings, skipped, goFuncs := opts.warnings, opts.skipped, opts.goFuncs
	opts.warnings, opts.skipped, opts.goFuncs, opts.refineIn = nil, nil, nil, nil
	opts.strSeen = &[]strKey{}
	defer func() { opts.strSeen = nil }()
	if opts.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: binary Strings: %d expressions, compiling again\n", len(nodes))
	}
	opts.binMarked = nodes
	again, err := compileWith(ctx, preludeFS, sources, opts, opts.dynEvery)
	opts.binMarked = nil
	if err != nil { // the first program stands, reading them as text
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: binary Strings: %v\n", err)
		}
		opts.warnings, opts.skipped, opts.goFuncs = warnings, skipped, goFuncs
		return out, nil
	}
	return again, nil
}

// binWalk is what strFlow keeps for binSolve beside its places and edges.
type binWalk struct {
	vals    map[strKey][]int // each node's places
	calls   []*sfCall
	callOf  map[*parser.CallNode]*sfCall
	made    map[int]bool  // a place that is a binary String itself
	need    map[int][]int // one that is binary when these are
	lost    map[int]bool  // a container that may be given an element, or changed, where the walk does not see
	edits   []binEdit
	symbols map[string]bool // every Symbol literal but a Hash key: it may name a method to call
	supers  map[string]bool // methods whose body calls super
	unbound map[*sfDef]bool // methods given arguments the walk does not follow
	giveUp  bool
}

// binEdit is a String changed in place: it stays binary only if what it takes is.
type binEdit struct {
	recv, args []int
	text       bool
}

// binFlow finds the expressions to read as bytes and warns of the calls that read a binary String as text.
func (c *Compiler) binFlow() map[strKey]bool {
	if !c.binNote.made || c.binNodes != nil {
		return nil
	}
	s := c.newStrFlow()
	b := &binWalk{vals: map[strKey][]int{}, callOf: map[*parser.CallNode]*sfCall{}, made: map[int]bool{}, need: map[int][]int{}, lost: map[int]bool{},
		symbols: map[string]bool{}, supers: map[string]bool{}, unbound: map[*sfDef]bool{}}
	s.bin = b
	var files []*File
	for _, uf := range c.userFiles {
		if uf.Root != nil && !uf.isPrelude() && !c.gemFile(uf) {
			files = append(files, uf)
			b.names(uf.Root)
		}
	}
	s.walk(files)
	if b.giveUp {
		return nil
	}
	bin := s.binSolve()
	out := map[strKey]bool{}
	fresh := false
	for k, places := range b.vals {
		if len(places) > 0 && !slices.ContainsFunc(places, func(p int) bool { return !bin[s.find(p)] }) {
			out[k] = true
			fresh = fresh || !c.binNote.read[k]
		}
	}
	s.binWarn(bin)
	if !fresh {
		return nil
	}
	return out
}

// names collects the Symbols that may name a method, and the methods that call super.
func (b *binWalk) names(root parser.Node) {
	keys := map[parser.Node]bool{}
	walkNode(root, func(n parser.Node) (bool, bool) {
		switch n := n.(type) {
		case *parser.AssocNode:
			keys[n.Key] = true
		case *parser.CallNode:
			if n.Receiver == nil && (sfAttrMacros[n.Name] || n.Name == "private" || n.Name == "public" || n.Name == "protected") {
				for _, a := range callArgs(n) {
					keys[a] = true
				}
			}
		case *parser.SymbolNode:
			if !keys[n] {
				b.symbols[n.Unescaped.Value] = true
			}
		case *parser.DefNode:
			if anyNode(n, func(x parser.Node) bool {
				switch x.(type) {
				case *parser.SuperNode, *parser.ForwardingSuperNode:
					return true
				}
				return false
			}) {
				b.supers[n.Name] = true
			}
		}
		return false, true
	})
}

// binContainerOps are the Array and Hash methods that give a container no element the walk does not see, and keep none
// of its own where it does not look.
var binContainerOps = setOf("[]", "first", "last", "pop", "shift", "fetch", "delete_at", "at", "dig", "min", "max", "sample", "size", "length", "count", "empty?", "any?",
	"all?", "none?", "each", "each_with_index", "each_index", "each_key", "each_value", "each_pair", "map", "collect", "select", "filter", "reject", "find", "detect", "sum", "reverse_each",
	"flat_map", "sort_by", "min_by", "max_by", "partition", "group_by", "find_index", "index", "take_while", "drop_while", "take", "drop", "uniq", "compact", "to_a", "reverse",
	"sort", "values", "keys", "key?", "has_key?", "include?", "member?", "join", "inspect", "to_s", "dup", "freeze", "frozen?", "nil?", "is_a?", "==", "!=", "clear", "delete",
	"<<", "push", "append", "unshift", "prepend", "[]=", "store", "insert", "+", "each_with_object", "tap", "itself", "class", "hash", "pack")

// binStores are those whose arguments become elements, which the walk follows.
var binStores = setOf("<<", "push", "append", "unshift", "prepend", "[]=", "store", "insert", "+")

// binReaders only look at their arguments.
var binReaders = setOf("p", "pp", "puts", "print", "==", "!=", "include?", "member?", "raise")

// eval notes the places of every node's value, and what binSolve must know that the walk's edges do not say.
func (b *binWalk) eval(s *strFlow, n parser.Node) []int {
	if n == nil {
		return nil
	}
	out := s.eval0(n)
	switch n := n.(type) {
	case *parser.LocalVariableTargetNode, *parser.InstanceVariableTargetNode: // a pattern's, a rescue's, a for loop's
		for _, id := range out {
			s.edge(s.opaque(n), id)
		}
	case *parser.LocalVariableOperatorWriteNode:
		b.opWrite(s, n, n.BinaryOperator, n.Value, out)
	case *parser.InstanceVariableOperatorWriteNode:
		b.opWrite(s, n, n.BinaryOperator, n.Value, out)
	case *parser.IndexOperatorWriteNode:
		b.lose(b.of(s, n.Receiver))
	case *parser.IndexOrWriteNode:
		b.lose(b.of(s, n.Receiver))
	case *parser.IndexAndWriteNode:
		b.lose(b.of(s, n.Receiver))
	case *parser.YieldNode:
		if n.Arguments != nil {
			for _, a := range n.Arguments.Arguments {
				b.lose(b.of(s, a))
			}
		}
	case *parser.HashNode:
		b.splatHash(n.Elements, out)
	case *parser.KeywordHashNode:
		b.splatHash(n.Elements, out)
	case *parser.CallNode:
		out = b.call(s, n, out)
	}
	k := strKeyOf(s.file, n)
	b.vals[k] = append(b.vals[k], out...)
	return out
}

func (b *binWalk) of(s *strFlow, n parser.Node) []int {
	if n == nil {
		return nil
	}
	return b.vals[strKeyOf(s.file, n)]
}

func (b *binWalk) lose(places []int) {
	for _, p := range places {
		b.lost[p] = true
	}
}

func (b *binWalk) splatHash(elems []parser.Node, out []int) {
	if slices.ContainsFunc(elems, func(e parser.Node) bool { _, ok := e.(*parser.AssocSplatNode); return ok }) {
		b.lose(out)
	}
}

// opWrite is `s += x`, whose new String is binary when s and x are, and `s <<= x`.
func (b *binWalk) opWrite(s *strFlow, n parser.Node, op string, value parser.Node, out []int) {
	if len(out) != 1 {
		return
	}
	args := b.of(s, value)
	if op == "<<" {
		b.edits = append(b.edits, binEdit{recv: out, args: binTaken(value, args)})
		return
	}
	in := s.in[out[0]]
	if op != "+" || len(in) == 0 {
		return
	}
	if f := in[len(in)-1]; s.places[f].kind == sfFresh && s.places[f].node == n {
		b.need[f] = append(slices.Clone(out), binTaken(value, args)...)
	}
}

// binTaken is the places whose flavor an operand brings: none for an ASCII literal.
func binTaken(n parser.Node, places []int) []int {
	if s, ok := n.(*parser.StringNode); ok && isASCII(s.Unescaped.Value) {
		return nil
	}
	return places
}

// call notes a call's fact and the edits it makes, and answers the places of its value.
func (b *binWalk) call(s *strFlow, n *parser.CallNode, out []int) []int {
	c := b.callOf[n]
	fact := s.c.binNote.facts[strKeyOf(s.file, n)]
	if c == nil {
		if fact == binAlways {
			return b.maker(s, n, nil, false)
		}
		return out
	}
	b.edit(s, c)
	b.escapes(s, c)
	switch {
	case strSelfReturns[n.Name] || fact == 0 || fact == binNever:
		if n.Name == "fetch" && (len(c.raw) > 1 || n.Block != nil) { // the default
			return append(slices.Clone(out), s.opaque(n)...)
		}
		return out
	case fact == binAlways:
		return b.maker(s, n, nil, false)
	case len(c.recv) == 0:
		return b.maker(s, n, s.opaque(n), true)
	case fact == binIfJoined && len(c.raw) == 1:
		return b.maker(s, n, append(slices.Clone(c.recv), binTaken(c.raw[0], c.args[0])...), true)
	}
	return b.maker(s, n, c.recv, true)
}

// maker is the place of a new String made by n: binary, or as the places in need are.
func (b *binWalk) maker(s *strFlow, n parser.Node, need []int, as bool) []int {
	at := s.opaque(n)
	if as {
		b.need[at[0]] = need
	} else {
		b.made[at[0]] = true
	}
	return at
}

// edit notes a String changed in place.
func (b *binWalk) edit(s *strFlow, c *sfCall) {
	n := c.n
	if n.Receiver == nil {
		return
	}
	e := binEdit{recv: c.recv}
	switch {
	case n.Name == "force_encoding":
		e.text = len(c.raw) != 1 || !binaryEncodingArg(s.file, c.raw[0])
	case n.Name == "encode!" || n.Name == "unicode_normalize!" || n.Name == "scrub!":
		e.text = true
	case strAppendFamily[n.Name] || strEditNames[n.Name] || n.Name == "insert" || n.Name == "prepend" || strings.HasSuffix(n.Name, "!") && n.Name != "!":
		e.text = n.Name == "replace"
		for i, a := range c.raw {
			e.args = append(e.args, binTaken(a, c.args[i])...)
		}
		if n.Block != nil {
			e.args = append(e.args, s.opaque(n)...)
		}
	default:
		return
	}
	b.edits = append(b.edits, e)
}

// escapes marks the containers a call may change, or keep and change later, where the walk does not see.
func (b *binWalk) escapes(s *strFlow, c *sfCall) {
	n := c.n
	if n.Receiver != nil && !binContainerOps[n.Name] {
		b.lose(c.recv)
	}
	if n.Name == "new" {
		b.unboundNew(s, c)
	}
	for _, a := range c.raw {
		if kh, ok := a.(*parser.KeywordHashNode); ok && slices.ContainsFunc(kh.Elements, func(e parser.Node) bool { _, ok := e.(*parser.AssocSplatNode); return ok }) {
			b.symbols[calledDef(n.Name)] = true // its keywords are not matched to parameters
		}
	}
	if _, computed := firstArg(c.raw).(*parser.SymbolNode); sfDynNames[n.Name] && !computed {
		b.giveUp = true // it may call any method
	}
	if len(c.user) > 0 || n.Receiver == nil && binReaders[n.Name] || n.Receiver != nil && (binStores[n.Name] || binReaders[n.Name]) {
		return
	}
	for _, a := range c.args {
		b.lose(a)
	}
	for _, a := range c.kw {
		b.lose(a)
	}
}

func calledDef(name string) string {
	if name == "new" {
		return "initialize"
	}
	return name
}

// unboundNew: `C.new(x) { }` and a bare `new(x)`, whose arguments the walk gives no initialize.
func (b *binWalk) unboundNew(s *strFlow, c *sfCall) {
	if len(s.defs["new"]) > 0 { // `def self.new`: what initialize gets is its business
		b.giveUp = true
	}
	if c.ctor {
		return
	}
	in := *c
	in.user = s.defs["initialize"]
	for _, d := range s.ctorCallees(&in) {
		b.unbound[d] = true
	}
}

// binSolve is the places every String of which is binary.
func (s *strFlow) binSolve() map[int]bool {
	b := s.bin
	from, both := map[int][]int{}, map[int][]int{}
	for _, e := range s.edges {
		a, z := s.find(e.from), s.find(e.to)
		if a != z {
			from[z] = append(from[z], a)
			both[a], both[z] = append(both[a], z), append(both[z], a)
		}
	}
	for p, need := range b.need {
		from[s.find(p)] = append(from[s.find(p)], need...)
	}
	flow := map[int][]int{} // before the edits, which say nothing of a container
	for p, in := range from {
		flow[p] = slices.Clone(in)
	}
	text := map[int]bool{}
	s.binEdits(from, both, text)
	unseen := s.binUnseen(flow)
	held := map[int][]int{} // an element's containers
	for p := range s.places {
		if p != 0 && s.places[p].elem != 0 {
			e := s.find(s.places[p].elem)
			held[e] = append(held[e], p)
		}
	}
	made, asNeeded := map[int]bool{}, map[int]bool{}
	for p := range b.made {
		made[s.find(p)] = true
	}
	for p := range b.need {
		asNeeded[s.find(p)] = true
	}
	no := map[int]bool{}
	for p := range s.places {
		if p == 0 || s.find(p) != p {
			continue
		}
		pl := s.places[p]
		bare := pl.kind == sfOpaque || pl.kind == sfFresh
		switch {
		case text[p], unseen(p), bare && !made[p] && !asNeeded[p], !bare && len(from[p]) == 0:
			no[p] = true
		case pl.kind == sfElem || len(held[p]) > 0:
			no[p] = slices.ContainsFunc(held[p], func(q int) bool { return s.binLost(q, flow, unseen) })
		}
	}
	for changed := true; changed; {
		changed = false
		for p, in := range from {
			if !no[p] && slices.ContainsFunc(in, func(q int) bool { return no[s.find(q)] }) {
				no[p], changed = true, true
			}
		}
	}
	yes := map[int]bool{} // and some binary String does get there
	for p := range made {
		yes[p] = !no[p]
	}
	for changed := true; changed; {
		changed = false
		for p, in := range from {
			if !no[p] && !yes[p] && slices.ContainsFunc(in, func(q int) bool { return yes[s.find(q)] }) {
				yes[p], changed = true, true
			}
		}
	}
	return yes
}

// binEdits gives every name of a String changed in place what the change brings.
func (s *strFlow) binEdits(from, both map[int][]int, text map[int]bool) {
	for _, e := range s.bin.edits {
		if !e.text && len(e.args) == 0 {
			continue
		}
		seen := map[int]bool{}
		todo := slices.Clone(e.recv)
		for len(todo) > 0 {
			p := s.find(todo[len(todo)-1])
			todo = todo[:len(todo)-1]
			if seen[p] {
				continue
			}
			seen[p] = true
			text[p] = text[p] || e.text
			from[p] = append(from[p], e.args...)
			todo = append(todo, both[p]...)
		}
	}
}

// binUnseen reports the places a String may reach where the walk does not see: a parameter of a method something other
// than a followed call may run, an ivar of an object not all the program's own, a variable assigned by name.
func (s *strFlow) binUnseen(from map[int][]int) func(int) bool {
	loose := map[string]bool{} // ivars assigned where the walk does not know whose they are: define_method, instance_eval
	for p, pl := range s.places {
		if pl.kind == sfIvar && pl.owner == "" && len(from[s.find(p)]) > 0 {
			loose[pl.name] = true
		}
	}
	calls, selfCalls := s.c.binOutsideCalls()
	known := map[string][]*Class{}
	library := func(k string) ([]*Class, bool) { // the superclasses and modules that are not the program's, but Object's; false when k is not known
		k = strings.TrimSuffix(k, ".self")
		cls := s.c.classes[k]
		if cls == nil {
			return nil, false
		}
		if _, ok := known[k]; !ok {
			known[k] = slices.DeleteFunc(slices.Clone(cls.ancestors()), func(a *Class) bool {
				return a.RubyName == "Object" || a.RubyName == "Kernel" || a.RubyName == "BasicObject" || s.programClass(a.RubyName)
			})
		}
		return known[k], true
	}
	ivar := func(pl sfPlace) bool {
		libs, ok := library(pl.owner)
		return !ok || loose[pl.name] || slices.ContainsFunc(libs, func(k *Class) bool { return k.Ivars[pl.name] != nil }) ||
			slices.ContainsFunc(s.reflect, func(r sfReflect) bool { return r.name == "" || r.name == pl.name })
	}
	return s.binPlaceUnseen(ivar, func(d *sfDef) bool {
		name := d.node.Name
		switch {
		case s.bin.symbols[name], s.bin.symbols[strings.TrimSuffix(name, "=")] && slices.Contains(s.attrs, d), s.bin.supers[name], s.bin.unbound[d]:
			return true
		case d.owner == "":
			return false
		}
		libs, ok := library(d.owner)
		return !ok || !s.placed(d) || calls[name] || !isIdentName(name) || len(libs) > 0 && selfCalls[name]
	})
}

// binPlaceUnseen answers by a place's kind, with ivar for an instance variable and def for a method's parameter.
func (s *strFlow) binPlaceUnseen(ivar func(sfPlace) bool, def func(*sfDef) bool) func(int) bool {
	return func(p int) bool {
		pl := s.places[p]
		switch pl.kind {
		case sfLocal:
			return pl.def != nil && def(pl.def)
		case sfIvar:
			return ivar(pl)
		case sfStatic:
			return pl.name == "" || pl.name[0] < 'A' || pl.name[0] > 'Z' || s.bin.symbols[pl.name]
		case sfAnon: // what a method yields: its block parameter may be called with something else
			if y, ok := pl.node.(*parser.YieldNode); ok {
				return s.bin.blockCalled(s, pl.file, y)
			}
		case sfRet, sfElem, sfFresh, sfOpaque:
		}
		return false
	}
}

// blockCalled: the def y is in names its block, so `blk.call(x)` may pass it what no yield does.
func (b *binWalk) blockCalled(s *strFlow, f *File, y *parser.YieldNode) bool {
	at := y.Location.StartOffset
	for d, sd := range s.byNode {
		if sd.file == f && d.Location.StartOffset <= at && at < d.Location.StartOffset+d.Location.Length && d.Parameters != nil && d.Parameters.Block != nil {
			return true
		}
	}
	return false
}

// binLost: the container q may hold an element that came where the walk does not see.
func (s *strFlow) binLost(q int, from map[int][]int, unseen func(int) bool) bool {
	pl := s.places[q]
	if s.bin.lost[q] || unseen(q) || pl.kind == sfOpaque {
		return true
	}
	if call, ok := pl.node.(*parser.CallNode); ok {
		switch pl.kind {
		case sfFresh:
			return !sfSameElems[call.Name] && len(from[s.find(s.places[q].elem)]) > 0
		case sfAnon:
			if call.Name == "new" && (call.Arguments != nil || call.Block != nil) { // Array.new(2, "x"), Hash.new("x")
				return true
			}
		case sfLocal, sfRet, sfElem, sfOpaque, sfIvar, sfStatic:
		}
	}
	return slices.ContainsFunc(from[s.find(q)], func(o int) bool { return s.places[o].kind == sfOpaque })
}

// binOutsideCalls are the names the prelude and gems call with arguments: on an object they were given, which may be the
// program's, and on self, which is when a program's class inherits from theirs.
func (c *Compiler) binOutsideCalls() (map[string]bool, map[string]bool) {
	given := setOf("call", "respond_to_missing?", "method_missing", "const_missing", "inherited", "included", "extended", "prepended", "coerce", "write")
	self := map[string]bool{}
	for _, f := range c.files {
		if f.Root == nil || !f.isPrelude() && !c.gemFile(f) {
			continue
		}
		walkNode(f.Root, func(n parser.Node) (bool, bool) {
			if x, ok := n.(*parser.CallNode); ok && x.Arguments != nil {
				switch x.Receiver.(type) {
				case nil, *parser.SelfNode, *parser.ConstantReadNode, *parser.ConstantPathNode:
					self[x.Name] = true
				default:
					given[x.Name] = true
				}
			}
			return false, true
		})
	}
	return given, self
}

// binWarn warns where a String that is binary for some callers is read as text: a character count, an index.
func (s *strFlow) binWarn(bin map[int]bool) {
	from := map[int][]int{}
	for _, e := range s.edges {
		from[s.find(e.to)] = append(from[s.find(e.to)], s.find(e.from))
	}
	str := s.c.classes["String"]
	for _, c := range s.bin.calls {
		if len(c.recv) != 1 || str.lookup("__bin_"+overloadBase(c.n.Name)) == nil {
			continue
		}
		p := s.find(c.recv[0])
		pl := s.places[p]
		if bin[p] || pl.kind != sfIvar && (pl.kind != sfLocal || pl.def == nil) || !slices.ContainsFunc(from[p], func(q int) bool { return bin[q] }) {
			continue
		}
		s.c.warn(c.file, c.n, "`%s` holds a binary String at times and text at others: `%s` reads it as text, so a character past ASCII counts as one where Ruby counts its bytes (decision 352); call `%s.b.%s` for bytes", pl.name, c.n.Name, pl.name, c.n.Name)
	}
}

func isLoop(n parser.Node) bool {
	switch n.(type) {
	case *parser.WhileNode, *parser.UntilNode:
		return true
	}
	return false
}

// isIdentName: not an operator, which the runtime's own Go calls (`==`, `<=>`, `===`, `<<`).
func isIdentName(name string) bool {
	return name[0] == '_' || name[0] >= 'a' && name[0] <= 'z' || name[0] >= 'A' && name[0] <= 'Z' || name[0] >= 0x80
}
