package compiler

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// strBufDeny are calls on a mutable String that keep or change the receiver itself, beside what MRI's table (strRecvKept) lists.
var strBufDeny = setOf("force_encoding", "tap", "then", "yield_self", "clamp", "method", "public_method", "send", "public_send",
	"__send__", "instance_variable_get", "instance_variable_set", "instance_eval", "instance_exec", "extend", "singleton_class",
	"define_singleton_method", "to_enum", "enum_for", "each_char", "each_byte", "each_line", "each_grapheme_cluster",
	"each_codepoint", "upto", "encode!", "unicode_normalize!", "scrub!", "object_id=", "instance_variables", "display",
	"setbyte", "[]=", "insert", "prepend", "then", "freeze!", "unpack1!", "itself!", "presence")

// strSnapOwners are prelude classes whose methods read a String argument and keep none, where MRI's table does not say otherwise (decision 543, §3.2).
var strSnapOwners = setOf("String", "Symbol", "Integer", "Float", "Regexp", "MatchData", "Comparable")

var strSnapKernel = setOf("puts", "print", "p", "pp", "warn", "format", "sprintf", "printf", "Integer", "Float", "write", "<<")

// strArgReturned are methods MRI answers with an argument itself (`"a,b".partition(sep)[1]` is sep), beside strArgKept's shapes.
var strArgReturned = setOf("partition", "rpartition")

// strSnapReads compare or test their argument and keep nothing; equal? is not one: a snapshot has no identity to compare.
var strSnapReads = setOf("==", "!=", "eql?", "===", "=~", "!~", "is_a?", "kind_of?", "instance_of?", "<=>", "respond_to?")

// strContainerTable are the container methods a mutable String may be an element under (decision 543, §3.4).
var strContainerTable = setOf("<<", "push", "unshift", "insert", "[]", "[]=", "first", "last", "fetch", "pop", "shift",
	"each", "each_with_index", "size", "length", "empty?", "map", "select", "filter", "reject", "count", "sum", "dup",
	"each_with_object", "any?", "all?", "none?", "store", "each_value", "values", "key?", "keys", "each_key", "each_pair", "concat", "+", "reverse_each",
	"find", "detect", "clear", "join", "inspect", "to_s", "include?", "index", "==", "freeze", "frozen?", "equal?", "nil?", "at", "dig", "each_index", "delete_at", "delete", "slice", "take", "drop", "reverse", "compact")

// strErrorf is errorf for a flow the mutable-String rules refuse: marked like a proof error, so no untyped retry hides it.
func (f *fctx) strErrorf(n parser.Node, format string, args ...any) {
	_ = f.proofErrorf(nil, n, format, args...)
}

// strViewArgs compare their argument with the elements and keep neither: a plain String passes as a view (decision 543, S5).
var strViewArgs = setOf("include?", "index", "count", "member?", "find_index", "rindex")

func (f *fctx) strOn() bool {
	return f.c.strMut != nil && !f.lenient() && !f.f.isPrelude()
}

// strSnap is a mutable String's bytes as a plain String, for a reader that keeps nothing (decision 543, the S cuts).
func (f *fctx) strSnap(e expr) expr {
	switch t := e.typ.(type) {
	case TStrBuf:
		f.strCheckCut()
		return expr{x: methodCall(xOf(e), "str"), typ: f.cls("String")}
	case TOpt:
		if isStrBuf(t.Elem) {
			f.strCheckCut()
			return expr{x: goCall("rbStrBufOpt", "", xOf(e)), typ: TOpt{Elem: f.cls("String")}}
		}
	case TAny, TClass, TFunc, TNil, TTuple, TUnion, TVar, TVoid:
	}
	return e
}

// strFreshWrap builds an allocation site the analysis chose as a *StrBuf (decision 543, W1).
func (f *fctx) strFreshWrap(n parser.Node, e expr) expr {
	m := f.c.strMut
	if e, ok := f.looseStr(n, e); ok {
		return e
	}
	if f.lenient() && isClass(stripOpt(e.typ), "String") && f.c.ownStrLeaves(f.f, n) { // an edit's statement is emitted already: e's flags stay
		if isOpt(e.typ) {
			e.x = goCall("rbStrShare", "", f.coerce(n, e, TAny{}))
		} else {
			e.x = goCall("any", "", goCall("rbStrBuf", "", xOf(e)))
		}
		e.typ = TAny{}
		return e
	}
	if f.lenient() && f.f != nil && isAny(e.typ) && !e.stmt && untypedCopy(n) && f.c.hasSharedStrs() { // `s = c.dup; change(s)`: the copy is made to be changed (decision 661)
		return expr{x: goCall("rbStrShare", "", xOf(e)), typ: TAny{}}
	}
	if f.gemFreshStr(n, e) {
		return expr{x: goCall("any", "", goCall("rbStrBuf", "", xOf(e))), typ: TAny{}}
	}
	if m != nil && f.f != nil && isStrBuf(stripOpt(e.typ)) && f.strCheckOn() { // a site the walk could not type (`h.delete(k)`) that is already a container's *StrBuf
		f.c.strCheck.wrapped[strKeyOf(f.f, n)] = true
	}
	if m == nil || f.f == nil || !isClass(e.typ, "String") {
		return e
	}
	switch n.(type) {
	case *parser.StringNode, *parser.InterpolatedStringNode, *parser.CallNode, *parser.CallOperatorWriteNode, *parser.InstanceVariableOperatorWriteNode, *parser.LocalVariableOperatorWriteNode:
	default:
		return e
	}
	k := strKeyOf(f.f, n)
	if !m.fresh[k] {
		return e
	}
	if c, ok := n.(*parser.CallNode); ok && c.Receiver != nil && c.Name != "+@" && !f.freshCallee(c) { // W1 by the resolved callee, not the name
		f.strErrorf(n, "undefined method << for String: `%s` is appended to through an alias, so rugaroo shares it as a mutable String (decision 543), but it may hold the String from `%s`, which something else may still hold; start it fresh (`+\"\"`, `String.new`, or `.dup`) and append to that", m.why[k], firstLine(f.f.text(n.GetLocation())))
	}
	if f.strCheckOn() {
		f.c.strCheck.wrapped[k] = true
	}
	if f.pass == 2 {
		f.c.warn(f.f, n, "`%s` is a mutable String (*StrBuf): appended to through `%s` (decision 543)", strings.TrimSpace(firstLine(f.f.text(n.GetLocation()))), m.why[k])
	}
	if m.frozen[k] {
		name := fmt.Sprintf("rbLitBuf_%d", len(f.c.strLitBufs))
		if got, ok := f.c.strLitBufs[k]; ok {
			name = got
		} else {
			if f.c.strLitBufs == nil {
				f.c.strLitBufs = map[strKey]string{}
			}
			f.c.strLitBufs[k] = name
		}
		f.c.addPkgVar(fmt.Sprintf("var %s = &StrBuf{b: []byte(%s), frozen: true}", name, e.src()))
		return expr{x: goExpr(name), typ: TStrBuf{}}
	}
	if srcIs(e.x, `""`) || srcIs(e.x, `String.Op_pos(String(""))`) {
		return expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: ast.NewIdent("StrBuf"), Elts: []ast.Expr{}}}}, typ: TStrBuf{}}
	}
	return expr{x: goCall("rbStrBuf", "", xOf(e)), typ: TStrBuf{}}
}

// looseOn: this is user code of a program that holds mutable Strings untyped (decision 619).
func (f *fctx) looseOn() bool { return f.c.strLooseOn && f.f != nil && !f.f.isPrelude() }

// looseDynEdit: this edit without a block of a String held untyped is a dynamic call, whose dispatcher changes it in
// place (sharedStrArm). As one expression it runs at its turn among the operands around it (decision 619).
func (f *fctx) looseDynEdit(n *parser.CallNode) bool {
	return f.looseOn() && !f.lenient() && n.Block == nil && isEditName(n.Name) && isAny(stripOpt(f.probeType(n.Receiver, nil)))
}

// noteStrEdit notes an edit by the program's own code of a receiver held untyped while Strings are values: were it one,
// the call would raise NoMethodError, so untypedEdits asks whether a String reaches it (decision 642).
func (f *fctx) noteStrEdit(n parser.Node, name string) {
	c, ok := n.(*parser.CallNode)
	if !ok || c.Receiver == nil || c.Block != nil || f.c.strLooseOn || f.pass != 2 || f.lenient() || f.f == nil || f.f.isPrelude() || !isEditName(name) {
		return
	}
	if k := strKeyOf(f.f, c.Receiver); !slices.Contains(f.c.strEdits, k) {
		f.c.strEdits = append(f.c.strEdits, k)
	}
}

// looseStr is a String the typed analysis could not share, made here: a *StrBuf held untyped, as a gem's (decision 619).
func (f *fctx) looseStr(n parser.Node, e expr) (expr, bool) {
	if !f.c.strLooseOn || f.f == nil || !isClass(e.typ, "String") && !isAny(e.typ) {
		return e, false
	}
	frozen, ok := f.c.strSites[strKeyOf(f.f, n)]
	if c, call := n.(*parser.CallNode); !ok || call && c.Receiver != nil && c.Name != "+@" && !f.freshCallee(c) {
		return e, false
	}
	if f.pass == 2 {
		f.c.warn(f.f, n, "`%s` is a mutable String whose uses rugaroo cannot type, so calls on it are dynamic (decision 619)", strings.TrimSpace(firstLine(f.f.text(n.GetLocation()))))
	}
	x := goCall("rbStrBuf", "", xOf(e))
	if isAny(e.typ) { // a call on one: `up = s.upcase; up << "!"`
		return expr{x: goCall("rbStrShare", "", xOf(e)), typ: TAny{}}, true
	}
	if c, call := n.(*parser.CallNode); call && f.c.keepsFrozen(c) { // of a String the walk did not follow
		if clone, ok := xOf(e).(*ast.CallExpr); ok && len(callArgs(c)) == 0 && len(clone.Args) == 2 {
			x = goCall("rbStrBufClone", "", clone.Args[0])
		} else {
			frozen = true
		}
	}
	if frozen {
		x = goCall("rbStrBuf("+e.src()+").freeze", "")
	}
	return expr{x: goCall("any", "", x), typ: TAny{}}, true
}

// gemFreshStr reports a new String gem code makes to change later (`String.new`, `+""`, `"".dup`): a *StrBuf held
// untyped, so every holder sees an append as in MRI, whatever path the value takes (decision 618).
func (f *fctx) gemFreshStr(n parser.Node, e expr) bool {
	return f.lenient() && f.f != nil && isClass(e.typ, "String") && f.c.gemFreshSite(f.f, n)
}

// untypedCopy is `x.dup` or `+x`.
func untypedCopy(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	return ok && c.Receiver != nil && c.Block == nil && len(callArgs(c)) == 0 && (c.Name == "dup" || c.Name == "+@")
}

// gemFreshSite is gemFreshStr's syntax, which the type graph asks too: both must call the same sites untyped.
func (c *Compiler) gemFreshSite(file *File, n parser.Node) bool {
	return file != nil && c.gemFile(file) && freshSite(n) && !c.ownStrsOf(file).sites[strKeyOf(file, n)]
}

// freshSite is a new String made to be changed.
func freshSite(n parser.Node) bool {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Receiver == nil || call.Block != nil {
		return false
	}
	switch call.Name {
	case "new":
		k, ok := call.Receiver.(*parser.ConstantReadNode)
		return ok && k.Name == "String"
	case "+@", "dup", "b":
		_, lit := call.Receiver.(*parser.StringNode)
		return lit
	}
	return false
}

// gemTakesStr notes a user's new String (`s = +""`) passed to a gem parameter the walk does not prove only read: the
// compile runs again with s a mutable String and the parameter untyped, so the gem's appends reach s (decision 618).
func (f *fctx) gemTakesStr(an parser.Node, m *Method, p Param, a expr) {
	if isAny(p.Type) && isClass(a.typ, "String") && f.userAppends(m, p.Name) {
		_ = f.proofErrorf(an, an, "`%s` appends to `%s`, which it takes untyped (decision 619)", m, f.f.text(an.GetLocation()))
		return
	}
	if !f.gemCall(m) || !isClass(a.typ, "String") || !isAny(p.Type) && !isClass(stripOpt(p.Type), "String") {
		return
	}
	if i := strParamIndex(m, p.Name); i >= 0 && !p.Rest && f.c.strFamilyUse(m, i).use == strUseRead {
		return
	}
	if f.freshHeld(an) != nil {
		f.gemMayChange(an, m, p)
	}
}

// userAppends reports a user's method, called from user code, whose body appends to its parameter name.
func (f *fctx) userAppends(m *Method, name string) bool {
	if name == "" || f.pass != 2 || f.lenient() || f.c.strSeen == nil || m == nil || m.Node == nil || m.File == nil || m.File.isPrelude() || f.c.gemFile(m.File) || f.f == nil || f.f.isPrelude() {
		return false
	}
	return anyNode(m.Node.Body, func(n parser.Node) bool {
		c, ok := n.(*parser.CallNode)
		if !ok || !strAppendFamily[c.Name] {
			return false
		}
		lv, ok := c.Receiver.(*parser.LocalVariableReadNode)
		return ok && lv.Name == name
	})
}

// gemTakesHeld is gemTakesStr for the new Strings a gem call's literals hold: `new({ append: s })`, `new(out: s)`,
// `list([s])`, a rest argument, and a local written as such a literal.
func (f *fctx) gemTakesHeld(m *Method, args []parser.Node) {
	if !f.gemCall(m) {
		return
	}
	param := func(ok func(Param) bool) (p Param) {
		if i := slices.IndexFunc(m.Params, ok); i >= 0 {
			p = m.Params[i]
		}
		return p
	}
	for i, a := range args {
		name := strParamName(m, i)
		if name != "" && f.freshHeld(a) != nil { // take's
			continue
		}
		p := param(func(p Param) bool { return name != "" && p.Name == name || name == "" && p.Rest })
		if kw, ok := a.(*parser.KeywordHashNode); ok && m.hasKeywords() {
			for _, el := range kw.Elements {
				as, ok := el.(*parser.AssocNode)
				if !ok {
					continue
				}
				kp := param(func(p Param) bool {
					k, ok := as.Key.(*parser.SymbolNode)
					return ok && p.Keyword && p.Name == k.Unescaped.Value
				})
				f.eachHeld(as.Value, 0, func(s parser.Node) { f.gemMayChange(s, m, kp) })
			}
			continue
		}
		f.eachHeld(a, 0, func(s parser.Node) { f.gemMayChange(s, m, p) })
	}
}

// gemCall: this is user code, being emitted, and m is a gem's.
func (f *fctx) gemCall(m *Method) bool {
	return f.pass == 2 && !f.lenient() && f.f != nil && !f.f.isPrelude() && !f.c.gemFile(f.f) && m != nil && m.File != nil && f.c.gemFile(m.File)
}

// freshHeld is n when it is a new String made to be changed, or a local holding one.
func (f *fctx) freshHeld(n parser.Node) parser.Node {
	if lv, ok := n.(*parser.LocalVariableReadNode); ok && f.localWrite(lv.Name, freshSite) != nil || freshSite(n) {
		return n
	}
	return nil
}

// eachHeld calls fn with each new String n holds as a literal's element, or a local's literal's.
func (f *fctx) eachHeld(n parser.Node, depth int, fn func(parser.Node)) {
	if s := f.freshHeld(n); s != nil {
		fn(s)
		return
	}
	switch n := n.(type) {
	case *parser.HashNode:
		for _, el := range n.Elements {
			f.eachHeld(el, depth, fn)
		}
	case *parser.KeywordHashNode:
		for _, el := range n.Elements {
			f.eachHeld(el, depth, fn)
		}
	case *parser.AssocNode:
		f.eachHeld(n.Value, depth, fn)
	case *parser.ArrayNode:
		for _, el := range n.Elements {
			f.eachHeld(el, depth, fn)
		}
	case *parser.LocalVariableReadNode:
		lit := f.localWrite(n.Name, func(v parser.Node) bool {
			switch v.(type) {
			case *parser.HashNode, *parser.ArrayNode:
				return true
			}
			return false
		})
		if lit != nil && depth < 3 {
			f.eachHeld(lit, depth+1, fn)
		}
	}
}

// gemMayChange seeds s, or warns that the gem gets a copy when the analysis refused it before.
func (f *fctx) gemMayChange(s parser.Node, m *Method, p Param) {
	if isStrBuf(stripOpt(f.probeType(s, nil))) { // the seeded compile: shared already
		return
	}
	if f.c.strSoft == strSoftOff || f.c.strSeen == nil || slices.Contains(f.c.strCopy, strKeyOf(f.f, s)) {
		f.c.warn(f.f, s, "`%s` may change `%s`, which rugaroo cannot share here: it gets a copy (decision 618)", m, f.f.text(s.GetLocation()))
		return
	}
	f.c.strGem[p.Pending] = true // "" for a parameter with a type of its own: the program shares Strings all the same
	_ = f.proofErrorf(s, s, "`%s` may change `%s` (decision 618)", m, f.f.text(s.GetLocation()))
}

// localWrite is the value of a write of the local that ok takes, or nil.
func (f *fctx) localWrite(name string, ok func(parser.Node) bool) (v parser.Node) {
	if f.scopeRoot == nil {
		return nil
	}
	anyNode(f.scopeRoot, func(n parser.Node) bool {
		if w, is := n.(*parser.LocalVariableWriteNode); is && w.Name == name && ok(w.Value) {
			v = w.Value
		}
		return v != nil
	})
	return v
}

// gemFreshText finds a file that may hold a gemFreshSite, before any body is compiled.
var gemFreshText = regexp.MustCompile(`\bString\.new\b|\+["']|["']\.(dup|b)\b`)

// hasSharedStrs is whether gem code may make a mutable String held untyped, so untyped reads must open one.
func (c *Compiler) hasSharedStrs() bool {
	if len(c.strGem) > 0 || c.strLooseOn {
		return true
	}
	return c.sharedStrs.get(func() bool {
		return slices.ContainsFunc(c.userFiles, func(uf *File) bool { return c.gemFile(uf) && gemFreshText.Match(uf.Src) })
	})
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// strCoerce is the one place a mutable String changes flavor (decision 543, §2.4): anything untagged is a compile error.
func (f *fctx) strCoerce(n parser.Node, e expr, to Type) (ast.Expr, bool) {
	switch {
	case typeEq(e.typ, to):
		return e.x, true
	case isNil(e.typ) && !isStrBuf(to):
		return nil, false
	case f.pass != 2: // the analysis pass joins what a local is assigned; the emitting pass checks every flavor change
		return e.x, true
	case isNil(e.typ):
		f.strErrorf(n, "nil reaches a String appended to through an alias (decision 543), which may not be nil here; start it fresh (`+\"\"`)")
	}
	if o, ok := e.typ.(TOpt); ok && isStrBuf(o.Elem) && isStrBuf(to) { // a String!? where a String! is taken: decision 20's error, or checked under --nil-check=runtime, as a plain String? is
		if f.nilAt(n) {
			return f.nilUnwrap(n, e, to).x, true
		}
		f.nilErrorf(n, "possibly-nil %s where %s is expected; check it first (`if x`, `x ||= ...`, `return unless x`)", e.typ, to)
	}
	if o, ok := to.(TOpt); ok && isStrBuf(o.Elem) && isStrBuf(e.typ) {
		return e.x, true // a String!? is a *StrBuf, nil its nil (decision 360's leaf rule)
	}
	if isStrBuf(to) && isClass(e.typ, "String") {
		if f.strViewOK > 0 { // a container's compare operand, read and dropped: no place holds the wrapper
			return goCall("rbStrBufView", "", e.x), true
		}
		f.strErrorf(n, "undefined method << for String: a String that something else may hold reaches a String appended to through an alias (decision 543), which rugaroo shares as a mutable String; start it fresh (`+\"\"`, `String.new` or `.dup`)")
	}
	if isAny(to) && f.goesUntyped(e.typ) {
		return goCall("any", "", e.x), true
	}
	if isStrBuf(stripOpt(e.typ)) {
		if f.strSnapOK > 0 && !holdsStrBuf(to) {
			return f.coerce(n, f.strSnap(e), to), true
		}
		f.strRefuseSink(n, to)
	}
	if f.strSnapOK > 0 && isAny(to) && (isClass(e.typ, "Array") || isClass(e.typ, "Hash")) {
		return nil, false // printed or inspected: the container is read through rbUnbox, which opens each String to its snapshot
	}
	if _, tuple := e.typ.(TTuple); tuple || isUnion(e.typ) || isUnion(to) { // code U
		f.strErrorf(n, "a String appended to through an alias (decision 543) is held in %s here, which mutable Strings do not support yet; keep the String in its own variable", e.typ)
	}
	f.strErrorf(n, "mutable String flow not followed: %s -> %s (decision 543)", e.typ, to)
	return nil, false
}

// goesUntyped: a mutable String, or a Hash or Array of them, may be held untyped, as untyped reads and gem code open one (decision 618).
func (f *fctx) goesUntyped(t Type) bool {
	return f.strSnapOK == 0 && f.c.hasSharedStrs() && (isStrBuf(t) || isClass(t, "Hash") || isClass(t, "Array"))
}

// strRuntimeSigs are the methods the runtime calls through a Go interface with a plain String in its signature (code P).
var strRuntimeSigs = setOf("to_s", "inspect", "message", "to_str", "hash", "<=>", "==", "each")

// strRefuseSink is the compile error for a mutable String where a plain one is taken: untyped (code D), a method the runtime calls with a fixed signature (P), or a place the analysis did not reach.
func (f *fctx) strRefuseSink(n parser.Node, to Type) {
	if isAny(to) || isUnion(to) {
		f.strErrorf(n, "a mutable String (appended to through an alias, decision 543) reaches an untyped value here, which rugaroo does not follow; pass a copy (`.dup`) or annotate the value `#: String`")
	}
	if m := f.m; m != nil && strRuntimeSigs[m.Name] && m.File != nil && !m.File.isPrelude() {
		f.strErrorf(n, "a String appended to through an alias (decision 543) reaches the value of `%s` here, and the runtime calls `%s` expecting a plain String; return a copy (`.dup`)", m, m.Name)
	}
	f.strErrorf(n, "mutable String flow not followed: a String appended to through an alias (decision 543) reaches a %s here that the analysis did not make mutable; pass a copy (`.dup`)", to)
}

// strArgSnap: m reads its String arguments and keeps none, so a mutable String passes its snapshot (decision 543, S1).
func (f *fctx) strArgSnap(n parser.Node, m *Method, p Param, held bool) bool {
	ok, did := f.strArgRule(m, p)
	if held && ok && strings.Contains(did, "walk only") { // the walk reads p as a String: of a container it would miss an element kept
		ok, did = false, "refused: a container of mutable Strings, which the walk does not follow"
	}
	f.strReach(m, p.Name, did)
	if !ok && isAny(p.Type) && f.c.hasSharedStrs() && m != nil && m.File != nil && f.c.gemFile(m.File) {
		return false // it goes in by reference (decision 618)
	}
	if !ok && !held && n != nil && f.pass == 2 && m != nil && m.File != nil && (m.File.isPrelude() || f.c.gemFile(m.File)) && (isClass(stripOpt(p.Type), "String") || isAny(p.Type)) { // code K: coerce would refuse it anyway, without naming the method
		f.strErrorf(n, "a String appended to through an alias (decision 543) reaches `%s`'s parameter `%s`, which may keep, return or change it (%s); pass a copy (`.dup`)", f.c.frameLabel(m), p.Name, strings.TrimPrefix(did, "refused: "))
	}
	return ok
}

// strArgRule answers from MRI's table first, then the walk of a Ruby body, then the hand list for what neither sees.
func (f *fctx) strArgRule(m *Method, p Param) (bool, string) {
	if m == nil || m.File == nil || mentionsVar(p.Type) {
		return false, "refused: no method or a type variable"
	}
	if !m.File.isPrelude() && !f.c.gemFile(m.File) {
		return false, "refused: user method"
	}
	if strArgKept[f.strArgShape] != "" || strArgReturned[m.Name] {
		return false, "refused: MRI keeps or returns the argument"
	}
	v := strVerdict{strUseUnknown, "a rest or keyword parameter"}
	if i := strParamIndex(m, p.Name); i >= 0 {
		v = f.c.strFamilyUse(m, i)
	}
	hand := m.File.isPrelude() && strArgHand(m)
	switch v.use {
	case strUseRead:
		if hand {
			return true, "snapshot: walk and hand list"
		}
		if m.File.isPrelude() { // the prelude's body is rugaroo's, not MRI's: there the walk may refuse, never permit (decision 543, §10.1)
			return false, "refused: a prelude reader outside the hand list"
		}
		return true, "snapshot: walk only"
	case strUseGo:
		if hand {
			return true, "snapshot: hand list (Go body)"
		}
		return false, "refused: Go body outside the hand list"
	case strUseKeeps, strUseUnknown:
	}
	if hand {
		return true, "snapshot: hand list OVER the walk (" + v.why + ")"
	}
	return false, "refused: " + v.why
}

// strArgHand is the allow list by owner, for %x{} bodies and for what the walk refuses but reading the source clears.
func strArgHand(m *Method) bool {
	if m.Owner == nil {
		return strSnapKernel[m.Name]
	}
	owner := m.Owner
	if owner.metaOf != nil {
		owner = owner.metaOf
	}
	if strings.HasPrefix(owner.RubyName, "Minitest::") { // an assertion reads its operands: never assert_same, whose snapshot has no identity (decision 543, S6)
		return (strings.HasPrefix(m.Name, "assert") || strings.HasPrefix(m.Name, "refute")) && !strings.HasSuffix(m.Name, "same")
	}
	switch owner.RubyName {
	case "Kernel", "Object", "IO", "BasicObject", "Module", "Class":
		return strSnapKernel[m.Name] || strSnapReads[m.Name]
	case "Array":
		return m.Name == "join" // its separator (#305)
	}
	return strSnapOwners[owner.RubyName] && m.Name != "initialize" && m.Name != "new"
}

// strBangs are String's in-place edits a mutable String runs as its plain method's result replacing the contents
// (decision 573): "nil" ones answer nil when nothing changed, as MRI's; "self" ones always answer the String.
var strBangs = map[string]string{
	"capitalize!": "nil", "chomp!": "nil", "chop!": "nil", "downcase!": "nil", "swapcase!": "nil", "upcase!": "nil",
	"gsub!": "nil", "sub!": "nil", "lstrip!": "nil", "rstrip!": "nil", "strip!": "nil", "squeeze!": "nil", "delete!": "nil",
	"tr!": "nil", "tr_s!": "nil", "delete_prefix!": "nil", "delete_suffix!": "nil",
	"scrub!": "self", "encode!": "self", "unicode_normalize!": "self", "reverse!": "self", "succ!": "self", "next!": "self",
	"bytesplice": "self",
}

// strBangPlain is the method whose result an in-place edit's contents become: upcase! is upcase.
func strBangPlain(name string) string {
	if name == "bytesplice" {
		return "__bytespliced"
	}
	return strings.TrimSuffix(name, "!")
}

// strEditNames are the edits whose value is not the String: `s[i] = v` answers v, `s.slice!(i)` the removed part.
var strEditNames = setOf("[]=", "slice!")

// strBufBang is `buf.upcase!`: upcase of the snapshot, then the contents replaced (MRI's frozen check first).
func (f *fctx) strBufBang(n *parser.CallNode, recv expr, args []parser.Node) (expr, bool) {
	kind := strBangs[n.Name]
	if kind == "" && !strEditNames[n.Name] || n.Block != nil {
		return expr{}, false
	}
	recv = f.strBufRecvNN(n, recv)
	r := f.newTmp()
	f.define(goExpr(r), nodeOf(recv))
	if strEditNames[n.Name] { // as a gem's rebinding edit (decision 172), written back into the shared contents
		cur := func() ast.Expr { return methodCall(id(r), "str") }
		write := func(e expr) { f.exprStmt(methodCall(goExpr(r), "replace", xOf(e))) }
		if n.Name == "slice!" {
			return f.stringSliceBang(n, args, cur, write)
		}
		return f.stringIndexSet(n, args, cur(), write)
	}
	asks := f.bangAsks(n, args)
	n = f.bangArgs(n)
	args = callArgs(n)
	plain := *n
	plain.Name = strBangPlain(n.Name)
	nv := f.strLate(&plain, expr{x: goExpr(r), typ: TStrBuf{}}, args)
	if !typeEq(nv.typ, f.cls("String")) {
		f.strErrorf(n, "%s on a mutable String: %s answers %s, not a String (decision 573)", n.Name, plain.Name, nv.typ)
	}
	if kind == "self" {
		return expr{x: methodCall(goExpr(r), "replace", xOf(nv)), typ: TStrBuf{}}, true
	}
	if asks != "" {
		return expr{x: methodCall(goExpr(r), "bang"+asks, xOf(nv), f.coerce(n, f.genExpr(args[0], nil), TAny{})), typ: TOpt{Elem: TStrBuf{}}}, true
	}
	return expr{x: methodCall(goExpr(r), "bang", xOf(nv)), typ: TOpt{Elem: TStrBuf{}}}, true
}

// strBufCall compiles a call on a mutable String: an append or identity on the pointer, else a read of its snapshot.
func (f *fctx) strBufCall(n *parser.CallNode, recv expr) expr {
	if e, ok := f.strBufBang(n, recv, callArgs(n)); ok {
		return e
	}
	recv = f.strBufRecv(n, recv)
	args := callArgs(n)
	if e, ok := f.strBufAppend(n, recv, args); ok {
		return e
	}
	if e, ok := f.strBufSelf(n, recv, args); ok {
		return e
	}
	f.strRecvCheck(n, len(args))
	return f.strLate(n, recv, args)
}

// strBufRecv refuses what a mutable receiver does not support, and opens a nil-able one with MRI's NoMethodError for nil.
func (f *fctx) strBufRecv(n *parser.CallNode, recv expr) expr {
	if n.Block != nil {
		f.strErrorf(n, "undefined method %s for String: the String is appended to through an alias (decision 543) and may change while %s reads it; iterate over a copy (`.dup`)", n.Name, n.Name)
	}
	if strBufDeny[n.Name] || strings.HasSuffix(n.Name, "!") && n.Name != "!" {
		f.strErrorf(n, "undefined method %s for String: the String is appended to through an alias (decision 543), and %s keeps or changes the String itself, which mutable Strings do not support yet; call it on a copy (`.dup`)", n.Name, n.Name)
	}
	return f.strBufRecvNN(n, recv)
}

// strBufRecvNN opens a nil-able mutable receiver with MRI's NoMethodError for nil.
func (f *fctx) strBufRecvNN(n *parser.CallNode, recv expr) expr {
	if !isOpt(recv.typ) {
		return recv
	}
	if n.IsSAFE_NAVIGATION() {
		f.strErrorf(n, "&.%s on a mutable String that may be nil is not supported yet (decision 543)", n.Name)
	}
	return expr{x: goCall("rbStrBufNN", "", xOf(recv), strLit(n.Name)), typ: TStrBuf{}}
}

// strAppArg is the String an argument of an append on a mutable String adds.
func (f *fctx) strAppArg(n *parser.CallNode, a parser.Node) ast.Expr {
	if isSplat(a) {
		f.strErrorf(a, "a splat argument to String#%s is not supported", n.Name)
	}
	if x, ok := f.binByte(n.Receiver, a, n.Name); ok {
		return x
	}
	x := f.genExpr(a, nil)
	str := f.cls("String")
	switch {
	case isStrBuf(x.typ):
		return callOf(selX(x.x, "str"))
	case typeEq(x.typ, str):
		return x.x
	case typeEq(x.typ, TOpt{Elem: str}):
		return callOf(ast.NewIdent("rbMustStr"), x.x)
	case isUnknown(x.typ) && f.c.unknownNow(): // an inference round: the argument's type is not settled yet
		return callOf(ast.NewIdent("String"), strLit(""))
	case appendArgAtRunTime(x.typ):
		return callOf(ast.NewIdent("rbAppendArg"), f.coerce(a, x, TAny{}))
	}
	f.errorf(a, "String#%s takes a String here, not %s (append an Integer codepoint as i.chr(Encoding::UTF_8))", n.Name, x.typ)
	return nil
}

// strBufAppend is the append family on a mutable String: in place, its value the String itself.
func (f *fctx) strBufAppend(n *parser.CallNode, recv expr, args []parser.Node) (expr, bool) {
	switch n.Name {
	case "<<", "replace":
		if len(args) != 1 {
			f.strErrorf(n, "wrong number of arguments for String#%s", n.Name)
		}
		if x, ok := f.binByte(n.Receiver, args[0], n.Name); ok {
			return expr{x: methodCall(xOf(recv), "app", x), typ: TStrBuf{}}, true
		}
		if n.Name == "<<" && isClass(f.probeType(args[0], nil), "Integer") {
			return expr{x: methodCall(xOf(recv), "appInt", xOf(f.genExpr(args[0], nil))), typ: TStrBuf{}}, true
		}
		method := map[string]string{"<<": "app", "replace": "replace"}[n.Name]
		return expr{x: methodCall(xOf(recv), method, f.strAppArg(n, args[0])), typ: TStrBuf{}}, true
	case "concat", "append_as_bytes":
		r := f.newTmp()
		f.define(goExpr(r), nodeOf(recv))
		tmps := make([]string, len(args))
		for i, a := range args { // MRI's concat reads every argument before it appends
			tmps[i] = f.newTmp()
			code := ast.Expr(callOf(ast.NewIdent("rbBytesArg"), f.coerce(a, f.strSnap(f.genExpr(a, nil)), TAny{})))
			if n.Name == "concat" {
				code = f.strAppArg(n, a)
			}
			f.define(goExpr(tmps[i]), goCall("String", "", code))
		}
		for _, t := range tmps {
			f.exprStmt(methodCall(goExpr(r), "app", goExpr(t)))
		}
		return expr{x: goExpr(r), typ: TStrBuf{}, done: true}, true
	case "clear":
		return expr{x: methodCall(xOf(recv), "clear"), typ: TStrBuf{}}, true
	}
	return expr{}, false
}

// strBufSelf is what a mutable String answers about the object itself: identity, freezing, copies.
func (f *fctx) strBufSelf(n *parser.CallNode, recv expr, args []parser.Node) (expr, bool) {
	str, boolean := f.cls("String"), f.cls("Boolean")
	if n.Name == "clone" && f.c.keepsFrozen(n) {
		var frozen ast.Expr = selX(xOf(recv), "frozen")
		if len(args) > 0 {
			frozen = ast.NewIdent("true")
		}
		return expr{x: methodCall(xOf(recv), "copyOf", frozen), typ: TStrBuf{}}, true
	}
	if len(args) > 0 {
		if n.Name == "equal?" && len(args) == 1 {
			return f.strBufEqual(n, recv, args[0]), true
		}
		return expr{}, false
	}
	switch n.Name {
	case "freeze":
		return expr{x: methodCall(xOf(recv), "freeze"), typ: TStrBuf{}}, true
	case "frozen?":
		return expr{x: goCall("Boolean", "", selX(xOf(recv), "frozen")), typ: boolean}, true
	case "to_s", "to_str", "itself":
		return expr{x: recv.x, typ: TStrBuf{}}, true
	case "+@":
		return expr{x: methodCall(xOf(recv), "uplus"), typ: TStrBuf{}}, true
	case "object_id", "__id__":
		return expr{x: goCall("rbStrBufID", "", xOf(recv)), typ: f.cls("Integer")}, true
	case "dup":
		return expr{x: goCall("rbStrClone", "", methodCall(xOf(recv), "str")), typ: str}, true
	case "clone":
		return expr{x: methodCall(xOf(recv), "cloneStr"), typ: str}, true
	}
	return expr{}, false
}

// strBufEqual is `buf.equal?(x)`: a pointer compare with another mutable String, never true of anything else.
func (f *fctx) strBufEqual(n *parser.CallNode, recv expr, a parser.Node) expr {
	x := f.genExpr(a, nil)
	if isStrBuf(x.typ) {
		return expr{x: goCall("Boolean", "", &ast.BinaryExpr{X: xOf(recv), Op: token.EQL, Y: xOf(x)}), typ: f.cls("Boolean")}
	}
	if holdsStrBuf(x.typ) {
		f.strErrorf(n, "equal? of a mutable String and %s is not supported yet (decision 543)", x.typ)
	}
	return expr{x: goCall("rbNever", "", xOf(recv), f.coerce(a, x, TAny{})), typ: f.cls("Boolean")}
}

// strLate snapshots the receiver after the arguments ran: an argument may append to it, and MRI's method sees that.
func (f *fctx) strLate(n *parser.CallNode, recv expr, args []parser.Node) expr {
	snap := expr{x: methodCall(xOf(recv), "str"), typ: f.cls("String")}
	if len(args) == 0 || allPure(args) {
		return f.genMethodCall(n, snap, n.Name, args, nil)
	}
	r := f.newTmp()
	f.define(goExpr(r), nodeOf(recv))
	pinned := make([]parser.Node, len(args))
	for i, a := range args {
		if isSplat(a) {
			f.strErrorf(a, "a splat argument to a call on a mutable String is not supported yet (decision 543)")
		}
		x := f.genExpr(a, nil)
		if isVoid(x.typ) || x.lit {
			pinned[i] = &exprNode{Node: a, e: x}
			continue
		}
		t := f.newTmp()
		f.define(goExpr(t), nodeOf(x))
		pinned[i] = &exprNode{Node: a, e: expr{x: goExpr(t), typ: x.typ}}
	}
	return f.genMethodCall(n, expr{x: methodCall(goExpr(r), "str"), typ: f.cls("String")}, n.Name, pinned, nil)
}

// allPure: evaluating the arguments runs no call, so none can append to a String read before them.
func allPure(args []parser.Node) bool {
	for _, a := range args {
		if anyNode(a, func(x parser.Node) bool {
			switch x.(type) {
			case *parser.CallNode, *parser.YieldNode, *parser.SuperNode, *parser.ForwardingSuperNode:
				return true
			}
			return false
		}) {
			return false
		}
	}
	return true
}

// strContainerCall checks a call on a container of mutable Strings against the table (decision 543, §3.4).
func (f *fctx) strContainerCall(n parser.Node, recv expr, name string) {
	if !f.strOn() || isStrBuf(recv.typ) || !holdsStrBuf(recv.typ) {
		return
	}
	if _, fn := stripOpt(recv.typ).(TFunc); fn {
		return
	}
	k := classOf(stripOpt(recv.typ))
	if k == nil || k.RubyName != "Array" && k.RubyName != "Hash" {
		f.strErrorf(n, "%s on %s: a String appended to through an alias (decision 543) is held in it, and mutable Strings are only followed through an Array or a Hash's values; keep the String in its own variable", name, recv.typ)
	}
	if strViewArgs[name] {
		f.strViewOK++
		f.strViewPop++
	}
	if !strContainerTable[name] {
		f.strErrorf(n, "undefined method %s for %s: its Strings are appended to through an alias (decision 543), and mutable Strings do not support %s on their container yet; iterate with `each`/`map`", name, k.RubyName, name)
	}
}

// strParamTypes gives the parameters the analysis put in M their flavor (decision 543, §2.6).
func (c *Compiler) strParamTypes(m *Method) {
	if c.strMut == nil || m.Node == nil || m.File == nil {
		return
	}
	def := m.Node
	k := strKeyOf(m.File, def)
	pos, kw, held := c.strMut.params[k], c.strMut.kw[k], c.strMut.elems[k]
	if pos == nil && kw == nil && held == nil {
		return
	}
	i := 0
	for j := range m.Params {
		p := &m.Params[j]
		hit := false
		switch {
		case p.Keyword:
			hit = kw[p.Name]
		case !p.Rest && !p.KwRest && !p.Post:
			hit = pos[i]
			if tc, ok := p.Type.(TClass); ok && held[i] && tc.C.RubyName == "Array" && len(tc.Args) == 1 && isClass(tc.Args[0], "String") {
				p.Type, p.Pending, p.Want = TClass{C: tc.C, Args: []Type{TStrBuf{}}}, "", nil // the container's elements are in M: design §2.6 names only parameters that are Strings
			}
			i++
		}
		if !hit {
			continue
		}
		if !isClass(p.Type, "String") && !isAny(p.Type) && p.Type != nil && !isNil(p.Type) {
			c.errorf(m.File, def, "%s's parameter %s is a %s, and a String appended to through an alias reaches it (decision 543): only a String parameter can be mutable", m.Name, p.Name, p.Type)
		}
		p.Type, p.Pending, p.Want, p.Out, p.OutRet = TStrBuf{}, "", nil, false, false
	}
}

// strPrintValue is `x = p(buf)`: p prints the snapshot and its value is the String itself (decision 543, §3.3).
func (f *fctx) strPrintValue(n *parser.CallNode) (expr, bool) {
	args := callArgs(n)
	if n.Receiver != nil || n.Name != "p" && n.Name != "pp" || n.Block != nil {
		return expr{}, false
	}
	if len(args) != 1 || isSplat(args[0]) {
		f.warnPrintCopies(n, args)
		return expr{}, false
	}
	if _, done := args[0].(*exprNode); done { // this rewrite's own call
		return expr{}, false
	}
	at := f.probeType(args[0], nil)
	loose := isAny(at) && f.looseOn() && !f.lenient() // it may be a String held untyped (decision 619)
	if !loose && !isStrBuf(at) {
		return expr{}, false
	}
	if f.unread == parser.Node(n) { // nothing reads the value, so it is p's own nil
		return expr{}, false
	}
	x := f.genExpr(args[0], nil)
	t := f.newTmp()
	f.define(goExpr(t), nodeOf(x))
	shown := expr{x: goExpr(t), typ: at}
	if !loose {
		shown = expr{x: methodCall(goExpr(t), "str"), typ: f.cls("String")}
	}
	c, a := *n, *n.Arguments
	a.Arguments = []parser.Node{&exprNode{Node: args[0], e: shown}}
	c.Arguments = &a
	f.emitExprStmt(n, f.genCall0(&c, nil))
	return expr{x: goExpr(t), typ: at, done: true}, true
}

// warnPrintCopies: the Array `x = p(buf, 1)` answers holds what buf was, where MRI's holds buf (decision 38).
func (f *fctx) warnPrintCopies(n *parser.CallNode, args []parser.Node) {
	if f.unread == parser.Node(n) || f.c.strMut == nil {
		return
	}
	for _, a := range args {
		if sp, ok := a.(*parser.SplatNode); ok && sp.Expression != nil {
			a = sp.Expression
		}
		if _, done := a.(*exprNode); !done && holdsStrBuf(f.probeType(a, nil)) {
			f.warn(n, "the Array %s answers holds a copy of a mutable String: a later append does not show in it (decision 38)", n.Name)
			return
		}
	}
}

// strLateArgs: a later argument may append to a mutable String an earlier one passes, and MRI's method reads it after, so the pointer waits in a temporary and its snapshot is taken at the call.
func (f *fctx) strLateArgs(n *parser.CallNode) *parser.CallNode {
	args := callArgs(n)
	reader := n.Receiver == nil && strSnapKernel[n.Name] && f.c.topDefs[n.Name] == nil // its rewrites box arguments themselves: they get the snapshot
	if len(args) == 0 || !reader && (len(args) < 2 || allPure(args[1:])) {
		return n
	}
	first := -1
	for i, a := range args {
		switch a.(type) {
		case *parser.KeywordHashNode, *parser.SplatNode, *parser.BlockArgumentNode, *exprNode:
			return n
		}
		if first < 0 && isStrBuf(f.probeType(a, nil)) && (reader || i < len(args)-1 && !allPure(args[i+1:])) {
			first = i
		}
	}
	if first < 0 {
		return n
	}
	pinned := slices.Clone(args)
	for i := range args { // every operand, in order: one left in the call would run after the pinned ones
		if _, lit := args[i].(*parser.StringNode); lit || i < first && allPure(args[i:i+1]) {
			continue
		}
		x := f.genExpr(args[i], nil)
		if isVoid(x.typ) || x.lit || x.done && !isStrBuf(x.typ) {
			pinned[i] = &exprNode{Node: args[i], e: x}
			continue
		}
		t := f.newTmp()
		f.define(goExpr(t), nodeOf(x))
		x = expr{x: goExpr(t), typ: x.typ}
		if reader {
			x = f.strSnap(x)
		}
		pinned[i] = &exprNode{Node: args[i], e: x}
	}
	c, a := *n, *n.Arguments
	a.Arguments = pinned
	c.Arguments = &a
	return &c
}

// strIdentity is `x.equal?(buf)` on a receiver that is no mutable String: never the same object (decision 543, §3.1).
func (f *fctx) strIdentity(n *parser.CallNode) (expr, bool) {
	args := callArgs(n)
	if n.Name != "equal?" || n.Receiver == nil || len(args) != 1 || !isStrBuf(f.probeType(args[0], nil)) {
		return expr{}, false
	}
	r := f.genExpr(n.Receiver, nil)
	if holdsStrBuf(r.typ) {
		f.strErrorf(n, "equal? of %s and a mutable String is not supported yet (decision 543)", r.typ)
	}
	x := f.genExpr(args[0], nil)
	return expr{x: goCall("rbNever", "", xOf(x), f.coerce(n.Receiver, r, TAny{})), typ: f.cls("Boolean")}, true
}

// strTypeArgs refuses a mutable String where generic code would hash or keep it: only an Array's element or a Hash's value is followed (decision 543, §2.6).
func (c *Compiler) strTypeArgs(t TClass) {
	for i, a := range t.Args {
		if !holdsStrBuf(a) {
			continue
		}
		if name := t.C.RubyName; name == "Array" || name == "Hash" && i == 1 {
			continue
		}
		panic(compileError{proof: true, msg: fmt.Sprintf("a String appended to through an alias (decision 543) is held in a %s, where rugaroo does not follow it: only an Array's elements and a Hash's values may be mutable Strings; store a copy (`.dup`)", t)})
	}
}

// strKeyParam: p is a Hash method's key, which MRI dups and freezes: the snapshot is that copy (decision 543, S4).
func strKeyParam(m *Method, p Param) bool {
	v, ok := stripOpt(p.Type).(TVar)
	return ok && v.Name == "K" && m != nil && m.Owner != nil && m.Owner.RubyName == "Hash" && m.File != nil && m.File.isPrelude()
}

// strKeyEvidence: an open Hash learns its key type from what is stored, and a mutable String is stored as its frozen copy (decision 543, S4).
func (f *fctx) strKeyEvidence(keys []Type) {
	for i, k := range keys {
		if isStrBuf(stripOpt(k)) {
			keys[i] = f.cls("String")
		}
	}
}

// strShape is a call's name/argc, the key of MRI's tables (strRecvKept, strArgKept).
func strShape(n parser.Node) string {
	if cn, ok := n.(*parser.CallNode); ok {
		return fmt.Sprintf("%s/%d", cn.Name, len(callArgs(cn)))
	}
	return ""
}

// strRecvCheck refuses a call whose value MRI makes the receiver itself: a snapshot there is a stale copy (decision 543, §3.3).
func (f *fctx) strRecvCheck(n *parser.CallNode, argc int) {
	if why := strRecvKept[fmt.Sprintf("%s/%d", n.Name, argc)]; why != "" {
		f.strErrorf(n, "undefined method %s for String: the String is appended to through an alias (decision 543), and MRI's %s is or keeps the String itself (%s), which mutable Strings do not support yet; call it on a copy (`.dup`)", n.Name, n.Name, why)
	}
	if e := f.cls("String").(TClass).C.lookup(n.Name); e != nil { // reported, not enforced: a prelude body returning self returns the snapshot, a new String as MRI's is
		f.strReach(e.M, strSelf, "receiver snapshot")
	}
}

// strDynMsg is code D's text: a dynamic call would bind a plain String where the method appends to a shared one.
func strDynMsg(m, how string) string {
	if m == "" {
		m = "a method"
	}
	return fmt.Sprintf("undefined method << for String: %s has a mutable String parameter (a String appended to through an alias reaches it, decision 543), and %s, where a plain String would arrive; type the receiver, or pass a copy (`.dup`) and append to that", m, how)
}

// strDynRefuse is code D at m's definition: a dispatcher or class object would call it with a plain String.
func (c *Compiler) strDynRefuse(m *Method, how string) {
	panic(c.strDynErr(m, how))
}

// strDynErr is strDynRefuse's error.
func (c *Compiler) strDynErr(m *Method, how string) compileError {
	if m != nil && m.Kind == kindSynth && m.Name == "new" && m.Owner != nil && m.Owner.metaOf != nil { // a class object's new: its initialize
		if init := m.Owner.metaOf.lookup("initialize"); init != nil {
			m, how = init.M, "its class object's `new` is called on an untyped value"
		}
	}
	if m == nil || m.File == nil || m.Node == nil {
		return compileError{proof: true, msg: strDynMsg("", how)}
	}
	msg := strDynMsg("`"+m.String()+"`", how)
	if !slices.ContainsFunc(m.Params, func(p Param) bool { return holdsStrBuf(p.Type) }) && m.Ret != nil && holdsStrBuf(m.Ret) { // a reader of a mutable ivar: its value would be boxed into any
		msg = fmt.Sprintf("undefined method << for String: `%s` answers a mutable String (a String appended to through an alias, decision 543), and %s, where the value would be untyped, which rugaroo does not follow; type the receiver, or return a copy (`.dup`)", m, how)
	}
	ce := catchCompileError(func() { c.errorf(m.File, m.Node, "%s", msg) })
	ce.proof = true
	return *ce
}

// strDynLateBody is the wrapper body for a code D refusal in an eager pass (dynEvery: every dispatcher emitted before
// pruning, decision 543 §4): a marker the pruner keeps only if kept code reaches the dispatcher, which
// strDynLateCheck then refuses as the lazy pass would have at emission.
func (c *Compiler) strDynLateBody(ce compileError) string {
	c.strDynLate = append(c.strDynLate, ce)
	return fmt.Sprintf("\tpanic(%q)\n", fmt.Sprintf("rugaroo: strdyn %d", len(c.strDynLate)-1))
}

// strDynLateCheck raises the first deferred code D refusal whose wrapper survived pruning.
func (c *Compiler) strDynLateCheck(formatted []byte) {
	for i, ce := range c.strDynLate {
		if bytes.Contains(formatted, fmt.Appendf(nil, "%q", fmt.Sprintf("rugaroo: strdyn %d", i))) {
			panic(ce)
		}
	}
}

// strSynthNews gives a class object's `new` its initialize's mutable parameters, so a dispatcher that reaches it refuses by code D.
func (c *Compiler) strSynthNews() {
	for _, cls := range c.classList {
		if cls.meta == nil {
			continue
		}
		nw, init := cls.meta.Methods["new"], cls.lookup("initialize")
		if nw == nil || nw.Kind != kindSynth || init == nil || init.M == nil {
			continue
		}
		for i, p := range init.M.Params {
			if i < len(nw.Params) && isStrBuf(p.Type) {
				nw.Params[i].Type, nw.Params[i].Pending, nw.Params[i].Want = TStrBuf{}, "", nil
			}
		}
	}
}

// strGemPoison: with mutable Strings in the program, a gem method that does not compile for one is a compile error, never decision 205's stub that raises NotImplementedError.
func (f *fctx) strGemPoison(err *compileError) {
	if err.proof && f.c.strMut != nil && f.c.ivarsDiscovered {
		panic(*err)
	}
}

// strIvarStore refuses a mutable String stored in an ivar the analysis did not put in the class: the object would hold a pointer no analysis saw.
func (f *fctx) strIvarStore(n parser.Node, name string, t Type) {
	if f.c.strMut == nil || !isStrBuf(stripOpt(t)) || f.strIvarIn(name) { // a container of them is typed forward and every store into it is coerced
		return
	}
	ce := catchCompileError(func() {
		f.strErrorf(n, "undefined method << for String: a String appended to through an alias (decision 543) is stored in `%s` here, an instance variable the analysis did not make mutable; store a copy (`.dup`)", name)
	})
	if f.c.strIvarErr == nil { // ivar discovery swallows its dry runs' errors: compileWith raises this one after it
		f.c.strIvarErr = ce
	}
	panic(*ce)
}

// strIvarIn: the analysis put ivar name of the current self's class (or an ancestor's) in the alias class.
func (f *fctx) strIvarIn(name string) bool {
	return f.owner != nil && f.c.strIvarOf(f.owner, name, false)
}

// strIvarOf: ivar name of class k or one of its ancestors is a mutable String place, or with elems holds a container of them.
func (c *Compiler) strIvarOf(k *Class, name string, elems bool) bool {
	if c.strMut == nil || k == nil {
		return false
	}
	set := c.strMut.ivars
	if elems {
		set = c.strMut.ivElem
	}
	for _, a := range k.ancestors() {
		if set[sfIvarKey(a.RubyName, name)] {
			return true
		}
	}
	return false
}

// strIvarType gives an annotated ivar the analysis put in the class its flavor: `#: String` says String, the representation is the compiler's (§2.6).
func (c *Compiler) strIvarType(k *Class, name string, t Type) Type {
	return strFlavor(t, c.strIvarOf(k, name, false), c.strIvarOf(k, name, true))
}

// strLocalType gives an annotated local (`rows = [] #: Array[String]`) its flavor, as strIvarType does an ivar.
func (f *fctx) strLocalType(n parser.Node, t Type) Type {
	m := f.c.strMut
	if m == nil || t == nil || !f.strOn() {
		return t
	}
	k := strKeyOf(f.f, n)
	return strFlavor(t, m.locals[k], m.locEl[k])
}

// strFlavor is t with its String (self) or its Array's elements or Hash's values (elems) mutable.
func strFlavor(t Type, self, elems bool) Type {
	if tc, ok := stripOpt(t).(TClass); ok && len(tc.Args) > 0 && isClass(tc.Args[len(tc.Args)-1], "String") && (tc.C.RubyName == "Array" || tc.C.RubyName == "Hash") && elems {
		args := slices.Clone(tc.Args)
		args[len(args)-1] = TStrBuf{} // an Array's elements, a Hash's values
		if isOpt(t) {
			return TOpt{Elem: TClass{C: tc.C, Args: args}}
		}
		return TClass{C: tc.C, Args: args}
	}
	if !isClass(stripOpt(t), "String") || !self {
		return t
	}
	if isOpt(t) {
		return TOpt{Elem: TStrBuf{}}
	}
	return TStrBuf{}
}

// strAttrTypes gives an annotated attribute's reader and writer their ivar's flavor; an unannotated one's body is typed from the ivar.
func (c *Compiler) strAttrTypes(m *Method) {
	switch m.Kind {
	case kindAttrReader:
		m.Ret = c.strIvarType(m.Owner, m.Attr, m.Ret)
	case kindAttrWriter:
		if len(m.Params) == 1 {
			m.Params[0].Type = c.strIvarType(m.Owner, m.Attr, m.Params[0].Type)
		}
	case kindDef, kindPrimitive, kindSynth: // a def's parameters are strParamTypes'
	}
}

// strAppendRefused is the append error marked as a seed, so no untyped retry hides it as a run-time NoMethodError (§2.1); true: noted, go on.
func (f *fctx) strAppendRefused(n parser.Node, t TClass, name string) bool {
	c, ok := n.(*parser.CallNode)
	if !ok || t.C.RubyName != "String" || !strAppendFamily[name] && strBangs[name] == "" && !strEditNames[name] && name != "insert" && name != "prepend" || f.lenient() || c.Receiver == nil {
		return false
	}
	switch c.Receiver.(type) {
	case *parser.ConstantPathNode, *parser.SelfNode: // not followed: today's error stands
		return false
	}
	return f.proofErrorf(c.Receiver, n, "undefined method %s for String: Strings are immutable in rugaroo; build a new one (s += x, s = s.sub(...)), write into a StringIO (decision 58), or append to (decision 382) or setbyte (decision 395) a String local nothing else holds", name)
}

// strLateKey holds a mutable Hash-literal key as its pointer: MRI copies the key when the Hash is built, after every pair ran (S4).
func (f *fctx) strLateKey(k expr, n parser.Node, late *bool) expr {
	if loose := isAny(k.typ) && f.looseOn() && !f.lenient(); !loose && !isStrBuf(stripOpt(k.typ)) {
		return f.strLatePin(k, n, *late)
	}
	*late = true
	t := f.newTmp()
	f.define(goExpr(t), nodeOf(k))
	return expr{x: goExpr(t), typ: k.typ} // genHash snapshots it in the call that stores it
}

// strLatePin runs an operand after a late snapshot into a temporary, so it runs before the snapshot is taken.
func (f *fctx) strLatePin(e expr, n parser.Node, late bool) expr {
	if !late || pureRead(n) || e.lit || isVoid(e.typ) {
		return e
	}
	t := f.newTmp()
	f.define(goExpr(t), nodeOf(e))
	return expr{x: goExpr(t), typ: e.typ}
}

// strForeignCall refuses a call on a mutable String where strBufCall does not run: gem code (§3.2), or a path that built the call itself.
func (f *fctx) strForeignCall(n parser.Node, name string) {
	where := "here"
	if f.m != nil && f.lenient() {
		where = "in gem code (" + f.m.String() + "), which takes a mutable String only as an argument it reads"
	}
	f.strErrorf(n, "undefined method %s for String: a String appended to through an alias (decision 543) reaches a call of %s %s; hand it a copy (`.dup`)", name, name, where)
}

// strLinkTypes types the class's parameters `*StrBuf` once signatures resolve; never in a round, whose graph has no such type (§2.3).
func (c *Compiler) strLinkTypes() {
	if c.strMut == nil || c.round {
		return
	}
	for _, cls := range c.classList {
		for _, m := range cls.MethodList {
			c.strParamTypes(m)
			c.strAttrTypes(m)
		}
	}
	for _, m := range c.topDefList {
		c.strParamTypes(m)
	}
	c.strSynthNews()
}

// strCall compiles a call on a mutable receiver, `p(buf)`'s value or `x.equal?(buf)`; else it may rewrite *n for late snapshots.
func (f *fctx) strCall(n **parser.CallNode) (expr, bool) {
	f.looseKept(*n)
	if !f.strOn() {
		return f.strPrintValue(*n)
	}
	c := *n
	var rt Type
	if c.Receiver != nil {
		rt = f.probeType(c.Receiver, nil)
	}
	if c.Receiver != nil && isStrBuf(stripOpt(rt)) {
		if d, ok := strSendDirect(c); ok { // `buf.send(:squeeze!, x)` is `buf.squeeze!(x)`
			c = d
			*n = d
		}
		if isOpt(rt) && f.nilAnswers(c.Name) { // `buf_or_nil.should`: nil answers a Kernel method too, as a String? does
			r := f.genExpr(c.Receiver, nil)
			cc := *c
			cc.Receiver = &exprNode{Node: c.Receiver, e: expr{x: goCall("rbStrBufOpt", "", xOf(r)), typ: TOpt{Elem: f.cls("String")}}}
			*n = &cc
			return expr{}, false
		}
		return f.strBufCall(c, f.genExpr(c.Receiver, nil)), true
	}
	if e, ok := f.strPrintValue(c); ok {
		return e, true
	}
	if e, ok := f.strIdentity(c); ok {
		return e, true
	}
	*n = f.strLateArgs(c)
	if f.unread == parser.Node(c) { // the same call; genCallStmt restores it
		f.unread = *n
	}
	return expr{}, false
}

// strCoerceIf is strCoerce for a program with mutable Strings; it decides every coercion to a mutable String.
func (f *fctx) strCoerceIf(n parser.Node, e expr, to Type) (ast.Expr, bool) {
	if f.c.strMut == nil || !holdsStrBuf(e.typ) && !holdsStrBuf(to) {
		return nil, false
	}
	x, ok := f.strCoerce(n, e, to)
	return leafOr(x), ok
}

// looseKept refuses a call whose value MRI makes hold an argument (`"a".upto(s)`, `x.partition(s)`) when it may be a
// mutable String held untyped: rugaroo's holds a copy (decision 619).
func (f *fctx) looseKept(n *parser.CallNode) {
	if !f.looseOn() || f.lenient() || f.pass != 2 {
		return
	}
	if isEditName(n.Name) && n.Receiver != nil &&
		f.c.strSeen != nil && !slices.Contains(f.c.strLoose, strKeyOf(f.f, n.Receiver)) && isAny(stripOpt(f.probeType(n.Receiver, nil))) {
		_ = f.proofErrorf(n.Receiver, n, "`%s` is changed while held untyped (decision 619)", f.f.text(n.Receiver.GetLocation())) // it joins them
	}
	if n.Block != nil || n.Name == "[]=" || strArgKept[strShape(n)] == "" && !strArgReturned[n.Name] {
		return
	}
	if n.Receiver != nil {
		if t := f.probeType(n.Receiver, nil); f.neverString(t) && (n.Name == "clamp" || isNumber(t)) {
			return // `5.downto(u)`, `card.clamp(u, v)`: a String there raises, so none is kept
		}
	}
	for _, a := range callArgs(n) {
		if isAny(stripOpt(f.probeType(a, nil))) {
			f.strErrorf(a, "a String appended to through an alias (decision 543) reaches `%s`, which keeps or returns it in MRI; pass a copy (`.dup`)", n.Name)
		}
	}
}

// isNumber reports an Integer, a Float, or either.
func isNumber(t Type) bool {
	if u, ok := stripOpt(t).(TUnion); ok {
		return !slices.ContainsFunc(u.Members, func(m Type) bool { return !isNumber(m) })
	}
	return isClass(stripOpt(t), "Integer") || isClass(stripOpt(t), "Float")
}

// neverString reports a type no String has.
func (f *fctx) neverString(t Type) bool {
	switch t := stripOpt(t).(type) {
	case TClass:
		return t.C != nil && !t.C.universal && !t.C.IsModule && t.C.RubyName != "String" && !t.C.hashBase
	case TUnion:
		return !slices.ContainsFunc(t.Members, func(m Type) bool { return !f.neverString(m) })
	default:
		return false
	}
}

// keepsFrozen is an `s.clone` or `s.clone(freeze: true)` whose copy may be frozen: s and the copy are then both mutable
// Strings, which know (decision 543), since nothing tells a plain literal from a frozen one. Not where no user code freezes.
func (c *Compiler) keepsFrozen(n *parser.CallNode) bool {
	if n.Name != "clone" || n.Receiver == nil || n.Block != nil {
		return false
	}
	if args := callArgs(n); len(args) > 0 {
		kw, ok := args[0].(*parser.KeywordHashNode)
		if !ok || len(args) != 1 || len(kw.Elements) != 1 {
			return false
		}
		as, ok := kw.Elements[0].(*parser.AssocNode)
		if !ok {
			return false
		}
		_, ok = as.Value.(*parser.TrueNode)
		return ok
	}
	return c.userFreezesStr()
}

func (c *Compiler) userFreezesStr() bool {
	return c.userFreezes.get(func() bool {
		return slices.ContainsFunc(c.userFiles, func(uf *File) bool {
			return bytes.Contains(uf.Src, []byte("freeze")) || frozenLiteralComment.Match(uf.Src)
		})
	})
}

// isCopy is `x.dup` or `x.clone`.
func isCopy(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	return ok && c.Receiver != nil && c.Block == nil && (c.Name == "dup" || c.Name == "clone") && len(callArgs(c)) == 0
}

// looseCopy is `raise C, s.dup`'s message: nothing else holds the copy, so it passes as a plain String (decision 619).
func (f *fctx) looseCopy(n parser.Node, e expr) expr {
	if !f.looseOn() || f.lenient() || !isAny(e.typ) || !isCopy(n) {
		return e
	}
	return withNode(f.coerce(n, e, f.cls("String")), f.cls("String"))
}

// looseArg refuses the same of a core method the walk does not prove a reader: StringIO.new, Kernel#String.
func (f *fctx) looseArg(n parser.Node, m *Method, p Param, a expr) {
	if !f.looseOn() || f.lenient() || f.pass != 2 || !isAny(stripOpt(a.typ)) || m == nil || m.File == nil || !m.File.isPrelude() && m.inherited == nil {
		return
	}
	str := isClass(stripOpt(p.Type), "String")
	if !str && (!isAny(p.Type) || m.Name != "String") {
		return
	}
	if isCopy(n) {
		return // the copy the error below asks for: nothing else holds it
	}
	if ok, did := f.strArgRule(m, p); !ok {
		f.strErrorf(n, "a String appended to through an alias (decision 543) reaches `%s`'s parameter `%s`, which may keep, return or change it (%s); pass a copy (`.dup`)", f.c.frameLabel(m), p.Name, strings.TrimPrefix(did, "refused: "))
	}
}

// strArgValue is a mutable String argument to a reader that keeps nothing (S1) or to a Hash key (S4): its snapshot.
func (f *fctx) strArgValue(n parser.Node, m *Method, p Param, a expr) expr {
	if isStrBuf(stripOpt(a.typ)) && (strKeyParam(m, p) || f.strArgSnap(n, m, p, false)) {
		return f.strSnap(a)
	}
	return a
}

// strArgHeld lets a container of mutable Strings into a reader that keeps nothing while its argument is coerced; the result undoes it.
func (f *fctx) strArgHeld(m *Method, p Param, a expr) func() {
	if !holdsStrBuf(a.typ) || !f.strArgSnap(nil, m, p, !isStrBuf(stripOpt(a.typ))) {
		return func() {}
	}
	f.strSnapOK++
	return func() { f.strSnapOK-- }
}

// strDoomedErr is what a collecting compile reports: the first refused append it noted, whatever happened after.
func (c *Compiler) strDoomedErr(out []byte, err error, sources []Source, opts *options) ([]byte, error) {
	if c == nil || c.strDoomed == nil {
		return out, err
	}
	opts.strDoomed = true
	return nil, panicToError(*c.strDoomed, sources, opts.mainLast, opts.env.ErrStack)
}

// strRaiseIvarErr raises the first mutable String stored in an ivar, which ivar discovery's dry runs swallowed.
func (c *Compiler) strRaiseIvarErr() {
	if c.strIvarErr != nil {
		panic(*c.strIvarErr)
	}
}

// strPlain is t with each mutable String read as a plain one, outside unions and Procs: the type graph never holds the flavor (§2.3), and an ivar's discovered type would bring it in.
func (c *Compiler) strPlain(t Type) Type {
	if c.strMut == nil || !holdsStrBuf(t) {
		return t
	}
	switch t.(type) {
	case TStrBuf:
		return TClass{C: c.classes["String"]}
	case TFunc, TUnion:
		return t
	case TAny, TClass, TNil, TOpt, TTuple, TVar, TVoid:
	}
	return mapParts(t, c.strPlain)
}

// nilAnswers is a method String takes from Kernel or Object that nil answers too: a nil-able mutable receiver's call
// then takes nil as MRI does, through the String? path, instead of raising NoMethodError.
func (f *fctx) nilAnswers(name string) bool {
	if strings.HasSuffix(name, "!") || strBufDeny[name] || slices.Contains(identityNames, name) { // a snapshot has no identity
		return false
	}
	e, n := f.c.classes["String"].lookup(name), f.c.classes["NilClass"].lookup(name)
	if e == nil || n == nil {
		return false
	}
	switch e.Owner.RubyName {
	case "Kernel", "Object", "BasicObject":
		return true
	}
	return false
}

// strSendDirect is `x.send(:name, args)` (or public_send, __send__) as the direct call `x.name(args)`, for a mutable
// receiver: send would hand the String to code the alias walk does not follow.
func strSendDirect(c *parser.CallNode) (*parser.CallNode, bool) {
	if c.Name != "send" && c.Name != "public_send" && c.Name != "__send__" || c.Arguments == nil || len(c.Arguments.Arguments) == 0 {
		return nil, false
	}
	sym, ok := c.Arguments.Arguments[0].(*parser.SymbolNode)
	if !ok || sym.Unescaped.Value == "" {
		return nil, false
	}
	d := *c
	d.Name = sym.Unescaped.Value
	a := *c.Arguments
	a.Arguments = c.Arguments.Arguments[1:]
	d.Arguments = &a
	if len(a.Arguments) == 0 {
		d.Arguments = nil
	}
	return &d, true
}
