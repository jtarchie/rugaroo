package compiler

import (
	"bytes"
	"go/ast"
	"go/token"
	"math"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// freezable is which classes' instances some call of the program may freeze (decision 221): only they carry the frozen
// flag, and only a write of their instance variables asks it.
type freezable struct {
	all bool // some call's receiver may be anything
	set map[*Class]bool
}

// has reports whether an instance of k or of a subclass may be frozen.
func (z *freezable) has(k *Class) bool {
	return z.all || z.set[k] || slices.ContainsFunc(k.Subclasses, z.has)
}

// freezables is c's freezable classes: every class, until markFreezables has looked.
func (c *Compiler) freezables() *freezable {
	if c.freezableMemo == nil {
		return &freezable{all: c.namesFreeze()}
	}
	return c.freezableMemo
}

// markFreezables finds the classes from every call that may freeze its receiver: `x.freeze`, `x.clone(freeze: v)`,
// `Ractor.make_shareable(x)`, `xs.each(&:freeze)`. The settled type graph says what x may be, as decision 583 does for
// the ivar questions; a receiver it leaves untyped, or `freeze` named as a Symbol or String, may be any object.
func (c *Compiler) markFreezables() {
	z := &freezable{set: map[*Class]bool{}}
	z.all = c.wholePrelude || c.namesFreeze() && !c.markFreezers(z)
	c.freezableMemo = z
}

// freezeSite is one call that may freeze its receiver, or what the container that receiver is holds.
type freezeSite struct {
	file  *File
	call  *parser.CallNode
	elems bool // its receiver's elements, not the receiver
}

// markFreezers fills z; false when some call may freeze anything.
func (c *Compiler) markFreezers(z *freezable) bool {
	for _, e := range c.gemEvalFiles { // the graph does not walk a string eval's calls
		if anyNode(e.file.Root, func(n parser.Node) bool {
			call, ok := n.(*parser.CallNode)
			return ok && call.Name == "freeze"
		}) {
			return false
		}
	}
	live := c.liveDefs()
	var sites []freezeSite
	for _, uf := range c.programCode() {
		w := &freezeWalk{c: c, f: uf, live: live, spelled: map[parser.Node]bool{}, sameSelf: map[*parser.BlockNode]bool{}}
		if !w.walk(uf.Root, false) {
			return false
		}
		sites = append(sites, w.sites...)
	}
	for _, s := range sites {
		if c.freezesNoObject(s) {
			continue
		}
		if !c.inferDone && c.infer == nil { // the receivers' types come from the type graph (decision 583)
			panic(needInfer{})
		}
		t, ok := c.settledRecv(s.file, s.call)
		if !ok || t == nil || !c.freezeType(z, c.rehome(t), s.elems) {
			return false
		}
	}
	return true
}

type defAt struct {
	file *File
	at   int
}

// liveDefs is where each def the program keeps begins: a pruned gem method's calls never run.
func (c *Compiler) liveDefs() map[defAt]bool {
	out := map[defAt]bool{}
	for _, m := range c.allMethods() {
		if m.Node != nil {
			out[defAt{m.File, m.Node.Location.StartOffset}] = true
		}
	}
	return out
}

type freezeWalk struct {
	c        *Compiler
	f        *File
	live     map[defAt]bool
	spelled  map[parser.Node]bool // Symbols that name `freeze` for a call already looked at
	sites    []freezeSite
	sameSelf map[*parser.BlockNode]bool // blocks whose self is the method's
}

// walk collects n's sites; false when something in it may freeze any object. inBlock: a block's self may be another object.
func (w *freezeWalk) walk(n parser.Node, inBlock bool) bool {
	switch n := n.(type) {
	case nil:
		return true
	case *parser.DefNode:
		if w.c.pruneGems && w.c.gemFile(w.f) && !w.live[defAt{w.f, n.Location.StartOffset}] {
			return true
		}
		inBlock = false
	case *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
		inBlock = false
	case *parser.BlockNode:
		inBlock = inBlock || !w.sameSelf[n]
	case *parser.LambdaNode:
		inBlock = true
	case *parser.SymbolNode:
		if n.Unescaped.Value == "freeze" && !w.spelled[n] {
			return false
		}
	case *parser.StringNode:
		if n.Unescaped.Value == "freeze" {
			return false
		}
	case *parser.CallNode:
		if !w.call(n, inBlock) {
			return false
		}
		if b, ok := n.Block.(*parser.BlockNode); ok && selfKeepers[n.Name] && !w.c.userDefines(n.Name) {
			w.sameSelf[b] = true
		}
	}
	for _, ch := range n.CompactChildNodes() {
		if !w.walk(ch, inBlock) {
			return false
		}
	}
	return true
}

// selfKeepers are core methods that run their block with the caller's self.
var selfKeepers = setOf("each", "each_with_index", "each_with_object", "each_key", "each_value", "each_pair", "map", "flat_map", "select", "filter",
	"reject", "find", "any?", "all?", "none?", "times", "upto", "downto", "step", "loop", "tap", "then", "inject", "reduce", "sum", "to_h", "lambda", "proc")

// userDefines reports a method of that name of the program's own or of a gem's.
func (c *Compiler) userDefines(name string) bool {
	return slices.ContainsFunc(c.allMethods(), func(m *Method) bool { return m.Name == name && (m.File == nil || !m.File.isPrelude()) })
}

func (w *freezeWalk) call(n *parser.CallNode, inBlock bool) bool {
	_, self := n.Receiver.(*parser.SelfNode)
	self = self || n.Receiver == nil
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok {
		if sym, ok := ba.Expression.(*parser.SymbolNode); ok && sym.Unescaped.Value == "freeze" { // `xs.each(&:freeze)`
			if self {
				return false
			}
			w.spelled[sym] = true
			w.sites = append(w.sites, freezeSite{file: w.f, call: n, elems: true})
		}
	}
	switch args := callArgs(n); {
	case n.Name == "freeze":
		if self && inBlock {
			return false
		}
		w.sites = append(w.sites, freezeSite{file: w.f, call: n})
	case n.Name == "clone" && len(args) > 0:
		if self && inBlock {
			return false
		}
		for _, a := range args {
			if kw, ok := a.(*parser.KeywordHashNode); ok {
				for _, el := range kw.Elements {
					if as, ok := el.(*parser.AssocNode); ok {
						w.spelled[as.Key] = true
						if _, no := as.Value.(*parser.FalseNode); no && len(kw.Elements) == 1 && len(args) == 1 {
							return true
						}
					}
				}
			}
		}
		w.sites = append(w.sites, freezeSite{file: w.f, call: n})
	case n.Name == "make_shareable":
		return len(args) > 0 && plainLit(args[0]) // it freezes all its argument reaches
	}
	return true
}

// plainLit is a literal no user object is in.
func plainLit(n parser.Node) bool {
	return !anyNode(n, func(x parser.Node) bool {
		switch x.(type) {
		case *parser.ArrayNode, *parser.HashNode, *parser.AssocNode, *parser.StringNode, *parser.SymbolNode, *parser.IntegerNode,
			*parser.FloatNode, *parser.NilNode, *parser.TrueNode, *parser.FalseNode, *parser.RegularExpressionNode, *parser.RangeNode:
			return false
		}
		return true
	})
}

// freezesNoObject: the receiver is a literal, of a class that keeps its own flag or none.
func (c *Compiler) freezesNoObject(s freezeSite) bool {
	switch s.call.Receiver.(type) {
	case *parser.StringNode, *parser.InterpolatedStringNode, *parser.XStringNode, *parser.SymbolNode, *parser.InterpolatedSymbolNode,
		*parser.IntegerNode, *parser.FloatNode, *parser.RegularExpressionNode, *parser.InterpolatedRegularExpressionNode,
		*parser.RangeNode, *parser.LambdaNode, *parser.NilNode, *parser.TrueNode, *parser.FalseNode:
		return true
	case *parser.ArrayNode, *parser.HashNode:
		return !s.elems || plainLit(s.call.Receiver)
	}
	return false
}

// freezeType marks the classes a value of type t may be an instance of, or its elements'; false when t does not say.
func (c *Compiler) freezeType(z *freezable, t Type, elems bool) bool {
	switch t := t.(type) {
	case TStrBuf, TNil:
		return true
	case TFunc:
		return !elems
	case TOpt:
		return c.freezeType(z, t.Elem, elems)
	case TUnion:
		return !slices.ContainsFunc(t.Members, func(m Type) bool { return !c.freezeType(z, m, elems) })
	case TTuple:
		return !elems || !slices.ContainsFunc(t.Elems, func(m Type) bool { return !c.freezeType(z, m, false) })
	case TClass:
		if elems {
			if t.C == nil || t.C.File == nil || !t.C.File.isPrelude() || len(t.Args) == 0 {
				return false
			}
			return !slices.ContainsFunc(t.Args, func(m Type) bool { return !c.freezeType(z, m, false) })
		}
	case TAny, TVar, TVoid:
		return false
	}
	ks, ok := c.recvClasses(t, nil)
	if !ok {
		ks, ok = metaRecvClasses(t)
	}
	if tc, isClass := t.(TClass); isClass && !ok && tc.C != nil && tc.C.IsModule && !tc.C.universal {
		ks, ok = c.runsOn(tc.C), true
	}
	for _, k := range ks {
		if k.lookup("freeze") == nil { // a BasicObject proxy: its method_missing may freeze what it holds
			return false
		}
		if d := c.classes["Delegator"]; d != nil && k.isSubclassOf(d) { // it freezes the object it stands for, of any class
			return false
		}
		z.set[k] = true
	}
	return ok
}

// frozenCheck is the statement that raises when self, about to have an instance variable written, is frozen; nil when
// nothing freezes an instance of owner. The panic carries self alone, and rbWrapPanic makes it the FrozenError: a call
// here would keep a setter from being inlined (decision 400).
func (c *Compiler) frozenCheck(owner *Class, self ast.Expr) ast.Stmt {
	if owner == nil || owner.universal || owner.byValue {
		return nil
	}
	if owner.IsModule {
		if slices.ContainsFunc(c.runsOn(owner), c.freezables().has) {
			return exprS(goCall("rbFrozenWriteCheck", "", self))
		}
		return nil
	}
	switch {
	case !c.freezables().has(owner):
	case c.goFlagged(owner):
		return frozenRaise(self, self)
	case c.flagged(owner):
		return frozenRaise(methodCall(self, "_"+owner.Name), self)
	case owner.root().hashBase || owner.hashBase:
		return exprS(goCall("rbFrozenWriteCheck", "", self))
	}
	return nil
}

// goFlagged: owner is a prelude class kept in a Go struct of its own (Set, StringIO, Time) that some call may freeze, so
// its struct carries the flag too. A class that answers frozen? itself (Array) or has rbLitFrozen (Range, Regexp) keeps its own.
func (c *Compiler) goFlagged(owner *Class) bool {
	return owner != nil && owner.GoType != "" && owner.GoType != "struct{}" && strings.HasPrefix(owner.GoType, "struct") && !owner.hashBase && !strings.Contains(owner.GoType, "rbLitFrozen") &&
		owner.File != nil && owner.File.isPrelude() && owner.lookup("frozen?").Owner.universal && c.freezables().has(owner)
}

// unfrozen is `dup.frozen_ = false`: a copy of a frozen object is not frozen.
func unfrozen(dup ast.Expr) ast.Stmt {
	return &ast.AssignStmt{Lhs: []ast.Expr{selX(dup, frozenField)}, Tok: token.ASSIGN, Rhs: []ast.Expr{ast.NewIdent("false")}}
}

// objectFlagged: cls is Object and some call may freeze a plain Object.new. Every other class has its own flag, so
// Object's subclasses do not count.
func (c *Compiler) objectFlagged(cls *Class) bool {
	z := c.freezables()
	return cls.RubyName == "Object" && (z.all || z.set[cls])
}

// frozenGuardLine is where a prelude method's Go body asks whether self is frozen: goGuards writes the check where some
// call of the program may freeze one, and nothing elsewhere, so a program that freezes no Set runs the Set it always did.
// `self.rbFrozenGuard(exc)` raises exc instead. An Array's asks again after a block, which may have frozen it.
const frozenGuardLine = "self.rbFrozenGuard("

func (c *Compiler) goGuards(owner *Class, body string) string {
	if !strings.Contains(body, frozenGuardLine) {
		return body
	}
	var out []string
	for l := range strings.SplitSeq(body, "\n") {
		_, args, guard := strings.Cut(l, frozenGuardLine)
		args, _, _ = strings.Cut(args, " //")
		exc := strings.TrimSuffix(args, ")")
		if exc == "" {
			exc = "rbFrozenWrite{self}"
		}
		switch {
		case !guard:
			out = append(out, l)
		case c.goFlagged(owner):
			out = append(out, "if self."+frozenField+" {", "\tpanic("+exc+")", "}")
		case owner.RubyName == "Array" && c.freezables().has(owner):
			out = append(out, "if self.frozen.Load() {", "\tpanic("+exc+")", "}")
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// genFrozenGuard is `__frozen_guard` in a prelude method written in Ruby: the same question as frozenGuardLine's.
func (f *fctx) genFrozenGuard(n *parser.CallNode) (expr, bool) {
	if n.Name != "__frozen_guard" || n.Receiver != nil || f.f == nil || !f.f.isPrelude() {
		return expr{}, false
	}
	if raise := f.c.frozenCheck(f.owner, goExpr(f.selfCode)); raise != nil {
		f.emitTree(raise)
	}
	return expr{x: leaf("nil"), typ: TNil{}, lit: true}, true
}

// frozenErrRaise is rbFrozenErr's body (prelude/go/runtime.go) in a program that never asks an exception's receiver.
const frozenErrRaise = `panic(NewFrozenError(Ref("can't modify frozen " + String(rbClassName(p)) + ": " + rbInspect(p))))`

// namesReceiver: some code may ask a FrozenError for the object that was frozen.
func (c *Compiler) namesReceiver() bool {
	return slices.ContainsFunc(c.allCode(), func(uf *File) bool { return bytes.Contains(uf.Src, []byte("receiver")) })
}

// flagged: owner's root carries the frozen flag.
func (c *Compiler) flagged(owner *Class) bool { return c.carriesFrozen(owner.root()) }

// frozenRaise is `if obj.frozen_ { panic(rbFrozenWrite{self}) }`, obj being self as the struct that holds the flag.
func frozenRaise(obj, self ast.Expr) ast.Stmt {
	return ifThen(nil, selX(obj, frozenField), panicX(&ast.CompositeLit{Type: ast.NewIdent("rbFrozenWrite"), Elts: []ast.Expr{self}}))
}

// beforeFreeze reports whether the write n of f's body runs before anything can have frozen self: in initialize, ahead
// of the first thing that hands self to other code (decision 221).
func (f *fctx) beforeFreeze(n parser.Node) bool {
	if n == nil || f.m == nil || f.m.Name != "initialize" || f.m.Node == nil || f.owner == nil {
		return false
	}
	return f.c.freshWrites(f.owner, f.m)[n.GetLocation().StartOffset]
}

// freshWrites is where the writes of m, an initialize of owner, begin that find self unfrozen and unshared. None when a
// subclass's initialize may freeze it before its super, or when the program calls initialize itself on an object made
// before. A write in a block is not one: the block may run later.
func (c *Compiler) freshWrites(owner *Class, m *Method) map[int]bool {
	if out, ok := c.freshMemo[m]; ok {
		return out
	}
	if c.freshMemo == nil {
		c.freshMemo = map[*Method]map[int]bool{}
	}
	out := map[int]bool{}
	c.freshMemo[m] = out
	if m.Node.Body == nil || c.callsInitialize() {
		return out
	}
	until := math.MaxInt
	for _, k := range c.runsOn(owner) {
		if !c.freshAt(k, owner) {
			return out
		}
		until = min(until, c.selfShared(k, m, map[*Method]bool{}))
	}
	walkNode(m.Node.Body, func(n parser.Node) (hit, descend bool) {
		loc := n.GetLocation()
		switch n.(type) {
		case *parser.BlockNode, *parser.LambdaNode:
			return false, false
		case *parser.InstanceVariableWriteNode, *parser.InstanceVariableOperatorWriteNode, *parser.InstanceVariableOrWriteNode, *parser.InstanceVariableAndWriteNode:
			out[loc.StartOffset] = loc.StartOffset+loc.Length <= until
		case *parser.InstanceVariableTargetNode: // its value stands after it
			out[loc.StartOffset] = until == math.MaxInt
		}
		return false, !opensScope(n)
	})
	return out
}

// runsOn is the classes whose instances a method of owner may run on.
func (c *Compiler) runsOn(owner *Class) []*Class {
	if !owner.IsModule {
		return append(subclassesOf(owner), owner)
	}
	if out, ok := c.moduleHosts[owner]; ok {
		return out
	}
	var out []*Class
	for _, k := range c.classList { // not owner.includers: an extended class is its metaclass here (decision 229)
		if !k.IsModule && slices.Contains(k.allAncestors(), owner) {
			out = append(out, k)
		}
	}
	if c.moduleHosts == nil {
		c.moduleHosts = map[*Class][]*Class{}
	}
	c.moduleHosts[owner] = out
	return out
}

// freshAt: each initialize a new k runs ahead of owner's reaches its super before it shares self.
func (c *Compiler) freshAt(k, owner *Class) bool {
	for _, a := range k.ancestors() {
		if a == owner {
			break
		}
		own := a.Methods["initialize"]
		if own == nil {
			continue
		}
		if own.Node == nil || own.Node.Body == nil {
			return false
		}
		last := 0
		anyNode(own.Node.Body, func(n parser.Node) bool {
			switch n.(type) {
			case *parser.SuperNode, *parser.ForwardingSuperNode:
				last = max(last, n.GetLocation().StartOffset+n.GetLocation().Length)
			}
			return false
		})
		if last > c.selfShared(k, own, map[*Method]bool{}) {
			return false
		}
	}
	return true
}

func subclassesOf(k *Class) []*Class {
	var out []*Class
	for _, s := range k.Subclasses {
		out = append(append(out, s), subclassesOf(s)...)
	}
	return out
}

// callsInitialize: some code runs initialize on an object already made (`def reset = initialize`, `send(:initialize)`).
func (c *Compiler) callsInitialize() bool {
	return c.initCalled.get(func() bool {
		return slices.ContainsFunc(c.allCode(), func(uf *File) bool {
			return anyNode(uf.Root, func(n parser.Node) bool {
				switch n := n.(type) {
				case *parser.CallNode:
					return n.Name == "initialize"
				case *parser.SymbolNode:
					return n.Unescaped.Value == "initialize"
				case *parser.StringNode:
					return n.Unescaped.Value == "initialize"
				}
				return false
			})
		})
	})
}

// quietCalls are the receiverless core calls that neither freeze self nor keep it.
var quietCalls = setOf("raise", "fail", "puts", "print", "p", "format", "sprintf", "Integer", "Float", "String", "Array", "Hash",
	"Rational", "Complex", "rand", "block_given?", "lambda", "proc", "loop", "require", "warn", "sleep", "class", "frozen?", "is_a?", "nil?")

// selfShared is the offset where m, run on an owner, first may have frozen self or handed it to code that may;
// math.MaxInt when nothing does. A loop counts from its start, as its second round follows its end.
func (c *Compiler) selfShared(owner *Class, m *Method, active map[*Method]bool) int {
	if m.Kind == kindAttrReader || m.Kind == kindAttrWriter {
		return math.MaxInt
	}
	if m.Node == nil || m.File == nil || m.File.isPrelude() || active[m] {
		return 0
	}
	if m.Node.Body == nil {
		return math.MaxInt
	}
	active[m] = true
	defer delete(active, m)
	at := math.MaxInt
	var walk func(n parser.Node, loop int)
	walk = func(n parser.Node, loop int) {
		if n == nil || opensScope(n) {
			return
		}
		loc := n.GetLocation()
		share := func() { at = min(at, loc.StartOffset+loc.Length, loop) }
		skip := parser.Node(nil)
		switch n := n.(type) {
		case *parser.SelfNode:
			share()
		case *parser.WhileNode, *parser.UntilNode, *parser.ForNode, *parser.BlockNode, *parser.LambdaNode:
			loop = min(loop, loc.StartOffset)
		case *parser.BeginNode:
			if anyNode(n, func(x parser.Node) bool { _, ok := x.(*parser.RetryNode); return ok }) {
				loop = min(loop, loc.StartOffset)
			}
		case *parser.SuperNode, *parser.ForwardingSuperNode:
			for _, a := range owner.ancestors() {
				if up := a.Methods[m.Name]; up != nil && up != m && (up.File == nil || !up.File.isPrelude()) && c.selfShared(owner, up, active) != math.MaxInt {
					share()
				}
			}
		case *parser.CallNode:
			if _, self := n.Receiver.(*parser.SelfNode); self || n.Receiver == nil {
				skip = n.Receiver
				if !c.quietCall(owner, n.Name, active) {
					share()
				}
			}
		}
		for _, ch := range n.CompactChildNodes() {
			if ch != skip {
				walk(ch, loop)
			}
		}
	}
	walk(m.Node.Body, math.MaxInt)
	return at
}

// quietCall: a call of name on self runs, in owner and each subclass, a core method of quietCalls or a method that keeps self to itself.
func (c *Compiler) quietCall(owner *Class, name string, active map[*Method]bool) bool {
	for _, k := range c.runsOn(owner) {
		e := k.lookup(name)
		if e == nil && c.topDefs[name] != nil {
			return false
		}
		if e == nil || e.Owner.universal {
			if !quietCalls[name] {
				return false
			}
			continue
		}
		if c.selfShared(k, e.M, active) != math.MaxInt {
			return false
		}
	}
	return true
}

// genLitFrozen is `frozen?` where the source alone answers it. `[2, "b"].freeze` is a tuple, whose copies hold no flag,
// so a frozen literal is known by its place: the receiver itself, or the constant or local it was stored in. A String
// literal is not frozen without the magic comment, though rugaroo's Strings, which are Go's, count each literal as
// frozen; other Strings are asked at run time, with a warning in a file where that may differ from MRI (decision 221).
func (f *fctx) genLitFrozen(n *parser.CallNode) (expr, bool) {
	if n.Name != "frozen?" || n.Receiver == nil || n.Block != nil || len(callArgs(n)) > 0 || f.f == nil || f.f.isPrelude() {
		return expr{}, false
	}
	answer := func(yes string) (expr, bool) {
		return expr{x: goCall("Boolean", "", leaf(yes)), typ: f.cls("Boolean")}, true
	}
	switch r := n.Receiver.(type) {
	case *parser.StringNode:
		if !frozenLiteralComment.Match(f.f.Src) {
			return answer("false")
		}
	case *parser.CallNode:
		if frozenArrayLit(r) && plainLit(r.Receiver) {
			return answer("true")
		}
		if r.Name == "clone" && isTuple(f.probeType(r.Receiver, nil)) && f.frozenArray(r, nil) {
			f.discardStmt(f.materialize(f.genExpr(r, nil)))
			return answer("true")
		}
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		if _, k := f.c.lookupConst(f.f, r, f.lex); k != nil && k.first == nil && frozenArrayLit(k.Value) && isTuple(f.c.constType(k)) {
			if k.guarded { // the read may raise NameError
				f.discardStmt(f.materialize(f.genExpr(r, nil)))
			}
			return answer("true")
		}
	case *parser.LocalVariableReadNode:
		if v := f.visibleLocal(r.Name); v != nil && isTuple(v.typ) && f.onlyFrozenArrays(r.Name, nil) {
			return answer("true")
		}
		if v := f.visibleLocal(r.Name); v != nil && isClass(v.typ, "String") && f.pass == 2 && !f.lenient() && !frozenLiteralComment.Match(f.f.Src) {
			f.c.warn(f.f, n, "frozen? of a String literal is true here, where Ruby answers false without `# frozen_string_literal: true` (decision 221)")
		}
	}
	return expr{}, false
}

// frozenArrayLit is `[...].freeze`.
func frozenArrayLit(n parser.Node) bool {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != "freeze" || call.Block != nil || len(callArgs(call)) > 0 {
		return false
	}
	_, ok = call.Receiver.(*parser.ArrayNode)
	return ok
}

// frozenArray is `[...].freeze`, or `x.clone` of one, x such a literal or a local outside seen that holds nothing else.
func (f *fctx) frozenArray(n parser.Node, seen []string) bool {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != "clone" || call.Block != nil || len(callArgs(call)) > 0 {
		if ok && len(callArgs(call)) > 0 && f.c.keepsFrozen(call) { // `[...].clone(freeze: true)`
			_, lit := call.Receiver.(*parser.ArrayNode)
			return lit || f.frozenArray(call.Receiver, seen)
		}
		return frozenArrayLit(n)
	}
	if l, ok := call.Receiver.(*parser.LocalVariableReadNode); ok {
		return !slices.Contains(seen, l.Name) && f.onlyFrozenArrays(l.Name, seen)
	}
	return f.frozenArray(call.Receiver, seen)
}

// onlyFrozenArrays: every write of local name in the scope being compiled stores a frozen Array literal.
func (f *fctx) onlyFrozenArrays(name string, seen []string) bool {
	seen = append(slices.Clone(seen), name)
	var body parser.Node = f.f.Root
	if f.m != nil && f.m.Node != nil {
		body = f.m.Node.Body
	}
	some := false
	other := walkNode(body, func(n parser.Node) (hit, descend bool) {
		if w, plain := n.(*parser.LocalVariableWriteNode); plain && w.Name == name {
			some = true
			return !f.frozenArray(w.Value, seen), true
		}
		if writtenLocal(n) == name {
			return true, false
		}
		return false, !opensScope(n)
	})
	return some && !other
}
