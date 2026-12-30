package compiler

import (
	"go/ast"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// looseToS notes an `x.to_s` whose value the program keeps where x may be a mutable String held untyped: String#to_s
// answers its receiver, so the value stays untyped instead of being a copy (decision 619).
type looseToS struct {
	key    strKey
	places []int
}

// noteToS keeps x.to_s's places, and its receiver's, for looseSites.
func (s *strFlow) noteToS(n *parser.CallNode, recv, out []int) {
	if n.Name == "tally" && n.Receiver != nil {
		s.tally = append(s.tally, sfTally{file: s.file, n: n, places: s.elems(recv)})
		return
	}
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok {
		if sym, ok := ba.Expression.(*parser.SymbolNode); ok && sym.Unescaped.Value == "to_s" { // `map(&:to_s)`
			s.toS = append(s.toS, looseToS{key: strKeyOf(s.file, ba), places: append(s.elems(recv), recv...)})
		}
		return
	}
	if n.Name != "to_s" && n.Name != "inspect" && (n.Name != "message" || len(s.defs["message"])+len(s.defs["to_s"]) == 0) || n.Receiver == nil || n.Block != nil || len(callArgs(n)) > 0 {
		return
	}
	t := looseToS{key: strKeyOf(s.file, n)}
	if t.places = slices.Clone(out); n.Name == "to_s" { // a String's inspect is a new String, and it has no message
		t.places = append(t.places, recv...)
	}
	s.toS = append(s.toS, t)
}

// keepToS picks the to_s calls that answer a String of the closure m; lost is that one's origin is unknown, so any may.
func (s *strFlow) keepToS(m map[int]bool, lost bool) {
	s.c.strToS = map[strKey]bool{}
	read := map[strKey]bool{}
	for _, uf := range s.c.userFiles {
		if uf.Root != nil && !uf.isPrelude() && !s.c.gemFile(uf) {
			readNow(uf, read)
		}
	}
	var reach map[int]bool
	if lost {
		reach = s.changeable()
	}
	for _, t := range s.toS {
		if read[t.key] {
			continue
		}
		hit := s.c.env.StrbufLoose
		for _, p := range t.places {
			hit = hit || m[s.find(p)] || reach[s.find(p)]
		}
		if hit {
			s.c.strToS[t.key] = true
		}
	}
}

// sfTally is an `xs.tally`, whose Hash keeps xs's Strings themselves as its keys (`h[s] = v` copies one).
type sfTally struct {
	file   *File
	n      *parser.CallNode
	places []int
}

// checkTally refuses a tally of Strings of the closure m: a rugaroo Hash's String key is its text (decision 618).
func (s *strFlow) checkTally(m map[int]bool) {
	for _, t := range s.tally {
		for _, p := range t.places {
			if m[s.find(p)] {
				s.c.errorf(t.file, t.n, "`%s` counts Strings that are changed through another name (decision 619), and MRI's tally keeps those very Strings as its keys; count copies (`map(&:dup).tally`)", firstLine(t.file.text(t.n.GetLocation())))
			}
		}
	}
}

// changeable is the places a String written to be changed, or one of unknown origin, may flow into.
func (s *strFlow) changeable() map[int]bool {
	to := map[int][]int{}
	for _, e := range s.edges {
		to[s.find(e.from)] = append(to[s.find(e.from)], s.find(e.to))
	}
	out := map[int]bool{}
	var todo []int
	for i, pl := range s.places {
		if pl.kind == sfOpaque || pl.kind == sfFresh && pl.node != nil && freshSite(pl.node) {
			todo = append(todo, s.find(i))
		}
	}
	for len(todo) > 0 {
		p := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if out[p] {
			continue
		}
		out[p] = true
		todo = append(todo, to[p]...)
		if s.places[p].kind == sfOpaque && s.places[p].elem != 0 { // what an unknown container holds
			todo = append(todo, s.find(s.places[p].elem))
		}
	}
	return out
}

// readNow collects the calls whose value is read on the spot and then dropped: by a call that neither answers nor
// changes its receiver, by an interpolation, or by nothing.
func readNow(file *File, read map[strKey]bool) {
	mark := func(n parser.Node) {
		if c, ok := n.(*parser.CallNode); ok {
			read[strKeyOf(file, c)] = true
		}
	}
	walkNode(file.Root, func(n parser.Node) (bool, bool) {
		switch n := n.(type) {
		case *parser.StatementsNode:
			for i, st := range n.Body {
				if i < len(n.Body)-1 {
					mark(st)
				}
			}
		case *parser.EmbeddedStatementsNode:
			if n.Statements != nil && len(n.Statements.Body) > 0 {
				mark(n.Statements.Body[len(n.Statements.Body)-1])
			}
		case *parser.CallNode:
			if n.Receiver == nil {
				return false, true
			}
			if readsReceiver(n, read[strKeyOf(file, n)]) {
				mark(n.Receiver)
			}
			if r, ok := n.Receiver.(*parser.CallNode); ok && n.Block == nil && (n.Name == "join" || n.Name == "size" || n.Name == "include?" || n.Name == "sum" || n.Name == "to_set") {
				if ba, ok := r.Block.(*parser.BlockArgumentNode); ok { // `xs.map(&:to_s).join`
					read[strKeyOf(file, ba)] = true
				}
			}
		}
		return false, true
	})
}

// readsReceiver: n's value never is or holds its String receiver, and n does not change it. A block method that
// answers its receiver (`s.each_char { }`) does not either when its own value is dropped.
func readsReceiver(n *parser.CallNode, dropped bool) bool {
	switch {
	case isEditName(n.Name), n.Name == "tap", n.Name == "then", n.Name == "yield_self", n.Name == "instance_variable_set":
		return false
	case strSelfReturns[n.Name]:
		return dropped
	case n.Name == "equal?", n.Name == "object_id", n.Name == "__id__", n.Name == "frozen?": // asks which String it is
		return false
	case n.Block != nil && strings.HasPrefix(n.Name, "each_"):
		return dropped
	}
	return strRecvKept[strShape(n)] == "" && strRecvKept[n.Name] == ""
}

// keepsToS reports a to_s call keepToS picked.
func (c *Compiler) keepsToS(file *File, n parser.Node) bool {
	return len(c.strToS) > 0 && file != nil && n != nil && c.strToS[strKeyOf(file, n)]
}

// looseShown reports a user's to_s, inspect or message in a program with mutable Strings held untyped: its value may be one,
// so it keeps its own type under its own Go name, and an adapter answers the runtime's `ToS() String` (decision 619).
func (c *Compiler) looseShown(m *Method) bool {
	return c.strLooseOn && (m.Name == "to_s" || m.Name == "inspect" || m.Name == "message") && m.Kind == kindDef && m.File != nil && !m.File.isPrelude() && !c.gemFile(m.File) &&
		len(m.Params) == 0 && m.Block == nil && !m.generic()
}

// emitLooseShown is looseShown's adapter; one that overrides a typed method already has its parent's (linkOverrides),
// and answers rbToSKept's name with its own.
func (c *Compiler) emitLooseShown(e entry, recv string) {
	if !e.M.shownAny {
		return
	}
	if base, own := strings.CutSuffix(e.M.GoName, looseShownSuffix); own {
		c.declTight(c.funcOf("(self "+recv+")", base, "", "", "String",
			retX(goCall("rbAs", "[String]", goCall("any", "", methodCall(id("self"), e.M.GoName)), strLit("String")))), true)
		return
	}
	c.declTight(c.funcOf("(self "+recv+")", methodGoName(e.M.File, e.M.Name)+looseShownSuffix, "", "", "any",
		retX(goCall("any", "", methodCall(id("self"), e.M.GoName)))), true)
}

const looseShownSuffix = "_own"

// pinLooseRecv evaluates a call's receiver before an argument that edits a String as a statement: Go would otherwise
// read it after (`s.size + s.upcase!.size`, decision 619).
func (f *fctx) pinLooseRecv(n *parser.CallNode, recv expr, args []parser.Node) expr {
	if n.Name != "each" || n.Block == nil { // its loop opens the range (genIterLoop), and its value is the range itself
		recv = f.looseRange(recv, n.Name, len(args))
	}
	if !f.looseOn() || recv.lit || recv.classObj || recv.x == nil || isVoid(recv.typ) {
		return recv
	}
	if !anyArg(args, func(a parser.Node) bool { return anyNode(a, isStringEdit) }) {
		return recv
	}
	recv.x = f.pinX(recv.x)
	return recv
}

// looseRange is a Range receiver whose bounds may be mutable Strings held untyped, as a method reading it sees it.
func (f *fctx) looseRange(recv expr, name string, args int) expr {
	if tc, ok := recv.typ.(TClass); ok && f.looseOn() && tc.C.RubyName == "Range" && len(tc.Args) == 1 && isAny(tc.Args[0]) && (!rangeKeeps[name] || args > 0 && rangeCounts[name]) {
		recv.x = goCall("rbRangeOpen", "", xOf(recv))
	}
	return recv
}

// rangeKeeps are Range's methods that answer the range or a bound itself; the others read a mutable String bound's text.
var rangeKeeps = setOf("begin", "end", "first", "last", "min", "max", "minmax", "equal?", "frozen?", "freeze", "itself", "tap", "then", "dup", "clone", "object_id")

// rangeCounts are the ones that walk the range when given a count (`r.first(2)`).
var rangeCounts = setOf("first", "last", "min", "max")

func anyArg(args []parser.Node, pred func(parser.Node) bool) bool {
	for _, a := range args {
		if pred(a) {
			return true
		}
	}
	return false
}

// isStringEdit is a call that changes a String in place.
func isStringEdit(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	return ok && c.Receiver != nil && isEditName(c.Name)
}

// mayEditString is isStringEdit less one on a receiver known to be something else (`xs << 1`).
func (f *fctx) mayEditString(n parser.Node) bool {
	if !isStringEdit(n) {
		return false
	}
	var t Type
	if catchCompileError(func() { t = stripOpt(f.probeType(n.(*parser.CallNode).Receiver, nil)) }) != nil {
		return true
	}
	tc, ok := t.(TClass)
	return !ok || tc.C.RubyName == "String"
}

// isEditName is a String method that changes its receiver.
func isEditName(name string) bool {
	return strAppendFamily[name] || strBangs[name] != "" || strEditNames[name] || name == "insert" || name == "prepend" || name == "setbyte"
}

// looseShownRead is a user's to_s or inspect whose value is read at once: its text, as the type graph has it.
func (f *fctx) looseShownRead(n *parser.CallNode, recv expr, call func() expr) expr {
	if e, ok := f.looseMessage(n, recv); ok {
		return e
	}
	e := call()
	if n.Name != "to_s" && n.Name != "inspect" && n.Name != "message" || !f.looseOn() || f.lenient() || !isAny(e.typ) || n.Block != nil || len(callArgs(n)) > 0 || f.c.keepsToS(f.f, n) {
		return e
	}
	return f.looseText(e)
}

// looseMessage is an exception's message or to_s the program keeps: a user's `def message = @m` answers its own String.
func (f *fctx) looseMessage(n *parser.CallNode, recv expr) (expr, bool) {
	tc, ok := recv.typ.(TClass)
	helper := map[string]string{"message": "rbMessageKept", "to_s": "rbToSKept", "inspect": "rbInspectKept"}[n.Name]
	if helper == "" || !ok || !f.c.keepsToS(f.f, n) || !tc.C.isSubclassOf(f.c.classes["Exception"]) {
		return expr{}, false
	}
	return expr{x: goCall(helper, "", f.coerceX(n, recv, TAny{})), typ: TAny{}}, true
}

// looseText is a user's to_s or inspect answer as its text now.
func (f *fctx) looseText(e expr) expr {
	if !isAny(e.typ) || !f.looseOn() {
		return e
	}
	return expr{x: goCall("rbAs", "[String]", xOf(e), strLit("String")), typ: f.cls("String")}
}

// emitKeptToS is a kept to_s or inspect: an object answers what its own method does, and a String's to_s is itself.
func (c *Compiler) emitKeptToS() {
	for _, name := range []string{"ToS", "Inspect", "Message"} {
		own := func(ret string) ast.Stmt {
			return caseOf(typesX("interface{ "+name+looseShownSuffix+"() "+ret+" }"), retX(methodCall(id("v"), name+looseShownSuffix)))
		}
		arms := []ast.Stmt{own("any"), own("*StrBuf")}
		if name == "ToS" {
			arms = append(arms, caseOf(typesX("*StrBuf"), retX(id("v"))))
		}
		last := goCall("rb"+name, "", id("a"))
		if name == "Message" { // looseMessage's receiver is an Exception
			arms = append(arms, caseOf(typesX("interface{ ToS"+looseShownSuffix+"() any }"), retX(methodCall(id("v"), "ToS"+looseShownSuffix)))) // Exception#message is to_s
			last = methodCall(&ast.TypeAssertExpr{X: id("a"), Type: goExpr("interface{ Message() String }")}, "Message")
		}
		c.decl(c.funcOf("", "rb"+name+"Kept", "", "a any", "any", typeSwitch("v", id("a"), arms...), retX(last)), false, "")
	}
}

// editsLater: evaluating one of an interpolation's remaining parts runs a call, which may change a String read before it.
func editsLater(ps []parser.Node) bool {
	return anyArg(ps, func(p parser.Node) bool {
		return anyNode(p, func(x parser.Node) bool {
			switch x.(type) {
			case *parser.CallNode, *parser.YieldNode, *parser.SuperNode, *parser.ForwardingSuperNode:
				return true
			}
			return false
		})
	})
}

// looseWrite follows the operator writes the typed analysis leaves opaque: `h[k] += x` stores a new String and
// `h[k] ||= x` the one x is, in h's elements, and a global's or class variable's in its place.
func (s *strFlow) looseWrite(n parser.Node) ([]int, bool) {
	index := func(recv parser.Node, args *parser.ArgumentsNode, val func() []int) []int {
		r := s.eval(recv)
		if args != nil {
			for _, a := range args.Arguments {
				s.eval(a)
			}
		}
		v := val()
		for _, p := range r {
			s.edge(v, s.elemOf(p), n)
		}
		return append(s.elems(r), v...)
	}
	static := func(name string, v []int) []int {
		id := s.static(name, n, nil)
		s.edge(v, id[0], n)
		return id
	}
	fresh := func(value parser.Node) []int {
		s.eval(value)
		return s.freshAt(n)
	}
	switch n := n.(type) {
	case *parser.IndexOperatorWriteNode:
		if n.BinaryOperator != "<<" {
			return index(n.Receiver, n.Arguments, func() []int { return fresh(n.Value) }), true
		}
	case *parser.IndexOrWriteNode:
		return index(n.Receiver, n.Arguments, func() []int { return s.eval(n.Value) }), true
	case *parser.IndexAndWriteNode:
		return index(n.Receiver, n.Arguments, func() []int { return s.eval(n.Value) }), true
	case *parser.GlobalVariableOperatorWriteNode:
		if n.BinaryOperator != "<<" {
			return static(n.Name, fresh(n.Value)), true
		}
	case *parser.GlobalVariableOrWriteNode:
		return static(n.Name, s.eval(n.Value)), true
	case *parser.GlobalVariableAndWriteNode:
		return static(n.Name, s.eval(n.Value)), true
	case *parser.ClassVariableOperatorWriteNode:
		if n.BinaryOperator != "<<" {
			return static(n.Name, fresh(n.Value)), true
		}
	case *parser.ClassVariableOrWriteNode:
		return static(n.Name, s.eval(n.Value)), true
	case *parser.ClassVariableAndWriteNode:
		return static(n.Name, s.eval(n.Value)), true
	case *parser.ConstantOrWriteNode:
		return static(n.Name, s.eval(n.Value)), true
	}
	return nil, false
}

// isOpWrite is `x op= v` in its forms.
func isOpWrite(n parser.Node) bool {
	switch n.(type) {
	case *parser.LocalVariableOperatorWriteNode, *parser.InstanceVariableOperatorWriteNode, *parser.IndexOperatorWriteNode,
		*parser.CallOperatorWriteNode, *parser.GlobalVariableOperatorWriteNode, *parser.ClassVariableOperatorWriteNode:
		return true
	}
	return false
}

// makesHeld is a node whose value may be a new container: a literal, or a call that answers one (`s.split`).
func makesHeld(n parser.Node) bool {
	switch n.(type) {
	case *parser.ArrayNode, *parser.HashNode, *parser.CallNode:
		return true
	}
	return false
}

// looseHeldType is a container type with untyped where it holds Strings, as the program's own `Array[String]` is read
// (resolveNameType): with one type for both, no annotated slot takes a converted copy, which would lose later writes.
func looseHeldType(t Type) (Type, bool) {
	if o, ok := t.(TOpt); ok {
		e, some := looseHeldType(o.Elem)
		return TOpt{Elem: e}, some
	}
	tc, ok := t.(TClass)
	if !ok || tc.C == nil || tc.C.RubyName != "Array" && tc.C.RubyName != "Hash" && tc.C.RubyName != "Set" {
		return t, false
	}
	args, some := make([]Type, len(tc.Args)), false
	for i, a := range tc.Args {
		if isClass(stripOpt(a), "String") {
			args[i], some = TAny{}, true
			continue
		}
		h, held := looseHeldType(a)
		args[i], some = h, some || held
	}
	if !some {
		return t, false
	}
	return TClass{C: tc.C, Args: args}, true
}

// looseHeld converts what makesHeld lists to looseHeldType while it is new and nothing else holds it.
func (f *fctx) looseHeld(n parser.Node, e expr) expr {
	if !f.looseOn() || f.lenient() || e.typ == nil || !makesHeld(n) {
		return e
	}
	t, ok := looseHeldType(e.typ)
	if !ok {
		return e
	}
	if isOpt(e.typ) { // a nilable container's conversion is the one from untyped
		e = expr{x: f.coerceToAnyX(e), typ: TAny{}}
	}
	return withNode(f.coerceX(n, e, t), t)
}

// lateArg is codes[at], a mutable String in a temporary until every argument has run; code reads its text.
type lateArg struct {
	at   int
	code ast.Expr
}

// looseLate: a core method takes a's text, and an argument after it changes a String. MRI's callee reads it after both:
// `x.sub(s, s << "b")` (decision 619).
func (f *fctx) looseLate(m *Method, p Param, a expr, later []parser.Node) bool {
	return f.looseOn() && !f.lenient() && isAny(a.typ) && m.File != nil && m.File.isPrelude() && isClass(stripOpt(p.Type), "String") &&
		anyArg(later, func(x parser.Node) bool { return anyNode(x, f.mayEditString) })
}

// looseRest refuses what looseLate reads late, among a *rest of Strings: `File.join(s, s << "b")`.
func (f *fctx) looseRest(n parser.Node, m *Method, p Param, a expr, later []parser.Node) {
	if f.pass != 2 || !f.looseOn() || f.lenient() || !isAny(a.typ) || isCopy(n) || isAny(p.Type) || mentionsVar(p.Type) || m.File == nil || !m.File.isPrelude() {
		return
	}
	if anyArg(later, func(x parser.Node) bool { return anyNode(x, f.mayEditString) }) {
		f.strErrorf(n, "a String appended to through an alias (decision 543) is passed to `%s` before an argument that changes a String; change it in a statement of its own first", m)
	}
}

// readLate puts each late argument's read after the arguments that follow it.
func (f *fctx) readLate(codes []ast.Expr, late []lateArg) {
	if len(late) == 0 {
		return
	}
	for i := late[0].at + 1; i < len(codes); i++ {
		if pinnableX(codes[i]) {
			codes[i] = f.pinX(codes[i])
		}
	}
	for _, l := range late {
		codes[l.at] = l.code
	}
}
