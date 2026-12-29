package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// breakCatch is a call statement whose closure block has a `break`: the block panics rbBreak with id, and the
// statement, wrapped in a function, recovers it (decision 241).
type breakCatch struct {
	block *parser.BlockNode
	id    string
	used  bool
	res   string // genBreakCatchValue's result variable: a `break v` out of the call compiled as a loop assigns it
	depth int    // len(f.loops) where the catch began: the call's own loop is the next one
}

type loopKind int

const (
	loopFor loopKind = iota
	loopClosure
	loopIter
)

// loopFrame lets a `break` inside a Go switch (case/when) exit the loop via a label, not just the switch.
type loopFrame struct {
	kind     loopKind
	switches int          // f.switches when the loop was entered
	begins   int          // f.begins when the loop was entered
	closures int          // f.closures when the loop was entered
	start    int          // where the label goes
	label    string       // set by the first `break` that needs it
	redo     string       // the label opening the body, when it has a `redo`
	next     string       // a do-while's label before its condition, when the body has a `next`
	scope    *scope       // the scope around the loop: a jump out of a branch skips only what lies inside the loop (leaveBranch)
	value    *tail        // a while used as a value: where `break v` puts v (decision 364)
	broke    *brokeTarget // an iterator used as a value: a valueless break jumps past its "ran to the end" value (decision 417)
}

// brokeTarget is the label after an iterator call's loop that its valueless break jumps to, set used by the first one.
type brokeTarget struct {
	label string
	used  bool
	res   string // the loop's value: a `break value` assigns it before the jump (decision 444)
}

// pushLoop goes just before the `for`; a label sits above its //line directive so the `for` keeps its Ruby line.
func (f *fctx) pushLoop(kind loopKind) {
	start := f.buf.Len()
	if f.buf.splitDirective() {
		start = f.buf.Len() - 1
	}
	f.loops = append(f.loops, &loopFrame{kind: kind, switches: f.switches, begins: f.begins, closures: f.closures, start: start, scope: f.scope})
}

// redoLabel opens a loop body that contains `redo` with a label for its goto.
func (f *fctx) redoLabel(body parser.Node) {
	if body == nil || !hasRedo(body) {
		return
	}
	l := f.loops[len(f.loops)-1]
	l.redo = "redo" + f.newTmp()
	f.label(l.redo)
}

// hasRedo finds a `redo` for the enclosing loop (not one in a nested loop, block or def).
func hasRedo(n parser.Node) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.RedoNode:
			return true, false
		case *parser.StatementsNode:
			return false, x != nil
		case *parser.WhileNode, *parser.UntilNode, *parser.ForNode, *parser.BlockNode, *parser.LambdaNode, *parser.DefNode:
			return false, false
		}
		return false, true
	})
}

// popLoop inserts the label only once a break used it: Go rejects unused labels.
func (f *fctx) popLoop() {
	l := f.loops[len(f.loops)-1]
	f.loops = f.loops[:len(f.loops)-1]
	if l.label == "" {
		return
	}
	f.buf.insert(l.start, &stmtList{items: []stmtItem{{text: l.label + ":\n", node: &ast.LabeledStmt{Label: ast.NewIdent(l.label), Stmt: &ast.EmptyStmt{Implicit: true}}}}})
}

func (f *fctx) genWhile(pred parser.Node, body *parser.StatementsNode, negate bool, doWhile bool, t tail) {
	gen := func() { f.genWhileLoop(pred, body, negate, t) }
	if doWhile {
		gen = func() { f.genDoWhile(pred, body, negate, t) }
	}
	f.reNarrowLoop(func(key string) bool { return f.writesKey(pred, key) || body != nil && f.writesKey(body, key) }, gen)
	gen()
}

func (f *fctx) genWhileLoop(pred parser.Node, body *parser.StatementsNode, negate bool, t tail) {
	valued := f.loopValue(body, t)
	defer f.hoistStrLoop(pred, body)()
	f.pushLoop(loopFor)
	f.loops[len(f.loops)-1].value = valued
	saved := f.enterBlock()
	f.indent++
	var cond ast.Expr
	var narrow []narrowInfo
	// the condition reruns each iteration, so its statements (`while (x = q.shift)`) go inside the loop
	stmts := f.capture(func() { cond, narrow = f.condX(pred) })
	if negate {
		cond = &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: cond}}
		narrow = nil
	}
	brk := notCode(cond) // the break test
	f.indent--
	if stmts.Len() == 0 {
		f.openFor(cond)
	} else {
		f.openFor(nil)
		f.buf.add(stmts)
		f.emitStmtIn("\t", &ast.IfStmt{Init: nil, Cond: brk, Body: &ast.BlockStmt{}})
		f.emitStmtIn("\t\t", &ast.BranchStmt{Tok: token.BREAK})
		f.closeBlock()
	}
	f.indent++
	f.applyNarrow(narrow)
	f.applyNarrow(f.callNarrowing(pred)) // the condition ran before the body: a local it called a method on is not nil (decision 357)
	f.redoLabel(body)
	f.c.markSureTake(pred, !negate, body)
	f.genStmts(body, tail{})
	f.indent--
	f.leaveBlock(saved)
	f.closeBlock()
	f.popLoop()
	if body == nil || !blockBreaks(body) && !blockBreaksValue(body) {
		f.applyNarrow(f.callNarrowing(pred)) // and it ran last before the loop ended, when no break leaves it
	}
	if valued == nil || t.kind != tailAssign {
		f.emptyTail(pred, t)
	}
}

// reNarrowLoop: a loop's condition and reads rerun after its writes, so a narrowed view must hold what they store (decision 539).
func (f *fctx) reNarrowLoop(writes func(name string) bool, gen func()) {
	if f.quiet > 0 { // a loop inside the probe of another: it compiles with the views as they are
		return
	}
	var names []string
	for sc := f.scope; sc != nil; sc = sc.parent {
		for name, v := range sc.vars {
			if v.base != nil && (isSelfViewKey(name) || !strings.Contains(name, ":")) && !slices.Contains(names, name) && writes(name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	for round := 0; len(names) > 0; round++ {
		got, ok := f.probeLoopWrites(names, gen)
		if !ok {
			return // the real run reports it, or compiles as before when the views are the first ones
		}
		names = f.widenViews(names, got, round)
	}
}

// probeLoopWrites: the probe's writes drop the views from scope, so they are put back after it.
func (f *fctx) probeLoopWrites(names []string, gen func()) (got map[string][]Type, ok bool) {
	type held struct {
		sc   *scope
		vars map[string]*local
	}
	var scopes []held // the probe's writes drop views in enclosing scopes too, its own and other locals' (a bang's write-back)
	for sc := f.scope; sc != nil; sc = sc.parent {
		scopes = append(scopes, held{sc, maps.Clone(sc.vars)})
	}
	f.loopWrites = map[string][]Type{}
	for _, name := range names {
		f.loopWrites[name] = nil
	}
	killed := len(f.scope.killed)
	defer func() {
		for _, h := range scopes {
			clear(h.sc.vars)
			maps.Copy(h.sc.vars, h.vars)
		}
		f.scope.killed = f.scope.killed[:killed]
		f.quiet--
		got, f.loopWrites = f.loopWrites, nil
		if r := recover(); r != nil {
			if _, isErr := r.(compileError); !isErr {
				panic(r)
			}
			ok = false
		}
	}()
	f.quiet++
	f.probe(gen)
	return nil, true
}

// widenViews: a re-narrowed view is probed again, since its wider reads may store wider values (rounds capped at 3).
func (f *fctx) widenViews(names []string, got map[string][]Type, round int) []string {
	var again []string
	for _, name := range names {
		view, ws := f.scope.lookup(name), got[name]
		if len(ws) > 0 && !slices.ContainsFunc(ws, func(w Type) bool { return !memberFits(w, view.typ) }) {
			continue // every write fits the view: it holds
		}
		f.unnarrow(name)
		if round >= 2 || len(ws) == 0 || view.base == nil {
			continue
		}
		joined := unionOf(append([]Type{view.typ}, ws...)...)
		if nw, ok := f.narrowUnion(view.base, func(m Type) bool { return memberFits(m, joined) }); ok {
			f.applyNarrow([]narrowInfo{nw})
			again = append(again, name)
		}
	}
	return again
}

// writesKey: an ivar view is also lost at a yield, super or self call to a program method (decision 148).
func (f *fctx) writesKey(n parser.Node, key string) bool {
	if !isSelfViewKey(key) {
		return assignsLocal(n, key)
	}
	name := strings.TrimPrefix(key, "ivar:")
	if attr, ok := strings.CutPrefix(key, "attr:"); ok {
		name = "@" + attr
	}
	return anyNode(n, func(x parser.Node) bool {
		switch x := x.(type) {
		case *parser.InstanceVariableWriteNode:
			return x.Name == name
		case *parser.InstanceVariableOperatorWriteNode:
			return x.Name == name
		case *parser.InstanceVariableOrWriteNode:
			return x.Name == name
		case *parser.InstanceVariableAndWriteNode:
			return x.Name == name
		case *parser.InstanceVariableTargetNode:
			return x.Name == name
		case *parser.YieldNode, *parser.SuperNode, *parser.ForwardingSuperNode:
			return true
		case *parser.CallNode:
			return f.callDropsIvars(x)
		}
		return false
	})
}

// blockWrites stops at nested statements: each is its own genStmt, which checks its own blocks.
func (f *fctx) blockWrites(n parser.Node, name string) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.BlockNode:
			return x.Body != nil && f.writesKey(x.Body, name), false
		case *parser.LambdaNode:
			return x.Body != nil && f.writesKey(x.Body, name), false
		case *parser.StatementsNode, *parser.WhileNode, *parser.UntilNode, *parser.ForNode:
			return false, false
		}
		return false, !opensScope(x)
	})
}

// loopValue is the tail a `break v` in a value-position loop's body assigns, or nil; an assigned value starts nil,
// since a break skips what follows the loop.
func (f *fctx) loopValue(body *parser.StatementsNode, t tail) *tail {
	if t.kind == tailNone || body == nil || !walkNode(body, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.BreakNode:
			return x.Arguments != nil, false
		case *parser.WhileNode, *parser.UntilNode, *parser.ForNode, *parser.BlockNode, *parser.LambdaNode:
			return false, false
		}
		return false, !opensScope(x)
	}) {
		return nil
	}
	if t.kind == tailAssign {
		f.emptyTail(body, t)
	}
	return &t
}

// genDoWhile is `begin ... end while c`: the body runs first and the condition, which may read its locals, ends each pass.
func (f *fctx) genDoWhile(pred parser.Node, body *parser.StatementsNode, negate bool, t tail) {
	valued := f.loopValue(body, t)
	f.pushLoop(loopFor)
	f.loops[len(f.loops)-1].value = valued
	saved := f.enterBlock()
	f.openFor(nil)
	f.indent++
	f.redoLabel(body)
	if body != nil && loopNext(body) != nil {
		// continue would skip the condition, so next is a goto; the inner block keeps it from jumping over declarations
		l := f.loops[len(f.loops)-1]
		l.next = "next" + f.newTmp()
		f.emitStmt(&ast.BlockStmt{})
		inner := f.enterBlock()
		f.indent++
		f.genStmts(body, tail{})
		f.indent--
		f.leaveBlock(inner)
		f.closeBlock()
		f.label(l.next)
	} else {
		f.genStmts(body, tail{})
	}
	cond, _ := f.condX(pred)
	if negate {
		f.openIf(nil, cond)
	} else {
		f.openIf(nil, notCode(cond))
	}
	f.emitStmtIn("\t", &ast.BranchStmt{Tok: token.BREAK})
	f.closeBlock()
	f.indent--
	f.leaveBlock(saved)
	f.closeBlock()
	f.popLoop()
	if valued == nil || t.kind != tailAssign {
		f.emptyTail(pred, t)
	}
}

// loopNext finds a `next` that targets the enclosing loop, not a nested loop, block or def.
func loopNext(n parser.Node) parser.Node {
	var found parser.Node
	walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.StatementsNode:
			return false, x != nil
		case *parser.NextNode:
			found = x
			return true, false
		case *parser.WhileNode, *parser.UntilNode, *parser.ForNode, *parser.BlockNode, *parser.LambdaNode, *parser.DefNode:
			return false, false
		}
		return false, true
	})
	return found
}

func (f *fctx) genBreak(n *parser.BreakNode) {
	if n.Arguments != nil && len(f.loops) > 0 && f.loops[len(f.loops)-1].value != nil {
		l := f.loops[len(f.loops)-1]
		args := n.Arguments.Arguments
		var v parser.Node = &parser.ArrayNode{Location: n.Location, Elements: args} // `break 1, 2` and `break *xs` are an Array
		if len(args) == 1 && !isSplat(args[0]) {
			v = args[0]
		}
		f.applyTail(n, f.genExpr(v, l.value.want()), *l.value)
		if l.value.kind == tailReturn && f.begins == l.begins && l.value.typ != nil && !isVoid(l.value.typ) {
			return // the return left the loop
		}
		f.emitBreak(l)
		return
	}
	if n.Arguments != nil && f.lenient() && f.gemBreakValue(n) {
		return
	}
	if n.Arguments != nil {
		f.errorf(n, "break with a value is not supported")
	}
	if len(f.loops) == 0 {
		f.errorf(n, "break outside a loop")
	}
	l := f.loops[len(f.loops)-1]
	if l.kind == loopClosure {
		if bc := f.breakCatch; bc != nil && len(f.rbFrames) > 0 && f.rbFrames[len(f.rbFrames)-1].key == bc.block.Location.StartOffset {
			bc.used = true
			f.emitStmt(&ast.ExprStmt{X: goCall("panic", "", &ast.CompositeLit{Type: ast.NewIdent("rbBreak"), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("id"), Value: strLit(bc.id)}}})})
			return
		}
		f.errorf(n, "break inside a non-iterator block is not supported (only one whose call is a statement, decision 241)")
	}
	f.emitBreak(l)
}

// breakCatchStmt generates n through genBreakCatch when it is a call statement whose block breaks out of it.
func (f *fctx) breakCatchStmt(n parser.Node, t tail) bool {
	c, ok := n.(*parser.CallNode)
	if !ok || t.kind != tailNone && !f.lenient() || f.breakCatch != nil && f.breakCatch.block == c.Block {
		return false
	}
	b, ok := c.Block.(*parser.BlockNode)
	if !ok || b.Body == nil || !blockBreaks(b.Body) && (!f.lenient() || !blockBreaksValue(b.Body)) {
		return false
	}
	if t.kind != tailNone { // a gem's `segment.each do ... break ... end` as a block's value (liquid's For#render_segment, decision 331)
		// an iterator's call is no value expression (Pathname#ascend's loop as a method's last statement, rubocop's
		// FileFinder): the statement path below gives it its value
		return catchCompileError(func() { f.genBreakCatchValue(c, b, t) }) == nil
	}
	f.genBreakCatch(c, b, t)
	return true
}

// breakCatchForm is a statement whose block breaks out of its call: the call itself, or the call assigned to a local.
func (f *fctx) breakCatchForm(n parser.Node, t tail) bool {
	return f.breakCatchStmt(n, t) || f.breakCatchAssign(n, t)
}

// breakCatchAssign is a gem's `x = recv.find do ... break if c ... end` (rubocop's part_of_assignment_rhs): the call's
// value, nil when the block broke, is caught as breakCatchStmt's and then assigned (decision 444).
func (f *fctx) breakCatchAssign(n parser.Node, t tail) bool {
	w, ok := n.(*parser.LocalVariableWriteNode)
	if !ok || !f.lenient() {
		return false
	}
	c, ok := w.Value.(*parser.CallNode)
	if !ok {
		return false
	}
	b, ok := c.Block.(*parser.BlockNode)
	if !ok || b.Body == nil || !blockBreaks(b.Body) && !blockBreaksValue(b.Body) || f.breakCatch != nil && f.breakCatch.block == b {
		return false
	}
	res := f.newTmp()
	f.varDecl(res, "any", nil)
	f.discardStmt(goIdentOr(res))
	if catchCompileError(func() { f.genBreakCatchValue(c, b, tail{kind: tailAssign, target: res, typ: TAny{}}) }) != nil {
		return false
	}
	held := *w
	held.Value = &exprNode{Node: c, e: expr{x: goExpr(res), typ: TAny{}}}
	f.genStmt(&held, t)
	return true
}

// gemBreakValue is a gem's `break v` (decisions 233, 410, 444): out of an iterator loop or a caught closure block. false
// leaves it to genBreak's error.
func (f *fctx) gemBreakValue(n *parser.BreakNode) bool {
	if len(f.loops) > 0 && f.loops[len(f.loops)-1].kind == loopIter {
		// a gem's `break v` out of an iterator whose value nothing reads (prime's each, yielding into a void block): v
		// runs for its effects, and the call's value is nil, as a broken-out gem loop's is (decisions 233, 410)
		l := f.loops[len(f.loops)-1]
		if args := n.Arguments.Arguments; l.broke != nil && l.broke.res != "" && len(args) == 1 && f.begins <= l.begins {
			f.assignTo(goExpr(l.broke.res), f.coerceX(n, f.genExpr(args[0], nil), TAny{})) // the loop is a value: the break's
			f.emitBreak(l)
			return true
		}
		if bc := f.breakCatch; bc != nil && bc.res != "" && len(f.loops) == bc.depth+1 && len(n.Arguments.Arguments) == 1 && f.begins <= l.begins {
			// the caught call compiled to this loop (`loop do ... break last ... end` as a method's value)
			f.assignTo(goExpr(bc.res), f.coerceX(n, f.genExpr(n.Arguments.Arguments[0], nil), TAny{}))
			f.emitBreak(l)
			return true
		}
		for _, a := range n.Arguments.Arguments {
			if v := f.genExpr(a, nil); !noGo(v.x) && !v.done && !pureNode(a) {
				f.discardStmt(nodeOf(v))
			}
		}
		f.emitBreak(l)
		return true
	}
	if len(f.loops) > 0 && f.loops[len(f.loops)-1].kind == loopClosure {
		// a gem's `break result if result` out of a closure block (rubocop's `extractors.find do ... end`): the call's
		// value is the break's (decision 444)
		if bc := f.breakCatch; bc != nil && len(f.rbFrames) > 0 && f.rbFrames[len(f.rbFrames)-1].key == bc.block.Location.StartOffset {
			var v expr
			if args := n.Arguments.Arguments; len(args) == 1 {
				v = f.genExpr(args[0], nil)
			} else {
				v = f.genExpr(&parser.ArrayNode{Location: n.Location, Elements: args}, nil)
			}
			bc.used = true
			f.emitStmt(&ast.ExprStmt{X: goCall("panic", "", &ast.CompositeLit{Type: ast.NewIdent("rbBreak"), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("id"), Value: strLit(bc.id)}, &ast.KeyValueExpr{Key: ast.NewIdent("val"), Value: f.coerceX(n, v, TAny{})}}})})
			return true
		}
	}
	return false
}

// genBreakCatchValue is genBreakCatch for a call whose value is used: nil when the block broke, as MRI's valueless
// break makes it.
func (f *fctx) genBreakCatchValue(c *parser.CallNode, b *parser.BlockNode, t tail) {
	saved, out := f.breakCatch, f.buf
	bc := &breakCatch{block: b, id: fmt.Sprintf("%s:%d", f.f.Name, b.Location.StartOffset)}
	tmp := f.newTmp()
	bc.res, bc.depth = tmp, len(f.loops)
	f.breakCatch, f.buf = bc, &stmtList{}
	restored := false
	defer func() { // a compile error inside (a typing an analysis pass is trying) must not leave the catch set: the next pass would skip the wrapper
		if !restored {
			f.breakCatch, f.buf = saved, out
		}
	}()
	f.indent++
	e := f.genExpr(c, nil)
	if isVoid(e.typ) || e.stmt {
		f.emitExprStmt(c, e)
	} else {
		f.assignTo(goExpr(tmp), f.coerceX(c, e, TAny{}))
	}
	f.indent--
	body := f.buf.root()
	f.breakCatch, f.buf, restored = saved, out, true
	f.varDecl(tmp, "any", nil)
	f.exprStmt(callOf(funcLit("()")))
	f.emitStmtIn("\t", &ast.DeferStmt{Call: goCall("rbBreakRecoverTo", "", strLit(bc.id), &ast.UnaryExpr{Op: token.AND, X: goExpr(tmp)})})
	f.buf.add(body)
	f.closeBlock()
	f.applyTail(c, expr{x: goExpr(tmp), typ: TAny{}}, t)
}

// genBreakCatch is a call statement whose block has a `break`: when the block is a closure (decision 4), the
// statement runs inside a function that recovers the block's rbBreak, so the break leaves the call as on MRI;
// when the call compiles to a loop, the break is a plain Go break and nothing is wrapped (decision 241).
func (f *fctx) genBreakCatch(c *parser.CallNode, b *parser.BlockNode, t tail) {
	saved, out := f.breakCatch, f.buf
	bc := &breakCatch{block: b, id: fmt.Sprintf("%s:%d", f.f.Name, b.Location.StartOffset)}
	f.breakCatch, f.buf = bc, &stmtList{}
	defer func() { f.breakCatch, f.buf = saved, out }()
	f.indent++
	f.genStmt(c, t)
	f.indent--
	body := f.buf.root()
	f.buf = out
	if !bc.used {
		out.add(body)
		return
	}
	f.exprStmt(callOf(funcLit("()")))
	f.emitStmtIn("\t", &ast.DeferStmt{Call: goCall("rbBreakRecover", "", strLit(bc.id))})
	f.buf.add(body)
	f.closeBlock()
}

// blockBreaks reports a valueless `break` that leaves this block: not one inside a nested loop, block or definition.
func blockBreaks(n parser.Node) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.BreakNode:
			return x.Arguments == nil, false
		case *parser.WhileNode, *parser.UntilNode, *parser.ForNode, *parser.BlockNode, *parser.LambdaNode:
			return false, false
		}
		return false, !opensScope(x)
	})
}

// blockBreaksValue is blockBreaks for a `break value`.
func blockBreaksValue(n parser.Node) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.BreakNode:
			return x.Arguments != nil, false
		case *parser.WhileNode, *parser.UntilNode, *parser.ForNode, *parser.BlockNode, *parser.LambdaNode:
			return false, false
		}
		return false, !opensScope(x)
	})
}

func (f *fctx) emitBreak(l *loopFrame) {
	if f.begins > l.begins {
		f.leaveWrapper(jumpBreak)
		return
	}
	if l.broke != nil { // Go has no for-else: the jump skips the value a loop that ran to its end has
		l.broke.used = true
		f.emitStmt(&ast.BranchStmt{Tok: token.GOTO, Label: ast.NewIdent(l.broke.label)})
		return
	}
	if f.switches > l.switches {
		if l.label == "" {
			f.labels++
			l.label = fmt.Sprintf("loop%d", f.labels)
		}
		f.emitStmt(&ast.BranchStmt{Tok: token.BREAK, Label: ast.NewIdent(l.label)})
		return
	}
	f.emitStmt(&ast.BranchStmt{Tok: token.BREAK})
}

func (f *fctx) genNext(n *parser.NextNode) {
	if len(f.loops) == 0 {
		f.errorf(n, "next outside a loop")
	}
	l := f.loops[len(f.loops)-1]
	if n.Arguments != nil {
		if l.kind == loopClosure {
			f.closureValue(n, n.Arguments)
			return
		}
		if !f.lenient() { // #294: whether user code's compiles too is open
			f.errorf(n, "next with a value is not supported")
		}
		for _, a := range n.Arguments.Arguments { // a gem's while loop's `next base = base.superclass`: evaluated, and dropped as in MRI
			f.genStmt(a, tail{})
		}
	}
	f.emitNext(n, l)
}

// closureValue ends a value-returning block (`next v`) or lambda (`return v`) with v.
func (f *fctx) closureValue(n parser.Node, args *parser.ArgumentsNode) {
	if args == nil {
		f.emitNext(n, f.loops[len(f.loops)-1])
		return
	}
	if len(args.Arguments) != 1 {
		f.errorf(n, "multiple values are not supported")
	}
	t := f.nextTail
	if t.kind != tailReturn {
		f.errorf(n, "a block's value is not used here")
	}
	f.applyTail(n, f.genExpr(args.Arguments[0], t.typ), t)
}

// emitNext leaves the innermost loop's iteration; n locates coerce errors.
func (f *fctx) emitNext(n parser.Node, l *loopFrame) {
	switch {
	case f.begins > l.begins:
		f.leaveWrapper(jumpNext)
	case l.kind == loopClosure:
		// the block's value is nil
		switch t := f.nextTail; {
		case t.kind == tailNone:
			f.bareReturn()
		case t.typ == nil:
			t.record(TNil{})
			f.bareReturn()
		case isClass(t.typ, "Boolean"): // nil is falsy
			f.returnStmt(leaf("false"))
		default:
			f.returnStmt(f.coerceX(n, expr{x: leaf("nil"), typ: TNil{}}, t.typ))
		}
	case l.next != "":
		f.emitStmt(&ast.BranchStmt{Tok: token.GOTO, Label: ast.NewIdent(l.next)})
	default:
		f.emitStmt(&ast.BranchStmt{Tok: token.CONTINUE})
	}
}
