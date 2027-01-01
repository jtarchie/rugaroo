package compiler

import (
	"fmt"
	"go/ast"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// widenSeed is an unannotated `x = [1, 2]`'s element type, for later writes to widen (decision 193): in pass 1 the
// local is Array[untyped] (Array[Array[untyped]] for a literal of Arrays whose rows are written, decision 551) so any write is evidence; in pass 2 it is what the evidence joined to. nil otherwise.
func (f *fctx) widenSeed(n *parser.LocalVariableWriteNode, ann Type, exp *Type) Type {
	if hn, ok := n.Value.(*parser.HashNode); ok && (f.lenient() || f.localStored(n.Name)) { // user code too: a Hash literal its later writes widen (decision 366)
		return f.widenHashSeed(n, hn, ann, exp)
	}
	if fill, ok := f.filledArray(n.Value); ok && ann == nil && *exp == nil {
		return f.widenFillSeed(n, fill, exp)
	}
	if f.blockNewTable(n, ann, *exp) {
		return f.widenBlockNewSeed(n, exp) // `g = Array.new(n) { [0, 0] }` whose rows are written (decision 551)
	}
	if ann == nil && *exp == nil && f.lenient() && (f.freshContainer(n.Value) || literalArms(n.Value)) {
		if _, lit := n.Value.(*parser.ArrayNode); !lit && f.storesInto(n.Name, f.holdsStrings(n.Value)) {
			return f.widenFreshSeed(n, exp)
		}
	}
	an, ok := n.Value.(*parser.ArrayNode)
	if !ok || ann != nil || *exp != nil || len(an.Elements) == 0 || slices.ContainsFunc(an.Elements, func(e parser.Node) bool { _, s := e.(*parser.SplatNode); return s }) {
		return nil
	}
	if r := f.refined[f.localKey(n.Name)]; r != nil {
		*exp = r
		return nil
	}
	rows := f.rowWritten(n.Name)
	if f.pass != 1 && rows && f.arrayRows(an.Elements) { // typed widening dropped: rows built untyped (decision 551)
		*exp = TClass{C: f.c.classes["Array"], Args: []Type{TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}}
		return nil
	}
	if f.pass != 1 && !f.usedAsArray(n.Name) {
		return nil
	}
	var nat expr
	if f.attempt(func() { f.probe(func() { nat = f.genExpr(n.Value, nil) }) }) != nil {
		return nil
	}
	if tt, ok := nat.typ.(TTuple); ok && f.usedAsArray(n.Name) { // `a = [1, "two"]; a << 3.0`: an Array of the union (decision 366)
		*exp = TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}} // pass 2 with no refined type: its writes did not join
		if f.pass != 1 {
			return nil
		}
		return joinAllUnion(tt.Elems)
	}
	if f.pass != 1 {
		return nil
	}
	tc, ok := nat.typ.(TClass)
	if !ok || tc.C.RubyName != "Array" || len(tc.Args) != 1 || holdsAny(tc.Args[0]) {
		return nil
	}
	*exp = TClass{C: tc.C, Args: []Type{TAny{}}}
	if rows && f.literalRows(tc.Args[0], an.Elements) { // a literal of Arrays whose rows are written opens Array[Array[untyped]] (decision 551)
		*exp = TClass{C: tc.C, Args: []Type{TClass{C: tc.C, Args: []Type{TAny{}}}}}
	}
	return tc.Args[0]
}

// literalArms reports `cond ? [x] : []`, an Array literal whichever arm runs (terminal-table's rows, decision 665).
func literalArms(n parser.Node) bool {
	v, ok := n.(*parser.IfNode)
	if !ok {
		return false
	}
	els, ok := v.Subsequent.(*parser.ElseNode)
	if !ok || v.Statements == nil || els.Statements == nil {
		return false
	}
	_, a := soleStmt(v.Statements).(*parser.ArrayNode)
	_, b := soleStmt(els.Statements).(*parser.ArrayNode)
	return a && b
}

// widenFreshSeed is widenSeed for a gem's `keys = s.split(".")`, a new Array nothing else holds: what the gem then
// stores in it widens it as it widens a literal (i18n's `keys.map! { |k| k.to_sym }`; decision 662).
func (f *fctx) widenFreshSeed(n *parser.LocalVariableWriteNode, exp *Type) Type {
	if r := f.refined[f.localKey(n.Name)]; r != nil {
		*exp = r
		return nil
	}
	tc, ok := f.probeType(n.Value, nil).(TClass)
	if !ok || tc.C.RubyName != "Array" || len(tc.Args) != 1 || holdsAny(tc.Args[0]) {
		return nil
	}
	*exp = TClass{C: tc.C, Args: []Type{TAny{}}} // pass 2 with no refined type: its writes did not join
	if f.pass != 1 {
		return nil
	}
	return tc.Args[0]
}

// freshUntyped is a gem's `keys = h.keys` of an untyped h, whose elements the gem then replaces (amazing_print's
// `keys.map! { |k| [k, h[k]] }`): only the run knows the Array's element type, which would refuse them, so what a core
// Hash or Array just made is held as Array[untyped] (decision 665).
func (f *fctx) freshUntyped(n *parser.LocalVariableWriteNode, ann, exp Type) (expr, bool) {
	call, ok := n.Value.(*parser.CallNode)
	if !ok || ann != nil || exp != nil && !isAny(exp) || !f.lenient() || call.Receiver == nil || !madeByCore[call.Name] || !f.storesInto(n.Name, false) || !isAny(f.probeType(call.Receiver, nil)) {
		return expr{}, false
	}
	recv := f.newTmp()
	f.define(goExpr(recv), goCall("any", "", xOf(f.genExpr(call.Receiver, nil))))
	on := *call
	on.Receiver = &exprNode{Node: call.Receiver, e: expr{x: goExpr(recv), typ: TAny{}}}
	val := f.genExpr(&on, nil)
	if isAny(val.typ) {
		val.x = goCall("rbFreshAny", "", goExpr(recv), val.x)
	}
	return val, true
}

// madeByCore are the methods whose value a core Array or Hash makes anew.
var madeByCore = setOf("keys", "values", "map", "collect", "flat_map", "select", "filter", "reject", "sort", "sort_by", "reverse", "rotate", "uniq", "compact", "flatten", "take", "drop")

// storesInto reports a body that puts elements in the Array local name holds, other than a String written in place in an
// Array of Strings (parser's source_lines), which widens nothing.
func (f *fctx) storesInto(name string, strs bool) bool {
	if f.m == nil || f.m.Node == nil || f.m.Node.Body == nil {
		return false
	}
	found := false
	walkNode(f.m.Node.Body, func(x parser.Node) (bool, bool) {
		if call, ok := x.(*parser.CallNode); ok && floatStores["Array"][call.Name] {
			if lv, ok := call.Receiver.(*parser.LocalVariableReadNode); ok && lv.Name == name {
				found = call.Block != nil || !strs || !allStrLits(callArgs(call))
			}
		}
		return found, true
	})
	return found
}

// holdsStrings reports an expression typed Array[String].
func (f *fctx) holdsStrings(n parser.Node) bool {
	tc, ok := f.probeType(n, nil).(TClass)
	return ok && tc.C.RubyName == "Array" && len(tc.Args) == 1 && isClass(tc.Args[0], "String")
}

// allStrLits reports arguments that are String literals or new Strings (freshSite).
func allStrLits(args []parser.Node) bool {
	return !slices.ContainsFunc(args, func(a parser.Node) bool {
		switch a.(type) {
		case *parser.StringNode, *parser.InterpolatedStringNode:
			return false
		}
		return !freshSite(a)
	})
}

// noteMapBang records what the block of `x.map! { ... }` puts in an open Array local whose own elements are known.
func (f *fctx) noteMapBang(n *parser.CallNode) {
	lv, ok := n.Receiver.(*parser.LocalVariableReadNode)
	if !ok || n.Name != "map!" && n.Name != "collect!" || f.pass != 1 {
		return
	}
	info := f.localInfo(lv.Name)
	if info == nil || !info.open || !info.seeded || !isClass(stripOpt(info.typ), "Array") || len(info.elems[0]) == 0 {
		return
	}
	call := *n
	call.Name = "map"
	call.Receiver = &exprNode{Node: lv, e: expr{x: id("xs"), typ: TClass{C: f.c.classes["Array"], Args: info.elems[0][:1]}}}
	var got Type
	if f.attempt(func() { got = f.probeType(&call, nil) }) != nil {
		return
	}
	if tc, ok := got.(TClass); ok && tc.C.RubyName == "Array" && len(tc.Args) == 1 {
		info.elems[0] = append(info.elems[0], tc.Args[0])
	}
}

// arrayRows reports elements that are all Array literals or locals already typed Array[untyped] (a row held in a
// local the graph widened), so building the table as Array[Array[untyped]] copies no row: a row that would be
// converted (a typed local, a call, an ivar) is left out, as a copy would detach it from its source (decision 551).
func (f *fctx) arrayRows(els []parser.Node) bool {
	return !slices.ContainsFunc(els, func(e parser.Node) bool {
		if _, ok := e.(*parser.ArrayNode); ok {
			return false
		}
		if _, ok := e.(*parser.LocalVariableReadNode); !ok {
			return true
		}
		tc, ok := f.probeType(e, nil).(TClass)
		return !ok || tc.C.RubyName != "Array" || len(tc.Args) != 1 || !isAny(tc.Args[0])
	})
}

// literalRows reports elements that are all Array literals or locals of this scope assigned only Array literals:
// rows the graph can build untyped in place. A row from a call, an ivar, a parameter or a typed local would be
// copied into the untyped table, detaching it from its source, so such a table keeps Array[untyped] over typed rows
// (decision 420's TypeError) instead (decision 551).
func (f *fctx) literalRows(row Type, els []parser.Node) bool {
	return isClass(row, "Array") && !slices.ContainsFunc(els, func(e parser.Node) bool {
		if _, ok := e.(*parser.ArrayNode); ok {
			return false
		}
		lv, ok := e.(*parser.LocalVariableReadNode)
		return !ok || lv.Depth != 0 || !f.arrayLitLocal(lv.Name)
	})
}

// arrayLitLocal reports a local of the scope being compiled with at least one write, every one an Array literal.
func (f *fctx) arrayLitLocal(name string) bool {
	var body parser.Node = f.f.Root
	if f.m != nil && f.m.Node != nil {
		body = f.m.Node.Body
	}
	writes, other := 0, f.isParam(name)
	walkNode(body, func(x parser.Node) (bool, bool) {
		if writtenLocal(x) != name {
			return false, !opensScope(x)
		}
		if w, ok := x.(*parser.LocalVariableWriteNode); ok && isArrayNode(w.Value) {
			writes++
		} else {
			other = true
		}
		return other, true
	})
	return writes > 0 && !other
}

// blockArrayNew is v when it is `Array.new(n) { ... }` with a literal block, else nil.
func blockArrayNew(v parser.Node) *parser.CallNode {
	c, ok := v.(*parser.CallNode)
	if !ok || c.Name != "new" || c.Block == nil {
		return nil
	}
	if _, ok := c.Block.(*parser.BlockNode); !ok {
		return nil
	}
	args := callArgs(c)
	if !isTopConst(c.Receiver, "Array") || len(args) != 1 {
		return nil
	}
	if _, s := args[0].(*parser.SplatNode); s {
		return nil
	}
	return c
}

// blockNewTable reports user code's `g = Array.new(n) { [0, 0] }` with fresh rows that are written (decision 551).
func (f *fctx) blockNewTable(n *parser.LocalVariableWriteNode, ann, exp Type) bool {
	bn := blockArrayNew(n.Value)
	return ann == nil && exp == nil && bn != nil && !f.lenient() && f.rowWritten(n.Name) && f.freshRowsBlock(bn)
}

// freshRowsBlock reports a block whose value is a new Array each time (a literal, `Array.new(...)`, `[...] * n`) or a
// local assigned only Array literals, with no `next`/`break` value: rows the table can build untyped without copying
// one that something else holds (decision 551).
func (f *fctx) freshRowsBlock(c *parser.CallNode) bool {
	b, _ := c.Block.(*parser.BlockNode)
	st, ok := b.Body.(*parser.StatementsNode)
	if !ok || len(st.Body) == 0 {
		return false
	}
	if anyNode(st, func(x parser.Node) bool {
		switch v := x.(type) {
		case *parser.NextNode:
			return v.Arguments != nil
		case *parser.BreakNode:
			return v.Arguments != nil
		}
		return false
	}) {
		return false
	}
	switch v := st.Body[len(st.Body)-1].(type) {
	case *parser.ArrayNode:
		return true
	case *parser.LocalVariableReadNode:
		return f.arrayLitLocal(v.Name)
	case *parser.CallNode:
		if v.Name == "new" {
			return isTopConst(v.Receiver, "Array")
		}
		_, lit := v.Receiver.(*parser.ArrayNode)
		return v.Name == "*" && lit
	}
	return false
}

// widenBlockNewSeed opens `g = Array.new(n) { [0, 0] }` as a literal of rows is (decision 551).
func (f *fctx) widenBlockNewSeed(n *parser.LocalVariableWriteNode, exp *Type) Type {
	arr := f.c.classes["Array"]
	rows := TClass{C: arr, Args: []Type{TClass{C: arr, Args: []Type{TAny{}}}}}
	if r := f.refined[f.localKey(n.Name)]; r != nil {
		*exp = r
		return nil
	}
	if f.pass != 1 {
		*exp = rows
		return nil
	}
	tc, ok := f.probeType(n.Value, nil).(TClass)
	if !ok || tc.C != arr || len(tc.Args) != 1 {
		return nil
	}
	row, ok := tc.Args[0].(TClass)
	if !ok || row.C != arr || len(row.Args) != 1 || holdsAny(row.Args[0]) {
		return nil
	}
	*exp = rows
	return tc.Args[0]
}

func isIndexReadOf(n parser.Node, name string) bool {
	c, ok := n.(*parser.CallNode)
	if !ok || c.Name != "[]" {
		return false
	}
	r, ok := c.Receiver.(*parser.LocalVariableReadNode)
	return ok && r.Name == name
}

// rowWritten reports a write through a row of local name in the scope being compiled: `x[i][j] = v`, `x[i][j] op= v`,
// `x[i] << v` (decision 551).
func (f *fctx) rowWritten(name string) bool {
	var body parser.Node = f.f.Root
	if f.m != nil && f.m.Node != nil {
		body = f.m.Node.Body
	}
	return walkNode(body, func(x parser.Node) (bool, bool) {
		switch v := x.(type) {
		case *parser.CallNode:
			return tupleMutators[v.Name] && isIndexReadOf(v.Receiver, name), true
		case *parser.IndexOperatorWriteNode:
			return isIndexReadOf(v.Receiver, name), true
		case *parser.IndexOrWriteNode:
			return isIndexReadOf(v.Receiver, name), true
		case *parser.IndexAndWriteNode:
			return isIndexReadOf(v.Receiver, name), true
		}
		return false, !opensScope(x)
	})
}

// filledArray is a gem's `Array.new(n, x)` with a non-nil x and no block, and x.
func (f *fctx) filledArray(n parser.Node) (parser.Node, bool) {
	c, ok := n.(*parser.CallNode)
	if !ok || !f.lenient() || c.Name != "new" || c.Block != nil || emptyNewClass(&parser.CallNode{Receiver: c.Receiver, Name: "new"}) != "Array" {
		return nil, false
	}
	args := callArgs(c)
	if len(args) != 2 || isNilLit(args[1]) || isSplat(args[0]) || isSplat(args[1]) {
		return nil, false
	}
	return args[1], true
}

// widenFillSeed opens `row = Array.new(size, 0)` (matrix's diagonal, then `row[j] = values[j]`) as a literal is
// (decision 193): what is stored over the fill types it, so a Rational or untyped write is no conversion into Integer.
func (f *fctx) widenFillSeed(n *parser.LocalVariableWriteNode, fill parser.Node, exp *Type) Type {
	if r := f.refined[f.localKey(n.Name)]; r != nil {
		*exp = r
		return nil
	}
	if f.pass != 1 {
		return nil
	}
	t := f.probeType(fill, nil)
	if t == nil || holdsAny(t) || isVoid(t) {
		return nil
	}
	*exp = TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}
	return t
}

// joinAllUnion folds joinUnion over ts.
func joinAllUnion(ts []Type) Type {
	out := ts[0]
	for _, t := range ts[1:] {
		out = joinUnion(out, t)
	}
	return out
}

// localCalled reports a call of one of names on local name in the scope being compiled.
func (f *fctx) localCalled(name string, names ...string) bool {
	return f.scopeCallsOn(name, func(c *parser.CallNode) bool { return slices.Contains(names, c.Name) })
}

// scopeCallsOn reports a call on local name, in the scope being compiled, that pred accepts.
func (f *fctx) scopeCallsOn(name string, pred func(*parser.CallNode) bool) bool {
	var body parser.Node = f.f.Root
	if f.m != nil && f.m.Node != nil {
		body = f.m.Node.Body
	}
	return walkNode(body, func(x parser.Node) (bool, bool) {
		c, ok := x.(*parser.CallNode)
		if !ok {
			return false, !opensScope(x)
		}
		r, ok := c.Receiver.(*parser.LocalVariableReadNode)
		return ok && r.Name == name && pred(c), true
	})
}

// usedAsArray reports a call on local name, in the scope being compiled, that a tuple cannot answer: a mutator, a
// `!` method or an iterator of Array's, or `frozen?`, as a tuple's copies hold no frozen flag (decision 629).
func (f *fctx) usedAsArray(name string) bool {
	arr := f.c.classes["Array"]
	return f.scopeCallsOn(name, func(c *parser.CallNode) bool {
		e := arr.lookup(c.Name)
		return e != nil && (tupleMutators[c.Name] || c.Name == "frozen?" || strings.HasSuffix(c.Name, "!") || e.M.Iterator)
	})
}

// widenHashSeed is widenSeed for a gem's `opts = { pgroup: true }`: its key and value types as a pair, for later
// `opts[:chdir] = dir` writes to widen (SystemCommand#each_output_line).
func (f *fctx) widenHashSeed(n *parser.LocalVariableWriteNode, hn *parser.HashNode, ann Type, exp *Type) Type {
	if ann != nil || *exp != nil || len(hn.Elements) == 0 || slices.ContainsFunc(hn.Elements, func(e parser.Node) bool { _, ok := e.(*parser.AssocNode); return !ok }) {
		return nil
	}
	if r := f.refined[f.localKey(n.Name)]; r != nil {
		*exp = r
		return nil
	}
	if f.pass != 1 {
		return nil
	}
	var nat expr
	if f.attempt(func() { f.probe(func() { nat = f.genExpr(n.Value, nil) }) }) != nil {
		return nil
	}
	tc, ok := nat.typ.(TClass)
	if !ok || tc.C.RubyName != "Hash" || len(tc.Args) != 2 || holdsAny(tc.Args[0]) || holdsAny(tc.Args[1]) {
		return nil
	}
	*exp = TClass{C: tc.C, Args: []Type{TAny{}, TAny{}}}
	return TTuple{Elems: []Type{tc.Args[0], tc.Args[1]}}
}

// openNewType is an empty `X.new`'s type with untyped elements, so what is put in it can type it (decision 182); nil
// for anything else.
func (c *Compiler) openNewType(n parser.Node) Type {
	call, ok := n.(*parser.CallNode)
	if !ok {
		return nil
	}
	cls := c.classes[emptyNewClass(call)]
	if cls == nil {
		return nil
	}
	args := make([]Type, len(cls.TypeParams))
	for i := range args {
		args[i] = TAny{}
	}
	return TClass{C: cls, Args: args}
}

func isNilLit(n parser.Node) bool {
	_, ok := n.(*parser.NilNode)
	return ok
}

// isContainerLit reports an Array or Hash literal, whose elements a sibling branch's type can type.
func isContainerLit(n parser.Node) bool {
	switch n.(type) {
	case *parser.ArrayNode, *parser.HashNode:
		return true
	}
	return false
}

func isEmptyLit(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.ArrayNode:
		return len(n.Elements) == 0
	case *parser.HashNode:
		return len(n.Elements) == 0
	case *parser.CallNode:
		return emptyNewClass(n) != ""
	}
	return false
}

// emptyNewClass is the class of an empty container's `X.new` (`Hash.new`, `Queue.new`, `SizedQueue.new(n)`): an open
// literal, typed from what is put in it as `[]` and `{}` are (decision 182).
func emptyNewClass(n *parser.CallNode) string {
	var name string
	switch r := n.Receiver.(type) {
	case *parser.ConstantReadNode:
		name = r.Name
	case *parser.ConstantPathNode: // ::Array
		if r.Parent == nil && r.Name != nil {
			name = *r.Name
		}
	}
	if name == "" || n.Name != "new" || n.Block != nil {
		return ""
	}
	switch args := callArgs(n); {
	case name == "SizedQueue" && len(args) == 1, len(args) == 0 && (name == "Hash" || name == "Array" || name == "Set" || name == "Queue"):
		return name
	case name == "Array" && len(args) == 2 && isNilLit(args[1]):
		return name // Array.new(n, nil): n nils, typed by what is stored over them
	case name == "Hash" && len(args) == 1 && !isKeywordArgs(args[0]):
		return name // Hash.new(default): the default types V, what is stored types K (decision 344)
	}
	return ""
}

func isKeywordArgs(n parser.Node) bool {
	_, ok := n.(*parser.KeywordHashNode)
	return ok
}

// openType is openNewType with `Hash.new(default)`'s V bound to the default's type when that is concrete, so the
// open literal keeps the V decision 5 gives it and only K is left to what is stored (decision 344).
func (f *fctx) openType(n parser.Node) Type {
	t := f.c.openNewType(n)
	call, ok := n.(*parser.CallNode)
	tc, isClass := t.(TClass)
	if !ok || !isClass || tc.C.RubyName != "Hash" || len(callArgs(call)) != 1 {
		return t
	}
	if v := f.probeType(callArgs(call)[0], nil); v != nil && !isNil(v) && !holdsAny(v) {
		tc.Args = []Type{TAny{}, v}
	}
	return tc
}

// noteElems records what `x << v`, `x.push(v)`, `x[i] = v` and
// `h[k] = v` put in an open `[]`/`{}`: a local in pass 1 (analyze), an
// ivar during discovery (refineIvars).
func (f *fctx) noteElems(n *parser.CallNode) {
	if n.Block != nil {
		f.noteMapBang(n)
		return
	}
	if f.noteSlotElems(n) {
		return
	}
	var t Type
	var open *bool
	var elems *[2][]Type
	seeded := false
	switch r := n.Receiver.(type) {
	case *parser.LocalVariableReadNode:
		if info := f.localInfo(r.Name); f.pass == 1 && info != nil && info.open {
			if tc, ok := info.typ.(TClass); ok && tc.C.isTemplate() {
				f.noteTemplateArgs(n, tc.C, info)
				return
			}
			t, open, elems, seeded = info.typ, &info.open, &info.elems, info.seeded
		}
	case *parser.InstanceVariableReadNode:
		if f.discover && f.owner != nil {
			if iv := f.c.findIvar(f.owner, r.Name); iv != nil && iv.open {
				t, open, elems = iv.Type, &iv.open, &iv.elems
			}
		}
	}
	if elems == nil {
		return
	}
	args := callArgs(n)
	hash := isClass(stripOpt(t), "Hash")
	if !hash && n.Name == "[]=" && f.splicesArray(args) {
		f.noteSplice(open, &elems[0], args[len(args)-1])
		return
	}
	switch {
	case !hash && slices.Contains([]string{"<<", "push", "append", "unshift", "prepend", "add", "enq"}, n.Name):
		f.noteElem(open, &elems[0], args...)
	case !hash && n.Name == "fill" && len(args) >= 1:
		f.noteElem(open, &elems[0], args[0])
	case !hash && n.Name == "[]=" && len(args) == 2:
		f.noteElem(open, &elems[0], args[1])
		if !seeded {
			elems[0] = append(elems[0], TNil{}) // a gap before the index reads nil (a literal's own elements say otherwise)
		}
	case hash && (n.Name == "[]=" || n.Name == "store") && len(args) == 2:
		f.noteElem(open, &elems[0], args[0])
		f.strKeyEvidence(elems[0])
		f.noteElem(open, &elems[1], args[1])
	}
}

// noteSlotElems records `h[k] << v`, `h[k].push(v)` and `(h[k] ||= []) << v` on an open Hash local as a value of
// the Hash: an Array of v. The list was stored empty (`h[k] = []`), which says nothing of what it holds, so the
// appends through the slot are the only evidence (decision 671).
func (f *fctx) noteSlotElems(n *parser.CallNode) bool {
	if f.pass != 1 || !slices.Contains([]string{"<<", "push", "append", "unshift", "prepend"}, n.Name) {
		return false
	}
	var recv parser.Node
	var key *parser.ArgumentsNode
	list := false // the slot is known to hold a list: `<<` is also String's, Integer's and Set's
	switch r := unparen(n.Receiver).(type) {
	case *parser.CallNode:
		if r.Name == "[]" && r.Block == nil && !r.IsSAFE_NAVIGATION() {
			recv, key = r.Receiver, r.Arguments
		}
	case *parser.IndexOrWriteNode:
		if an, ok := r.Value.(*parser.ArrayNode); ok && len(an.Elements) == 0 && r.Block == nil {
			recv, key, list = r.Receiver, r.Arguments, true
		}
	}
	lv, ok := recv.(*parser.LocalVariableReadNode)
	if !ok || key == nil || len(key.Arguments) != 1 {
		return false
	}
	info := f.localInfo(lv.Name)
	if info == nil || !info.open || !isClass(stripOpt(info.typ), "Hash") {
		return false
	}
	if vals := info.elems[1]; !list && (len(vals) == 0 || slices.ContainsFunc(vals, func(t Type) bool { return !isClass(t, "Array") })) {
		return false // nothing stored yet, or something that is no Array: what `<<` appends to is not known
	}
	args := callArgs(n)
	if len(args) == 0 || slices.ContainsFunc(args, isSplat) {
		return false
	}
	var ts []Type
	for _, a := range args {
		ts = append(ts, f.probeType(a, nil))
	}
	el := joinOrAny(ts)
	if el == nil || holdsAny(el) {
		return false
	}
	info.elems[1] = append(info.elems[1], TClass{C: f.c.classes["Array"], Args: []Type{el}})
	return false
}

// splicesArray is the arguments of `a[i, n] = v` or `a[range] = v`.
func (f *fctx) splicesArray(args []parser.Node) bool {
	return len(args) == 3 || len(args) == 2 && (isRangeNode(args[0]) || isClass(f.probeType(args[0], nil), "Range"))
}

// noteSplice records what `a[range] = v` or `a[i, n] = v` puts in an open Array: v's elements when it is an Array, else v.
func (f *fctx) noteSplice(open *bool, elems *[]Type, v parser.Node) {
	if lit, ok := v.(*parser.ArrayNode); ok && !slices.ContainsFunc(lit.Elements, isSplat) {
		f.noteElem(open, elems, lit.Elements...)
		return
	}
	for _, t := range spliced(f.probeType(v, nil)) {
		if !isUnknown(t) {
			*elems = append(*elems, t)
		}
	}
}

// noteIndexWrite records the key of `h[k] op= v` and `h[k] ||= v` on an open Hash as `h[k] = v` does (noteElems),
// and v of `||=` as a value: `counts[w] += 1` on `Hash.new(0)` is what types K (decision 344). An op-write's value
// reads h[k] itself, so it is no evidence for V.
func (f *fctx) noteIndexWrite(recv parser.Node, args *parser.ArgumentsNode, value parser.Node) {
	if args == nil || len(args.Arguments) != 1 {
		return
	}
	call := &parser.CallNode{Receiver: recv, Name: "[]=", Arguments: args}
	var t Type
	var open *bool
	var elems *[2][]Type
	switch r := recv.(type) {
	case *parser.LocalVariableReadNode:
		if info := f.localInfo(r.Name); f.pass == 1 && info != nil && info.open {
			t, open, elems = info.typ, &info.open, &info.elems
		}
	case *parser.InstanceVariableReadNode:
		if f.discover && f.owner != nil {
			if iv := f.c.findIvar(f.owner, r.Name); iv != nil && iv.open {
				t, open, elems = iv.Type, &iv.open, &iv.elems
			}
		}
	}
	if elems == nil || !isClass(stripOpt(t), "Hash") {
		return
	}
	f.noteElem(open, &elems[0], callArgs(call)[0])
	f.strKeyEvidence(elems[0])
	if value != nil {
		f.noteElem(open, &elems[1], value)
		if vs := elems[1]; len(vs) > 0 {
			f.overDefault(recv, vs[len(vs)-1])
		}
	}
}

// fullHashLit reports `h = { b: 1 }`, whose values `h[:b] += 1.5` widens (overDefault): exp, if nil, is the type they made.
func (f *fctx) fullHashLit(n *parser.LocalVariableWriteNode, exp *Type) bool {
	h, ok := n.Value.(*parser.HashNode)
	if !ok || len(h.Elements) == 0 || f.lenient() {
		return false
	}
	if *exp == nil {
		*exp = f.refined[f.localKey(n.Name)]
	}
	return true
}

// noteHashLit marks the local a fullHashLit was assigned to.
func (f *fctx) noteHashLit(name string, full bool) {
	if info := f.localInfo(name); full && f.pass == 1 && info != nil {
		info.hashLit = true
	}
}

// overDefault notes that the `Hash.new(default)` or Hash literal recv reads is given a value of type t, of another class than the
// default's (`h = Hash.new(0); h[:a] += 1.5`): its values are of either (decision 344). False for any other store. The
// run that notes it stores the value untyped, so that it goes on to the other stores.
func (f *fctx) overDefault(recv parser.Node, t Type) bool {
	hc, over := f.openDefault(recv)
	if over == nil || !overValues(hc, t) {
		return false
	}
	v := hc.Args[1]
	if *over != nil {
		v = *over
	}
	u := joinUnion(v, t)
	if !isUnion(u) {
		return false
	}
	*over = u
	return true
}

// boxOverDefault is n, `h[k] = v` or `h.store(k, v)`, with v untyped where overDefault notes it.
func (f *fctx) boxOverDefault(n *parser.CallNode) *parser.CallNode {
	args := callArgs(n)
	if n.Name != "[]=" && n.Name != "store" || n.Block != nil || len(args) != 2 || slices.ContainsFunc(args, isSplat) {
		return n
	}
	if _, over := f.openDefault(n.Receiver); over == nil || !f.overDefault(n.Receiver, f.probeType(args[1], nil)) {
		return n
	}
	c, a := *n, *n.Arguments
	a.Arguments = []parser.Node{args[0], &boxedNode{args[1]}}
	c.Arguments = &a
	return &c
}

// openDefault is the type of the user local or ivar recv reads, a Hash.new(default) or Hash literal whose values are typed, and where
// overDefault notes what else they are; nil for any other.
func (f *fctx) openDefault(recv parser.Node) (TClass, *Type) {
	var t Type
	var over *Type
	switch r := recv.(type) {
	case *parser.LocalVariableReadNode:
		if info := f.localInfo(r.Name); f.pass == 1 && info != nil && (info.open || info.hashLit) && !info.seeded {
			t, over = info.typ, &info.over
		}
	case *parser.InstanceVariableReadNode:
		if f.discover && f.owner != nil {
			if iv := f.c.findIvar(f.owner, r.Name); iv != nil && iv.open {
				t, over = iv.Type, &iv.over
			}
		}
	}
	hc, ok := stripOpt(t).(TClass)
	if !ok || hc.C.RubyName != "Hash" || len(hc.Args) != 2 || holdsAny(hc.Args[1]) || f.lenient() {
		return TClass{}, nil
	}
	return hc, over
}

// withValues is Hash type t with values of type v.
func withValues(t, v Type) Type {
	switch t := t.(type) {
	case TOpt:
		return optOf(withValues(t.Elem, v))
	case TClass:
		if len(t.Args) == 2 {
			return TClass{C: t.C, Args: []Type{t.Args[0], v}}
		}
	case TAny, TFunc, TNil, TStrBuf, TTuple, TUnion, TVar, TVoid:
	}
	return t
}

// localStored reports that the scope stores into the local Hash name.
func (f *fctx) localStored(name string) bool {
	return f.localCalled(name, "[]=", "store") || f.localTallied(name)
}

// localTallied reports an `xs.tally(name)` in the scope being compiled, which stores into the local.
func (f *fctx) localTallied(name string) bool {
	var body parser.Node = f.f.Root
	if f.m != nil && f.m.Node != nil {
		body = f.m.Node.Body
	}
	return walkNode(body, func(x parser.Node) (bool, bool) {
		c, ok := x.(*parser.CallNode)
		if !ok {
			return false, !opensScope(x)
		}
		if c.Name != "tally" || len(callArgs(c)) != 1 {
			return false, true
		}
		h, ok := callArgs(c)[0].(*parser.LocalVariableReadNode)
		return ok && h.Name == name, true
	})
}

// tallyInto is `xs.tally(h)` on a receiver of type rt, which stores each element of xs in h: evidence for a local's Hash
// literal, as `h[x] = 1` is, and a literal argument takes xs's elements as keys beside its own.
func (f *fctx) tallyInto(n *parser.CallNode, rt Type) *parser.CallNode {
	args := callArgs(n)
	if n.Name != "tally" || len(args) != 1 || n.Block != nil {
		return n
	}
	if tt, ok := rt.(TTuple); ok && len(tt.Elems) > 0 { // `[1, "a"]`
		rt = TClass{C: f.c.classes["Array"], Args: []Type{joinAllUnion(tt.Elems)}}
	}
	rc, ok := rt.(TClass)
	if !ok {
		return n
	}
	e := rc.C.lookup("tally")
	if e == nil || e.M.File == nil || !e.M.File.isPrelude() {
		return n
	}
	elem := subst(e.Env["E"], envOf(rc.C, rc.Args))
	if elem == nil || mentionsVar(elem) {
		return n
	}
	integer := TClass{C: f.c.classes["Integer"]}
	switch h := args[0].(type) {
	case *parser.LocalVariableReadNode:
		if info := f.localInfo(h.Name); f.pass == 1 && info != nil && info.open && info.seeded && isClass(stripOpt(info.typ), "Hash") {
			info.elems[0] = append(info.elems[0], elem)
			info.elems[1] = append(info.elems[1], integer)
		}
	case *parser.HashNode:
		ht, ok := f.probeType(h, nil).(TClass)
		if !ok || len(h.Elements) == 0 || len(ht.Args) != 2 || typeEq(ht.Args[0], elem) || isAny(ht.Args[0]) {
			return n
		}
		wide := TClass{C: ht.C, Args: []Type{joinUnion(ht.Args[0], elem), ht.Args[1]}}
		c := *n
		c.Arguments = &parser.ArgumentsNode{Location: h.Location, Arguments: []parser.Node{&exprNode{Node: h, e: f.genExpr(h, wide)}}}
		return &c
	}
	if h := f.toHashArg(args[0]); h != nil {
		c := *n
		c.Arguments = &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: []parser.Node{h}}
		return &c
	}
	return n
}

// toHashArg is `a.to_hash` for an argument a whose class is no Hash but has the conversion: a parameter `Hash[K, V]`
// has nothing else to learn its K and V from (#323). Nil for any other.
func (f *fctx) toHashArg(a parser.Node) parser.Node {
	t, ok := f.probeType(a, nil).(TClass)
	if !ok || !t.C.isStruct() || t.C.universal || t.C.isSubclassOf(f.c.classes["Hash"]) || f.resolve(t, "to_hash") == nil {
		return nil
	}
	return &parser.CallNode{Location: a.GetLocation(), Receiver: a, Name: "to_hash"}
}

// memoParam is the index of the block param an open literal argument binds: `each_with_object({}) { |x, acc| }` and
// `inject(Hash.new(0)) { |acc, x| }` (decision 344); -1 otherwise.
func memoParam(n *parser.CallNode) int {
	blk, ok := n.Block.(*parser.BlockNode)
	args := callArgs(n)
	if !ok || n.Receiver == nil || len(args) != 1 || !isEmptyLit(args[0]) {
		return -1
	}
	_ = blk
	switch n.Name {
	case "each_with_object":
		return 1
	case "inject", "reduce":
		return 0
	}
	return -1
}

// openMemo makes the memo block param of an open literal argument an open local in pass 1, typed by what the block
// puts in it as `acc = {}` would be, and remembers which argument it came from: pass 2 passes that literal its
// refined type (openArgType).
func (f *fctx) openMemo(n *parser.CallNode, names blockParams) {
	i := memoParam(n)
	if i < 0 || i >= len(names) || names[i].Sub != nil || f.openArgs == nil {
		return
	}
	key := f.localKey(names[i].Name)
	f.openArgs[callArgs(n)[0].GetLocation().StartOffset] = key
	if info := f.locals[key]; f.pass == 1 && info != nil {
		info.open = true
	}
}

// openArgType is the refined type of an open literal passed as a memo (openMemo), or nil.
func (f *fctx) openArgType(n parser.Node) Type {
	if f.openArgs == nil {
		return nil
	}
	k, ok := f.openArgs[n.GetLocation().StartOffset]
	if !ok {
		return nil
	}
	return f.refined[k]
}

func (f *fctx) noteElem(open *bool, elems *[]Type, args ...parser.Node) {
	for _, a := range args {
		if _, ok := a.(*parser.SplatNode); ok {
			*open = false
			return
		}
		t := f.probeType(a, nil)
		*elems = append(*elems, t)
	}
}

// noteConv records a conversion site for analyze.
func (f *fctx) noteConv(n parser.Node, x ast.Expr) ast.Expr {
	if n == nil { // an adapter's own conversion (procArityAdapter): no source site to record
		return x
	}
	if f.pass == 1 && f.convs != nil {
		f.convs[n.GetLocation().StartOffset] = true
	}
	if f.pass == 2 && f.c.convs != nil && (f.storing > 0 || !f.lenient()) && !f.openStore.takes(n) {
		// keyed by what it converts to as well: the untyped baseline's rbAs[*Hash[any, any]] at a site is not the typing's
		// rbAs[*Hash[Symbol, Boolean]] there, which can fail on the Hash's contents (decision 444)
		target, _, _ := strings.Cut(goRender(x), "(")
		f.c.convs[fmt.Sprintf("%s:%d:%s", f.f.Name, n.GetLocation().StartOffset, target)] = true
	}
	return x
}

// selfCallingProc is `x = lambda { ... x ... }` (or proc, or ->): a literal block reading the local it is assigned to.
func selfCallingProc(n *parser.LocalVariableWriteNode) bool {
	var body parser.Node
	switch v := n.Value.(type) {
	case *parser.LambdaNode:
		body = v.Body
	case *parser.CallNode:
		if blk, ok := v.Block.(*parser.BlockNode); ok && v.Receiver == nil && (v.Name == "lambda" || v.Name == "proc") {
			body = blk.Body
		}
	}
	return body != nil && anyNode(body, func(x parser.Node) bool {
		r, ok := x.(*parser.LocalVariableReadNode)
		return ok && r.Name == n.Name && r.Depth > 0
	})
}

// selfProcDecl declares, untyped, a gem's local assigned a literal block that reads it (kramdown's `append_text =
// lambda do |child| ... append_text.call(c) ... end`): Go must declare it first, and its call then goes through the
// Proc dispatcher (decision 330). exp otherwise.
func (f *fctx) selfProcDecl(n *parser.LocalVariableWriteNode, ann, exp Type) Type {
	if exp != nil || ann != nil || !f.lenient() || !selfCallingProc(n) {
		return exp
	}
	f.assignLocal(n, n.Name, expr{x: leaf("nil"), typ: TNil{}}, TAny{})
	return TAny{}
}

// noteAliasSrc records a gem's `prev = @nodelist.last` when it is prev's only assignment in the method: a String
// edit of prev (`prev.rstrip!`) is MRI's edit of that slot's object, so it writes the slot back too (decision 331).
func (f *fctx) noteAliasSrc(n *parser.LocalVariableWriteNode) {
	call, ok := n.Value.(*parser.CallNode)
	if !ok || !f.lenient() || f.m == nil || f.m.Node == nil {
		return
	}
	if _, ok := f.elementTarget(call); !ok {
		return
	}
	writes := 0
	anyNode(f.m.Node, func(x parser.Node) bool {
		if writtenLocal(x) == n.Name {
			writes++
			if _, plain := x.(*parser.LocalVariableWriteNode); !plain {
				writes++
			}
		}
		return false
	})
	if writes != 1 {
		return
	}
	if f.aliasSrc == nil {
		f.aliasSrc = map[localKey]*parser.CallNode{}
	}
	f.aliasSrc[f.localKey(n.Name)] = call
}

func isArrayNode(n parser.Node) bool { _, ok := n.(*parser.ArrayNode); return ok }
