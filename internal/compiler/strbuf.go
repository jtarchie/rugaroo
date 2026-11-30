package compiler

import (
	"fmt"
	"strings"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// strBufDeny are calls on a mutable String whose value or callee keeps the receiver itself: a snapshot there is a lost append.
// ponytail: by hand; the design generates the self-returning half from MRI (decision NNN, §3.3).
var strBufDeny = setOf("force_encoding", "tap", "then", "yield_self", "clamp", "method", "public_method", "send", "public_send",
	"__send__", "instance_variable_get", "instance_variable_set", "instance_eval", "instance_exec", "extend", "singleton_class",
	"define_singleton_method", "to_enum", "enum_for", "each_char", "each_byte", "each_line", "each_grapheme_cluster",
	"each_codepoint", "upto", "encode!", "unicode_normalize!", "scrub!", "object_id=", "instance_variables", "display",
	"setbyte", "[]=", "insert", "prepend", "then", "freeze!", "unpack1!", "itself!", "presence")

// strSnapOwners are prelude classes whose methods read a String argument and keep none (decision NNN, S1/S5/S6).
// ponytail: an allow list by owner; the design derives the keepers from escape analysis (TestStrBufKeepers).
var strSnapOwners = setOf("String", "Symbol", "Integer", "Float", "Regexp", "MatchData", "Comparable")

var strSnapKernel = setOf("puts", "print", "p", "pp", "warn", "format", "sprintf", "printf", "Integer", "Float", "write", "<<")

// strContainerTable are the container methods a mutable String may be an element under (decision NNN, §3.4).
var strContainerTable = setOf("<<", "push", "unshift", "insert", "[]", "[]=", "first", "last", "fetch", "pop", "shift",
	"each", "each_with_index", "size", "length", "empty?", "map", "select", "filter", "reject", "count", "sum", "dup",
	"each_with_object", "any?", "all?", "none?", "store", "each_value", "values", "key?", "concat", "+", "reverse_each",
	"find", "detect", "clear", "join", "inspect", "to_s", "include?", "index", "==", "freeze", "frozen?", "equal?", "nil?", "at", "dig", "each_index", "delete_at", "slice", "take", "drop", "reverse")

// strErrorf is errorf for a flow the mutable-String rules refuse: marked like a proof error, so no untyped retry hides it.
func (f *fctx) strErrorf(n parser.Node, format string, args ...any) {
	f.proofErrorf(nil, n, format, args...)
}

// strViewArgs compare their argument with the elements and keep neither: a plain String passes as a view (decision NNN, S5).
var strViewArgs = setOf("include?", "index", "count", "member?", "find_index", "rindex")

func (f *fctx) strOn() bool { return f.c.strMut != nil && !f.lenient() && !f.f.isPrelude() }

// strSnap is a mutable String's bytes as a plain String, for a reader that keeps nothing (decision NNN, the S cuts).
func (f *fctx) strSnap(e expr) expr {
	switch t := e.typ.(type) {
	case TStrBuf:
		return expr{code: e.code + ".str()", typ: f.cls("String")}
	case TOpt:
		if isStrBuf(t.Elem) {
			return expr{code: "rbStrBufOpt(" + e.code + ")", typ: TOpt{Elem: f.cls("String")}}
		}
	case TAny, TClass, TFunc, TNil, TTuple, TUnion, TVar, TVoid:
	}
	return e
}

// strFreshWrap builds an allocation site the analysis chose as a *StrBuf (decision NNN, W1).
func (f *fctx) strFreshWrap(n parser.Node, e expr) expr {
	m := f.c.strMut
	if m == nil || f.f == nil || !isClass(e.typ, "String") {
		return e
	}
	switch n.(type) {
	case *parser.StringNode, *parser.InterpolatedStringNode, *parser.CallNode:
	default:
		return e
	}
	k := strKeyOf(f.f, n)
	if !m.fresh[k] {
		return e
	}
	if f.pass == 2 {
		f.c.warn(f.f, n, "`%s` is a mutable String (*StrBuf): appended to through `%s` (decision NNN)", strings.TrimSpace(firstLine(f.f.text(n.GetLocation()))), m.why[k])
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
		f.c.addPkgVar(fmt.Sprintf("var %s = &StrBuf{b: []byte(%s), frozen: true}", name, e.code))
		return expr{code: name, typ: TStrBuf{}}
	}
	if e.code == `""` || e.code == `String.Op_pos(String(""))` {
		return expr{code: "(&StrBuf{})", typ: TStrBuf{}}
	}
	return expr{code: "rbStrBuf(" + e.code + ")", typ: TStrBuf{}}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// strCoerce is the one place a mutable String changes flavor (decision NNN, §2.4): anything untagged is a compile error.
func (f *fctx) strCoerce(n parser.Node, e expr, to Type) (string, bool) {
	if typeEq(e.typ, to) {
		return e.code, true
	}
	if isNil(e.typ) {
		return "", false
	}
	if o, ok := to.(TOpt); ok && isStrBuf(o.Elem) {
		if isStrBuf(e.typ) {
			return "Ref[*StrBuf](" + e.code + ")", true
		}
	}
	if isStrBuf(to) && isClass(e.typ, "String") {
		if n != nil && f.f != nil && f.c.strMut.view[strKeyOf(f.f, n)] || f.strViewOK > 0 {
			return "rbStrBufView(" + e.code + ")", true
		}
		f.strErrorf(n, "mutable String flow not followed: a String that something else may hold reaches a place that is appended to through an alias (decision NNN); start it fresh (`+\"\"`, `String.new` or `.dup`)")
	}
	if isStrBuf(e.typ) || isStrBuf(stripOpt(e.typ)) {
		if f.strSnapOK > 0 && !holdsStrBuf(to) {
			return f.coerce(n, f.strSnap(e), to), true
		}
		if f.pass != 2 && isAny(to) { // the analysis pass types locals untyped first: only the emitting pass decides
			return "any(nil)", true
		}
		if isAny(to) || isUnion(to) {
			f.strErrorf(n, "a mutable String (appended to through an alias, decision NNN) reaches an untyped value here, which rugaroo does not follow; pass a copy (`.dup`) or annotate the value `#: String`")
		}
		f.strErrorf(n, "mutable String flow not followed: a String appended to through an alias (decision NNN) reaches a %s here that the analysis did not make mutable; pass a copy (`.dup`)", to)
	}
	if f.strSnapOK > 0 && isAny(to) && (isClass(e.typ, "Array") || isClass(e.typ, "Hash")) {
		return "", false // printed or inspected: the container is read through rbUnbox, which opens each String to its snapshot
	}
	if f.pass != 2 && isAny(to) {
		return "any(nil)", true
	}
	f.strErrorf(n, "mutable String flow not followed: %s -> %s (decision NNN)", e.typ, to)
	return "", false
}

// strArgSnap: m reads its String arguments and keeps none, so a mutable String passes its snapshot (decision NNN, S1).
func strArgSnap(m *Method, p Param) bool {
	if m == nil || m.File == nil || !m.File.isPrelude() || mentionsVar(p.Type) {
		return false
	}
	if m.Owner == nil {
		return strSnapKernel[m.Name]
	}
	owner := m.Owner
	if owner.metaOf != nil {
		owner = owner.metaOf
	}
	switch owner.RubyName {
	case "Kernel", "Object", "IO":
		return strSnapKernel[m.Name]
	}
	return strSnapOwners[owner.RubyName] && m.Name != "initialize" && m.Name != "new"
}

//nolint:cyclop,gocyclo // one arm per method that is not a read of the snapshot
func (f *fctx) strBufCall(n *parser.CallNode, recv expr) expr {
	args := callArgs(n)
	if isOpt(recv.typ) {
		f.strErrorf(n, "%s on a mutable String that may be nil is not supported yet (decision NNN)", n.Name)
	}
	if n.Block != nil {
		f.strErrorf(n, "undefined method %s for String: the String is appended to through an alias (decision NNN) and may change while %s reads it; iterate over a copy (`.dup`)", n.Name, n.Name)
	}
	if strBufDeny[n.Name] || strings.HasSuffix(n.Name, "!") && n.Name != "!" {
		f.strErrorf(n, "undefined method %s for String: the String is appended to through an alias (decision NNN), and %s keeps or changes the String itself, which mutable Strings do not support yet; call it on a copy (`.dup`)", n.Name, n.Name)
	}
	self := expr{code: recv.code, typ: TStrBuf{}}
	str := f.cls("String")
	appArg := func(a parser.Node) string {
		if isSplat(a) {
			f.strErrorf(a, "a splat argument to String#%s is not supported", n.Name)
		}
		x := f.genExpr(a, nil)
		switch {
		case isStrBuf(x.typ):
			return x.code + ".str()"
		case typeEq(x.typ, str):
			return x.code
		case typeEq(x.typ, TOpt{Elem: str}):
			return "rbMustStr(" + x.code + ")"
		}
		if isUnknown(x.typ) && f.c.unknownNow() { // an inference round: the argument's type is not settled yet
			return "String(\"\")"
		}
		f.errorf(a, "String#%s takes a String here, not %s (append an Integer codepoint as i.chr(Encoding::UTF_8))", n.Name, x.typ)
		return ""
	}
	switch n.Name {
	case "<<":
		if len(args) != 1 {
			f.strErrorf(n, "wrong number of arguments for String#<<")
		}
		if x := f.probeType(args[0], nil); isClass(x, "Integer") {
			return expr{code: recv.code + ".appInt(" + f.genExpr(args[0], nil).code + ")", typ: TStrBuf{}}
		}
		return expr{code: recv.code + ".app(" + appArg(args[0]) + ")", typ: TStrBuf{}}
	case "concat":
		if len(args) == 0 {
			return self
		}
		r := f.newTmp()
		f.emit("%s := %s", r, recv.code)
		tmps := make([]string, len(args))
		for i, a := range args { // MRI's concat reads every argument before it appends
			tmps[i] = f.newTmp()
			f.emit("%s := String(%s)", tmps[i], appArg(a))
		}
		for _, t := range tmps {
			f.emit("%s.app(%s)", r, t)
		}
		return expr{code: r, typ: TStrBuf{}, done: true}
	case "append_as_bytes":
		r := f.newTmp()
		f.emit("%s := %s", r, recv.code)
		for _, a := range args {
			x := f.strSnap(f.genExpr(a, nil))
			f.emit("%s.app(rbBytesArg(%s))", r, f.coerce(a, x, TAny{}))
		}
		return expr{code: r, typ: TStrBuf{}, done: true}
	case "replace":
		if len(args) != 1 {
			f.strErrorf(n, "wrong number of arguments for String#replace")
		}
		return expr{code: recv.code + ".replace(" + appArg(args[0]) + ")", typ: TStrBuf{}}
	case "clear":
		return expr{code: recv.code + ".clear()", typ: TStrBuf{}}
	case "freeze":
		return expr{code: recv.code + ".freeze()", typ: TStrBuf{}}
	case "frozen?":
		return expr{code: "Boolean(" + recv.code + ".frozen)", typ: f.cls("Boolean")}
	case "to_s", "to_str", "itself":
		if len(args) == 0 {
			return self
		}
	case "+@":
		return expr{code: recv.code + ".uplus()", typ: TStrBuf{}}
	case "equal?":
		if len(args) == 1 {
			x := f.genExpr(args[0], nil)
			if isStrBuf(x.typ) {
				return expr{code: "Boolean(" + recv.code + " == " + x.code + ")", typ: f.cls("Boolean")}
			}
			if holdsStrBuf(x.typ) {
				f.strErrorf(n, "equal? of a mutable String and %s is not supported yet (decision NNN)", x.typ)
			}
			return expr{code: "rbNever(" + recv.code + ", " + f.coerce(args[0], x, TAny{}) + ")", typ: f.cls("Boolean")}
		}
	case "object_id", "__id__":
		return expr{code: "rbStrBufID(" + recv.code + ")", typ: f.cls("Integer")}
	case "dup":
		if len(args) == 0 {
			return expr{code: "rbStrClone(" + recv.code + ".str())", typ: str}
		}
	case "clone":
		if len(args) == 0 {
			return expr{code: recv.code + ".cloneStr()", typ: str}
		}
	}
	return f.strLate(n, recv, args)
}

// strLate snapshots the receiver after the arguments ran: an argument may append to it, and MRI's method sees that.
func (f *fctx) strLate(n *parser.CallNode, recv expr, args []parser.Node) expr {
	snap := expr{code: recv.code + ".str()", typ: f.cls("String")}
	if len(args) == 0 || allPure(args) {
		return f.genMethodCall(n, snap, n.Name, args, nil)
	}
	r := f.newTmp()
	f.emit("%s := %s", r, recv.code)
	pinned := make([]parser.Node, len(args))
	for i, a := range args {
		if isSplat(a) {
			f.strErrorf(a, "a splat argument to a call on a mutable String is not supported yet (decision NNN)")
		}
		x := f.genExpr(a, nil)
		if isVoid(x.typ) || x.lit {
			pinned[i] = &exprNode{Node: a, e: x}
			continue
		}
		t := f.newTmp()
		f.emit("%s := %s", t, x.code)
		pinned[i] = &exprNode{Node: a, e: expr{code: t, typ: x.typ}}
	}
	return f.genMethodCall(n, expr{code: r + ".str()", typ: f.cls("String")}, n.Name, pinned, nil)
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

// strContainerCall checks a call on a container of mutable Strings against the table (decision NNN, §3.4).
func (f *fctx) strContainerCall(n parser.Node, recv expr, name string) {
	if !f.strOn() || isStrBuf(recv.typ) || !holdsStrBuf(recv.typ) {
		return
	}
	if _, fn := recv.typ.(TFunc); fn {
		return
	}
	k := classOf(stripOpt(recv.typ))
	if k == nil || k.RubyName != "Array" && k.RubyName != "Hash" {
		f.strErrorf(n, "%s on %s: a String appended to through an alias (decision NNN) is held in it, and mutable Strings are only followed through an Array or a Hash's values; keep the String in its own variable", name, recv.typ)
	}
	if strViewArgs[name] {
		f.strViewOK++
		f.strViewPop++
	}
	if !strContainerTable[name] {
		f.strErrorf(n, "undefined method %s for %s: its Strings are appended to through an alias (decision NNN), and mutable Strings do not support %s on their container yet; iterate with `each`/`map`", name, k.RubyName, name)
	}
}

// strParamTypes gives the parameters the analysis put in M their flavor (decision NNN, §2.6).
func (c *Compiler) strParamTypes(m *Method) {
	if c.strMut == nil || m.Node == nil || m.File == nil {
		return
	}
	def := m.Node
	k := strKeyOf(m.File, def)
	pos, kw := c.strMut.params[k], c.strMut.kw[k]
	if pos == nil && kw == nil {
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
			i++
		}
		if !hit {
			continue
		}
		if !isClass(p.Type, "String") && !isAny(p.Type) && p.Type != nil && !isNil(p.Type) {
			c.errorf(m.File, def, "%s's parameter %s is a %s, and a String appended to through an alias reaches it (decision NNN): only a String parameter can be mutable", m.Name, p.Name, p.Type)
		}
		p.Type, p.Pending, p.Want, p.Out, p.OutRet = TStrBuf{}, "", nil, false, false
	}
}
