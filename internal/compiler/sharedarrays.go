package compiler

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Decision 656: a mixed literal is a tuple, a value, so whatever takes it as an Array gets a copy (decision 22). Where
// the program changes that Array the change is lost. This pass walks back from every call in user code that changes an
// Array to the literals it can change, through locals, parameters, instance variables, constants, returns and elements;
// those literals are Arrays from the start. Methods are matched by name: a literal found too many is still the Array Ruby has.

// litKey names an Array literal by its file and offset.
type litKey struct {
	file string
	off  int
}

// sharedPlace holds a value: a local or parameter of a scope, or (scope nil) an instance variable, constant, method
// result or yielded value by name.
type sharedPlace struct {
	scope parser.Node
	name  string
}

// sharedEdge: a place's value, or what is at levels of elements inside it, is node's, or what is up levels inside that.
type sharedEdge struct {
	node  parser.Node
	scope parser.Node
	file  *File
	at    int
	up    int
	local bool // the write of a local
	own   bool // a receiver its own scope changes
}

type sharedArrays struct {
	c       *Compiler
	in      map[sharedPlace][]sharedEdge
	defs    map[string]bool
	seeds   []sharedEdge
	merges  []sharedEdge   // receivers of merge, which changes a Set
	iters   []sharedEdge   // receivers of a loop over an Array
	sizes   map[litKey]int // for findPairLits: how many elements a literal has
	pairs   []sharedEdge   // values read as a fixed number of fields: destructured, or asked first, last or [0]
	idents  []sharedEdge   // values asked which object they are, or frozen: a tuple has no answer
	seen    map[sharedSeen]bool
	lits    map[litKey]bool
	changed map[sharedPlace]bool // the places whose own Array something changes
}

type sharedSeen struct {
	node  parser.Node
	place sharedPlace
	depth int
}

// sharedDepth is how many levels of elements the pass follows.
const sharedDepth = 3

var (
	sharedSelf  = setOf("<<", "push", "append", "unshift", "prepend", "insert", "concat", "replace", "fill", "clear", "each", "each_with_index", "each_slice", "reverse_each", "freeze", "itself", "tap", "dup", "clone", "to_a", "delete_if", "keep_if")
	sharedElem  = setOf("[]", "first", "last", "fetch", "dig", "at", "sample", "pop", "shift", "find", "detect", "delete", "delete_at", "min_by", "max_by")
	sharedInner = setOf("select", "filter", "reject", "sort", "sort_by", "reverse", "rotate", "take", "drop", "compact", "uniq", "values", "+", "|", "-", "&", "merge", "to_h", "shuffle", "take_while", "drop_while")
	sharedPuts  = setOf("<<", "push", "append", "unshift", "prepend", "add")
)

// findSharedArrays runs the pass over the program's own files.
func (c *Compiler) findSharedArrays() {
	s := &sharedArrays{c: c, in: map[sharedPlace][]sharedEdge{}, defs: map[string]bool{}, seen: map[sharedSeen]bool{}, lits: map[litKey]bool{}, changed: map[sharedPlace]bool{}}
	var files []*File
	for _, uf := range c.userFiles {
		if uf.Root == nil || c.pruneGems && c.gemFile(uf) {
			continue
		}
		files = append(files, uf)
		walkNode(uf.Root, func(n parser.Node) (bool, bool) {
			if d, ok := n.(*parser.DefNode); ok {
				s.defs[d.Name] = true
			}
			return false, true
		})
	}
	for _, uf := range files {
		s.walk(uf, uf.Root, uf.Root, "")
	}
	for _, e := range s.seeds {
		s.mark(e, 0)
	}
	c.sharedLits, c.sharedChanged = s.lits, s.changed
	s.seen, s.changed = map[sharedSeen]bool{}, map[sharedPlace]bool{}
	for _, e := range s.merges {
		s.mark(e, 0)
	}
	c.setMerged = s.changed
	s.seen, s.lits = map[sharedSeen]bool{}, map[litKey]bool{}
	for _, e := range s.iters {
		s.mark(e, 0)
	}
	c.iterLits = s.lits
	if c.pairRows {
		c.findPairLits(s)
	}
}

// findPairLits finds the literals of one element type that the program reads as a fixed number of fields and nothing
// changes, loops over or asks the identity of: the retry after a nil error makes them tuples (decision 629). Literals of
// two lengths that reach one read are lists (`xs.last` of a `[1, 2]` and a `[1, 2, 5, 3]`), and stay Arrays.
func (c *Compiler) findPairLits(s *sharedArrays) {
	s.sizes = map[litKey]int{}
	reach := func(e sharedEdge) map[litKey]bool {
		s.seen, s.lits = map[sharedSeen]bool{}, map[litKey]bool{}
		s.mark(e, e.up)
		return s.lits
	}
	c.pairLits = map[litKey]bool{}
	not := []map[litKey]bool{c.sharedLits, c.iterLits}
	for _, e := range s.pairs {
		lits := reach(e)
		maps.Copy(c.pairLits, lits)
		sizes := map[int]bool{}
		for k := range lits {
			sizes[s.sizes[k]] = true
		}
		if len(sizes) > 1 {
			not = append(not, lits)
		}
	}
	for _, e := range s.idents {
		not = append(not, reach(e))
	}
	for _, lits := range not {
		for k := range lits {
			delete(c.pairLits, k)
		}
	}
}

// pairLiteral reports a literal of file that is a tuple though its elements, ts, are of one type (findPairLits).
func (c *Compiler) pairLiteral(file *File, n *parser.ArrayNode, ts []Type) bool {
	if !c.pairRows || file == nil || !c.userFile(file) || len(ts) < 2 || len(ts) > 3 || slices.ContainsFunc(n.Elements, isSplat) {
		return false
	}
	return c.pairLits[litKey{file.Name, n.Location.StartOffset}] && !slices.ContainsFunc(ts, func(t Type) bool { return t == nil || isNil(t) || isAny(t) || isVoid(t) })
}

func (s *sharedArrays) edge(p sharedPlace, e sharedEdge) { s.in[p] = append(s.in[p], e) }

// walk records what flows into each place below n, a node of scope inside method def.
func (s *sharedArrays) walk(file *File, n, scope parser.Node, def string) { //nolint:cyclop // one case per node kind
	if n == nil {
		return
	}
	at := func(v parser.Node) sharedEdge { return sharedEdge{node: v, scope: scope, file: file} }
	global := func(name string) sharedPlace { return sharedPlace{name: name} }
	args := func(name string, a *parser.ArgumentsNode) {
		if a == nil {
			return
		}
		for i, v := range a.Arguments {
			switch v := v.(type) {
			case *parser.SplatNode: // its elements fill the parameters from here on
				e := at(v.Expression)
				e.up = 1
				s.edge(global(argPlace(name, "*")), e)
			case *parser.KeywordHashNode:
				for _, el := range v.Elements {
					if as, ok := el.(*parser.AssocNode); ok {
						if k, ok := as.Key.(*parser.SymbolNode); ok {
							s.edge(global(argPlace(name, k.Unescaped.Value)), at(as.Value))
						}
					}
				}
			default:
				s.edge(global(argPlace(name, strconv.Itoa(i))), at(v))
			}
		}
	}
	switch v := n.(type) {
	case *parser.DefNode:
		s.params(file, v, v.Parameters, "arg:"+v.Name, nil)
		s.edge(global("ret:"+v.Name), sharedEdge{node: v.Body, scope: v, file: file})
		for _, ch := range v.CompactChildNodes() {
			s.walk(file, ch, v, v.Name)
		}
		return
	case *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
		for _, ch := range v.CompactChildNodes() {
			s.walk(file, ch, v, "")
		}
		return
	case *parser.LambdaNode:
		if bp, ok := v.Parameters.(*parser.BlockParametersNode); ok {
			s.params(file, scope, bp.Parameters, "arg:call", nil)
		}
	case *parser.LocalVariableWriteNode:
		e := at(v.Value)
		e.local = true
		s.edge(sharedPlace{scope, v.Name}, e)
	case *parser.LocalVariableOrWriteNode:
		s.edge(sharedPlace{scope, v.Name}, at(v.Value))
	case *parser.LocalVariableAndWriteNode:
		s.edge(sharedPlace{scope, v.Name}, at(v.Value))
	case *parser.InstanceVariableWriteNode:
		s.edge(global(v.Name), at(v.Value))
	case *parser.InstanceVariableOrWriteNode:
		s.edge(global(v.Name), at(v.Value))
	case *parser.ConstantWriteNode:
		s.edge(global(v.Name), at(v.Value))
	case *parser.MultiWriteNode:
		s.multiWrite(scope, v, at)
	case *parser.ReturnNode:
		if v.Arguments != nil && len(v.Arguments.Arguments) == 1 {
			s.edge(global("ret:"+def), at(v.Arguments.Arguments[0]))
		}
	case *parser.YieldNode:
		args("yield:"+def, v.Arguments)
	case *parser.SuperNode:
		args("arg:"+def, v.Arguments)
	case *parser.IndexOperatorWriteNode:
		s.seeds = append(s.seeds, at(v.Receiver))
	case *parser.IndexOrWriteNode:
		s.seeds = append(s.seeds, at(v.Receiver))
		s.put(at(v.Receiver), at(v.Value))
	case *parser.IndexAndWriteNode:
		s.seeds = append(s.seeds, at(v.Receiver))
	case *parser.IndexTargetNode:
		s.seeds = append(s.seeds, at(v.Receiver))
	case *parser.CallNode:
		name := v.Name
		if name == "new" {
			name = "initialize"
		}
		args("arg:"+name, v.Arguments)
		s.call(file, scope, v, at)
	}
	for _, ch := range n.CompactChildNodes() {
		s.walk(file, ch, scope, def)
	}
}

// argPlace is the place of argument i (a keyword's name, "*" for splatted ones) of what is called name.
func argPlace(name, i string) string { return name + "#" + i }

// call records a call's own effects: its block's parameters, an element stored in its receiver, and the receiver it changes.
func (s *sharedArrays) call(file *File, scope parser.Node, v *parser.CallNode, at func(parser.Node) sharedEdge) { //nolint:cyclop // one step per case
	s.callBlock(file, scope, v, at)
	if v.Receiver == nil {
		return
	}
	as := callArgs(v)
	if v.Name == "new" && isTopConst(v.Receiver, "Struct") || v.Name == "define" && isTopConst(v.Receiver, "Data") { // a member is what new is given
		for i, a := range as {
			if m, ok := a.(*parser.SymbolNode); ok {
				for _, k := range []string{strconv.Itoa(i), m.Unescaped.Value} {
					s.edge(sharedPlace{name: "@" + m.Unescaped.Value}, sharedEdge{node: &sharedRead{place: sharedPlace{name: argPlace("arg:initialize", k)}}})
				}
			}
		}
	}
	switch {
	case sharedPuts[v.Name]:
		for _, a := range as {
			s.put(at(v.Receiver), at(a))
		}
	case (v.Name == "[]=" || v.Name == "store") && len(as) > 1:
		s.put(at(v.Receiver), at(as[len(as)-1]))
	case v.Name == "insert" && len(as) > 1:
		for _, a := range as[1:] {
			s.put(at(v.Receiver), at(a))
		}
	case strings.HasSuffix(v.Name, "=") && len(as) == 1 && len(v.Name) > 1: // `x.name = v`: a writer
		s.edge(sharedPlace{name: attrIvar(v.Name)}, at(as[0]))
	}
	switch {
	case (v.Name == "first" || v.Name == "last") && len(as) == 0:
		s.pairs = append(s.pairs, at(v.Receiver))
	case v.Name == "[]" && len(as) == 1:
		if _, ok := as[0].(*parser.IntegerNode); ok {
			s.pairs = append(s.pairs, at(v.Receiver))
		}
	case slices.Contains(identityNames, v.Name), v.Name == "frozen?", v.Name == "freeze":
		s.idents = append(s.idents, at(v.Receiver))
		for _, a := range as {
			s.idents = append(s.idents, at(a))
		}
	}
	if v.Name == "merge" {
		s.merges = append(s.merges, at(v.Receiver))
	}
	if _, lit := unparen(v.Receiver).(*parser.ArrayNode); !lit && v.Block != nil && sharedLoops[v.Name] { // a literal looped over where it is written has its own form (genTupleIterCall)
		e := at(v.Receiver)
		e.own = true
		s.iters = append(s.iters, e)
	}
	if sharedChanges(v.Name) {
		e := at(v.Receiver)
		e.own = true
		s.seeds = append(s.seeds, e)
	}
}

// callBlock records what a call passes its literal block's parameters.
func (s *sharedArrays) callBlock(file *File, scope parser.Node, v *parser.CallNode, at func(parser.Node) sharedEdge) {
	b, ok := v.Block.(*parser.BlockNode)
	if !ok {
		return
	}
	bp, ok := b.Parameters.(*parser.BlockParametersNode)
	if !ok {
		return
	}
	src := "yield:" + v.Name
	if v.Receiver == nil && (v.Name == "lambda" || v.Name == "proc") || v.Name == "new" && isTopConst(v.Receiver, "Proc") {
		src = "arg:call"
	}
	var elem *sharedEdge
	if v.Receiver != nil {
		e := at(v.Receiver)
		if v.Name != "tap" && v.Name != "then" && v.Name != "yield_self" {
			e.up = 1
		}
		elem = &e
	}
	s.params(file, scope, bp.Parameters, src, elem)
	if as := callArgs(v); (v.Name == "each_with_object" || v.Name == "inject" || v.Name == "reduce") && len(as) > 0 && bp.Parameters != nil {
		for _, p := range bp.Parameters.Requireds { // the memo, whichever of the two it is
			if r, ok := p.(*parser.RequiredParameterNode); ok {
				s.edge(sharedPlace{scope, r.Name}, at(as[0]))
			}
		}
	}
}

// hashSetMutators are the methods of a Hash or Set that change it and are not Array's or a `!` name. Set#merge is one,
// Hash#merge is not (setMerged).
var hashSetMutators = setOf("add", "add?", "store", "update", "default=", "delete?", "subtract", "compare_by_identity")

// sharedLoops are Array's methods that only yield, which a tuple has no form of outside a statement on a literal.
var sharedLoops = setOf("each", "each_with_index", "reverse_each", "each_index", "each_slice", "each_cons", "each_entry", "each_with_object", "cycle")

// sharedChanges reports a method that changes its receiver.
func sharedChanges(name string) bool {
	return tupleMutators[name] || hashSetMutators[name] || strings.HasSuffix(name, "!")
}

// put records val stored as an element of recv: of the variable recv reads, however deep.
func (s *sharedArrays) put(recv, val sharedEdge) {
	depth := 1
	n := unparen(recv.node)
	for {
		c, ok := n.(*parser.CallNode)
		if !ok || c.Receiver == nil {
			break
		}
		if sharedElem[c.Name] {
			depth++
		} else if !sharedSelf[c.Name] {
			return
		}
		n = unparen(c.Receiver)
	}
	if p, ok := s.place(n, recv.scope); ok {
		val.at = depth
		s.edge(p, val)
	}
}

// place is the variable n reads.
func (s *sharedArrays) place(n, scope parser.Node) (sharedPlace, bool) {
	switch v := n.(type) {
	case *parser.LocalVariableReadNode:
		return sharedPlace{scope, v.Name}, true
	case *parser.InstanceVariableReadNode:
		return sharedPlace{name: v.Name}, true
	case *parser.ConstantReadNode:
		return sharedPlace{name: v.Name}, true
	}
	return sharedPlace{}, false
}

// params records what the callers of src pass each parameter; elem, for a block, is what its call's receiver yields.
func (s *sharedArrays) params(file *File, scope parser.Node, ps *parser.ParametersNode, src string, elem *sharedEdge) {
	if ps == nil {
		return
	}
	bind := func(name, i string, at int) {
		p := sharedPlace{scope, name}
		from := sharedEdge{node: &sharedRead{place: sharedPlace{name: argPlace(src, i)}}, at: at}
		s.edge(p, from)
		if at == 0 {
			s.edge(p, sharedEdge{node: &sharedRead{place: sharedPlace{name: argPlace(src, "*")}}})
		}
		if elem != nil && at == 0 {
			s.edge(p, *elem)
		}
	}
	if elem != nil && len(ps.Requireds) > 1 && elem.up == 1 { // `pairs.each { |a, b| }`
		s.pairs = append(s.pairs, *elem)
	}
	i := 0
	for _, r := range ps.Requireds {
		switch p := r.(type) {
		case *parser.RequiredParameterNode:
			bind(p.Name, strconv.Itoa(i), 0)
		case *parser.MultiTargetNode: // `|(a, b)|`
			s.pairs = append(s.pairs, sharedEdge{node: &sharedRead{place: sharedPlace{name: argPlace(src, strconv.Itoa(i))}}})
			if elem != nil {
				s.pairs = append(s.pairs, *elem)
			}
		}
		i++
	}
	for _, o := range ps.Optionals {
		if p, ok := o.(*parser.OptionalParameterNode); ok {
			bind(p.Name, strconv.Itoa(i), 0)
			s.edge(sharedPlace{scope, p.Name}, sharedEdge{node: p.Value, scope: scope, file: file})
		}
		i++
	}
	if r, ok := ps.Rest.(*parser.RestParameterNode); ok && r.Name != nil {
		for j := i; j < i+8; j++ {
			bind(*r.Name, strconv.Itoa(j), 1)
		}
	}
	for _, k := range ps.Keywords {
		switch p := k.(type) {
		case *parser.RequiredKeywordParameterNode:
			bind(p.Name, p.Name, 0)
		case *parser.OptionalKeywordParameterNode:
			bind(p.Name, p.Name, 0)
			s.edge(sharedPlace{scope, p.Name}, sharedEdge{node: p.Value, scope: scope, file: file})
		}
	}
}

// sharedRead is a read of a place that has no node of its own.
type sharedRead struct {
	parser.NilNode
	place sharedPlace
}

// multiWrite is `a, b = x, y` or `a, b = pair`.
func (s *sharedArrays) multiWrite(scope parser.Node, v *parser.MultiWriteNode, at func(parser.Node) sharedEdge) {
	lit, _ := v.Value.(*parser.ArrayNode)
	if lit == nil && v.Rest == nil {
		s.pairs = append(s.pairs, at(v.Value))
	}
	for i, l := range v.Lefts {
		var p sharedPlace
		switch t := l.(type) {
		case *parser.LocalVariableTargetNode:
			p = sharedPlace{scope, t.Name}
		case *parser.InstanceVariableTargetNode:
			p = sharedPlace{name: t.Name}
		default:
			continue
		}
		if lit != nil && i < len(lit.Elements) && !slices.ContainsFunc(lit.Elements, isSplat) {
			s.edge(p, at(lit.Elements[i]))
			continue
		}
		e := at(v.Value)
		e.up = 1
		s.edge(p, e)
	}
}

// markPlace: what is depth levels of elements inside p's value is changed.
func (s *sharedArrays) markPlace(p sharedPlace, depth int, own bool) {
	k := sharedSeen{place: p, depth: depth}
	if s.seen[k] {
		return
	}
	if !own { // through its own scope's reads the literal a local was given is decision 366's to type
		s.seen[k] = true
	}
	if depth == 0 {
		s.changed[p] = true
	}
	for _, e := range s.in[p] {
		if _, lit := e.node.(*parser.ArrayNode); own && lit && e.local && depth == 0 {
			continue
		}
		if depth >= e.at {
			s.mark(e, depth-e.at+e.up)
		}
	}
}

// mark: what is depth levels of elements inside e's value is changed.
func (s *sharedArrays) mark(e sharedEdge, depth int) { //nolint:cyclop,gocognit // one case per node kind
	if e.node == nil || depth > sharedDepth {
		return
	}
	k := sharedSeen{node: e.node, depth: depth}
	if s.seen[k] {
		return
	}
	s.seen[k] = true
	sub := func(n parser.Node, d int) { s.mark(sharedEdge{node: n, scope: e.scope, file: e.file, own: e.own}, d) }
	switch v := e.node.(type) {
	case *sharedRead:
		s.markPlace(v.place, depth, false)
	case *parser.LocalVariableReadNode:
		s.markPlace(sharedPlace{e.scope, v.Name}, depth, e.own && depth == 0)
	case *parser.InstanceVariableReadNode:
		s.markPlace(sharedPlace{name: v.Name}, depth, false)
	case *parser.ConstantReadNode:
		s.markPlace(sharedPlace{name: v.Name}, depth, false)
	case *parser.LocalVariableWriteNode:
		sub(v.Value, depth)
	case *parser.InstanceVariableWriteNode:
		sub(v.Value, depth)
	case *parser.LocalVariableOrWriteNode:
		s.markPlace(sharedPlace{e.scope, v.Name}, depth, false)
	case *parser.InstanceVariableOrWriteNode:
		s.markPlace(sharedPlace{name: v.Name}, depth, false)
	case *parser.ArrayNode:
		if depth == 0 {
			k := litKey{e.file.Name, v.Location.StartOffset}
			s.lits[k] = true
			if s.sizes != nil {
				s.sizes[k] = len(v.Elements)
			}
			return
		}
		for _, el := range v.Elements {
			if sp, ok := el.(*parser.SplatNode); ok {
				sub(sp.Expression, depth)
			} else {
				sub(el, depth-1)
			}
		}
	case *parser.HashNode:
		for _, el := range v.Elements {
			if a, ok := el.(*parser.AssocNode); ok && depth > 0 {
				sub(a.Value, depth-1)
			}
		}
	case *parser.ParenthesesNode:
		sub(v.Body, depth)
	case *parser.StatementsNode:
		if v != nil && len(v.Body) > 0 {
			sub(v.Body[len(v.Body)-1], depth)
		}
	case *parser.BeginNode:
		if v.Statements != nil {
			sub(v.Statements, depth)
		}
		for r := v.RescueClause; r != nil; r = r.Subsequent {
			if r.Statements != nil {
				sub(r.Statements, depth)
			}
		}
		if v.ElseClause != nil {
			sub(v.ElseClause, depth)
		}
	case *parser.IfNode:
		if v.Statements != nil {
			sub(v.Statements, depth)
		}
		sub(v.Subsequent, depth)
	case *parser.ElseNode:
		if v != nil && v.Statements != nil {
			sub(v.Statements, depth)
		}
	case *parser.UnlessNode:
		if v.Statements != nil {
			sub(v.Statements, depth)
		}
		if v.ElseClause != nil {
			sub(v.ElseClause, depth)
		}
	case *parser.CaseNode:
		for _, w := range v.Conditions {
			if wn, ok := w.(*parser.WhenNode); ok && wn.Statements != nil {
				sub(wn.Statements, depth)
			}
		}
		if v.ElseClause != nil {
			sub(v.ElseClause, depth)
		}
	case *parser.OrNode:
		sub(v.Left, depth)
		sub(v.Right, depth)
	case *parser.AndNode:
		sub(v.Right, depth)
	case *parser.CallNode:
		s.markCall(v, depth, sub)
	}
}

// markCall is mark for a call's answer.
func (s *sharedArrays) markCall(v *parser.CallNode, depth int, sub func(parser.Node, int)) {
	if s.defs[v.Name] {
		s.markPlace(sharedPlace{name: "ret:" + v.Name}, depth, false)
	}
	if len(callArgs(v)) == 0 { // an attr reader
		s.markPlace(sharedPlace{name: attrIvar(v.Name)}, depth, false)
	}
	if v.Receiver == nil {
		return
	}
	blockValue := func() {
		if b, ok := v.Block.(*parser.BlockNode); ok && depth > 0 {
			sub(b.Body, depth-1)
		}
	}
	switch {
	case v.Name == "new":
		if as := callArgs(v); isTopConst(v.Receiver, "Array") && depth > 0 {
			if len(as) == 2 {
				sub(as[1], depth-1)
			}
			blockValue()
		}
	case sharedSelf[v.Name] || strings.HasSuffix(v.Name, "!"):
		sub(v.Receiver, depth)
	case sharedElem[v.Name]:
		sub(v.Receiver, depth+1)
	case sharedInner[v.Name]:
		if depth > 0 {
			sub(v.Receiver, depth)
			for _, a := range callArgs(v) {
				sub(a, depth)
			}
		}
	case v.Name == "map" || v.Name == "collect" || v.Name == "flat_map":
		blockValue()
	}
}

// sharedArray reports a mixed literal of file that something changes as an Array, or loops over under another name: it is built as one, not as a tuple.
func (c *Compiler) sharedArray(file *File, n *parser.ArrayNode) bool {
	if file == nil {
		return false
	}
	k := litKey{file.Name, n.Location.StartOffset}
	used := c.sharedUsed
	switch {
	case c.sharedLits[k] && !c.noSharedArrays:
	case c.iterLits[k] && !c.noIterArrays:
		used = c.iterUsed
	default:
		return false
	}
	if used != nil {
		*used = true
	}
	return true
}

// sharedLiteral is the element type of a literal that would be a tuple and is an Array something changes: the union of
// its elements, as decision 366's local's.
func (f *fctx) sharedLiteral(n *parser.ArrayNode, elems []expr) (Type, bool) {
	ts := make([]Type, len(elems))
	for i, e := range elems {
		ts[i] = e.typ
	}
	if !tupleTypes(ts) || !f.c.sharedArray(f.f, n) {
		return nil, false
	}
	return joinAllUnion(ts), true
}

// sharedArg: a, a variable passed where m changes the container it takes, would be converted, so m would change a copy:
// the variable is asked to hold what the parameter does (decision 652's evidence), and where it cannot the call warns.
func (f *fctx) sharedArg(n parser.Node, m *Method, p Param, a expr) {
	if m.Node == nil || f.lenient() || f.f.isPrelude() {
		return
	}
	at := sharedPlace{m.Node, p.Name}
	if !f.c.sharedChanged[at] && (!f.c.setMerged[at] || !isClass(stripOpt(a.typ), "Set")) || !holderRead(n) {
		return
	}
	if isTuple(a.typ) {
		f.warn(n, "%s changes the Array it is given, but gets a copy of this tuple %s, so the change is lost here (annotate the variable, `#: Array[untyped]`; decision 656)", m, a.typ)
		return
	}
	want, ok := stripOpt(p.Type).(TClass)
	have, ok2 := stripOpt(a.typ).(TClass)
	if !ok || !ok2 || p.Pending != "" || want.C != have.C || len(want.Args) == 0 || mentionsVar(want) || f.c.goType(want) == f.c.goType(have) {
		return
	}
	if name := want.C.RubyName; name != "Array" && name != "Hash" && name != "Set" {
		return
	}
	if f.c.noFloatWiden || !f.holdAs(n, want) {
		f.warn(n, "%s changes the %s it is given, but gets a copy of this %s converted to %s, so the change is lost here (annotate the variable, `#: %s`; decision 656)", m, want.C.RubyName, have, want, want)
	}
}

// holderRead reports a read of something that keeps the container: anything else is a new one nobody else sees.
func holderRead(n parser.Node) bool {
	switch v := unparen(n).(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.ConstantReadNode:
		return true
	case *parser.CallNode:
		return v.Receiver != nil && sharedElem[v.Name]
	}
	return false
}

// holdAs asks for type w of the variable n reads, false where it cannot be had.
func (f *fctx) holdAs(n parser.Node, w Type) bool {
	if v, ok := unparen(n).(*parser.InstanceVariableReadNode); ok {
		if !f.discover || f.owner == nil {
			return false
		}
		iv := f.c.findIvar(f.owner, v.Name)
		if iv == nil || !iv.joins && !iv.open {
			return false
		}
		iv.held = w
		return true
	}
	return f.widenHolder(n, w)
}

// flattenRecv: `xs.flatten!` puts what the Arrays in xs hold in their place, so xs holds anything: a literal is built so,
// and a variable is asked to (decision 656).
func (f *fctx) flattenRecv(n *parser.CallNode) (expr, bool) {
	if n.Name != "flatten!" || f.lenient() || f.c.noFloatWiden || f.f == nil || f.f.isPrelude() {
		return expr{}, false
	}
	t, ok := stripOpt(f.ownType(n.Receiver)).(TClass)
	if !ok || t.C.RubyName != "Array" || !isTuple(stripOpt(t.Args[0])) && !isClass(stripOpt(t.Args[0]), "Array") {
		return expr{}, false
	}
	w := TClass{C: t.C, Args: []Type{TAny{}}}
	f.c.noteFloatWiden()
	if f.freshContainer(n.Receiver) {
		return f.genFresh(n.Receiver, w), true
	}
	f.holdAs(n.Receiver, w)
	return expr{}, false
}

// flattenWiden is flattenRecv in the type graph: the variable takes the type, a parameter's too.
func (g *typeGraph) flattenWiden(m *Method, n *parser.CallNode, rc TClass) (TClass, bool) {
	if n.Name != "flatten!" || rc.C.RubyName != "Array" || !isTuple(stripOpt(rc.Args[0])) && !isClass(stripOpt(rc.Args[0]), "Array") || g.c.noFloatWiden || !g.userCode(m) {
		return TClass{}, false
	}
	w := TClass{C: rc.C, Args: []Type{TAny{}}}
	g.c.noteFloatWiden()
	g.widenHolder(m, n.Receiver, w)
	return w, true
}
