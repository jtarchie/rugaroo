package compiler

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// subBlockLastMatch is `s.sub(re) { $1 }` / gsub in a frame that reads $~ or $1: MRI sets them to each match while the
// block runs, so the block runner writes the frame's last match first (decision 241); a String block anywhere skips the untyped to_s (decision 489).
func (f *fctx) subBlockLastMatch(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	b, ok := block.(*parser.BlockNode)
	indexed := name == "__gsub_with_index" && len(args) == 2
	if !ok || !indexed && (name != "sub" && name != "gsub" || len(args) != 1) || !isClass(recv.typ, "String") {
		return expr{}, false
	}
	base := "__" + name + "_block"
	if indexed {
		base = name
	}
	e := f.c.classes["String"].lookup(base)
	if e == nil || e.M.Block == nil {
		return expr{}, false
	}
	str := !indexed && f.blockGivesString(n, b, e.M.Block, recv.bin)
	if f.lastMatch == "" && !str {
		return expr{}, false
	}
	r := f.newTmp()
	f.define(goExpr(r), nodeOf(recv))
	pat := f.newTmp()
	f.define(goExpr(pat), goCall("rbPattern", "", f.coerce(args[0], f.genExpr(args[0], nil), TAny{})))
	sig, suffix := e.M.Block, ""
	if str { // a String replacement needs no to_s through an untyped value (decision 489)
		s := *sig
		s.Ret, sig, suffix = f.cls("String"), &s, "S"
	}
	f.binNext = recv.bin // a binary String's matches and block param are bytes (decision 352)
	blk := f.genClosure(n, b, sig, map[string]Type{})
	if indexed {
		blk = goCall("rbIndexed", "", f.coerce(args[1], f.genExpr(args[1], nil), f.cls("Integer")), blk)
	}
	count := ast.Expr(&ast.UnaryExpr{Op: token.SUB, X: &ast.BasicLit{Kind: token.INT, Value: "1"}})
	if name == "sub" {
		count = goExpr("1")
	}
	sub := "rbReSub"
	if recv.bin {
		sub = "rbReSubBin"
	}
	repl := ast.Expr(callOf(ast.NewIdent("rbReBlock"+suffix), blk))
	if f.lastMatch != "" { // the call ends with the last match, or with what sub's block left; nil when nothing matched
		sub = strings.Replace(sub, "rbReSub", "rbReSubLM", 1)
		repl = callOf(ast.NewIdent("rbReBlockLM"+suffix), &ast.UnaryExpr{Op: token.AND, X: goExpr(f.lastMatch)}, goExpr(pat), blk)
		code := callOf(goExpr(sub), addr(goExpr(f.lastMatch)), goExpr(pat), callOf(ast.NewIdent("string"), goExpr(r)), count, repl)
		return expr{x: callOf(leaf("String"), code), typ: f.cls("String"), bin: recv.bin, binDeps: recv.binDeps}, true
	}
	code := ast.Expr(callOf(leaf("String"), callOf(goExpr(sub), goExpr(pat), callOf(ast.NewIdent("string"), goExpr(r)), count, repl)))
	return expr{x: code, typ: f.cls("String"), bin: recv.bin, binDeps: recv.binDeps}, true
}

// blockGivesString: the block's value is always a String, so MRI's to_s of it is the String itself.
func (f *fctx) blockGivesString(n parser.Node, b *parser.BlockNode, sig *BlockSig, bin bool) bool {
	var got Type
	err := f.try(func() {
		f.probe(func() {
			s := *sig
			s.Ret = TVar{Name: "U"}
			env := map[string]Type{}
			f.binNext = bin
			f.genClosure(n, b, &s, env)
			got = env["U"]
		})
	})
	return err == nil && isClass(got, "String")
}

// scanBlockLastMatch is `s.scan(re) { ... Regexp.last_match ... }` with a block of no parameters, in a frame that reads
// $~ (rubocop's FormatString): each match's MatchData is the frame's last match while the block runs, as MRI's. It runs
// as `s.__scan_matches(re).each { |m| <$~ = m>; ... }` and answers the receiver (decision 444).
func (f *fctx) scanBlockLastMatch(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	b, ok := block.(*parser.BlockNode)
	if f.lastMatch == "" || !ok || name != "scan" || len(args) != 1 || b.Body == nil || !f.heldAsAny(recv.typ) && !isClass(recv.typ, "String") {
		return expr{}, false
	}
	st, ok := b.Body.(*parser.StatementsNode)
	if !ok {
		return expr{}, false
	}
	loc, m := b.Location, "rb_m_"
	bind, ok := f.scanParamBind(b, args[0], m)
	if !ok {
		return expr{}, false
	}
	r := f.newTmp()
	f.define(goExpr(r), typedConst(nodeOf(recv), f.c.goTypeX(recv.typ))) // a literal receiver is Go's string, not String
	set := &exprNode{Node: &parser.NilNode{Location: loc}, e: expr{x: callOf(lineLit("()", define([]ast.Expr{id("m_")}, rbAsCall("*MatchData", goCall("any", "", id(goLocalName(m))), "MatchData")), assign([]ast.Expr{goExpr(f.lastMatch)}, addr(id("m_"))))), typ: TVoid{}, stmt: true}}
	blk := &parser.BlockNode{Location: loc, Locals: append([]string{m}, b.Locals...),
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: m}}}},
		Body:       &parser.StatementsNode{Location: st.Location, Body: append(append([]parser.Node{set}, bind...), st.Body...)}}
	matches := f.genMethodCall(n, expr{x: goExpr(r), typ: recv.typ}, "__scan_matches", args, nil)
	ms := f.newTmp()
	f.define(goExpr(ms), nodeOf(matches))
	f.genStmt(&parser.CallNode{Location: loc, Receiver: &exprNode{Node: &parser.NilNode{Location: loc}, e: expr{x: goExpr(ms), typ: matches.typ}}, Name: "each", Block: blk}, tail{})
	all := f.coerce(n, expr{x: goExpr(ms), typ: matches.typ}, TClass{C: f.c.classes["Array"], Args: []Type{f.cls("MatchData")}}) // untyped from an untyped receiver
	f.exprStmt(goCall("rbLMScanned", "", addr(goExpr(f.lastMatch)), all))
	return expr{x: goExpr(r), typ: recv.typ}, true
}

// scanParamBind binds a scan block's plain params to what MRI yields (groups when the literal has any, else the text); not ok when only run time knows.
func (f *fctx) scanParamBind(b *parser.BlockNode, pat parser.Node, m string) ([]parser.Node, bool) {
	if b.Parameters == nil {
		return nil, true
	}
	bp, ok := b.Parameters.(*parser.BlockParametersNode)
	if !ok || bp.Parameters == nil || len(bp.Locals) > 0 {
		return nil, false
	}
	ps := bp.Parameters
	if len(ps.Requireds) == 0 || len(ps.Optionals) > 0 || ps.Rest != nil || len(ps.Posts) > 0 || len(ps.Keywords) > 0 || ps.KeywordRest != nil || ps.Block != nil {
		return nil, false
	}
	g, ok := f.literalGroups(pat)
	if !ok {
		return nil, false
	}
	loc := b.Location
	val := &parser.CallNode{Location: loc, Receiver: &parser.LocalVariableReadNode{Location: loc, Name: m}, Name: "to_s"}
	if g > 0 {
		val.Name = "captures"
	}
	var targets []parser.Node
	for _, p := range ps.Requireds {
		rp, ok := p.(*parser.RequiredParameterNode)
		if !ok {
			return nil, false
		}
		targets = append(targets, &parser.LocalVariableTargetNode{Location: loc, Name: rp.Name})
	}
	if len(targets) == 1 {
		return []parser.Node{&parser.LocalVariableWriteNode{Location: loc, Name: targets[0].(*parser.LocalVariableTargetNode).Name, Value: val}}, true
	}
	return []parser.Node{&parser.MultiWriteNode{Location: loc, Lefts: targets, Value: val}}, true
}

// grepBlockLastMatch is `xs.grep(re) { $1 }` / grep_v on an Array in a frame that reads $~: each test sets the
// frame's last match before the block runs, as MRI's (decision 171's frame variable, handed to the runner).
func (f *fctx) grepBlockLastMatch(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	b, ok := block.(*parser.BlockNode)
	if f.lastMatch == "" || !ok || name != "grep" && name != "grep_v" || len(args) != 1 {
		return expr{}, false
	}
	at, ok := recv.typ.(TClass)
	if !ok || at.C.RubyName != "Array" || len(at.Args) != 1 {
		return expr{}, false
	}
	if !isClass(f.probeType(args[0], nil), "Regexp") {
		return expr{}, false
	}
	e := f.c.classes["Array"].lookup("__" + name + "_block")
	if e == nil || e.M.Block == nil {
		return expr{}, false
	}
	r := f.newTmp()
	f.define(goExpr(r), nodeOf(recv))
	pat := f.newTmp()
	f.define(goExpr(pat), xOf(f.genExpr(args[0], nil)))
	env := map[string]Type{"E": at.Args[0]}
	blk := f.genClosure(n, b, e.M.Block, env)
	code := goCall("rbGrepLM", "", addr(goExpr(f.lastMatch)), id(pat), selX(id(r), "s"), id(strconv.FormatBool(name == "grep_v")), blk)
	return expr{x: code, typ: TClass{C: f.c.classes["Array"], Args: []Type{subst(e.M.Block.Ret, env)}}}, true
}

// lastMatchKept is gen with the call n's own $~ already seen to: neither genMatchSet nor lastMatchCall takes it again.
func (f *fctx) lastMatchKept(n parser.Node, gen func() expr) expr {
	saved := f.lastMatchDone
	f.lastMatchDone = n
	defer func() { f.lastMatchDone = saved }()
	return gen()
}

// lastMatchFrom is how a core method that matches sets its caller's $~, as MRI's C code does.
type lastMatchFrom int

const (
	lmNone  lastMatchFrom = iota
	lmFirst               // the first match, or nil
	lmLast                // the last of all matches (gsub, scan)
	lmRlast               // the match with the last start (rpartition)
	lmIndex               // the match at the index the call answers
	lmStart               // a match at the start
	lmSplit               // the separator a limit stopped at, else nil: the last search failed
	lmMatch               // the MatchData the call answers
	lmEqq                 // Regexp#===
	lmTests               // any?(re): the last element tested
	lmGrep                // grep with a block; without one MRI leaves $~ alone
)

// lastMatchFroms are the methods that set $~, by the names their calls are compiled under. match?, a String argument to any
// but sub, gsub, scan and match, and every other method leave it alone.
var lastMatchFroms = map[string]lastMatchFrom{
	"sub": lmFirst, "[]": lmFirst, "slice": lmFirst, "partition": lmFirst, "__with_regexp": lmFirst, "[]=": lmFirst,
	"sub!": lmFirst, "slice!": lmFirst, "gsub": lmLast, "gsub!": lmLast, "scan": lmLast, "rpartition": lmRlast,
	"index": lmIndex, "rindex": lmIndex, "byteindex": lmIndex, "byterindex": lmIndex, "start_with?": lmStart, "split": lmSplit,
	"match": lmMatch, "=~": lmFirst, "===": lmEqq, "any?": lmTests, "all?": lmTests, "none?": lmTests, "one?": lmTests,
	"grep": lmGrep, "grep_v": lmGrep,
}

// lastMatchFirst are the calls whose $~ is stored before they run: they change their receiver, or raise on a failed match.
var lastMatchFirst = setOf("[]=", "__with_regexp", "sub!", "gsub!", "slice!")

// lastMatchCall is a call of a method that sets $~ in a frame that reads it: the call as anywhere else, and the match it
// made stored (prelude/go/lastmatch.go). A frame that reads no $~ never gets here (decision 171).
func (f *fctx) lastMatchCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	from := lastMatchFroms[name]
	if f.lastMatch == "" || from == lmNone || n == nil || f.lastMatchDone == n || len(args) == 0 || recv.classObj || raisesFirst(recv) || slicePatternTest(name, args) {
		return expr{}, false
	}
	recv = f.lastMatchString(recv, name)
	lit, _ := block.(*parser.BlockNode)
	switch from { //nolint:exhaustive // the rest are String's and Regexp's
	case lmTests:
		return f.testsLastMatch(n, recv, name, args, block)
	case lmGrep:
		if lit == nil || len(args) != 1 {
			return expr{}, false
		}
		return f.grepLastMatch(n, recv, name, args, lit)
	}
	if isClass(recv.typ, "Pathname") && name == "sub" && block == nil { // its path's sub
		return f.pathnameLastMatch(n, recv, name, args), true
	}
	return f.textLastMatch(n, recv, name, args, block, from)
}

// textLastMatch is lastMatchCall for a method of String, Symbol or Regexp.
func (f *fctx) textLastMatch(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node, from lastMatchFrom) (expr, bool) {
	text := isClass(recv.typ, "String") || isClass(recv.typ, "Symbol")
	loose, rx := f.heldAsAny(recv.typ), isClass(recv.typ, "Regexp")
	if !loose && !rx && (!text || from == lmEqq) || rx && from != lmEqq && from != lmMatch && name != "=~" {
		return expr{}, false
	}
	lit, _ := block.(*parser.BlockNode)
	pt := Type(TAny{})
	if !isSplat(args[0]) {
		pt = f.probeType(args[0], nil)
	}
	anyText := (from == lmFirst || from == lmLast) && (strings.HasPrefix(name, "sub") || strings.HasPrefix(name, "gsub") || name == "scan")
	if !rx && from != lmMatch && from != lmEqq && !f.lastMatchPattern(from, args, pt, anyText) {
		return expr{}, false
	}
	if from == lmLast && name != "scan" && len(args) == 1 && block == nil && !isSplat(args[0]) {
		return f.gsubEnumLastMatch(n, recv, name, args[0])
	}
	if lit != nil {
		if e, ok := f.blockLastMatch(n, recv, name, args, lit, from, anyText); ok {
			return e, true
		}
	}
	recv.x = f.pinX(f.materialize(recv))
	recv.lit = false
	args = f.pinArgs(args, len(args))
	if from == lmMatch {
		return f.keepsLastMatch(n, recv, name, args, block, loose), true
	}
	if from == lmEqq && rx {
		return expr{x: goCall("Boolean", "", goCall("rbLMEqq", "", addr(goExpr(f.lastMatch)), xOf(recv), f.coerce(args[0], f.genExpr(args[0], nil), TAny{}))), typ: f.cls("Boolean")}, true
	}
	return f.callThenLastMatch(n, recv, name, args, block, f.lastMatchSetter(n, recv, name, from, args, pt, anyText)), true
}

// gsubEnumLastMatch is a blockless `s.gsub(pat)`: an Enumerator that stores each match as the frame's last (rbGsubEnum).
func (f *fctx) gsubEnumLastMatch(n parser.Node, recv expr, name string, pat parser.Node) (expr, bool) {
	if name != "gsub" || !isClass(recv.typ, "String") {
		f.warn(n, "%s without a block answers an Enumerator, which does not set $~ (decision 171)", name)
		return expr{}, false
	}
	s := f.pinX(goCall("string", "", nodeOf(recv)))
	p := f.pinX(f.coerce(pat, f.genExpr(pat, nil), TAny{}))
	return expr{x: goCall("rbGsubEnum", "", addr(goExpr(f.lastMatch)), goCall("rbPattern", "", p), p, s), typ: TClass{C: f.c.classes["Enumerator"], Args: []Type{f.cls("String")}}}, true
}

// callThenLastMatch is the call, then set, which finds and stores its match. The methods that change recv, or may raise
// after matching, are the other way round.
func (f *fctx) callThenLastMatch(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node, set func(ast.Expr) ast.Expr) expr {
	call := func() expr {
		return f.lastMatchKept(n, func() expr { return f.genMethodCall(n, recv, name, args, block) })
	}
	if lastMatchFirst[name] || name == "[]" && len(args) > 1 { // the last raises for a group the pattern lacks
		f.exprStmt(set(goExpr("false")))
		return call()
	}
	e := call()
	if e.noreturn || e.x == nil {
		return e
	}
	if e.stmt || isVoid(e.typ) || isNil(e.typ) {
		f.emitExprStmt(n, e)
		f.exprStmt(set(goExpr("false")))
		return expr{x: leaf("nil"), typ: TNil{}, done: true}
	}
	e.x, e.lit, e.view, e.done, e.assert, e.ctor = set(f.materialize(e)), false, nil, false, false, false
	return e
}

// lastMatchPattern reports that a call's pattern may set $~: a Regexp, or for sub, gsub and scan (anyText) a String too.
func (f *fctx) lastMatchPattern(from lastMatchFrom, args []parser.Node, pt Type, anyText bool) bool {
	if from == lmStart {
		return slices.ContainsFunc(args, func(a parser.Node) bool { return isSplat(a) || f.mayBeRegexp(f.probeType(a, nil)) })
	}
	return f.mayBeRegexp(pt) || anyText && isClass(stripOpt(pt), "String")
}

// blockLastMatch is a call whose block sees each match.
func (f *fctx) blockLastMatch(n parser.Node, recv expr, name string, args []parser.Node, lit *parser.BlockNode, from lastMatchFrom, anyText bool) (expr, bool) {
	if isClass(recv.typ, "String") || isClass(recv.typ, "Symbol") && !recv.bin {
		if e, ok := f.scanBlockLastMatch(n, recv, name, args, lit); ok {
			return e, true
		}
		if e, ok := f.subBlockLastMatch(n, recv, name, args, lit); ok {
			return e, true
		}
	}
	if anyText && len(args) == 1 && !isSplat(args[0]) {
		return f.stepsLastMatch(n, recv, name, args, lit), true
	}
	if from == lmSplit && readsLastMatch(lit) {
		f.warn(n, "$~ inside split's block is not set to the separator (decision 171)")
	}
	return expr{}, false
}

// lastMatchString is recv, or the String inside a String subclass's object, when name is the String's own method.
func (f *fctx) lastMatchString(recv expr, name string) expr {
	c := classOf(recv.typ)
	if c == nil || c.Super == nil || c.Super.RubyName != "String" {
		return recv
	}
	if e := c.lookup(name); e == nil || e.Owner == c {
		return recv
	}
	return expr{x: embeddedSuper(c, f.pinX(recv.x)), typ: TClass{C: c.Super}}
}

// pathnameLastMatch is path.sub(pat, to): its path's.
func (f *fctx) pathnameLastMatch(n parser.Node, recv expr, name string, args []parser.Node) expr {
	recv.x = f.pinX(recv.x)
	args = f.pinArgs(args, len(args))
	e := f.lastMatchKept(n, func() expr { return f.genMethodCall(n, recv, name, args, nil) })
	path := f.genMethodCall(n, recv, "to_s", nil, nil)
	e.x = goCall("rbLMCall", "", addr(goExpr(f.lastMatch)), strLit(name), f.coerce(n, path, TAny{}),
		&ast.CompositeLit{Type: &ast.ArrayType{Elt: id("any")}, Elts: []ast.Expr{f.coerce(args[0], f.genExpr(args[0], nil), TAny{})}}, xOf(e))
	return e
}

// lastMatchSetter is the call that stores the match name(args) made on recv, and answers its argument, the call's value.
func (f *fctx) lastMatchSetter(n parser.Node, recv expr, name string, from lastMatchFrom, args []parser.Node, pt Type, anyText bool) func(ast.Expr) ast.Expr {
	lm := addr(goExpr(f.lastMatch))
	str := func(e expr) ast.Expr { return goCall("string", "", xOf(e)) }
	argX := func(i int) expr { return f.genExpr(args[i], nil) }
	rx, limitOK := isClass(recv.typ, "Regexp"), len(args) < 2
	if from == lmSplit && len(args) == 2 {
		limitOK = isClass(f.probeType(args[1], nil), "Integer")
	}
	subj, bin := recv, recv.bin
	if rx {
		subj = argX(0)
		bin = subj.bin
	}
	typed := (isClass(subj.typ, "String") || isClass(subj.typ, "Symbol")) && !slices.ContainsFunc(args, isSplat)
	binX := goExpr(strconv.FormatBool(bin))
	switch {
	case !typed, from == lmStart && len(args) != 1, !limitOK:
	case rx:
		return func(v ast.Expr) ast.Expr { return goCall("rbLMFirst", "", lm, xOf(recv), str(subj), binX, v) }
	case anyText && isClass(pt, "String"):
		return func(v ast.Expr) ast.Expr {
			return goCall("rbLMStr", "", lm, str(argX(0)), str(subj), goExpr(strconv.FormatBool(from == lmLast)), v)
		}
	case isClass(pt, "Regexp"):
		re := xOf(argX(0))
		switch from { //nolint:exhaustive // the others do not reach here
		case lmIndex:
			bytes := goExpr(strconv.FormatBool(strings.HasPrefix(name, "byte")))
			return func(v ast.Expr) ast.Expr { return goCall("rbLMIndex", "", lm, re, str(subj), binX, bytes, v) }
		case lmSplit:
			limit := intLit("0")
			if len(args) == 2 {
				limit = goCall("int", "", f.coerce(args[1], argX(1), f.cls("Integer")))
			}
			return func(v ast.Expr) ast.Expr { return goCall("rbLMSplit", "", lm, re, str(subj), limit, binX, v) }
		}
		fn := map[lastMatchFrom]string{lmFirst: "rbLMFirst", lmLast: "rbLMFinal", lmRlast: "rbLMRlast", lmStart: "rbLMStart"}[from]
		return func(v ast.Expr) ast.Expr { return goCall(fn, "", lm, re, str(subj), binX, v) }
	}
	vals, ok := f.anySpread(args)
	if !ok {
		use := args[:1]
		if from == lmStart || from == lmSplit {
			use = args
		}
		xs := make([]ast.Expr, len(use))
		for i, a := range use {
			xs[i] = f.coerce(a, f.genExpr(a, nil), TAny{})
		}
		vals = &ast.CompositeLit{Type: &ast.ArrayType{Elt: id("any")}, Elts: xs}
	}
	plain := strings.TrimRight(name, "!=")
	if name == "===" || name == "=~" {
		plain = name
	}
	return func(v ast.Expr) ast.Expr {
		return goCall("rbLMCall", "", lm, strLit(plain), f.coerce(n, recv, TAny{}), vals, v)
	}
}

// keepsLastMatch is `match`, whose MatchData is $~ itself; a block runs after it is stored.
func (f *fctx) keepsLastMatch(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node, loose bool) expr {
	call := func(block parser.Node) expr {
		return f.lastMatchKept(n, func() expr { return f.genMethodCall(n, recv, name, args, block) })
	}
	m := call(nil)
	lm := addr(goExpr(f.lastMatch))
	switch md := f.cls("MatchData"); {
	case typeEq(m.typ, TOpt{Elem: md}):
		m = expr{x: goCall("rbMatchKeep", "", lm, xOf(m)), typ: m.typ, bin: m.bin, binDeps: m.binDeps}
	case loose && !isVoid(m.typ) && !m.noreturn:
		m.x, m.view = goCall("rbLMCall", "", lm, strLit(name), f.coerce(n, recv, TAny{}), goExpr("[]any{nil}"), f.materialize(m)), nil
	default:
		return m
	}
	if block == nil {
		return m
	}
	f.discardStmt(xOf(m))
	return call(block)
}

// mayBeRegexp: a value of type t can be a Regexp at run time.
func (f *fctx) mayBeRegexp(t Type) bool {
	t = stripOpt(t)
	if u, ok := t.(TUnion); ok {
		return slices.ContainsFunc(u.Members, f.mayBeRegexp)
	}
	return isClass(t, "Regexp") || f.heldAsAny(t)
}

// slicePatternTest is slicePattern's own `pat === x`: MRI runs it inside an Enumerator, whose $~ no method sees.
func slicePatternTest(name string, args []parser.Node) bool {
	lv, ok := args[0].(*parser.LocalVariableReadNode)
	return ok && name == "===" && lv.Name == slicePatternVar
}

// testsLastMatch is `xs.any?(pat)` as the block form, whose every `pat === x` sets $~.
func (f *fctx) testsLastMatch(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if block != nil || len(args) != 1 || isSplat(args[0]) || !f.mayBeRegexp(f.probeType(args[0], nil)) {
		return expr{}, false
	}
	if c := classOf(recv.typ); c == nil && !f.heldAsAny(recv.typ) || c != nil && !slices.Contains(c.allAncestors(), f.c.classes["Enumerable"]) {
		return expr{}, false
	}
	recv.x = f.pinX(recv.x)
	args = f.pinArgs(args, 1)
	if f.heldAsAny(recv.typ) || classOf(recv.typ).RubyName == "Hash" { // no block on an untyped receiver, and a Hash pattern test gets the pair: the elements are tested again
		e := f.lastMatchKept(n, func() expr { return f.genMethodCall(n, recv, name, args, nil) })
		if e.noreturn || e.x == nil {
			return e, true
		}
		pat := f.coerce(args[0], f.genExpr(args[0], nil), TAny{})
		e.x, e.lit, e.view = goCall("rbLMTests", "", addr(goExpr(f.lastMatch)), strLit(name), f.coerce(n, recv, TAny{}), pat, f.materialize(e)), false, nil
		return e, true
	}
	return f.genMethodCall(n, recv, name, nil, eqqBlock(n.GetLocation(), args[0], "last_match_x_")), true
}

// eqqBlock is `{ |x| pat === x }`.
func eqqBlock(loc parser.Location, pat parser.Node, x string) *parser.BlockNode {
	return paramBlock(loc, x, &parser.CallNode{Location: loc, Receiver: pat, Name: "===", Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{&parser.LocalVariableReadNode{Location: loc, Name: x}}}})
}

// paramBlock is `{ |x| body }`.
func paramBlock(loc parser.Location, x string, body parser.Node) *parser.BlockNode {
	return &parser.BlockNode{Location: loc, Locals: []string{x},
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: x}}}},
		Body:       &parser.StatementsNode{Location: loc, Body: []parser.Node{body}}}
}

// grepLastMatch is grep or grep_v with a block on what grepBlockLastMatch does not take: a collection that is not an
// Array, or a pattern only the run knows.
func (f *fctx) grepLastMatch(n parser.Node, recv expr, name string, args []parser.Node, b *parser.BlockNode) (expr, bool) {
	if isSplat(args[0]) || !f.mayBeRegexp(f.probeType(args[0], nil)) {
		return expr{}, false
	}
	c := classOf(recv.typ)
	if c == nil && !f.heldAsAny(recv.typ) || c != nil && !slices.Contains(c.allAncestors(), f.c.classes["Enumerable"]) {
		return expr{}, false
	}
	if c != nil && strings.HasSuffix(c.RubyName, "Lazy") { // each element's test, then its block, as the elements are asked for
		keep := map[string]string{"grep": "select", "grep_v": "reject"}[name]
		args = f.pinArgs(args, 1)
		return f.genMethodCall(n, f.genMethodCall(n, recv, keep, nil, eqqBlock(b.Location, args[0], "last_match_x_")), "map", nil, b), true
	}
	if c != nil && c.RubyName != "Array" {
		recv = f.genMethodCall(n, recv, "to_a", nil, nil)
	}
	if e, ok := f.grepBlockLastMatch(n, recv, name, args, b); ok {
		return e, true
	}
	return f.stepsLastMatch(n, recv, name, args, b), true
}

// stepsLastMatch is a call with a literal block that runs once per match, where the method does not say which: the matches
// are found first, and the block's first statement stores its own.
func (f *fctx) stepsLastMatch(n parser.Node, recv expr, name string, args []parser.Node, b *parser.BlockNode) expr {
	recv.x = f.pinX(f.materialize(recv))
	recv.lit = false
	args = f.pinArgs(args, len(args))
	st := goExpr(f.newTmp())
	lm, on, pat := addr(goExpr(f.lastMatch)), f.coerce(n, recv, TAny{}), f.coerce(args[0], f.genExpr(args[0], nil), TAny{})
	if strings.HasPrefix(name, "grep") {
		f.define(st, goCall("rbLMGrep", "", lm, pat, on, id(strconv.FormatBool(name == "grep_v"))))
	} else {
		f.define(st, goCall("rbLMBlock", "", lm, strLit(strings.TrimSuffix(name, "!")), on, pat))
	}
	loc := b.Location
	next := &exprNode{Node: &parser.NilNode{Location: loc}, e: expr{x: methodCall(st, "next"), typ: TVoid{}, stmt: true}}
	blk := *b
	switch body := b.Body.(type) {
	case nil:
	case *parser.StatementsNode:
		blk.Body = &parser.StatementsNode{Location: body.Location, Body: append([]parser.Node{next}, body.Body...)}
	default:
		blk.Body = &parser.StatementsNode{Location: loc, Body: []parser.Node{next, body}}
	}
	e := f.lastMatchKept(n, func() expr { return f.genMethodCall(n, recv, name, args, &blk) })
	if e.noreturn {
		return e
	}
	if e.x == nil || e.stmt || e.done || isVoid(e.typ) || isNil(e.typ) {
		f.emitExprStmt(n, e)
		f.exprStmt(goCall("rbLMDone", "", st, goExpr("false")))
		e.stmt = false
		e.done = true
		if e.x == nil || isVoid(e.typ) || isNil(e.typ) {
			return expr{x: leaf("nil"), typ: TNil{}, done: true}
		}
		return e
	}
	e.x, e.lit, e.view, e.assert, e.ctor = goCall("rbLMDone", "", st, f.materialize(e)), false, nil, false, false
	return e
}

// caseLastMatch is caseEqq for a pattern that is, or may be, a Regexp in a frame that reads $~: each test sets it.
func (f *fctx) caseLastMatch(cond parser.Node, subj expr) (ast.Expr, bool) {
	if f.lastMatch == "" || f.lastMatchDone == cond || isSplat(cond) || f.classRef(cond) != nil {
		return nil, false
	}
	t := f.probeType(cond, subj.typ)
	if !f.mayBeRegexp(t) {
		return nil, false
	}
	lm, x := addr(goExpr(f.lastMatch)), f.coerce(cond, subj, TAny{})
	if isClass(t, "Regexp") {
		return goCall("rbLMEqq", "", lm, xOf(f.genExpr(cond, nil)), x), true
	}
	if held, ok := cond.(*exprNode); !pureNode(cond) && (!ok || !isSimpleX(held.e.x)) { // a splat's element is already a name, inside its own closure
		cond = f.pinArgs([]parser.Node{cond}, 1)[0]
	}
	test := goCall("rbLMTest", "", lm, f.coerce(cond, f.genExpr(cond, nil), TAny{}), x)
	var eqq ast.Expr
	f.lastMatchKept(cond, func() expr {
		eqq = f.caseEqq(cond, subj)
		return expr{}
	})
	return binX(test, token.LAND, eqq), true
}

// lastMatchVar is the Go variable holding the frame's last match ($~, decision 171).
func (f *fctx) lastMatchVar(n parser.Node) ast.Expr {
	if f.lastMatch == "" {
		f.errorf(n, "$~ and $1..$9 are read only in the method whose =~ sets them (decision 171)")
	}
	return goExpr(f.lastMatch)
}

// genMatchSet is `str =~ re` / `re =~ str` in a frame that reads $~ or $1..$9: it records the match (decision 171).
func (f *fctx) genMatchSet(n *parser.CallNode) (expr, bool) {
	args := callArgs(n)
	if f.lastMatch == "" || f.lastMatchDone == parser.Node(n) || n.Receiver == nil || n.Block != nil {
		return expr{}, false
	}
	if n.Name == "!~" && len(args) == 1 { // `next if text !~ RE`, then Regexp.last_match(1): `!(text =~ RE)`, which sets $~ (decision 444)
		eq := *n
		eq.Name = "=~"
		return f.genExpr(&parser.CallNode{Location: n.Location, Receiver: &parser.ParenthesesNode{Location: n.Location, Body: &parser.StatementsNode{Location: n.Location, Body: []parser.Node{&eq}}}, Name: "!", MessageLoc: n.MessageLoc}, nil), true
	}
	if len(args) == 2 && n.Name == "match" && isClass(f.probeType(n.Receiver, nil), "Regexp") { // re.match(str, pos) (decision 368)
		m := f.lastMatchKept(n, func() expr { return f.genExpr(n, nil) })
		return expr{x: goCall("rbMatchKeep", "", &ast.UnaryExpr{Op: token.AND, X: goExpr(f.lastMatch)}, xOf(m)), typ: m.typ}, true
	}
	if len(args) != 1 {
		return expr{}, false
	}
	var recvE, argE expr
	f.probe(func() { recvE, argE = f.genExpr(n.Receiver, nil), f.genExpr(args[0], nil) })
	recvT, argT := recvE.typ, argE.typ
	re, subj, bin := args[0], n.Receiver, recvE.bin
	if isClass(recvT, "Regexp") {
		re, subj, bin = n.Receiver, args[0], argE.bin
	}
	switch {
	case f.c.matchSetType(n) != nil:
	case n.Name == "index" && isClass(argT, "Regexp") && (isClass(recvT, "String") || isAny(recvT) && f.looseOn() && !f.lenient()): // String#index(re) sets $~ too, of one held untyped as well (decision 619)
	case n.Name == "match" && (isClass(recvT, "Regexp") || isClass(argT, "Regexp")):
	default:
		return expr{}, false
	}
	match := &parser.CallNode{Location: n.Location, Receiver: re, Name: "match", MessageLoc: n.MessageLoc,
		Arguments: &parser.ArgumentsNode{Location: n.Location, Arguments: []parser.Node{subj}}}
	m := f.lastMatchKept(match, func() expr { return f.genExpr(match, nil) }) // the plain match call
	if n.Name == "match" {
		return expr{x: goCall("rbMatchKeep", "", &ast.UnaryExpr{Op: token.AND, X: goExpr(f.lastMatch)}, xOf(m)), typ: m.typ}, true
	}
	if isAny(m.typ) { // `str =~ pattern` of an untyped pattern in gem code: a Regexp's match, or nil
		m = withNode(f.coerce(n, m, TOpt{Elem: f.cls("MatchData")}), TOpt{Elem: f.cls("MatchData")})
	}
	set := "rbMatchSet"
	if bin { // a binary subject's =~ is a byte index (decision 352)
		set = "rbMatchSetBin"
	}
	return expr{x: goCall("rbOptFromPtr", "", callOf(goExpr(set), &ast.UnaryExpr{Op: token.AND, X: goExpr(f.lastMatch)}, xOf(m))), typ: TOpt{Elem: f.cls("Integer")}}, true
}

// matchSetType is what `a =~ b` answers in a frame that reads $~ (readsLastMatch): the match's index whatever a and b
// are, since genMatchSet compiles it as a Regexp match. nil for any other call. The type graph asks it too.
func (c *Compiler) matchSetType(n *parser.CallNode) Type {
	if n.Name != "=~" || n.Receiver == nil || n.Block != nil || len(callArgs(n)) != 1 {
		return nil
	}
	return TOpt{Elem: TClass{C: c.classes["Integer"]}}
}

// declareLastMatch declares rbLM_ in the frame of body when it reads $~. It goes before the prologue: a default value
// (`def m(x = s[/re/])`) sets it too.
func (f *fctx) declareLastMatch(body parser.Node) {
	f.lastMatch = ""
	reads := readsLastMatch(body)
	if f.m != nil && f.m.Node != nil && body == f.m.Node.Body {
		reads = defReadsLastMatch(f.m.Node)
	}
	if !reads {
		return
	}
	f.lastMatch = "rbLM_"
	f.varDecl("rbLM_", f.c.goType(TOpt{Elem: f.cls("MatchData")}), nil)
	f.assignTo(leaf("_"), ast.NewIdent("rbLM_")) // the read may sit in a gem statement that was skipped (decision 205)
}

// defReadsLastMatch is readsLastMatch for a def, whose defaults are in its frame too (`def m(s, a = s =~ /re/, b = $1)`).
func defReadsLastMatch(d *parser.DefNode) bool {
	return readsLastMatch(d.Body) || d.Parameters != nil && readsLastMatch(d.Parameters)
}

// readsLastMatch reports whether body reads $~, $& or $1..$9, so its frame keeps the last match (decision 171).
func readsLastMatch(body parser.Node) bool {
	return anyNode(body, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.NumberedReferenceReadNode, *parser.BackReferenceReadNode:
			return true
		case *parser.GlobalVariableReadNode:
			return n.Name == "$~" || n.Name == "$LAST_MATCH_INFO" || englishMatchRefs[n.Name] != ""
		case *parser.CallNode: // Regexp.last_match reads the frame's $~ too
			n = unsentLastMatch(n)
			return isRegexpConst(n.Receiver) && n.Name == "last_match"
		}
		return false
	})
}

// genMatchRef is $1..$9 or $&: a group of the frame's last match (decision 171).
func (f *fctx) genMatchRef(n parser.Node) expr {
	group := 0
	switch n := n.(type) {
	case *parser.NumberedReferenceReadNode:
		group = int(n.Number)
	case *parser.BackReferenceReadNode:
		if fn := map[string]string{"$`": "rbLMPre", "$'": "rbLMPost", "$+": "rbLMLast"}[n.Name]; fn != "" { // decision 414
			return expr{x: callOf(goExpr(fn), f.lastMatchVar(n)), typ: TOpt{Elem: f.cls("String")}}
		}
	}
	return expr{x: goCall("rbLMGroup", "", f.lastMatchVar(n), intLit(strconv.Itoa(group))), typ: TOpt{Elem: f.cls("String")}}
}
