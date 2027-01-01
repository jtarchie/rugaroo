package compiler

import (
	"cmp"
	"github.com/rugaroo-ruby/go-ruby-prism/parser"
	"math"
	"slices"
)

// buildMetas gives every struct class, and every class or module with
// `def self.` methods, a metaclass: a struct class whose methods are the
// class methods, whose superclass is the parent's metaclass (so class
// methods inherit and dispatch virtually), and whose single instance is the
// class object.
func (c *Compiler) buildMetas() {
	for _, cls := range append([]*Class(nil), c.classList...) {
		if (cls.RubyName == "BasicObject" || cls.RubyName == "Kernel") && len(cls.singletonDefs) > 0 {
			if d := cls.singletonDefs[0]; cls.RubyName != "Kernel" || !c.gemFile(d.file) {
				c.errorf(d.file, d.node, "class methods on %s are not supported", cls.RubyName)
			}
			c.gemKernelDefs(cls)
		}
		if cls.metaOf == nil {
			c.metaFor(cls)
		}
	}
	// `extend M` is `include M` on the class object; resolved once every
	// class object exists, since its type args may name them.
	c.linkExtends()
}

// gemKernelDefs drops the class methods a gem gives Kernel. One that is also an instance method (`module_function :ap`,
// amazing_print) is called as that, `Kernel.ap(x)` included; calling another raises NoMethodError (decision 665).
func (c *Compiler) gemKernelDefs(kernel *Class) {
	for _, d := range kernel.singletonDefs {
		if m := kernel.Methods[d.node.Name]; m != nil && m.Node == d.node {
			m.gemKernelFn = true
			continue
		}
		c.warn(d.file, d.node, "class method Kernel.%s is skipped: calling it raises NoMethodError", d.node.Name)
	}
	kernel.singletonDefs = nil
}

func (c *Compiler) metaFor(cls *Class) *Class {
	if cls.meta != nil {
		return cls.meta
	}
	if cls.template != nil { // instances share the template's class object (decision 308)
		cls.meta = c.metaFor(cls.template)
		return cls.meta
	}
	if len(cls.TypeParams) > 0 && len(cls.singletonDefs) > 0 && cls.GoType == "" && !c.gemFile(cls.File) { // a gem's class methods see its type params as untyped (decision 312)
		c.errorf(cls.singletonDefs[0].file, cls.singletonDefs[0].node, "class methods on generic class %s are not supported", cls.RubyName)
	}
	// A class object is a Class (a module's, a Module); a subclass's class
	// object inherits from its superclass's, so class methods inherit.
	var sup *Class
	switch {
	case cls.IsModule:
		sup = c.classes["Module"]
	case cls.Super != nil && !cls.Super.universal:
		sup = c.metaFor(cls.Super)
	default:
		sup = c.classes["Class"]
	}
	m := &Class{Name: cls.metaName(), RubyName: cls.RubyName, Methods: map[string]*Method{}, Ivars: map[string]*Ivar{},
		srcPos: srcPos{cls.File, cls.Line}, Super: sup, metaOf: cls, Display: cls.Display}
	cls.meta = m
	sup.Subclasses = append(sup.Subclasses, m)
	c.classList = append(c.classList, m)
	c.applySingletonDefs(cls, m)
	synth := []string{"name", "to_s", "inspect"}
	if cls.isStruct() && !cls.universal && m.Methods["new"] == nil {
		synth = append(synth, "new")
	}
	for _, name := range synth {
		if m.Methods[name] != nil || inheritsUserDef(sup, name) {
			continue
		}
		sm := &Method{Name: name, GoName: goMethodName(name), Owner: m, Kind: kindSynth, srcPos: srcPos{cls.File, cls.Line}, Private: name == "new" && cls.privateNew}
		m.Methods[name] = sm
		m.MethodList = append(m.MethodList, sm)
	}
	return m
}

// singletonOrder is the order defs were made in, by index: a gem's source as written, then what boot saw its load make,
// then the program's own, which reopens the class after requiring the gem.
func (c *Compiler) singletonOrder(defs []singletonDef) []int {
	order := make([]int, len(defs))
	rank := make([]int, len(defs))
	for i, d := range defs {
		order[i], rank[i] = i, d.booted
		if d.booted == 0 && !d.file.isPrelude() && !c.gemFile(d.file) {
			rank[i] = math.MaxInt
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(rank[a], rank[b]) })
	return order
}

// applySingletonDefs gives cls's metaclass m its class methods, then the attrs and aliases of its `class << self` bodies.
func (c *Compiler) applySingletonDefs(cls, m *Class) {
	applied := make([]bool, len(cls.singletonMisc))
	for _, i := range c.singletonOrder(cls.singletonDefs) {
		d := cls.singletonDefs[i]
		for j, a := range cls.singletonMisc { // an alias keeps the method there was: before a def below it redefines the old name
			if nn, on, ok := singletonAliasNames(a.node); ok && d.booted == 0 && !applied[j] && a.after <= i && on == d.node.Name {
				applied[j] = true
				c.addSingletonAlias(m, a, nn, on)
			}
		}
		c.addDef(d.file, m, d.node, d.private, d.scope)
	}
	var ofSynth []singletonMisc // `alias_method :[], :new`: after the synthesized new it names (decision 253)
	for i, d := range cls.singletonMisc {
		if applied[i] {
			continue
		}
		if d.vis != nil {
			if own := m.Methods[d.vis.name]; own != nil {
				own.setVisibility(d.vis.kind)
			} else {
				c.pendingVis = append(c.pendingVis, pendingVisibility{f: d.file, cls: m, name: d.vis.name, kind: d.vis.kind})
			}
			continue
		}
		switch n := d.node.(type) {
		case *parser.AliasMethodNode:
			if nn, on, ok := singletonAliasNames(n); ok {
				c.addSingletonAlias(m, d, nn, on)
				continue
			}
			c.addAlias(d.file, m, n, n.NewName, n.OldName)
		case *parser.CallNode:
			if args := callArgs(n); n.Name == "alias_method" {
				if len(args) != 2 {
					c.errorf(d.file, n, "alias_method takes a new and an old name")
				}
				if sym, ok := args[1].(*parser.SymbolNode); ok && sym.Unescaped.Value == "new" && m.Methods["new"] == nil {
					ofSynth = append(ofSynth, d)
					continue
				}
				c.addAlias(d.file, m, n, args[0], args[1])
			} else {
				c.addAttrs(d.file, m, n, args, d.private, d.scope)
			}
		}
	}
	for _, d := range ofSynth { // applied by link once the synthesized new exists (applyAliasNews)
		c.aliasNews = append(c.aliasNews, aliasNewReq{d: d, m: m})
	}
}

// inheritsUserDef: a user-defined class-level name/to_s/inspect wins over a subclass's generated one.
func inheritsUserDef(m *Class, name string) bool {
	for ; m != nil && m.metaOf != nil; m = m.Super {
		if d := m.Methods[name]; d != nil && d.Kind != kindSynth {
			return true
		}
	}
	return false
}

// resolveSynth fills in a metaclass's generated methods. `new` takes the
// described class's initialize params and returns the hierarchy's root
// type, so that every metaclass in a hierarchy shares one Go signature and
// `singleton(Base)` can hold any subclass whose initialize matches.
func (c *Compiler) resolveSynth(m *Method) {
	cls := m.Owner.metaOf
	if m.Name != "new" {
		m.Ret = TClass{C: c.classes["String"]}
		return
	}
	m.Ret = TClass{C: cls.root()}
	init := cls.lookup("initialize")
	if init == nil {
		return
	}
	c.resolveMethod(init.M)
	env := composeEnv(init.Env, nil)
	env["Self"] = TClass{C: cls}
	for _, p := range init.M.Params {
		m.Params = append(m.Params, Param{Name: p.Name, Type: subst(p.Type, env), Default: p.Default, Rest: p.Rest, Keyword: p.Keyword, KwRest: p.KwRest, Post: p.Post, Want: subst(p.Want, env), Pending: p.Pending})
	}
	m.Block = init.M.Block // the block, its escaped self resolved during discoverIvars (decision 164)
}

// isSynthNew reports whether e is a metaclass's generated `new`.
func isSynthNew(e *entry) bool { return e != nil && e.M.Kind == kindSynth && e.M.Name == "new" }

// classVar is the Go variable holding a class object.
func classVar(cls *Class) string {
	if cls.template != nil {
		cls = cls.template
	}
	return cls.Name + "_class"
}

// descendantDefines reports whether a subclass of c defines a public name
// (or a private one, with private).
func (c *Class) descendantDefines(name string, private bool) bool {
	for _, sub := range c.Subclasses {
		if sub.metaOf != nil && c.metaOf == nil {
			continue
		}
		if m := sub.Methods[name]; m != nil && (private || !m.Private) {
			return true
		}
		for _, inc := range sub.Includes { // a module the subclass includes overrides it too (rubocop-ast's BuilderExtensions#n over Parser::Builders::Default's private n; decision 444)
			if inc.Mod == nil || inc.Mod.universal {
				continue
			}
			if e := inc.Mod.lookup(name); e != nil && e.M.Owner != nil && !e.M.Owner.universal && (private || !e.M.Private) {
				return true
			}
		}
		if sub.descendantDefines(name, private) {
			return true
		}
	}
	return false
}

// descendantCall is a call of a method cls does not define and its subclasses do (a template method: parser's
// `Base#initialize` calling `version`): found at run time, and typed as what one of them answers.
func (f *fctx) descendantCall(n parser.Node, cls *Class, recv expr, name string, args []parser.Node) expr {
	e := f.genDynCall(n, recv, name, args)
	if rt := f.descendantRet(cls, name); rt != nil && isAny(e.typ) {
		return withNode(f.coerce(n, e, rt), rt)
	}
	return e
}

// descendantRet is what a call of name on a cls value answers when cls does not define it and its subclasses do: the
// join of every definition a descendant has, its own or an included module's. nil when one of them is untyped or not
// known yet, when they do not join, or when a descendant could answer through method_missing.
func (f *fctx) descendantRet(cls *Class, name string) Type {
	if !f.lenient() || !cls.isStruct() || cls.RubyName == "Module" || cls.RubyName == "Class" {
		return nil
	}
	var out Type
	ok := true
	add := func(m *Method) {
		if m.File == nil || m.File.isPrelude() {
			return
		}
		err := catchCompileError(func() { f.c.resolveMethod(m); f.c.inferRet(m) })
		if err != nil || m.Ret == nil || holdsAny(m.Ret) || isVoid(m.Ret) || mentionsVar(m.Ret) {
			ok = false
			return
		}
		if out == nil {
			out = m.Ret
		} else if j, joined := join(out, m.Ret); joined && !holdsAny(j) {
			out = j
		} else {
			ok = false
		}
	}
	var walk func(k *Class)
	walk = func(k *Class) {
		for _, sub := range k.Subclasses {
			if sub.metaOf != nil && k.metaOf == nil {
				continue
			}
			if mm := sub.Methods["method_missing"]; mm != nil {
				ok = false
			}
			if m := sub.Methods[name]; m != nil {
				add(m)
			}
			for _, inc := range sub.Includes {
				if inc.Mod == nil || inc.Mod.universal {
					continue
				}
				if e := inc.Mod.lookup(name); e != nil && e.M.Owner != nil && !e.M.Owner.universal {
					add(e.M)
				}
			}
			walk(sub)
		}
	}
	walk(cls)
	if !ok {
		return nil
	}
	return out
}

// singletonAliasNames is a `class << self` body's `alias new old` or `alias_method :new, :old`.
func singletonAliasNames(n parser.Node) (newName, oldName string, ok bool) {
	var a, b parser.Node
	switch n := n.(type) {
	case *parser.AliasMethodNode:
		a, b = n.NewName, n.OldName
	case *parser.CallNode:
		args := callArgs(n)
		if n.Name != "alias_method" || len(args) != 2 {
			return "", "", false
		}
		a, b = args[0], args[1]
	default:
		return "", "", false
	}
	newName, ok = symbolName(a)
	oldName, ok2 := symbolName(b)
	return newName, oldName, ok && ok2
}

// addSingletonAlias aliases the class method m has now, an ancestor's (linkAliases), or Class#new (aliasClassNew).
func (c *Compiler) addSingletonAlias(m *Class, d singletonMisc, newName, oldName string) {
	if oldName == "new" && m.Methods["new"] == nil && !inheritsUserDef(m.Super, "new") {
		c.aliasNews = append(c.aliasNews, aliasNewReq{d: d, m: m, name: newName})
		return
	}
	c.addAliasNamed(d.file, m, d.node, newName, oldName)
}
