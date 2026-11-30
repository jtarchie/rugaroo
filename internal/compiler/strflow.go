package compiler

import (
	"fmt"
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
	view   map[strKey]bool         // expressions whose plain String enters a place no append reaches (W2)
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
	gem    bool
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
	gem     bool // the file walked is an open gem's: its calls are resolved by codegen, not by name (decision NNN, §11)
}

var strAppendFamily = setOf("<<", "concat", "append_as_bytes", "replace", "clear")

// strSelfReturns are String methods whose value is the receiver itself (decision NNN, §3.3).
// ponytail: by hand for the spike; the design generates the table from MRI.
var strSelfReturns = setOf("to_s", "to_str", "itself", "freeze", "force_encoding", "+@", "-@")

var sfElemReads = setOf("[]", "first", "last", "pop", "shift", "fetch", "at", "dig", "min", "max", "sample")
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
		if uf.Root != nil && !uf.isPrelude() && (!c.gemFile(uf) || c.strOpenGem(uf)) {
			files = append(files, uf)
		}
	}
	for _, uf := range files {
		s.file, s.gem = uf, c.strOpenGem(uf)
		walkNode(uf.Root, func(x parser.Node) (bool, bool) {
			if d, ok := x.(*parser.DefNode); ok {
				s.declare(d)
			}
			return false, true
		})
	}
	for _, uf := range files {
		s.file, s.gem, s.frozen = uf, c.strOpenGem(uf), frozenLiteralComment.Match(uf.Src)
		s.scopes = []*sfScope{{vars: map[string]int{}}}
		s.stmts(uf.Root.Statements)
	}
	c.strGemNote("solve\t%d seeds", len(seeds))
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
	def := &sfDef{node: d, file: s.file, kws: map[string]int{}, gem: s.gem}
	def.ret = s.place(sfPlace{kind: sfRet, name: "the value of " + d.Name, node: d})
	if !s.gem {
		s.defs[d.Name] = append(s.defs[d.Name], def)
	}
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

func (s *strFlow) push(def *sfDef) *sfScope {
	sc := &sfScope{vars: map[string]int{}, def: def}
	s.scopes = append(s.scopes, sc)
	return sc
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
		if s.gem {
			s.seedAt[strKeyOf(s.file, n)] = []int{id}
		}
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

// eval also keys an open gem's expressions, so codegen can ask for the one it found flowing into a mutable parameter.
func (s *strFlow) eval(n parser.Node) []int {
	out := s.eval0(n)
	if s.gem && n != nil && len(out) > 0 {
		if k := strKeyOf(s.file, n); s.seedAt[k] == nil {
			s.seedAt[k] = out
		}
	}
	return out
}

//nolint:cyclop,gocyclo,gocognit // one arm per syntax node
func (s *strFlow) eval0(n parser.Node) []int {
	switch n := n.(type) {
	case nil:
		return nil
	case *parser.NilNode, *parser.IntegerNode, *parser.FloatNode, *parser.SymbolNode, *parser.TrueNode, *parser.FalseNode:
		return nil // never a String
	case *parser.StatementsNode:
		return s.stmts(n)
	case *parser.ParenthesesNode:
		if n.Body == nil {
			return nil
		}
		return s.eval(n.Body)
	case *parser.DefNode:
		def := s.byNode[n]
		if def == nil {
			return nil
		}
		s.push(def)
		s.params(n.Parameters, def)
		if n.Body != nil {
			s.edge(s.eval(n.Body), def.ret, n.Body)
		}
		s.pop()
		return nil
	case *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
		s.push(nil)
		for _, ch := range n.CompactChildNodes() {
			s.eval(ch)
		}
		s.pop()
		return nil
	case *parser.LocalVariableReadNode:
		id := s.local(n.Name, n.Depth)
		s.seedAt[strKeyOf(s.file, n)] = []int{id}
		if s.thread > 0 {
			s.threads[id] = n
		}
		return []int{id}
	case *parser.LocalVariableWriteNode:
		id := s.local(n.Name, n.Depth)
		s.edge(s.eval(n.Value), id, n.Value)
		return []int{id}
	case *parser.LocalVariableOrWriteNode:
		id := s.local(n.Name, n.Depth)
		s.edge(s.eval(n.Value), id, n.Value)
		return []int{id}
	case *parser.LocalVariableAndWriteNode:
		id := s.local(n.Name, n.Depth)
		s.edge(s.eval(n.Value), id, n.Value)
		return []int{id}
	case *parser.LocalVariableOperatorWriteNode:
		id := s.local(n.Name, n.Depth)
		s.eval(n.Value)
		s.edge(s.freshAt(n, false), id, n)
		return []int{id}
	case *parser.LocalVariableTargetNode:
		return []int{s.local(n.Name, n.Depth)}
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
		a := s.place(sfPlace{kind: sfAnon, name: "the Array " + s.text(n), node: n})
		for _, e := range n.Elements {
			if sp, ok := e.(*parser.SplatNode); ok {
				for _, o := range s.eval(sp.Expression) {
					s.unify(s.elemOf(o), s.elemOf(a), 0)
				}
				continue
			}
			s.edge(s.eval(e), s.elemOf(a), e)
		}
		return []int{a}
	case *parser.HashNode:
		return s.hash(n, n.Elements)
	case *parser.KeywordHashNode:
		return s.hash(n, n.Elements)
	case *parser.IfNode:
		s.eval(n.Predicate)
		out := s.stmts(n.Statements)
		if n.Subsequent != nil {
			out = append(slices.Clone(out), s.eval(n.Subsequent)...)
		}
		return out
	case *parser.ElseNode:
		return s.stmts(n.Statements)
	case *parser.UnlessNode:
		s.eval(n.Predicate)
		out := s.stmts(n.Statements)
		if n.ElseClause != nil {
			out = append(slices.Clone(out), s.stmts(n.ElseClause.Statements)...)
		}
		return out
	case *parser.AndNode:
		return append(slices.Clone(s.eval(n.Left)), s.eval(n.Right)...)
	case *parser.OrNode:
		return append(slices.Clone(s.eval(n.Left)), s.eval(n.Right)...)
	case *parser.CaseNode:
		if n.Predicate != nil {
			s.eval(n.Predicate)
		}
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
	case *parser.BeginNode:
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
	case *parser.ReturnNode:
		if def := s.curDef(); def != nil && n.Arguments != nil {
			if len(n.Arguments.Arguments) == 1 {
				s.edge(s.eval(n.Arguments.Arguments[0]), def.ret, n.Arguments.Arguments[0])
			} else {
				for _, a := range n.Arguments.Arguments {
					s.edge(s.eval(a), s.elemOf(def.ret), a)
				}
			}
			return nil
		}
		return s.generic(n)
	case *parser.YieldNode:
		def := s.curDef()
		if n.Arguments != nil {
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
		return s.opaque(n)
	case *parser.LambdaNode:
		s.block(n, nil)
		return s.opaque(n)
	case *parser.CallNode:
		return s.call(n)
	}
	return s.generic(n)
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

//nolint:cyclop,gocyclo // one arm per kind of call
func (s *strFlow) call(n *parser.CallNode) []int {
	if n.Name == "+@" && sfIsFresh(n) {
		return s.freshAt(n, false)
	}
	if n.Name == "new" && sfIsFresh(n) { // String.new(s) copies s
		for _, a := range callArgs(n) {
			s.eval(a)
		}
		return s.freshAt(n, false)
	}
	var recv []int
	if n.Receiver != nil {
		recv = s.eval(n.Receiver)
	}
	raw := callArgs(n)
	args := make([][]int, len(raw))
	var kwargs *parser.KeywordHashNode
	for i, a := range raw {
		switch a := a.(type) {
		case *parser.KeywordHashNode:
			kwargs = a
		case *parser.SplatNode:
			if a.Expression != nil {
				for _, o := range s.eval(a.Expression) {
					args[i] = append(args[i], s.elemOf(o))
				}
			}
		case *parser.BlockArgumentNode:
			if a.Expression != nil {
				s.eval(a.Expression)
			}
		default:
			args[i] = s.eval(a)
		}
	}
	arg := func(i int) []int {
		if i < len(args) {
			return args[i]
		}
		return nil
	}
	elems := func(of []int) []int {
		var out []int
		for _, r := range of {
			out = append(out, s.elemOf(r))
		}
		return out
	}
	var out []int
	known := false
	user := s.defs[n.Name]
	if s.gem {
		user = nil
	}
	if n.Receiver == nil || user != nil {
		switch n.Name {
		case "send", "public_send", "__send__", "method", "public_method", "instance_method", "define_method", "alias_method", "respond_to?":
		default:
			for _, def := range user {
				known = true
				splat := slices.ContainsFunc(raw, isSplat)
				for i := range raw {
					if _, kw := raw[i].(*parser.KeywordHashNode); kw || i >= len(def.params) && !def.rest {
						continue
					}
					if splat || i >= len(def.params) || def.params[i] == 0 { // the walk does not match a splat's arguments to parameters
						for _, p := range def.params {
							if p != 0 {
								s.edge(s.opaque(raw[i]), p, raw[i])
							}
						}
						continue
					}
					s.edge(args[i], def.params[i], raw[i])
				}
				out = append(out, def.ret)
			}
		}
	}
	if kwargs != nil {
		for _, e := range kwargs.Elements {
			a, ok := e.(*parser.AssocNode)
			if !ok {
				s.generic(e)
				continue
			}
			o := s.eval(a.Value)
			if sym, ok := a.Key.(*parser.SymbolNode); ok {
				for _, def := range user {
					if id := def.kws[sym.Unescaped.Value]; id != 0 {
						s.edge(o, id, a.Value)
					}
				}
			}
		}
	}
	switch n.Name {
	case "send", "public_send", "__send__", "method", "public_method", "instance_method":
		if s.gem { // a gem's dynamic call reaches a mutable parameter through a dyn wrapper, which refuses it
		} else if sym, ok := firstArg(raw).(*parser.SymbolNode); ok {
			s.dyn[sym.Unescaped.Value] = n
		} else if s.dynAny == nil {
			s.dynAny = n
		}
	}
	later := n.Block != nil && n.Receiver != nil && sfThreadCalls[n.Name] && sfThreadConst(n.Receiver)
	if later {
		s.thread++
		defer func() { s.thread-- }()
	}
	if blk, ok := n.Block.(*parser.BlockNode); ok {
		var feed func(int) []int
		switch {
		case known:
			feed = func(i int) []int {
				var from []int
				for _, def := range user {
					if i < len(def.yields) {
						from = append(from, def.yields[i])
					}
				}
				return from
			}
		case n.Name == "each_with_object":
			feed = func(i int) []int {
				if i == 0 {
					return elems(recv)
				}
				return arg(0)
			}
		case n.Name == "inject" || n.Name == "reduce":
			feed = func(i int) []int {
				if i == 1 {
					return elems(recv)
				}
				return nil // the accumulator is the seed or the block's own value: tied below
			}
		case n.Name == "tap" || n.Name == "then" || n.Name == "yield_self":
			feed = func(i int) []int { return recv }
		case sfElemBlocks[n.Name] && n.Receiver != nil:
			feed = func(i int) []int {
				if i == 0 {
					return elems(recv)
				}
				return nil
			}
		}
		val := s.block(blk, feed)
		switch n.Name {
		case "map", "collect", "flat_map":
			if n.Receiver != nil && !known {
				a := s.place(sfPlace{kind: sfAnon, name: "the Array of " + s.text(n), node: n})
				s.edge(val, s.elemOf(a), blk)
				return []int{a}
			}
		case "then", "yield_self":
			return val
		case "find", "detect", "min_by", "max_by":
			if !known {
				return elems(recv)
			}
		case "inject", "reduce": // the accumulator's flow is not followed: its parameter stays an opaque origin
			return s.opaque(n)
		case "each_with_object":
			if !known {
				return arg(0)
			}
		}
	} else if n.Block != nil {
		s.eval(n.Block)
	}
	if known {
		if n.Receiver != nil { // maybe a library method of the same name: that value is not followed
			out = append(out, s.opaque(n)...)
		}
		return out
	}
	if n.Receiver == nil {
		switch n.Name {
		case "p", "pp":
			if len(raw) == 1 {
				return arg(0)
			}
		case "format", "sprintf":
			return s.freshAt(n, false)
		}
		return s.opaque(n)
	}
	switch {
	case strAppendFamily[n.Name]:
		for _, r := range recv {
			if s.appends[r] == nil {
				s.appends[r], s.appFile[r] = n, s.file
			}
		}
	}
	switch {
	case n.Name == "<<" || n.Name == "push" || n.Name == "append" || n.Name == "unshift" || n.Name == "prepend":
		for _, r := range recv {
			for i := range args {
				s.edge(args[i], s.elemOf(r), raw[i])
			}
		}
		return recv
	case n.Name == "[]=" || n.Name == "store" || n.Name == "insert":
		for _, r := range recv {
			if len(args) > 0 {
				s.edge(args[len(args)-1], s.elemOf(r), raw[len(raw)-1])
			}
		}
		if n.Name == "insert" {
			return recv
		}
		return arg(len(args) - 1)
	case sfElemReads[n.Name]:
		s.seedAt[strKeyOf(s.file, n)] = elems(recv)
		return elems(recv)
	case strSelfReturns[n.Name] || n.Name == "tap" || n.Name == "each" || n.Name == "each_with_index" || n.Name == "append_as_bytes" || n.Name == "clear":
		return recv
	case n.Name == "concat" || n.Name == "replace":
		for _, r := range recv { // an Array's concat shares the elements; a String's copies bytes
			for i := range args {
				for _, a := range args[i] {
					s.unify(s.elemOf(a), s.elemOf(r), 0)
				}
			}
		}
		return recv
	case sfSameElems[n.Name] || freshStrCalls[n.Name]:
		f := s.freshAt(n, false)
		for _, r := range recv {
			s.unify(s.elemOf(r), s.elemOf(f[0]), 0)
		}
		for i := range args {
			for _, a := range args[i] {
				if k := s.places[s.find(a)].kind; k != sfFresh && k != sfOpaque {
					s.unify(s.elemOf(a), s.elemOf(f[0]), 0)
				}
			}
		}
		return f
	}
	return s.opaque(n)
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

//nolint:cyclop,gocyclo // the closure and its checks read as one
func (s *strFlow) solve(seeds []strKey) *strMutable {
	in, outs := map[int][]sfEdge{}, map[int][]sfEdge{}
	for _, e := range s.edges {
		e.from, e.to = s.find(e.from), s.find(e.to)
		in[e.to] = append(in[e.to], e)
		outs[e.from] = append(outs[e.from], e)
	}
	back, m := map[int]bool{}, map[int]bool{}
	why := map[int]int{} // place -> the seed it was reached from
	var todo []int
	for _, k := range seeds {
		for _, id := range s.seedAt[k] {
			id = s.find(id)
			todo = append(todo, id)
			why[id] = id
		}
	}
	if len(todo) == 0 {
		return nil
	}
	appends := map[int]int{}
	for p := range s.appends {
		appends[s.find(p)] = p
	}
	for len(todo) > 0 {
		for len(todo) > 0 {
			p := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			if back[p] {
				continue
			}
			back[p] = true
			for _, e := range in[p] {
				if !back[e.from] {
					if _, ok := why[e.from]; !ok {
						why[e.from] = why[p]
					}
					todo = append(todo, e.from)
				}
			}
		}
		var fwd []int
		for p := range back {
			if !m[p] {
				fwd = append(fwd, p)
			}
		}
		for len(fwd) > 0 {
			p := fwd[len(fwd)-1]
			fwd = fwd[:len(fwd)-1]
			if m[p] {
				continue
			}
			m[p] = true
			for _, e := range outs[p] {
				fwd = append(fwd, e.to)
			}
		}
		for p := range m {
			if _, ok := appends[p]; ok && !back[p] {
				why[p] = p
				todo = append(todo, p)
			}
		}
	}
	res := &strMutable{fresh: map[strKey]bool{}, frozen: map[strKey]bool{}, view: map[strKey]bool{}, params: map[strKey]map[int]bool{}, elems: map[strKey]map[int]bool{},
		kw: map[strKey]map[string]bool{}, why: map[strKey]string{}}
	ids := make([]int, 0, len(m))
	for p := range m {
		ids = append(ids, p)
	}
	slices.Sort(ids)
	seedName := func(p int) string {
		sd := s.places[why[p]]
		if a := s.appends[appends[why[p]]]; a != nil {
			return fmt.Sprintf("`%s` is appended to through an alias on line %d, so rugaroo shares it as a mutable String (decision NNN)", sd.name, s.appFile[appends[why[p]]].line(a.GetLocation().StartOffset))
		}
		return fmt.Sprintf("`%s` is appended to through an alias, so rugaroo shares it as a mutable String (decision NNN)", sd.name)
	}
	for _, p := range ids { // every one an open gem holds, before the first is reported (decision NNN, §11)
		if pl := s.places[p]; pl.kind == sfOpaque && back[p] && s.c.strOpenGem(pl.file) {
			s.c.strGemNote("refused\tgem\t%s:%d\t\torigin not fresh: `%s`", pl.file.Name, pl.file.line(pl.node.GetLocation().StartOffset), pl.name)
		}
	}
	for _, p := range ids {
		pl := s.places[p]
		switch pl.kind {
		case sfOpaque:
			if back[p] {
				s.c.errorf(pl.file, pl.node, "undefined method << for String: %s, but it may hold the String from `%s` on line %d, which something else may still hold; start it fresh (`+\"\"`, `String.new`, or `%s.dup`) and append to that",
					seedName(p), pl.name, pl.file.line(pl.node.GetLocation().StartOffset), pl.name)
			}
		case sfFresh:
			k := strKey{pl.file.Name, pl.node.GetLocation().StartOffset, pl.node.GetLocation().Length}
			res.fresh[k] = true
			if pl.frozen {
				res.frozen[k] = true
			}
			res.why[k] = s.places[why[p]].name
		case sfLocal:
			if n, ok := s.threads[p]; ok {
				s.c.errorf(pl.file, n, "undefined method << for String: %s, but it is shared with a block that may run on another thread (line %d); build a String per thread and join them",
					seedName(p), pl.file.line(n.GetLocation().StartOffset))
			}
			if pl.def == nil {
				continue
			}
			dk := strKeyOf(pl.def.file, pl.def.node)
			if n := s.dyn[pl.def.node.Name]; !pl.def.gem && (n != nil || s.dynAny != nil) {
				if n == nil {
					n = s.dynAny
				}
				s.c.errorf(pl.file, n, "undefined method << for String: %s, but `%s` has a mutable String parameter and is called dynamically on line %d; annotate it `#: String`, or type the receiver",
					seedName(p), pl.def.node.Name, pl.file.line(n.GetLocation().StartOffset))
			}
			if pl.def.gem {
				s.c.strGemNote("mparam\t%s\t%s\t%s", s.c.strWhere(pl.def.file, pl.def.node), pl.def.node.Name, pl.name)
			}
			switch {
			case pl.param >= 0:
				if res.params[dk] == nil {
					res.params[dk] = map[int]bool{}
				}
				res.params[dk][pl.param] = true
			case pl.kwName != "":
				if res.kw[dk] == nil {
					res.kw[dk] = map[string]bool{}
				}
				res.kw[dk][pl.kwName] = true
			}
		case sfRet, sfElem, sfAnon:
		}
	}
	for i := range s.places {
		pl := s.places[i]
		if pl.kind != sfLocal || pl.def == nil || pl.param < 0 || s.find(i) != i && s.places[s.find(i)].kind != sfLocal {
			continue
		}
		if e := s.places[s.find(i)].elem; e != 0 && m[s.find(e)] {
			dk := strKeyOf(pl.def.file, pl.def.node)
			if res.elems[dk] == nil {
				res.elems[dk] = map[int]bool{}
			}
			res.elems[dk][pl.param] = true
		}
	}
	// W1/W2: what else flows into a place of M comes from a fresh site (built mutable) or is wrapped as a view
	for _, p := range ids {
		for _, e := range in[p] {
			if m[e.from] {
				continue
			}
			from := s.places[e.from]
			k := strKeyOf(e.file, e.node)
			if from.kind == sfFresh {
				fk := strKeyOf(from.file, from.node)
				res.fresh[fk] = true
				if from.frozen {
					res.frozen[fk] = true
				}
				res.why[fk] = s.places[why[p]].name
				continue
			}
			if back[p] {
				continue // a missed source: the closure put every origin of Back in Back, so this is unreachable
			}
			if s.c.strOpenGem(e.file) {
				s.c.strGemNote("view\tgem\t%s:%d", e.file.Name, e.file.line(e.node.GetLocation().StartOffset))
			}
			res.view[k] = true
		}
	}
	return res
}
