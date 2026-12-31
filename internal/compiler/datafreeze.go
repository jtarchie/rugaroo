package compiler

import (
	"bytes"
	"go/ast"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// ivarWriters are the calls that can write an instance variable of an object from outside its methods.
var ivarWriters = []string{"instance_variable_set", "remove_instance_variable", "instance_eval", "instance_exec", "class_eval", "class_exec"}

// dataFreeze reports whether the program could write an instance variable of a finished Data object: a method of one
// writes a variable, or some file names a call that does (decision 627). Only then does Data carry the frozen flag its
// generated initialize sets, which each such write checks: every other program's Data costs nothing.
func (c *Compiler) dataFreeze() bool {
	if c.dataFreezeMemo == 0 {
		c.dataFreezeMemo = 1
		if c.writesData() {
			c.dataFreezeMemo = 2
		}
	}
	return c.dataFreezeMemo == 2
}

func (c *Compiler) writesData() bool {
	some := false
	for _, cls := range c.classList {
		if !c.isData(cls) {
			continue
		}
		some = true
		for _, k := range cls.ancestors() {
			for _, m := range k.MethodList {
				if m.Kind == kindAttrWriter || m.Node != nil && !m.valueGen && (m.File == nil || !m.File.isPrelude()) && ivarWrite(m.Node.Body) != nil {
					return true
				}
			}
		}
	}
	if !some {
		return false
	}
	for _, uf := range c.userFiles {
		for _, name := range ivarWriters {
			if bytes.Contains(uf.Src, []byte(name)) {
				return true
			}
		}
	}
	return false
}

// isData reports a class Data.define made, or a subclass of one.
func (c *Compiler) isData(cls *Class) bool {
	data := c.classes["Data"]
	return data != nil && cls != data && cls.metaOf == nil && cls.isSubclassOf(data)
}

// isMember reports an ivar that holds a member of a Struct or Data class: Ruby keeps members apart from ivars, so its
// `@a` beside a member `a` is another variable.
func (c *Class) isMember(ivar string) bool {
	vr := c.valueRoot()
	return vr != nil && slices.Contains(vr.value.members, strings.TrimPrefix(ivar, "@"))
}

// ivarListName is iv's name in _Ivars: a member's has no "@", as Ruby keeps members out of an object's ivars.
func (c *Class) ivarListName(iv *Ivar) string {
	if c.isMember(iv.Name) {
		return strings.TrimPrefix(iv.Name, "@")
	}
	return iv.Name
}

// noMemberIvar refuses the program's own `@a` in a Struct or Data with a member a: it would read or change the member
// (decision 627).
func (f *fctx) noMemberIvar(n parser.Node, name string) {
	if f.owner == nil || f.m != nil && (f.m.valueGen || f.m.File != nil && f.m.File.isPrelude()) || !f.owner.isMember(name) {
		return
	}
	member := strings.TrimPrefix(name, "@")
	f.errorf(n, "%s is not %s's member %s in Ruby, which keeps members out of instance variables: use %s (decision 627)", name, f.owner.RubyName, member, member)
}

// writesFrozen reports whether an ivar write of self here may find a finished, so frozen, Data.
func (f *fctx) writesFrozen() bool {
	if f.owner == nil || f.m != nil && f.m.valueGen || !f.c.dataFreeze() {
		return false
	}
	if !f.owner.IsModule {
		return f.c.isData(f.owner)
	}
	for _, k := range moduleIncluders(f.owner, nil) {
		if f.c.isData(k) {
			return true
		}
	}
	return false
}

// checkFrozen raises MRI's FrozenError before the write n of val to iv of a frozen self; val runs first, as in Ruby. It
// answers the value and where to store it.
func (f *fctx) checkFrozen(n parser.Node, val expr, iv *Ivar) (expr, ast.Expr) {
	self, to := goExpr(f.selfCode), f.ivarCode(iv)
	data := f.writesFrozen()
	if !data && (f.discover || iv.scratch || f.m != nil && f.m.valueGen || f.f != nil && f.f.isPrelude() && !f.owner.frozenWrites ||
		f.c.frozenCheck(f.owner, self) == nil || f.beforeFreeze(n)) {
		return val, to
	}
	if !val.lit && !isSimpleX(val.x) && !isNil(val.typ) && !isVoid(val.typ) {
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(val))
		val.x = goExpr(tmp)
	}
	switch {
	case data:
		f.exprStmt(goCall("rbFrozenCheck", "", self))
	case f.m != nil && !f.c.isDirectMethod(f.m) && !iv.Owner.IsModule && f.c.flagged(iv.Owner): // self is generic or an interface: one call reaches both fields
		obj := goExpr(f.newTmp())
		f.define(obj, methodCall(self, "_"+iv.Owner.Name))
		f.emitTree(frozenRaise(obj, self))
		to = selX(obj, goFieldName(iv.Name))
	default:
		f.emitTree(f.c.frozenCheck(f.owner, self))
	}
	return val, to
}

// genFreezeData is the end of a Data's generated initialize: the frozen flag, where some write checks it.
func (f *fctx) genFreezeData(n *parser.CallNode) (expr, bool) {
	if n.Name != "__freeze_data" || f.owner == nil || f.m == nil || !f.m.valueGen {
		return expr{}, false
	}
	if f.c.dataFreeze() && !f.owner.byValue {
		f.assignTo(&ast.StarExpr{X: goCall("rbObjFrozenFlag", "", goExpr(f.selfCode))}, ast.NewIdent("true"))
	}
	return expr{x: leaf("nil"), typ: TNil{}, lit: true}, true
}
