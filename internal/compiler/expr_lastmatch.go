package compiler

import (
	"go/ast"
	"go/token"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// subBlockLastMatch is `s.sub(re) { $1 }` / gsub in a frame that reads $~ or $1: MRI sets them to each match while the
// block runs, so the block runner writes the frame's last match first (decision 241); a String block anywhere skips the untyped to_s (decision 489).
func (f *fctx) subBlockLastMatch(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	b, ok := block.(*parser.BlockNode)
	if !ok || name != "sub" && name != "gsub" || len(args) != 1 || !isClass(recv.typ, "String") {
		return expr{}, false
	}
	e := f.c.classes["String"].lookup("__" + name + "_block")
	if e == nil || e.M.Block == nil {
		return expr{}, false
	}
	str := f.blockGivesString(n, b, e.M.Block, recv.bin)
	if f.lastMatch == "" && !str {
		return expr{}, false
	}
	r := f.newTmp()
	f.define(goExpr(r), nodeOf(recv))
	pat := f.newTmp()
	f.define(goExpr(pat), goCall("rbPattern", "", f.coerceX(args[0], f.genExpr(args[0], nil), TAny{})))
	sig, suffix := e.M.Block, ""
	if str { // a String replacement needs no to_s through an untyped value (decision 489)
		s := *sig
		s.Ret, sig, suffix = f.cls("String"), &s, "S"
	}
	f.binNext = recv.bin // a binary String's matches and block param are bytes (decision 352)
	blk := f.genClosure(n, b, sig, map[string]Type{})
	count := ast.Expr(&ast.UnaryExpr{Op: token.SUB, X: &ast.BasicLit{Kind: token.INT, Value: "1"}})
	if name == "sub" {
		count = goExpr("1")
	}
	sub := "rbReSub"
	if recv.bin {
		sub = "rbReSubBin"
	}
	repl := ast.Expr(callOf(ast.NewIdent("rbReBlock"+suffix), blk))
	if f.lastMatch != "" {
		repl = callOf(ast.NewIdent("rbReBlockLM"+suffix), &ast.UnaryExpr{Op: token.AND, X: goExpr(f.lastMatch)}, goExpr(pat), blk)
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
	if f.lastMatch == "" || f.inMatchSet || n.Receiver == nil || n.Block != nil {
		return expr{}, false
	}
	if n.Name == "!~" && len(args) == 1 { // `next if text !~ RE`, then Regexp.last_match(1): `!(text =~ RE)`, which sets $~ (decision 444)
		eq := *n
		eq.Name = "=~"
		return f.genExpr(&parser.CallNode{Location: n.Location, Receiver: &parser.ParenthesesNode{Location: n.Location, Body: &parser.StatementsNode{Location: n.Location, Body: []parser.Node{&eq}}}, Name: "!", MessageLoc: n.MessageLoc}, nil), true
	}
	if len(args) == 2 && n.Name == "match" && isClass(f.probeType(n.Receiver, nil), "Regexp") { // re.match(str, pos) (decision 368)
		f.inMatchSet = true
		m := f.genExpr(n, nil)
		f.inMatchSet = false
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
	f.inMatchSet = true // the match call below is the plain one
	m := f.genExpr(&parser.CallNode{Location: n.Location, Receiver: re, Name: "match", MessageLoc: n.MessageLoc,
		Arguments: &parser.ArgumentsNode{Location: n.Location, Arguments: []parser.Node{subj}}}, nil)
	f.inMatchSet = false
	if n.Name == "match" {
		return expr{x: goCall("rbMatchKeep", "", &ast.UnaryExpr{Op: token.AND, X: goExpr(f.lastMatch)}, xOf(m)), typ: m.typ}, true
	}
	if isAny(m.typ) { // `str =~ pattern` of an untyped pattern in gem code: a Regexp's match, or nil
		m = withNode(f.coerceX(n, m, TOpt{Elem: f.cls("MatchData")}), TOpt{Elem: f.cls("MatchData")})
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
