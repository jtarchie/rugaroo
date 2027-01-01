package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// parenBang is a gem's `(o = q.downcase).tr!('_', '-')`: the assignment, then the bang on o (decision 244).
func (f *fctx) parenBang(n *parser.CallNode) (expr, bool) {
	w := parenWrite(n.Receiver)
	if w == nil || !f.lenient() || !strings.HasSuffix(n.Name, "!") {
		return expr{}, false
	}
	f.emitExprStmt(w, f.genExpr(w, nil))
	bang := *n
	bang.Receiver = &parser.LocalVariableReadNode{Location: w.NameLoc, Name: w.Name, Depth: w.Depth}
	return f.genStringBang(&bang)
}

// parenWrite is `(x = v)`'s write, or nil.
func parenWrite(n parser.Node) *parser.LocalVariableWriteNode {
	pn, ok := n.(*parser.ParenthesesNode)
	if !ok {
		return nil
	}
	w, _ := soleStmt(pn.Body).(*parser.LocalVariableWriteNode)
	return w
}

// genStringBang compiles a String bang method (and <<) on a local in a gem file as a rebinding of that local
// (decision 172): Strings stay values (decision 136), and `x.sub!(a, b)` is `x = x.sub(a, b)`, nil when unchanged.
func (f *fctx) genStringBang(n *parser.CallNode) (expr, bool) { //nolint:cyclop,gocognit // one step per receiver shape
	if e, ok := f.strObjBang(n); ok {
		return e, true
	}
	if e, ok := f.userAppend(n); ok {
		return e, true
	}
	if e, ok := f.userSetbyte(n); ok {
		return e, true
	}
	if e, ok := f.genOutBuffer(n); ok {
		return e, true
	}
	if e, ok := f.parenBang(n); ok {
		return e, true
	}
	if e, ok := f.freshAppend(n); ok {
		return e, true
	}
	if e, ok := f.ternaryAppend(n); ok {
		return e, true
	}
	if inner, ok := n.Receiver.(*parser.CallNode); ok && n.Name == "<<" && inner.Name == "<<" { // `x << a << b`: x << a, then x << b
		root := inner
		for r, ok := root.Receiver.(*parser.CallNode); ok && r.Name == "<<"; r, ok = r.Receiver.(*parser.CallNode) {
			root = r
		}
		lv := root.Receiver // a local, or (kramdown's `last.value << joiner << result`) a target read again after the write
		if _, local := lv.(*parser.LocalVariableReadNode); !local && (!f.rereadable(lv) || !f.bangTargetOK(root, lv)) {
			return expr{}, false
		}
		if _, ok := f.genStringBang(inner); !ok {
			return expr{}, false
		}
		outer := *n
		outer.Receiver = lv
		return f.genStringBang(&outer)
	}
	if r, ok := n.Receiver.(*parser.CallNode); ok && r.Name == "force_encoding" && len(callArgs(r)) == 1 && f.lenient() && strings.HasSuffix(n.Name, "!") {
		if lv, local := r.Receiver.(*parser.LocalVariableReadNode); local { // Sinatra's `data.force_encoding(enc).encode!`: force_encoding answers data itself
			f.exprStmt(nodeOf(f.genExpr(r, nil)))
			cp := *n
			cp.Receiver = lv
			n = &cp
		}
	}
	if r, ok := n.Receiver.(*parser.CallNode); ok && r.Receiver == nil && f.lenient() && f.m != nil && r.Block == nil && len(callArgs(r)) == 0 {
		if e := f.resolve(f.selfType, r.Name); e != nil && e.M.Owner != nil && readsIvar(e.M) { // `payload << element`: self's own attribute (Mustermann)
			own, cp := *r, *n
			own.Receiver = &parser.SelfNode{Location: r.Location}
			cp.Receiver = &own
			if f.attrTarget(&own) {
				n = &cp
			}
		}
	}
	if f.looseDynEdit(n) {
		return expr{}, false
	}
	lv, write, ok := f.stringBangTarget(n, n.Receiver)
	loose := ok && f.looseOn() && isAny(f.probeType(lv, nil)) // edited in place, or it raises (decision 619)
	if !ok || !f.lenient() && !loose || !strings.HasSuffix(n.Name, "!") && !strAppendNames[n.Name] && n.Name != "replace" && n.Name != "clear" && n.Name != "[]=" && (!strInserts[n.Name] || !f.lenient()) {
		return expr{}, false
	}
	if n.IsSAFE_NAVIGATION() { // kramdown's `second&.gsub!(re, s)`: nothing when the local is nil
		if _, local := lv.(*parser.LocalVariableReadNode); local {
			return f.safeStringBang(n, lv, write)
		}
		return expr{}, false
	}
	if it := f.heldBlockParam(lv); it != "" && strAppendNames[n.Name] && !f.noStrIndexSet { // noStrIndexSet: the non-String arm's own `<<`
		return f.heldParamAppend(n, lv, it, write)
	}
	if arr, i := f.arrayHolding(lv); arr != "" && strAppendNames[n.Name] {
		plain := write
		write = func(e expr) {
			plain(e)
			loc := n.Location
			f.exprStmt(nodeOf(f.genExpr(&parser.CallNode{Location: loc, Receiver: &parser.LocalVariableReadNode{Location: loc, Name: arr}, Name: "[]=",
				Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{&exprNode{Node: lv, e: expr{x: intLit(strconv.Itoa(i)), typ: f.cls("Integer")}}, lv}}}, nil)))
		}
	}
	return f.stringBangOn(n, lv, write)
}

// arrayHolding is the local Array whose literal made lv's String as its element i, `uri = [host = String.new]`
// (Sinatra's Helpers#uri), and that only grows until lv's last append: that element is the String each append rebinds
// (decision 603). "" when there is none.
func (f *fctx) arrayHolding(lv parser.Node) (string, int) {
	r, ok := lv.(*parser.LocalVariableReadNode)
	if !ok || f.m == nil || f.m.Node == nil || f.m.Node.Body == nil {
		return "", 0
	}
	writes := map[string]int{}
	arr, at, end, last := "", 0, 0, 0
	walkNode(f.m.Node.Body, func(n parser.Node) (bool, bool) {
		switch n := n.(type) {
		case *parser.LocalVariableWriteNode:
			writes[n.Name]++
			lit, ok := n.Value.(*parser.ArrayNode)
			if !ok {
				break
			}
			for i, el := range lit.Elements {
				if _, splat := el.(*parser.SplatNode); splat {
					break
				}
				if w, ok := el.(*parser.LocalVariableWriteNode); ok && w.Name == r.Name {
					arr, at, end = n.Name, i, endOf(n)
				}
			}
		case *parser.CallNode:
			if on, ok := n.Receiver.(*parser.LocalVariableReadNode); ok && on.Name == r.Name && strAppendNames[n.Name] {
				last = max(last, endOf(n))
			}
		}
		return false, !opensScope(n)
	})
	if arr == "" || writes[arr] != 1 || writes[r.Name] != 1 {
		return "", 0
	}
	grows := map[int]bool{} // where each `arr << x` reads arr
	moved := anyNode(f.m.Node.Body, func(n parser.Node) bool {
		if c, ok := n.(*parser.CallNode); ok && (c.Name == "<<" || c.Name == "push") {
			if on, ok := c.Receiver.(*parser.LocalVariableReadNode); ok && on.Name == arr {
				grows[on.Location.StartOffset] = true
			}
		}
		on, ok := n.(*parser.LocalVariableReadNode)
		return ok && on.Name == arr && on.Location.StartOffset >= end && on.Location.StartOffset < last && !grows[on.Location.StartOffset]
	})
	if moved {
		return "", 0
	}
	return arr, at
}

// freshPieceIters yield Strings (or numbers) nothing else holds: a rebinding append on their block parameter loses nothing.
var freshPieceIters = setOf("each_char", "each_line", "each_byte", "each_grapheme_cluster", "each_codepoint", "times",
	"upto", "downto", "step", "loop")

// heldBlockParam is the iterator lv is a block parameter of, when the receiver still holds what it binds (an element, a memo).
func (f *fctx) heldBlockParam(lv parser.Node) string {
	if r, ok := lv.(*parser.LocalVariableReadNode); ok {
		if _, counted := f.inEachSlot(r.Name); counted { // each append writes the list's slot (decision 661)
			return ""
		}
	}
	r, ok := lv.(*parser.LocalVariableReadNode)
	if !ok || f.scopeRoot == nil {
		return ""
	}
	key := f.localKey(r.Name)
	if li := f.locals[key]; key.scope == methodScope || li == nil || !li.noHoist || li.param {
		return ""
	}
	var it string
	walkNode(f.scopeRoot, func(n parser.Node) (bool, bool) {
		if c, ok := n.(*parser.CallNode); ok && c.Block != nil && c.Block.GetLocation().StartOffset == key.scope {
			it = c.Name
			return true, false
		}
		return false, !opensScope(n)
	})
	if !discardBlocks[it] || freshPieceIters[it] {
		return ""
	}
	return it
}

// heldParamAppend raises NotImplementedError where a rebinding would silently leave the element unchanged (decision 405).
func (f *fctx) heldParamAppend(n *parser.CallNode, lv parser.Node, it string, write func(expr)) (expr, bool) {
	msg := fmt.Sprintf("rugaroo: %s:%d appends to a block parameter of %s, whose String the receiver still holds (an Array element, say), and Strings are values in rugaroo (decision 405)",
		f.f.Name, f.f.line(n.Location.StartOffset), it)
	if f.containerLocal(lv) {
		return expr{}, false
	}
	t := stripOpt(f.probeType(lv, nil))
	if u, ok := t.(TUnion); !isAny(t) && !mayHoldStr(t) || ok && !slices.ContainsFunc(u.Members, func(m Type) bool { return isClass(m, "String") }) {
		return f.stringBangOn(n, lv, write) // `v << nil` on a v narrowed to an Array: no String edit
	}
	if !isAny(t) {
		f.errorf(n, "undefined method %s for String: `%s` is a block parameter of %s, whose String the receiver still holds, and Strings are values in rugaroo (decision 405)", n.Name, lv.(*parser.LocalVariableReadNode).Name, it)
	}
	return f.untypedStringEdit(n, lv, func(string) (expr, bool) {
		return expr{x: goCall("panic", "", goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit(msg))))), typ: TVoid{}, stmt: true, noreturn: true}, true
	}), true
}

// ternaryAppend is a gem's `(c ? a : b) << x` as `c ? a << x : b << x`, so each branch's receiver gets its own rule:
// kramdown's `(cells.empty? ? cells : cells.last) << str` pushes onto the Array or appends to its last String (decision
// 334).
func (f *fctx) ternaryAppend(n *parser.CallNode) (expr, bool) {
	if n.Name != "<<" || !f.lenient() || n.Block != nil || len(callArgs(n)) != 1 {
		return expr{}, false
	}
	pn, ok := n.Receiver.(*parser.ParenthesesNode)
	if !ok {
		return expr{}, false
	}
	ifn, ok := soleStmt(pn.Body).(*parser.IfNode)
	if !ok {
		return expr{}, false
	}
	els, ok := ifn.Subsequent.(*parser.ElseNode)
	if !ok {
		return expr{}, false
	}
	yes, no := soleStmt(ifn.Statements), soleStmt(els.Statements)
	if yes == nil || no == nil {
		return expr{}, false
	}
	push := func(recv parser.Node) *parser.StatementsNode {
		c := *n
		c.Receiver = recv
		return &parser.StatementsNode{Location: recv.GetLocation(), Body: []parser.Node{&c}}
	}
	e := *els
	e.Statements = push(no)
	split := *ifn
	split.Statements = push(yes)
	split.Subsequent = &e
	return f.genExpr(&split, nil), true
}

// bangTargetOK reports, without emitting anything, whether a String edit on recv can be written back (stringBangTarget).
func (f *fctx) bangTargetOK(n parser.Node, recv parser.Node) bool {
	_, _, ok := f.stringBangTarget(n, recv)
	return ok
}

// safeStringBang is `x&.sub!(...)` on a local: the edit when x holds a value, nil otherwise.
func (f *fctx) safeStringBang(n *parser.CallNode, lv parser.Node, write func(expr)) (expr, bool) {
	plain := &parser.CallNode{Location: n.Location, Receiver: n.Receiver, Name: n.Name, MessageLoc: n.MessageLoc, Arguments: n.Arguments, Block: n.Block}
	x := f.genExpr(lv, nil)
	res := f.newTmp()
	f.varDecl(res, "any", nil)
	f.openIf(nil, &ast.BinaryExpr{X: goCall("rbUnbox", "", goCall("any", "", xOf(x))), Op: token.NEQ, Y: leaf("nil")})
	f.indent++
	saved := f.enterBlock()
	if lr, ok := lv.(*parser.LocalVariableReadNode); ok && isOpt(x.typ) {
		if v := f.visibleLocal(lr.Name); v != nil {
			f.applyNarrow([]narrowInfo{{local: v, typ: stripOpt(x.typ)}}) // `if x`: non-nil inside
		}
	}
	e, ok := f.stringBangOn(plain, lv, write)
	if !ok {
		e = f.genExpr(plain, nil)
	}
	if e.stmt && !e.done || isVoid(e.typ) {
		f.exprStmt(nodeOf(e))
	} else { // a done edit's code is the String it left (net-ftp's `result&.concat(data)`, decision 416)
		f.assignTo(goExpr(res), f.coerce(n, e, TAny{}))
	}
	f.leaveBlock(saved)
	f.indent--
	f.closeBlock()
	f.discardStmt(goIdentOr(res))
	return expr{x: goExpr(res), typ: TAny{}}, true
}

// containerLocal: lv reads a local that a `when Array` or `when Hash` arm narrowed. No edit of it is a String's, and Go
// rejects asking whether the arm's variable holds one.
func (f *fctx) containerLocal(lv parser.Node) bool {
	r, ok := lv.(*parser.LocalVariableReadNode)
	if !ok {
		return false
	}
	v := f.scope.lookup(r.Name)
	return v != nil && v.contains
}

// stringBangOn is genStringBang on the local lv, whose String write rebinds.
func (f *fctx) stringBangOn(n *parser.CallNode, lv parser.Node, write func(expr)) (expr, bool) {
	if f.containerLocal(lv) {
		return expr{}, false
	}
	t := f.probeType(lv, nil)
	str := f.cls("String")
	if _, local := lv.(*parser.LocalVariableReadNode); isAny(t) && !f.noStrIndexSet {
		switch {
		case n.Name == "[]=" && local && f.stringEditArgs(callArgs(n)):
			return f.untypedIndexSet(n, lv, write), true
		case (n.Name == "clear" || n.Name == "replace") && local: // net-protocol's rbuf_fill: `@rbuf << rv; rv.clear` (decision 416)
			return f.untypedStringEdit(n, lv, func(sv string) (expr, bool) {
				return f.stringReplaceBang(n, callArgs(n), func() ast.Expr { return id(sv) }, write)
			}), true
		case strInserts[n.Name] && f.insertsString(n):
			return f.untypedStringEdit(n, lv, func(sv string) (expr, bool) {
				return f.stringInsertBang(n, callArgs(n), func() ast.Expr { return id(sv) }, write)
			}), true
		case strAppendNames[n.Name] || strings.HasSuffix(n.Name, "!") && f.c.classes["String"].lookup(strings.TrimSuffix(n.Name, "!")) != nil:
			// kramdown's adapt_source: `source = source.encode('UTF-8'); source.gsub!(...); source << "\n"` (decision 330)
			return f.untypedStringEdit(n, lv, func(sv string) (expr, bool) {
				if strAppendNames[n.Name] { // its value is the local re-read after the write: lv itself
					return f.stringAppendBang(n, lv, callArgs(n), func() ast.Expr { return id(sv) }, write)
				}
				return f.stringBangOn(n, &exprNode{Node: lv, e: expr{x: goExpr(sv), typ: str}}, write)
			}), true
		}
	}
	u, isUnion := stripOpt(t).(TUnion)
	if !typeEq(t, str) && !typeEq(t, TOpt{Elem: str}) && !(isUnion && slices.ContainsFunc(u.Members, func(m Type) bool { return typeEq(m, str) })) {
		return expr{}, false
	}
	cur := func() ast.Expr { // the local's String; anything else raises NoMethodError, as the bang call would in MRI
		x := f.genExpr(lv, nil)
		switch {
		case typeEq(x.typ, str):
			return x.x
		case typeEq(x.typ, TOpt{Elem: str}):
			return goCall("rbStrRecv", "", x.x, strLit(n.Name))
		}
		return goCall("rbStrRecvAny", "", x.x, strLit(n.Name))
	}
	args := callArgs(n)
	switch n.Name {
	case "<<", "concat", "append_as_bytes":
		return f.stringAppendBang(n, lv, args, cur, write)
	case "replace", "clear": // rackup's Stream::Reader#read refills its buffer
		return f.stringReplaceBang(n, args, cur, write)
	case "insert", "prepend":
		return f.stringInsertBang(n, args, cur, write)
	case "slice!":
		return f.stringSliceBang(n, args, cur, write)
	case "[]=":
		return f.stringIndexSet(n, args, cur(), write)
	}
	plain := strings.TrimSuffix(n.Name, "!")
	if f.c.classes["String"].lookup(plain) == nil {
		return expr{}, false
	}
	asks := f.bangAsks(n, args)
	n = f.bangArgs(n)
	before, after := f.newTmp(), f.newTmp()
	f.define(goExpr(before), cur())
	next := f.genExpr(&parser.CallNode{Location: n.Location, Receiver: &exprNode{Node: lv, e: expr{x: goExpr(before), typ: str}},
		Name: plain, MessageLoc: n.MessageLoc, Arguments: n.Arguments, Block: n.Block}, str) // `gsub!(re) { }` keeps its block
	f.define(goExpr(after), f.coerce(n, next, str))
	write(expr{x: goExpr(after), typ: str})
	if asks != "" {
		pat := f.coerce(n, f.genExpr(callArgs(n)[0], nil), TAny{})
		return withNode(goCall("rbStr"+asks, "", goIdentOr(before), goIdentOr(after), pat), TOpt{Elem: str}), true
	}
	return withNode(goCall("rbStrChanged", "", goIdentOr(before), goIdentOr(after)), TOpt{Elem: str}), true
}

// strInserts are the edits that put text into a String.
var strInserts = setOf("insert", "prepend")

// insertsString reports an insert or prepend on an untyped receiver whose new part is a String: an Array's keeps its call.
func (f *fctx) insertsString(n *parser.CallNode) bool {
	args := callArgs(n)
	return len(args) > 0 && !slices.ContainsFunc(args, isSplat) && isClass(f.probeType(args[len(args)-1], nil), "String")
}

// stringInsertBang is a gem's `s.insert(i, t)` or `s.prepend(t, ...)`: s rebound to the longer String (decision 661).
func (f *fctx) stringInsertBang(n *parser.CallNode, args []parser.Node, cur func() ast.Expr, write func(expr)) (expr, bool) {
	if slices.ContainsFunc(args, isSplat) || n.Name == "insert" && len(args) != 2 {
		return expr{}, false
	}
	parts := make([]ast.Expr, 0, len(args))
	for _, a := range args {
		parts = append(parts, f.coerce(a, f.genExpr(a, nil), TAny{}))
	}
	tmp, str := f.newTmp(), f.cls("String")
	f.define(goExpr(tmp), goCall("rbStr"+strings.ToUpper(n.Name[:1])+n.Name[1:], "", append([]ast.Expr{cur()}, parts...)...))
	write(expr{x: goExpr(tmp), typ: str})
	return expr{x: goExpr(tmp), typ: str}, true
}

// stringReplaceBang is a gem's `s.replace(t)` / `s.clear`: s rebound to t, or to "".
func (f *fctx) stringReplaceBang(n *parser.CallNode, args []parser.Node, cur func() ast.Expr, write func(expr)) (expr, bool) {
	str := f.cls("String")
	if len(args) != map[string]int{"replace": 1, "clear": 0}[n.Name] {
		return expr{}, false
	}
	with := goExpr(`""`)
	if n.Name == "replace" {
		with = f.coerce(args[0], f.genExpr(args[0], str), str)
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), goCall("rbStrReplace", "", cur(), with)) // cur: a non-String receiver raises as MRI's would
	write(expr{x: goExpr(tmp), typ: str})
	return expr{x: goExpr(tmp), typ: str}, true
}

// untypedIndexSet is a gem's `s[i] = v` on an untyped local: a String is rebound, anything else (a parsed JSON Hash)
// takes []= as before.
func (f *fctx) untypedIndexSet(n *parser.CallNode, lv parser.Node, write func(expr)) expr {
	return f.untypedStringEdit(n, lv, func(sv string) (expr, bool) { return f.stringIndexSet(n, callArgs(n), goExpr(sv), write) })
}

// untypedStringEdit is a gem's String edit on an untyped local: onString (the edit rebinding the local) when it holds a
// String, the call as before on anything else.
func (f *fctx) untypedStringEdit(n *parser.CallNode, lv parser.Node, onString func(sv string) (expr, bool)) expr {
	x := f.genExpr(lv, nil)
	if f.noStrObj || !f.c.hasStrObjs() {
		return f.plainStringEdit(n, x, onString)
	}
	res, obj := f.newTmp(), f.newTmp()
	f.varDecl(res, "any", nil)
	f.openIf(define([]ast.Expr{id(obj), id("ok")}, assertX(x.x, "rbStrObj")), leaf("ok"))
	f.indent++
	saved := f.enterBlock()
	if r, ok := f.strObjEdit(n, id(obj)); ok {
		f.assignTo(goExpr(res), r)
	} else {
		f.exprStmt(noMethod(n.Name, x.x))
	}
	f.leaveBlock(saved)
	f.indent--
	f.elseBlock()
	f.indent++
	saved = f.enterBlock()
	f.noStrObj = true
	f.assignTo(goExpr(res), f.plainStringEdit(n, x, onString).x)
	f.noStrObj = false
	f.leaveBlock(saved)
	f.indent--
	f.closeBlock()
	f.emitStmtNote(assign([]ast.Expr{id("_")}, id(res)), "a statement's edit has no reader")
	return expr{x: goExpr(res), typ: TAny{}}
}

// hasStrObjs reports a program with a String subclass: an untyped receiver may be an object of it.
func (c *Compiler) hasStrObjs() bool {
	return slices.ContainsFunc(c.classList, c.isStrObj)
}

// isStrObj reports a program's class below String: a struct holding its text (decision 202).
func (c *Compiler) isStrObj(cls *Class) bool {
	return cls != nil && cls.metaOf == nil && cls.File != nil && !cls.File.isPrelude() && cls.isSubclassOf(c.classes["String"])
}

// strObjBang is an edit of an object of the program's String subclass (ruby-progressbar's Format::String, or self in
// one): its text is replaced in the object, for every holder, as MRI does (decision 662).
func (f *fctx) strObjBang(n *parser.CallNode) (expr, bool) {
	if !strEditName(f.c, n.Name) || n.IsSAFE_NAVIGATION() || !f.c.hasStrObjs() {
		return expr{}, false
	}
	recv, t := n.Receiver, f.selfType
	if recv != nil {
		t = f.chainType(recv)
	}
	cls := classOf(t)
	if v, ok := t.(TVar); ok && v.Name == "Self" { // in a class with subclasses
		cls = f.owner
	}
	if !f.c.isStrObj(cls) || isOpt(t) || cls.lookup(n.Name) != nil {
		return expr{}, false
	}
	if recv == nil {
		recv = &parser.SelfNode{Location: n.Location}
	}
	return f.strObjEditOf(n, recv, t), true
}

// strObjSuper is `super` in a String subclass's own `sub!` or another edit: String's, of the object itself.
func (f *fctx) strObjSuper(n parser.Node, args []parser.Node) (expr, bool) {
	if !strEditName(f.c, f.m.Name) || !f.c.isStrObj(f.owner) {
		return expr{}, false
	}
	loc := n.GetLocation()
	edit := &parser.CallNode{Location: loc, Name: f.m.Name, Receiver: &parser.SelfNode{Location: loc}, Block: superBlockNode(n)}
	if len(args) > 0 {
		edit.Arguments = &parser.ArgumentsNode{Location: loc, Arguments: args}
	}
	return f.strObjEditOf(edit, edit.Receiver, f.selfType), true
}

// strObjEditOf is the edit n of recv, a String subclass's object typed t.
func (f *fctx) strObjEditOf(n *parser.CallNode, recv parser.Node, t Type) expr {
	at, obj := f.newTmp(), f.newTmp()
	f.define(goExpr(at), nodeOf(f.genExpr(recv, nil)))
	f.define(goExpr(obj), &ast.TypeAssertExpr{X: goCall("any", "", id(at)), Type: id("rbStrObj")})
	r, ok := f.strObjEdit(n, id(obj))
	if !ok {
		f.errorf(n, "%s on a String subclass is not supported with these arguments", n.Name)
	}
	if n.Name == "slice!" {
		return expr{x: r, typ: TAny{}}
	}
	self := expr{x: id(at), typ: t}
	if !strings.HasSuffix(n.Name, "!") {
		return self
	}
	opt := TOpt{Elem: t}
	res := f.newTmp()
	f.varDecl(res, f.c.goType(opt), nil)
	f.emitTree(ifThen(nil, binX(r, token.NEQ, leaf("nil")), &ast.AssignStmt{Lhs: []ast.Expr{id(res)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, self, opt)}}))
	return expr{x: id(res), typ: opt}
}

// strEditName reports a String method that edits its receiver.
func strEditName(c *Compiler, name string) bool {
	return strAppendNames[name] || strInserts[name] || name == "replace" || name == "clear" || name == "[]=" ||
		strings.HasSuffix(name, "!") && c.classes["String"].lookup(strings.TrimSuffix(name, "!")) != nil
}

// strObjEdit generates the edit n of the text obj, an rbStrObj, holds. Its value, as an untyped one: what slice! cut,
// obj or nil for another bang, obj for the rest.
func (f *fctx) strObjEdit(n *parser.CallNode, obj ast.Expr) (ast.Expr, bool) {
	str := f.cls("String")
	was := f.newTmp()
	f.define(goExpr(was), methodCall(obj, "rbStrGet"))
	f.discardStmt(id(was)) // an edit that replaces the whole text reads none of it
	var r expr
	ok := false
	edit := func() {
		r, ok = f.stringBangOn(n, &exprNode{Node: n.Receiver, e: expr{x: id(was), typ: str}}, func(e expr) { f.exprStmt(methodCall(obj, "rbStrSet", f.coerce(n, e, str))) })
	}
	if f.lenient() {
		if f.tryClean(edit) != nil {
			return nil, false
		}
	} else {
		edit()
	}
	if !ok {
		return nil, false
	}
	if n.Name == "slice!" {
		return f.coerce(n, r, TAny{}), true
	}
	if !strings.HasSuffix(n.Name, "!") {
		if r.x != nil {
			f.discardStmt(r.x)
		}
		return goCall("any", "", obj), true
	}
	res := f.newTmp()
	f.varDecl(res, "any", nil)
	f.emitTree(ifThen(nil, binX(r.x, token.NEQ, leaf("nil")), &ast.AssignStmt{Lhs: []ast.Expr{id(res)}, Tok: token.ASSIGN, Rhs: []ast.Expr{obj}}))
	return id(res), true
}

// plainStringEdit is untypedStringEdit's edit of x, which is no String subclass's object.
func (f *fctx) plainStringEdit(n *parser.CallNode, x expr, onString func(sv string) (expr, bool)) expr {
	res, sv := f.newTmp(), f.newTmp()
	f.varDecl(res, "any", nil)
	f.openIf(define([]ast.Expr{id(sv), id("ok")}, assertX(x.x, "String")), leaf("ok"))
	f.indent++
	f.emitStmtNote(assign([]ast.Expr{id("_")}, id(sv)), "an append chain's edit may read the local again instead")
	saved := f.enterBlock()
	var r expr
	ok := false
	if f.lenient() && f.tryClean(func() { r, ok = onString(sv) }) != nil { // `@tree.children << el`: no String takes an Element
		ok = false
	}
	switch {
	case ok && r.noreturn:
		f.exprStmt(nodeOf(r))
	case ok:
		f.assignTo(goExpr(res), f.coerce(n, r, TAny{}))
	default:
		f.exprStmt(noMethod(n.Name, goExpr(sv)))
	}
	f.leaveBlock(saved)
	f.indent--
	f.elseBlock()
	f.indent++
	f.sharedStringEdit(n, x, res)
	saved = f.enterBlock()
	f.noStrIndexSet = true
	var e expr
	if n.Block != nil && !f.lenient() { // user code calls no block on an untyped receiver
		e = expr{x: noMethod(n.Name, xOf(x)), typ: TVoid{}, stmt: true}
	} else {
		e = f.genExpr(n, nil)
	}
	f.noStrIndexSet = false
	if e.stmt || isVoid(e.typ) {
		f.exprStmt(nodeOf(e))
	} else {
		f.assignTo(goExpr(res), f.coerce(n, e, TAny{}))
	}
	f.leaveBlock(saved)
	f.indent--
	f.closeBlock()
	f.indent--
	f.closeBlock()
	f.emitStmtNote(assign([]ast.Expr{id("_")}, id(res)), "`x << a << b`: the chain reads x again, not this")
	return expr{x: goExpr(res), typ: TAny{}}
}

// sharedStringEdit is untypedStringEdit's arm for a mutable String, changed in place for every holder (decision 618).
// It leaves the else open for the call on anything else.
func (f *fctx) sharedStringEdit(n *parser.CallNode, x expr, res string) {
	str, sb, sv := f.cls("String"), f.newTmp(), f.newTmp()
	f.openIf(define([]ast.Expr{id(sb), id("ok")}, &ast.TypeAssertExpr{X: xOf(x), Type: goExpr("*StrBuf")}), leaf("ok"))
	f.indent++
	saved := f.enterBlock()
	args := callArgs(n)
	if strAppendNames[n.Name] {
		for _, a := range args {
			f.exprStmt(goCall(sb+".app", "", goCall("rbAppendArg", "", f.coerce(a, f.genExpr(a, nil), TAny{}))))
		}
		f.assignTo(goExpr(res), id(sb))
	} else {
		f.define(goExpr(sv), goCall(sb+".str", ""))
		f.emitStmt(assign([]ast.Expr{id("_")}, id(sv)))
		write := func(e expr) { f.exprStmt(goCall(sb+".replace", "", f.coerce(n, e, str))) }
		cur := &exprNode{Node: n.Receiver, e: expr{x: goExpr(sv), typ: str}}
		var r expr
		ok := false
		err := f.tryClean(func() {
			if n.Name == "[]=" {
				r, ok = f.stringIndexSet(n, args, goExpr(sv), write)
			} else {
				r, ok = f.stringBangOn(n, cur, write)
			}
		})
		switch {
		case err != nil || !ok:
			f.exprStmt(noMethod(n.Name, id(sb)))
		case r.noreturn:
			f.exprStmt(nodeOf(r))
		case n.Name == "replace" || n.Name == "clear":
			f.assignTo(goExpr(res), id(sb))
		case isOpt(r.typ) && n.Name != "slice!": // a bang edit answers its receiver, or nil when nothing changed
			f.openIf(nil, notNil(xOf(r)))
			f.indent++
			f.assignTo(goExpr(res), id(sb))
			f.indent--
			f.closeBlock()
		default:
			f.assignTo(goExpr(res), f.coerce(n, r, TAny{}))
		}
	}
	f.leaveBlock(saved)
	f.indent--
	f.elseBlock()
	f.indent++
}

// stringEditArgs reports `[]=` arguments only a String edit takes: Integer or Range indexes and a String value (a
// Hash's `h[file] = libs` keeps its own path).
func (f *fctx) stringEditArgs(args []parser.Node) bool {
	if len(args) < 2 || len(args) > 3 {
		return false
	}
	for i, a := range args {
		t := f.probeType(a, nil)
		if i == len(args)-1 {
			return isClass(t, "String")
		}
		if !isClass(t, "Integer") && !isClass(t, "Range") {
			return false
		}
	}
	return false
}

// stringIndexSet is a gem's `s[range] = v` / `s[i, n] = v` / `s[i] = v` (patchelf's `new_dynstr[i..j] = "..."`):
// s rebound to the edited String, the value v (decision 324).
func (f *fctx) stringIndexSet(n *parser.CallNode, args []parser.Node, cur ast.Expr, write func(expr)) (expr, bool) {
	str := f.cls("String")
	if len(args) < 2 || len(args) > 3 {
		return expr{}, false
	}
	var at expr
	f.probe(func() { at = f.genExpr(args[0], nil) })
	helper, idx := "__with_span", slices.Clone(args[:len(args)-1])
	switch {
	case isClass(at.typ, "Range") && len(args) == 2:
		helper = "__with_range"
	case isClass(at.typ, "Regexp") && len(args) == 2:
		helper = "__with_regexp"
	case isClass(at.typ, "String") && len(args) == 2:
		helper = "__with_string"
	case len(args) == 2:
		idx = append(idx, &exprNode{e: expr{x: goCall("Integer", "", intLit("1")), typ: f.cls("Integer"), lit: true}})
	}
	val := f.genExpr(args[len(args)-1], str)
	if !typeEq(val.typ, str) { // `h[k] = obj` of an untyped h that is a Hash at run time: a String only if it is one
		val = withNode(f.coerce(args[len(args)-1], val, TAny{}), TAny{})
	}
	vt, s0 := f.newTmp(), f.newTmp()
	f.define(goExpr(vt), goCall("String", "", f.coerce(args[len(args)-1], val, str)))
	f.define(goExpr(s0), goCall("String", "", cur))
	write(f.genMethodCall(n, expr{x: goExpr(s0), typ: str}, helper, append(idx, &exprNode{e: expr{x: goExpr(vt), typ: str}}), nil))
	return expr{x: goExpr(vt), typ: str}, true
}

// stringAppendBang is a gem's `s << x` or `s.concat(a, b)` (decision 172, 233): s rebound to the joined String.
func (f *fctx) stringAppendBang(n *parser.CallNode, lv parser.Node, args []parser.Node, cur func() ast.Expr, write func(expr)) (expr, bool) {
	str := f.cls("String")
	if len(args) == 0 || n.Name == "<<" && len(args) != 1 {
		return expr{}, false
	}
	acc := cur()
	owned := f.ownedAppend(lv)
	for _, arg := range args {
		a := f.genExpr(arg, nil)
		var code ast.Expr
		switch {
		case owned && n.Name != "append_as_bytes" && appendArgAtRunTime(a.typ) && !isOpt(a.typ): // an Integer is a codepoint, as on a mutable String
			code = callOf(ast.NewIdent("rbAppendArg"), f.coerce(arg, a, TAny{}))
		case n.Name == "append_as_bytes": // a String's bytes or an Integer's low byte
			code = callOf(ast.NewIdent("rbBytesArg"), f.coerce(arg, a, TAny{}))
		case typeEq(a.typ, TOpt{Elem: str}): // `s << nil` raises in MRI too
			code = callOf(ast.NewIdent("rbMustStr"), a.x)
		default:
			code = f.coerce(arg, a, str)
		}
		if owned {
			acc = callOf(ast.NewIdent("rbStrAppend"), f.appendBufRef(lv.(*parser.LocalVariableReadNode).Name), acc, code)
			continue
		}
		acc = callOf(selX(leaf("String"), "Op_plus"), acc, code)
	}
	write(expr{x: acc, typ: str})
	v := f.genExpr(lv, nil)
	return expr{x: v.x, typ: v.typ, stmt: true, done: true}, true
}

// stringSliceBang is a gem's `s.slice!(i, n)` or `s.slice!(range)` (decision 172, 233): the part taken, s rebound
// to the rest.
func (f *fctx) stringSliceBang(n *parser.CallNode, args []parser.Node, cur func() ast.Expr, write func(expr)) (expr, bool) {
	str := f.cls("String")
	if len(args) == 1 { // `buf.slice!(0..i)`: a Range's part, as String#[] takes it
		var at expr
		f.probe(func() { at = f.genExpr(args[0], nil) })
		helper := map[string]string{"Range": "__rest_of_slice", "Integer": "__rest_of_slice_at", "Regexp": "__rest_of_slice_re", "String": "__rest_of_slice_str"}
		tc, ok := at.typ.(TClass)
		if !ok || helper[tc.C.RubyName] == "" {
			return expr{}, false
		}
		s0, got := f.newTmp(), f.newTmp()
		f.define(goExpr(s0), cur())
		g := f.genMethodCall(n, expr{x: goExpr(s0), typ: str}, "[]", args, nil)
		f.define(goExpr(got), nodeOf(g))
		rest := f.genMethodCall(n, expr{x: goExpr(s0), typ: str}, helper[tc.C.RubyName], args, nil)
		write(rest)
		return expr{x: goExpr(got), typ: g.typ}, true
	}
	if len(args) != 2 {
		return expr{}, false
	}
	i := f.coerce(args[0], f.genExpr(args[0], f.cls("Integer")), f.cls("Integer"))
	k := f.coerce(args[1], f.genExpr(args[1], f.cls("Integer")), f.cls("Integer"))
	got, rest := f.newTmp(), f.newTmp()
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(got), goExpr(rest)}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("rbStrSliceBang", "", cur(), i, k)}})
	write(expr{x: goExpr(rest), typ: str})
	return expr{x: goExpr(got), typ: TOpt{Elem: str}}, true
}

// genOutBuffer is a gem's `io.read_nonblock(n, buf)` (readpartial, read, sysread): MRI fills buf in place; rugaroo's
// Strings do not change, so buf is rebound to what was read, which is also the call's value (decisions 172, 233).
func (f *fctx) genOutBuffer(n *parser.CallNode) (expr, bool) {
	args := callArgs(n)
	if !f.lenient() || len(args) != 2 || n.Receiver == nil || n.Block != nil {
		return expr{}, false
	}
	switch n.Name {
	case "read_nonblock", "readpartial", "read", "sysread":
	default:
		return expr{}, false
	}
	buf, write, ok := f.stringBangTarget(n, args[1])
	if !ok {
		return expr{}, false
	}
	if _, local := buf.(*parser.LocalVariableReadNode); local { // a parameter rebound before any read (staticcheck SA4009)
		f.discardStmt(xOf(f.genExpr(buf, nil)))
	}
	call := *n
	call.Arguments = &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: args[:1]}
	got := f.genExpr(&call, nil)
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(got))
	filled := expr{x: goExpr(tmp), typ: got.typ}
	switch str := f.cls("String"); { // at the end of the file the read is nil and MRI leaves the buffer empty
	case typeEq(got.typ, TOpt{Elem: str}):
		filled = expr{x: goCall("rbOutBuf", "", goIdentOr(tmp)), typ: str}
	case isAny(got.typ):
		filled.x = goCall("rbOutBufAny", "", goIdentOr(tmp))
	}
	write(filled)
	if _, local := buf.(*parser.LocalVariableReadNode); local { // read after, so the rebinding counts as used (SA4006)
		f.discardStmt(xOf(f.genExpr(buf, nil)))
	}
	return expr{x: goExpr(tmp), typ: got.typ}, true
}

// stringBangTarget is what a gem's String mutation rebinds (decision 172): a local, or (decision 233) an ivar
// (`@buffer.clear` in Homebrew's ReadlineNonblock), with the write that stores the new String.
func (f *fctx) stringBangTarget(n parser.Node, recv parser.Node) (parser.Node, func(expr), bool) {
	switch t := recv.(type) {
	case *parser.LocalVariableReadNode:
		return t, func(e expr) {
			f.assignLocal(n, t.Name, e, nil)
			f.narrowString(t.Name)
			if v := f.visibleLocal(t.Name); v != nil && f.lenient() { // `value.gsub!(re, ' ')` as a block's last use: MRI's edit is in place, ours a dead store
				f.discardStmt(goIdentOr(v.goName))
				f.writeEachSlot(t)
				if src := f.aliasSrc[f.localKey(t.Name)]; src != nil { // liquid's `previous_token = @nodelist.last; previous_token.rstrip!`
					if at, ok := f.elementTarget(src); ok {
						set := &parser.CallNode{Location: src.Location, Receiver: src.Receiver, Name: "[]=", Arguments: &parser.ArgumentsNode{
							Location: src.Location, Arguments: []parser.Node{at, &exprNode{Node: t, e: expr{x: goExpr(v.goName), typ: v.typ}}}}}
						f.emitSlotWrite(src, set)
					}
				}
			}
		}, true
	case *parser.InstanceVariableReadNode:
		return t, func(e expr) {
			typ := e.typ
			if f.discover && f.lenient() && f.c.findIvar(f.owner, t.Name) == nil { // the edit stores back what the ivar held, untyped: it declares nothing (decision 392)
				typ = TAny{}
			}
			iv := f.ivar(t, t.Name, typ)
			f.assignTo(f.ivarCode(iv), f.coerceSite("ivar "+iv.Name, n, e, iv.Type))
			f.markIvar(iv)
		}, true
	case *parser.CallNode:
		if f.freshString(t) { // `path.basename.to_s.delete_prefix!(x)`: nothing else sees the string, so only the value matters
			return t, func(expr) {}, true
		}
		if at, ok := f.elementTarget(t); ok { // kramdown's `item.value.last << result`: item.value[-1] = item.value[-1] + result
			return t, func(e expr) {
				set := &parser.CallNode{Location: t.Location, Receiver: t.Receiver, Name: "[]=", MessageLoc: t.MessageLoc,
					Arguments: &parser.ArgumentsNode{Location: t.Location, Arguments: []parser.Node{at, &exprNode{Node: t, e: e}}}}
				f.emitSlotWrite(t, set)
			}, true
		}
		if f.lenient() && f.attrTarget(t) { // kramdown's `item.value.sub!(re) { ... }`: item.value = item.value.sub(...) (decision 330)
			return t, func(e expr) {
				set := &parser.CallNode{Location: t.Location, Receiver: t.Receiver, Name: t.Name + "=", MessageLoc: t.MessageLoc,
					Arguments: &parser.ArgumentsNode{Location: t.Location, Arguments: []parser.Node{&exprNode{Node: t, e: e}}}}
				f.emitExprStmt(t, f.genExpr(set, nil))
			}, true
		}
	}
	return nil, nil, false
}

// emitSlotWrite emits set, src's `r[at] = edited`. An untyped r gets it only when it is an Array or a Hash at run time:
// those hold the String src returned, which MRI's edit changes; a StringScanner's or a String's `[i]` is a new String,
// which nothing else holds (kramdown's `name = @src[1]; name.downcase!`; decision 334).
func (f *fctx) emitSlotWrite(src *parser.CallNode, set *parser.CallNode) {
	if !isAny(stripOpt(f.probeType(src.Receiver, nil))) {
		f.emitExprStmt(src, f.genExpr(set, nil))
		return
	}
	r := f.genExpr(src.Receiver, nil)
	f.openIf(nil, goCall("rbSlotShared", "", xOf(r)))
	f.emitExprStmt(src, f.genExpr(set, nil))
	f.closeBlock()
}

// elementTarget is a gem's `r.last`, `r.first` or `r[i]` (i a literal or a local) on a re-readable r: an Array slot a
// String edit writes back, so the Array sees it as MRI's shared String would; another reference to that String does
// not (decision 136). at is the slot's index.
func (f *fctx) elementTarget(t *parser.CallNode) (at parser.Node, ok bool) {
	if !f.lenient() || t.Block != nil || !f.rereadable(t.Receiver) {
		return nil, false
	}
	args := callArgs(t)
	switch {
	case t.Name == "last" && len(args) == 0:
		at = &exprNode{Node: t, e: expr{x: goCall("Integer", "", &ast.UnaryExpr{Op: token.SUB, X: intLit("1")}), typ: f.cls("Integer"), lit: true}}
	case t.Name == "first" && len(args) == 0:
		at = &exprNode{Node: t, e: expr{x: goCall("Integer", "", intLit("0")), typ: f.cls("Integer"), lit: true}}
	case t.Name == "[]" && len(args) == 1:
		switch args[0].(type) {
		case *parser.IntegerNode, *parser.LocalVariableReadNode:
			at = args[0]
		default:
			return nil, false
		}
	default:
		return nil, false
	}
	rt := stripOpt(f.probeType(t.Receiver, nil))
	return at, isAny(rt) || isClass(rt, "Array")
}

// rereadable is an expression evaluated again for the write-back without a side effect: a local, an ivar, self, or
// an attribute reader of one.
func (f *fctx) rereadable(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.SelfNode:
		return true
	case *parser.CallNode:
		if (n.Name == "first" || n.Name == "last") && n.Arguments == nil && n.Block == nil { // `kids.first.value << "\n"`
			return f.rereadable(n.Receiver)
		}
		return f.attrTarget(n)
	}
	return false
}

// attrTarget is `r.name` with r a local, ivar or self whose class has a `name=` writer: an attribute a String edit
// can rebind, reading r again (no side effect) to write it.
func (f *fctx) attrTarget(t *parser.CallNode) bool {
	if t.Block != nil || len(callArgs(t)) > 0 || t.Receiver == nil || !isIdentMethod(t.Name) {
		return false
	}
	if !f.rereadable(t.Receiver) {
		return false
	}
	rt := stripOpt(f.probeType(t.Receiver, nil))
	if isAny(rt) { // kramdown's `last.value << text` on an untyped tree's child: written back by a dynamic name= call
		return f.c.anyClassHasAccessor(t.Name)
	}
	e := f.resolve(rt, t.Name+"=") // rt may be a generic method body's Self
	return e != nil && e.M.Owner != nil
}

// anyClassHasAccessor is whether some class has both `name` and `name=`. The scan per call was 26% of a large gem compile's CPU.
func (c *Compiler) anyClassHasAccessor(name string) bool {
	return c.accessorAny.get(c, name, func() bool {
		setter := name + "="
		return slices.ContainsFunc(c.classList, func(k *Class) bool { return k.lookup(setter) != nil && k.lookup(name) != nil })
	})
}

// freshAppend is a gem's `' ' * indent << "<" << tag << ">"`: appends onto a String nothing else holds (an operator's
// or interpolation's result), so the chain's value is the concatenation (decision 330). Not for an Integer operand
// (`s << 65` appends a codepoint).
func (f *fctx) freshAppend(n *parser.CallNode) (expr, bool) {
	if n.Name != "<<" || !f.lenient() || n.Block != nil || len(callArgs(n)) != 1 {
		return expr{}, false
	}
	str := f.cls("String")
	var acc expr
	switch r := n.Receiver.(type) {
	case *parser.CallNode:
		if r.Name == "<<" {
			inner, ok := f.freshAppend(r)
			if !ok {
				return expr{}, false
			}
			acc = inner
			break
		}
		if r.Name != "*" && r.Name != "+" && r.Name != "%" && !f.freshString(r) || !isClass(f.probeType(r, nil), "String") {
			return expr{}, false
		}
		acc = f.genExpr(r, str)
	case *parser.InterpolatedStringNode:
		acc = f.genExpr(r, str)
	case *parser.NumberedReferenceReadNode: // `$1 << pad` in a sub! block: each read of $1 is a new String (decision 334)
		if !isClass(stripOpt(f.probeType(r, nil)), "String") {
			return expr{}, false
		}
		acc = withNode(f.coerce(r, f.genExpr(r, nil), str), str)
	default:
		return expr{}, false
	}
	arg := callArgs(n)[0]
	at := f.probeType(arg, nil)
	if !isClass(at, "String") && !isAny(at) {
		return expr{}, false
	}
	a := f.genExpr(arg, str)
	return expr{x: methodCall(leaf("String"), "Op_plus", xOf(acc), f.coerce(arg, a, str)), typ: str}, true
}

// freshString: call returns a String no other reference holds, as MRI's do: `x.to_s` on a non-String, `s.dup`, `+s`,
// and a String's `tr`, `strip`, ... (Roda's `value.tr('-', '_').upcase!`).
func (f *fctx) freshString(call *parser.CallNode) bool {
	if call.Receiver != nil && freshStrCalls[call.Name] && isClass(f.probeType(call.Receiver, nil), "String") {
		return true
	}
	if call.Receiver == nil || call.Block != nil || len(callArgs(call)) > 0 {
		return false
	}
	switch call.Name {
	case "dup", "+@":
		return true
	case "to_s":
		rt := f.probeType(call.Receiver, nil)
		_, cls := rt.(TClass)
		return cls && !isClass(rt, "String")
	}
	return false
}

// readsIvar is an attr_reader, or a def that is one.
func readsIvar(m *Method) bool {
	if m.Node == nil {
		return true
	}
	_, ok := soleStmt(m.Node.Body).(*parser.InstanceVariableReadNode)
	return ok && m.Node.Parameters == nil
}
