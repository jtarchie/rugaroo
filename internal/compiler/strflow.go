package compiler

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// strKey names a syntax node across the compile's passes: its file and span (decision NNN).
type strKey struct {
	file     string
	off, len int
}

func strKeyOf(f *File, n parser.Node) strKey {
	l := n.GetLocation()
	return strKey{f.Name, l.StartOffset, l.Length}
}

// strMutable is what the alias analysis chose for one compile: the sites, parameters and views of decision NNN.
type strMutable struct {
	fresh  map[strKey]bool         // allocation sites built as *StrBuf (W1)
	frozen map[strKey]bool         // those that are frozen literals
	params map[strKey]map[int]bool // def node -> positional parameter indexes that are *StrBuf
	elems  map[strKey]map[int]bool // def node -> positional parameters that hold a container of them
	kw     map[strKey]map[string]bool
	why    map[strKey]string // per fresh site: the appending place, for the warning
}

type sfKind uint8

const (
	sfLocal sfKind = iota
	sfRet
	sfElem
	sfAnon
	sfFresh
	sfOpaque
)

type sfPlace struct {
	kind   sfKind
	name   string
	file   *File
	node   parser.Node
	elem   int
	parent int
	def    *sfDef
	param  int    // positional index in def, or -1
	kwName string // keyword parameter name in def
	frozen bool
}

type sfEdge struct {
	from, to int
	file     *File
	node     parser.Node
}

type sfDef struct {
	node   *parser.DefNode
	file   *File
	params []int
	kws    map[string]int
	rest   bool
	ret    int
	yields []int
}

type sfScope struct {
	vars map[string]int
	def  *sfDef
}

type strFlow struct {
	c       *Compiler
	file    *File
	places  []sfPlace
	edges   []sfEdge
	defs    map[string][]*sfDef
	byNode  map[*parser.DefNode]*sfDef
	scopes  []*sfScope
	seedAt  map[strKey][]int
	appends map[int]parser.Node // place -> its first append site
	appFile map[int]*File
	dyn     map[string]parser.Node // method names called by send/method(:x)
	dynAny  parser.Node            // a send with a computed name
	thread  int                    // > 0 inside a block that may run on another thread
	threads map[int]parser.Node
	frozen  bool
}

var strAppendFamily = setOf("<<", "concat", "append_as_bytes", "replace", "clear")

// strSelfReturns are String methods whose value is the receiver itself (decision NNN, §3.3).
// ponytail: by hand for the spike; the design generates the table from MRI.
var strSelfReturns = setOf("to_s", "to_str", "itself", "freeze", "force_encoding", "+@", "-@")

var sfElemReads = setOf("[]", "first", "last", "pop", "shift", "fetch", "delete_at", "at", "dig", "min", "max", "sample")
var sfElemBlocks = setOf("each", "each_with_index", "map", "collect", "select", "filter", "reject", "each_value", "map!", "select!", "reject!", "find", "detect", "sum", "count", "any?", "all?", "none?", "reverse_each", "flat_map", "each_with_object", "inject", "reduce", "sort_by", "min_by", "max_by", "partition", "group_by", "find_index", "take_while", "drop_while")
var sfSameElems = setOf("select", "filter", "reject", "sort", "sort_by", "reverse", "take", "drop", "uniq", "compact", "to_a", "entries", "rotate", "shuffle", "values", "take_while", "drop_while", "concat", "+", "-", "|", "&", "dup", "clone", "replace", "each", "each_with_index", "reverse_each", "freeze", "tap", "itself")
var sfThreadCalls = setOf("new", "start", "fork", "timeout", "push", "async")

// strFlowRun reads only syntax: a flow it cannot follow is an opaque origin, a compile error behind an appended String (decision NNN, §2.3).
func (c *Compiler) strFlowRun(seeds []strKey) {
	if len(seeds) == 0 {
		return
	}
	s := &strFlow{c: c, defs: map[string][]*sfDef{}, byNode: map[*parser.DefNode]*sfDef{}, seedAt: map[strKey][]int{},
		appends: map[int]parser.Node{}, appFile: map[int]*File{}, dyn: map[string]parser.Node{}, threads: map[int]parser.Node{}}
	s.places = append(s.places, sfPlace{}) // id 0 is no place
	var files []*File
	for _, uf := range c.userFiles {
		if uf.Root != nil && !uf.isPrelude() && !c.gemFile(uf) {
			files = append(files, uf)
		}
	}
	for _, uf := range files {
		s.file = uf
		walkNode(uf.Root, func(x parser.Node) (bool, bool) {
			if d, ok := x.(*parser.DefNode); ok {
				s.declare(d)
			}
			return false, true
		})
	}
	for _, uf := range files {
		s.file, s.frozen = uf, frozenLiteralComment.Match(uf.Src)
		s.scopes = []*sfScope{{vars: map[string]int{}}}
		s.stmts(uf.Root.Statements)
	}
	c.strMut = s.solve(seeds)
}

func (s *strFlow) place(p sfPlace) int {
	p.parent = len(s.places)
	if p.file == nil {
		p.file = s.file
	}
	if p.kind != sfLocal {
		p.param = -1
	}
	s.places = append(s.places, p)
	return len(s.places) - 1
}

func (s *strFlow) find(i int) int {
	for s.places[i].parent != i {
		s.places[i].parent = s.places[s.places[i].parent].parent
		i = s.places[i].parent
	}
	return i
}

// elemOf is the place of what container place i holds.
func (s *strFlow) elemOf(i int) int {
	i = s.find(i)
	if s.places[i].elem == 0 {
		e := s.place(sfPlace{kind: sfElem, name: "an element of " + s.places[i].name, file: s.places[i].file, node: s.places[i].node})
		s.places[i].elem = e
	}
	return s.find(s.places[i].elem)
}

// unify makes two places one: both names hold the same container.
func (s *strFlow) unify(a, b int, depth int) {
	a, b = s.find(a), s.find(b)
	if a == b || depth > 3 {
		return
	}
	ea, eb := s.places[a].elem, s.places[b].elem
	s.places[b].parent = a
	switch {
	case ea != 0 && eb != 0:
		s.unify(ea, eb, depth+1)
	case eb != 0:
		s.places[a].elem = eb
	}
}

// edge records that the values of from may be held by to; their containers' elements are then the same places.
func (s *strFlow) edge(from []int, to int, n parser.Node) {
	for _, o := range from {
		s.edges = append(s.edges, sfEdge{from: o, to: to, file: s.file, node: n})
		if k := s.places[s.find(o)].kind; k != sfOpaque {
			s.unify(s.elemOf(o), s.elemOf(to), 0)
		}
	}
}

func (s *strFlow) opaque(n parser.Node) []int {
	return []int{s.place(sfPlace{kind: sfOpaque, name: s.text(n), node: n})}
}

func (s *strFlow) freshAt(n parser.Node, frozen bool) []int {
	return []int{s.place(sfPlace{kind: sfFresh, name: s.text(n), node: n, frozen: frozen})}
}

func (s *strFlow) text(n parser.Node) string {
	t := s.file.text(n.GetLocation())
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[:i] + "..."
	}
	if len(t) > 40 {
		t = t[:40] + "..."
	}
	return t
}

func (s *strFlow) local(name string, depth uint32) int {
	i := len(s.scopes) - 1 - int(depth)
	if i < 0 {
		i = 0
	}
	sc := s.scopes[i]
	if sc.vars[name] == 0 {
		sc.vars[name] = s.place(sfPlace{kind: sfLocal, name: name, param: -1})
	}
	return sc.vars[name]
}

func (s *strFlow) curDef() *sfDef {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		if s.scopes[i].def != nil {
			return s.scopes[i].def
		}
	}
	return nil
}

func (s *strFlow) declare(d *parser.DefNode) {
	def := &sfDef{node: d, file: s.file, kws: map[string]int{}}
	def.ret = s.place(sfPlace{kind: sfRet, name: "the value of " + d.Name, node: d})
	s.defs[d.Name] = append(s.defs[d.Name], def)
	s.byNode[d] = def
}

func (s *strFlow) stmts(st *parser.StatementsNode) []int {
	if st == nil {
		return nil
	}
	var last []int
	for _, x := range st.Body {
		last = s.eval(x)
	}
	return last
}

func (s *strFlow) push(def *sfDef) {
	s.scopes = append(s.scopes, &sfScope{vars: map[string]int{}, def: def})
}

func (s *strFlow) pop() { s.scopes = s.scopes[:len(s.scopes)-1] }

// params declares a parameter list's locals in the scope just pushed; def is non-nil for a method's.
func (s *strFlow) params(ps *parser.ParametersNode, def *sfDef) []int {
	if ps == nil {
		return nil
	}
	sc := s.scopes[len(s.scopes)-1]
	var out []int
	add := func(name string, n parser.Node, idx int, kw string) int {
		id := s.place(sfPlace{kind: sfLocal, name: name, node: n, def: def, param: idx, kwName: kw})
		sc.vars[name] = id
		return id
	}
	pos := slices.Concat(ps.Requireds, ps.Optionals)
	for i, p := range pos {
		switch p := p.(type) {
		case *parser.RequiredParameterNode:
			out = append(out, add(p.Name, p, i, ""))
		case *parser.OptionalParameterNode:
			id := add(p.Name, p, i, "")
			out = append(out, id)
			s.edge(s.eval(p.Value), id, p.Value)
		default: // a destructured parameter: its parts come from somewhere the walk does not follow
			out = append(out, 0)
		}
	}
	if def != nil {
		def.params = out
	}
	sink := func(p parser.Node) {
		walkNode(p, func(x parser.Node) (bool, bool) {
			switch x := x.(type) {
			case *parser.RequiredParameterNode:
				s.edge(s.opaque(x), add(x.Name, x, -1, ""), x)
			case *parser.RestParameterNode:
				if x.Name != nil {
					id := add(*x.Name, x, -1, "")
					s.edge(s.opaque(x), s.elemOf(id), x)
				}
			}
			return false, true
		})
	}
	if ps.Rest != nil {
		if def != nil {
			def.rest = true
		}
		sink(ps.Rest)
	}
	for _, p := range ps.Posts {
		sink(p)
	}
	for _, p := range ps.Keywords {
		switch p := p.(type) {
		case *parser.RequiredKeywordParameterNode:
			id := add(strings.TrimSuffix(p.Name, ":"), p, -1, strings.TrimSuffix(p.Name, ":"))
			if def != nil {
				def.kws[s.places[id].name] = id
			} else {
				s.edge(s.opaque(p), id, p)
			}
		case *parser.OptionalKeywordParameterNode:
			id := add(strings.TrimSuffix(p.Name, ":"), p, -1, strings.TrimSuffix(p.Name, ":"))
			s.edge(s.eval(p.Value), id, p.Value)
			if def != nil {
				def.kws[s.places[id].name] = id
			} else {
				s.edge(s.opaque(p), id, p)
			}
		}
	}
	return out
}

// block walks a literal block or lambda; feed gives each positional parameter its origins (nil: not followed).
func (s *strFlow) block(b parser.Node, feed func(i int) []int) []int {
	var ps parser.Node
	var body parser.Node
	switch b := b.(type) {
	case *parser.BlockNode:
		ps, body = b.Parameters, b.Body
	case *parser.LambdaNode:
		ps, body = b.Parameters, b.Body
	default:
		if b != nil {
			s.eval(b)
		}
		return nil
	}
	s.push(nil)
	defer s.pop()
	if bp, ok := ps.(*parser.BlockParametersNode); ok && bp != nil {
		for i, id := range s.params(bp.Parameters, nil) {
			if id == 0 {
				continue
			}
			var from []int
			if feed != nil {
				from = feed(i)
			}
			if from == nil {
				from = s.opaque(s.places[id].node)
			}
			s.edge(from, id, s.places[id].node)
		}
	} else if ps != nil { // numbered parameters or `it`: not followed
		sc := s.scopes[len(s.scopes)-1]
		for _, name := range []string{"it", "_1", "_2"} {
			id := s.place(sfPlace{kind: sfLocal, name: name, node: b, param: -1})
			sc.vars[name] = id
			s.edge(s.opaque(b), id, b)
		}
	}
	if body == nil {
		return nil
	}
	return s.eval(body)
}

func sfIsFresh(n parser.Node) bool {
	return (&appendProof{}).fresh(n)
}

// eval is the places n's value may be: one arm per syntax node the analysis follows, any other's value is opaque.
func (s *strFlow) eval(n parser.Node) []int {
	switch n := n.(type) {
	case nil, *parser.NilNode, *parser.IntegerNode, *parser.FloatNode, *parser.SymbolNode, *parser.TrueNode, *parser.FalseNode:
		return nil // never a String
	case *parser.StatementsNode:
		return s.stmts(n)
	case *parser.ParenthesesNode:
		return s.eval(n.Body)
	case *parser.DefNode:
		s.evalDef(n)
		return nil
	case *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
		s.push(nil)
		for _, ch := range n.CompactChildNodes() {
			s.eval(ch)
		}
		s.pop()
		return nil
	case *parser.LocalVariableReadNode, *parser.LocalVariableWriteNode, *parser.LocalVariableOrWriteNode, *parser.LocalVariableAndWriteNode,
		*parser.LocalVariableOperatorWriteNode, *parser.LocalVariableTargetNode:
		return s.evalLocal(n)
	case *parser.MultiWriteNode:
		return s.multi(n)
	case *parser.StringNode:
		return s.freshAt(n, s.frozen)
	case *parser.InterpolatedStringNode:
		for _, p := range n.Parts {
			if e, ok := p.(*parser.EmbeddedStatementsNode); ok {
				s.stmts(e.Statements)
			}
		}
		return s.freshAt(n, false)
	case *parser.ArrayNode:
		return s.array(n)
	case *parser.HashNode:
		return s.hash(n, n.Elements)
	case *parser.KeywordHashNode:
		return s.hash(n, n.Elements)
	case *parser.IfNode, *parser.ElseNode, *parser.UnlessNode, *parser.AndNode, *parser.OrNode, *parser.CaseNode, *parser.BeginNode:
		return s.evalBranches(n)
	case *parser.ReturnNode:
		return s.evalReturn(n)
	case *parser.YieldNode:
		s.evalYield(n)
		return s.opaque(n)
	case *parser.LambdaNode:
		s.block(n, nil)
		return s.opaque(n)
	case *parser.CallNode:
		return s.call(n)
	}
	return s.generic(n)
}

func (s *strFlow) evalDef(n *parser.DefNode) {
	def := s.byNode[n]
	if def == nil {
		return
	}
	s.push(def)
	s.params(n.Parameters, def)
	if n.Body != nil {
		s.edge(s.eval(n.Body), def.ret, n.Body)
	}
	s.pop()
}

// evalLocal is a local variable's read or write: the local's place.
func (s *strFlow) evalLocal(n parser.Node) []int {
	var id int
	switch n := n.(type) {
	case *parser.LocalVariableReadNode:
		id = s.local(n.Name, n.Depth)
		s.seedAt[strKeyOf(s.file, n)] = []int{id}
		if s.thread > 0 {
			s.threads[id] = n
		}
	case *parser.LocalVariableWriteNode:
		id = s.local(n.Name, n.Depth)
		s.edge(s.eval(n.Value), id, n.Value)
	case *parser.LocalVariableOrWriteNode:
		id = s.local(n.Name, n.Depth)
		s.edge(s.eval(n.Value), id, n.Value)
	case *parser.LocalVariableAndWriteNode:
		id = s.local(n.Name, n.Depth)
		s.edge(s.eval(n.Value), id, n.Value)
	case *parser.LocalVariableOperatorWriteNode: // `s += x` rebinds to a new String
		id = s.local(n.Name, n.Depth)
		s.eval(n.Value)
		s.edge(s.freshAt(n, false), id, n)
	case *parser.LocalVariableTargetNode:
		id = s.local(n.Name, n.Depth)
	}
	return []int{id}
}

func (s *strFlow) array(n *parser.ArrayNode) []int {
	a := s.place(sfPlace{kind: sfAnon, name: "the Array " + s.text(n), node: n})
	for _, e := range n.Elements {
		sp, ok := e.(*parser.SplatNode)
		if !ok {
			s.edge(s.eval(e), s.elemOf(a), e)
			continue
		}
		for _, o := range s.eval(sp.Expression) {
			s.unify(s.elemOf(o), s.elemOf(a), 0)
		}
	}
	return []int{a}
}

// evalBranches is a conditional's value: the union of its arms'.
func (s *strFlow) evalBranches(n parser.Node) []int {
	switch n := n.(type) {
	case *parser.IfNode:
		s.eval(n.Predicate)
		return slices.Concat(s.stmts(n.Statements), s.eval(n.Subsequent))
	case *parser.ElseNode:
		return s.stmts(n.Statements)
	case *parser.UnlessNode:
		s.eval(n.Predicate)
		var els []int
		if n.ElseClause != nil {
			els = s.stmts(n.ElseClause.Statements)
		}
		return slices.Concat(s.stmts(n.Statements), els)
	case *parser.AndNode:
		return slices.Concat(s.eval(n.Left), s.eval(n.Right))
	case *parser.OrNode:
		return slices.Concat(s.eval(n.Left), s.eval(n.Right))
	case *parser.CaseNode:
		return s.evalCase(n)
	case *parser.BeginNode:
		return s.evalBegin(n)
	}
	return nil
}

func (s *strFlow) evalCase(n *parser.CaseNode) []int {
	s.eval(n.Predicate)
	var out []int
	for _, cond := range n.Conditions {
		w, ok := cond.(*parser.WhenNode)
		if !ok {
			out = append(out, s.generic(cond)...)
			continue
		}
		for _, c := range w.Conditions {
			s.eval(c)
		}
		out = append(out, s.stmts(w.Statements)...)
	}
	if n.ElseClause != nil {
		out = append(out, s.stmts(n.ElseClause.Statements)...)
	}
	return out
}

func (s *strFlow) evalBegin(n *parser.BeginNode) []int {
	out := slices.Clone(s.stmts(n.Statements))
	for r := n.RescueClause; r != nil; r = r.Subsequent {
		for _, x := range r.Exceptions {
			s.eval(x)
		}
		if r.Reference != nil {
			s.edge(s.opaque(r.Reference), s.eval(r.Reference)[0], r.Reference)
		}
		out = append(out, s.stmts(r.Statements)...)
	}
	if n.ElseClause != nil {
		out = append(out, s.stmts(n.ElseClause.Statements)...)
	}
	if n.EnsureClause != nil {
		s.stmts(n.EnsureClause.Statements)
	}
	return out
}

func (s *strFlow) evalReturn(n *parser.ReturnNode) []int {
	def := s.curDef()
	if def == nil || n.Arguments == nil {
		return s.generic(n)
	}
	if args := n.Arguments.Arguments; len(args) == 1 {
		s.edge(s.eval(args[0]), def.ret, args[0])
		return nil
	}
	for _, a := range n.Arguments.Arguments { // `return a, b` is an Array
		s.edge(s.eval(a), s.elemOf(def.ret), a)
	}
	return nil
}

// evalYield moves each yielded value into the method's yield position, which a block given to its calls reads.
func (s *strFlow) evalYield(n *parser.YieldNode) {
	if n.Arguments == nil {
		return
	}
	def := s.curDef()
	for i, a := range n.Arguments.Arguments {
		o := s.eval(a)
		if def == nil {
			continue
		}
		for len(def.yields) <= i {
			def.yields = append(def.yields, s.place(sfPlace{kind: sfAnon, name: "what " + def.node.Name + " yields", node: n}))
		}
		s.edge(o, def.yields[i], a)
	}
}

// generic walks a node the analysis has no rule for: its parts are evaluated, its value is opaque.
func (s *strFlow) generic(n parser.Node) []int {
	for _, ch := range n.CompactChildNodes() {
		s.eval(ch)
	}
	return s.opaque(n)
}

func (s *strFlow) hash(n parser.Node, elems []parser.Node) []int {
	h := s.place(sfPlace{kind: sfAnon, name: "the Hash " + s.text(n), node: n})
	for _, e := range elems {
		if a, ok := e.(*parser.AssocNode); ok {
			s.eval(a.Key)
			s.edge(s.eval(a.Value), s.elemOf(h), a.Value)
			continue
		}
		s.generic(e)
	}
	return []int{h}
}

func (s *strFlow) multi(n *parser.MultiWriteNode) []int {
	target := func(t parser.Node) int {
		if lt, ok := t.(*parser.LocalVariableTargetNode); ok {
			return s.local(lt.Name, lt.Depth)
		}
		s.generic(t)
		return 0
	}
	if arr, ok := n.Value.(*parser.ArrayNode); ok && n.Rest == nil && len(n.Rights) == 0 && len(arr.Elements) == len(n.Lefts) && !slices.ContainsFunc(arr.Elements, isSplat) {
		origins := make([][]int, len(arr.Elements))
		for i, e := range arr.Elements { // MRI reads every value before it assigns any
			origins[i] = s.eval(e)
		}
		for i, t := range n.Lefts {
			if id := target(t); id != 0 {
				s.edge(origins[i], id, arr.Elements[i])
			}
		}
		return nil
	}
	o := s.eval(n.Value)
	var all []parser.Node
	all = append(append(all, n.Lefts...), n.Rights...)
	for _, t := range all {
		if id := target(t); id != 0 {
			for _, src := range o {
				s.edges = append(s.edges, sfEdge{from: s.elemOf(src), to: id, file: s.file, node: n.Value})
				s.unify(s.elemOf(s.elemOf(src)), s.elemOf(id), 0)
			}
		}
	}
	if n.Rest != nil {
		s.generic(n.Rest)
	}
	return o
}

// sfCall is one call the analysis walks: its receiver's and arguments' places, and the user methods it may run.
type sfCall struct {
	n      *parser.CallNode
	recv   []int
	raw    []parser.Node
	args   [][]int
	kwargs *parser.KeywordHashNode
	user   []*sfDef
	ctor   bool // a class object's new: its arguments bind initialize's parameters, its value is the object
	known  bool // user methods of the name were bound
}

func (c *sfCall) arg(i int) []int {
	if i >= 0 && i < len(c.args) {
		return c.args[i]
	}
	return nil
}

func (s *strFlow) elems(of []int) []int {
	out := make([]int, 0, len(of))
	for _, r := range of {
		out = append(out, s.elemOf(r))
	}
	return out
}

var sfDynNames = setOf("send", "public_send", "__send__", "method", "public_method", "instance_method")

func (s *strFlow) call(n *parser.CallNode) []int {
	if (n.Name == "+@" || n.Name == "new") && sfIsFresh(n) { // `+"lit"`, String.new(s): a new String
		for _, a := range callArgs(n) {
			s.eval(a)
		}
		return s.freshAt(n, false)
	}
	c := s.callArgs(n)
	s.bindUser(c)
	s.bindKwargs(c)
	if sfDynNames[n.Name] {
		if sym, ok := firstArg(c.raw).(*parser.SymbolNode); ok {
			s.dyn[sym.Unescaped.Value] = n
		} else if s.dynAny == nil {
			s.dynAny = n
		}
	}
	if n.Block != nil && n.Receiver != nil && sfThreadCalls[n.Name] && sfThreadConst(n.Receiver) {
		s.thread++
		defer func() { s.thread-- }()
	}
	if out, ok := s.callBlock(c); ok {
		return out
	}
	switch {
	case c.known && c.ctor:
		return s.opaque(n)
	case c.known && n.Receiver != nil: // maybe a library method of the same name: that value is not followed
		return append(s.userRets(c), s.opaque(n)...)
	case c.known:
		return s.userRets(c)
	case n.Receiver == nil:
		return s.kernelCall(c)
	}
	return s.libraryCall(c)
}

func (s *strFlow) callArgs(n *parser.CallNode) *sfCall {
	c := &sfCall{n: n, raw: callArgs(n)}
	if n.Receiver != nil {
		c.recv = s.eval(n.Receiver)
	}
	c.args = make([][]int, len(c.raw))
	for i, a := range c.raw {
		switch a := a.(type) {
		case *parser.KeywordHashNode:
			c.kwargs = a
		case *parser.SplatNode:
			c.args[i] = s.elems(s.eval(a.Expression))
		case *parser.BlockArgumentNode:
			s.eval(a.Expression)
		default:
			c.args[i] = s.eval(a)
		}
	}
	c.user = s.defs[n.Name]
	if c.ctor = n.Name == "new" && n.Receiver != nil && n.Block == nil; c.ctor {
		c.user = s.defs["initialize"]
	}
	return c
}

// bindUser joins each argument to the parameter of every user method of the call's name (callees by name: a wider class, never a missed flow).
func (s *strFlow) bindUser(c *sfCall) {
	if c.n.Receiver != nil && c.user == nil || sfDynNames[c.n.Name] {
		return
	}
	switch c.n.Name {
	case "define_method", "alias_method", "respond_to?":
		return
	}
	splat := slices.ContainsFunc(c.raw, isSplat)
	for _, def := range c.user {
		c.known = true
		for i := range c.raw {
			s.bindArg(c, def, i, splat)
		}
	}
}

func (s *strFlow) bindArg(c *sfCall, def *sfDef, i int, splat bool) {
	if _, kw := c.raw[i].(*parser.KeywordHashNode); kw || i >= len(def.params) && !def.rest {
		return
	}
	if !splat && i < len(def.params) && def.params[i] != 0 {
		s.edge(c.args[i], def.params[i], c.raw[i])
		return
	}
	for _, p := range def.params { // the walk does not match a splat's arguments to parameters
		if p != 0 {
			s.edge(s.opaque(c.raw[i]), p, c.raw[i])
		}
	}
}

func (s *strFlow) bindKwargs(c *sfCall) {
	if c.kwargs == nil {
		return
	}
	for _, e := range c.kwargs.Elements {
		a, ok := e.(*parser.AssocNode)
		if !ok {
			s.generic(e)
			continue
		}
		o := s.eval(a.Value)
		sym, ok := a.Key.(*parser.SymbolNode)
		if !ok {
			continue
		}
		for _, def := range c.user {
			if id := def.kws[sym.Unescaped.Value]; id != 0 {
				s.edge(o, id, a.Value)
			}
		}
	}
}

func (s *strFlow) userRets(c *sfCall) []int {
	out := make([]int, 0, len(c.user))
	for _, def := range c.user {
		out = append(out, def.ret)
	}
	return out
}

// callBlock walks a literal block with its parameters fed from what the call yields; true when the block decides the call's value.
func (s *strFlow) callBlock(c *sfCall) ([]int, bool) {
	blk, ok := c.n.Block.(*parser.BlockNode)
	if !ok {
		s.eval(c.n.Block)
		return nil, false
	}
	val := s.block(blk, s.blockFeed(c))
	switch c.n.Name {
	case "map", "collect", "flat_map":
		if c.n.Receiver != nil && !c.known {
			a := s.place(sfPlace{kind: sfAnon, name: "the Array of " + s.text(c.n), node: c.n})
			s.edge(val, s.elemOf(a), blk)
			return []int{a}, true
		}
	case "then", "yield_self":
		return val, true
	case "find", "detect", "min_by", "max_by":
		return s.elems(c.recv), !c.known
	case "inject", "reduce": // the accumulator's flow is not followed: its parameter stays an opaque origin
		return s.opaque(c.n), true
	case "each_with_object":
		return c.arg(0), !c.known
	}
	return nil, false
}

// blockFeed gives a block's parameter i its origins, nil where they are not followed.
func (s *strFlow) blockFeed(c *sfCall) func(int) []int {
	switch {
	case c.known:
		return func(i int) []int {
			var from []int
			for _, def := range c.user {
				if i < len(def.yields) {
					from = append(from, def.yields[i])
				}
			}
			return from
		}
	case c.n.Name == "each_with_object":
		return func(i int) []int {
			if i == 0 {
				return s.elems(c.recv)
			}
			return c.arg(0)
		}
	case c.n.Name == "inject" || c.n.Name == "reduce": // the accumulator is the seed or the block's own value: not followed
		return func(i int) []int {
			if i == 1 {
				return s.elems(c.recv)
			}
			return nil
		}
	case c.n.Name == "tap" || c.n.Name == "then" || c.n.Name == "yield_self":
		return func(int) []int { return c.recv }
	case sfElemBlocks[c.n.Name] && c.n.Receiver != nil:
		return func(i int) []int {
			if i == 0 {
				return s.elems(c.recv)
			}
			return nil
		}
	}
	return nil
}

func (s *strFlow) kernelCall(c *sfCall) []int {
	switch c.n.Name {
	case "p", "pp":
		if len(c.raw) == 1 {
			return c.arg(0)
		}
	case "format", "sprintf":
		return s.freshAt(c.n, false)
	}
	return s.opaque(c.n)
}

// libraryCall is a call on a receiver no user method answers by name: a container's or a String's, by MRI's behaviour.
func (s *strFlow) libraryCall(c *sfCall) []int {
	n := c.n
	if strAppendFamily[n.Name] {
		s.noteAppend(c)
	}
	switch {
	case n.Name == "<<" || n.Name == "push" || n.Name == "append" || n.Name == "unshift" || n.Name == "prepend":
		s.store(c, 0)
		return c.recv
	case n.Name == "[]=" || n.Name == "store" || n.Name == "insert":
		s.store(c, len(c.args)-1)
		if n.Name == "insert" {
			return c.recv
		}
		return c.arg(len(c.args) - 1)
	case strRecvKept[strShape(n)] != "": // MRI answers the receiver itself for some input (`"".capitalize`): codegen refuses it on a mutable one
		return c.recv
	case n.Name == "delete": // Hash#delete and Array#delete answer an element, String#delete a new String
		return append(s.elems(c.recv), s.freshAt(n, false)...)
	case sfElemReads[n.Name]:
		s.seedAt[strKeyOf(s.file, n)] = s.elems(c.recv)
		return s.elems(c.recv)
	case strSelfReturns[n.Name] || n.Name == "tap" || n.Name == "each" || n.Name == "each_with_index" || n.Name == "append_as_bytes" || n.Name == "clear":
		return c.recv
	case n.Name == "concat" || n.Name == "replace": // an Array's concat shares the elements; a String's copies bytes
		s.shareElems(c.recv, c.args, false)
		return c.recv
	case sfSameElems[n.Name] || freshStrCalls[n.Name]:
		f := s.freshAt(n, false)
		s.shareElems(f, [][]int{c.recv}, false)
		s.shareElems(f, c.args, true)
		return f
	}
	return s.opaque(n)
}

// noteAppend records an append on the receiver's places, which codegen may name as a seed.
func (s *strFlow) noteAppend(c *sfCall) {
	if k := strKeyOf(s.file, c.n.Receiver); s.seedAt[k] == nil {
		s.seedAt[k] = c.recv
	}
	for _, r := range c.recv {
		if s.appends[r] == nil {
			s.appends[r], s.appFile[r] = c.n, s.file
		}
	}
}

// store moves the arguments from index from on into the receiver's elements.
func (s *strFlow) store(c *sfCall, from int) {
	for _, r := range c.recv {
		for i := max(from, 0); i < len(c.args); i++ {
			s.edge(c.args[i], s.elemOf(r), c.raw[i])
		}
	}
}

// shareElems makes the elements of every place in each of srcs the same as those of every place in dst.
func (s *strFlow) shareElems(dst []int, srcs [][]int, followedOnly bool) {
	for _, d := range dst {
		for _, src := range srcs {
			for _, a := range src {
				if k := s.places[s.find(a)].kind; followedOnly && (k == sfFresh || k == sfOpaque) {
					continue
				}
				s.unify(s.elemOf(a), s.elemOf(d), 0)
			}
		}
	}
}

func sfThreadConst(n parser.Node) bool {
	switch c := n.(type) {
	case *parser.ConstantReadNode:
		return c.Name == "Thread" || c.Name == "Ractor" || c.Name == "Fiber" || c.Name == "Timeout" || c.Name == "Enumerator"
	case *parser.ConstantPathNode:
		return true
	}
	return false
}

// solve closes the seeds' alias class over the edges in both directions (one class: every origin of a place in it is in
// it, decision NNN §2.4), then checks it: an opaque origin, a thread, a dynamic call is a compile error.
func (s *strFlow) solve(seeds []strKey) *strMutable {
	m, why := s.closure(seeds)
	if len(m) == 0 {
		return nil
	}
	res := &strMutable{fresh: map[strKey]bool{}, frozen: map[strKey]bool{}, params: map[strKey]map[int]bool{}, elems: map[strKey]map[int]bool{},
		kw: map[strKey]map[string]bool{}, why: map[strKey]string{}}
	ids := slices.Sorted(maps.Keys(m))
	for _, p := range ids {
		s.check(res, p, why)
	}
	s.heldParams(res, m)
	return res
}

// closure is the places the seeds' Strings may be in, each with the appended place that brought it in.
func (s *strFlow) closure(seeds []strKey) (map[int]bool, map[int]int) {
	adj := map[int][]int{}
	for _, e := range s.edges {
		from, to := s.find(e.from), s.find(e.to)
		adj[from], adj[to] = append(adj[from], to), append(adj[to], from)
	}
	appended := map[int]bool{}
	for p := range s.appends {
		appended[s.find(p)] = true
	}
	m, why := map[int]bool{}, map[int]int{}
	var todo []int
	for _, k := range seeds {
		for _, id := range s.seedAt[k] {
			id = s.find(id)
			todo = append(todo, id)
			why[id] = id
		}
	}
	for len(todo) > 0 {
		p := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if m[p] {
			continue
		}
		m[p] = true
		for _, q := range adj[p] {
			if _, ok := why[q]; !ok {
				why[q] = why[p]
				if appended[q] {
					why[q] = q
				}
			}
			todo = append(todo, q)
		}
	}
	return m, why
}

// seedName says why the place p reached is mutable: the append that brought it in.
func (s *strFlow) seedName(p int, why map[int]int) string {
	w := why[p]
	for q, a := range s.appends {
		if s.find(q) == w && a != nil {
			return fmt.Sprintf("`%s` is appended to through an alias on line %d, so rugaroo shares it as a mutable String (decision NNN)", s.places[w].name, s.appFile[q].line(a.GetLocation().StartOffset))
		}
	}
	return fmt.Sprintf("`%s` is appended to through an alias, so rugaroo shares it as a mutable String (decision NNN)", s.places[w].name)
}

// check records what place p of the class asks of codegen, or raises the error that keeps it from being shared.
func (s *strFlow) check(res *strMutable, p int, why map[int]int) {
	pl := s.places[p]
	switch pl.kind {
	case sfOpaque:
		line := pl.file.line(pl.node.GetLocation().StartOffset)
		if why[p] == p { // the receiver itself: an attribute, a call or a constant the analysis does not follow
			s.c.errorf(pl.file, pl.node, "undefined method << for String: Strings are immutable in rugaroo, and rugaroo does not follow where the String `%s` comes from, so it cannot share it as a mutable String (decision NNN); append to a local String started fresh (`+\"\"`, `String.new`, or `%s.dup`), and store that", pl.name, pl.name)
		}
		s.c.errorf(pl.file, pl.node, "undefined method << for String: %s, but it may hold the String from `%s` on line %d, which something else may still hold; start it fresh (`+\"\"`, `String.new`, or `%s.dup`) and append to that",
			s.seedName(p, why), pl.name, line, pl.name)
	case sfFresh:
		k := strKeyOf(pl.file, pl.node)
		res.fresh[k], res.frozen[k], res.why[k] = true, pl.frozen, s.places[why[p]].name
	case sfLocal:
		s.checkLocal(res, p, why)
	case sfRet, sfElem, sfAnon:
	}
}

func (s *strFlow) checkLocal(res *strMutable, p int, why map[int]int) {
	pl := s.places[p]
	if n, ok := s.threads[p]; ok {
		s.c.errorf(pl.file, n, "undefined method << for String: %s, but it is shared with a block that may run on another thread (line %d); build a String per thread and join them",
			s.seedName(p, why), pl.file.line(n.GetLocation().StartOffset))
	}
	if pl.def == nil {
		return
	}
	if n := cmp.Or(s.dyn[pl.def.node.Name], s.dynAny); n != nil {
		s.c.errorf(pl.file, n, "undefined method << for String: %s, but `%s` has a mutable String parameter and is called dynamically on line %d; annotate it `#: String`, or type the receiver",
			s.seedName(p, why), pl.def.node.Name, pl.file.line(n.GetLocation().StartOffset))
	}
	dk := strKeyOf(pl.def.file, pl.def.node)
	switch {
	case pl.param >= 0:
		setIn(res.params, dk, pl.param)
	case pl.kwName != "":
		setIn(res.kw, dk, pl.kwName)
	}
}

// heldParams are the parameters whose container's elements are in the class: their Array[String] becomes Array[String!].
func (s *strFlow) heldParams(res *strMutable, m map[int]bool) {
	for i := range s.places {
		pl := s.places[i]
		if pl.kind != sfLocal || pl.def == nil || pl.param < 0 || s.find(i) != i && s.places[s.find(i)].kind != sfLocal {
			continue
		}
		if e := s.places[s.find(i)].elem; e != 0 && m[s.find(e)] {
			setIn(res.elems, strKeyOf(pl.def.file, pl.def.node), pl.param)
		}
	}
}

func setIn[K comparable](to map[strKey]map[K]bool, k strKey, v K) {
	if to[k] == nil {
		to[k] = map[K]bool{}
	}
	to[k][v] = true
}
