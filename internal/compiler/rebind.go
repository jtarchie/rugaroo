package compiler

import (
	"fmt"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// rebindScan finds the statement writes of one body that may start a new version of their local (decision 507).
type rebindScan struct {
	parent map[parser.Node]parser.Node
	order  map[parser.Node]int
	scope  map[parser.Node]parser.Node // a write's innermost Ruby scope: a block, a lambda, or nil for the body itself
	cands  []parser.Node
	bad    map[parser.Node]bool
	names  map[string]bool // every local name the body mentions: a version's Go name avoids them
	writes map[scopedName]int
	params map[string]bool
	memo   map[mentionKey]bool
	caps   map[parser.Node]map[string]int // per scope: the first closure mentioning each name, by order
	gem    bool                           // gem code: a loop body's case whose every branch writes first counts as a clean first mention
}

type scopedName struct {
	scope parser.Node
	name  string
}

type mentionKey struct {
	n    parser.Node
	name string
}

type rebindResult struct {
	writes map[parser.Node]bool
	names  map[string]bool
}

// rebindWrites is rebindScan's answer for body, once per compile: genBody runs for each pass and attempt, and a gem's lexer method is thousands of writes.
func (c *Compiler) rebindWrites(body parser.Node, params []*local, gem bool) (map[parser.Node]bool, map[string]bool) {
	if r, ok := c.rebindCache[body]; ok {
		return r.writes, r.names
	}
	if c.rebindCache == nil {
		c.rebindCache = map[parser.Node]rebindResult{}
	}
	w, n := rebindWrites(body, params, gem)
	c.rebindCache[body] = rebindResult{w, n}
	return w, n
}

// rebindWrites answers the writes of body that may version their local, and the local names body uses.
func rebindWrites(body parser.Node, params []*local, gem bool) (map[parser.Node]bool, map[string]bool) {
	if body == nil {
		return nil, nil
	}
	a := &rebindScan{parent: map[parser.Node]parser.Node{}, order: map[parser.Node]int{}, scope: map[parser.Node]parser.Node{}, bad: map[parser.Node]bool{}, names: map[string]bool{},
		writes: map[scopedName]int{}, params: map[string]bool{}, memo: map[mentionKey]bool{}, caps: map[parser.Node]map[string]int{}, gem: gem}
	for _, p := range params {
		a.params[p.name] = true
	}
	a.index(body, nil, nil)
	var out map[parser.Node]bool
	for _, w := range a.cands {
		name := writtenLocal(w)
		if a.writes[scopedName{a.scope[w], name}] < 2 && (a.scope[w] != nil || !a.params[name]) { // nothing before it to rebind
			continue
		}
		if a.safe(w) {
			if out == nil {
				out = map[parser.Node]bool{}
			}
			out[w] = true
		}
	}
	return out, a.names
}

// scopeGate: a node whose body has locals of its own, which the scan leaves out.
func scopeGate(n parser.Node) bool {
	switch n.(type) {
	case *parser.DefNode, *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode, *classStmt:
		return true
	}
	return false
}

func (a *rebindScan) index(n, parent, scope parser.Node) {
	if n == nil {
		return
	}
	a.parent[n] = parent
	a.order[n] = len(a.order)
	a.scope[n] = scope
	if name, _, write := localUse(n); name != "" {
		a.names[name] = true
		if write {
			a.writes[scopedName{scope, name}]++
		}
	}
	switch x := n.(type) {
	case *parser.LocalVariableWriteNode:
		if _, ok := parent.(*parser.StatementsNode); ok && x.Depth == 0 && rebindName(x.Name) {
			a.cands = append(a.cands, n)
		}
	case *parser.LocalVariableOperatorWriteNode:
		if _, ok := parent.(*parser.StatementsNode); ok && x.Depth == 0 && rebindName(x.Name) {
			a.cands = append(a.cands, n)
		}
	case *parser.BlockNode, *parser.LambdaNode:
		scope = n
	}
	if parent != nil && scopeGate(n) {
		return
	}
	for _, ch := range n.CompactChildNodes() {
		a.index(ch, n, scope)
	}
}

// rebindName leaves out Go's blank, main's ivars as locals (decision 362) and `$_` (decision 446).
func rebindName(name string) bool {
	return name != "_" && name != "" && name[0] != '@' && name != lastLineLocal
}

// reflective calls see locals by name (binding, eval, define_method's boot captures: decision 198): one variable per local.
var rebindReflective = map[string]bool{
	"binding": true, "eval": true, "local_variables": true, "define_method": true, "instance_eval": true, "instance_exec": true,
	"class_eval": true, "module_eval": true, "class_exec": true, "module_exec": true,
}

// scopeBad: retry and redo jump back over a write, reflection reads locals by name.
func (a *rebindScan) scopeBad(scope, root parser.Node) bool {
	if r, ok := a.bad[scope]; ok {
		return r
	}
	n := scope
	if n == nil {
		n = root
	}
	r := walkNode(n, func(x parser.Node) (bool, bool) {
		if x != n && scopeGate(x) {
			return false, false
		}
		switch c := x.(type) {
		case *parser.RetryNode, *parser.RedoNode, *parser.XStringNode, *parser.InterpolatedXStringNode, *parser.ForwardingSuperNode:
			return true, false
		case *parser.CallNode:
			if c.Receiver == nil && rebindReflective[c.Name] {
				return true, false
			}
		}
		return false, true
	})
	a.bad[scope] = r
	return r
}

// mentionsLocal reports a read or write of local name in n, leaving out scopes that declare their own name.
func mentionsLocal(n parser.Node, name string) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		if scopeGate(x) {
			return false, false
		}
		switch b := x.(type) {
		case *parser.BlockNode:
			if slices.Contains(b.Locals, name) {
				return false, false
			}
		case *parser.LambdaNode:
			if slices.Contains(b.Locals, name) {
				return false, false
			}
		}
		use, _, _ := localUse(x)
		return use == name, true
	})
}

// cleanWrite: `name = v` with v not reading name, which ends whatever name held before.
func cleanWrite(n parser.Node, name string) bool {
	w, ok := n.(*parser.LocalVariableWriteNode)
	return ok && w.Name == name && !mentionsLocal(w.Value, name)
}

type liveness int

const (
	unseen liveness = iota
	dead
	live
)

// mentions is mentionsLocal for a statement, remembered: each candidate write scans the statements after it.
func (a *rebindScan) mentions(n parser.Node, name string) bool {
	k := mentionKey{n, name}
	if r, ok := a.memo[k]; ok {
		return r
	}
	r := mentionsLocal(n, name)
	a.memo[k] = r
	return r
}

// deadAfter: whether stmts read name before writing it again, or never mention it.
func (a *rebindScan) deadAfter(stmts []parser.Node, name string) liveness {
	for _, s := range stmts {
		if !a.mentions(s, name) {
			continue
		}
		if cleanWrite(s, name) {
			return dead
		}
		return live
	}
	return unseen
}

// safe: no read after w can see an older value (after its construct, across a loop's back edge, in rescue/ensure, in an earlier closure).
func (a *rebindScan) safe(w parser.Node) bool {
	name := writtenLocal(w)
	scope := a.scope[w]
	root := parser.Node(nil)
	for n := w; n != nil; n = a.parent[n] {
		root = n
	}
	if a.scopeBad(scope, root) || a.capturedBefore(scope, root, name, a.order[w]) {
		return false
	}
	for c := a.parent[w]; c != nil && c != scope; c = a.parent[c] { // an exception or a return runs every begin's later clauses, wherever the fall-through stops
		if b, ok := a.parent[c].(*parser.BeginNode); ok && !beginClausesClear(b, c, name) {
			return false
		}
	}
	node := a.parent[w]
	for {
		switch p := a.parent[node].(type) {
		case nil:
			return true
		case *parser.StatementsNode:
			switch a.deadAfter(p.Body[slices.Index(p.Body, node)+1:], name) {
			case dead:
				if !a.jumpsOut(node) { // a break or next out of node skips the write that ends the version
					return true
				}
			case live:
				return false
			case unseen: // the enclosing construct decides
			}
		case *parser.BlockNode, *parser.LambdaNode:
			return p == scope
		case *parser.IfNode, *parser.UnlessNode, *parser.ElseNode, *parser.WhenNode, *parser.InNode, *parser.CaseNode, *parser.CaseMatchNode, *parser.ParenthesesNode, *parser.RescueNode, *parser.EnsureNode:
			// a branch or clause: nothing else of its construct runs after it, except what the begin checks below
		case *parser.WhileNode:
			if mentionsLocal(p.Predicate, name) || !a.cleanFirst(p.Statements, name) {
				return false
			}
		case *parser.UntilNode:
			if mentionsLocal(p.Predicate, name) || !a.cleanFirst(p.Statements, name) {
				return false
			}
		case *parser.BeginNode: // its clauses were checked above
		default:
			return false
		}
		node = a.parent[node]
	}
}

// jumpsOut: a break or next in node (outside its blocks) whose loop is around node.
func (a *rebindScan) jumpsOut(node parser.Node) bool {
	return walkNode(node, func(x parser.Node) (bool, bool) {
		switch x.(type) {
		case *parser.BlockNode, *parser.LambdaNode:
			return false, false
		case *parser.BreakNode, *parser.NextNode:
			for p := a.parent[x]; p != nil; p = a.parent[p] {
				switch p.(type) {
				case *parser.WhileNode, *parser.UntilNode, *parser.ForNode:
					return false, false
				}
				if p == node {
					return true, false
				}
			}
			return true, false
		}
		return false, !scopeGate(x) || x == node
	})
}

// cleanFirst: the loop body writes name cleanly before any read, so no iteration reads what the one before wrote.
func (a *rebindScan) cleanFirst(body *parser.StatementsNode, name string) bool {
	if body == nil {
		return true
	}
	for i, s := range body.Body {
		if !a.mentions(s, name) {
			continue
		}
		if c, ok := s.(*parser.CaseNode); ok && a.gem && a.caseCleanFirst(c, name) { // prism 2's load_nodes: one `when` per node kind, each writing its field_x locals first (decision 513)
			return !slices.ContainsFunc(body.Body[i+1:], func(x parser.Node) bool { return a.mentions(x, name) })
		}
		return cleanWrite(s, name)
	}
	return true
}

// caseCleanFirst: no subject or condition of c mentions name, and every branch writes it cleanly before any read.
func (a *rebindScan) caseCleanFirst(c *parser.CaseNode, name string) bool {
	if c.Predicate != nil && mentionsLocal(c.Predicate, name) {
		return false
	}
	for _, w := range c.Conditions {
		wn, ok := w.(*parser.WhenNode)
		if !ok || slices.ContainsFunc(wn.Conditions, func(x parser.Node) bool { return mentionsLocal(x, name) }) || !a.cleanFirst(wn.Statements, name) {
			return false
		}
	}
	return c.ElseClause == nil || a.cleanFirst(c.ElseClause.Statements, name)
}

// beginClausesClear: the clauses of b that may run after its part from (rescue, else, ensure) do not mention name.
func beginClausesClear(b *parser.BeginNode, from parser.Node, name string) bool {
	var next []parser.Node
	switch {
	case b.Statements != nil && from == parser.Node(b.Statements):
		next = []parser.Node{b.RescueClause, b.ElseClause, b.EnsureClause}
	case b.RescueClause != nil && from == parser.Node(b.RescueClause):
		next = []parser.Node{b.EnsureClause}
	case b.ElseClause != nil && from == parser.Node(b.ElseClause):
		next = []parser.Node{b.EnsureClause}
	case b.EnsureClause != nil && from == parser.Node(b.EnsureClause):
	default:
		return false
	}
	for _, c := range next {
		if c != nil && !isNilNode(c) && mentionsLocal(c, name) {
			return false
		}
	}
	return true
}

// isNilNode: a typed-nil clause pointer in an interface.
func isNilNode(n parser.Node) bool {
	switch x := n.(type) {
	case *parser.RescueNode:
		return x == nil
	case *parser.ElseNode:
		return x == nil
	case *parser.EnsureNode:
		return x == nil
	}
	return false
}

// capturedBefore: a closure made before the write captures name, so in Ruby it sees the new value.
func (a *rebindScan) capturedBefore(scope, root parser.Node, name string, at int) bool {
	caps, ok := a.caps[scope]
	if !ok {
		caps = a.closureMentions(scope, root)
		a.caps[scope] = caps
	}
	first, ok := caps[name]
	return ok && first < at
}

// closureMentions: for each name a closure of scope mentions (outside a closure that declares it), the first such closure's order.
func (a *rebindScan) closureMentions(scope, root parser.Node) map[string]int {
	n := scope
	if n == nil {
		n = root
	}
	out := map[string]int{}
	var walk func(x parser.Node, closure int, shadow []string)
	walk = func(x parser.Node, closure int, shadow []string) {
		if x == nil || x != n && scopeGate(x) {
			return
		}
		if x != n {
			switch b := x.(type) {
			case *parser.BlockNode:
				if closure < 0 {
					closure = a.order[x]
				}
				shadow = append(slices.Clip(shadow), b.Locals...)
			case *parser.LambdaNode:
				if closure < 0 {
					closure = a.order[x]
				}
				shadow = append(slices.Clip(shadow), b.Locals...)
			}
		}
		if name, _, _ := localUse(x); name != "" && closure >= 0 && !slices.Contains(shadow, name) {
			if was, seen := out[name]; !seen || closure < was {
				out[name] = closure
			}
		}
		for _, ch := range x.CompactChildNodes() {
			walk(ch, closure, shadow)
		}
	}
	walk(n, -1, nil)
	return out
}

// setRebinds scans a method's body or main's top level, and answers what puts the enclosing body's verdicts back.
func (f *fctx) setRebinds(body parser.Node, params []*local) func() {
	saved, savedNames := f.rebinds, f.rebindNames
	f.rebinds, f.rebindNames = nil, nil
	if f.mainBody || f.m != nil && f.m.Node != nil && body == f.m.Node.Body { // a class body's locals stay one variable each (decision 170)
		f.rebinds, f.rebindNames = f.c.rebindWrites(body, params, f.lenient())
	}
	return func() { f.rebinds, f.rebindNames = saved, savedNames }
}

// versionDecl is the local a rebinding write is declaring: localKey answers key for base while it does.
type versionDecl struct{ base, key localKey }

// rebindLocal: an allowed `x = v` of another type than x's so far starts x's next Go variable; pass 2 follows pass 1 (decision 507).
func (f *fctx) rebindLocal(n parser.Node, name string, existing *local, val expr, annotated Type) (expr, bool) {
	// gem code: a write's `#: T` types only its value, as rbs-inline's assertion does (prism 2's serialize.rb reuses each `field_x` per node kind; decision 513)
	gemAnnotated := annotated != nil && f.lenient()
	if !f.rebinds[n] || n != f.stmtNode || f.scope != f.stmtScope || annotated != nil && !gemAnnotated {
		return expr{}, false
	}
	typ := val.typ
	if gemAnnotated {
		typ = annotated
	}
	key, ok := f.rebindAt[n]
	if f.pass == 2 { // pass 1 decided, even where pass 2 declared nothing for the old version (a gem's unread `a, b = nil`)
		if !ok || f.locals[key] == nil {
			return expr{}, false
		}
		f.declVersion = &versionDecl{base: f.rootLocalKey(name), key: key}
		defer func() { f.declVersion = nil }()
		if f.wideRefined[key] {
			val = f.wideValue(n, name, val)
			typ = val.typ
		}
		return f.declareAssign(n, name, typ, val, annotated), true
	}
	var info *localInfo
	if existing != nil {
		info = existing.owner()
	}
	switch {
	case info == nil || info.annotated && !info.param && !f.lenient() || info.typ == nil: // a user `#: T` local stays T; a parameter's type is its callers'
		delete(f.rebindAt, n)
		return expr{}, false
	case val.provisional || isVoid(typ) || isNil(typ) || isNilIdent(val.x) || typeEq(info.typ, typ):
		delete(f.rebindAt, n)
		return expr{}, false
	case !ok:
		key = f.newVersionKey(name)
		f.rebindAt[n] = key
	}
	f.declVersion = &versionDecl{base: f.rootLocalKey(name), key: key}
	defer func() { f.declVersion = nil }()
	if f.wideRefined[key] {
		val = f.wideValue(n, name, val)
		typ = val.typ
	}
	return f.declareAssign(n, name, typ, val, annotated), true
}

// newVersionKey names x's next version x__vN, a name no local of the body has.
func (f *fctx) newVersionKey(name string) localKey {
	base := f.rootLocalKey(name)
	for k := 2; ; k++ {
		key := localKey{base.scope, fmt.Sprintf("%s__v%d", name, k)}
		if _, used := f.locals[key]; !used && !f.rebindNames[key.name] {
			return key
		}
	}
}

// restoreScope: after a discarded run, a local it declared is not declared and a version it bound gives the name back.
func restoreScope(sc *scope, had map[string]*local) {
	if sc == nil {
		return
	}
	for name, v := range sc.vars {
		was, ok := had[name]
		switch {
		case !ok:
			delete(sc.vars, name)
		case was != v && v.info != nil && v.info.ver != nil:
			sc.vars[name] = was
		}
	}
}
