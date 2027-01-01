package compiler

import (
	"fmt"
	"maps"
	"math"
	"os"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Go converts an Integer literal to a Float silently, and decision 20 lets it where a Float is expected. Where that Float
// is only what a container's own values made of its type variable (`[1.5].push(1)`), MRI stores the Integer: the
// container takes the type that holds both, or the store warns (decision 652).

// floatStores are the core mutators that store what they are given, by receiver class.
var floatStores = map[string]map[string]bool{
	"Array": setOf("<<", "push", "append", "unshift", "prepend", "insert", "[]=", "concat", "replace", "fill", "map!", "collect!"),
	"Set":   setOf("<<", "add", "add?", "merge", "replace", "map!", "collect!"),
	"Hash":  setOf("[]=", "store", "merge!", "update", "replace", "transform_values!", "default="),
}

// floatResults are the core methods whose answer is a new collection of the receiver's values and the ones given: the
// receiver's copy of the wider type answers them.
var floatResults = map[string]map[string]bool{
	"Array": setOf("union"),
	"Set":   setOf("|", "+", "^", "union"),
	"Hash":  setOf("merge", "fetch_values"),
}

// newCollections are core methods that answer a new Array, Hash or Set nothing else holds.
var newCollections = setOf("new", "[]", "+", "-", "*", "|", "&", "^", "dup", "clone", "map", "collect", "flat_map", "select", "filter", "reject", "sort", "sort_by",
	"reverse", "rotate", "uniq", "compact", "flatten", "take", "drop", "merge", "to_a", "to_set", "to_h", "transform_values", "union", "Array", "split", "keys", "values", "scan", "chars", "lines")

// selfAnswers are the mutators whose value is their receiver.
var selfAnswers = setOf("<<", "push", "append", "unshift", "prepend", "insert", "concat", "replace", "fill", "map!", "collect!", "add", "merge", "merge!", "update", "clear")

// holdsFloat reports a Float anywhere in t.
func holdsFloat(t Type) bool {
	switch t := t.(type) {
	case TClass:
		return t.C != nil && (t.C.RubyName == "Float" || slices.ContainsFunc(t.Args, holdsFloat))
	case TOpt:
		return holdsFloat(t.Elem)
	case TUnion:
		return slices.ContainsFunc(t.Members, holdsFloat)
	case TTuple:
		return slices.ContainsFunc(t.Elems, holdsFloat)
	case TAny, TFunc, TNil, TStrBuf, TVar, TVoid:
	}
	return false
}

// takesInt is t with Float | Integer wherever t has a Float and v, a value stored there, an Integer; t itself where v
// has none.
func takesInt(t, v Type) Type { //nolint:gocognit // one case per kind of type
	if t == nil || v == nil || isAny(t) || isAny(v) || isUnknown(v) {
		return t
	}
	if o, ok := t.(TOpt); ok {
		return optOf(takesInt(o.Elem, stripOpt(v)))
	}
	v = stripOpt(v)
	if u, ok := v.(TUnion); ok {
		for _, m := range u.Members {
			t = takesInt(t, m)
		}
		return t
	}
	switch tt := t.(type) {
	case TUnion:
		if isClass(v, "Integer") && slices.ContainsFunc(tt.Members, func(m Type) bool { return isClass(m, "Float") }) && !slices.ContainsFunc(tt.Members, func(m Type) bool { return isClass(m, "Integer") }) {
			return unionOf(t, v)
		}
	case TTuple:
		if vt, ok := v.(TTuple); ok && len(vt.Elems) == len(tt.Elems) {
			out := slices.Clone(tt.Elems)
			for i := range out {
				out[i] = takesInt(out[i], vt.Elems[i])
			}
			return TTuple{Elems: out, Vals: tt.Vals}
		}
	case TClass:
		if tt.C.RubyName == "Float" {
			if isClass(v, "Integer") {
				return unionOf(t, v)
			}
			return t
		}
		if len(tt.Args) == 0 {
			return t
		}
		args := slices.Clone(tt.Args)
		switch vt := v.(type) {
		case TTuple:
			if tt.C.RubyName != "Array" {
				return t
			}
			for _, el := range vt.Elems {
				args[0] = takesInt(args[0], el)
			}
		case TClass:
			if vt.C != tt.C || len(vt.Args) != len(args) {
				return t
			}
			for i := range args {
				args[i] = takesInt(args[i], vt.Args[i])
			}
		case TAny, TFunc, TNil, TOpt, TStrBuf, TUnion, TVar, TVoid:
		}
		return TClass{C: tt.C, Args: args}
	case TAny, TFunc, TNil, TOpt, TStrBuf, TVar, TVoid:
	}
	return t
}

// floatStore is what a call of name stores in a container of class rc, by type parameter. argT is an argument's own type
// and blockT the block's value.
func floatStore(rc TClass, name string, args []parser.Node, splices func([]parser.Node) bool, argT func(parser.Node) Type, blockT func() Type) [2][]Type { //nolint:cyclop // one case per method
	var out [2][]Type
	elems := func(a parser.Node) {
		if s, ok := a.(*parser.SplatNode); ok {
			a = s.Expression
		}
		switch t := stripOpt(argT(a)).(type) {
		case TTuple:
			out[0] = append(out[0], t.Elems...)
		case TClass:
			if (t.C.RubyName == "Array" || t.C.RubyName == "Set" || t.C.RubyName == "Range") && len(t.Args) == 1 {
				out[0] = append(out[0], t.Args[0])
			}
			if t.C.RubyName == "Hash" && rc.C.RubyName == "Hash" && len(t.Args) == 2 {
				out[0], out[1] = append(out[0], t.Args[0]), append(out[1], t.Args[1])
			}
		case TAny, TFunc, TNil, TOpt, TStrBuf, TUnion, TVar, TVoid:
		}
	}
	values := func(as []parser.Node) {
		for _, a := range as {
			if isSplat(a) {
				elems(a)
			} else {
				out[0] = append(out[0], argT(a))
			}
		}
	}
	hash := rc.C.RubyName == "Hash"
	switch name {
	case "<<", "push", "append", "unshift", "prepend", "add", "add?":
		values(args)
	case "insert":
		values(args[min(1, len(args)):])
	case "[]=", "store":
		switch {
		case len(args) < 2 || slices.ContainsFunc(args, isSplat):
		case hash:
			out[0], out[1] = append(out[0], argT(args[0])), append(out[1], argT(args[1]))
		case splices(args):
			elems(args[len(args)-1])
			if t := stripOpt(argT(args[len(args)-1])); !isClass(t, "Array") {
				out[0] = append(out[0], t)
			}
		default:
			out[0] = append(out[0], argT(args[1]))
		}
	case "default=":
		if len(args) == 1 {
			out[1] = append(out[1], argT(args[0]))
		}
	case "fill":
		if t := blockT(); t != nil {
			out[0] = append(out[0], t)
		} else if len(args) > 0 {
			values(args[:1])
		}
	case "map!", "collect!":
		out[0] = append(out[0], blockT())
	case "transform_values!", "fetch_values":
		out[1] = append(out[1], blockT())
	case "fetch":
		i := 0
		if hash {
			i = 1
		}
		if t := blockT(); t != nil {
			out[i] = append(out[i], t)
		} else if len(args) == 2 {
			out[i] = append(out[i], argT(args[1]))
		}
	default: // concat, replace, merge, update, |, +, ^, union: a collection's own values
		for _, a := range args {
			elems(a)
		}
		if hash {
			out[1] = append(out[1], blockT())
		}
	}
	return out
}

// widerForInt is rc with Float | Integer where the call stores an Integer in a Float.
func widerForInt(rc TClass, stored [2][]Type) (TClass, bool) {
	args := slices.Clone(rc.Args)
	for i := range args {
		for _, v := range stored[i] {
			args[i] = takesInt(args[i], v)
		}
	}
	return TClass{C: rc.C, Args: args}, !slices.EqualFunc(args, rc.Args, typeEq)
}

// floatContainer is t as a core Array, Hash or Set that holds Floats and whose class names name in table.
func floatContainer(t Type, name string, tables ...map[string]map[string]bool) (TClass, bool) {
	rc, ok := stripOpt(t).(TClass)
	if !ok || len(rc.Args) == 0 || len(rc.Args) > 2 || !slices.ContainsFunc(rc.Args, holdsFloat) {
		return TClass{}, false
	}
	return rc, slices.ContainsFunc(tables, func(tb map[string]map[string]bool) bool { return tb[rc.C.RubyName][name] })
}

// intInFloats is the type a container of type t needs for what n stores in it, where that is an Integer and t has only
// a Float for it.
func (f *fctx) intInFloats(n *parser.CallNode, t Type, tables ...map[string]map[string]bool) (TClass, bool) {
	rc, ok := floatContainer(t, n.Name, tables...)
	if !ok || f.f == nil || f.f.isPrelude() || f.lenient() {
		return TClass{}, false
	}
	if e := rc.C.lookup(n.Name); e == nil || e.M.File == nil || !e.M.File.isPrelude() { // the program's own method
		return TClass{}, false
	}
	return widerForInt(rc, floatStore(rc, n.Name, callArgs(n), f.splicesArray, f.ownType, func() Type { return f.blockValue(n, rc) }))
}

// ownType is a's type with nothing expected of it; nil when it does not compile so.
func (f *fctx) ownType(a parser.Node) Type {
	var t Type
	if f.attempt(func() { t = f.probeType(a, nil) }) != nil {
		return nil
	}
	return t
}

// blockYields are the types of what a storing call of name yields its block, nil for one that takes none.
func blockYields(rc TClass, name string, integer Type) []Type {
	hash := rc.C.RubyName == "Hash"
	switch name {
	case "map!", "collect!":
		return []Type{rc.Args[0]}
	case "transform_values!":
		return []Type{rc.Args[1]}
	case "fetch", "fetch_values":
		if hash {
			return []Type{rc.Args[0]}
		}
		return []Type{integer}
	case "fill":
		return []Type{integer}
	case "merge", "merge!", "update":
		if hash {
			return []Type{rc.Args[0], rc.Args[1], rc.Args[1]}
		}
	}
	return nil
}

// blockValue is the type of what the literal block of a storing call answers with nothing expected of it.
func (f *fctx) blockValue(n *parser.CallNode, rc TClass) Type {
	if _, ok := n.Block.(*parser.BlockNode); !ok {
		return nil
	}
	yields := blockYields(rc, n.Name, f.cls("Integer"))
	if yields == nil {
		return nil
	}
	env := map[string]Type{}
	if f.attempt(func() {
		f.probe(func() { f.genClosure(n, n.Block, &BlockSig{Params: yields, Ret: TVar{Name: "X"}}, env) })
	}) != nil {
		return nil
	}
	return env["X"]
}

// freshContainer reports an expression whose value nothing else holds: a literal, or a core method's new collection.
func (f *fctx) freshContainer(n parser.Node) bool {
	switch v := n.(type) {
	case *parser.ArrayNode, *parser.HashNode:
		return true
	case *parser.ParenthesesNode:
		s := soleStmt(v.Body)
		return s != nil && f.freshContainer(s)
	case *parser.CallNode:
		if v.Name == "new" || v.Name == "[]" {
			return isTopConst(v.Receiver, "Array") || isTopConst(v.Receiver, "Hash") || isTopConst(v.Receiver, "Set")
		}
		if v.Receiver == nil {
			return false
		}
		if selfAnswers[v.Name] && f.freshContainer(v.Receiver) {
			return true
		}
		if !newCollections[v.Name] {
			return false
		}
		e := f.resolve(stripOpt(f.ownType(v.Receiver)), v.Name)
		return e != nil && e.M.File != nil && e.M.File.isPrelude()
	}
	return false
}

// genFresh is n, a fresh container, as a value of type t.
func (f *fctx) genFresh(n parser.Node, t Type) expr {
	return f.freshAs(n, f.genExpr(n, t), t)
}

// freshAs is e, a container nothing else holds, as type t: a converted copy detaches it from nothing, so it is not a
// conversion that speaks against a typing (noteConv).
func (f *fctx) freshAs(n parser.Node, e expr, t Type) expr {
	if typeEq(e.typ, t) {
		return e
	}
	mine, prog := f.convs, f.c.convs
	f.convs, f.c.convs = nil, nil
	defer func() { f.convs, f.c.convs = mine, prog }()
	return withNode(f.coerce(n, e, t), t)
}

// storeReceiver is n's receiver, with the type an Integer that n stores among Floats needs.
func (f *fctx) storeReceiver(n *parser.CallNode, expected Type) expr {
	if recv, ok := f.flattenRecv(n); ok {
		return recv
	}
	if recv, ok := f.freshReceiver(n, expected); ok {
		return recv
	}
	return f.floatStoreRecv(n, f.pinLooseRecv(n, f.valueOf(f.genExpr(n.Receiver, nil)), callArgs(n)), expected)
}

// freshReceiver is the receiver of a call that stores an Integer in a fresh container of Floats (`[1.5].push(1)`),
// built with the type that holds both.
func (f *fctx) freshReceiver(n *parser.CallNode, expected Type) (expr, bool) {
	if f.c.noFloatWiden || floatsWanted(n, expected) || f.f == nil || f.f.isPrelude() || f.lenient() ||
		!floatStores["Array"][n.Name] && !floatStores["Set"][n.Name] && !floatStores["Hash"][n.Name] || !f.freshContainer(n.Receiver) {
		return expr{}, false
	}
	t := f.ownType(n.Receiver)
	w, ok := f.intInFloats(n, t, floatStores)
	if !ok {
		return expr{}, false
	}
	f.c.noteFloatWiden()
	return f.genFresh(n.Receiver, w), true
}

// floatStoreRecv is recv, about to take n: a copy of the wider type where n answers a new collection (`s | [1]`); where
// n stores an Integer in a container of Floats, the variable that holds the container is noted to need the wider type,
// or the store warns.
func (f *fctx) floatStoreRecv(n *parser.CallNode, recv expr, expected Type) expr {
	if floatsWanted(n, expected) && f.freshContainer(n.Receiver) {
		return recv
	}
	if w, ok := f.intInFloats(n, recv.typ, floatResults); ok && !f.c.noFloatWiden && !isOpt(recv.typ) {
		f.c.noteFloatWiden()
		return f.freshAs(n, recv, w)
	}
	t := recv.typ
	if lv, ok := n.Receiver.(*parser.LocalVariableReadNode); ok && f.pass == 1 && isNil(t) { // `g = nil; g = [1.5] if x; g << 1`: pass 1 reads the nil
		if info := f.localInfo(lv.Name); info != nil && info.typ != nil {
			t = info.typ
		}
	}
	members := []Type{t}
	if u, ok := stripOpt(t).(TUnion); ok { // `a = [[1.5]]; a << [2]; a[0] << 1`
		members = u.Members
	}
	for _, m := range members {
		if w, ok := f.intInFloats(n, m, floatStores, floatResults); ok {
			f.storeWider(n, n.Receiver, w)
			break
		}
	}
	return recv
}

// storeWider asks for type w of the variable recv reads, or warns that the Integer n stores is kept as a Float.
func (f *fctx) storeWider(n, recv parser.Node, w Type) {
	if f.c.noFloatWiden || !f.widenHolder(recv, w) {
		if f.floatDeclared(recv) {
			return
		}
		f.warn(n, "an Integer is stored as a Float here, where Ruby keeps the Integer: the container holds Floats (write it as a Float, 1.0 for 1, or annotate the container; decision 652)")
	}
}

// widenHolder notes, in the passes that type it, that the unannotated local or ivar whose value n reads (itself, or an
// element of it) needs type w there; false where nothing can take it.
func (f *fctx) widenHolder(n parser.Node, w Type) bool {
	switch v := n.(type) {
	case *parser.ParenthesesNode:
		s := soleStmt(v.Body)
		return s != nil && f.widenHolder(s, w)
	case *parser.LocalVariableReadNode:
		return f.widenLocal(v.Name, w)
	case *parser.InstanceVariableReadNode:
		return f.widenIvar(v.Name, w)
	case *parser.CallNode:
		if v.Receiver == nil || isSelf(v.Receiver) {
			if e := f.resolve(f.selfType, v.Name); e != nil && e.M.Kind == kindAttrReader {
				return f.widenIvar(e.M.Attr, w)
			}
			return false
		}
		if selfAnswers[v.Name] {
			return f.widenHolder(v.Receiver, w)
		}
		args := callArgs(v)
		indexed := len(args) == 1 && (v.Name == "[]" || v.Name == "fetch")
		if v.Block != nil || !indexed && (len(args) > 0 || v.Name != "first" && v.Name != "last") {
			return false
		}
		rc, ok := stripOpt(f.ownType(v.Receiver)).(TClass)
		if !ok || rc.C.RubyName != "Array" && rc.C.RubyName != "Hash" || len(rc.Args) == 0 || len(args) == 1 && rc.C.RubyName == "Array" && f.splicesArray(args) {
			return false
		}
		outer := slices.Clone(rc.Args)
		last := len(outer) - 1
		if isOpt(outer[last]) {
			w = optOf(w)
		}
		outer[last] = w
		return f.widenHolder(v.Receiver, TClass{C: rc.C, Args: outer})
	}
	return false
}

// widenLocal notes that local name needs type w (emptyRefinements types it so), and so does what it is another name of.
func (f *fctx) widenLocal(name string, w Type) bool {
	info := f.localInfo(name)
	if f.pass != 1 || info == nil || info.annotated || info.param || info.noHoist || f.isParam(name) {
		return false
	}
	if info.wide != nil {
		if w = takesInt(w, intsOf(info.wide, w)); typeEq(w, info.wide) {
			return true
		}
	}
	info.wide = w
	for _, src := range info.aliasOf {
		t := w
		if src.elem {
			wc, ok := stripOpt(w).(TClass)
			if !ok || len(wc.Args) == 0 {
				continue
			}
			t = stripOpt(wc.Args[len(wc.Args)-1])
			if have, ok := stripOpt(f.ownType(src.node)).(TClass); !ok || classOf(t) != have.C {
				continue
			}
		}
		f.widenHolder(src.node, t)
	}
	return true
}

// intsOf is a when it is another typing of b's container, so that takesInt joins the two.
func intsOf(a, b Type) Type {
	ac, ok1 := stripOpt(a).(TClass)
	bc, ok2 := stripOpt(b).(TClass)
	if ok1 && ok2 && ac.C == bc.C {
		return ac
	}
	return nil
}

// widenIvar notes that the unannotated ivar name needs type w (widenFloatIvars types it so).
func (f *fctx) widenIvar(name string, w Type) bool {
	if !f.discover || f.owner == nil {
		return false
	}
	iv := f.c.findIvar(f.owner, name)
	if iv == nil || !iv.joins && !iv.open {
		return false
	}
	if iv.wide != nil {
		w = takesInt(w, intsOf(iv.wide, w))
	}
	iv.wide = w
	return true
}

// floatDeclared reports a container whose own annotation says Float: the program asked for the conversion.
func (f *fctx) floatDeclared(n parser.Node) bool {
	switch v := n.(type) {
	case *parser.ParenthesesNode:
		s := soleStmt(v.Body)
		return s != nil && f.floatDeclared(s)
	case *parser.LocalVariableReadNode:
		if f.isParam(v.Name) {
			return f.m != nil && slices.ContainsFunc(f.m.Params, func(p Param) bool { return p.Name == v.Name && p.Pending == "" })
		}
		info := f.localInfo(v.Name)
		return info != nil && info.annotated
	case *parser.InstanceVariableReadNode:
		iv := f.c.findIvar(f.owner, v.Name)
		return iv != nil && !iv.joins && !iv.open
	case *parser.CallNode:
		if v.Receiver == nil || isSelf(v.Receiver) {
			if e := f.resolve(f.selfType, v.Name); e != nil {
				if e.M.Kind == kindAttrReader {
					return f.floatDeclared(&parser.InstanceVariableReadNode{Name: e.M.Attr, Location: v.Location})
				}
				return e.M.declared
			}
			return false
		}
		e := f.resolve(stripOpt(f.ownType(v.Receiver)), v.Name)
		if e == nil {
			return false
		}
		if e.M.File != nil && !e.M.File.isPrelude() {
			return e.M.declared
		}
		return f.floatDeclared(v.Receiver)
	}
	return false
}

// localWide is li's type once the Integers stored in its Floats keep their class, nil when there are none.
func (li *localInfo) localWide() Type {
	if li.wide == nil {
		return nil
	}
	if isOpt(li.typ) {
		return optOf(li.wide)
	}
	return li.wide
}

// noteFloatWiden records that this compile typed a container Float | Integer (options.floatWidened).
func (c *Compiler) noteFloatWiden() {
	if c.floatWidened != nil {
		*c.floatWidened = true
	}
}

// untypedFloats is container type t with untyped wherever it holds Float | Integer.
func untypedFloats(t Type) Type {
	switch t := t.(type) {
	case TOpt:
		return optOf(untypedFloats(t.Elem))
	case TUnion:
		if slices.ContainsFunc(t.Members, func(m Type) bool { return isClass(m, "Float") }) {
			return TAny{}
		}
	case TClass:
		args := slices.Clone(t.Args)
		for i := range args {
			args[i] = untypedFloats(args[i])
		}
		return TClass{C: t.C, Args: args}
	case TAny, TFunc, TNil, TStrBuf, TTuple, TVar, TVoid:
	}
	return t
}

// wideLocal is what a write of a local typed Float | Integer by its stores (decision 652) expects, exp for any other.
func (f *fctx) wideLocal(n *parser.LocalVariableWriteNode, ann, exp Type) Type {
	r := f.refined[f.localKey(n.Name)]
	if ann != nil || r == nil || exp != nil || !f.wideRefined[f.localKey(n.Name)] {
		return exp
	}
	return r
}

// wideValue is val, about to be written to such a local, as the local's type: converted where nothing else holds it. One
// something else holds converts too, a copy that rejects the typing (noteConv).
func (f *fctx) wideValue(n parser.Node, name string, val expr) expr {
	r := stripOpt(f.refined[f.localKey(name)])
	if r == nil || typeEq(stripOpt(val.typ), r) || isOpt(val.typ) || classOf(val.typ) == nil || classOf(val.typ) != classOf(r) {
		return val
	}
	var from parser.Node
	switch w := n.(type) {
	case *parser.LocalVariableWriteNode:
		from = w.Value
	case *parser.LocalVariableOrWriteNode:
		from = w.Value
	case *parser.LocalVariableAndWriteNode:
		from = w.Value
	case *parser.LocalVariableOperatorWriteNode: // `a += [1]`: a new collection
		return f.freshAs(n, val, r)
	}
	if from != nil && f.freshContainer(from) {
		return f.freshAs(n, val, r)
	}
	return withNode(f.coerce(n, val, r), r)
}

// noteAliasOf records what n's value reads when that is a variable or an element: another name of one container.
func (f *fctx) noteAliasOf(n *parser.LocalVariableWriteNode) {
	info := f.localInfo(n.Name)
	if f.pass == 1 && info != nil {
		f.noteFoldedLit(n, info)
	}
	if f.pass != 1 || info == nil || !holdsFloat(info.typ) {
		return
	}
	note := func(v parser.Node, elem bool) {
		switch r := unparen(v).(type) {
		case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.CallNode:
			info.aliasOf = append(info.aliasOf, aliasSrc{r, elem})
		case *parser.LocalVariableWriteNode: // `a = b = [1.5]`
			info.aliasOf = append(info.aliasOf, aliasSrc{&parser.LocalVariableReadNode{Name: r.Name, Depth: r.Depth, Location: r.Location}, elem})
		}
	}
	switch v := unparen(n.Value).(type) {
	case *parser.ArrayNode:
		for _, el := range v.Elements {
			note(el, true)
		}
	case *parser.HashNode:
		for _, el := range v.Elements {
			if a, ok := el.(*parser.AssocNode); ok {
				note(a.Value, true)
			}
		}
	default:
		note(v, false)
	}
}

// aliasSrc is what a local's write reads: the container itself, or with elem one of its elements.
type aliasSrc struct {
	node parser.Node
	elem bool
}

// holdsMixed reports a union with Float in container type t.
func holdsMixed(t Type) bool {
	c, ok := stripOpt(t).(TClass)
	return ok && slices.ContainsFunc(c.Args, func(a Type) bool {
		u, ok := stripOpt(a).(TUnion)
		return ok && slices.ContainsFunc(u.Members, func(m Type) bool { return isClass(m, "Float") }) || holdsMixed(a)
	})
}

// freshMixed is e, n's value, as to where to is a container of Float | Integer and n a fresh one of another part
// (`f(Set[1.5])` into a parameter whose method adds an Integer).
func (f *fctx) freshMixed(n parser.Node, e expr, to Type) expr {
	to = stripOpt(to)
	if e.typ == nil || !holdsMixed(to) || classOf(e.typ) != classOf(to) || typeEq(e.typ, to) || f.lenient() || f.f == nil || f.f.isPrelude() || holdsAny(e.typ) || !f.freshContainer(n) {
		return e
	}
	return f.freshAs(n, e, to)
}

// mixedIvarValue is freshMixed for the value of an unannotated ivar's write.
func (f *fctx) mixedIvarValue(n *parser.InstanceVariableWriteNode, written expr, ann, exp Type) expr {
	if ann != nil {
		return written
	}
	if iv := f.c.findIvar(f.owner, n.Name); iv != nil && iv.held != nil && typeEq(stripOpt(iv.Type), iv.held) && classOf(written.typ) == classOf(iv.held) && !typeEq(written.typ, iv.held) && !isOpt(written.typ) && f.freshContainer(n.Value) {
		return f.freshAs(n, written, iv.held)
	}
	if exp == nil {
		return written
	}
	return f.freshMixed(n.Value, written, exp)
}

// widenFloatIvars gives each user ivar whose methods store Integers among its Floats the type that holds both, where
// the classes that see it still compile (as refineIvars, whose salvage this is).
func (c *Compiler) widenFloatIvars() {
	if c.noFloatWiden {
		return
	}
	var cands []*Ivar
	typed, orig := map[*Ivar]Type{}, map[*Ivar]Type{}
	collect := func() bool {
		more := false
		for _, cls := range c.classList {
			for _, name := range slices.Sorted(maps.Keys(cls.Ivars)) {
				iv := cls.Ivars[name]
				if iv.wide == nil && iv.held == nil || iv.Type == nil {
					continue
				}
				t := takesInt(iv.Type, iv.wide)
				if iv.held != nil {
					t = iv.held
				}
				if typeEq(t, iv.Type) {
					continue
				}
				if orig[iv] == nil {
					cands, orig[iv] = append(cands, iv), iv.Type
				}
				typed[iv], iv.Type, more = t, t, true
			}
		}
		return more
	}
	for range 4 { // a widened container's elements widen what they are stored in
		if !collect() {
			break
		}
		c.discoverIvars()
	}
	if len(cands) == 0 {
		return
	}
	setIvarTypes(cands, orig, typed, nil)
	base, _ := c.dryRunIvarUsers(cands)
	ok := salvage(cands, func(set map[*Ivar]bool) bool {
		setIvarTypes(cands, orig, typed, set)
		convs, err := c.dryRunIvarUsers(cands)
		if c.env.InferDebug {
			fmt.Fprintf(os.Stderr, "rugaroo: Float | Integer ivars, %d of %d: %v\n", len(set), len(cands), err)
		}
		if err != nil {
			return false
		}
		for k := range convs {
			if !base[k] {
				return false
			}
		}
		return true
	})
	if !ok {
		setIvarTypes(cands, orig, typed, nil)
	}
	c.noteFloatWiden()
}

// intForFloatKey reports an Integer looked up among the Float keys of a Hash or the Floats of a Set: `Set[1.0]` does not
// include 1, whose hash is another.
func (f *fctx) intForFloatKey(m *Method, recvT Type, args []parser.Node, arg Type) bool {
	if len(args) != 1 || len(m.Params) != 1 || !isClass(arg, "Integer") && !isKindOf(arg, "String") || m.Owner == nil || m.Owner.RubyName != "Hash" && m.Owner.RubyName != "Set" {
		return false
	}
	key := stripOpt(subst(m.Params[0].Type, receiverEnv(f.resolve(recvT, m.Name), expr{typ: recvT})))
	if isClass(arg, "Integer") {
		return isClass(key, "Float")
	}
	return isKindOf(key, "String") && classOf(key) != classOf(arg) // `h["k"]` of a Hash whose keys are a String subclass's objects, eql? to it
}

// isKindOf reports a class that is, or inherits from, core class name.
func isKindOf(t Type, name string) bool {
	c, ok := t.(TClass)
	for k := c.C; ok && k != nil; k = k.Super {
		if k.RubyName == name {
			return true
		}
	}
	return false
}

// floatKeyReads are the Hash reads that take their keys as K.
var floatKeyReads = setOf("fetch", "dig", "values_at", "fetch_values", "slice", "except", "assoc")

// keyArgs is how many of the call's first arguments are keys.
func keyArgs(name string) int {
	if name == "fetch" || name == "dig" {
		return 1
	}
	return math.MaxInt
}

// mixedFetch is `h.fetch(k, 0)` of a container of Floats, whose answer is a value or that Integer; one a Float is expected
// of stays a Float.
func (f *fctx) mixedFetch(n parser.Node, m *Method, recv expr, args []parser.Node, block parser.Node) (expr, bool) {
	rc, ok := recv.typ.(TClass)
	if ok && floatKeyReads[m.Name] && rc.C.RubyName == "Hash" && len(rc.Args) == 2 && isClass(rc.Args[0], "Float") && !f.lenient() && !f.f.isPrelude() && slices.ContainsFunc(args[:min(len(args), keyArgs(m.Name))], func(a parser.Node) bool { return isClass(f.ownType(a), "Integer") }) {
		f.warn(n, "an Integer key is looked up as a Float here, where Ruby finds no Float key for it: 1 is not 1.0 (decision 652)")
	}
	if m.Name != "fetch" || !ok || n == f.retHintNode && isClass(stripOpt(f.retHint), "Float") || slices.ContainsFunc(args, isSplat) || len(args) != 1 && (len(args) != 2 || block != nil) {
		return expr{}, false
	}
	if _, lit := block.(*parser.BlockNode); block != nil && !lit || block == nil && len(args) == 1 {
		return expr{}, false
	}
	c := &parser.CallNode{Location: n.GetLocation(), Name: "fetch", Arguments: &parser.ArgumentsNode{Location: n.GetLocation(), Arguments: args}, Block: block}
	w, ok := f.intInFloats(c, rc, map[string]map[string]bool{"Array": {"fetch": true}, "Hash": {"fetch": true}})
	elem := len(rc.Args) - 1
	if !ok || !isUnion(w.Args[elem]) {
		return expr{}, false
	}
	if f.c.noFloatWiden {
		f.warn(n, "fetch answers its Integer default as a Float here, where Ruby keeps the Integer: the container holds Floats (write it as a Float, 1.0 for 1; decision 652)")
		return expr{}, false
	}
	name := "__or_fetch"
	if block != nil {
		name = "__or_fetch_block"
	}
	f.c.noteFloatWiden()
	out := f.callEntry(n, rc.C.lookup(name), recv, args, block)
	out.typ = w.Args[elem]
	return out, true
}

// floatWiden is intInFloats in the type graph: what n's receiver holds once n stored an Integer among its Floats, or the
// type of the new collection n answers. The variable that holds the receiver takes it too.
func (g *typeGraph) floatWiden(m *Method, n *parser.CallNode, rc TClass, args []Type, e *entry) (TClass, bool) {
	fetch := n.Name == "fetch"
	if _, ok := floatContainer(rc, n.Name, floatStores, floatResults); !ok && (!fetch || rc.C.RubyName != "Array" && rc.C.RubyName != "Hash" || !slices.ContainsFunc(rc.Args, holdsFloat)) ||
		g.c.noFloatWiden || !g.userCode(m) || e.M.File == nil || !e.M.File.isPrelude() || !complete(rc) || holdsUnknown(rc) {
		return TClass{}, false
	}
	ca := callArgs(n)
	argT := func(a parser.Node) Type {
		if i := slices.Index(ca, a); i >= 0 && len(args) == len(ca) && !isSplat(a) {
			return args[i]
		}
		return g.eval(m, a)
	}
	splices := func(as []parser.Node) bool {
		return len(as) == 3 || len(as) == 2 && (isRangeNode(as[0]) || isClass(argT(as[0]), "Range"))
	}
	blockT := func() Type {
		b, ok := n.Block.(*parser.BlockNode)
		if !ok {
			return nil
		}
		yields := blockYields(rc, n.Name, TClass{C: g.c.classes["Integer"]})
		if yields == nil {
			return nil
		}
		return g.block(m, b, &BlockSig{Params: yields}, map[string]Type{})
	}
	if fetch && n.Block == nil && len(ca) != 2 {
		return TClass{}, false
	}
	w, ok := widerForInt(rc, floatStore(rc, n.Name, ca, splices, argT, blockT))
	if !ok {
		return TClass{}, false
	}
	g.c.noteFloatWiden()
	if floatStores[rc.C.RubyName][n.Name] {
		g.widenHolder(m, n.Receiver, w)
	}
	return w, true
}

// widenHolder flows w into the local or ivar n reads, or whose element n reads.
func (g *typeGraph) widenHolder(m *Method, n parser.Node, w Type) {
	switch v := n.(type) {
	case *parser.ParenthesesNode:
		if s := soleStmt(v.Body); s != nil {
			g.widenHolder(m, s, w)
		}
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode:
		if tc, ok := w.(TClass); ok {
			unknown := slices.Repeat([]Type{tgUnknown}, len(tc.Args))
			g.fill(m, &parser.CallNode{Receiver: n}, TClass{C: tc.C, Args: unknown}, envOf(tc.C, tc.Args))
		}
	case *parser.CallNode:
		args := callArgs(v)
		switch {
		case v.Receiver == nil || isSelf(v.Receiver):
			if m.Owner == nil {
				return
			}
			if e := m.Owner.lookup(v.Name); e != nil && e.M.Kind == kindAttrReader {
				g.widenHolder(m, &parser.InstanceVariableReadNode{Name: e.M.Attr, Location: v.Location}, w)
			}
		case selfAnswers[v.Name]:
			g.widenHolder(m, v.Receiver, w)
		case v.Block == nil && (len(args) == 1 && (v.Name == "[]" || v.Name == "fetch") || len(args) == 0 && (v.Name == "first" || v.Name == "last")):
			rc, ok := stripOpt(g.eval(m, v.Receiver)).(TClass)
			if !ok || rc.C.RubyName != "Array" && rc.C.RubyName != "Hash" || len(rc.Args) == 0 {
				return
			}
			outer := slices.Clone(rc.Args)
			outer[len(outer)-1] = w
			g.widenHolder(m, v.Receiver, TClass{C: rc.C, Args: outer})
		}
	}
}

// widenAlias flows a local's Float | Integer container back into what the local is another name of (`b = a; b << 1`).
func (g *typeGraph) widenAlias(m *Method, n *parser.LocalVariableWriteNode, v Type) {
	if g.c.noFloatWiden || !g.userCode(m) || !holdsFloat(v) || holdsMixed(v) {
		return
	}
	src := unparen(n.Value)
	if w, ok := src.(*parser.LocalVariableWriteNode); ok {
		src = &parser.LocalVariableReadNode{Name: w.Name, Depth: w.Depth, Location: w.Location}
	}
	switch src.(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.CallNode:
		if t := g.read(g.localSlot(m, n.Name)); t != nil && classOf(v) != nil && classOf(t) == classOf(v) && holdsMixed(t) {
			g.widenHolder(m, src, stripOpt(t))
		}
	}
}

// floatsWanted reports a call that answers its receiver, or a new collection, where a container of only Floats is
// expected: `[1.5].push(1)` as an annotated Array[Float] converts, as any literal there does (decision 20).
func floatsWanted(n *parser.CallNode, expected Type) bool {
	c, ok := stripOpt(expected).(TClass)
	return ok && (selfAnswers[n.Name] || newCollections[n.Name]) && slices.ContainsFunc(c.Args, holdsFloat) && !holdsMixed(c)
}

// floatIndexWrite is floatStoreRecv for the store of `h[k] ||= v` and `h[k] &&= v`.
func (f *fctx) floatIndexWrite(n, rn parser.Node, recv expr, as []parser.Node, value parser.Node) {
	loc := n.GetLocation()
	f.floatStoreRecv(&parser.CallNode{Location: loc, Name: "[]=", Receiver: rn, Arguments: &parser.ArgumentsNode{Location: loc, Arguments: append(slices.Clone(as), value)}}, recv, nil)
}

// floatArm is e, the Integer member of a Float | Integer argument, as the Float a core method's own Float parameter
// takes (`Math.sqrt(h.fetch(k, 0))`), as a literal Integer is there.
func (f *fctx) floatArm(recv expr, name string, at int, u TUnion, e expr) expr {
	if !isClass(e.typ, "Integer") || !slices.ContainsFunc(u.Members, func(m Type) bool { return isClass(m, "Float") }) {
		return e
	}
	t := f.resolve(recv.typ, name)
	if t == nil || t.M.File == nil || !t.M.File.isPrelude() || at >= len(t.M.Params) || !isClass(stripOpt(t.M.Params[at].Type), "Float") || t.M.Params[at].Rest || isNumeric(recv.typ) {
		return e
	}
	return expr{x: goCall("Float", "", e.x), typ: f.cls("Float")}
}

// numberFold reports a fold from a number: `xs.inject(0) { |acc, x| ... }`, its accumulator typed acc.
func numberFold(n *parser.CallNode, acc Type) bool {
	return (n.Name == "inject" || n.Name == "reduce") && len(callArgs(n)) == 1 && isReal(acc)
}

// isReal is a number of MRI's own classes, or a union of them: what a fold over numbers of several classes may hold.
func isReal(t Type) bool {
	if u, ok := t.(TUnion); ok {
		return !slices.ContainsFunc(u.Members, func(m Type) bool { return !isReal(m) })
	}
	return isClass(t, "Integer") || isClass(t, "Float") || isClass(t, "Rational") || isClass(t, "Complex")
}

// foldType is the accumulator type acc joined with got, what the block answers for it, where both are numbers.
func foldType(acc, got Type) Type {
	if got == nil || !isReal(got) {
		return acc
	}
	return joinUnion(acc, got)
}

// foldRounds bounds the classes a fold's accumulator takes one after the other: Integer, Rational, Float, Complex.
const foldRounds = 4

// foldReturn is what the block of a fold from a number answers, block its type for an accumulator of a type; acc joined
// with that is the accumulator (`floats.reduce(0) { |acc, x| acc + x }` is the 0 or a Float). A block that compiles only
// with a wider one writes another class to its accumulator (`acc += x; acc`).
func (f *fctx) foldReturn(acc Type, block func(Type) Type) Type {
	var got Type
	err := f.attempt(func() { got = block(acc) })
	if err != nil {
		was := acc
		for _, k := range []string{"Float", "Rational", "Complex"} {
			w := joinUnion(was, f.cls(k))
			if !typeEq(w, was) && f.attempt(func() { got = block(w) }) == nil {
				acc = w
				break
			}
		}
		if typeEq(acc, was) {
			panic(*err)
		}
	}
	for range foldRounds {
		wide := foldType(acc, got)
		if typeEq(wide, acc) {
			break
		}
		acc, got = wide, block(wide)
	}
	return acc
}

// foldReturn is fctx.foldReturn for the graph: bt is what the block answers for the accumulator env has, and block asks
// it again once env has a wider one.
func (g *typeGraph) foldReturn(n *parser.CallNode, sig *BlockSig, bt Type, env map[string]Type, block func() Type) Type {
	tv, ok := sig.Ret.(TVar)
	if !ok || bt == nil || env[tv.Name] == nil || !numberFold(n, env[tv.Name]) {
		return bt
	}
	for range foldRounds {
		wide := foldType(env[tv.Name], bt)
		if typeEq(wide, env[tv.Name]) {
			break
		}
		env[tv.Name] = wide
		bt = block()
	}
	return bt
}

// numbersRecv is recv, or the Array fctx.numbersRecv builds for a mixedFold.
func (g *typeGraph) numbersRecv(m *Method, n *parser.CallNode, recv Type) Type {
	if g.c.noFloatWiden || !g.userCode(m) {
		return recv
	}
	eval := func(a parser.Node) Type { return g.eval(m, a) }
	t := mixedFold(n, func(a parser.Node) bool { t := eval(a); return t != nil && isReal(t) }, eval)
	if t == nil {
		return recv
	}
	g.c.noteFloatWiden()
	return TClass{C: g.c.classes["Array"], Args: []Type{t}}
}

// foldOps are the operators whose fold over numbers of some classes is a number of one of them.
var foldOps = setOf("+", "-", "*")

// mixedFold is the type of n's receiver, a literal Array of numbers of several classes that a fold from a number (given
// as numbers reports of an argument) or by one of foldOps reads: `[1.5, 2].reduce(0) { |a, x| a + x }`. As a tuple or
// an Array of untyped values, which other calls take it for, the sum of its elements would be untyped.
func mixedFold(n *parser.CallNode, number func(parser.Node) bool, elem func(parser.Node) Type) Type {
	if n.Name != "inject" && n.Name != "reduce" {
		return nil
	}
	lit, ok := n.Receiver.(*parser.ArrayNode)
	if !ok || len(lit.Elements) < 2 || slices.ContainsFunc(lit.Elements, isSplat) {
		return nil
	}
	args := callArgs(n)
	if len(args) > 0 {
		if sym, ok := args[len(args)-1].(*parser.SymbolNode); ok && n.Block == nil && foldOps[sym.Unescaped.Value] {
			args = args[:len(args)-1]
		} else if n.Block == nil {
			return nil
		}
	}
	if len(args) > 1 || len(args) == 0 && n.Block != nil || len(args) == 1 && !number(args[0]) {
		return nil
	}
	ts := make([]Type, len(lit.Elements))
	for i, e := range lit.Elements {
		if ts[i] = elem(e); ts[i] == nil || !isReal(ts[i]) {
			return nil
		}
	}
	if u := joinAllUnion(ts); isUnion(u) {
		return u
	}
	return nil
}

// noteFoldedLit asks for an Array of its elements' union for a local a mixedFold reads (`xs = [1.5, 2]; xs.reduce(0) {
// |a, x| a + x }`), as storeWider does: it stays untyped where the body does not compile so.
func (f *fctx) noteFoldedLit(n *parser.LocalVariableWriteNode, info *localInfo) {
	if _, lit := n.Value.(*parser.ArrayNode); !lit || f.c.noFloatWiden || info.annotated || info.param || info.noHoist || f.isParam(n.Name) || f.f == nil || f.f.isPrelude() || f.lenient() {
		return
	}
	var t Type
	if f.scopeCallsOn(n.Name, func(c *parser.CallNode) bool {
		if c.Name != "inject" && c.Name != "reduce" {
			return false
		}
		fold := *c
		fold.Receiver = n.Value
		t = f.mixedFoldOf(&fold)
		return t != nil
	}) {
		info.wide = TClass{C: f.c.classes["Array"], Args: []Type{t}}
	}
}

func (f *fctx) mixedFoldOf(n *parser.CallNode) Type {
	return mixedFold(n, func(a parser.Node) bool { t := f.ownType(a); return t != nil && isReal(t) }, f.ownType)
}

// numbersRecv is n with the literal receiver of a mixedFold built as an Array of its elements' union, else nil.
func (f *fctx) numbersRecv(n *parser.CallNode) *parser.CallNode {
	if f.f == nil || f.f.isPrelude() || f.lenient() || f.c.noFloatWiden {
		return nil
	}
	t := f.mixedFoldOf(n)
	if t == nil {
		return nil
	}
	f.c.noteFloatWiden()
	c := *n
	c.Receiver = &exprNode{Node: n.Receiver, e: f.genExpr(n.Receiver, TClass{C: f.c.classes["Array"], Args: []Type{t}})}
	return &c
}
