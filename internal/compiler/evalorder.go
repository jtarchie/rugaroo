package compiler

import (
	"go/ast"
	"regexp"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Ruby evaluates a receiver, then each argument, each at its turn. Go orders the calls of one expression, but may read a
// variable after a call to its right, and a statement the compiler puts ahead of the expression runs before all of it.
// The functions here find, from the syntax, an operand a later one can change (decision 98): that one is read into a
// temporary at its turn. An operand nothing to its right can change takes none.

// opFacts is what evaluating a node reads and changes.
type opFacts struct {
	reads  map[string]bool // variables (locals, @ivars, @@cvars, $globals) read
	bare   map[string]bool // those Go reads as part of the expression itself
	writes map[string]bool // variables assigned, blocks included; an attribute's writer as its @ivar
	calls  map[string]bool // the methods called; "call" for a yield too
	index  map[string]bool // the locals x of an x[...]
	state  bool            // reads more than constants and the scope's own locals
	hoists bool            // has a form codegen writes as statements

	templates map[*parser.CallNode]*File // an ERB's `result` runs its template there
}

// arithmetic are the operators codegen writes as Go's own, or runs once their operands are done.
var arithmetic = setOf("+", "-", "*", "/", "%", "**", "==", "!=", "<", ">", "<=", ">=", "<=>", "!", "&", "|", "^", "-@", "+@", "~", ">>")

// quietCore are core methods that change nothing a program can read, where it does not define one of that name.
var quietCore = setOf("size", "length", "count", "empty?", "any?", "all?", "none?", "[]", "first", "last", "at", "dig", "fetch", "key?", "has_key?", "include?",
	"member?", "key", "keys", "values", "values_at", "nil?", "is_a?", "kind_of?", "instance_of?", "respond_to?", "class", "zero?", "positive?", "negative?", "even?",
	"odd?", "abs", "to_s", "to_i", "to_f", "to_a", "to_h", "to_r", "to_c", "to_sym", "to_str", "to_proc", "inspect", "dup", "clone", "hash", "object_id", "min", "max",
	"minmax", "sum", "floor", "ceil", "round", "truncate", "succ", "pred", "ord", "chr", "upcase", "downcase", "capitalize", "swapcase", "strip", "lstrip", "rstrip",
	"chomp", "chop", "chars", "bytes", "lines", "reverse", "start_with?", "end_with?", "frozen?", "freeze", "join", "split", "center", "ljust", "rjust", "index",
	"rindex", "begin", "end", "name", "message", "===", "=~", "match?", "equal?", "eql?", "clamp", "between?", "divmod", "fdiv", "itself", "byteslice", "bytesize",
	"slice", "sub", "gsub", "tr", "delete_prefix", "delete_suffix", "format", "sprintf", "new", "map", "flat_map", "select", "filter", "reject", "filter_map", "find",
	"detect", "each", "each_with_index", "sort", "sort_by", "min_by", "max_by", "group_by", "partition", "zip", "uniq", "compact", "flatten", "take", "drop", "merge",
	"transform_values", "transform_keys", "inject", "reduce", "each_with_object", "tally", "times", "upto", "downto", "step", "tap", "then", "lambda", "proc",
	"Integer", "Float", "String", "Array", "Rational", "Complex", "method", "block_given?", "now", "raise")

// coreChanges are core methods that change their receiver, for a program that also defines one of that name.
var coreChanges = setOf("<<", "[]=", "push", "append", "pop", "shift", "unshift", "prepend", "insert", "concat", "delete", "delete_at", "delete_if", "clear",
	"replace", "store", "update", "add", "write", "print", "puts", "next", "gets", "read")

func (c *Compiler) factsOf(n parser.Node) *opFacts {
	o := &opFacts{templates: c.erbSnippets, reads: map[string]bool{}, bare: map[string]bool{}, writes: map[string]bool{}, calls: map[string]bool{}}
	o.walk(n, true)
	return o
}

func (o *opFacts) read(name string, bare bool) {
	if strings.ContainsAny(name[:1], "@$") {
		o.state = true
	}
	o.reads[name] = true
	if bare {
		o.bare[name] = true
	}
}

// walk adds n's facts; bare says n's value is part of the Go expression itself.
func (o *opFacts) walk(n parser.Node, bare bool) {
	if n == nil || opensScope(n) {
		return
	}
	switch n.(type) {
	case *parser.LambdaNode, *parser.DefinedNode: // a lambda does what it does when called; defined? evaluates nothing
		return
	}
	if name := writtenVar(n); name != "" {
		o.writes[name], o.hoists = true, true
		o.read(name, bare) // its value is read from the variable
	}
	below := false
	switch x := n.(type) {
	case *exprNode: // evaluated already
		return
	case *parser.LocalVariableReadNode:
		o.read(x.Name, bare)
	case *parser.InstanceVariableReadNode:
		o.read(x.Name, bare)
	case *parser.ClassVariableReadNode:
		o.read(x.Name, bare)
	case *parser.GlobalVariableReadNode:
		o.read(x.Name, bare)
	case *parser.StatementsNode:
		below = bare
		o.hoists = o.hoists || len(x.Body) > 1
	case *parser.SplatNode:
		below, o.hoists = bare, true
	case *parser.ParenthesesNode, *parser.ArrayNode, *parser.HashNode, *parser.KeywordHashNode, *parser.AssocNode,
		*parser.AssocSplatNode, *parser.RangeNode, *parser.EmbeddedStatementsNode, *parser.InterpolatedStringNode:
		below = bare
	case *parser.CallNode:
		o.call(x)
		o.template(x)
		below = bare && arithmetic[x.Name]
		if below && x.Arguments != nil {
			for _, a := range x.Arguments.Arguments {
				o.walk(a, true)
			}
		}
	case *parser.BlockArgumentNode:
		if s, ok := x.Expression.(*parser.SymbolNode); ok {
			o.calls[s.Unescaped.Value] = true
		} else {
			o.calls["call"] = true
		}
	case *parser.YieldNode:
		o.calls["call"], o.state = true, true
	case *parser.SuperNode, *parser.ForwardingSuperNode:
		o.calls["super"], o.state = true, true
	case *parser.CallOperatorWriteNode:
		o.attr(x.ReadName)
	case *parser.CallOrWriteNode:
		o.attr(x.ReadName)
	case *parser.CallAndWriteNode:
		o.attr(x.ReadName)
	case *parser.IndexTargetNode, *parser.CallTargetNode: // its operands are read before the values are
		return
	case *parser.IndexOperatorWriteNode, *parser.IndexOrWriteNode, *parser.IndexAndWriteNode:
		o.calls["[]="], o.hoists, o.state = true, true, true
	case *parser.AndNode, *parser.OrNode, *parser.IfNode, *parser.UnlessNode, *parser.CaseNode, *parser.CaseMatchNode, *parser.BeginNode,
		*parser.RescueModifierNode, *parser.WhileNode, *parser.UntilNode, *parser.MultiWriteNode:
		o.hoists = true
	}
	for _, ch := range n.CompactChildNodes() {
		o.walk(ch, below)
	}
}

// template adds what an ERB's template does at x, its `result` call.
func (o *opFacts) template(x *parser.CallNode) {
	t := o.templates[x]
	if t == nil || t.Root == nil {
		return
	}
	for _, st := range t.Root.Statements.Body {
		o.walk(st, false)
	}
	o.hoists = true
}

// attr is `x.name op= v`: the reader and the writer, whose ivar is @name when it is an attr_accessor's.
func (o *opFacts) attr(name string) {
	o.calls[name], o.calls[name+"="], o.writes[attrIvar(name)] = true, true, true
	o.hoists, o.state = true, true
}

func (o *opFacts) call(x *parser.CallNode) {
	if x.Receiver == nil && x.Name == "__method__" {
		return
	}
	o.calls[x.Name] = true
	if arithmetic[x.Name] {
		return
	}
	o.state = true
	if v, ok := x.Receiver.(*parser.LocalVariableReadNode); ok && x.Name == "[]" {
		if o.index == nil {
			o.index = map[string]bool{}
		}
		o.index[v.Name] = true
	}
	if attr, ok := strings.CutSuffix(x.Name, "="); ok && x.Name != "[]=" && x.Name != "===" {
		o.writes[attrIvar(attr)] = true
	}
	switch x.Name {
	case "send", "__send__", "public_send", "instance_eval", "instance_exec":
		if s, ok := firstCallArg(x).(*parser.SymbolNode); ok {
			o.calls[s.Unescaped.Value] = true
		} else {
			o.calls["instance_variable_set"] = true
		}
	}
	if r, ok := x.Receiver.(*parser.CallNode); ok && coreChanges[r.Name] {
		o.hoists = true // `xs.shift.abs`: a nil check of what it took out
	}
	o.hoists = o.hoists || x.IsSAFE_NAVIGATION() || x.Block != nil || strAppendNames[x.Name] || strings.HasSuffix(x.Name, "!") || strings.HasSuffix(x.Name, "=")
}

func firstCallArg(n *parser.CallNode) parser.Node {
	if n.Arguments == nil || len(n.Arguments.Arguments) == 0 {
		return nil
	}
	return n.Arguments.Arguments[0]
}

// callGraph says, by method name, what the defs of the program and its gems assign and call.
type callGraph struct {
	files   int
	defs    map[string]bool
	attrs   map[string]bool     // attr_reader's and Struct members' names: they change nothing
	callers map[string][]string // a name to the defs that call it
	writers map[string][]string // a variable to the defs that assign it
	stirs   map[string]bool     // the defs that may change something
	writes  map[string]map[string]bool
	kwargs  map[string][][]string // a name to its defs' keyword parameters, in their order
	pairs   map[parser.Node][]opPair
	held    map[parser.Node]bool // holdLeft's
}

func (c *Compiler) defGraph() *callGraph {
	if g := c.orderGraph; g != nil && g.files == len(c.files) {
		return g
	}
	g := &callGraph{files: len(c.files), defs: map[string]bool{}, attrs: map[string]bool{}, callers: map[string][]string{}, writers: map[string][]string{},
		writes: map[string]map[string]bool{}, kwargs: map[string][][]string{}, pairs: map[parser.Node][]opPair{}, held: map[parser.Node]bool{}}
	bodies := map[string][]*opFacts{}
	add := func(name string, body parser.Node) {
		o := c.factsOf(body)
		if name != "call" {
			g.defs[name] = true
		}
		bodies[name] = append(bodies[name], o)
		for callee := range o.calls {
			g.callers[callee] = append(g.callers[callee], name)
		}
		for v := range o.writes {
			if v[0] == '$' || strings.HasPrefix(v, "@@") || v[0] == '@' && name != "initialize" { // a new object's own ivars are nobody's yet
				g.writers[v] = append(g.writers[v], name)
			}
		}
	}
	for _, file := range c.files {
		if file.isPrelude() || file.Root == nil {
			continue
		}
		walkNode(file.Root, func(n parser.Node) (bool, bool) {
			switch n := n.(type) {
			case *parser.DefNode:
				add(n.Name, n.Body)
				g.noteKeywords(n)
			case *parser.BlockNode:
				add("call", n.Body) // a block or lambda some `call` or `yield` may run
			case *parser.LambdaNode:
				add("call", n.Body)
			case *parser.CallNode:
				g.noteMacro(n, add)
			}
			return false, true
		})
	}
	g.callers["initialize"] = append(g.callers["initialize"], "new")
	for name, callers := range g.callers { // one entry a def, not one a call: writersOf walks them for every variable
		slices.Sort(callers)
		g.callers[name] = slices.Compact(callers)
	}
	g.stirs = g.stirring(bodies)
	c.orderGraph = g
	return g
}

// noteKeywords notes the order n declares its keyword parameters in, which is Go's order for their arguments.
func (g *callGraph) noteKeywords(n *parser.DefNode) {
	if n.Parameters == nil {
		return
	}
	var ks []string
	for _, k := range n.Parameters.Keywords {
		switch k := k.(type) {
		case *parser.RequiredKeywordParameterNode:
			ks = append(ks, k.Name)
		case *parser.OptionalKeywordParameterNode:
			ks = append(ks, k.Name)
		}
	}
	if len(ks) == 0 {
		return
	}
	name := calledAs(n.Name)
	g.kwargs[name] = append(g.kwargs[name], ks)
}

// swapped reports that a def called name takes keyword b's argument ahead of a's, which the call gives first: `**rest`
// takes a key no parameter names, after the others.
func (g *callGraph) swapped(name, a, b string) bool {
	return slices.ContainsFunc(g.kwargs[name], func(ks []string) bool {
		i, j := slices.Index(ks, a), slices.Index(ks, b)
		return j >= 0 && (i < 0 || j < i)
	})
}

// calledAs is the name a call gives the def called name.
func calledAs(name string) string {
	if name == "initialize" {
		return "new"
	}
	return name
}

// noteMacro notes the methods a class macro defines.
func (g *callGraph) noteMacro(n *parser.CallNode, add func(string, parser.Node)) {
	switch n.Name {
	case "define_method", "define_singleton_method":
		if s, ok := firstCallArg(n).(*parser.SymbolNode); ok {
			if b, ok := n.Block.(*parser.BlockNode); ok {
				add(s.Unescaped.Value, b.Body)
				g.callers["call"] = append(g.callers["call"], s.Unescaped.Value) // it may assign the locals around it
			}
		}
	case "attr_reader", "attr_accessor", "new", "define":
		if n.Arguments == nil {
			return
		}
		var names []string
		for _, a := range n.Arguments.Arguments {
			if s, ok := a.(*parser.SymbolNode); ok {
				g.attrs[s.Unescaped.Value] = true
				names = append(names, s.Unescaped.Value)
			}
		}
		if n.Receiver != nil && len(names) > 1 { // Struct.new(:a, :b), Data.define(:a, :b): keywords of their `new`
			g.kwargs["new"] = append(g.kwargs["new"], names)
		}
	}
}

// changes reports that calling name may change something, as far as name alone tells.
func (g *callGraph) changes(name string) bool {
	switch {
	case arithmetic[name] && !g.defs[name]:
		return false
	case g.defs[name]:
		return g.stirs[name] || coreChanges[name]
	}
	return !quietCore[name] && !g.attrs[name]
}

// stirring is the defs that assign more than locals, or call something that may change something.
func (g *callGraph) stirring(bodies map[string][]*opFacts) map[string]bool {
	out := map[string]bool{}
	var work []string
	mark := func(name string) {
		if !out[name] {
			out[name] = true
			work = append(work, name)
		}
	}
	for _, names := range g.writers {
		for _, name := range names {
			mark(name)
		}
	}
	for name, os := range bodies {
		for _, o := range os {
			for callee := range o.calls {
				if !g.defs[callee] && g.changes(callee) || g.defs[callee] && coreChanges[callee] {
					mark(name)
				}
			}
		}
	}
	g.up(&work, mark)
	return out
}

// up marks the defs that call a marked one.
func (g *callGraph) up(work *[]string, mark func(string)) {
	for len(*work) > 0 {
		name := (*work)[len(*work)-1]
		*work = (*work)[:len(*work)-1]
		for _, caller := range g.callers[name] {
			mark(caller)
		}
	}
}

// writersOf is the names whose call may assign the ivar, class variable or global v.
func (g *callGraph) writersOf(v string) map[string]bool {
	if m, ok := g.writes[v]; ok {
		return m
	}
	out := map[string]bool{"instance_variable_set": true, "super": true}
	work := []string{"instance_variable_set"}
	mark := func(name string) {
		if !out[name] {
			out[name] = true
			work = append(work, name)
		}
	}
	for _, name := range g.writers[v] {
		mark(name)
	}
	if v == "&" { // what runs a stored block
		for _, name := range []string{"call", "resume", "next", "instance_exec", "instance_eval"} {
			mark(name)
		}
	}
	g.up(&work, mark)
	g.writes[v] = out
	return out
}

// effect reports that evaluating o may change what another operand reads.
func (g *callGraph) effect(o *opFacts) bool {
	for v := range o.writes {
		if v[0] == '@' || v[0] == '$' {
			return true
		}
	}
	for name := range o.calls {
		if g.changes(name) {
			return true
		}
	}
	return false
}

// mayRebind reports that evaluating later may assign a variable that earlier's Go reads in place.
func (f *fctx) mayRebind(g *callGraph, later, earlier *opFacts) bool {
	for v := range earlier.reads {
		if later.writes[v] { // an assignment is a statement of its own, ahead of the expression
			return true
		}
	}
	for v := range earlier.bare {
		if v[0] != '@' && v[0] != '$' { // a local: a block or lambda that assigns it, run by a call
			if later.state && (f.scopeRoot == nil || writtenInBlock(f.scopeRoot, v, false)) && f.runsBlock(g, later) {
				return true
			}
			continue
		}
		who := g.writersOf(v)
		for name := range later.calls {
			if who[name] {
				return true
			}
		}
	}
	return false
}

// runsBlock reports that o may run a block or lambda made elsewhere.
func (f *fctx) runsBlock(g *callGraph, o *opFacts) bool {
	for name := range o.index {
		if f.holdsLambda(name) { // `inc[1]`
			return true
		}
	}
	who := g.writersOf("&")
	for name := range o.calls {
		if who[name] {
			return true
		}
	}
	return false
}

// holdsLambda reports that the scope assigns a lambda or proc literal to the local name.
func (f *fctx) holdsLambda(name string) bool {
	return f.scopeRoot != nil && anyNode(f.scopeRoot, func(n parser.Node) bool {
		w, ok := n.(*parser.LocalVariableWriteNode)
		if !ok || w.Name != name {
			return false
		}
		if c, ok := w.Value.(*parser.CallNode); ok {
			return c.Block != nil && (c.Name == "lambda" || c.Name == "proc" || c.Name == "new")
		}
		_, ok = w.Value.(*parser.LambdaNode)
		return ok
	})
}

// orderedOp is one value of a node, with the way to put another node in its place.
type orderedOp struct {
	node   parser.Node
	set    func(parser.Node) // nil: a multiple assignment's value or target, which codegen writes as statements in order
	splat  bool              // under a `*`, whose Array may be built by statements
	placed bool              // an argument or element, which pinExprs reads ahead when a later one emits statements
	kw     string            // the keyword it is given for
}

// operandList collects a node's operands in the order Ruby evaluates them, an Array or Hash literal's own elements in
// its place.
type operandList []orderedOp

func (l *operandList) add(p *parser.Node) {
	switch x := (*p).(type) {
	case nil:
	case *parser.ArrayNode:
		l.placed(x.Elements)
	case *parser.HashNode:
		l.placed(x.Elements)
	case *parser.KeywordHashNode:
		l.placed(x.Elements)
	case *parser.AssocNode:
		l.add(&x.Key)
		from := len(*l)
		l.add(&x.Value)
		if k, ok := x.Key.(*parser.SymbolNode); ok {
			for i := from; i < len(*l); i++ {
				(*l)[i].kw = k.Unescaped.Value
			}
		}
	case *parser.AssocSplatNode:
		l.add(&x.Value)
	case *parser.SplatNode:
		from := len(*l)
		l.add(&x.Expression)
		for i := from; i < len(*l); i++ {
			(*l)[i].splat = true
		}
	default:
		*l = append(*l, orderedOp{node: x, set: func(v parser.Node) { *p = v }})
	}
}

func (l *operandList) placed(ns []parser.Node) {
	from := len(*l)
	for i := range ns {
		l.add(&ns[i])
	}
	for i := from; i < len(*l); i++ {
		(*l)[i].placed = true
	}
}

// index adds a receiver, its arguments and the value written, those there are.
func (l *operandList) index(recv *parser.Node, args *parser.ArgumentsNode, value *parser.Node) {
	if recv != nil {
		l.add(recv)
	}
	if args != nil {
		l.placed(args.Arguments)
	}
	if value != nil {
		l.add(value)
	}
}

func operandsOf(n parser.Node) operandList {
	var l operandList
	switch x := n.(type) {
	case *parser.CallNode:
		if r, ok := x.Receiver.(*parser.CallNode); ok && x.Name == "+" && r.Name == "+" && r.Block == nil && !r.IsSAFE_NAVIGATION() {
			l = operandsOf(r) // `a + b + c` on Strings is one Go expression
			l.index(nil, x.Arguments, nil)
		} else {
			l.index(&x.Receiver, x.Arguments, nil)
		}
	case *parser.ArrayNode:
		l.placed(x.Elements)
	case *parser.HashNode:
		l.placed(x.Elements)
	case *parser.KeywordHashNode:
		l.placed(x.Elements)
	case *parser.RangeNode:
		l.index(&x.Left, nil, &x.Right)
	case *parser.YieldNode:
		l.index(nil, x.Arguments, nil)
	case *parser.SuperNode:
		l.index(nil, x.Arguments, nil)
	case *parser.ReturnNode:
		l.index(nil, x.Arguments, nil)
	default:
		l.writes(n)
	}
	return l
}

// writes adds the operands of an op-assign or a multiple assignment.
func (l *operandList) writes(n parser.Node) {
	switch x := n.(type) {
	case *parser.IndexOperatorWriteNode:
		l.index(&x.Receiver, x.Arguments, &x.Value)
	case *parser.IndexOrWriteNode:
		l.index(&x.Receiver, x.Arguments, &x.Value)
	case *parser.IndexAndWriteNode:
		l.index(&x.Receiver, x.Arguments, &x.Value)
	case *parser.CallOperatorWriteNode:
		l.index(&x.Receiver, nil, &x.Value)
	case *parser.CallOrWriteNode:
		l.index(&x.Receiver, nil, &x.Value)
	case *parser.CallAndWriteNode:
		l.index(&x.Receiver, nil, &x.Value)
	case *parser.MultiWriteNode:
		l.targets(x)
	}
}

// targets is a multiple assignment: each target's receiver and index first (Ruby 3.1), then the value, then the writes.
func (l *operandList) targets(x *parser.MultiWriteNode) {
	ts := slices.Concat(x.Lefts, []parser.Node{x.Rest}, x.Rights)
	for _, t := range ts {
		if s, ok := t.(*parser.SplatNode); ok {
			t = s.Expression
		}
		switch t := t.(type) {
		case *parser.IndexTargetNode:
			l.index(&t.Receiver, t.Arguments, nil)
		case *parser.CallTargetNode:
			l.add(&t.Receiver)
		}
	}
	if len(*l) == 0 {
		return // variables only
	}
	*l = append(*l, orderedOp{node: x.Value})
	for _, t := range ts {
		if t != nil {
			*l = append(*l, orderedOp{node: t})
		}
	}
}

// opPair says what operand j does to an earlier operand i.
type opPair struct {
	i, j   int
	rebind bool        // may assign what i's Go reads in place
	swap   bool        // else one of the two may change what the other reads, and both are keyword arguments the method takes the other way round
	hoist  parser.Node // else as swap: i must be read ahead when this one emits statements
	placed bool        // pinExprs reads i ahead then, for a call that generates its arguments the usual way
}

// opPairs is the pairs of n's operands whose order shows, the last operand's first.
func (f *fctx) opPairs(n parser.Node, ops []orderedOp) []opPair {
	g := f.c.defGraph()
	if out, ok := g.pairs[n]; ok {
		return out
	}
	callee := ""
	switch n := n.(type) {
	case *parser.CallNode:
		callee = n.Name
	case *parser.SuperNode:
		if f.m != nil {
			callee = calledAs(f.m.Name)
		}
	}
	facts := make([]*opFacts, len(ops))
	for i, op := range ops {
		facts[i] = f.c.factsOf(op.node)
	}
	var out []opPair
	for i := len(ops) - 2; i >= 0; i-- {
		e := facts[i]
		if ops[i].set == nil || len(e.reads) == 0 && len(e.writes) == 0 && !e.state {
			continue
		}
		for j := i + 1; j < len(ops); j++ {
			l := facts[j]
			if appendsInPlace(ops[j].node, ops[i].node) { // the same String, which shows the append
				continue
			}
			p := opPair{i: i, j: j, rebind: f.mayRebind(g, l, e) || ops[j].set == nil && len(e.writes) > 0}
			if !p.rebind && (e.state && g.effect(l) || (l.state || f.runsBlock(g, e) && len(l.reads) > 0) && g.effect(e)) {
				p.hoist = ops[j].node
				p.placed = !ops[j].splat && ops[j].set != nil && ops[i].placed
				p.swap = ops[i].kw != "" && ops[j].kw != "" && ops[i].kw != ops[j].kw && g.swapped(callee, ops[i].kw, ops[j].kw)
				out = append(out, p)
			} else if p.rebind {
				out = append(out, p)
			}
		}
	}
	g.pairs[n] = out
	return out
}

// pinned is the operands of n to read into temporaries, by index. A local's key counts the blocks before it (localKey),
// so whether an operand with a block goes ahead must not depend on types, which the passes know differently. An index in
// loose is an argument that pinExprs would hold too, had the call it is given to generated its arguments the usual way.
func (f *fctx) pinned(n parser.Node, ops []orderedOp, inferring bool) (out []int, loose map[int]bool) {
	ahead, maybe, loose := map[int]bool{}, map[int]bool{}, map[int]bool{}
	for _, p := range f.opPairs(n, ops) {
		hoist := p.hoist != nil && !p.placed
		static := p.rebind || p.swap || hoist && (ops[p.j].set == nil || ops[p.j].splat)
		if maybe[p.j] || hoist || static {
			maybe[p.i] = true
		}
		if ahead[p.i] && !loose[p.i] {
			continue
		}
		block := hasBlock(ops[p.i].node)
		switch {
		case static || ahead[p.j] && !loose[p.j] || maybe[p.i] && block:
			if !ahead[p.i] {
				out = append(out, p.i)
			}
			ahead[p.i] = true
			delete(loose, p.i)
		case !ahead[p.i] && !inferring && p.hoist != nil && (!p.placed || !block) && (ahead[p.j] || f.emits(p.hoist)):
			ahead[p.i], loose[p.i] = true, p.placed
			out = append(out, p.i)
		}
	}
	slices.Reverse(out)
	return out, loose
}

func hasBlock(n parser.Node) bool {
	return anyNode(n, func(x parser.Node) bool {
		switch x.(type) {
		case *parser.BlockNode, *parser.LambdaNode, *parser.BlockArgumentNode:
			return true
		}
		return false
	})
}

// emits reports that generating n writes statements ahead of its value. One that does not compile alone (the `binding`
// an ERB template's `result` takes) goes by its form.
func (f *fctx) emits(n parser.Node) bool {
	var out bool
	f.probe(func() {
		mark := f.buf.Len()
		if catchCompileError(func() { f.genExpr(n, nil) }) != nil {
			out = f.c.factsOf(n).hoists
			return
		}
		out = f.emittedSince(mark)
	})
	return out
}

// missingRecv reports a call on a constant nothing defines (jwt's `OpenSSL::PKey::EC::Point.new(...)`): reading it raises
// before any argument runs, so none is read ahead.
func (f *fctx) missingRecv(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	if !ok {
		return false
	}
	switch c.Receiver.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
	default:
		return false
	}
	missing := false
	f.probe(func() {
		call, ok := f.genExpr(c.Receiver, nil).x.(*ast.CallExpr)
		missing = ok && isConstReadAny(call.Fun)
	})
	return missing
}

// orderOperands reads into temporaries, in Ruby's order, the operands of n that a later one may change, and leaves
// those in their place until the function it returns puts n back.
func (f *fctx) orderOperands(n parser.Node) func() {
	if f.f.isPrelude() {
		return func() {}
	}
	if c, ok := n.(*parser.CallNode); ok && (c.IsSAFE_NAVIGATION() || c.Receiver != nil && f.editsReceiver(c)) {
		return func() {}
	}
	ops := operandsOf(n)
	if len(ops) < 2 || f.missingRecv(n) {
		return func() {}
	}
	inferring := f.discover || f.pass == 1 || f.c.round
	var undo []func()
	putBack := func() {
		for _, u := range undo {
			u()
		}
	}
	done := false
	defer func() {
		if !done { // a compile error in a later operand unwinds: the next try generates n anew
			putBack()
		}
	}()
	is, loose := f.pinned(n, ops, inferring)
	left := false // to pinExprs, and so are the loose ones after it: read ahead alone, they would run before it
	for k, i := range is {
		op := ops[i]
		if loose[i] && !slices.ContainsFunc(is[k+1:], func(j int) bool { return !loose[j] }) {
			if t := f.probeType(op.node, nil); left || holdsAny(t) && !isAny(t) { // what the parameter takes may type a container of untyped
				left = true
				continue
			}
		}
		if _, ok := op.node.(*exprNode); ok { // read already, for the form n came from
			continue
		}
		if inferring && !hasBlock(op.node) { // what is stored in `@x` is read off `@x[i] = v`'s receiver
			continue
		}
		e := f.valueOf(f.genExpr(op.node, nil))
		if !noGo(e.x) && !isNilIdent(e.x) && !isVoid(e.typ) && !isNil(e.typ) && !e.noreturn && !e.classObj {
			e.x = f.held(e)
			e.view, e.lit = nil, false
		}
		op.set(&exprNode{Node: op.node, e: e})
		undo = append(undo, func() { op.set(op.node) })
	}
	done = true
	return putBack
}

// tempName is a name newTmp makes.
var tempName = regexp.MustCompile(`^t[0-9]+_$`)

// held is e's value now, in a temporary.
func (f *fctx) held(e expr) ast.Expr {
	x := xOf(e)
	for p, ok := x.(*ast.ParenExpr); ok; p, ok = x.(*ast.ParenExpr) {
		x = p.X
	}
	if id, ok := x.(*ast.Ident); ok && !e.lit && tempName.MatchString(id.Name) {
		return x // in one already
	}
	t := goExpr(f.newTmp())
	f.define(t, f.materialize(e))
	return t
}

// stringEdits are the String methods, `!` ones aside, that change their receiver.
var stringEdits = setOf("<<", "concat", "append_as_bytes", "prepend", "insert", "replace", "clear", "setbyte", "[]=")

// chainType is the type of n. For `s << a << b` it is that of s, which each `<<` of a core class answers: asking every link
// doubles the work per link, and 30 links never finished.
func (f *fctx) chainType(n parser.Node) Type {
	root := n
	for c, ok := root.(*parser.CallNode); ok && c.Name == "<<" && c.Receiver != nil && c.Block == nil; c, ok = root.(*parser.CallNode) {
		root = c.Receiver
	}
	t := f.probeType(root, nil)
	if root == n || isAny(t) || isClass(t, "String") || f.c.isStrObj(classOf(t)) && classOf(t).lookup("<<") == nil {
		return t
	}
	return f.probeType(n, nil)
}

// editsReceiver: an edit of a String is an assignment to the variable or attribute it is read from (decisions 382, 455),
// so it needs that place itself; so does an untyped receiver, which may hold a String.
func (f *fctx) editsReceiver(n *parser.CallNode) bool {
	if !stringEdits[n.Name] && (!strings.HasSuffix(n.Name, "!") || arithmetic[n.Name]) {
		return false
	}
	if _, ok := f.mapFlattened(n); ok { // an Array, and not one to compile without the flatten!
		return false
	}
	t := stripOpt(f.chainType(n.Receiver))
	if u, ok := t.(TUnion); ok {
		return slices.ContainsFunc(u.Members, func(m Type) bool { return isClass(m, "String") })
	}
	return isAny(t) || isClass(t, "String")
}

// holdLeft is the value an op-assign read, in a temporary when its right-hand side may assign what it was read from.
func (f *fctx) holdLeft(n, left parser.Node, e expr, right parser.Node) expr {
	if f.f.isPrelude() || noGo(e.x) || isNilIdent(e.x) || isVoid(e.typ) || isNil(e.typ) {
		return e
	}
	g := f.c.defGraph()
	hold, ok := g.held[n]
	if !ok {
		l, r := f.c.factsOf(left), f.c.factsOf(right)
		if f.mayRebind(g, r, l) || r.hoists && l.state && g.effect(r) {
			hold = true
		}
		g.held[n] = hold
	}
	if hold {
		e.x = f.held(e)
		e.view, e.lit = nil, false
	}
	return e
}

// attrRead is the read an op-assign on an attribute or element starts with, for its facts.
func attrRead(recv parser.Node, name string) parser.Node {
	return &parser.CallNode{Receiver: recv, Name: name}
}

// restRunsLate reports that an argument of m's *rest, which is args up to end, and one given after it (to a parameter
// after the rest, or by keyword) show the order they run in: Go's parameter list has the rest last.
func (f *fctx) restRunsLate(m *Method, args []parser.Node, end int, kw *kwArgs) bool {
	if f.f.isPrelude() || len(args) == 0 || end >= len(args) && len(kw.all) == 0 {
		return false
	}
	from := 0 // the first argument the rest may take
	for _, p := range m.Params {
		if !p.Rest && !p.Post && !p.Keyword {
			from++
		}
	}
	if from >= end {
		return false
	}
	g := f.c.defGraph()
	var later []*opFacts
	for _, n := range slices.Concat(args[end:], kw.all) {
		later = append(later, f.c.factsOf(n))
	}
	for _, n := range args[from:end] {
		e := f.c.factsOf(n)
		if sp, ok := n.(*parser.SplatNode); ok {
			_, lit := sp.Expression.(*parser.ArrayNode)
			e.state = e.state || !lit // the elements it copies at its turn
		}
		for _, l := range later {
			if f.mayRebind(g, l, e) || e.state && g.effect(l) || (l.state || f.runsBlock(g, e) && len(l.reads) > 0) && g.effect(e) {
				return true
			}
		}
	}
	return false
}

// heldRest is the codes of a *rest's arguments, evaluated now; a spread (`xs...`) is held as its slice.
func (f *fctx) heldRest(codes []ast.Expr) []ast.Expr {
	out := make([]ast.Expr, 0, len(codes)) // not nil: a rest that took nothing is done too
	for _, c := range codes {
		if text, spread := strings.CutSuffix(goRender(c), "..."); spread {
			t := f.newTmp()
			f.define(goExpr(t), goExpr(text))
			c = leaf(t + "...")
		} else if pinnableX(c) {
			t := f.newTmp()
			f.define(goExpr(t), c)
			c = goExpr(t)
		}
		out = append(out, c)
	}
	return out
}
