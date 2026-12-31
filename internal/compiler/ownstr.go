package compiler

import (
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// ownStrs are a gem file's new Strings that only one local ever holds while they change (decision 643). Such a String
// is typed: an edit rebinds the local, which nothing can tell from MRI's edit in place. It becomes a mutable String held
// untyped (decision 618) where it leaves the local, after which nothing reads or edits it there.
type ownStrs struct {
	sites map[strKey]bool // the freshSites that stay typed
	out   map[strKey]bool // the reads and edits whose value leaves the local
	edits map[strKey]bool // the reads an append is on
}

// ownStrsOf is the file's ownStrs. It is syntax only: the type graph and code generation must agree on every place.
func (c *Compiler) ownStrsOf(file *File) *ownStrs {
	if o, ok := c.ownStr[file]; ok {
		return o
	}
	o := &ownStrs{sites: map[strKey]bool{}, out: map[strKey]bool{}, edits: map[strKey]bool{}}
	if c.ownStr == nil {
		c.ownStr = map[*File]*ownStrs{}
	}
	c.ownStr[file] = o
	if file.Root == nil || !gemFreshText.Match(file.Src) {
		return o
	}
	walkNode(file.Root, func(n parser.Node) (bool, bool) {
		switch n := n.(type) {
		case *parser.DefNode:
			c.ownScope(file, o, n.Body, notParams(n.Locals, n.Parameters))
		case *parser.BlockNode:
			c.ownScope(file, o, n.Body, notParams(n.Locals, n.Parameters))
		}
		return false, true
	})
	return o
}

// ownStrLeaves: n's value is a String that leaves the one local that held it, so it is held untyped from here.
func (c *Compiler) ownStrLeaves(file *File, n parser.Node) bool {
	return file != nil && c.gemFile(file) && c.ownStrsOf(file).out[strKeyOf(file, n)]
}

// ownedAppend: lv is a local that alone holds its String, so an append may grow the local's own buffer (decision 382).
func (f *fctx) ownedAppend(lv parser.Node) bool {
	r, ok := lv.(*parser.LocalVariableReadNode)
	if !ok || !f.lenient() || f.f == nil || !f.c.gemFile(f.f) || !f.c.ownStrsOf(f.f).edits[strKeyOf(f.f, r)] || !isClass(f.probeType(r, nil), "String") {
		return false
	}
	li := f.localInfo(r.Name)
	if li == nil || f.pass == 2 && !li.appended { // the buffer is declared from pass 1's verdict
		return false
	}
	li.appended = true
	return true
}

// notParams are the locals no parameter in ps binds.
func notParams(locals []string, ps parser.Node) []string {
	bound := map[string]bool{}
	optional := func(name *string) {
		if name != nil {
			bound[*name] = true
		}
	}
	if p, ok := ps.(*parser.ParametersNode); ps != nil && (!ok || p != nil) {
		walkNode(ps, func(n parser.Node) (bool, bool) {
			switch n := n.(type) {
			case *parser.RequiredParameterNode:
				bound[n.Name] = true
			case *parser.OptionalParameterNode:
				bound[n.Name] = true
			case *parser.RequiredKeywordParameterNode:
				bound[n.Name] = true
			case *parser.OptionalKeywordParameterNode:
				bound[n.Name] = true
			case *parser.RestParameterNode:
				optional(n.Name)
			case *parser.KeywordRestParameterNode:
				optional(n.Name)
			case *parser.BlockParameterNode:
				optional(n.Name)
			}
			return false, true
		})
	}
	return slices.DeleteFunc(slices.Clone(locals), func(l string) bool { return bound[l] })
}

// ownScope adds the locals of one def or block body.
func (c *Compiler) ownScope(file *File, o *ownStrs, body parser.Node, locals []string) {
	if body == nil {
		return
	}
	seen := map[string]bool{}
	walkNode(body, func(n parser.Node) (bool, bool) {
		w, ok := n.(*parser.LocalVariableWriteNode)
		if ok && !seen[w.Name] && slices.Contains(locals, w.Name) && freshSite(w.Value) {
			seen[w.Name] = true
			c.ownLocal(file, o, body, w.Name)
		}
		return false, !opensScope(n)
	})
}

func (c *Compiler) ownLocal(file *File, o *ownStrs, body parser.Node, name string) {
	p := &ownProof{c: c, name: name, root: body}
	p.region = p.freshRegion()
	p.walk(body, nil)
	if !p.owned() {
		return
	}
	for _, s := range p.sites {
		o.sites[strKeyOf(file, s)] = true
	}
	for _, e := range p.edits {
		o.edits[strKeyOf(file, e)] = true
	}
	for _, l := range p.leaves {
		o.out[strKeyOf(file, l.n)] = true
	}
}

// ownProof walks one local's scope for every way its String could be held by anything else while it still changes.
type ownProof struct {
	c      *Compiler
	name   string
	root   parser.Node
	region *parser.StatementsNode // the statements every use is in, which set the local before they use it: each run starts anew
	depth  uint32                 // blocks entered below root
	loops  int                    // loops and blocks around the node, below the region
	sites  []parser.Node
	edits  []parser.Node // the receivers of its appends
	leaves []ownLeave
	last   int // where the last use of the local ends
	bad    bool
}

// ownLeave is a place whose value is the String itself, going to something else.
type ownLeave struct {
	n    parser.Node
	ends bool // nothing in this run of the scope follows: a `return`, or the scope's own value
}

// owned: each place the String leaves by is the last thing that happens to it.
func (p *ownProof) owned() bool {
	return !p.bad && !slices.ContainsFunc(p.leaves, func(l ownLeave) bool { return !l.ends && endOf(l.n) < p.last })
}

// ownUnseen are calls that may read or set a local by a name the walk cannot see.
var ownUnseen = setOf("binding", "eval", "instance_eval", "class_eval", "module_eval", "local_variable_get", "local_variable_set")

// ownEdits are the edits compiled as a rebinding whose value is the String itself, by argument count; ownBangs answer it or nil.
var (
	ownEdits = map[string]int{"<<": 1, "concat": 1, "replace": 1, "clear": 0}
	ownBangs = setOf("sub!", "gsub!", "strip!", "lstrip!", "rstrip!", "chomp!", "chop!", "upcase!", "downcase!", "squeeze!",
		"tr!", "tr_s!", "delete!", "delete_prefix!", "delete_suffix!", "reverse!", "succ!", "next!")
)

// ownReads neither keep, answer nor change their receiver (`[]=` and `slice!` change it, and answer something else),
// and answer the same on a String as on a mutable one.
var ownReads = setOf("size", "length", "bytesize", "empty?", "include?", "start_with?", "end_with?", "getbyte", "[]",
	"byteslice", "slice", "==", "!=", "eql?", "hash", "=~", "match", "match?", "index", "rindex", "byteindex", "count",
	"sum", "split", "lines", "chars", "bytes", "each_char", "each_byte", "each_line", "<=>", "<", ">", "<=", ">=",
	"casecmp", "casecmp?", "!", "+", "*", "%", "ord", "to_i", "to_f", "to_sym", "hex", "oct", "unpack", "unpack1",
	"upcase", "downcase", "strip", "lstrip", "rstrip", "chomp", "chop", "chr", "reverse", "center", "ljust", "rjust",
	"tr", "delete", "squeeze", "sub", "gsub", "scan", "inspect", "nil?", "partition", "rpartition", "[]=", "slice!")

// ownArgCalls take a String argument without keeping it or returning it, whatever class defines them.
var ownArgCalls = setOf("==", "!=", "eql?", "<=>", "=~", "match?", "include?", "start_with?", "end_with?")

// ownNoFamily are calls that run code of another name.
var ownNoFamily = setOf("new", "call", "()", "yield", "[]", "send", "public_send", "__send__", "instance_exec", "class_exec",
	"module_exec", "tap", "then")

// ownIters are the core iterators beside discardBlocks that are done with their block when they return.
var ownIters = setOf("map", "collect", "flat_map", "select", "filter", "reject", "find", "detect", "any?", "all?", "none?",
	"inject", "reduce", "gsub", "sub", "scan", "map!", "partition", "group_by", "sort_by", "sum", "count", "zip",
	"filter_map", "delete_if", "find_index", "index", "min_by", "max_by", "fetch", "gsub!", "sub!")

func (p *ownProof) mine(name string, depth uint32) bool { return name == p.name && depth == p.depth }

// mentions: n reads or writes a local of the name, in whatever block.
func (p *ownProof) mentions(n parser.Node) bool {
	return n != nil && walkNode(n, func(x parser.Node) (bool, bool) {
		var name string
		switch x := x.(type) {
		case *parser.LocalVariableReadNode:
			name = x.Name
		case *parser.LocalVariableWriteNode:
			name = x.Name
		case *parser.LocalVariableOperatorWriteNode:
			name = x.Name
		case *parser.LocalVariableOrWriteNode:
			name = x.Name
		case *parser.LocalVariableAndWriteNode:
			name = x.Name
		case *parser.LocalVariableTargetNode:
			name = x.Name
		}
		return name == p.name, !opensScope(x)
	})
}

// freshRegion is the innermost statement list, in no block, that holds every use of the local, when it sets it first.
func (p *ownProof) freshRegion() *parser.StatementsNode {
	st, _ := p.root.(*parser.StatementsNode)
	for at := p.root; at != nil; {
		var next parser.Node
		for _, ch := range at.CompactChildNodes() {
			if !p.mentions(ch) {
				continue
			}
			if _, block := ch.(*parser.BlockNode); block || next != nil {
				next = nil
				break
			}
			next = ch
		}
		if in, ok := next.(*parser.StatementsNode); ok {
			st = in
		}
		at = next
	}
	if st != nil && p.sets(st) {
		return st
	}
	return nil
}

// sets: the first use of the local in n, on every path, is a write.
func (p *ownProof) sets(n parser.Node) bool {
	switch t := n.(type) {
	case *parser.StatementsNode:
		for _, s := range t.Body {
			if p.mentions(s) {
				return p.sets(s)
			}
		}
	case *parser.LocalVariableWriteNode:
		return t.Name == p.name && !p.mentions(t.Value)
	case *parser.IfNode:
		return !p.mentions(t.Predicate) && t.Statements != nil && p.sets(t.Statements) && t.Subsequent != nil && p.sets(t.Subsequent)
	case *parser.ElseNode:
		return t.Statements != nil && p.sets(t.Statements)
	}
	return false
}

func (p *ownProof) walk(n parser.Node, stack []parser.Node) { //nolint:cyclop // one case per node kind that names a local or repeats its body
	if n == nil || opensScope(n) || p.bad {
		return
	}
	if st, ok := n.(*parser.StatementsNode); ok && st == p.region {
		loops := p.loops
		p.loops = 0
		defer func() { p.loops = loops }()
	}
	switch t := n.(type) {
	case *parser.LocalVariableReadNode:
		if p.mine(t.Name, t.Depth) {
			p.last = max(p.last, endOf(t))
			p.use(t, stack)
		}
		return
	case *parser.LocalVariableWriteNode:
		if p.mine(t.Name, t.Depth) {
			p.write(t, stack)
		}
	case *parser.LocalVariableOperatorWriteNode: // `s += x` is a new String
		if p.mine(t.Name, t.Depth) {
			p.bad = p.bad || t.BinaryOperator != "+" || p.fate(t, stack) != ownDropped
			p.last = max(p.last, endOf(t))
		}
	case *parser.LocalVariableOrWriteNode:
		p.bad = p.bad || p.mine(t.Name, t.Depth)
	case *parser.LocalVariableAndWriteNode:
		p.bad = p.bad || p.mine(t.Name, t.Depth)
	case *parser.LocalVariableTargetNode:
		p.bad = p.bad || p.mine(t.Name, t.Depth)
		return
	case *parser.EnsureNode, *parser.RetryNode, *parser.RedoNode: // code that runs after a return, or again
		p.bad = true
	case *parser.CallNode:
		p.bad = p.bad || ownUnseen[t.Name]
	case *parser.WhileNode, *parser.UntilNode, *parser.ForNode:
		p.loops++
		defer func() { p.loops-- }()
	case *parser.LambdaNode:
		defer p.block(t, true)()
	case *parser.BlockNode:
		defer p.block(t, p.runsLater(stack))()
	}
	stack = append(stack, n)
	for _, ch := range n.CompactChildNodes() {
		p.walk(ch, stack)
	}
}

// block enters a block's body; the func it answers leaves it.
func (p *ownProof) block(b parser.Node, later bool) func() {
	p.bad = p.bad || later && p.mentions(b) // it would see the local after the String left, or beside another thread
	p.depth++
	p.loops++
	return func() { p.depth--; p.loops-- }
}

// runsLater: the call whose block this is may keep it: only a core iterator of a plain collection is known not to.
func (p *ownProof) runsLater(stack []parser.Node) bool {
	c, ok := top(stack).(*parser.CallNode)
	if !ok || !discardBlocks[c.Name] && !ownIters[c.Name] {
		return true
	}
	return p.c.anyBlockKept(c.Name) || anyNode(c, func(x parser.Node) bool {
		r, ok := x.(*parser.CallNode)
		return ok && r.Name == "lazy"
	})
}

// anyBlockKept: a method of that name outside the prelude names its block, so it may store it.
func (c *Compiler) anyBlockKept(name string) bool {
	return c.blockKept.get(c, name, func() bool {
		if m := c.topDefs[name]; m != nil && m.BlockParam != "" {
			return true
		}
		return slices.ContainsFunc(c.classList, func(k *Class) bool {
			m := k.Methods[name]
			return m != nil && m.BlockParam != "" && m.File != nil && !m.File.isPrelude()
		})
	})
}

func (p *ownProof) write(w *parser.LocalVariableWriteNode, stack []parser.Node) {
	p.last = max(p.last, endOf(w))
	switch v := w.Value.(type) {
	case *parser.InterpolatedStringNode, *parser.NilNode:
	case *parser.CallNode:
		if freshSite(v) {
			p.sites = append(p.sites, v)
			break
		}
		lv, ok := v.Receiver.(*parser.LocalVariableReadNode) // `s = s[1..-2]`: a new String of its own
		p.bad = p.bad || !ok || !p.mine(lv.Name, lv.Depth) || !ownNew[v.Name]
	default:
		p.bad = true
	}
	p.bad = p.bad || p.fate(w, stack) != ownDropped
}

// ownNew are the ownReads that answer a new String.
var ownNew = setOf("[]", "+", "*", "upcase", "downcase", "strip", "lstrip", "rstrip", "chomp", "chop", "reverse", "center",
	"ljust", "rjust", "tr", "delete", "squeeze", "sub", "gsub")

// coreString: name on a String is the core's own method.
func (c *Compiler) coreString(name string) bool {
	e := c.classes["String"].lookup(name)
	return e == nil || e.M == nil || e.M.File == nil || e.M.File.isPrelude()
}

// use follows n, whose value is the String itself (a read of the local, or an edit that answers it), to what takes it.
func (p *ownProof) use(n parser.Node, stack []parser.Node) {
	if c, ok := top(stack).(*parser.CallNode); ok && c.Receiver == n {
		p.receiver(c, stack[:len(stack)-1])
		return
	}
	switch p.fate(n, stack) {
	case ownHeld:
		ends := p.returnsAfter(n, stack)
		p.bad = p.bad || p.loops > 0 && !ends
		p.leaves = append(p.leaves, ownLeave{n: n, ends: ends})
	case ownEnds:
		p.leaves = append(p.leaves, ownLeave{n: n, ends: true})
	case ownDropped, ownTested, ownRead:
	}
}

// receiver is a call c on the String itself.
func (p *ownProof) receiver(c *parser.CallNode, up []parser.Node) {
	p.last = max(p.last, endOf(c))
	args := callArgs(c)
	argc, edit := ownEdits[c.Name]
	switch {
	case c.IsSAFE_NAVIGATION() || !p.c.coreString(c.Name) || slices.ContainsFunc(args, isSplat):
		p.bad = true
	case c.Name == "force_encoding" && len(args) == 1: // answers the String, which carries no tag (decision 439)
		p.bad = p.bad || p.fate(c, up) != ownDropped
	case edit && c.Block == nil && len(args) == argc:
		p.edits = append(p.edits, c.Receiver)
		p.use(c, up)
	case ownBangs[c.Name]:
		fate := p.fate(c, up)
		p.bad = p.bad || fate != ownDropped && fate != ownTested
	case !ownReads[c.Name] || c.Block != nil && !discardBlocks[c.Name] && !ownIters[c.Name] || c.Block == nil && discardBlocks[c.Name]:
		p.bad = true
	}
}

// returnsAfter: past the statement n is in, the method returns with no other use of the local.
func (p *ownProof) returnsAfter(n parser.Node, stack []parser.Node) bool {
	for ; len(stack) > 0; n, stack = top(stack), stack[:len(stack)-1] {
		switch t := top(stack).(type) {
		case *parser.BlockNode, *parser.LambdaNode:
			return false
		case *parser.StatementsNode:
			for _, s := range t.Body[slices.Index(t.Body, n)+1:] {
				if p.mentions(s) {
					return false
				}
				if _, ok := s.(*parser.ReturnNode); ok {
					return true
				}
			}
		}
	}
	return false
}

// ownFate is what becomes of a value where it stands.
type ownFate int

const (
	ownHeld    ownFate = iota // something else may keep it
	ownDropped                // a statement's, which goes nowhere
	ownTested                 // only its truth is taken
	ownRead                   // copied or compared
	ownEnds                   // returned, or the scope's own value: nothing in this run of the scope follows
)

func top(stack []parser.Node) parser.Node {
	if len(stack) == 0 {
		return nil
	}
	return stack[len(stack)-1]
}

// fate climbs from n through the nodes whose value is n's to what takes it.
func (p *ownProof) fate(n parser.Node, stack []parser.Node) ownFate { //nolint:cyclop,gocyclo // one case per node kind
	for ; len(stack) > 0; n, stack = top(stack), stack[:len(stack)-1] {
		up := stack[:len(stack)-1]
		switch t := top(stack).(type) {
		case *parser.StatementsNode:
			if t.Body[len(t.Body)-1] != n {
				return ownDropped
			}
			if parser.Node(t) == p.root {
				return ownEnds
			}
		case *parser.EmbeddedStatementsNode:
			return ownRead
		case *parser.IfNode:
			if t.Predicate == n {
				return ownTested
			}
		case *parser.UnlessNode:
			if t.Predicate == n {
				return ownTested
			}
		case *parser.CaseNode:
			if t.Predicate == n {
				return ownHeld
			}
		case *parser.WhenNode:
			if parser.Node(t.Statements) != n {
				return ownHeld
			}
		case *parser.ElseNode, *parser.ParenthesesNode, *parser.BeginNode, *parser.RescueNode, *parser.OrNode:
		case *parser.AndNode:
			if t.Left == n {
				return ownTested
			}
		case *parser.WhileNode:
			if t.Predicate == n {
				return ownTested
			}
			return ownDropped
		case *parser.UntilNode:
			if t.Predicate == n {
				return ownTested
			}
			return ownDropped
		case *parser.ForNode:
			return ownDropped
		case *parser.BlockNode:
			if c, ok := top(up).(*parser.CallNode); ok && discardBlocks[c.Name] && !p.c.anyBlockKept(c.Name) {
				return ownDropped
			}
			return ownHeld
		case *parser.CallNode:
			if t.Receiver == n && t.Name == "!" {
				return ownTested
			}
			return ownHeld
		case *parser.ArgumentsNode:
			return p.argument(n, t, up)
		default:
			return ownHeld
		}
	}
	return ownHeld
}

// argument is the fate of n, one of the arguments an.
func (p *ownProof) argument(n parser.Node, an *parser.ArgumentsNode, up []parser.Node) ownFate {
	switch t := top(up).(type) {
	case *parser.ReturnNode:
		if p.depth == 0 && len(an.Arguments) == 1 {
			return ownEnds
		}
	case *parser.CallNode:
		if p.onlyRead(t, slices.Index(an.Arguments, n)) {
			return ownRead
		}
		if t.Receiver == nil {
			if (t.Name == "puts" || t.Name == "print") && p.c.topDefs[t.Name] == nil {
				return ownRead
			}
			return ownHeld
		}
		if lv, ok := t.Receiver.(*parser.LocalVariableReadNode); ok && p.mine(lv.Name, lv.Depth) || ownArgCalls[t.Name] { // `s << s`
			return ownRead
		}
	}
	return ownHeld
}

// onlyRead: every method c may call only reads its argument i (decision 543's walk).
func (p *ownProof) onlyRead(c *parser.CallNode, i int) bool {
	return !strings.HasSuffix(c.Name, "=") && !ownNoFamily[c.Name] && !slices.ContainsFunc(callArgs(c), isSplat) && p.c.strNameReads(c.Name, i)
}

// strEdits are the ownReads that change their receiver.
var strEdits = setOf("[]=", "slice!")

// strRead is n with its receiver read as text, when that is a variable held untyped that a test found to be a String and
// n's method neither keeps, answers nor changes it: on a mutable String's text it answers the same (decision 643). The
// variable itself stays untyped, as an edit of it must reach every holder (decision 618).
func (f *fctx) strRead(n *parser.CallNode) *parser.CallNode {
	if n.Receiver == nil || n.IsSAFE_NAVIGATION() || !ownReads[n.Name] || strEdits[n.Name] || n.Block == nil && discardBlocks[n.Name] {
		return n
	}
	var v *local
	switch r := n.Receiver.(type) {
	case *parser.LocalVariableReadNode:
		v = f.scope.lookup(r.Name)
	case *parser.InstanceVariableReadNode:
		v = f.scope.lookup(ivarNarrowKey(r.Name)) // ivarLocal would declare it
	}
	if v == nil || !v.isStr || !f.c.coreString(n.Name) {
		return n
	}
	cp := *n
	cp.Receiver = &exprNode{Node: n.Receiver, e: expr{x: rbAsCall("String", goIdentOr(v.goName), "String"), typ: f.cls("String")}}
	return &cp
}
