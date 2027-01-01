package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// emitIvarList feeds Kernel#inspect; a class adding no ivars inherits its parent's through embedding.
func (c *Compiler) emitIvarList(cls *Class) {
	if len(cls.IvarList) == 0 && len(ownIvarModules(cls)) == 0 {
		return
	}
	self := ast.NewIdent("self")
	var ivs []ast.Expr
	for _, iv := range c.ivarOrder(cls) {
		field := ivarPath(self, iv)
		val := field
		opt := isAny(iv.Type)
		var isNil ast.Expr = ast.NewIdent("false")
		isNilPtr := &ast.BinaryExpr{X: field, Op: token.EQL, Y: ast.NewIdent("nil")}
		switch t := iv.Type.(type) {
		case TStrBuf: // inspect reads the bytes when it runs (S7); a pointer boxed into any would leak the flavor
			val, isNil = goCall("rbStrBufAny", "", field), isNilPtr
		case TOpt:
			val, opt = c.optAny(field, t), true
			if isStrBuf(t.Elem) {
				val = goCall("rbStrBufAny", "", field)
			}
		case TFunc:
			isNil = isNilPtr
		case TVar:
			isNil = &ast.BinaryExpr{X: goCall("rbUnbox", "", goCall("any", "", field)), Op: token.EQL, Y: ast.NewIdent("nil")}
		case TClass:
			if t.C.isStruct() && !t.C.byValue || t.C.mutable() { // an interface or a pointer
				isNil = isNilPtr
			}
		case TUnion: // an any, like untyped
			opt = true
		case TAny, TNil, TTuple, TVoid: // held by value: never a nil pointer of its own
		}
		name := cls.ivarListName(iv)
		if set := ivarIsSet("self", iv); set != "" { // the bit, not the value, says whether it was assigned
			ivs = append(ivs, &ast.CompositeLit{Elts: []ast.Expr{strLit(name), val, goExpr(set), &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: goExpr(set)}}}})
			continue
		}
		ivs = append(ivs, &ast.CompositeLit{Elts: []ast.Expr{strLit(name), val, ast.NewIdent(strconv.FormatBool(opt)), isNil}})
	}
	list := func(elts ...ast.Expr) ast.Expr {
		return &ast.CompositeLit{Type: &ast.ArrayType{Elt: ast.NewIdent("rbIvar")}, Elts: elts}
	}
	// One name's entry comes from a switch, so instance_variable_get does not build the whole list (decision 332).
	if len(ivs) == 0 {
		c.decl(c.funcOf("(self "+c.recvType(cls)+")", "_Ivars", "", "string", "[]rbIvar", retX(ast.NewIdent("nil"))), true, "")
	} else {
		arms := []ast.Stmt{&ast.CaseClause{List: []ast.Expr{strLit("")}, Body: []ast.Stmt{retX(list(ivs...))}}}
		seen := map[string]bool{}
		for i, iv := range c.ivarOrder(cls) {
			if !seen[iv.Name] { // the first, as the loop over the whole list finds
				seen[iv.Name] = true
				arms = append(arms, &ast.CaseClause{List: []ast.Expr{strLit(iv.Name)}, Body: []ast.Stmt{retX(list(ivs[i]))}})
			}
		}
		sw := &ast.SwitchStmt{Tag: ast.NewIdent("name"), Body: &ast.BlockStmt{List: arms}}
		c.decl(c.funcOf("(self "+c.recvType(cls)+")", "_Ivars", "", "name string", "[]rbIvar", sw, retX(ast.NewIdent("nil"))), false, "")
	}
	if cls.byValue { // a Data (a `# @value` class refuses the call at compile time): frozen, so there is nothing to write
		raise := &ast.ExprStmt{X: goCall("rbFrozenErr", "", self)}
		c.decl(c.funcOf("(self "+cls.Name+")", "_IvarSet", "", "string, any", "bool", raise, retX(ast.NewIdent("false"))), false, "")
		c.decl(c.funcOf("(self "+cls.Name+")", "_IvarDel", "", "string", "", raise), false, "")
		return
	}
	// Kernel#instance_variable_set: the closed world knows every ivar's type, so a write converts to it
	var arms []ast.Stmt
	for _, iv := range c.ivarOrder(cls) {
		field := &ast.UnaryExpr{Op: token.AND, X: ivarPath(self, iv)}
		v, name := ast.NewIdent("v"), strLit(cls.ivarListName(iv)) // a member's is one instance_variable_set cannot spell, but Marshal.load does
		o, ok := iv.Type.(TOpt)
		var call ast.Expr
		switch {
		case ok && leafOpt(o):
			call = goCall("rbIvarAssignPtr", "", field, v, name)
		case ok && valOpt(o):
			call = goCall("rbIvarAssignVal", "", field, v, name)
		case ok:
			call = goCall("rbIvarAssignOpt", "["+c.goType(o.Elem)+"]", field, v, name)
		default:
			call = goCall("rbIvarAssign", "", field, v, name)
		}
		body := []ast.Stmt{&ast.ExprStmt{X: call}}
		if field, mask := ivarBit("self", iv); field != "" {
			body = append(body, ivarBitStmt("OrUint64", field, mask))
		}
		arms = append(arms, &ast.CaseClause{List: []ast.Expr{name}, Body: body})
	}
	arms = append(arms, &ast.CaseClause{Body: []ast.Stmt{retX(ast.NewIdent("false"))}})
	sw := &ast.SwitchStmt{Tag: ast.NewIdent("name"), Body: &ast.BlockStmt{List: arms}}
	c.decl(c.funcOf("(self *"+cls.Name+")", "_IvarSet", "", "name string, v any", "bool", sw, retX(ast.NewIdent("true"))), false, "")
	c.emitIvarDel(cls)
}

// emitIvarDel feeds Kernel#remove_instance_variable: the field back to its zero value and its bit cleared.
func (c *Compiler) emitIvarDel(cls *Class) {
	var arms []ast.Stmt
	for _, iv := range c.ivarOrder(cls) {
		if field, mask := ivarBit("self", iv); field != "" && iv.Owner.ivarAsked && !cls.isMember(iv.Name) { // a bit kept for decision 585 alone: no remove_instance_variable reaches it
			arms = append(arms, &ast.CaseClause{List: []ast.Expr{strLit(iv.Name)}, Body: []ast.Stmt{
				&ast.ExprStmt{X: goCall("rbIvarClear", "", &ast.UnaryExpr{Op: token.AND, X: ivarPath(ast.NewIdent("self"), iv)})},
				ivarBitStmt("AndUint64", field, "^uint64("+mask+")"),
			}})
		}
	}
	if len(arms) == 0 {
		return
	}
	arms = append(arms, &notedStmt{Stmt: &ast.CaseClause{}, note: "// an ivar the class lacks: nothing to clear (and gocritic rejects a one-case switch)"})
	c.decl(c.funcOf("(self *"+cls.Name+")", "_IvarDel", "", "name string", "", &ast.SwitchStmt{Tag: ast.NewIdent("name"), Body: &ast.BlockStmt{List: arms}}), false, "")
}

// emitCopy feeds Ractor's deep copy (decision 103): a fresh struct with every ivar copied through rbCopyAs, identity kept through seen; pruned with rbCopyDeep when no Ractor is used.
func (c *Compiler) emitCopy(cls *Class) {
	self, dup, seen := ast.NewIdent("self"), ast.NewIdent("dup"), ast.NewIdent("seen")
	copyIvar := func(to ast.Expr, iv *Ivar) ast.Stmt {
		return &ast.AssignStmt{Lhs: []ast.Expr{ivarPath(to, iv)}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("rbCopyAs", "", ivarPath(self, iv), seen)}}
	}
	if cls.byValue { // a value has no identity to keep: its fields are copied into the copy Go already made
		ivs := c.ivarOrder(cls)
		body := make([]ast.Stmt, 0, len(ivs)+1)
		for _, iv := range ivs {
			body = append(body, copyIvar(self, iv))
		}
		c.decl(c.funcOf("(self "+cls.Name+")", "_Copy", "", "seen map[any]any", "any", append(body, retX(self))...), false, "")
		return
	}
	body := []ast.Stmt{
		ifThen(nil, &ast.BinaryExpr{X: self, Op: token.EQL, Y: ast.NewIdent("nil")}, retX(self)),
		&ast.AssignStmt{Lhs: []ast.Expr{dup}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.StarExpr{X: self}}},
		&ast.AssignStmt{Lhs: []ast.Expr{&ast.IndexExpr{X: seen, Index: self}}, Tok: token.ASSIGN, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: dup}}},
	}
	for _, iv := range c.ivarOrder(cls) {
		body = append(body, copyIvar(dup, iv))
	}
	c.decl(c.funcOf("(self *"+cls.Name+")", "_Copy", "", "seen map[any]any", "any", append(body, retX(&ast.UnaryExpr{Op: token.AND, X: dup}))...), false, "")
}

// emitDup is Object#dup for a struct class: a shallow copy, then the class's own initialize_copy (rbDup).
func (c *Compiler) emitDup(cls *Class) {
	if cls.byValue { // no initialize_copy: markValueClasses refused one
		c.decl(c.funcOf("(self "+cls.Name+")", "_Dup", "", "", "any", retX(ast.NewIdent("self"))), true, "")
		return
	}
	dup := ast.NewIdent("dup")
	recv := cls.Name
	from := ast.Expr(&ast.StarExpr{X: ast.NewIdent("self")})
	if cls.hashBase { // the embedded container is copied too: a struct copy would share its storage, and copy its atomics
		if len(cls.TypeParams) > 0 {
			recv += "[" + strings.Join(cls.TypeParams, ", ") + "]"
		}
		self := ast.NewIdent("self")
		base := embeddedSuper(cls, self)
		own := func(k *Class) []ast.Expr { // what k's struct holds beside the container
			names := make([]string, 0, len(k.IvarList)+1)
			for _, iv := range k.IvarList {
				names = append(names, goFieldName(iv.Name))
			}
			if k.ivarBits {
				names = append(names, ivarSetField)
			}
			if k.family {
				for _, mod := range ownIvarModules(k) {
					names = append(names, ivarsField(mod))
				}
			}
			elts := make([]ast.Expr, 0, len(names))
			for _, n := range names {
				from := ast.Expr(self)
				if k != cls { // a parent's bookkeeping field is hidden by the child's
					from = selX(self, superPath(cls, k))
				}
				elts = append(elts, &ast.KeyValueExpr{Key: ast.NewIdent(n), Value: selX(from, n)})
			}
			return elts
		}
		var held ast.Expr
		switch {
		case cls.family:
			held = containerLit(cls, func(top *Class) ast.Expr {
				if e := top.Super.lookup("dup"); !top.Super.mutable() { // a String copies as a Go value (decision 632)
					return valueCopy(top.Super, base)
				} else if e.Owner != top.Super { // a StringIO or Time has only Object's dup, a copy of its fields
					return &ast.StarExpr{X: base}
				}
				return &ast.StarExpr{X: callOf(goExpr(freeFuncName(top.Super.lookup("dup").M)+c.containerTargs(cls, nil)), base)}
			}, own)
		case cls.Super.hashBase:
			held = &ast.StarExpr{X: rbAsCall("*"+cls.Super.Name, methodCall(base, "_Dup"), cls.Super.RubyName)}
		case c.isDirectMethod(cls.Super.lookup("dup").M): // Time, Random: a Go method, not a free func
			held = &ast.StarExpr{X: methodCall(base, "Dup")}
		default:
			args := make([]Type, len(cls.TypeParams))
			for i, p := range cls.TypeParams {
				args[i] = TVar{Name: p}
			}
			held = &ast.StarExpr{X: callOf(goExpr(freeFuncName(cls.Super.lookup("dup").M)+c.containerTargs(cls, args)), base)}
		}
		elts := append([]ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent(superField(cls.Super)), Value: held}}, own(cls)...)
		from = &ast.CompositeLit{Type: goExpr(recv), Elts: elts}
	}
	body := []ast.Stmt{&ast.AssignStmt{Lhs: []ast.Expr{dup}, Tok: token.DEFINE, Rhs: []ast.Expr{from}}}
	if c.carriesFrozen(cls.root()) && !cls.isSubclassOf(c.classes["Data"]) { // a dup of a frozen object is not frozen; a Data's always is
		body = append(body, &ast.AssignStmt{Lhs: []ast.Expr{selX(dup, frozenField)}, Tok: token.ASSIGN, Rhs: []ast.Expr{ast.NewIdent("false")}})
	}
	if e := cls.lookup("initialize_dup"); e != nil && e.M.File != nil {
		// ponytail: its super reaches Kernel's no-op, not the class's initialize_copy as MRI's Object#initialize_dup would
		body = append(body, c.copyHookCall(cls, e, false)...)
	} else if e := cls.lookup("initialize_copy"); e != nil && e.M.File != nil {
		body = append(body, c.copyHookCall(cls, e, false)...) // private: no forwarder
	}
	c.decl(c.funcOf("(self *"+recv+")", "_Dup", "", "", "any", append(body, retX(&ast.UnaryExpr{Op: token.AND, X: dup}))...), false, "")
}

// valueCopy is base's own copy: of a String, its bytes, whose address carries its frozen state.
func valueCopy(cls *Class, base ast.Expr) ast.Expr {
	if cls.RubyName == "String" {
		return goCall("rbStrClone", "", base)
	}
	return base
}

// emitStrState is a String subclass's frozen state, kept by its own copy of the String's bytes (a literal's count as frozen), and
// its copy, an unfrozen object of its class.
func (c *Compiler) emitStrState(cls *Class) {
	recv := "(self *" + cls.Name + ")"
	held := selX(ast.NewIdent("self"), superField(c.classes["String"])) // a family's topmost class has it
	own := func(name string, freeze string) ast.Expr {
		return goCall(name, "", goCall("string", "", held), ast.NewIdent(freeze))
	}
	c.decl(c.funcOf(recv, "rbFrozen", "", "", "bool", retX(goCall("rbStrOwnFrozen", "", held))), false, "")
	c.decl(c.funcOf(recv, "rbSetFrozen", "", "", "",
		&ast.AssignStmt{Lhs: []ast.Expr{held}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("rbStrClone", "", held)}},
		exprS(own("rbStrFrozen", "true"))), false, "")
	c.decl(c.funcOf(recv, "rbStrGet", "", "", "String", retX(held)), false, "")
	c.decl(c.funcOf(recv, "rbStrSet", "", "s String", "",
		ifThen(nil, goCall("rbStrOwnFrozen", "", held), exprS(goCall("rbFrozenErr", "", id("self")))),
		&ast.AssignStmt{Lhs: []ast.Expr{held}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("rbStrClone", "", id("s"))}}), false, "")
	if cls.family { // emitDup's
		return
	}
	dup := ast.NewIdent("dup")
	c.decl(c.funcOf(recv, "_Dup", "", "", "any", define(xs(dup), &ast.StarExpr{X: ast.NewIdent("self")}),
		&ast.AssignStmt{Lhs: []ast.Expr{selX(dup, superField(cls.Super))}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("rbStrClone", "", held)}},
		retX(addr(dup))), false, "")
}

// emitLitFrozen is what a direct subclass of Range or Regexp does not take from the one it embeds (rbLitFrozen): no
// literal is an instance of it, so it starts unfrozen, and its dup is of its own class.
func (c *Compiler) emitLitFrozen(cls *Class) {
	recv, self := "(self *"+cls.Name+")", ast.NewIdent("self")
	base := selX(self, superField(cls.Super))
	state := selX(base, "fz")
	c.decl(c.funcOf(recv, "rbFrozen", "", "", "bool", retX(&ast.BinaryExpr{X: state, Op: token.EQL, Y: ast.NewIdent("rbFroze")})), false, "")
	c.decl(c.funcOf(recv, "rbSetFrozen", "", "", "", &ast.AssignStmt{Lhs: []ast.Expr{state}, Tok: token.ASSIGN, Rhs: []ast.Expr{ast.NewIdent("rbFroze")}}), false, "")
	held := &ast.StarExpr{X: rbAsCall("*"+cls.Super.Name+anyArgs(len(cls.Super.TypeParams)), methodCall(base, "_Dup"), cls.Super.RubyName)}
	elts := []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent(superField(cls.Super)), Value: held}}
	for _, iv := range cls.IvarList {
		elts = append(elts, &ast.KeyValueExpr{Key: ast.NewIdent(goFieldName(iv.Name)), Value: selX(self, goFieldName(iv.Name))})
	}
	if cls.ivarBits {
		elts = append(elts, &ast.KeyValueExpr{Key: ast.NewIdent(ivarSetField), Value: selX(self, ivarSetField)})
	}
	c.decl(c.funcOf(recv, "_Dup", "", "", "any", retX(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: goExpr(cls.Name), Elts: elts}})), false, "")
}

// copyHookCall is the call of copy hook e on dup, from self. A freeze: keyword takes the clone's freeze argument when withFreeze and it is non-nil, else its own default; any other optional parameter its literal default. def initialize_copy without the source (ruby/spec's def_spec): MRI's ArgumentError, as dup passes it (decision 416).
func (c *Compiler) copyHookCall(cls *Class, e *entry, withFreeze bool) []ast.Stmt {
	if len(e.M.Params) == 0 {
		return []ast.Stmt{panicX(argErrorX(strLit("wrong number of arguments (given 1, expected 0)")))}
	}
	var out []ast.Stmt
	args := []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: ast.NewIdent("dup")}, ast.NewIdent("self")}
	for i, p := range e.M.Params[1:] {
		gt := c.goType(p.Type)
		var def ast.Expr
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
				def = callOf(ast.NewIdent("Ref"), lit)
			}
		}
		if p.Keyword && p.Name == "freeze" && withFreeze {
			v := ast.NewIdent(fmt.Sprintf("fz%d", i))
			freeze := ast.NewIdent("freeze")
			var val ast.Expr
			switch {
			case strings.HasPrefix(gt, "*"):
				val = freeze
			case gt == "Boolean":
				val = &ast.StarExpr{X: freeze}
			case gt == "any":
				val = goCall("any", "", &ast.StarExpr{X: freeze})
			default:
				c.errorf(e.M.File, e.M.Node, "method %s: clone(freeze:) passes a Boolean, so the parameter freeze must be `bool?` or untyped, not %s (`#: (untyped, ?freeze: untyped) -> void`; decision 554)", e.M.Name, gt)
			}
			out = append(out, &ast.DeclStmt{Decl: varDeclOf(v.Name, goExpr(gt), def)},
				ifThen(nil, &ast.BinaryExpr{X: freeze, Op: token.NEQ, Y: ast.NewIdent("nil")}, &ast.AssignStmt{Lhs: []ast.Expr{v}, Tok: token.ASSIGN, Rhs: []ast.Expr{val}}))
			args = append(args, v)
			continue
		}
		args = append(args, def)
	}
	return append(out, &ast.ExprStmt{X: goCall(freeFuncName(e.M), c.forwardTypeArgs(*e, cls), args...)})
}

// emitClone is Object#clone for a struct class whose own initialize_clone or initialize_dup makes _Dup the wrong copy: a shallow copy, then initialize_clone (else initialize_copy), never initialize_dup (decision 554).
func (c *Compiler) emitClone(cls *Class) {
	user := func(n string) *entry {
		if e := cls.lookup(n); e != nil && e.M.File != nil {
			return e
		}
		return nil
	}
	if cls.byValue || (user("initialize_clone") == nil && user("initialize_dup") == nil) {
		return
	}
	dup := ast.NewIdent("dup")
	body := []ast.Stmt{&ast.AssignStmt{Lhs: []ast.Expr{dup}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.StarExpr{X: ast.NewIdent("self")}}}}
	if c.carriesFrozen(cls.root()) {
		body = append(body, &notedStmt{Stmt: &ast.AssignStmt{Lhs: []ast.Expr{selX(dup, frozenField)}, Tok: token.ASSIGN, Rhs: []ast.Expr{ast.NewIdent("false")}}, note: "// the frozen state is applied after the hook"})
	}
	if e := user("initialize_clone"); e != nil {
		body = append(body, c.copyHookCall(cls, e, true)...)
	} else if e := user("initialize_copy"); e != nil {
		body = append(body, c.copyHookCall(cls, e, false)...)
	}
	body = append(body, &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{ast.NewIdent("freeze")}}, retX(&ast.UnaryExpr{Op: token.AND, X: dup}))
	c.decl(c.funcOf("(self *"+cls.Name+")", "_Clone", "", "freeze *Boolean", "any", body...), false, "")
}

// selfWrites gives add the ivars of cls that e's body writes, in the order it runs, those of the methods it calls on self
// and by super among them.
func (c *Compiler) selfWrites(cls *Class, e *entry, walked map[*Method]bool, add func(*Ivar)) {
	if e == nil || e.Owner == nil || e.Owner.universal || walked[e.M] {
		return
	}
	walked[e.M] = true
	if e.M.Node == nil {
		if strings.HasSuffix(e.M.Name, "=") && e.M.Attr != "" {
			add(c.findIvar(cls, e.M.Attr))
		}
		return
	}
	var walk func(n parser.Node)
	walk = func(n parser.Node) {
		if n == nil {
			return
		}
		if mw, ok := n.(*parser.MultiWriteNode); ok { // its value runs before its targets are set
			walk(mw.Value)
		}
		for _, ch := range n.CompactChildNodes() {
			walk(ch)
		}
		switch n := n.(type) {
		case *parser.InstanceVariableAndWriteNode: // sets nothing that was not set before
		case *parser.SuperNode, *parser.ForwardingSuperNode:
			c.selfWrites(cls, cls.nextEntry(e), walked, add)
		case *parser.CallNode:
			if n.Receiver != nil && !isSelf(n.Receiver) {
				return
			}
			if t := cls.lookup(n.Name); t != nil && t.M.File != nil && !t.M.File.isPrelude() {
				c.selfWrites(cls, t, walked, add)
			}
		default:
			if name, write := ivarUse(n); write {
				add(c.findIvar(cls, name))
			}
		}
	}
	walk(e.M.Node.Body)
}

// ivarOrder approximates MRI's (first assignment) with initialize's write order: a super splices in the parent's, and a
// call on self (`setup`, `self.x = 1`) what the class's own method writes. One the run may skip counts as run.
func (c *Compiler) ivarOrder(cls *Class) []*Ivar {
	var out []*Ivar
	seen := map[string]bool{} // by name: a subclass's and an ancestor's @x are one Ruby ivar
	add := func(iv *Ivar) {
		if iv != nil && !seen[iv.Name] {
			seen[iv.Name] = true
			out = append(out, iv)
		}
	}
	c.selfWrites(cls, cls.lookup("initialize"), map[*Method]bool{}, add)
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
