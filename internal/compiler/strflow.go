package compiler

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// strKey names a syntax node across the compile's passes: its file and span (decision 543).
type strKey struct {
	file     string
	off, len int
	name     string // a def's name: one attr_accessor's synthesized defs share their location
	copy     string // the method copy the node is read in, "" for the method as written (decision 657)
}

func strKeyOf(f *File, n parser.Node) strKey {
	l := n.GetLocation()
	k := strKey{file: f.Name, off: l.StartOffset, len: l.Length}
	if d, ok := n.(*parser.DefNode); ok {
		k.name = d.Name
	}
	return k
}

// strMutable is what the alias analysis chose for one compile: the sites, parameters and views of decision 543.
type strMutable struct {
	fresh  map[strKey]bool         // allocation sites built as *StrBuf (W1)
	frozen map[strKey]bool         // those that are frozen literals
	params map[strKey]map[int]bool // def node -> positional parameter indexes that are *StrBuf
	elems  map[strKey]map[int]bool // def node -> positional parameters that hold a container of them
	kw     map[strKey]map[string]bool
	why    map[strKey]string // per fresh site: the appending place, for the warning
	ivars  map[string]bool   // "Owner#@name" of each instance variable that holds one, Owner the class's full name (sfIvarKey)
	ivElem map[string]bool   // "Owner#@name" of each instance variable whose container's elements are mutable Strings
	nodes  map[strKey]bool   // every node the walk keyed whose place is in the class (the check mode's)
	locals map[strKey]bool   // a local's write whose local is in the class, for its `#:` annotation
	locEl  map[strKey]bool   // one whose container's elements are
	places []strCheckPlace   // the class, for the check mode's report
	report string            // the check mode's class summary (strRefusalReport)
}

type sfKind uint8

const (
	sfLocal sfKind = iota
	sfRet
	sfElem
	sfAnon
	sfFresh
	sfOpaque
	sfIvar
	sfStatic // a constant, global or class variable: shared only untyped (decision 619)
)

type sfPlace struct {
	kind   sfKind
	name   string
	file   *File
	node   parser.Node
	elem   int
	key    int // of a Hash's keys, kept only for the walk of encodings (decision 657)
	parent int
	def    *sfDef
	param  int    // positional index in def, or -1
	kwName string // keyword parameter name in def
	frozen bool
	class  string // the class of an object made here (a fresh String, `C.new`), by full name; "" when not known
	owner  string // an ivar's class or module, by full name; "" for one the walk cannot tie to an instance (a class body, `def self.x`, an instance_eval block)
}

type sfEdge struct {
	from, to int
}

type sfDef struct {
	node   *parser.DefNode
	file   *File
	params []int
	kws    map[string]int
	rest   bool
	ret    int
	yields []int
	owner  string // the class or module whose body holds the def, by full name (`A::B`, `A::B.self` for its class object); "" at the top level
	done   bool   // its body was walked: params and yields hold every place
	copy   string // the copy of the method this is (decision 657)
	answer int    // what the blocks given to it answer (strFlow.answer)
	open   []int  // its *rest, **opts and the like, whose arguments the walk does not match
}

type sfScope struct {
	vars  map[string]int
	def   *sfDef
	nexts []int // what a block's `next v` passes
	broke []int // and its `break v`
}

type strFlow struct {
	c        *Compiler
	file     *File
	places   []sfPlace
	edges    []sfEdge
	defs     map[string][]*sfDef
	byNode   map[*parser.DefNode]*sfDef
	scopes   []*sfScope
	seedAt   map[strKey][]int
	dyn      map[string]sfAt // method names self's send/method(:x) calls; any other dynamic call reaches a mutable parameter through a dispatcher or coerce, which refuse it
	thread   int             // > 0 inside a block that may run on another thread
	threads  map[int]parser.Node
	frozen   bool
	in       map[int][]int       // place -> the origins of its edges so far, for a receiver's kind
	pending  []*sfCall           // calls on a receiver a user method may answer, bound after the walk
	supers   map[string]string   // a class's superclass, by full name, for the initialize a new runs
	includes map[string][]string // the modules a class body includes, by full name
	lex      []*Class            // the class and module bodies the walk is in, for resolving a constant as Ruby does
	parent   map[int]int         // the closure's path back to a seed, which RUGAROO_STRBUF_WHY prints with an error
	debugWhy bool
	adj      map[int][]int // the closure's edges both ways, for the seeds a refused place reaches (refusedSeeds)
	statics  map[string]int
	ivars    map[string]int // sfIvarKey -> the ivar's place
	early    []sfEarly      // calls bound before the walk reached their callee's body
	writes   map[strKey]int // a local's `x = v`: its place, for an annotation on it
	selfOff  int            // > 0 inside a block whose self the walk does not know (instance_eval, define_method, Class.new)
	threadAt []sfAt         // every block that may run on another thread: a mutable ivar is reachable from any of them
	reflect  []sfReflect    // instance_variable_get/set calls, which read or write an ivar by name
	attrs    []*sfDef       // attr_reader/attr_writer/attr_accessor's defs, walked before the program
	loose    bool           // the fallback's walk (decision 619): it follows the operator writes looseWrite lists
	broke    []int          // what the breaks out of the block last walked pass
	throws   map[string]int // what is thrown to each tag (thrown)
	toS      []looseToS     // `x.to_s` calls, for keepToS
	tally    []sfTally      // `xs.tally` calls, for checkTally
	seedOf   map[int]strKey // a seed's place -> the first seed keyed to it, which seedName names
	code     string         // the fail-closed code of the refusal check is about to raise, for the check mode's report

	// typed callees (decision 586)
	typed     bool                       // the compile has a settled type-graph solve: a receiver the syntax leaves unknown binds what its graph type reaches (decision 586)
	retry     bool                       // a compile before inference: a refusal a join by name reached asks for the solve instead (needInfer)
	joins     int                        // calls on a receiver whose classes neither the syntax nor the graph gave: bound to every user method of the name
	synth     map[*parser.CallNode]bool  // calls the walk built itself (`o.x += v`'s reader and writer), which the graph never saw
	defOwner  map[*parser.DefNode]string // each def the compiler collected, by its owner's full name (placed)
	prepended map[string]bool            // the last name segment of every prepended module (placed)

	bin *binWalk // the walk is for binary Strings (#150), nil for a mutable String's
}

// sfReflect is an instance_variable_get/set call and the ivar it names ("" when the name is not a literal).
type sfReflect struct {
	at   sfAt
	name string
}

var strAppendFamily = setOf("<<", "concat", "append_as_bytes", "replace", "clear")

// strSelfReturns are String methods whose value is the receiver itself; strRecvKept, from MRI, adds the rest (§3.3).
var strSelfReturns = setOf("to_s", "to_str", "itself", "freeze", "force_encoding", "+@", "-@")

var sfElemReads = setOf("[]", "first", "last", "pop", "shift", "fetch", "delete_at", "at", "dig", "min", "max", "sample")
var sfElemBlocks = setOf("each", "each_with_index", "map", "collect", "select", "filter", "reject", "each_value", "map!", "select!", "reject!", "find", "detect", "sum", "count", "any?", "all?", "none?", "reverse_each", "flat_map", "each_with_object", "inject", "reduce", "sort_by", "min_by", "max_by", "partition", "group_by", "find_index", "take_while", "drop_while")
var sfSameElems = setOf("select", "filter", "reject", "sort", "sort_by", "reverse", "take", "drop", "uniq", "compact", "to_a", "entries", "rotate", "shuffle", "values", "take_while", "drop_while", "concat", "+", "-", "|", "&", "dup", "clone", "replace", "each", "each_with_index", "reverse_each", "freeze", "tap", "itself")
var sfThreadCalls = setOf("new", "start", "fork", "timeout", "push", "async")

// strFlowRun reads only syntax: a flow it cannot follow is an opaque origin, a compile error behind an appended String (decision 543, §2.3).
func (c *Compiler) strFlowRun(seeds, loose []strKey) {
	if len(seeds)+len(loose) == 0 {
		return
	}
	if c.round && len(loose) == 0 { // a round only solves the type graph, which never holds the flavor (§2.3); the final pass's walk reads its receiver types (decision 586)
		c.strSeen, c.strCollecting = nil, false // its seeded appends are refused again, in dry runs: nothing to note
		return
	}
	s := c.strFlowWalk(len(loose) > 0)
	if len(loose) > 0 {
		s.looseSites(loose)
	}
	if c.round || len(seeds) == 0 {
		return
	}
	c.strMut = s.solve(seeds)
	if c.env.StrbufCheck != "" && c.strMut != nil {
		c.strCheck = &strCheckState{wrapped: map[strKey]bool{}, cuts: map[string]int{}}
	}
}

// strFlowWalk walks the program's own files: the places a String may be in, and what flows between them.
func (c *Compiler) strFlowWalk(loose bool) *strFlow {
	s := c.newStrFlow()
	s.loose = loose
	var files []*File
	for _, uf := range c.userFiles {
		if uf.Root != nil && !uf.isPrelude() && !c.gemFile(uf) {
			files = append(files, uf)
		}
	}
	s.walk(files)
	return s
}

func (c *Compiler) newStrFlow() *strFlow {
	s := &strFlow{c: c, defs: map[string][]*sfDef{}, byNode: map[*parser.DefNode]*sfDef{}, seedAt: map[strKey][]int{},
		dyn: map[string]sfAt{}, threads: map[int]parser.Node{}, in: map[int][]int{}, parent: map[int]int{}, supers: map[string]string{}, includes: map[string][]string{},
		ivars: map[string]int{}, writes: map[strKey]int{}, synth: map[*parser.CallNode]bool{},
		typed: c.inferDone && c.infer != nil, retry: !c.inferDone || c.infer == nil}
	s.places = append(s.places, sfPlace{}) // id 0 is no place
	return s
}

// walk builds the places and edges of files.
func (s *strFlow) walk(files []*File) {
	for _, uf := range files {
		s.file = uf
		s.declareIn(uf.Root, "")
	}
	for _, def := range s.attrs {
		s.file, s.scopes = def.file, []*sfScope{{vars: map[string]int{}}}
		s.evalDef(def.node)
	}
	for _, uf := range files {
		s.file, s.frozen = uf, frozenLiteralComment.Match(uf.Src)
		s.scopes = []*sfScope{{vars: map[string]int{}}}
		s.stmts(uf.Root.Statements)
	}
	s.joinThrows()
	s.bindEarly()
	s.bindPending()
	s.joinFamilies()
	s.joinIvars()
}

// untypedEdits are the edits of keys whose receiver a String made in the program may be, by what flows into it alone
// (decision 642): an untyped `xs << x` that only an Array reaches is none.
func (c *Compiler) untypedEdits(keys []strKey) []strKey {
	if len(keys) == 0 {
		return nil
	}
	var out []strKey
	if catchCompileError(func() {
		s := c.strFlowWalk(true)
		from := map[int][]int{}
		for _, e := range s.edges {
			from[s.find(e.to)] = append(from[s.find(e.to)], s.find(e.from))
		}
		for to, recvs := range s.in { // `x.dup` is a String when x is
			for _, r := range recvs {
				from[s.find(to)] = append(from[s.find(to)], s.find(r))
			}
		}
		for _, k := range keys {
			if s.reachesString(from, s.seedAt[k]) {
				out = append(out, k)
			}
		}
	}) != nil {
		return nil
	}
	return out
}

// reachesString: a String made in the program, no frozen literal, flows into one of places along from.
func (s *strFlow) reachesString(from map[int][]int, places []int) bool {
	seen := map[int]bool{}
	todo := slices.Clone(places)
	for len(todo) > 0 {
		p := s.find(todo[len(todo)-1])
		todo = todo[:len(todo)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		if pl := s.places[p]; pl.kind == sfFresh && !pl.frozen && (pl.class == "String" || pl.node != nil && freshSite(pl.node)) {
			return true
		}
		todo = append(todo, from[p]...)
	}
	return false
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

// keyOf is the place of Hash i's keys.
func (s *strFlow) keyOf(i int) int {
	i = s.find(i)
	if s.places[i].key == 0 {
		e := s.place(sfPlace{kind: sfElem, name: "a key of " + s.places[i].name, file: s.places[i].file, node: s.places[i].node})
		s.places[i].key = e
	}
	return s.find(s.places[i].key)
}

// unify makes two places one: both names hold the same container.
func (s *strFlow) unify(a, b int, depth int) {
	a, b = s.find(a), s.find(b)
	if a == b || depth > 3 {
		if a != b && s.bin != nil {
			s.bin.giveUp = true
		}
		return
	}
	ea, eb := s.places[a].elem, s.places[b].elem
	ka, kb := s.places[a].key, s.places[b].key
	s.places[b].parent = a
	switch {
	case ka != 0 && kb != 0:
		s.unify(ka, kb, depth+1)
	case kb != 0:
		s.places[a].key = kb
	}
	switch {
	case ea != 0 && eb != 0:
		s.unify(ea, eb, depth+1)
	case eb != 0:
		s.places[a].elem = eb
	}
}

// edge records that the values of from may be held by to; their containers' elements are then the same places.
func (s *strFlow) edge(from []int, to int) {
	for _, o := range from {
		s.edges = append(s.edges, sfEdge{from: o, to: to})
		s.in[to] = append(s.in[to], o)
		if k := s.places[s.find(o)].kind; k != sfOpaque {
			s.unify(s.elemOf(o), s.elemOf(to), 0)
			if s.bin != nil {
				s.unify(s.keyOf(o), s.keyOf(to), 0)
			}
		}
	}
}

func (s *strFlow) opaque(n parser.Node) []int {
	return []int{s.place(sfPlace{kind: sfOpaque, name: s.text(n), node: n})}
}

func (s *strFlow) freshAt(n parser.Node) []int {
	return []int{s.place(sfPlace{kind: sfFresh, name: s.text(n), node: n})}
}

// freshStr is a site that makes a new String.
func (s *strFlow) freshStr(n parser.Node, frozen bool) []int {
	at := []int{s.place(sfPlace{kind: sfFresh, name: s.text(n), node: n, frozen: frozen, class: "String"})}
	s.seedAt[strKeyOf(s.file, n)] = at // a literal's element given to a gem is its own seed (decision 618)
	return at
}

// constClass is the full name of the class or module constant n names where the walk is, as Ruby resolves it
// (lexically, then by ancestry); "" for any other node, a constant holding a value, or one that does not resolve.
func (s *strFlow) constClass(n parser.Node) string {
	switch n.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
	default:
		return ""
	}
	var cls *Class
	if catchCompileError(func() { cls, _ = s.c.lookupConst(s.file, n, s.lex) }) != nil || cls == nil {
		return ""
	}
	return cls.RubyName
}

// recvConst names a constant receiver: the class it resolves to, or else its own text, a name no user method is
// defined under, so a call on a constant holding a value binds none (coerce refuses a flavor change there, §2.3).
func (s *strFlow) recvConst(n parser.Node) string {
	switch n.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		if k := s.constClass(n); k != "" {
			return k
		}
		return strings.TrimPrefix(s.file.text(n.GetLocation()), "::")
	}
	return ""
}

// bodyClass is the class or module a `class`/`module` keyword opens, and its full name: lexically under the
// enclosing body when it does not resolve (never "", the top level's owner).
func (s *strFlow) bodyClass(path parser.Node) (*Class, string) {
	var cls *Class
	if catchCompileError(func() { cls, _ = s.c.lookupConst(s.file, path, s.lex) }) == nil && cls != nil {
		return cls, cls.RubyName
	}
	name := strings.TrimPrefix(s.file.text(path.GetLocation()), "::")
	if len(s.lex) > 0 {
		name = s.lex[len(s.lex)-1].RubyName + "::" + name
	}
	return nil, name
}

// inBody walks fn inside a class or module body: constants there resolve under it.
func (s *strFlow) inBody(cls *Class, fn func()) {
	if cls == nil {
		fn()
		return
	}
	s.lex = append(s.lex, cls)
	defer func() { s.lex = s.lex[:len(s.lex)-1] }()
	fn()
}

// sfIvarKey is how both the walk and codegen name an instance variable of a class or module: `A::B#@x`.
func sfIvarKey(owner, name string) string { return owner + "#" + name }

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

// declareIn declares every def under n, each with the class or module whose body holds it ("" at the top level).
func (s *strFlow) declareIn(n parser.Node, owner string) {
	walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.ClassNode:
			cls, name := s.bodyClass(x.ConstantPath)
			if x.Superclass != nil { // resolved outside the body, as Ruby does
				if sup := s.constClass(x.Superclass); sup != "" {
					s.supers[name] = sup
				} else {
					s.supers[name] = strings.TrimPrefix(s.file.text(x.Superclass.GetLocation()), "::")
				}
			}
			s.inBody(cls, func() { s.declareIn(x.Body, name) })
			return false, false
		case *parser.ModuleNode:
			cls, name := s.bodyClass(x.ConstantPath)
			s.inBody(cls, func() { s.declareIn(x.Body, name) })
			return false, false
		case *parser.SingletonClassNode:
			s.declareIn(x.Body, owner+".self")
			return false, false
		case *parser.CallNode:
			if sfAttrMacros[x.Name] && x.Receiver == nil {
				s.declareAttrs(x, owner)
			}
			if (x.Name == "include" || x.Name == "extend") && x.Receiver == nil && owner != "" {
				into := owner
				if x.Name == "extend" {
					into += ".self"
				}
				for _, a := range callArgs(x) {
					if m := s.constClass(a); m != "" {
						s.includes[into] = append(s.includes[into], m)
					}
				}
			}
		case *parser.DefNode:
			o := owner
			if x.Receiver != nil { // `def self.x`: the class object's method
				o += ".self"
			}
			s.declare(x, o)
		}
		return false, true
	})
}

var sfAttrMacros = setOf("attr", "attr_reader", "attr_writer", "attr_accessor")

// declareAttrs declares an attribute macro's defs as the compiler synthesizes them (addModuleAttr): a reader returns the ivar, a writer stores its one parameter.
func (s *strFlow) declareAttrs(n *parser.CallNode, owner string) {
	kind, loc := attrKindOf(n.Name), n.Location
	for _, a := range callArgs(n) {
		sym, ok := a.(*parser.SymbolNode)
		if !ok {
			continue
		}
		name := sym.Unescaped.Value
		mk := func(dname string, ps *parser.ParametersNode, body parser.Node) {
			d := &parser.DefNode{Location: loc, Name: dname, NameLoc: loc, DefKeywordLoc: loc, Parameters: ps, Body: &parser.StatementsNode{Location: loc, Body: []parser.Node{body}}}
			s.declare(d, owner)
			s.attrs = append(s.attrs, s.byNode[d])
		}
		if kind.reads() {
			mk(name, nil, &parser.InstanceVariableReadNode{Location: loc, Name: "@" + name})
		}
		if kind.writes() {
			ps := &parser.ParametersNode{Location: loc, Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: name}}}
			mk(name+"=", ps, &parser.InstanceVariableWriteNode{Location: loc, Name: "@" + name, Value: &parser.LocalVariableReadNode{Location: loc, Name: name}})
		}
	}
}

func (s *strFlow) declare(d *parser.DefNode, owner string) {
	def := &sfDef{node: d, file: s.file, kws: map[string]int{}, owner: owner}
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
			s.edge(s.eval(p.Value), id)
		default: // a destructured parameter: its parts come from somewhere the walk does not follow
			out = append(out, 0)
		}
	}
	if def != nil {
		def.params = out
	}
	open := func(x parser.Node, id int) {
		s.edge(s.opaque(x), id)
		if def != nil {
			def.open = append(def.open, id)
		}
	}
	sink := func(p parser.Node) {
		walkNode(p, func(x parser.Node) (bool, bool) {
			switch x := x.(type) {
			case *parser.RequiredParameterNode:
				open(x, add(x.Name, x, -1, ""))
			case *parser.RestParameterNode:
				if x.Name != nil {
					id := add(*x.Name, x, -1, "")
					s.edge(s.opaque(x), s.elemOf(id))
					if def != nil {
						def.open = append(def.open, id)
					}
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
	if kr, ok := ps.KeywordRest.(*parser.KeywordRestParameterNode); ok && kr.Name != nil && s.bin != nil {
		id := add(*kr.Name, kr, -1, "")
		s.edge(s.opaque(kr), s.elemOf(id))
		if def != nil {
			def.open = append(def.open, id)
		}
	}
	for _, p := range ps.Keywords {
		switch p := p.(type) {
		case *parser.RequiredKeywordParameterNode:
			id := add(strings.TrimSuffix(p.Name, ":"), p, -1, strings.TrimSuffix(p.Name, ":"))
			if def != nil {
				def.kws[s.places[id].name] = id
			} else {
				s.edge(s.opaque(p), id)
			}
		case *parser.OptionalKeywordParameterNode:
			id := add(strings.TrimSuffix(p.Name, ":"), p, -1, strings.TrimSuffix(p.Name, ":"))
			s.edge(s.eval(p.Value), id)
			if def != nil {
				def.kws[s.places[id].name] = id
			} else {
				s.edge(s.opaque(p), id)
			}
		}
	}
	if b := amperParam(ps); s.loose && def != nil && b != nil && b.Name != nil {
		s.blockParam(def, *b.Name, b)
	}
	return out
}

// block walks a literal block or lambda; feed gives each positional parameter its origins (nil: not followed).
func (s *strFlow) block(b parser.Node, feed func(i int) []int) []int {
	val, _ := s.blockParams(b, feed)
	return val
}

// blockParams is block, also answering the block's positional parameters' places (0 for one not followed).
func (s *strFlow) blockParams(b parser.Node, feed func(i int) []int) ([]int, []int) {
	var ps parser.Node
	var body parser.Node
	switch b := b.(type) {
	case *parser.BlockNode:
		ps, body = b.Parameters, b.Body
	case *parser.LambdaNode:
		ps, body = b.Parameters, b.Body
	default:
		s.eval(b)
		return nil, nil
	}
	s.push(nil)
	defer s.pop()
	var ids []int
	if bp, ok := ps.(*parser.BlockParametersNode); ok && bp != nil {
		ids = s.params(bp.Parameters, nil)
		for i, id := range ids {
			if id == 0 {
				continue
			}
			var from []int
			if feed != nil {
				from = feed(i)
			}
			if from == nil {
				from = s.opaque(s.places[id].node)
				if s.bin != nil {
					s.bin.loose = append(s.bin.loose, id)
				}
			}
			s.edge(from, id)
		}
	} else if ps != nil { // numbered parameters or `it`: not followed
		sc := s.scopes[len(s.scopes)-1]
		for _, name := range []string{"it", "_1", "_2"} {
			id := s.place(sfPlace{kind: sfLocal, name: name, node: b, param: -1})
			sc.vars[name] = id
			if s.bin != nil && feed != nil && soleBlockParam(ps, name) {
				if from := feed(0); from != nil {
					s.edge(from, id)
					continue
				}
			}
			s.edge(s.opaque(b), id)
			if s.bin != nil {
				s.bin.loose = append(s.bin.loose, id)
				if feed != nil {
					for _, o := range feed(0) {
						s.bin.maybe = append(s.bin.maybe, sfEdge{from: o, to: id})
					}
				}
			}
		}
	}
	if body == nil {
		return nil, ids
	}
	val, sc := s.eval(body), s.scopes[len(s.scopes)-1]
	if s.loose {
		val = append(slices.Clone(val), sc.nexts...)
	}
	s.broke = sc.broke
	return val, ids
}

// soleBlockParam: a block whose parameters are ps takes one, the whole of what it is given, and calls it name.
func soleBlockParam(ps parser.Node, name string) bool {
	switch ps := ps.(type) {
	case *parser.ItParametersNode:
		return name == "it"
	case *parser.NumberedParametersNode:
		return name == "_1" && ps.Maximum == 1
	}
	return false
}

func sfIsFresh(n parser.Node) bool {
	return (&appendProof{}).fresh(n)
}

// eval is the places n's value may be: one arm per syntax node the analysis follows, any other's value is opaque.
func (s *strFlow) eval(n parser.Node) []int {
	if s.bin != nil {
		return s.bin.eval(s, n)
	}
	return s.eval0(n)
}

func (s *strFlow) eval0(n parser.Node) []int {
	if s.loose {
		if out, ok := s.looseWrite(n); ok {
			return out
		}
	}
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
		var cls *Class
		switch n := n.(type) {
		case *parser.ClassNode:
			cls, _ = s.bodyClass(n.ConstantPath)
		case *parser.ModuleNode:
			cls, _ = s.bodyClass(n.ConstantPath)
		}
		s.push(nil)
		s.inBody(cls, func() {
			for _, ch := range n.CompactChildNodes() {
				s.eval(ch)
			}
		})
		s.pop()
		return nil
	case *parser.LocalVariableReadNode, *parser.LocalVariableWriteNode, *parser.LocalVariableOrWriteNode, *parser.LocalVariableAndWriteNode,
		*parser.LocalVariableOperatorWriteNode, *parser.LocalVariableTargetNode:
		return s.evalLocal(n)
	case *parser.InstanceVariableReadNode, *parser.InstanceVariableWriteNode, *parser.InstanceVariableOrWriteNode, *parser.InstanceVariableAndWriteNode,
		*parser.InstanceVariableOperatorWriteNode, *parser.InstanceVariableTargetNode:
		return s.evalIvar(n)
	case *parser.CallOperatorWriteNode, *parser.CallOrWriteNode, *parser.CallAndWriteNode:
		return s.attrWrite(n)
	case *parser.ItLocalVariableReadNode:
		if s.bin != nil {
			return []int{s.local("it", 0)}
		}
		return s.opaque(n)
	case *sfNode:
		return n.ids
	case *parser.ConstantReadNode, *parser.ConstantWriteNode, *parser.GlobalVariableReadNode, *parser.GlobalVariableWriteNode,
		*parser.ClassVariableReadNode, *parser.ClassVariableWriteNode:
		return s.evalStatic(n)
	case *parser.MultiWriteNode:
		return s.multi(n)
	case *parser.StringNode:
		return s.freshStr(n, s.frozen)
	case *parser.InterpolatedStringNode:
		for _, p := range n.Parts {
			if e, ok := p.(*parser.EmbeddedStatementsNode); ok {
				s.stmts(e.Statements)
			}
		}
		return s.freshStr(n, false)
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
		if def := s.curDef(); s.loose && def != nil {
			return []int{s.answer(def)}
		}
		return s.opaque(n)
	case *parser.NextNode:
		if s.loose {
			return s.leaveBlock(n.Arguments, false)
		}
	case *parser.BreakNode:
		if s.loose {
			return s.leaveBlock(n.Arguments, true)
		}
	case *parser.LambdaNode:
		if s.loose {
			return s.runner(n, "Proc", s.block(n, nil))
		}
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
	s.walkDef(n, def)
	if s.bin != nil {
		for _, name := range s.bin.plan.copies[strKeyOf(s.file, n)] {
			s.walkDef(n, s.copyOf(def, name))
		}
	}
}

func (s *strFlow) walkDef(n *parser.DefNode, def *sfDef) {
	s.push(def)
	s.params(n.Parameters, def)
	if n.Body != nil {
		s.edge(s.eval(n.Body), def.ret)
	}
	s.pop()
	def.done = true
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
		s.edge(s.eval(n.Value), id)
		s.writes[strKeyOf(s.file, n)] = id
		s.seedAt[strKeyOf(s.file, n)] = []int{id} // `s = s + x` appended by decision 382 is keyed by its write
	case *parser.LocalVariableOrWriteNode:
		id = s.local(n.Name, n.Depth)
		s.edge(s.eval(n.Value), id)
	case *parser.LocalVariableAndWriteNode:
		id = s.local(n.Name, n.Depth)
		s.edge(s.eval(n.Value), id)
	case *parser.LocalVariableOperatorWriteNode: // `s += x` rebinds to a new String
		id = s.local(n.Name, n.Depth)
		s.eval(n.Value)
		f := s.freshAt(n)
		s.seedAt[strKeyOf(s.file, n)] = []int{id} // after freshAt, which keys the operator's new String: `s += x` appended by decision 382 is keyed by its write
		s.edge(f, id)
	case *parser.LocalVariableTargetNode:
		id = s.local(n.Name, n.Depth)
	}
	return []int{id}
}

// ivarPlace is the place of instance variable name on the current self: one per class or module and name, joined across an ancestry by joinIvars.
func (s *strFlow) ivarPlace(name string, n parser.Node) int {
	owner := ""
	if def := s.curDef(); def != nil && s.selfOff == 0 && !strings.HasSuffix(def.owner, ".self") {
		owner = def.owner
	}
	if owner == "" { // self is a class object, main, or an object an instance_eval block runs on: not followed
		return s.place(sfPlace{kind: sfIvar, name: name, node: n})
	}
	k := sfIvarKey(owner, name)
	if s.ivars[k] == 0 {
		s.ivars[k] = s.place(sfPlace{kind: sfIvar, name: name, node: n, owner: owner})
	}
	return s.ivars[k]
}

// evalStatic is a constant's, global's or class variable's read or write: its place.
func (s *strFlow) evalStatic(n parser.Node) []int {
	switch n := n.(type) {
	case *parser.ConstantReadNode:
		return s.static(n.Name, n, nil)
	case *parser.ConstantWriteNode:
		return s.static(n.Name, n, n.Value)
	case *parser.GlobalVariableReadNode:
		return s.static(n.Name, n, nil)
	case *parser.GlobalVariableWriteNode:
		return s.static(n.Name, n, n.Value)
	case *parser.ClassVariableReadNode:
		return s.static(n.Name, n, nil)
	case *parser.ClassVariableWriteNode:
		return s.static(n.Name, n, n.Value)
	}
	return nil
}

// static is the place of a constant, global or class variable, by name: two classes' of one name share it, which only
// makes the class larger.
func (s *strFlow) static(name string, n, value parser.Node) []int {
	id, ok := s.statics[name]
	if !ok {
		id = s.place(sfPlace{kind: sfStatic, name: name, node: n})
		if s.statics == nil {
			s.statics = map[string]int{}
		}
		s.statics[name] = id
	}
	if value != nil {
		s.edge(s.eval(value), id)
	}
	s.seedAt[strKeyOf(s.file, n)] = []int{id}
	return []int{id}
}

// evalIvar is an instance variable's read or write: its place.
func (s *strFlow) evalIvar(n parser.Node) []int {
	var id int
	switch n := n.(type) {
	case *parser.InstanceVariableReadNode:
		id = s.ivarPlace(n.Name, n)
		s.seedAt[strKeyOf(s.file, n)] = []int{id}
	case *parser.InstanceVariableWriteNode:
		id = s.ivarPlace(n.Name, n)
		s.edge(s.eval(n.Value), id)
	case *parser.InstanceVariableOrWriteNode:
		id = s.ivarPlace(n.Name, n)
		s.edge(s.eval(n.Value), id)
	case *parser.InstanceVariableAndWriteNode:
		id = s.ivarPlace(n.Name, n)
		s.edge(s.eval(n.Value), id)
	case *parser.InstanceVariableOperatorWriteNode: // `@s += x` rebinds to a new String; `@s <<= x` appends to the one it holds
		id = s.ivarPlace(n.Name, n)
		s.eval(n.Value)
		if n.BinaryOperator != "<<" {
			s.edge(s.freshAt(n), id)
		}
	case *parser.InstanceVariableTargetNode:
		id = s.ivarPlace(n.Name, n)
	}
	return []int{id}
}

// sfNode stands for a value the walk already has the places of, as a synthesized call's argument.
type sfNode struct {
	parser.Node
	ids []int
}

// attrWrite is `o.x += v`, `o.x ||= v` or `o.x &&= v`: the reader's call, then the writer's with the new value (a new String for an operator, `<<` aside).
func (s *strFlow) attrWrite(n parser.Node) []int {
	var recv, value parser.Node
	var rname, wname, op string
	switch n := n.(type) {
	case *parser.CallOperatorWriteNode:
		recv, value, rname, wname, op = n.Receiver, n.Value, n.ReadName, n.WriteName, n.BinaryOperator
	case *parser.CallOrWriteNode:
		recv, value, rname, wname = n.Receiver, n.Value, n.ReadName, n.WriteName
	case *parser.CallAndWriteNode:
		recv, value, rname, wname = n.Receiver, n.Value, n.ReadName, n.WriteName
	}
	loc := n.GetLocation()
	reader := &parser.CallNode{Location: loc, Receiver: recv, Name: rname}
	s.synth[reader] = true
	cur := s.call(reader)
	val := s.eval(value)
	switch op {
	case "":
	case "<<": // appends to the String the reader answers, then writes that same String back
		val = cur
	default:
		val = s.freshStr(n, false)
	}
	writer := &parser.CallNode{Location: loc, Receiver: recv, Name: wname, Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{&sfNode{Node: n, ids: val}}}}
	s.synth[writer] = true
	s.call(writer)
	if op != "" {
		return val
	}
	return append(slices.Clone(cur), val...)
}

// joinIvars makes an ivar one place across a class, its superclasses and the modules they include: one object field.
func (s *strFlow) joinIvars() {
	keys := slices.Sorted(maps.Keys(s.ivars))
	for i, a := range keys {
		oa, na, _ := strings.Cut(a, "#")
		for _, b := range keys[i+1:] {
			ob, nb, _ := strings.Cut(b, "#")
			if na != nb || !s.inAncestry(oa, ob) && !s.inAncestry(ob, oa) && !s.sharedIncluder(oa, ob) {
				continue
			}
			pa, pb := s.ivars[a], s.ivars[b]
			s.file = s.places[pa].file
			s.edge([]int{pa}, pb)
			s.edge([]int{pb}, pa)
		}
	}
}

// sharedIncluder: some class's ancestry holds both a and b (two modules one class includes, or a module and a class).
func (s *strFlow) sharedIncluder(a, b string) bool {
	for k := range s.supers {
		if s.inAncestry(k, a) && s.inAncestry(k, b) {
			return true
		}
	}
	for k := range s.includes {
		if s.inAncestry(k, a) && s.inAncestry(k, b) {
			return true
		}
	}
	return false
}

func (s *strFlow) array(n *parser.ArrayNode) []int {
	a := s.place(sfPlace{kind: sfAnon, name: "the Array " + s.text(n), node: n})
	for _, e := range n.Elements {
		sp, ok := e.(*parser.SplatNode)
		if !ok {
			s.edge(s.eval(e), s.elemOf(a))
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
			s.edge(s.opaque(r.Reference), s.eval(r.Reference)[0])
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
		s.edge(s.eval(args[0]), def.ret)
		return nil
	}
	for _, a := range n.Arguments.Arguments { // `return a, b` is an Array
		s.edge(s.eval(a), s.elemOf(def.ret))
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
		s.edge(o, def.yields[i])
	}
}

// generic walks a node the analysis has no rule for: its parts are evaluated, its value is opaque.
func (s *strFlow) generic(n parser.Node) []int {
	for _, ch := range n.CompactChildNodes() {
		if got := s.eval(ch); s.bin != nil && !isLoop(n) { // a loop's value is not its body's
			s.bin.lose(got)
		}
	}
	return s.opaque(n)
}

func (s *strFlow) hash(n parser.Node, elems []parser.Node) []int {
	h := s.place(sfPlace{kind: sfAnon, name: "the Hash " + s.text(n), node: n})
	for _, e := range elems {
		if a, ok := e.(*parser.AssocNode); ok {
			key := s.eval(a.Key)
			s.edge(s.eval(a.Value), s.elemOf(h))
			if s.bin != nil {
				s.edge(key, s.keyOf(h))
			}
			continue
		}
		s.generic(e)
	}
	return []int{h}
}

func (s *strFlow) multi(n *parser.MultiWriteNode) []int {
	target := func(t parser.Node) int {
		switch lt := t.(type) {
		case *parser.LocalVariableTargetNode:
			return s.local(lt.Name, lt.Depth)
		case *parser.InstanceVariableTargetNode:
			return s.ivarPlace(lt.Name, lt)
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
				s.edge(origins[i], id)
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
				s.edges = append(s.edges, sfEdge{from: s.elemOf(src), to: id})
				s.unify(s.elemOf(s.elemOf(src)), s.elemOf(id), 0)
			}
		}
	}
	if n.Rest != nil {
		s.generic(n.Rest)
	}
	return o
}

// sfAt is a node and its file.
type sfAt struct {
	file *File
	node parser.Node
}

// sfCall is one call the analysis walks: its receiver's and arguments' places, and the user methods it may run.
type sfCall struct {
	n      *parser.CallNode
	at     *parser.CallNode // the parsed call the graph recorded a receiver type for (`o.send(:x)` for `o.x`); nil for one the walk built
	rcls   string           // a constant receiver's class by full name, resolved at walk time (recvConst); "" for any other receiver
	recv   []int
	raw    []parser.Node
	args   [][]int
	kwargs *parser.KeywordHashNode
	user   []*sfDef
	ctor   bool             // a class object's new: its arguments bind initialize's parameters, its value is the object
	known  bool             // user methods of the name were bound
	kw     map[string][]int // each keyword argument's places
	blk    []int            // the literal block's positional parameters
	value  int              // a deferred call's value, which a bound user method's return flows into
	file   *File
	bound  map[*sfDef]bool // the user methods a deferred call was bound to
	lib    []int           // a deferred call's value if a library method answers it
	key    strKey          // the call, and the method copy it is in, for the plan of encodings
	libOn  bool            // lib flows into value: the receiver may be an object no user method answers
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

// sfSendAsCall is `o.send(:name, args)` on a receiver other than self as the call `o.name(args)`, nil for any other call.
func sfSendAsCall(n *parser.CallNode) *parser.CallNode {
	if n.Name != "send" && n.Name != "public_send" && n.Name != "__send__" || n.Receiver == nil || n.Block != nil {
		return nil
	}
	if _, self := n.Receiver.(*parser.SelfNode); self {
		return nil
	}
	args := callArgs(n)
	sym, ok := firstArg(args).(*parser.SymbolNode)
	if !ok {
		return nil
	}
	t := *n
	t.Name = sym.Unescaped.Value
	t.Arguments = nil
	if len(args) > 1 {
		t.Arguments = &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: args[1:]}
	}
	return &t
}

// sfAttrAssign: `o.name = v`'s method, whose call's value is v.
func sfAttrAssign(name string) bool {
	return strings.HasSuffix(name, "=") && name != "==" && name != "!=" && name != "<=" && name != ">=" && name != "===" && name != "[]="
}

// sfSelfBlocks run their block with a self the walk does not know: an ivar there is not followed.
var sfSelfBlocks = setOf("instance_eval", "instance_exec", "class_eval", "class_exec", "module_eval", "module_exec", "define_method", "define_singleton_method")

// sfIvarReflect read or write an ivar by name, which no place of the walk sees.
var sfIvarReflect = setOf("instance_variable_get", "instance_variable_set", "remove_instance_variable")

// noteReflect records a call that may read or write an ivar by name: instance_variable_get/set, `send` naming one or computed, Marshal's load.
func (s *strFlow) noteReflect(n *parser.CallNode, raw []parser.Node) {
	name, args := n.Name, raw
	if sfDynNames[name] && name != "instance_method" {
		sym, ok := firstArg(raw).(*parser.SymbolNode)
		if !ok { // a computed name may be instance_variable_get
			s.reflect = append(s.reflect, sfReflect{sfAt{s.file, n}, ""})
			return
		}
		name, args = sym.Unescaped.Value, raw[1:]
	}
	if c, ok := n.Receiver.(*parser.ConstantReadNode); ok && c.Name == "Marshal" && (name == "load" || name == "restore") { // it sets every ivar of what it loads
		s.reflect = append(s.reflect, sfReflect{sfAt{s.file, n}, ""})
		return
	}
	if !sfIvarReflect[name] {
		return
	}
	iv := ""
	if sym, ok := firstArg(args).(*parser.SymbolNode); ok {
		iv = sym.Unescaped.Value
	}
	s.reflect = append(s.reflect, sfReflect{sfAt{s.file, n}, iv})
}

// sfClassMaker: `Class.new do ... end` and its kin, whose block's defs and ivars belong to an anonymous class.
func sfClassMaker(n parser.Node) bool {
	c, ok := n.(*parser.ConstantReadNode)
	return ok && (c.Name == "Class" || c.Name == "Module" || c.Name == "Struct" || c.Name == "Data")
}

var sfDynNames = setOf("send", "public_send", "__send__", "method", "public_method", "instance_method")

// template walks the ERB template the call n renders (decision 111): its code runs where the call is and names the caller's
// locals. Its value is a new String.
func (s *strFlow) template(n *parser.CallNode) {
	t := s.c.erbSnippets[n]
	if t == nil || s.file == t {
		return
	}
	vars := map[string]int{}
	for i := len(s.scopes) - 1; i >= 0; i-- { // the names in view here, the innermost of each
		for name, id := range s.scopes[i].vars {
			if vars[name] == 0 {
				vars[name] = id
			}
		}
		if s.scopes[i].def != nil {
			break
		}
	}
	here := s.scopes[len(s.scopes)-1]
	for _, x := range t.Root.Statements.Body {
		if w, ok := x.(*parser.LocalVariableWriteNode); ok && erbDeclares(w) && vars[w.Name] == 0 {
			vars[w.Name] = s.local(w.Name, 0) // assigned further down
		}
	}
	file, frozen := s.file, s.frozen
	s.file, s.frozen = t, false
	s.scopes = append(s.scopes, &sfScope{vars: vars, def: here.def})
	s.stmts(t.Root.Statements)
	s.pop()
	s.file, s.frozen = file, frozen
}

// templateOutput is `<%= x %>`, `__erb1 << ((x).to_s)`: a copy of x.
func (s *strFlow) templateOutput(n *parser.CallNode) bool {
	if s.c.erbHosts[s.file] == nil || !erbOutput(n) {
		return false
	}
	for _, a := range callArgs(n) {
		if p, ok := a.(*parser.ParenthesesNode); ok {
			if st, ok := p.Body.(*parser.StatementsNode); ok && len(st.Body) == 1 {
				a = st.Body[0]
			}
		}
		if c, ok := a.(*parser.CallNode); ok && c.Name == "to_s" && c.Receiver != nil {
			s.eval(c.Receiver)
			continue
		}
		s.eval(a)
	}
	return true
}

func (s *strFlow) call(n *parser.CallNode) []int {
	if s.templateOutput(n) {
		return nil
	}
	defer s.template(n)                                      // after its receiver and arguments
	if (n.Name == "+@" || n.Name == "new") && sfIsFresh(n) { // `+"lit"`, String.new(s): a new String
		for _, a := range callArgs(n) {
			s.eval(a)
		}
		return s.freshStr(n, false)
	}
	at := n
	if s.synth[n] || s.selfOff > 0 { // a call the walk built, or one in a block whose self instance_eval may rebind where the graph keeps the method's
		at = nil
	}
	if t := sfSendAsCall(n); t != nil { // `o.send(:out)` compiles as the typed call `o.out` (§2.3)
		n = t
	}
	c := s.callArgs(n)
	c.at = at
	deferred := s.deferUser(c)
	if !deferred {
		s.bindUser(c)
		s.bindKwargs(c)
	}
	if sfDynNames[n.Name] {
		_, self := n.Receiver.(*parser.SelfNode)
		if sym, ok := firstArg(c.raw).(*parser.SymbolNode); ok && (n.Receiver == nil || self) && sym.Unescaped.Value != "initialize" {
			s.dyn[sym.Unescaped.Value] = sfAt{s.file, n}
		}
	}
	if n.Block != nil && n.Receiver != nil && sfThreadCalls[n.Name] && sfThreadConst(n.Receiver) {
		s.thread++
		s.threadAt = append(s.threadAt, sfAt{s.file, n})
		defer func() { s.thread-- }()
	}
	if n.Block != nil && (sfSelfBlocks[n.Name] || n.Name == "new" && sfClassMaker(n.Receiver)) {
		s.selfOff++
		defer func() { s.selfOff-- }()
	}
	s.noteReflect(n, c.raw)
	out := s.callValue(c)
	s.noteToS(c.n, c.recv, out)
	if !deferred {
		return out
	}
	c.value, c.lib = s.place(sfPlace{kind: sfAnon, name: "the value of " + s.text(n), node: n}), out // bound after the walk
	return []int{c.value}
}

// callValue walks the call's block and answers the call's value.
func (s *strFlow) callValue(c *sfCall) []int {
	n := c.n
	s.noteThrow(c)
	if out, ok := s.callBlock(c); ok {
		return out
	}
	if out, ok := s.ranValue(c); ok {
		return out
	}
	_, self := n.Receiver.(*parser.SelfNode)
	switch {
	case c.ctor:
		return []int{s.place(sfPlace{kind: sfAnon, name: "a new " + s.text(n.Receiver), node: n, class: c.rcls})}
	case sfAttrAssign(n.Name) && len(c.args) > 0: // `o.x = v` is v, whatever the writer returns
		return c.args[len(c.args)-1]
	case c.known && n.Receiver != nil && !self: // maybe a library method of the same name: that value is not followed
		return append(s.userRets(c), s.opaque(n)...)
	case c.known:
		return s.userRets(c)
	case n.Receiver == nil:
		return s.kernelCall(c)
	}
	return s.libraryCall(c)
}

func (s *strFlow) callArgs(n *parser.CallNode) *sfCall {
	c := &sfCall{n: n, raw: callArgs(n), file: s.file}
	if s.bin != nil {
		c.key = s.bin.key(s, n)
	}
	if n.Receiver != nil {
		c.rcls = s.recvConst(n.Receiver)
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
			if k := strKeyOf(s.file, a); s.seedAt[k] == nil { // an argument decision 405 refuses names it as the seed
				s.seedAt[k] = c.args[i]
			}
		}
	}
	if s.bin != nil {
		s.bin.callOf[n], s.bin.calls = c, append(s.bin.calls, c)
	}
	c.user = s.defs[n.Name]
	if c.ctor = n.Name == "new" && n.Receiver != nil && n.Block == nil; c.ctor {
		c.user = s.defs["initialize"]
	}
	s.evalKwargs(c)
	return c
}

// evalKwargs walks the keyword arguments, keeping each symbol key's places for binding.
func (s *strFlow) evalKwargs(c *sfCall) {
	if c.kwargs == nil {
		return
	}
	c.kw = map[string][]int{}
	for _, e := range c.kwargs.Elements {
		a, ok := e.(*parser.AssocNode)
		if !ok {
			s.generic(e)
			continue
		}
		o := s.eval(a.Value)
		if sym, ok := a.Key.(*parser.SymbolNode); ok {
			c.kw[sym.Unescaped.Value] = append(c.kw[sym.Unescaped.Value], o...)
		}
	}
}

// deferUser defers a call on a receiver other than self that a user method may answer: it is bound once the receiver's origins are known.
func (s *strFlow) deferUser(c *sfCall) bool {
	r := c.n.Receiver
	if r == nil || c.ctor || c.user == nil || sfDynNames[c.n.Name] {
		return false
	}
	if _, self := r.(*parser.SelfNode); self {
		return false
	}
	switch c.n.Name {
	case "define_method", "alias_method", "respond_to?":
		return false
	}
	c.bound = map[*sfDef]bool{}
	s.pending = append(s.pending, c)
	return true
}

// bindPending binds each deferred call whose receiver may be a program object, until none changes.
func (s *strFlow) bindPending() {
	for changed := true; changed; {
		changed = false
		for _, c := range s.pending {
			s.file = c.file
			for _, def := range s.callees(c) { // a later binding may widen a receiver's classes: bind what it newly allows
				if !c.bound[def] {
					c.bound[def], changed = true, true
					s.bindLate(c, def)
				}
			}
			if !c.libOn && !s.userOnly(c) {
				c.libOn, changed = true, true
				s.edge(c.lib, c.value)
			}
		}
	}
}

// joinFamilies gives an override and the method it overrides one flavor per parameter and return: one Go signature (§2.3).
func (s *strFlow) joinFamilies() {
	for _, defs := range s.defs {
		for i, a := range defs {
			for _, b := range defs[i+1:] {
				if a.owner == "" || b.owner == "" || !s.inAncestry(a.owner, b.owner) && !s.inAncestry(b.owner, a.owner) {
					continue
				}
				s.file = a.file
				for j := range min(len(a.params), len(b.params)) {
					if a.params[j] != 0 && b.params[j] != 0 {
						s.edge([]int{a.params[j]}, b.params[j])
					}
				}
				s.edge([]int{a.ret}, b.ret)
			}
		}
	}
}

// userOnly: every class the receiver may be is a program class whose own ancestry defines the method, so no library method answers.
func (s *strFlow) userOnly(c *sfCall) bool {
	classes, known := s.recvClasses(c)
	if !known {
		ks, typed := s.typedRecv(c)
		if !typed {
			return false
		}
		for _, k := range ks { // the graph's classes: each with its own ancestry
			own := s.classOwners(k)
			if !s.programClass(k.RubyName) || !slices.ContainsFunc(c.user, func(d *sfDef) bool { return own[d.owner] && s.placed(d) }) {
				return false
			}
		}
		return true
	}
	for k := range classes {
		if !s.programClass(k) {
			return false
		}
		if !slices.ContainsFunc(c.user, func(d *sfDef) bool { return s.inAncestry(k, d.owner) }) {
			return false
		}
	}
	return true
}

// typedRecv are the classes of this compile the call's receiver may be an instance of, by the settled type graph's
// receiver type (decision 586): a class and its subclasses, each member of a union, a module's includers, NilClass
// when it may be nil; false when the compile has no solve, the graph has no entry for the call, or its type does not
// name classes (untyped, a universal class, a class object, a type variable, a proc, a tuple). The one accessor
// decision 509's name walk and decision 583's ivar marks ask (decision 579).
func (s *strFlow) typedRecv(c *sfCall) ([]*Class, bool) {
	if !s.typed || c.at == nil {
		return nil, false
	}
	t, ok := s.c.settledRecv(c.file, c.at)
	if !ok || t == nil {
		return nil, false
	}
	t = s.c.rehome(t)
	ks, ok := s.c.ivarAskClasses(t, nil)
	if !ok || len(ks) == 0 {
		return nil, false
	}
	if sfNilable(t) { // ivarAskClasses leaves nil out: no ivars, but its methods answer the call
		ks = append(ks, s.c.classes["NilClass"])
	}
	return ks, true
}

// placed: the compiler collected def as a method of the class or module the walk names its owner, so a typed receiver
// whose ancestry lacks that owner cannot run it. A def the walk names wrongly (in a `Class.new` or `Struct.new` block,
// a body whose path did not resolve) or a prepended module's (copied into its class later, in link) is never dropped
// by a graph type: it keeps the join by name.
func (s *strFlow) placed(d *sfDef) bool {
	if s.defOwner == nil {
		s.defOwner, s.prepended = map[*parser.DefNode]string{}, map[string]bool{}
		for _, k := range s.c.classList {
			if s.bin != nil && k.metaOf != nil { // its defs are its class's singletonDefs, below
				continue
			}
			for _, m := range k.MethodList {
				if m.Node != nil {
					s.defOwner[m.Node] = k.RubyName
				}
			}
			for _, sd := range k.singletonDefs {
				s.defOwner[sd.node] = k.RubyName + ".self"
			}
		}
		for _, p := range s.c.prepends {
			if t := p.mod.file.text(p.mod.node.GetLocation()); t != "" {
				s.prepended[t[strings.LastIndex(t, ":")+1:]] = true
			}
		}
	}
	if s.prepended[d.owner[strings.LastIndex(d.owner, ":")+1:]] {
		return false
	}
	if o, ok := s.defOwner[d.node]; ok {
		return o == d.owner
	}
	k := s.c.classes[d.owner] // an attribute's def, which the walk built as the compiler did: the class must hold the compiler's, from the same macro
	if k == nil || !slices.Contains(s.attrs, d) || k.Methods[d.node.Name] == nil || k.Methods[d.node.Name].Node == nil {
		return false
	}
	m := k.Methods[d.node.Name]
	return m.File == d.file && m.Node.Location == d.node.Location
}

// sfNilable: a value of type t may be nil.
func sfNilable(t Type) bool {
	switch t := t.(type) {
	case TOpt, TNil:
		return true
	case TUnion:
		return slices.ContainsFunc(t.Members, sfNilable)
	case TAny, TClass, TFunc, TStrBuf, TTuple, TVar, TVoid:
	}
	return false
}

// classOwners are the classes and modules whose methods an object of class k answers: what the class bodies name
// (owners) and the linked ancestry, which also holds a module's own includes.
func (s *strFlow) classOwners(k *Class) map[string]bool {
	out := s.owners(k.RubyName)
	for _, a := range k.ancestors() {
		out[a.RubyName] = true
	}
	return out
}

// programClass: the class of full name k is the program's own.
func (s *strFlow) programClass(k string) bool {
	cls := s.c.classes[k]
	return cls != nil && cls.File != nil && !cls.File.isPrelude() && !s.c.gemFile(cls.File)
}

// inAncestry: owner is k, a superclass of k, or a module one of them includes.
func (s *strFlow) inAncestry(k, owner string) bool {
	for seen := map[string]bool{}; k != "" && !seen[k]; k = s.supers[k] {
		seen[k] = true
		if k == owner || slices.Contains(s.includes[k], owner) {
			return true
		}
	}
	return false
}

// bindLate joins a deferred call to a user method of its name: arguments, keywords, the block's parameters, the value.
func (s *strFlow) bindLate(c *sfCall, def *sfDef) {
	splat := slices.ContainsFunc(c.raw, isSplat)
	for i := range c.raw {
		s.bindArg(c, def, i, splat)
	}
	for name, o := range c.kw {
		if id := def.kws[name]; id != 0 {
			s.edge(o, id)
		}
	}
	for i, id := range c.blk {
		if id != 0 && i < len(def.yields) {
			s.edge([]int{def.yields[i]}, id)
		}
	}
	s.edge([]int{def.ret}, c.value)
}

// bindUser joins each argument to the parameter of every user method the call may run.
func (s *strFlow) bindUser(c *sfCall) {
	if c.n.Receiver != nil && c.user == nil || sfDynNames[c.n.Name] {
		return
	}
	switch c.n.Name {
	case "define_method", "alias_method", "respond_to?":
		return
	}
	c.user = s.callees(c)
	splat := slices.ContainsFunc(c.raw, isSplat)
	for _, def := range c.user {
		c.known = true
		for i := range c.raw {
			s.bindArg(c, def, i, splat)
		}
		if !def.done { // a def walked later (`list` calling `render_list` defined below it) has no parameter places yet
			s.early = append(s.early, sfEarly{c, def})
		}
	}
}

// sfEarly is a call bound to a def before the walk reached the def's body.
type sfEarly struct {
	c   *sfCall
	def *sfDef
}

// bindEarly binds what the walk could not when a call came before its callee's body: arguments, keywords and the block's parameters.
func (s *strFlow) bindEarly() {
	for _, e := range s.early {
		s.file = e.c.file
		splat := slices.ContainsFunc(e.c.raw, isSplat)
		for i := range e.c.raw {
			s.bindArg(e.c, e.def, i, splat)
		}
		for name, o := range e.c.kw {
			if id := e.def.kws[name]; id != 0 {
				s.edge(o, id)
			}
		}
		for i, id := range e.c.blk {
			switch {
			case id == 0:
			case i < len(e.def.yields):
				s.edge([]int{e.def.yields[i]}, id)
			default: // it yields nothing there: not followed
				s.edge(s.opaque(e.c.n), id)
			}
		}
	}
}

// ctorCallees are the initialize methods `C.new` may run: C's own or an ancestor's, when C is a constant the walk saw declared.
func (s *strFlow) ctorCallees(c *sfCall) []*sfDef {
	name := c.rcls
	if name == "" {
		return c.user
	}
	var out []*sfDef
	for seen := map[string]bool{}; name != "" && !seen[name]; name = s.supers[name] {
		seen[name] = true
		for _, d := range c.user {
			if d.owner == name {
				out = append(out, d)
			}
		}
		if len(out) > 0 {
			return out // the nearest initialize is the one new runs
		}
	}
	return out
}

// callees is the user methods the call runs, a method's copy where the plan of encodings has one for it.
func (s *strFlow) callees(c *sfCall) []*sfDef {
	out := s.calleesOf(c)
	if s.bin == nil || len(out) != 1 {
		return out
	}
	if name := s.bin.plan.calls[c.key]; name != "" {
		return []*sfDef{s.copyOf(out[0], name)}
	}
	return out
}

// calleesOf narrows the user methods of the call's name to those its receiver's classes reach (a top-level def is private).
func (s *strFlow) calleesOf(c *sfCall) []*sfDef {
	r := c.n.Receiver
	if c.ctor {
		return s.ctorCallees(c)
	}
	if _, self := r.(*parser.SelfNode); self || r == nil {
		return s.selfCallees(c.user)
	}
	classes, known := s.recvClasses(c)
	allowed := map[string]bool{}
	for k := range classes {
		maps.Copy(allowed, s.owners(k))
	}
	if known {
		return slices.DeleteFunc(slices.Clone(c.user), func(d *sfDef) bool { return d.owner == "" || !allowed[d.owner] })
	}
	ks, typed := s.typedRecv(c) // the syntax does not say: the graph's receiver type (decision 586), else every user method of the name
	if !typed {
		s.joins++
		return slices.DeleteFunc(slices.Clone(c.user), func(d *sfDef) bool { return d.owner == "" })
	}
	for _, k := range ks {
		maps.Copy(allowed, s.classOwners(k))
	}
	return slices.DeleteFunc(slices.Clone(c.user), func(d *sfDef) bool { return d.owner == "" || !allowed[d.owner] && s.placed(d) })
}

// selfCallees narrows a call on self inside an instance method of K to what an object of K or a subclass answers: K's ancestry, a subclass's override, a module a subclass includes, a top-level def.
func (s *strFlow) selfCallees(user []*sfDef) []*sfDef {
	def := s.curDef()
	if def == nil || s.selfOff > 0 || def.owner == "" || strings.HasSuffix(def.owner, ".self") {
		return user
	}
	k, own := def.owner, s.owners(def.owner)
	return slices.DeleteFunc(slices.Clone(user), func(d *sfDef) bool {
		return d.owner != "" && !own[d.owner] && !s.inAncestry(d.owner, k) && !s.sharedIncluder(k, d.owner)
	})
}

// recvClasses are the classes the receiver's origins (literals, `C.new`, class objects, through locals) say it may be; false if any is unknown.
func (s *strFlow) recvClasses(c *sfCall) (map[string]bool, bool) {
	if k := sfLiteralClass(c.n.Receiver); k != "" {
		return map[string]bool{k: true}, true
	}
	if c.rcls != "" { // a class object: its own methods, `def self.x` and `class << self`
		return map[string]bool{c.rcls + ".self": true}, true
	}
	out, seen := map[string]bool{}, map[int]bool{}
	todo := slices.Clone(c.recv)
	for len(todo) > 0 && len(seen) < 64 {
		p := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		pl := s.places[p]
		switch {
		case pl.class != "":
			out[pl.class] = true
		case pl.kind == sfAnon && sfLiteralClass(pl.node) != "":
			out[sfLiteralClass(pl.node)] = true
		case (pl.kind == sfLocal || pl.kind == sfElem || pl.kind == sfFresh || pl.kind == sfIvar) && len(s.in[p]) > 0:
			todo = append(todo, s.in[p]...)
		default:
			return nil, false
		}
	}
	return out, len(todo) == 0 && len(out) > 0
}

// sfLiteralClass is the class of a literal node, "" for any other.
func sfLiteralClass(n parser.Node) string {
	switch n.(type) {
	case *parser.ArrayNode:
		return "Array"
	case *parser.HashNode, *parser.KeywordHashNode:
		return "Hash"
	case *parser.StringNode, *parser.InterpolatedStringNode:
		return "String"
	case *parser.RangeNode:
		return "Range"
	case *parser.RegularExpressionNode:
		return "Regexp"
	case *parser.IntegerNode:
		return "Integer"
	case *parser.SymbolNode:
		return "Symbol"
	case *parser.FloatNode:
		return "Float"
	}
	return ""
}

// owners are the classes and modules whose methods an object of class k answers, as far as the syntax says.
func (s *strFlow) owners(k string) map[string]bool {
	out := map[string]bool{"Object": true, "Kernel": true, "BasicObject": true, "Enumerable": true, "Comparable": true, "Module": true, "Class": true}
	base, meta := strings.CutSuffix(k, ".self")
	suffix := ""
	if meta {
		suffix = ".self"
	}
	for seen := map[string]bool{}; base != "" && !seen[base]; base = s.supers[base] {
		seen[base], out[base+suffix] = true, true
		for _, m := range s.includes[base+suffix] {
			out[m] = true
		}
	}
	return out
}

func (s *strFlow) bindArg(c *sfCall, def *sfDef, i int, splat bool) {
	if _, kw := c.raw[i].(*parser.KeywordHashNode); kw || i >= len(def.params) && !def.rest {
		if kw && s.bin != nil && i < len(def.params) && def.params[i] != 0 { // an options Hash
			s.edge(s.opaque(c.raw[i]), def.params[i])
		}
		return
	}
	if !splat && i < len(def.params) && def.params[i] != 0 {
		s.edge(c.args[i], def.params[i])
		return
	}
	for _, p := range def.params { // the walk does not match a splat's arguments to parameters
		if p != 0 {
			s.edge(s.opaque(c.raw[i]), p)
		}
	}
}

func (s *strFlow) bindKwargs(c *sfCall) {
	for name, o := range c.kw {
		for _, def := range c.user {
			if id := def.kws[name]; id != 0 {
				s.edge(o, id)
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
		if !s.passBlock(c) {
			s.eval(c.n.Block)
		}
		if s.bin != nil && symbolArg(c.n.Block) != "" {
			if feed := s.blockFeed(c); feed != nil {
				s.bin.vals[s.bin.key(s, c.n.Block)] = feed(0)
			}
		}
		return nil, false
	}
	val, params := s.blockParams(blk, s.blockFeed(c))
	if s.bin != nil && c.known {
		s.bin.dropped = append(s.bin.dropped, val...)
	}
	if s.bin != nil && len(c.recv) > 0 { // what a parameter not followed may get: an element, or a part of one
		for _, id := range params {
			if id == 0 || !slices.Contains(s.bin.loose, id) {
				continue
			}
			for _, e := range s.elems(c.recv) {
				s.bin.maybe = append(s.bin.maybe, sfEdge{from: e, to: id}, sfEdge{from: s.elemOf(e), to: id})
			}
		}
	}
	c.blk = params
	if loopCall(c.n) {
		val = s.broke
	}
	if out, ok := s.blockValue(c, val); ok {
		return out, true
	}
	switch c.n.Name {
	case "map", "collect", "flat_map":
		if c.n.Receiver != nil && !c.known {
			a := s.place(sfPlace{kind: sfAnon, name: "the Array of " + s.text(c.n), node: c.n})
			s.edge(val, s.elemOf(a))
			return []int{a}, true
		}
	case "then", "yield_self":
		return val, true
	case "find", "detect", "min_by", "max_by":
		if s.bin != nil && s.hashRecv(c) {
			return []int{s.hashPair(c)}, true
		}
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
	if c.known {
		lib := s.libraryFeed(c)
		return func(i int) []int {
			var from []int
			if lib != nil && c.n.Receiver != nil { // the receiver may be a library object, whose method yields as MRI's does
				from = lib(i)
			}
			for _, def := range c.user {
				if i < len(def.yields) {
					from = append(from, def.yields[i])
				} else if !def.done && from == nil { // its yields are bound once the walk reaches it (bindEarly)
					from = []int{}
				}
			}
			return from
		}
	}
	return s.libraryFeed(c)
}

// libraryFeed is blockFeed for a library method of the call's name.
func (s *strFlow) libraryFeed(c *sfCall) func(int) []int {
	switch {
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
	case s.bin != nil && encParts[c.n.Name] && c.n.Receiver != nil:
		return func(int) []int { return s.bin.maker(s, c.n, c.recv, "") }
	case s.bin != nil && s.hashRecv(c):
		return s.hashFeed(c)
	case s.bin != nil && c.n.Name != "each_with_index" && blockTakes(c.n.Block) > 1: // the parts of each element
		return nil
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

// blockTakes is how many positional parameters a literal block names.
func blockTakes(b parser.Node) int {
	blk, ok := b.(*parser.BlockNode)
	if !ok {
		return 0
	}
	if ps, ok := blk.Parameters.(*parser.BlockParametersNode); ok && ps != nil && ps.Parameters != nil {
		return len(ps.Parameters.Requireds) + len(ps.Parameters.Optionals)
	}
	return 0
}

func (s *strFlow) kernelCall(c *sfCall) []int {
	switch c.n.Name {
	case "p", "pp":
		if len(c.raw) == 1 {
			return c.arg(0)
		}
	case "format", "sprintf":
		return s.freshStr(c.n, false)
	}
	return s.opaque(c.n)
}

// sfSymbolFresh is n's `&:dup`, whose method makes a new String, or nil.
func sfSymbolFresh(n *parser.CallNode) parser.Node {
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok {
		if sym, ok := ba.Expression.(*parser.SymbolNode); ok && freshStrCalls[sym.Unescaped.Value] {
			return ba
		}
	}
	return nil
}

// newStrings is `map(&:dup)`, whose elements are new Strings, or a number's to_s.
func (s *strFlow) newStrings(c *sfCall) ([]int, bool) {
	n := c.n
	if at := sfSymbolFresh(n); at != nil && (n.Name == "map" || n.Name == "collect") {
		if sym := at.(*parser.BlockArgumentNode).Expression.(*parser.SymbolNode); sym.Unescaped.Value == "clone" && s.c.userFreezesStr() { // each may be frozen, as clone's
			a := s.place(sfPlace{kind: sfAnon, name: s.text(n), node: n})
			s.edge(s.elems(c.recv), s.elemOf(a))
			return []int{a}, true
		}
		f := s.freshAt(n)
		s.edge(s.opaque(at), s.elemOf(f[0]))
		return f, true
	}
	if n.Name == "to_s" && s.recvNoString(c) {
		return s.opaque(n), true
	}
	return nil, false
}

// recvNoString: c's receiver is a literal that is no String, or the graph types it as something else.
func (s *strFlow) recvNoString(c *sfCall) bool {
	switch c.n.Receiver.(type) {
	case *parser.IntegerNode, *parser.FloatNode, *parser.SymbolNode:
		return true
	}
	ks, ok := s.typedRecv(c)
	return ok && !slices.Contains(ks, s.c.classes["String"])
}

// libraryCall is a call on a receiver no user method answers by name: a container's or a String's, by MRI's behaviour.
func (s *strFlow) libraryCall(c *sfCall) []int {
	n := c.n
	if r, ok := s.editCall(c); ok {
		return r
	}
	if r, ok := s.newStrings(c); ok {
		return r
	}
	switch {
	case n.Name == "<<" || n.Name == "push" || n.Name == "append" || n.Name == "unshift" || n.Name == "prepend":
		s.store(c, 0)
		return c.recv
	case n.Name == "[]=" || n.Name == "store" || n.Name == "insert":
		s.store(c, len(c.args)-1)
		if s.bin != nil && n.Name != "insert" && len(c.args) == 2 {
			for _, r := range c.recv {
				s.edge(c.args[0], s.keyOf(r))
			}
		}
		if n.Name == "insert" {
			return c.recv
		}
		return c.arg(len(c.args) - 1)
	case strRecvKept[strShape(n)] != "": // MRI answers the receiver itself for some input (`"".capitalize`): codegen refuses it on a mutable one
		return c.recv
	case n.Name == "delete": // Hash#delete and Array#delete answer an element, String#delete a new String
		return append(s.elems(c.recv), s.freshAt(n)...)
	case sfElemReads[n.Name]:
		s.seedAt[strKeyOf(s.file, n)] = s.elems(c.recv)
		return s.elems(c.recv)
	case strSelfReturns[n.Name] || n.Name == "tap" || n.Name == "each" || n.Name == "each_with_index" || n.Name == "append_as_bytes" || n.Name == "clear":
		return c.recv
	case n.Name == "concat" || n.Name == "replace": // an Array's concat shares the elements; a String's copies bytes
		s.shareElems(c.recv, c.args, false)
		return c.recv
	case s.c.keepsFrozen(n) && !s.recvNoString(c): // frozen when its receiver is: both are mutable Strings or neither
		f := []int{s.place(sfPlace{kind: sfAnon, name: s.text(n), node: n})}
		s.edge(c.recv, f[0])
		return f
	case sfSameElems[n.Name] || freshStrCalls[n.Name]:
		f := s.freshAt(n)
		if n.Name == "dup" || n.Name == "clone" { // a copy is of its receiver's class, which a later call's receiver asks
			s.in[f[0]] = append(s.in[f[0]], c.recv...)
		}
		s.shareElems(f, [][]int{c.recv}, false)
		if s.bin == nil || n.Name != "-" && n.Name != "&" { // whose elements are all the receiver's
			s.shareElems(f, c.args, true)
		}
		return f
	}
	return s.opaque(n)
}

// editCall notes an append-family call or a String's in-place edit (decision 573), answering the latter's value.
func (s *strFlow) editCall(c *sfCall) ([]int, bool) {
	n := c.n
	edit := (strBangs[n.Name] != "" || strEditNames[n.Name]) && n.Block == nil
	if strAppendFamily[n.Name] || edit {
		s.noteAppend(c)
	}
	switch {
	case n.Name == "slice!" && n.Block == nil: // a String's removed part is a new String (an Array's an element or a new Array)
		return append(s.elems(c.recv), s.freshAt(n)...), true
	case strBangs[n.Name] != "" && n.Block == nil: // a String's in-place edit answers the String itself, or nil
		return c.recv, true
	}
	return nil, false
}

// noteAppend keys an append's receiver to its places, which codegen may name as a seed.
func (s *strFlow) noteAppend(c *sfCall) {
	if k := strKeyOf(s.file, c.n.Receiver); s.seedAt[k] == nil {
		s.seedAt[k] = c.recv
	}
}

// store moves the arguments from index from on into the receiver's elements.
func (s *strFlow) store(c *sfCall, from int) {
	for _, r := range c.recv {
		for i := max(from, 0); i < len(c.args); i++ {
			s.edge(c.args[i], s.elemOf(r))
		}
	}
}

// shareElems makes the elements of every place in each of srcs the same as those of every place in dst.
func (s *strFlow) shareElems(dst []int, srcs [][]int, followedOnly bool) {
	for _, d := range dst {
		for _, src := range srcs {
			for _, a := range src {
				if k := s.places[s.find(a)].kind; followedOnly && (k == sfFresh || k == sfOpaque) {
					if s.bin != nil {
						s.edge(s.opaque(s.places[a].node), s.elemOf(d))
					}
					continue
				}
				s.unify(s.elemOf(a), s.elemOf(d), 0)
				if s.bin != nil {
					s.unify(s.keyOf(a), s.keyOf(d), 0)
				}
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

// looseSites are the new Strings of classes the typed analysis refused: each is a *StrBuf held untyped, as a gem's is
// (decision 619). A String another thread may reach stays an error, as an append to it would race.
func (s *strFlow) looseSites(seeds []strKey) {
	m, why := s.closure(seeds)
	lost := s.c.env.StrbufLoose || slices.ContainsFunc(seeds, func(k strKey) bool { return !s.madeHere(k) })
	for _, p := range slices.Sorted(maps.Keys(m)) {
		pl := s.places[p]
		if _, ok := s.threads[p]; ok && pl.kind == sfLocal {
			s.checkLocal(&strMutable{}, p, why)
		}
		if len(s.threadAt) > 0 && (pl.kind == sfIvar || pl.kind == sfStatic) {
			at := s.threadAt[0]
			s.c.errorf(pl.file, pl.node, "undefined method << for String: %s, and it is held in `%s`, which a block that may run on another thread (line %d) can reach; build a String per thread and join them",
				s.seedName(p, why), pl.name, at.file.line(at.node.GetLocation().StartOffset))
		}
		if pl.node == nil || pl.file == nil {
			continue
		}
		call, ok := pl.node.(*parser.CallNode)
		_, sym := pl.node.(*parser.BlockArgumentNode) // sfSymbolFresh
		if pl.kind == sfFresh || pl.kind == sfOpaque && (sym || ok && call.Receiver != nil && freshStrCalls[call.Name]) {
			s.c.strSites[strKeyOf(pl.file, pl.node)] = pl.frozen
		}
		lost = lost || pl.kind == sfOpaque || pl.kind == sfFresh && ok && !freshSite(call) // a `strip` may also be a user's method that hands out what it keeps
	}
	s.checkTally(m)
	s.keepToS(m, lost)
	if !lost {
		return
	}
	for _, pl := range s.places { // one came from where the walk does not follow: any String made to be changed, as in a gem
		if pl.kind == sfFresh && pl.node != nil && pl.file != nil && freshSite(pl.node) {
			s.c.strSites[strKeyOf(pl.file, pl.node)] = pl.frozen
		}
	}
}

// madeHere: the walk follows k's Strings to a place that makes one. `h[:a] << x` on a Hash.new(+"") has none.
func (s *strFlow) madeHere(k strKey) bool {
	m, _ := s.closure([]strKey{k})
	for p := range m {
		if s.places[p].kind == sfFresh {
			return true
		}
	}
	return len(m) == 0
}

// solve closes the seeds' alias class over the edges both ways (every origin is in the class, §2.4) and checks each place in it.
func (s *strFlow) solve(seeds []strKey) *strMutable {
	m, why := s.closure(seeds)
	if os.Getenv("RUGAROO_STRBUF_WHY") != "" {
		s.debugWhy = true
	}
	if len(m) == 0 {
		return nil
	}
	res := &strMutable{fresh: map[strKey]bool{}, frozen: map[strKey]bool{}, params: map[strKey]map[int]bool{}, elems: map[strKey]map[int]bool{},
		kw: map[strKey]map[string]bool{}, why: map[strKey]string{}, ivars: map[string]bool{}, ivElem: map[string]bool{}}
	ids := slices.Sorted(maps.Keys(m))
	var refused *compileError // the first refusal, carrying every refused place's seeds: a suite drops them all at once
	var refusals []sfRefusal
	for _, p := range ids {
		s.code = "?"
		ce := s.checkNoting(res, p, why, seeds)
		if ce != nil {
			refusals = append(refusals, sfRefusal{p: p, code: s.code, seeds: ce.drop})
			if refused == nil {
				refused = ce
			} else {
				for _, k := range ce.drop {
					if !slices.Contains(refused.drop, k) {
						refused.drop = append(refused.drop, k)
					}
				}
			}
		}
	}
	if refused != nil && s.retry && s.joins > 0 { // the graph's receiver types may narrow those joins: solve it first (decision 586)
		panic(needInfer{})
	}
	if s.c.env.StrbufCheck != "" {
		res.report = s.strRefusalReport(m, refusals, seeds)
		if refused != nil {
			s.c.strCheckWrite(res.report)
		}
	}
	if refused != nil {
		panic(*refused)
	}
	s.heldParams(res, m)
	res.locals, res.locEl = map[strKey]bool{}, map[strKey]bool{}
	for k, id := range s.writes {
		res.locals[k] = m[s.find(id)]
		if e := s.places[s.find(id)].elem; e != 0 {
			res.locEl[k] = m[s.find(e)]
		}
	}
	if s.c.env.StrbufCheck != "" {
		s.checkPlaces(res, m, ids, why)
	}
	for k, id := range s.ivars {
		if e := s.places[s.find(id)].elem; e != 0 && m[s.find(e)] {
			res.ivElem[k] = true
		}
	}
	return res
}

// closure is the places the seeds' Strings may be in, each with the appended place that brought it in.
func (s *strFlow) closure(seeds []strKey) (map[int]bool, map[int]int) {
	adj := map[int][]int{}
	for _, e := range s.edges {
		from, to := s.find(e.from), s.find(e.to)
		adj[from], adj[to] = append(adj[from], to), append(adj[to], from)
	}
	s.adj = adj
	// why roots only at a seed's place, an append codegen refused (so a String's), never at another `<<` the walk
	// noted, which may be an Array's push (`@log << "b"`): naming only, membership is the same.
	m, why := map[int]bool{}, map[int]int{}
	s.seedOf = map[int]strKey{}
	var todo []int
	for _, k := range seeds {
		for _, id := range s.seedAt[k] {
			id = s.find(id)
			todo = append(todo, id)
			why[id] = id
			if _, ok := s.seedOf[id]; !ok {
				s.seedOf[id] = k
			}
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
				s.parent[q] = p
				why[q] = why[p]
			}
			todo = append(todo, q)
		}
	}
	return m, why
}

// seedName says why the place p reached is mutable: the append that brought it in.
func (s *strFlow) seedName(p int, why map[int]int) string {
	w := why[p]
	if k, ok := s.seedOf[w]; ok {
		if f := s.fileNamed(k.file); f != nil {
			return fmt.Sprintf("`%s` is appended to through an alias on line %d, so rugaroo shares it as a mutable String (decision 543)", s.places[w].name, f.line(k.off))
		}
	}
	return fmt.Sprintf("`%s` is appended to through an alias, so rugaroo shares it as a mutable String (decision 543)", s.places[w].name)
}

// check records what place p of the class asks of codegen, or raises the error that keeps it from being shared.
func (s *strFlow) check(res *strMutable, p int, why map[int]int) {
	pl := s.places[p]
	if s.debugWhy && pl.kind == sfOpaque {
		s.printPath(p)
	}
	switch pl.kind {
	case sfOpaque:
		s.code = "O"
		line := pl.file.line(pl.node.GetLocation().StartOffset)
		if why[p] == p { // the receiver itself: an attribute, a call or a constant the analysis does not follow
			s.c.errorf(pl.file, pl.node, "undefined method << for String: Strings are immutable in rugaroo, and rugaroo does not follow where the String `%s` comes from, so it cannot share it as a mutable String (decision 543); append to a local String started fresh (`+\"\"`, `String.new`, or `%s.dup`), and store that", pl.name, pl.name)
		}
		s.c.errorf(pl.file, pl.node, "undefined method << for String: %s, but it may hold the String from `%s` on line %d, which something else may still hold; start it fresh (`+\"\"`, `String.new`, or `%s.dup`) and append to that",
			s.seedName(p, why), pl.name, line, pl.name)
	case sfFresh:
		k := strKeyOf(pl.file, pl.node)
		res.fresh[k], res.frozen[k], res.why[k] = true, pl.frozen, s.places[why[p]].name
	case sfLocal:
		s.checkLocal(res, p, why)
	case sfIvar:
		s.checkIvar(res, p, why)
	case sfStatic:
		s.code = "O"
		s.c.errorf(pl.file, pl.node, "undefined method << for String: Strings are immutable in rugaroo, and %s, but `%s` holds it", s.seedName(p, why), pl.name)
	case sfRet, sfElem, sfAnon:
	}
}

// checkIvar records an instance variable of the class, or refuses one whose object the walk cannot tie down.
func (s *strFlow) checkIvar(res *strMutable, p int, why map[int]int) {
	pl := s.places[p]
	line := func(at sfAt) int { return at.file.line(at.node.GetLocation().StartOffset) }
	if s.debugWhy {
		s.printPath(p)
	}
	if pl.owner == "" {
		s.code = "O-ivar"
		held := s.seedName(p, why) + ", but it may be held in `" + pl.name + "` here"
		if why[p] == p {
			held = "`" + pl.name + "` is appended to here, and rugaroo shares such a String as a mutable String (decision 543) only in an object's instance variable"
		}
		s.c.errorf(pl.file, pl.node, "undefined method << for String: %s; `%s` is an instance variable of a class object, of main or of a block's self (instance_eval, define_method, Class.new), which rugaroo does not follow; keep the String in an instance variable of an object, or in a local", held, pl.name)
	}
	if len(s.threadAt) > 0 {
		s.code = "T-ivar"
		at := s.threadAt[0]
		s.c.errorf(pl.file, pl.node, "undefined method << for String: %s, and it is held in `%s`, which a block that may run on another thread (line %d) can reach; build a String per thread and join them",
			s.seedName(p, why), pl.name, line(at))
	}
	for _, r := range s.reflect {
		if r.name == "" || r.name == pl.name {
			s.code = "D-ivar"
			s.c.errorf(r.at.file, r.at.node, "undefined method << for String: %s, and it is held in `%s`, which %s reads or writes by name here, where rugaroo does not follow it; call the attribute instead",
				s.seedName(p, why), pl.name, r.at.node.(*parser.CallNode).Name)
		}
	}
	res.ivars[sfIvarKey(pl.owner, pl.name)] = true
}

func (s *strFlow) checkLocal(res *strMutable, p int, why map[int]int) {
	pl := s.places[p]
	if n, ok := s.threads[p]; ok {
		s.code = "T"
		s.c.errorf(pl.file, n, "undefined method << for String: %s, but it is shared with a block that may run on another thread (line %d); build a String per thread and join them",
			s.seedName(p, why), pl.file.line(n.GetLocation().StartOffset))
	}
	if pl.def == nil {
		return
	}
	if at, ok := s.dyn[pl.def.node.Name]; ok {
		s.code = "D"
		if s.debugWhy {
			s.printPath(p)
		}
		s.c.errorf(at.file, at.node, "undefined method << for String: %s, but `%s` has a mutable String parameter and is called dynamically on line %d; annotate it `#: String`, or type the receiver",
			s.seedName(p, why), pl.def.node.Name, at.file.line(at.node.GetLocation().StartOffset))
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

// printPath writes the closure's path from p back to its seed, one place per line (RUGAROO_STRBUF_WHY).
func (s *strFlow) printPath(p int) {
	for range 64 {
		pl, at := s.places[p], ""
		if pl.file != nil && pl.node != nil {
			at = fmt.Sprintf("%s:%d", pl.file.Name, pl.file.line(pl.node.GetLocation().StartOffset))
		}
		fmt.Fprintf(os.Stderr, "rugaroo: mutable String path: %s %s\n", pl.name, at)
		q, ok := s.parent[p]
		if !ok || q == p {
			return
		}
		p = q
	}
}

// checkPlaces keeps the class for RUGAROO_STRBUF_CHECK: its places and every node keyed to one.
func (s *strFlow) checkPlaces(res *strMutable, m map[int]bool, ids []int, why map[int]int) {
	res.nodes = map[strKey]bool{}
	for k, ps := range s.seedAt {
		if slices.ContainsFunc(ps, func(p int) bool { return m[s.find(p)] }) {
			res.nodes[k] = true
		}
	}
	for _, p := range ids {
		pl := s.places[p]
		cp := strCheckPlace{kind: pl.kind, name: pl.name, why: s.seedName(p, why), param: pl.param, owner: pl.owner}
		if pl.node != nil && pl.file != nil {
			cp.at = fmt.Sprintf("%s:%d", pl.file.Name, pl.file.line(pl.node.GetLocation().StartOffset))
			cp.key = strKeyOf(pl.file, pl.node)
		}
		switch {
		case pl.def != nil && pl.def.node != nil:
			cp.key = strKeyOf(pl.def.file, pl.def.node)
		case pl.kind == sfRet:
			if d, ok := pl.node.(*parser.DefNode); ok {
				cp.key = strKeyOf(pl.file, d)
			}
		}
		res.places = append(res.places, cp)
	}
}

// checkNoting is check, with a refusal naming the seeds whose Strings reach p: a test suite's compile drops them and
// tries again, so the tests that append to them stay skips and the others get their mutable Strings (cmd/rubyspec).
func (s *strFlow) checkNoting(res *strMutable, p int, why map[int]int, seeds []strKey) (refused *compileError) {
	defer func() {
		if r := recover(); r != nil {
			ce, ok := r.(compileError)
			if !ok {
				panic(r)
			}
			ce.drop = s.refusedSeeds(p, seeds)
			refused = &ce
		}
	}()
	s.check(res, p, why)
	return nil
}

// refusedSeeds is the seeds connected to place p.
func (s *strFlow) refusedSeeds(p int, seeds []strKey) []strKey {
	seen := map[int]bool{p: true}
	todo := []int{p}
	for len(todo) > 0 {
		q := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, r := range s.adj[q] {
			if !seen[r] {
				seen[r] = true
				todo = append(todo, r)
			}
		}
	}
	var out []strKey
	for _, k := range seeds {
		for _, id := range s.seedAt[k] {
			if seen[s.find(id)] {
				out = append(out, k)
				break
			}
		}
	}
	return out
}
