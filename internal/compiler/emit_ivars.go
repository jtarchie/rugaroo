package compiler

import (
	"fmt"
	"strings"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// emitIvarList feeds Kernel#inspect; a class adding no ivars inherits its parent's through embedding.
func (c *Compiler) emitIvarList(cls *Class) {
	if len(cls.IvarList) == 0 && len(ownIvarModules(cls)) == 0 {
		return
	}
	var ivs []string
	for _, iv := range c.ivarOrder(cls) {
		field := ivarPath("self", iv)
		val, opt, isNilCode := field, isAny(iv.Type), "false"
		switch t := iv.Type.(type) {
		case TStrBuf: // inspect reads the bytes when it runs (S7); a pointer boxed into any would leak the flavor
			val, isNilCode = "rbStrBufAny("+field+")", field+" == nil"
		case TOpt:
			val, opt = c.optAny(val, t), true
			if isStrBuf(t.Elem) {
				val = "rbStrBufAny(" + field + ")"
			}
		case TFunc:
			isNilCode = field + " == nil"
		case TVar:
			isNilCode = "rbUnbox(any(" + field + ")) == nil"
		case TClass:
			if t.C.isStruct() && !t.C.byValue || t.C.mutable() { // an interface or a pointer
				isNilCode = field + " == nil"
			}
		case TUnion: // an any, like untyped
			opt = true
		case TAny, TNil, TTuple, TVoid: // held by value: never a nil pointer of its own
		}
		if set := ivarIsSet("self", iv); set != "" { // the bit, not the value, says whether it was assigned
			ivs = append(ivs, fmt.Sprintf("{%q, %s, %s, !(%s)}", iv.Name, val, set, set))
			continue
		}
		ivs = append(ivs, fmt.Sprintf("{%q, %s, %t, %s}", iv.Name, val, opt, isNilCode))
	}
	// One name's entry comes from a switch, so instance_variable_get does not build the whole list (decision 332).
	if len(ivs) == 0 {
		c.w("func (self %s) _Ivars(string) []rbIvar { return nil }\n\n", c.recvType(cls))
	} else {
		c.w("func (self %s) _Ivars(name string) []rbIvar {\n\tswitch name {\n\tcase \"\":\n\t\treturn []rbIvar{%s}\n", c.recvType(cls), strings.Join(ivs, ", "))
		seen := map[string]bool{}
		for i, iv := range c.ivarOrder(cls) {
			if !seen[iv.Name] { // the first, as the loop over the whole list finds
				seen[iv.Name] = true
				c.w("\tcase %q:\n\t\treturn []rbIvar{%s}\n", iv.Name, ivs[i])
			}
		}
		c.w("\t}\n\treturn nil\n}\n\n")
	}
	if cls.byValue { // frozen: instance_variable_set has nothing to write (rbIvarSet raises)
		return
	}
	// Kernel#instance_variable_set: the closed world knows every ivar's type, so a write converts to it
	c.w("func (self *%s) _IvarSet(name string, v any) bool {\n\tswitch name {\n", cls.Name)
	for _, iv := range c.ivarOrder(cls) {
		field := "&" + ivarPath("self", iv)
		o, ok := iv.Type.(TOpt)
		switch {
		case ok && leafOpt(o):
			c.w("\tcase %q:\n\t\trbIvarAssignPtr(%s, v, %q)\n", iv.Name, field, iv.Name)
		case ok && valOpt(o):
			c.w("\tcase %q:\n\t\trbIvarAssignVal(%s, v, %q)\n", iv.Name, field, iv.Name)
		case ok:
			c.w("\tcase %q:\n\t\trbIvarAssignOpt[%s](%s, v, %q)\n", iv.Name, c.goType(o.Elem), field, iv.Name)
		default:
			c.w("\tcase %q:\n\t\trbIvarAssign(%s, v, %q)\n", iv.Name, field, iv.Name)
		}
		if s := ivarAssigned("self", iv); s != "" {
			c.w("\t\t%s\n", s)
		}
	}
	c.w("\tdefault:\n\t\treturn false\n\t}\n\treturn true\n}\n\n")
	c.emitIvarDel(cls)
}

// emitIvarDel feeds Kernel#remove_instance_variable: the field back to its zero value and its bit cleared.
func (c *Compiler) emitIvarDel(cls *Class) {
	var cases []string
	for _, iv := range c.ivarOrder(cls) {
		if field, mask := ivarBit("self", iv); field != "" && iv.Owner.ivarAsked { // a bit kept for decision 585 alone: no remove_instance_variable reaches it
			cases = append(cases, fmt.Sprintf("\tcase %q:\n\t\trbIvarClear(&%s)\n\t\t%s &^= %s\n", iv.Name, ivarPath("self", iv), field, mask))
		}
	}
	if len(cases) == 0 {
		return
	}
	c.w("func (self *%s) _IvarDel(name string) {\n\tswitch name {\n%s\tdefault: // an ivar the class lacks: nothing to clear (and gocritic rejects a one-case switch)\n\t}\n}\n\n", cls.Name, strings.Join(cases, ""))
}

// emitCopy feeds Ractor's deep copy (decision 103): a fresh struct with every
// ivar copied through rbCopyAs, identity kept through seen. Pruned with
// rbCopyDeep when no Ractor is used.
func (c *Compiler) emitCopy(cls *Class) {
	if cls.byValue { // a value has no identity to keep: its fields are copied into the copy Go already made
		c.w("func (self %s) _Copy(seen map[any]any) any {\n", cls.Name)
		for _, iv := range c.ivarOrder(cls) {
			c.w("\t%s = rbCopyAs(%s, seen)\n", ivarPath("self", iv), ivarPath("self", iv))
		}
		c.w("\treturn self\n}\n\n")
		return
	}
	c.w("func (self *%s) _Copy(seen map[any]any) any {\n\tif self == nil {\n\t\treturn self\n\t}\n\tdup := *self\n\tseen[self] = &dup\n", cls.Name)
	for _, iv := range c.ivarOrder(cls) {
		c.w("\t%s = rbCopyAs(%s, seen)\n", ivarPath("dup", iv), ivarPath("self", iv))
	}
	c.w("\treturn &dup\n}\n\n")
}

// emitDup is Object#dup for a struct class: a shallow copy, then the class's own initialize_copy (rbDup).
func (c *Compiler) emitDup(cls *Class) {
	if cls.byValue { // no initialize_copy: markValueClasses refused one
		c.w("func (self %s) _Dup() any { return self }\n\n", cls.Name)
		return
	}
	c.w("func (self *%s) _Dup() any {\n\tdup := *self\n", cls.Name)
	call := func(e *entry) { c.emitHookCall(cls, e, false) }
	if e := cls.lookup("initialize_dup"); e != nil && e.M.File != nil && !e.M.File.isPrelude() {
		// ponytail: its super reaches Kernel's no-op, not the class's initialize_copy as MRI's Object#initialize_dup would
		call(e)
	} else if e := cls.lookup("initialize_copy"); e != nil && e.M.File != nil && !e.M.File.isPrelude() {
		call(e) // private: no forwarder
	}
	c.w("\treturn &dup\n}\n\n")
}

// emitHookCall writes the call of copy hook e on `dup`, from `self`. A `freeze:` keyword takes the clone's freeze
// argument when withFreeze and it is non-nil, else its own default; any other optional parameter its literal default.
// `def initialize_copy` without the source (ruby/spec's def_spec): MRI's ArgumentError, as dup passes it (decision 416).
func (c *Compiler) emitHookCall(cls *Class, e *entry, withFreeze bool) {
	if len(e.M.Params) == 0 {
		c.w("\tpanic(NewArgumentError(Ref(String(\"wrong number of arguments (given 1, expected 0)\"))))\n")
		return
	}
	args := []string{"&dup", "self"}
	for i, p := range e.M.Params[1:] {
		gt := c.goType(p.Type)
		var def string
		switch d := p.Default.(type) {
		case nil:
			if !p.Keyword && !p.Rest && !p.KwRest {
				c.errorf(e.M.File, e.M.Node, "method %s: a copy hook takes one positional parameter, so %s has no value (decision 554)", e.M.Name, p.Name)
			}
			def = goZero(gt)
		case *parser.NilNode:
			def = goZero(gt)
		default:
			lit, ok := goLiteralDefault(d)
			if !ok {
				c.errorf(e.M.File, e.M.Node, "method %s: the default of parameter %s is not a literal, so a copy hook's call cannot pass it (decision 554)", e.M.Name, p.Name)
			}
			def = lit
			if strings.HasPrefix(gt, "*") {
				def = "Ref(" + lit + ")"
			}
		}
		if p.Keyword && p.Name == "freeze" && withFreeze {
			v := fmt.Sprintf("fz%d", i)
			c.w("\tvar %s %s = %s\n\tif freeze != nil {\n", v, gt, def)
			switch {
			case strings.HasPrefix(gt, "*"):
				c.w("\t\t%s = freeze\n", v)
			case gt == "Boolean":
				c.w("\t\t%s = *freeze\n", v)
			case gt == "any":
				c.w("\t\t%s = any(*freeze)\n", v)
			default:
				c.errorf(e.M.File, e.M.Node, "method %s: clone(freeze:) passes a Boolean, so the parameter freeze must be `bool?` or untyped, not %s (`#: (untyped, ?freeze: untyped) -> void`; decision 554)", e.M.Name, gt)
			}
			c.w("\t}\n")
			def = v
		}
		args = append(args, def)
	}
	c.w("\t%s%s(%s)\n", freeFuncName(e.M), c.forwardTypeArgs(*e, cls), strings.Join(args, ", "))
}

// emitClone is Object#clone for a struct class whose own initialize_clone or initialize_dup makes _Dup the wrong copy:
// a shallow copy, then initialize_clone (else initialize_copy), never initialize_dup (decision 554).
func (c *Compiler) emitClone(cls *Class) {
	user := func(n string) *entry {
		if e := cls.lookup(n); e != nil && e.M.File != nil && !e.M.File.isPrelude() {
			return e
		}
		return nil
	}
	if cls.byValue || (user("initialize_clone") == nil && user("initialize_dup") == nil) {
		return
	}
	c.w("func (self *%s) _Clone(freeze *Boolean) any {\n\tdup := *self\n", cls.Name)
	if c.objFreeze() {
		c.w("\tdup.%s = false // the frozen state is applied after the hook\n", frozenField)
	}
	if e := user("initialize_clone"); e != nil {
		c.emitHookCall(cls, e, true)
	} else if e := user("initialize_copy"); e != nil {
		c.emitHookCall(cls, e, false)
	}
	c.w("\t_ = freeze\n\treturn &dup\n}\n\n")
}

// ivarOrder approximates MRI's (first assignment) with initialize's write order, super splicing in the parent's.
func (c *Compiler) ivarOrder(cls *Class) []*Ivar {
	var out []*Ivar
	seen := map[string]bool{} // by name: a subclass's and an ancestor's @x are one Ruby ivar
	add := func(iv *Ivar) {
		if iv != nil && !seen[iv.Name] {
			seen[iv.Name] = true
			out = append(out, iv)
		}
	}
	var fromInit func(k *Class)
	fromInit = func(k *Class) {
		if k == nil || k.universal {
			return
		}
		e := k.lookup("initialize")
		if e == nil || e.M.Node == nil {
			return
		}
		var walk func(n parser.Node)
		walk = func(n parser.Node) {
			if n == nil {
				return
			}
			for _, ch := range n.CompactChildNodes() {
				walk(ch)
			}
			switch n := n.(type) {
			case *parser.InstanceVariableWriteNode:
				add(c.findIvar(cls, n.Name))
			case *parser.InstanceVariableOrWriteNode:
				add(c.findIvar(cls, n.Name))
			case *parser.SuperNode, *parser.ForwardingSuperNode:
				fromInit(e.Owner.Super)
			}
		}
		walk(e.M.Node.Body)
	}
	fromInit(cls)
	chain := cls.structChain()
	for i := len(chain) - 1; i >= 0; i-- {
		for _, iv := range chain[i].IvarList {
			add(iv)
		}
	}
	for _, mod := range ivarModules(cls) { // decision 147's, in each includer's struct
		for _, iv := range mod.IvarList {
			add(iv)
		}
	}
	return out
}
