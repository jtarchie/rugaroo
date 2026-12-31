package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"math"
	"slices"

	parser "github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// ivarSetField: bit k records IvarList[k] was assigned (decision 153); the trailing `_` keeps it off every ivar's name.
const ivarSetField = "ivset_"

// ivarAskers answer differently for an ivar never assigned; a call tracks the classes its receiver may be (decision 583).
var ivarAskers = []string{"instance_variables", "instance_variable_defined?", "remove_instance_variable"}

// markIvarBits tracks only classes whose program asks, so the rest pay no field and no write.
func (c *Compiler) markIvarBits() {
	c.ivarBitsMarked = true
	for _, cls := range c.classList {
		for _, m := range cls.MethodList {
			if m.Node == nil || m.File == nil || m.File.isPrelude() {
				continue
			}
			anyNode(m.Node, func(n parser.Node) bool {
				if d, ok := n.(*parser.DefinedNode); ok {
					if r, ok := d.Value.(*parser.InstanceVariableReadNode); ok {
						if iv := c.findIvar(cls, r.Name); iv != nil {
							iv.Owner.ivarBits, iv.Owner.ivarAsked = true, true
						}
					}
				}
				return false
			})
		}
	}
	c.markUnsetIvars()
	all := c.markIvarAskers()
	for _, cls := range c.classList {
		if all && cls.File != nil && !cls.File.isPrelude() && len(cls.IvarList) > 0 {
			cls.ivarBits, cls.ivarAsked = true, true
		}
		if cls.ivarBits && len(cls.IvarList) > 64 {
			c.errorAt(cls.srcPos, "%s has %d instance variables; rugaroo records which were assigned in 64 bits (decision 153)", cls.RubyName, len(cls.IvarList))
		}
	}
}

// markUnsetIvars marks the owner of each ivar that some path through its class's initialize leaves unassigned: MRI
// leaves such an ivar out of inspect, pp, instance_variables and Marshal until it is written, and only the bit can tell
// a never-written field from a zero one (decision 585). An owner past 64 ivars stays unmarked (ponytail: decision 123's
// reading there), so this reason never turns a compiling program into decision 153's error.
func (c *Compiler) markUnsetIvars() {
	memo := map[ivarInitKey][]string{}
	for _, k := range c.classList {
		if k.IsModule || k.metaOf != nil || k.File == nil || k.File.isPrelude() {
			continue // a class's own @x (its metaclass's) never goes through initialize
		}
		var set []string
		walked := false
		for _, a := range k.ancestors() {
			if a.File == nil || a.File.isPrelude() || len(a.IvarList) > 64 {
				continue
			}
			for _, iv := range a.IvarList {
				if iv.scratch || iv.Owner != a {
					continue
				}
				if !walked {
					walked = true
					if e := k.lookup("initialize"); e != nil {
						set = c.ivarsAssigned(k, e.M, memo, map[*Method]bool{})
					}
				}
				if !slices.Contains(set, iv.Name) || c.writtenAfterFreeze(k, iv.Name) {
					a.ivarBits, iv.unset = true, true
					if a.unsetIvar == "" {
						a.unsetIvar = iv.Name
					}
				}
			}
		}
	}
}

type ivarInitKey struct {
	k *Class
	m *Method
}

// ivarsAssigned: the ivars every normal return from m, run on a k, has assigned. A receiverless or self call to a
// method k answers, and super, add what that method assigns; anything else (a block, a loop, one branch, a rescue)
// adds nothing.
func (c *Compiler) ivarsAssigned(k *Class, m *Method, memo map[ivarInitKey][]string, active map[*Method]bool) []string {
	if m == nil || m.File == nil || m.File.isPrelude() || active[m] {
		return nil
	}
	if m.Kind == kindAttrWriter {
		return []string{m.Attr}
	}
	if m.Node == nil {
		return nil
	}
	key := ivarInitKey{k, m}
	if out, ok := memo[key]; ok {
		return out
	}
	active[m] = true
	defer delete(active, m)
	w := &unsetWalk{st: assigned{set: map[localKey]bool{}}, scopes: []int{methodScope}, reads: map[localKey]bool{}, writes: map[localKey]bool{}, ivars: true}
	w.call = func(n parser.Node) []string {
		switch n := n.(type) {
		case *parser.CallNode:
			if _, self := n.Receiver.(*parser.SelfNode); n.Receiver != nil && !self {
				return nil
			}
			if e := k.lookup(n.Name); e != nil {
				return c.ivarsAssigned(k, e.M, memo, active)
			}
		case *parser.SuperNode, *parser.ForwardingSuperNode:
			if e := c.inheritedSig(m); e != nil {
				return c.ivarsAssigned(k, e.M, memo, active)
			}
		}
		return nil
	}
	w.walk(m.Node.Body)
	end := w.st
	for _, r := range w.rets {
		end = meet(end, r)
	}
	var out []string
	for key := range end.set {
		if key.scope == ivarScope {
			out = append(out, key.name)
		}
	}
	memo[key] = out
	return out
}

// markIvarAskers marks what each asker call's receiver may be an instance of, with the classes and modules whose
// ivars it lists; true when one receiver's type does not say (untyped, Object, a class object, a call the settled
// type graph did not walk, self inside a block), which tracks every user class as before decision 583.
func (c *Compiler) markIvarAskers() bool {
	c.markEvalAskers()
	var calls []*parser.CallNode
	var files []*File
	inBlock := false // a block's self may be another object (instance_eval, instance_exec, a DSL): its graph self is the method's
	for _, uf := range c.programCode() {
		anyNode(uf.Root, func(n parser.Node) bool {
			switch n := n.(type) {
			case *parser.CallNode:
				if slices.Contains(ivarAskers, n.Name) {
					calls, files = append(calls, n), append(files, uf)
				}
			case *parser.BlockNode, *parser.LambdaNode:
				inBlock = inBlock || anyNode(n, func(x parser.Node) bool {
					call, ok := x.(*parser.CallNode)
					if !ok || !slices.Contains(ivarAskers, call.Name) {
						return false
					}
					_, self := call.Receiver.(*parser.SelfNode)
					return call.Receiver == nil || self
				})
			}
			return false
		})
	}
	if len(calls) == 0 {
		return false
	}
	if inBlock {
		return true
	}
	if !c.inferDone && c.infer == nil { // the receivers' types come from the type graph: solve it, as a parameter typed from use does
		panic(needInfer{})
	}
	var ks []*Class
	for i, call := range calls {
		t, ok := c.settledRecv(files[i], call)
		if !ok || t == nil {
			return true
		}
		if ks, ok = c.ivarAskClasses(c.rehome(t), ks); !ok {
			return true
		}
	}
	askIvars(ks)
	return false
}

// askIvars keeps the bits of every ivar an instance of one of ks may hold.
func askIvars(ks []*Class) {
	for _, k := range ks {
		for _, a := range k.ancestors() { // a superclass's or module's ivar keeps its bit in its owner's struct
			if a.File != nil && !a.File.isPrelude() && len(a.IvarList) > 0 {
				a.ivarBits, a.ivarAsked = true, true
			}
		}
	}
}

// markEvalAskers marks the classes a string class_eval's own `instance_variable_defined?(:@x)` asks (sidekiq's
// define_class_attribute): its self is an instance of the module it ran on.
func (c *Compiler) markEvalAskers() {
	for _, e := range c.gemEvalFiles {
		asks := e.file.Root.Statements != nil && anyNode(e.file.Root.Statements, func(n parser.Node) bool {
			call, ok := n.(*parser.CallNode)
			return ok && call.Receiver == nil && slices.Contains(ivarAskers, call.Name)
		})
		if !asks {
			continue
		}
		for _, k := range c.classList {
			if slices.Contains(k.ancestors(), e.target) { // an extended class is its metaclass here (decision 229)
				askIvars([]*Class{k})
			}
		}
	}
}

// ivarAskClasses is recvClasses, with a module standing for its includers (the closed world's extend is an include,
// decision 229): every class whose instances a receiver of type t may be.
func (c *Compiler) ivarAskClasses(t Type, out []*Class) ([]*Class, bool) {
	switch t := t.(type) {
	case TStrBuf: // a String: no user ivars
		return out, true
	case TOpt:
		return c.ivarAskClasses(t.Elem, out)
	case TUnion:
		for _, m := range t.Members {
			var ok bool
			if out, ok = c.ivarAskClasses(m, out); !ok {
				return nil, false
			}
		}
		return out, true
	case TClass:
		if t.C != nil && t.C.IsModule && !t.C.universal && t.C.metaOf == nil {
			for _, k := range t.C.includers {
				var ok bool
				if out, ok = c.ivarAskClasses(TClass{C: k}, out); !ok {
					return nil, false
				}
			}
			return out, true
		}
	case TAny, TFunc, TNil, TTuple, TVar, TVoid: // recvClasses' answer
	}
	return c.recvClasses(t, out)
}

// ivarPath reaches iv's field through its owner's accessor: a parent's embedded struct or a module's ivar struct alike.
func ivarPath(recv ast.Expr, iv *Ivar) ast.Expr { return ivarPathX(recv, iv) }

// ivarPathX is ivarPath on the receiver's node.
func ivarPathX(recv ast.Expr, iv *Ivar) ast.Expr {
	if iv.scratch {
		return leaf(scratchIvar(iv.Name))
	}
	if iv.Owner.byValue { // the field itself: a value's _C() is a copy, so initialize's writes go through its *C (decision 441)
		return &ast.SelectorExpr{X: recv, Sel: leaf(goFieldName(iv.Name))}
	}
	return &ast.SelectorExpr{X: methodCall(recv, "_"+iv.Owner.Name), Sel: leaf(goFieldName(iv.Name))}
}

// ivarBit is "" when iv's owner keeps no bits, or keeps them for decision 585 alone and every initialize assigns iv:
// its field is then always assigned, the old reading is right, and its writes pay no OR.
func ivarBit(recv string, iv *Ivar) (field, mask string) {
	if iv.scratch || !iv.Owner.ivarBits || !iv.Owner.ivarAsked && !iv.unset {
		return "", ""
	}
	return fmt.Sprintf("%s._%s().%s", recv, iv.Owner.Name, ivarSetField), fmt.Sprintf("1<<%d", slices.Index(iv.Owner.IvarList, iv))
}

func ivarIsSet(recv string, iv *Ivar) string {
	if field, mask := ivarBit(recv, iv); field != "" {
		return fmt.Sprintf("atomic.LoadUint64(&%s)&(%s) != 0", field, mask)
	}
	return ""
}

func (f *fctx) markIvar(iv *Ivar) {
	if field, mask := ivarBit(f.selfCode, iv); field != "" {
		f.emitStmt(ivarBitStmt("OrUint64", field, mask))
	}
}

// ivarBitStmt changes one bit atomically: a class's ivars share the word, so two threads that assign different ivars would race on it, and a lost OR reads as an ivar never assigned (decision 608).
func ivarBitStmt(op, field, mask string) ast.Stmt {
	return &ast.ExprStmt{X: goCall("atomic."+op, "", &ast.UnaryExpr{Op: token.AND, X: goExpr(field)}, goExpr(mask))}
}

// scratchIvar is the Go local holding a scratch ivar for one call.
func scratchIvar(name string) string { return "rbIvS_" + goFieldName(name) }

// writtenAfterFreeze: k's initialize itself, or a method it calls, freezes self ahead of a write of the ivar, so the
// FrozenError's inspect, like MRI's, must leave out an ivar no write reached (decision 221).
func (c *Compiler) writtenAfterFreeze(k *Class, ivar string) bool {
	e := k.lookup("initialize")
	if e == nil || e.M.Node == nil || e.M.Node.Body == nil || !c.freezables().has(k) {
		return false
	}
	frozenAt := math.MaxInt
	selfCalls(e.M.Node.Body, func(call *parser.CallNode) {
		freezes := call.Name == "freeze"
		if h := k.lookup(call.Name); !freezes && h != nil && h.M.Node != nil && h.M.File != nil && !h.M.File.isPrelude() {
			selfCalls(h.M.Node.Body, func(in *parser.CallNode) { freezes = freezes || in.Name == "freeze" })
		}
		if freezes {
			frozenAt = min(frozenAt, call.Location.StartOffset)
		}
	})
	return anyNode(e.M.Node.Body, func(n parser.Node) bool {
		w, ok := n.(*parser.InstanceVariableWriteNode)
		return ok && w.Name == ivar && w.Location.StartOffset+w.Location.Length > frozenAt
	})
}

// selfCalls visits each call on self in body.
func selfCalls(body parser.Node, visit func(*parser.CallNode)) {
	anyNode(body, func(n parser.Node) bool {
		if call, ok := n.(*parser.CallNode); ok {
			if _, self := call.Receiver.(*parser.SelfNode); self || call.Receiver == nil {
				visit(call)
			}
		}
		return false
	})
}
