package compiler

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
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
	binIfAll                       // when its receiver and its String arguments are: `s.center(9, x)`
	binElems                       // a container whose every String is one when its receiver is: `s.chars`
)

// encNote is a call's fact and the encoding binAlways gives (decision 657): a binary String's is encBinary.
type encNote struct {
	fact binFact
	enc  string
	strs [4]bool // binIfAll's String arguments, by position
}

// encMark is what the flow says of one expression's value: the encoding of the String it is, of every String among a
// container's elements or a Hash's values, and of every String among a Hash's keys; "" where that is not known.
type encMark struct {
	enc, elem, key string
}

// foreign: a String whose bytes are not to be read as UTF-8.
func (m encMark) foreign() bool { return m.enc != "" && m.enc != encUTF8 }

// encKeeps are the String methods whose String answer has the receiver's encoding.
var encKeeps = setOf("strip", "lstrip", "rstrip", "chomp", "chop", "chr", "squeeze", "capitalize", "upcase", "downcase", "swapcase", "reverse", "slice", "[]", "succ", "next",
	"delete_prefix", "delete_suffix", "center", "ljust", "rjust", "tr", "tr_s", "delete", "sub", "gsub")

// encParts are those that answer such Strings in a container, or yield them.
var encParts = setOf("chars", "each_char", "lines", "each_line", "split", "scan", "partition", "rpartition", "grapheme_clusters", "each_grapheme_cluster")

// binNote is one program's facts, and what the pass already read as binary.
type binNote struct {
	facts map[strKey]encNote
	read  map[strKey]bool
	recv  map[strKey]string // the class of each call's receiver, "-" for two
	out   map[strKey]string // and of its value
	ints  map[strKey]bool   // the Integers appended to a String, false for the String: a byte where it is binary
	made  bool              // some call always makes a String in another encoding than UTF-8
}

func (f *fctx) binNoting() bool {
	return f.pass == 2 && !f.c.round && !f.f.isPrelude() && !f.c.gemFile(f.f)
}

// noteBinFact records the fact of the call n to m, whose value is out; two that disagree (one per class of a union) are
// binNever.
func (f *fctx) noteBinFact(n parser.Node, m *Method, args []parser.Node, recv, out expr) {
	call, ok := n.(*parser.CallNode)
	if !ok || !f.binNoting() {
		return
	}
	if !symbolBlockCallNode(n) {
		f.noteRecv(n, recv.typ)
		noteClass(f.c.binNote.out, strKeyOf(f.f, n), out.typ)
	}
	if call.Name == "unpack" && isClass(recv.typ, "String") && call.Block == nil { // every String it makes is binary, or ASCII
		f.noteFact(n, encNote{fact: binElems, enc: encBinary})
		return
	}
	str := isClass(stripOpt(recv.typ), "String")
	core := str && m.File != nil && m.File.isPrelude()
	f.c.binNote.made = f.c.binNote.made || core && call.Name == "encoding" // of a String.new, which is binary
	if !isClass(stripOpt(out.typ), "String") {
		if core && encParts[call.Name] && call.Block == nil {
			f.noteFact(n, encNote{fact: binElems})
		}
		return
	}
	k := strKeyOf(f.f, n)
	if f.binNoted == k { // by the overload's twin this call ran instead (decision 12)
		return
	}
	f.binNoted = k
	note := encNote{fact: binNever}
	twin := "__bin_" + overloadBase(m.Name)
	if t, ok := strings.CutPrefix(m.Name, "__"); ok {
		twin = "__bin_" + t
	}
	switch {
	case readAll(m, args):
	case core && call.Name == "force_encoding" && len(args) == 1, core && call.Name == "encode" && encodeTo(args) != nil:
		if enc := f.encArg(args[0]); enc != "" {
			note = encNote{fact: binAlways, enc: enc}
		}
	case core && call.Name == "encode":
		note.fact = binIfRecv
	case m.binary == 1:
		note = encNote{fact: binAlways, enc: encBinary}
	case m.binary == 2:
		note.fact = binIfRecv
	case str && m.Name == "+":
		note.fact = binIfJoined
	case str && m.Owner != nil:
		if e := m.Owner.lookup(twin); e != nil && e.M.binary == 1 {
			note.fact = binIfRecv
		} else if core && encKeeps[call.Name] && call.Block == nil {
			note = f.keepsNote(args)
		}
	}
	f.noteFact(n, note)
	f.c.binNote.made = f.c.binNote.made || note.fact == binAlways && note.enc != encUTF8 && m.Name != "__new_0"
}

// encodeTo is the encoding argument of an encode call, nil for one of options alone.
func encodeTo(args []parser.Node) parser.Node {
	if len(args) == 0 || isSplat(args[0]) {
		return nil
	}
	if _, kw := args[0].(*parser.KeywordHashNode); kw {
		return nil
	}
	return args[0]
}

// keepsNote is the fact of a call whose answer has the encoding its receiver and its String arguments share.
func (f *fctx) keepsNote(args []parser.Node) encNote {
	note := encNote{fact: binIfAll}
	for i, a := range args {
		if i >= len(note.strs) || isSplat(a) {
			return encNote{fact: binNever}
		}
		note.strs[i] = isClass(stripOpt(f.probeType(a, nil)), "String")
	}
	return note
}

// noteRecv records the class of the call n's receiver, which binFlow asks where no solve of the type graph is.
func (f *fctx) noteRecv(n parser.Node, t Type) {
	if f.c.binNote.recv == nil {
		f.c.binNote.recv, f.c.binNote.out = map[strKey]string{}, map[strKey]string{}
	}
	noteClass(f.c.binNote.recv, strKeyOf(f.f, n), t)
}

func noteClass(to map[strKey]string, k strKey, t Type) {
	cls := classOf(stripOpt(t))
	switch {
	case cls == nil:
	case to[k] != "" && to[k] != cls.RubyName:
		to[k] = "-"
	default:
		to[k] = cls.RubyName
	}
}

// noteFact records n's fact.
func (f *fctx) noteFact(n parser.Node, note encNote) {
	if !f.binNoting() {
		return
	}
	b, k := &f.c.binNote, strKeyOf(f.f, n)
	if b.facts == nil {
		b.facts, b.read = map[strKey]encNote{}, map[strKey]bool{}
	}
	if old := b.facts[k]; old.fact != 0 && old != note {
		note = encNote{fact: binNever}
	}
	b.facts[k] = note
}

// binMark reads n's value in the encoding the flow says every String it may be is in.
func (f *fctx) binMark(n parser.Node, e expr) expr {
	if f.c.binNodes == nil && !e.bin && e.enc == "" || n == nil || f.f.isPrelude() {
		return e
	}
	if e.encoding() == "" && isClass(stripOpt(e.typ), "String") && !e.lit && !symbolBlockCallNode(n) {
		if m := f.encMarkOf(n); m.enc != "" {
			e = e.withEnc(m.enc)
		}
	}
	if enc := e.encoding(); enc != "" && enc != encUTF8 && f.binNoting() && f.c.binNote.read != nil {
		f.c.binNote.read[strKeyOf(f.f, n)] = true
	}
	return e
}

// symbolBlockCallNode: n is the call of a `&:name` block, which has the place of the Strings it is called on.
func symbolBlockCallNode(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	if !ok {
		return false
	}
	r, ok := c.Receiver.(*parser.LocalVariableReadNode)
	return ok && r.Name == "x_" && r.Location == c.Location
}

// compileBin is a compiled program once more with the binary Strings its flow found marked, when there are any.
func compileBin(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, out []byte, err error) ([]byte, error) {
	nodes := opts.binNodes
	if err != nil || len(nodes) == 0 {
		return out, err
	}
	flow := opts.flowWarnings
	warnings, skipped, goFuncs := opts.warnings, opts.skipped, opts.goFuncs
	opts.warnings, opts.skipped, opts.goFuncs, opts.refineIn = nil, nil, nil, nil
	opts.strSeen = &[]strKey{}
	defer func() { opts.strSeen = nil }()
	if opts.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: binary Strings: %d expressions, compiling again\n", len(nodes))
	}
	asks := opts.encAsks
	opts.binMarked, opts.encMarked, opts.encAsksIn = nodes, opts.encPlan, asks
	again, err := compileWith(ctx, preludeFS, sources, opts, opts.dynEvery)
	opts.binMarked, opts.encMarked, opts.encAsksIn = nil, encPlan{}, nil
	if err != nil { // the first program stands, reading them as text
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: binary Strings: %v\n", err)
		}
		opts.warnings, opts.skipped, opts.goFuncs = warnings, skipped, goFuncs
		clear(asks.asked)
		opts.warnings = append(opts.warnings, asks.left()...)
		opts.warnings = append(opts.warnings, fmt.Sprintf("the program did not compile with its Strings read in their encodings (%v): those not in UTF-8 read as text where a variable, a method or a container holds them (decision 657)", err))
		return out, nil
	}
	for _, w := range slices.Concat(flow, asks.left()) { // the first compile's walk found them
		if !slices.Contains(opts.warnings, w) {
			opts.warnings = append(opts.warnings, w)
		}
	}
	return again, nil
}

// binWalk is what strFlow keeps for binSolve beside its places and edges.
type binWalk struct {
	vals    map[strKey][]int // each node's places
	calls   []*sfCall
	callOf  map[*parser.CallNode]*sfCall
	dropped []int          // what a block answers to a method that yields: not followed
	made    map[int]string // a place that is a String made in an encoding
	need    map[int][]int  // one that is in the encoding these are
	pairs   [][2]strKey    // what calls compare, look up or join
	lost    map[int]bool   // a container that may be given an element, or changed, where the walk does not see
	edits   []binEdit
	symbols map[string]bool // every Symbol literal but a Hash key: it may name a method to call
	supers  map[string]bool // methods whose body calls super
	unbound map[*sfDef]bool // methods given arguments the walk does not follow
	giveUp  bool
	stored  []int // what a `new` no initialize of the program's takes was given: a Struct's
	loose   []int // block and lambda parameters fed by nothing the walk follows
	members []int // and what reads one back
	sites   []encSite
	maybe   []sfEdge // where a String may go that the walk does not follow, for binWarn
	plan    encPlan
	copied  map[*sfDef]map[string]*sfDef
}

// binEdit is a String changed in place: it stays binary only if what it takes is.
type binEdit struct {
	recv, args []int
	text       bool
	enc        string // the encoding force_encoding gives it, "" when it changes none
}

// binFlow finds the expressions to read as bytes and warns of the calls that read a binary String as text.
func (c *Compiler) binFlow() map[strKey]encMark {
	if !c.binNote.made || c.binNodes != nil {
		return nil
	}
	plan := encPlan{}
	s, encs := c.encWalk(plan)
	if s == nil {
		return nil
	}
	for range encRounds {
		next := s.encPlanFrom(encs)
		if next.same(plan) {
			break
		}
		t, tEncs := c.encWalk(next)
		if t == nil {
			break
		}
		plan, s, encs = next, t, tEncs
	}
	if !s.encPlanFrom(encs).same(plan) { // it does not settle: no copies
		plan = encPlan{}
		s, encs = c.encWalk(plan)
	}
	c.encPlan = plan
	b := s.bin
	out := map[strKey]encMark{}
	fresh := false
	for k, places := range b.vals {
		m := encMark{
			enc:  s.encOf(encs, places, func(p int) int { return p }),
			elem: s.encOf(encs, places, func(p int) int { return s.places[p].elem }),
			key:  s.encOf(encs, places, func(p int) int { return s.places[p].key }),
		}
		if m != (encMark{}) {
			out[k] = m
			_, takesInt := c.binNote.ints[k]
			fresh = fresh || m.foreign() && (!c.binNote.read[k] || takesInt) || encMark{enc: m.elem}.foreign() || encMark{enc: m.key}.foreign()
		}
	}
	for _, p := range b.pairs {
		x, y := out[p[0]], out[p[1]]
		fresh = fresh || x.enc != "" && y.enc != "" && x.enc != y.enc
	}
	r := s.encReach(encs)
	s.binWarn(r)
	s.encLostWarn(encs)
	asks := s.encAsksOf(r)
	if !fresh {
		for _, w := range asks.left() {
			c.addWarning(c.mainFile, w)
		}
		return nil
	}
	c.encAsks = asks
	return out
}

// encWalk walks the program's files with a plan of copies, and solves the encodings; nil when a call may run any method.
func (c *Compiler) encWalk(plan encPlan) (*strFlow, map[int]string) {
	s := c.newStrFlow()
	b := &binWalk{vals: map[strKey][]int{}, callOf: map[*parser.CallNode]*sfCall{}, made: map[int]string{}, need: map[int][]int{}, lost: map[int]bool{},
		symbols: map[string]bool{}, supers: map[string]bool{}, unbound: map[*sfDef]bool{}, plan: plan, copied: map[*sfDef]map[string]*sfDef{}}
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
		return nil, nil
	}
	return s, s.encSolve()
}

// encSolve is the encoding of each place whose every String is in one.
func (s *strFlow) encSolve() map[int]string {
	all := map[string]bool{}
	for _, enc := range s.bin.made {
		all[enc] = true
	}
	out := map[int]string{}
	for enc := range all {
		for p, yes := range s.binSolve(enc) {
			if yes {
				out[p] = enc
			}
		}
	}
	return out
}

// encOf is the one encoding of what at says of every place, "" when there is none.
func (s *strFlow) encOf(encs map[int]string, places []int, at func(int) int) string {
	enc := ""
	for i, p := range places {
		q := at(s.find(p))
		if q == 0 || i > 0 && encs[s.find(q)] != enc {
			return ""
		}
		enc = encs[s.find(q)]
	}
	return enc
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
	"sort", "values", "keys", "key?", "has_key?", "include?", "member?", "join", "inspect", "to_s", "dup", "freeze", "frozen?", "nil?", "is_a?", "==", "!=", "clear", "delete", "values_at", "invert", "key", "*",
	"<<", "push", "append", "unshift", "prepend", "[]=", "store", "insert", "+", "each_with_object", "tap", "itself", "class", "hash", "pack",
	"-", "&", "|", "difference", "union", "intersection", "intersect?", "rindex", "one?", "grep", "grep_v", "<=>", "eql?", "value?", "has_value?", "assoc", "rassoc", "tally", "slice", "except")

// binStores are those whose arguments become elements, which the walk follows.
var binStores = setOf("<<", "push", "append", "unshift", "prepend", "[]=", "store", "insert", "+")

// binReaders only look at their arguments.
var binReaders = setOf("p", "pp", "puts", "print", "==", "!=", "include?", "member?", "raise", "eql?", "<=>", "<", "<=", ">", ">=", "-", "&", "difference", "intersection", "intersect?", "index", "rindex", "count", "key?", "has_key?", "value?", "has_value?")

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
		b.indexWrite(s, n, n.Receiver, n.Arguments)
	case *parser.IndexOrWriteNode:
		b.indexWrite(s, n, n.Receiver, n.Arguments)
	case *parser.IndexAndWriteNode:
		b.indexWrite(s, n, n.Receiver, n.Arguments)
	case *parser.MatchPredicateNode:
		b.pattern(s, n, n.Value, n.Pattern)
	case *parser.MatchRequiredNode:
		b.pattern(s, n, n.Value, n.Pattern)
	case *parser.CaseMatchNode:
		for _, c := range n.Conditions {
			if in, ok := c.(*parser.InNode); ok {
				b.pattern(s, in.Pattern, n.Predicate, in.Pattern)
			}
		}
	case *parser.YieldNode:
		if n.Arguments != nil {
			for _, a := range n.Arguments.Arguments {
				b.lose(b.of(s, a))
			}
		}
	case *parser.HashNode:
		b.splatHash(n.Elements, out)
		var keys []int
		for _, e := range n.Elements {
			if a, ok := e.(*parser.AssocNode); ok {
				keys = append(keys, b.of(s, a.Key)...)
			}
		}
		if len(n.Elements) > 1 {
			b.site(s, encSite{n: n, op: "{}", mine: keys, alone: true})
		}
	case *parser.KeywordHashNode:
		b.splatHash(n.Elements, out)
	case *parser.CallNode:
		out = b.call(s, n, out)
	case *parser.StringNode:
		if s.file.utf8Literals() {
			b.made[out[0]] = encUTF8
		}
	case *parser.InterpolatedStringNode: // `"x#{a}#{b}"`
		if need, ok := b.interpolated(s, n); ok {
			out = b.maker(s, n, need, "")
		} else {
			for _, p := range need {
				for _, o := range out {
					b.maybe = append(b.maybe, sfEdge{from: p, to: o})
				}
			}
		}
	case *parser.CaseNode:
		for _, c := range n.Conditions {
			if w, ok := c.(*parser.WhenNode); ok && n.Predicate != nil {
				for _, x := range w.Conditions {
					b.pairs = append(b.pairs, [2]strKey{b.key(s, n.Predicate), b.key(s, x)})
					cond := x
					if sp, ok := x.(*parser.SplatNode); ok {
						cond = sp.Expression
					}
					b.site(s, encSite{n: x, op: "when", mine: b.of(s, n.Predicate), its: b.of(s, cond)})
				}
			}
		}
	}
	k := b.key(s, n)
	b.vals[k] = append(b.vals[k], out...)
	return out
}

// key names n as read in the def being walked, or in the copy of it.
func (b *binWalk) key(s *strFlow, n parser.Node) strKey {
	k := strKeyOf(s.file, n)
	if d := s.curDef(); d != nil {
		k.copy = d.copy
	}
	return k
}

// keyIn names n, a part of the call c.
func (b *binWalk) keyIn(c *sfCall, n parser.Node) strKey {
	k := strKeyOf(c.file, n)
	k.copy = c.key.copy
	return k
}

func (b *binWalk) of(s *strFlow, n parser.Node) []int {
	if n == nil {
		return nil
	}
	return b.vals[b.key(s, n)]
}

func (b *binWalk) lose(places []int) {
	for _, p := range places {
		b.lost[p] = true
	}
}

// indexWrite is `h[k] op= v`.
func (b *binWalk) indexWrite(s *strFlow, n, recv parser.Node, args *parser.ArgumentsNode) {
	b.lose(b.of(s, recv))
	if args != nil && len(args.Arguments) == 1 {
		b.site(s, encSite{n: n, op: "[]", mine: b.of(s, recv), its: b.of(s, args.Arguments[0]), hash: true})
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
	note := s.c.binNote.facts[strKeyOf(s.file, n)]
	fact := note.fact
	if symbolArg(n.Block) != "" && n.Name != "map" && n.Name != "collect" { // it is of the method the block names
		fact = 0
	}
	if c == nil {
		if args := callArgs(n); fact != 0 && n.Name == "new" && len(args) == 1 && isTopConst(n.Receiver, "String") { // a copy, in its encoding
			return b.maker(s, n, b.of(s, args[0]), "")
		}
		if fact == binAlways {
			return b.maker(s, n, nil, note.enc)
		}
		return out
	}
	blockToo := elemBySymbol[n.Name] && symbolArg(n.Block) != "" && s.c.binNote.recv[strKeyOf(s.file, n)] == "-" // `xs.min_by(&:size)`: the block's call has the place of this one
	if len(c.recv) > 0 && (blockToo || s.recvIs(c, "Hash", "Array")) {
		out = b.parts(s, c, out)
	}
	if k := s.c.binNote.recv[strKeyOf(s.file, n)]; n.Receiver != nil && len(c.raw) == 0 && len(c.user) == 0 && b.symbols[n.Name] && (k == "" || s.programClass(k)) { // a Struct's member
		b.members = append(b.members, out...)
	}
	if n.Name == "format" || n.Name == "sprintf" || n.Name == "%" {
		for _, a := range slices.Concat(c.args...) {
			for _, o := range out {
				b.maybe = append(b.maybe, sfEdge{from: a, to: o}, sfEdge{from: s.elemOf(a), to: o})
			}
		}
	}
	b.edit(s, c)
	b.escapes(s, c)
	b.pair(s, c)
	if symbolArg(n.Block) != "" && (n.Name == "map" || n.Name == "collect") && fact != 0 && fact != binNever { // `xs.map(&:b)`
		a := s.place(sfPlace{kind: sfAnon, name: "the Array of " + s.text(n), node: n})
		if fact == binAlways {
			s.edge(b.maker(s, n, nil, note.enc), s.elemOf(a))
		} else {
			s.edge(b.maker(s, n, b.of(s, n.Block), ""), s.elemOf(a))
		}
		return []int{a}
	}
	switch {
	case n.Name == "join" && fact != 0 && len(c.recv) > 0 && len(c.raw) <= 1:
		need := slices.Clone(s.elems(c.recv))
		for i, a := range c.raw {
			need = append(need, binTaken(a, c.args[i])...)
		}
		return b.maker(s, n, need, "")
	case n.Name == "force_encoding" && fact == binAlways && n.Receiver != nil && !heldRead(n.Receiver): // a String nothing else names yet
		return b.maker(s, n, nil, note.enc)
	case fact == binElems && len(c.recv) > 0:
		a := s.place(sfPlace{kind: sfAnon, name: "the parts of " + s.text(n), node: n})
		s.edge(b.maker(s, n, c.recv, note.enc), s.elemOf(a))
		return []int{a}
	case strSelfReturns[n.Name] || fact == 0 || fact == binNever:
		if n.Name == "fetch" && (len(c.raw) > 1 || n.Block != nil) { // the default
			return append(slices.Clone(out), s.opaque(n)...)
		}
		return out
	case fact == binAlways:
		return b.maker(s, n, nil, note.enc)
	case len(c.recv) == 0:
		return b.maker(s, n, s.opaque(n), "")
	case fact == binIfJoined && len(c.raw) == 1:
		need := append(slices.Clone(binTaken(n.Receiver, c.recv)), binTaken(c.raw[0], c.args[0])...)
		if len(need) == 0 {
			need = c.recv
		}
		return b.maker(s, n, need, "")
	case fact == binIfAll:
		need := slices.Clone(c.recv)
		for i, a := range c.raw {
			if i < len(note.strs) && note.strs[i] {
				need = append(need, binTaken(a, c.args[i])...)
			}
		}
		return b.maker(s, n, need, "")
	}
	return b.maker(s, n, c.recv, "")
}

// parts is what a container's method answers, in places of its own where strflow has none: a Hash's keys and pairs, the
// first n of an Array. What it does not follow may still hold the container's Strings (binWarn).
func (b *binWalk) parts(s *strFlow, c *sfCall, out []int) []int {
	n := c.n
	if len(c.user) > 0 {
		return out
	}
	list := func(from ...[]int) []int {
		a := s.place(sfPlace{kind: sfAnon, name: "the Array of " + s.text(n), node: n})
		for _, f := range from {
			s.edge(f, s.elemOf(a))
		}
		return []int{a}
	}
	var keys []int
	for _, r := range c.recv {
		keys = append(keys, s.keyOf(r))
	}
	hash := s.hashRecv(c)
	switch {
	case hash && n.Name == "keys":
		return list(keys)
	case hash && n.Name == "key":
		return keys
	case hash && n.Name == "invert":
		a := list(keys)
		s.edge(s.elems(c.recv), s.keyOf(a[0]))
		return a
	case hash && (n.Name == "first" && len(c.raw) == 0 || n.Name == "shift"):
		return []int{s.hashPair(c)}
	case hash && (hashLists[n.Name] || n.Name == "first"):
		return list([]int{s.hashPair(c)})
	case n.Name == "inspect" || n.Name == "to_s": // printWarn asks these
		return s.opaque(n)
	case !hash && n.Name == "*", n.Name == "values_at", len(c.raw) == 1 && !hash && arrayHeads[n.Name]:
		return list(s.elems(c.recv))
	}
	if packsASCII(n) || s.plainOut(c) && (!elemBySymbol[n.Name] || symbolArg(n.Block) == "") { // with a symbol block, the class may be of what the block answers
		return out
	}
	from := slices.Concat(s.elems(c.recv), keys)
	if len(from) == 0 || !slices.ContainsFunc(out, func(o int) bool { return s.places[s.find(o)].kind == sfOpaque }) {
		return out
	}
	held := s.place(sfPlace{kind: sfAnon, name: "what " + s.text(n) + " holds", node: n}) // a container a name of it shares, as an opaque value is not
	nested := symbolArg(n.Block) != "" && (n.Name == "partition" || n.Name == "group_by") // Arrays of the elements
	for _, o := range append(slices.Clone(out), held) {
		if o != held && s.places[s.find(o)].kind != sfOpaque {
			continue
		}
		for _, x := range from { // it, or what it holds, or what that holds
			b.maybe = append(b.maybe, sfEdge{from: x, to: s.elemOf(s.elemOf(o))})
			if !nested {
				b.maybe = append(b.maybe, sfEdge{from: x, to: s.elemOf(o)})
			}
			if !nested && o != held {
				b.maybe = append(b.maybe, sfEdge{from: x, to: o})
			}
		}
		for _, x := range keys {
			b.maybe = append(b.maybe, sfEdge{from: x, to: s.keyOf(o)})
		}
	}
	return append(slices.Clone(out), held)
}

// plainOut: c answers a number, a Symbol or the like.
func (s *strFlow) plainOut(c *sfCall) bool {
	switch s.c.binNote.out[strKeyOf(c.file, c.n)] {
	case "Integer", "Float", "Symbol", "TrueClass", "FalseClass", "NilClass", "Regexp", "Range":
		return true
	}
	return false
}

// elemBySymbol are the methods that answer elements of the receiver, chosen by a `&:name` block.
var elemBySymbol = setOf("min_by", "max_by", "minmax_by", "find", "detect", "select", "filter", "reject", "sort_by", "uniq", "take_while", "drop_while", "partition", "group_by")

// hashLists are the Hash methods that answer an Array of pairs, arrayHeads the Array ones that take how many elements to answer.
var (
	hashLists  = setOf("to_a", "entries", "sort", "sort_by", "take", "drop", "take_while", "drop_while", "flat_map")
	arrayHeads = setOf("first", "last", "pop", "shift", "min", "max", "sample")
)

// hashRecv: c's receiver is a Hash and nothing else.
func (s *strFlow) hashRecv(c *sfCall) bool { return s.recvIs(c, "Hash") }

// recvIs: c's receiver is of one of the classes, and maybe nil.
func (s *strFlow) recvIs(c *sfCall, classes ...string) bool {
	if k := s.c.binNote.recv[strKeyOf(c.file, c.n)]; k != "" {
		return slices.Contains(classes, k)
	}
	ks, ok := s.typedRecv(c)
	return ok && !slices.ContainsFunc(ks, func(k *Class) bool { return k.RubyName != "NilClass" && !slices.Contains(classes, k.RubyName) })
}

// hashPair is the place of a [key, value] of c's receiver.
func (s *strFlow) hashPair(c *sfCall) int {
	a := s.place(sfPlace{kind: sfAnon, name: "a pair of " + s.text(c.n.Receiver), node: c.n})
	for _, r := range c.recv {
		s.edge([]int{s.keyOf(r), s.elemOf(r)}, s.elemOf(a))
	}
	return a
}

// hashFeed is libraryFeed for a Hash's methods, nil for those whose blocks take something else.
func (s *strFlow) hashFeed(c *sfCall) func(int) []int {
	keys := func(int) []int {
		out := make([]int, 0, len(c.recv))
		for _, r := range c.recv {
			out = append(out, s.keyOf(r))
		}
		return out
	}
	first := func(f func(int) []int) func(int) []int {
		return func(i int) []int {
			if i > 0 {
				return nil
			}
			return f(i)
		}
	}
	switch name := c.n.Name; {
	case name == "each_key" || name == "transform_keys":
		return first(keys)
	case name == "each_value" || name == "transform_values":
		return first(func(int) []int { return s.elems(c.recv) })
	case name == "each_with_index" || !sfElemBlocks[name] && name != "each_pair" && name != "filter_map" && name != "to_h":
		return nil
	case blockTakes(c.n.Block) > 1:
		return func(i int) []int {
			switch i {
			case 0:
				return keys(i)
			case 1:
				return s.elems(c.recv)
			}
			return nil
		}
	}
	return first(func(int) []int { return []int{s.hashPair(c)} })
}

// heldRead: n reads a String something else holds too, which a change in place shows in.
func heldRead(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.CallNode:
		return n.Receiver == nil || strSelfReturns[n.Name] || sfElemReads[n.Name] || n.Name == "tap"
	case *parser.StringNode, *parser.InterpolatedStringNode:
		return false
	}
	return true
}

// symbolArg is the method a `&:name` block argument names.
func symbolArg(n parser.Node) string {
	if ba, ok := n.(*parser.BlockArgumentNode); ok {
		if sym, ok := ba.Expression.(*parser.SymbolNode); ok {
			return sym.Unescaped.Value
		}
	}
	return ""
}

// pair notes the two sides of a call whose answer asks both encodings.
func (b *binWalk) pair(s *strFlow, c *sfCall) {
	n := c.n
	if n.Receiver == nil || len(c.raw) == 0 || !encCompares[n.Name] && !encJoins[n.Name] && !encLookups["Array"][n.Name] && !encLookups["Hash"][n.Name] {
		return
	}
	x, y := n.Receiver, c.raw[0]
	if a, b := hashedBy(x), hashedBy(y); a != nil && b != nil {
		x, y = a, b
	}
	b.pairs = append(b.pairs, [2]strKey{b.key(s, x), b.key(s, y)})
}

// interpolated is the places of a String's embedded parts, and whether its encoding is theirs: every other part is ASCII.
func (b *binWalk) interpolated(s *strFlow, n *parser.InterpolatedStringNode) ([]int, bool) {
	var need []int
	all := true
	for _, p := range n.Parts {
		if lit, ok := p.(*parser.StringNode); ok {
			all = all && isASCII(lit.Unescaped.Value)
			continue
		}
		e, ok := p.(*parser.EmbeddedStatementsNode)
		if !ok || e.Statements == nil || len(e.Statements.Body) != 1 {
			all = false
			continue
		}
		at := b.of(s, e.Statements.Body[0])
		all = all && len(at) > 0 // else a number, a Symbol
		need = append(need, at...)
	}
	return need, all && len(need) > 0
}

// maker is the place of a new String made by n: in enc, or in the encoding of the places in need when enc is "".
func (b *binWalk) maker(s *strFlow, n parser.Node, need []int, enc string) []int {
	at := s.opaque(n)
	if enc == "" {
		b.need[at[0]] = need
	} else {
		b.made[at[0]] = enc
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
		note := s.c.binNote.facts[strKeyOf(s.file, n)]
		e.text = note.fact != binAlways
		e.enc = note.enc
	case n.Name == "encode!" || n.Name == "unicode_normalize!" || n.Name == "scrub!":
		e.text = true
	case strAppendFamily[n.Name] || strEditNames[n.Name] || n.Name == "insert" || n.Name == "prepend" || strings.HasSuffix(n.Name, "!") && n.Name != "!":
		e.text = n.Name == "replace"
		for i, a := range c.raw {
			if !s.c.binNote.ints[strKeyOf(s.file, a)] {
				e.args = append(e.args, binTaken(a, c.args[i])...)
			}
		}
		if n.Block != nil {
			e.args = append(e.args, s.opaque(n)...)
		}
	default:
		return
	}
	for _, a := range e.args {
		for _, r := range c.recv {
			b.maybe = append(b.maybe, sfEdge{from: a, to: r})
		}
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
		if len(c.user) == 0 {
			args := slices.Concat(c.args...)
			for _, k := range c.kw {
				args = append(args, k...)
			}
			for _, a := range c.args { // keywords, as a Hash
				args = append(args, s.elems(a)...)
			}
			b.dropped, b.stored = append(b.dropped, args...), append(b.stored, args...)
		}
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

// holders is the containers of each element's and key's place.
func (s *strFlow) holders() map[int][]int {
	held := map[int][]int{}
	for p := range s.places {
		for _, e := range []int{s.places[p].elem, s.places[p].key} {
			if p != 0 && e != 0 {
				held[s.find(e)] = append(held[s.find(e)], p)
			}
		}
	}
	return held
}

// binSolve is the places every String of which is in enc.
func (s *strFlow) binSolve(enc string) map[int]bool {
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
	s.binEdits(enc, from, both, text)
	unseen := s.binUnseen(flow)
	held := s.holders()
	made, asNeeded := map[int]bool{}, map[int]bool{}
	for p, is := range b.made {
		if is == enc {
			made[s.find(p)] = true
		}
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
		case bare && asciiMade(pl.node) && s.c.encodings().names[strings.ToUpper(enc)].ascii && !text[p]: // the same in any encoding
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

// asciiMade: n makes a String of ASCII alone out of a literal: "x", +"x".
func asciiMade(n parser.Node) bool {
	if c, ok := n.(*parser.CallNode); ok && (c.Name == "+@" || c.Name == "-@" || c.Name == "dup") && c.Receiver != nil {
		n = c.Receiver
	}
	return asciiLit(n)
}

// binEdits gives every name of a String changed in place what the change brings.
func (s *strFlow) binEdits(enc string, from, both map[int][]int, text map[int]bool) {
	for _, e := range s.bin.edits {
		e.text = e.text || e.enc != "" && e.enc != enc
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
			return !sfSameElems[call.Name] && call.Name != "join" && len(from[s.find(s.places[q].elem)]) > 0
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

// maybeTo is where each place's String may go, the flows the solve does not follow included.
func (s *strFlow) maybeTo(all bool) map[int][]int {
	to := map[int][]int{}
	for _, e := range slices.Concat(s.edges, s.bin.maybe) {
		to[s.find(e.from)] = append(to[s.find(e.from)], s.find(e.to))
	}
	for _, p := range s.bin.stored {
		for _, q := range s.bin.members {
			to[s.find(p)] = append(to[s.find(p)], s.find(q))
		}
	}
	pass := func(args, params []int) {
		for _, a := range args {
			for _, x := range []int{s.find(a), s.elemOf(a)} {
				for _, p := range params {
					to[x] = append(to[x], s.find(p), s.elemOf(p))
				}
			}
		}
	}
	for _, c := range s.bin.calls { // what a proc is called with, and what a `*rest` takes
		args := slices.Concat(c.args...)
		for _, k := range c.kw {
			args = append(args, k...)
		}
		if n := c.n.Name; n == "call" || n == "()" || n == "yield" {
			pass(args, s.bin.loose)
		}
		for _, d := range slices.Concat(c.user, slices.Collect(maps.Keys(c.bound))) {
			pass(args, d.open)
		}
	}
	str := s.c.classes["String"]
	for p, need := range s.bin.need { // a new String made by a method that is warned of itself ends the search
		if call, ok := s.places[p].node.(*parser.CallNode); all || !ok || str.lookup("__bin_"+overloadBase(call.Name)) == nil {
			for _, q := range need {
				to[s.find(q)] = append(to[s.find(q)], s.find(p))
				if e := s.places[s.find(q)].elem; all && e != 0 { // an element of it
					to[s.find(e)] = append(to[s.find(e)], s.find(p))
				}
			}
		}
	}
	for p := range to {
		slices.Sort(to[p])
		to[p] = slices.Compact(to[p])
	}
	return to
}

// maybeIn is an encoding other than UTF-8 that a String at each place may be in.
func (s *strFlow) maybeIn(r *encReach) map[int]string {
	encs, to := r.encs, s.maybeTo(false)
	at := map[int]string{}
	var todo []int
	for _, p := range slices.Sorted(maps.Keys(encs)) {
		if (encMark{enc: encs[p]}).foreign() && r.at[s.find(p)][encs[p]] { // else it can only be ASCII
			at[p] = encs[p]
			todo = append(todo, p)
		}
	}
	retagged := map[int]bool{} // force_encoding of a name of it: it is what that says, not what it was made in
	for _, e := range s.bin.edits {
		if e.text || e.enc != "" {
			r.sources(e.recv, retagged)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(s.bin.made)) { // made so, and lost since: a name of it is appended to
		if enc := s.bin.made[p]; !retagged[s.find(p)] && at[s.find(p)] == "" && (encMark{enc: enc}).foreign() && r.at[s.find(p)][enc] {
			at[s.find(p)] = enc
			todo = append(todo, s.find(p))
		}
	}
	for _, e := range s.bin.edits { // force_encoding: every other name of the String
		if !(encMark{enc: e.enc}).foreign() {
			continue
		}
		for _, name := range e.recv {
			if !r.at[s.find(name)][e.enc] {
				continue
			}
			for _, q := range to[s.find(name)] {
				if at[q] == "" {
					at[q] = e.enc
					todo = append(todo, q)
				}
			}
		}
	}
	for len(todo) > 0 {
		p := todo[0]
		todo = todo[1:]
		for _, q := range to[p] {
			if at[q] == "" {
				at[q] = at[p]
				todo = append(todo, q)
			}
		}
	}
	return at
}

// binWarn warns where a String that some path gives another encoding is read as UTF-8 text, as another path does not
// or the walk does not follow it there: a character count, an index.
func (s *strFlow) binWarn(r *encReach) {
	encs, at := r.encs, s.maybeIn(r)
	str := s.c.classes["String"]
	for _, c := range s.bin.calls {
		s.file = c.file                                                   // what text reads from: the walk is over, and left the last file here
		if name := symbolArg(c.n.Block); name != "" && len(c.user) == 0 { // `xs.map(&:length)`
			places := s.bin.vals[s.bin.keyIn(c, c.n.Block)]
			if i := slices.IndexFunc(places, func(p int) bool {
				return at[s.find(p)] != "" && at[s.find(p)] != encBinary && encs[s.find(p)] != at[s.find(p)]
			}); i >= 0 && !encSafe[name] {
				s.c.warn(c.file, c.n, "`%s` holds a String in %s at times and one in another encoding at others: `%s` reads it as UTF-8 (decision 657); convert it with encode(\"UTF-8\") where it is made", s.text(c.n.Receiver), at[s.find(places[i])], name)
			}
			if i := slices.IndexFunc(places, func(p int) bool { return at[s.find(p)] == encBinary && encs[s.find(p)] == "" }); i >= 0 && str.lookup("__bin_"+overloadBase(name)) != nil {
				s.c.warn(c.file, c.n, "`%s` holds a binary String at times and text at others: `%s` reads it as text, so a character past ASCII counts as one where Ruby counts its bytes (decision 352)", s.text(c.n.Receiver), name)
			}
		}
		s.printWarn(c, encs, at)
		i := slices.IndexFunc(c.recv, func(p int) bool { return at[s.find(p)] != "" })
		if i < 0 || len(c.user) > 0 || s.c.binNote.read[strKeyOf(c.file, c.n.Receiver)] || s.encOf(encs, c.recv, func(p int) int { return p }) != "" && len(c.recv) == 1 && encs[s.find(c.recv[0])] != encUTF8 {
			continue
		}
		if _, typed := s.typedRecv(c); !s.recvIs(c, "String") && (typed || s.c.binNote.recv[strKeyOf(c.file, c.n)] != "") { // an untyped one may be
			continue
		}
		enc, what := at[s.find(c.recv[i])], s.text(c.n.Receiver)
		switch {
		case enc == encBinary && str.lookup("__bin_"+overloadBase(c.n.Name)) != nil:
			s.c.warn(c.file, c.n, "`%s` holds a binary String at times and text at others: `%s` reads it as text, so a character past ASCII counts as one where Ruby counts its bytes (decision 352); call `%s.b.%s` for bytes", what, c.n.Name, what, c.n.Name)
		case enc != encBinary && !encSafe[c.n.Name] && c.n.Name != "encode" && c.n.Name != "force_encoding":
			s.c.warn(c.file, c.n, "`%s` holds a String in %s at times and one in another encoding at others: `%s` reads it as UTF-8 (decision 657); convert it with encode(\"UTF-8\") where it is made", what, enc, c.n.Name)
		}
	}
}

// shownParts adds to out the parts of n a literal container shows one by one, else n.
func shownParts(out []parser.Node, n parser.Node) []parser.Node {
	switch n := n.(type) {
	case *parser.ArrayNode:
		for _, x := range n.Elements {
			out = shownParts(out, x)
		}
	case *parser.HashNode:
		for _, x := range n.Elements {
			out = shownParts(out, x)
		}
	case *parser.AssocNode:
		out = shownParts(shownParts(out, n.Key), n.Value)
	default:
		out = append(out, n)
	}
	return out
}

// printWarn warns where p, pp or inspect shows a String at says may be in an encoding encs does not settle, or a
// container that holds one.
func (s *strFlow) printWarn(c *sfCall, encs, at map[int]string) {
	var show []parser.Node
	switch {
	case (c.n.Name == "inspect" || c.n.Name == "to_s" && s.recvIs(c, "Array", "Hash")) && c.n.Receiver != nil && len(c.raw) == 0:
		show = shownParts(show, c.n.Receiver)
	case (c.n.Name == "p" || c.n.Name == "pp") && c.n.Receiver == nil:
		for _, a := range c.raw {
			show = shownParts(show, a)
		}
	}
	var lost func(p, depth int) string
	lost = func(p, depth int) string {
		p = s.find(p)
		if (encMark{enc: encs[p]}).foreign() {
			return ""
		}
		if at[p] != "" {
			return at[p]
		}
		for _, q := range []int{s.places[p].elem, s.places[p].key} {
			if q != 0 && depth < 2 {
				if enc := lost(q, depth+1); enc != "" {
					return enc
				}
			}
		}
		return ""
	}
	for _, a := range show {
		k := strKeyOf(c.file, a)
		if out := s.c.binNote.out[k]; s.c.binNote.read[k] || out != "" && out != "-" && out != "String" && out != "Array" && out != "Hash" {
			continue
		}
		for _, p := range s.bin.vals[s.bin.keyIn(c, a)] {
			if enc := lost(p, 0); enc != "" {
				s.c.warn(c.file, c.n, "`%s` may hold a String in %s where the compiler does not follow it: `%s` shows that one as text (decision 657)", s.text(a), enc, c.n.Name)
				break
			}
		}
	}
}

// encLostWarn warns of a String made in another encoding than UTF-8 or binary that goes where its encoding is not
// followed: it reads as UTF-8 there.
func (s *strFlow) encLostWarn(encs map[int]string) {
	to := map[int][]int{}
	for _, e := range s.edges {
		to[s.find(e.from)] = append(to[s.find(e.from)], s.find(e.to))
	}
	dropped := map[int]bool{}
	for _, p := range s.bin.dropped {
		dropped[s.find(p)] = true
	}
	places := map[int]bool{}
	for p := range s.bin.made {
		places[p] = true
	}
	for p := range s.bin.need {
		places[p] = true
	}
	for _, p := range slices.Sorted(maps.Keys(places)) {
		enc, pl := encs[s.find(p)], s.places[p]
		if enc == "" || enc == encUTF8 || enc == encBinary || pl.node == nil {
			continue
		}
		if dropped[s.find(p)] {
			s.c.warn(pl.file, pl.node, "this String is in %s, and a block answers it to a method or a new object keeps it, where the compiler does not follow its encoding: there its bytes read as UTF-8 (decision 657); convert it with encode(\"UTF-8\") first", enc)
			continue
		}
		if i := slices.IndexFunc(to[s.find(p)], func(q int) bool { return encs[q] != enc }); i >= 0 {
			s.c.warn(pl.file, pl.node, "this String is in %s, and %s, where it goes, holds Strings the compiler does not follow or in another encoding: there its bytes read as UTF-8 (decision 657); convert it with encode(\"UTF-8\") first", enc, s.places[to[s.find(p)][i]].name)
		}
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
