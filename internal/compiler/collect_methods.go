package compiler

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// addAlias is `alias new old` / `alias_method :new, :old`: a copy of the
// method as it stands now, so redefining old later leaves new alone (as MRI).
func (c *Compiler) addAlias(f *File, cls *Class, n parser.Node, newName, oldName parser.Node) {
	name := func(x parser.Node) string {
		switch x := x.(type) {
		case *parser.SymbolNode:
			return x.Unescaped.Value
		case *parser.StringNode:
			return x.Unescaped.Value
		}
		c.errorf(f, x, "alias names must be literal symbols")
		return ""
	}
	c.addAliasNamed(f, cls, n, name(newName), name(oldName))
}

// addAliasNamed is addAlias of names already read: a literal's, or one boot's alias_method made (decision 330).
func (c *Compiler) addAliasNamed(f *File, cls *Class, n parser.Node, nn, on string) {
	old := cls.Methods[on]
	if old == nil { // an ancestor's, perhaps: supers resolve in link (linkAliases)
		c.inheritedAliases = append(c.inheritedAliases, pendingAlias{f: f, cls: cls, n: n, newName: nn, oldName: on})
		return
	}
	c.copyAlias(cls, old, nn)
}

// pendingAlias is an alias of a method cls does not define above it.
type pendingAlias struct {
	f                *File
	cls              *Class
	n                parser.Node
	newName, oldName string
}

// linkAliases copies each inherited alias's target into its class, as MRI's
// alias copies the method found from the superclass at that point: a later
// override of the old name leaves the alias on the ancestor's body.
func (c *Compiler) linkAliases(ctx context.Context) {
	for _, a := range c.inheritedAliases {
		if a.cls.isTemplate() { // each instance has its own copy (decision 309)
			continue
		}
		var e *entry
		if a.cls.Super != nil {
			e = a.cls.Super.lookup(a.oldName)
		}
		for i := len(a.cls.Includes) - 1; e == nil && i >= 0; i-- {
			if mod := a.cls.Includes[i].Mod; mod != nil {
				e = mod.lookup(a.oldName)
			}
		}
		if own := a.cls.Methods[a.oldName]; e == nil && own != nil && c.gemFile(a.f) {
			// made by a string eval boot ran before the alias (Sequel's `alias fetch with_sql`), collected after it
			e = &entry{M: own, Owner: a.cls, Env: map[string]Type{}, Entry: a.cls}
		}
		if e == nil && a.oldName == "respond_to?" && c.gemFile(a.f) { // an intrinsic with no Method (genRespondTo): forward the call
			c.addForwarder(ctx, a, "(symbol, include_private = false) = respond_to?(symbol, include_private)")
			continue
		}
		if e == nil {
			c.errorf(a.f, a.n, "undefined method '%s' for class '%s'", a.oldName, a.cls.RubyName)
		}
		// a Hash subclass's alias of a Hash method stays Hash's (a free func on the embedded Hash, decision 165), under the new name
		fromHash := a.cls.hashBase && e.Owner == a.cls.Super && !e.Owner.hashBase && e.M.Node != nil && (e.M.Kind == kindDef || e.M.Kind == kindPrimitive)
		if !fromHash && (len(e.Owner.TypeParams) > 0 || e.M.Node == nil || e.M.Kind != kindDef || containsSuper(e.M.Node.Body)) {
			if c.gemFile(a.f) { // a forwarder instead of a copy
				c.aliasForwarder(ctx, a, e)
				continue
			}
			c.errorf(a.f, a.n, "alias of %s#%s: rugaroo copies an inherited method only when it is a plain def without super from a non-generic class", e.Owner.RubyName, a.oldName)
		}
		m := c.copyAlias(a.cls, e.M, a.newName)
		if !fromHash {
			m.Owner = a.cls
		}
	}
	if len(c.inheritedAliases) > 0 {
		for _, cls := range c.classList {
			cls.msetCache, cls.msetIndex = nil, nil
		}
	}
}

// aliasForwarder defines a gem's alias of an inherited method it cannot copy as a def calling the old name. A
// fixed-arity old method keeps its arity and signature, so `alias_method :eql?, :==` of Comparable#== is an
// eql?(other) a value-keyed Hash finds, not an eql?(*args) (parser's Source::Range as a key).
func (c *Compiler) aliasForwarder(ctx context.Context, a pendingAlias, e *entry) {
	fwd, params, sig := "*args", "*args", ""
	if n := fixedArity(e.M.Node); n >= 0 && e.M.Block == nil {
		ps := make([]string, n)
		for i := range ps {
			ps[i] = "a" + strconv.Itoa(i)
		}
		fwd, params = strings.Join(ps, ", "), strings.Join(ps, ", ")
		if !strings.Contains(e.M.sigText, "self") {
			sig = e.M.sigText // Object's eql? slot is `(untyped) -> bool`
		}
	} else if e.M.Block != nil {
		fwd, params = "*args, &blk", "*args, &blk"
	}
	call := a.oldName + "(" + fwd + ")"
	if !isIdentMethod(a.oldName) {
		call = "self.send(:" + strconv.Quote(a.oldName) + ", " + fwd + ")"
	}
	above := redefined(a.cls, a.oldName)
	if above { // ast's `alias original_dup dup` over its own `def dup = self`: the inherited one, as MRI's alias keeps it
		call = "super(" + fwd + ")"
	}
	c.addForwarderSig(ctx, a, sig, "("+params+") = "+call)
	if m := a.cls.Methods[a.newName]; above && m != nil {
		m.superOf = a.oldName
	}
}

// redefined reports a def of name in cls or below it.
func redefined(cls *Class, name string) bool {
	return cls.Methods[name] != nil || slices.ContainsFunc(cls.Subclasses, func(k *Class) bool { return redefined(k, name) })
}

// addForwarderSig is addForwarder with a `#: sig` annotation above the def; none when sig is empty.
func (c *Compiler) addForwarderSig(ctx context.Context, a pendingAlias, sig, rest string) {
	if sig == "" {
		c.addForwarder(ctx, a, rest)
		return
	}
	src := "#: " + sig + "\ndef " + a.newName + rest + "\n"
	sf, def := c.synthDef(ctx, a.f, a.n, "alias "+a.newName, src, synthOpt{Origin: originSource, Pad: max(a.f.line(a.n.GetLocation().StartOffset)-2, 0)})
	c.addDef(sf, a.cls, def, false, nil)
}

// addForwarder defines the alias's new name as `def new<rest>`, on the alias's own line.
func (c *Compiler) addForwarder(ctx context.Context, a pendingAlias, rest string) {
	if head, body, ok := strings.Cut(rest, " = "); ok && setterName(a.newName) { // Ruby refuses an endless setter
		rest = head + "; " + body + "; end"
	}
	src := "def " + a.newName + rest + "\n"
	sf, def := c.synthDef(ctx, a.f, a.n, "alias "+a.newName, src, synthOpt{Origin: originSource, Pad: max(a.f.line(a.n.GetLocation().StartOffset)-1, 0)})
	c.addDef(sf, a.cls, def, false, nil)
}

// setterName reports `x=` or `[]=`, not a comparison (`==`, `<=`, `!=`).
func setterName(name string) bool {
	base, ok := strings.CutSuffix(name, "=")
	return ok && (base == "[]" || isIdentMethod(base))
}

func (c *Compiler) copyAlias(cls *Class, old *Method, nn string) *Method {
	m := *old
	m.Name, m.GoName = nn, methodGoName(cls.File, nn)
	if m.aliasOf == "" {
		m.aliasOf = old.Name
	}
	if prev := cls.Methods[nn]; prev != nil {
		cls.MethodList = deleteMethod(cls.MethodList, prev)
	}
	cls.MethodList = append(cls.MethodList, &m)
	cls.Methods[nn] = &m
	return &m
}

func (c *Compiler) addMethod(f *File, cls *Class, n *parser.DefNode, private bool, scope []*Class) {
	if r, ok := n.Receiver.(*parser.ConstantReadNode); ok && cls != nil && !f.isPrelude() && c.consts[qualify(scope, r.Name)] != nil {
		c.addConstSingletonDef(f, n, r, scope)
		return
	}
	if r, ok := n.Receiver.(*parser.ClassVariableReadNode); ok && cls != nil && !f.isPrelude() && cls.cvars[r.Name] != nil {
		c.addObjectSingletonDef(f, n, cls.cvars[r.Name], r.Name, "Cv_"+strings.TrimPrefix(r.Name, "@@"), scope)
		return
	}
	if n.Receiver != nil && !f.isPrelude() {
		if _, self := n.Receiver.(*parser.SelfNode); !self {
			if target, _ := c.lookupConst(f, n.Receiver, scope); target != nil { // `def BasePrimitive.bit_aligned`: that class's method
				target.singletonDefs = append(target.singletonDefs, singletonDef{node: n, private: private, scope: scope, file: f})
				return
			}
		}
	}
	if n.Receiver != nil {
		if _, ok := n.Receiver.(*parser.SelfNode); !ok || cls == nil {
			c.errorf(f, n, "singleton methods are only supported as `def self.x` in a class or module body")
		}
		cls.singletonDefs = append(cls.singletonDefs, singletonDef{node: n, private: private, scope: scope, file: f})
		return
	}
	c.addDef(f, cls, n, private, scope)
}

// defAnnotations applies a prelude def's `# @dynamic`, `# @binary` and `# @self` lines.
func (c *Compiler) defAnnotations(f *File, cls *Class, n *parser.DefNode, m *Method, line int) {
	ann := f.annotations(line)
	if _, ok := ann["dynamic"]; ok {
		if !f.isPrelude() && !f.valueGen {
			c.errorf(f, n, "@dynamic is only allowed in the prelude")
		}
		m.quietDynamic = true
	}
	if b, ok := ann["binary"]; ok {
		if !f.isPrelude() {
			c.errorf(f, n, "@binary is only allowed in the prelude")
		}
		m.binary = 1
		if slices.Contains(b, "self") {
			m.binary = 2
		}
		m.binBlock = slices.Contains(b, "block")
	}
	if st := ann["self"]; len(st) > 0 {
		if !f.isPrelude() || cls == nil || cls.GoType == "" {
			c.errorf(f, n, "@self is only allowed on a prelude @go_type class's methods")
		}
		m.selfText = st[0]
		cls.selfDefs = true
	}
}

// inlineSig is a def's `#:` sig; a gem's rbs-inline overloads (prism 2's `each_child_node`: an Enumerator without a block) are none, so the def infers as decision 12's arms of differing blocks do (decision 513).
func (c *Compiler) inlineSig(f *File, line int) (string, bool) {
	if c.gemFile(f) && f.sigLines(line) > 1 {
		return "", false
	}
	sig, ok := f.sigComment(line)
	if !ok || !c.gemFile(f) {
		return sig, ok
	}
	// what is no RBS method type says nothing in a gem: a `#|` arm, an attribute's `#: Module`, zeitwerk's `() -> top ! NameError`
	_, err := rbs.ParseMethodType(sig)
	return sig, err == nil
}

// sigFits reports a gem's signature that names as many parameters as its def takes: zeitwerk's `ls(dir, collapse: true,
// &block)` is `(String) { ... } -> void`, which says nothing of the def (decision 665).
func sigFits(n *parser.DefNode, sig string) bool {
	mt, err := rbs.ParseMethodType(sig)
	if err != nil {
		return false
	}
	pos, keys := 0, 0
	for _, p := range mt.Params {
		switch p.Kind {
		case rbs.ParamRest, rbs.ParamKwRest:
		case rbs.ParamKeyword:
			keys++
		case rbs.ParamPositional:
			pos++
		}
	}
	ps := n.Parameters
	if ps == nil {
		return pos+keys == 0
	}
	return keys == len(ps.Keywords) && pos == len(ps.Requireds)+len(ps.Optionals)+len(ps.Posts)
}

// defInlineSig gives m its `#:` signature; stacked lines on a user def are overloads (decision 580).
func (c *Compiler) defInlineSig(f *File, n *parser.DefNode, m *Method, line int) {
	sig, found := c.inlineSig(f, line)
	if !found {
		return
	}
	if sig == "" {
		c.errorf(f, n, "overloaded signatures (#|) are not supported: write each overload on its own `#:` line")
	}
	if c.gemFile(f) && !sigFits(n, sig) {
		return
	}
	m.sigText, m.declared = sig, true
	if !c.gemFile(f) && f.sigLines(line) > 1 {
		m.sigText = ""
		m.sig, m.arms = c.inlineOverloads(f, n, line)
	}
}

// inlineOverloads is a def's stacked `#:` lines (rbs-inline's overloads) as decision 12's `.rbs` overloads: the
// body compiles once under the merged arms, and each call's result narrows to its arm (decision 580).
func (c *Compiler) inlineOverloads(f *File, n *parser.DefNode, line int) (*rbs.MethodType, []*rbs.MethodType) {
	sd := &rbs.MethodDecl{Name: n.Name}
	for _, text := range f.sigArms(line) {
		mt, err := rbs.ParseMethodType(text)
		if err != nil {
			c.errorf(f, n, "%v", err)
		}
		sd.Overloads = append(sd.Overloads, mt)
	}
	merged := mergeArms(sd)
	if merged == nil {
		c.errorf(f, n, "overloaded `#:` signatures of %s cannot share one Go signature: only positional parameters and the same block in every arm are supported (decision 580)", n.Name)
	}
	if !sigFitsDef(merged, n.Parameters) {
		c.errorf(f, n, "overloaded `#:` signatures of %s, merged as `%s`, do not fit its parameters", n.Name, merged)
	}
	return merged, sd.Overloads
}

func (c *Compiler) addDef(f *File, cls *Class, n *parser.DefNode, private bool, scope []*Class) {
	line := f.line(n.Location.StartOffset)
	n = unboundBlockDef(n)
	c.forwardsAsRest(f, n)
	m := &Method{Name: n.Name, GoName: methodGoName(f, n.Name), Owner: cls, Node: n, srcPos: srcPos{f, line}, Private: private || cls != nil && cls.metaOf == nil && rubyPrivate[n.Name], Scope: scope}
	c.defInlineSig(f, n, m, line)
	if m.sig == nil && m.sigText == "" && cls != nil {
		m.sigText = protocolSig(n) // `def respond_to_missing?(name, priv)`: Ruby's protocol fixes its types (decision 182)
	}
	c.defAnnotations(f, cls, n, m, line)
	m.newTail = newTailDef(n)
	if m.sig == nil && m.sigText == "" && !f.isPrelude() {
		// A `.rbs` signature fills a method with no inline `#:` (decision 160);
		// overloads compile once, merged, and each call picks its arm (decision 12).
		sd := c.fittingSig(f, cls, n)
		if sd != nil && len(sd.Overloads) == 1 {
			m.sig = sd.Overloads[0]
			if sd.Advisory {
				c.inferAdvisoryParams(m, n)
				m.advisoryRet = untypedHint(m.sig.Return)
			}
		} else if merged := mergeArms(sd); merged != nil && (!c.gemFile(f) || sigFitsDef(merged, n.Parameters)) {
			m.sig, m.arms = merged, sd.Overloads
		}
	}
	if _, ok := soleStmt(n.Body).(*parser.XStringNode); ok && f.goBodies() {
		m.Kind = kindPrimitive
	}
	if cls == nil {
		m.GoName = goFuncName(n.Name)
		if old := c.topDefs[n.Name]; old != nil { // as Ruby: a later def replaces an earlier one
			c.warnRedefined(f, n, old, c.topDefList)
			c.topDefList = deleteMethod(c.topDefList, old)
		}
		c.topDefs[n.Name] = m
		c.topDefList = append(c.topDefList, m)
		return
	}
	if old := cls.Methods[n.Name]; old != nil && old.File != nil && gemBackends[old.File.Name] && c.gemFile(f) {
		return // the gem's backend patches this method of the gem's, which loads after it (decision 427)
	}
	if old := cls.Methods[n.Name]; old != nil {
		c.warnRedefined(f, n, old, cls.MethodList)
		// reopening: replace
		for i, x := range cls.MethodList {
			if x == old {
				cls.MethodList[i] = m
			}
		}
	} else {
		cls.MethodList = append(cls.MethodList, m)
	}
	cls.Methods[n.Name] = m
	c.addBlocklessTwin(f, cls, n, m)
}

// warnRedefined says that the user's second def of a name replaces the first for calls made before it too, where MRI runs the
// first until then (decision 671). Not when an alias keeps the first: that is a patch around it.
func (c *Compiler) warnRedefined(f *File, n *parser.DefNode, old *Method, methods []*Method) {
	if old.Node == nil || old.File == nil || !c.userFile(f) || !c.userFile(old.File) || old.Node == n ||
		slices.ContainsFunc(methods, func(m *Method) bool { return m != old && m.Node == old.Node }) {
		return
	}
	c.warn(f, n, "%s is also defined at %s: every call runs this definition, even one made before it (decision 671)", n.Name, srcPos{old.File, old.File.shownLine(old.Node.GetLocation().StartOffset)})
}

// addBlocklessTwin gives a gem method that begins `return x unless block_given?` (prime's PseudoPrimeGenerator#each,
// `return self.dup unless block_given?`) a `__name_enum` twin whose body is x: as an iterator, block_given? is true and
// that branch is dead, so a call without a block takes the twin instead (decision 418). Not a to_enum, which decision
// 414 already answers.
func (c *Compiler) addBlocklessTwin(f *File, cls *Class, n *parser.DefNode, m *Method) {
	x := blocklessGuard(n)
	if x == nil || !c.gemFile(f) {
		return
	}
	name := "__" + overloadBase(n.Name) + "_enum"
	if cls.Methods[name] != nil {
		return
	}
	tw := *n
	tw.Name = name
	tw.Body = &parser.StatementsNode{Location: x.GetLocation(), Body: []parser.Node{x}}
	if n.Parameters != nil {
		ps := *n.Parameters
		ps.Block = nil
		tw.Parameters = &ps
	}
	t := &Method{Name: name, GoName: methodGoName(m.File, name), Owner: cls, Node: &tw, srcPos: m.srcPos, Private: m.Private, Scope: m.Scope}
	cls.MethodList = append(cls.MethodList, t)
	cls.Methods[name] = t
	if c.blocklessTwin == nil {
		c.blocklessTwin = map[string]bool{}
	}
	c.blocklessTwin[n.Name] = true
}

// blocklessGuard is x in a def whose first statement is `return x unless block_given?`, x not to_enum/enum_for.
func blocklessGuard(n *parser.DefNode) parser.Node {
	x := blockGuard(n, false)
	if c, ok := x.(*parser.CallNode); ok && (c.Name == "to_enum" || c.Name == "enum_for") {
		return nil
	}
	return x
}

// blockGuard is x in a def whose first statement is `return x unless block_given?`: what a call without a block answers. named: `unless blk` for the def's own &blk is one too.
func blockGuard(n *parser.DefNode, named bool) parser.Node {
	body, ok := n.Body.(*parser.StatementsNode)
	if b, rescues := n.Body.(*parser.BeginNode); rescues { // a def with a rescue or ensure
		body, ok = b.Statements, b.Statements != nil
	}
	if !ok || len(body.Body) < 2 {
		return nil
	}
	u, ok := body.Body[0].(*parser.UnlessNode)
	if i, isIf := body.Body[0].(*parser.IfNode); isIf && i.Subsequent == nil { // `if !block_given?`
		if not, isNot := unparen(i.Predicate).(*parser.CallNode); isNot && not.Name == "!" && not.Receiver != nil {
			u, ok = &parser.UnlessNode{Predicate: unparen(not.Receiver), Statements: i.Statements, Location: i.Location}, true
		}
	}
	if !ok || u.ElseClause != nil {
		return nil
	}
	p, ok := u.Predicate.(*parser.CallNode)
	if given := ok && p.Name == "block_given?" && p.Receiver == nil && p.Arguments == nil; !given && (!named || !readsOwnBlock(n, u.Predicate)) {
		return nil
	}
	r, ok := soleStmt(u.Statements).(*parser.ReturnNode)
	if !ok || r.Arguments == nil || len(r.Arguments.Arguments) != 1 {
		return nil
	}
	return r.Arguments.Arguments[0]
}

// readsOwnBlock reports x being n's own &blk.
func readsOwnBlock(n *parser.DefNode, x parser.Node) bool {
	read, ok := x.(*parser.LocalVariableReadNode)
	if !ok || n.Parameters == nil {
		return false
	}
	b, _ := n.Parameters.Block.(*parser.BlockParameterNode)
	return b != nil && derefName(b.Name, "") == read.Name
}

// attrKind is which of attr_reader / attr_writer / attr_accessor declared an accessor.
type attrKind uint8

const (
	attrReader attrKind = iota
	attrWriter
	attrAccessor
)

// attrKindOf maps a call name; Ruby's `attr :x` is attr_reader.
func attrKindOf(name string) attrKind {
	switch name {
	case "attr", "attr_reader":
		return attrReader
	case "attr_writer":
		return attrWriter
	}
	return attrAccessor
}

func (k attrKind) reads() bool  { return k != attrWriter }
func (k attrKind) writes() bool { return k != attrReader }

func (c *Compiler) addAttrs(f *File, cls *Class, n *parser.CallNode, args []parser.Node, private bool, scope []*Class) {
	line := f.line(n.Location.StartOffset)
	if !cls.isStruct() && !cls.IsModule {
		c.errorf(f, n, "%s on a non-struct class", n.Name)
	}
	kind := attrKindOf(n.Name)
	ty, hasTy := f.trailing[line]
	if lead := f.sigArms(line); len(lead) > 0 && !c.gemFile(f) { // Sorbet's and zruby's `#: T` on the line above, in user code (decision 580)
		if hasTy || len(lead) > 1 {
			c.errorf(f, n, "%s takes one `#:` type, on the line above or trailing it", n.Name)
		}
		ty, hasTy = lead[0], true
	}
	var rt rbs.Type
	if hasTy {
		parsed, err := rbs.ParseType(ty)
		if err != nil {
			c.errorf(f, n, "%s's `#: %s` is not a type: %v", n.Name, ty, err)
		}
		rt = parsed
	}
	for _, a := range c.splatConstSymbols(f, args, scope) {
		sym, ok := a.(*parser.SymbolNode)
		if !ok {
			c.errorf(f, a, "%s argument must be a symbol", n.Name)
		}
		name := sym.Unescaped.Value
		at := rt
		if !hasTy {
			// No inline `#:`: a `.rbs` attribute supplies the type (decision 160).
			if ad := c.sigAttr(cls, name); ad != nil && !f.isPrelude() {
				at = ad.Type
			} else { // the defs it stands for, inferred like any def (decision 172 for gems, 179 for user code)
				c.addModuleAttr(f, cls, n, kind, name, nil, private, scope)
				continue
			}
		}
		if kind.writes() && !kind.reads() && c.gemFile(f) {
			if _, opt := at.(rbs.Optional); !opt { // an attr_writer's ivar holds nil until it is called (SystemCommand's `@sandbox_inheritance = T.let(nil, ...)`)
				at = rbs.Optional{Elem: at}
			}
		}
		cls.ivarDecls = append(cls.ivarDecls, ivarDecl{name: "@" + name, rbs: at, line: line, scope: scope})
		if cls.IsModule {
			c.addModuleAttr(f, cls, n, kind, name, at, private, scope)
			continue
		}
		if kind.reads() {
			m := &Method{Name: name, GoName: methodGoName(f, name), Owner: cls, Kind: kindAttrReader, Attr: "@" + name, srcPos: srcPos{f, line}, Private: private, Scope: scope}
			m.sig = &rbs.MethodType{Return: at}
			cls.Methods[name] = m
			cls.MethodList = append(cls.MethodList, m)
		}
		if kind.writes() {
			m := &Method{Name: name + "=", GoName: methodGoName(f, name+"="), Owner: cls, Kind: kindAttrWriter, Attr: "@" + name, srcPos: srcPos{f, line}, Private: private, Scope: scope}
			m.sig = &rbs.MethodType{Params: []rbs.Param{{Type: at, Name: name}}, Return: rbs.Void{}}
			cls.Methods[name+"="] = m
			cls.MethodList = append(cls.MethodList, m)
		}
	}
}

// addModuleAttr declares a module's attr_* as the defs it stands for (`def x = @x`, `def x=(v) = @x = v`): a
// module's ivars live in its M_Ivars field (decision 147), not a struct an accessor method could be promoted from.
func (c *Compiler) addModuleAttr(f *File, cls *Class, n *parser.CallNode, kind attrKind, name string, at rbs.Type, private bool, scope []*Class) {
	c.addIvarAttr(f, cls, n, kind, name, "@"+name, at, private, scope)
}

// addIvarAttr is addModuleAttr for an ivar iv the attribute is not named for.
func (c *Compiler) addIvarAttr(f *File, cls *Class, n *parser.CallNode, kind attrKind, name, iv string, at rbs.Type, private bool, scope []*Class) {
	loc := n.Location
	def := func(dname string, params *parser.ParametersNode, locals []string, body parser.Node, sig *rbs.MethodType) {
		c.addDef(f, cls, &parser.DefNode{Location: loc, Name: dname, NameLoc: loc, DefKeywordLoc: loc, Parameters: params, Locals: locals,
			Body: &parser.StatementsNode{Location: loc, Body: []parser.Node{body}}}, private, scope)
		if sig != nil {
			m := cls.Methods[dname]
			m.sigText, m.sig = "", sig
		}
	}
	var rsig, wsig *rbs.MethodType // nil: inferred
	if at != nil {
		rsig, wsig = &rbs.MethodType{Return: at}, &rbs.MethodType{Params: []rbs.Param{{Type: at, Name: "v"}}, Return: rbs.Void{}}
	}
	if kind.reads() {
		def(name, nil, nil, &parser.InstanceVariableReadNode{Location: loc, Name: iv}, rsig)
	}
	if kind.writes() {
		// the parameter is named for the attribute: one attr_accessor's writers share a position, and a parameter's
		// inference key is position + name (decision 307)
		params := &parser.ParametersNode{Location: loc, Requireds: []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: name}}}
		write := &parser.InstanceVariableWriteNode{Location: loc, Name: iv, Value: &parser.LocalVariableReadNode{Location: loc, Name: name}}
		def(name+"=", params, []string{name}, write, wsig)
		cls.Methods[name+"="].attrWriter = wsig == nil
	}
}

func (c *Compiler) collectTopDef(f *File, n *parser.DefNode) {
	c.addMethod(f, nil, n, false, nil)
}

// defKeyword is a def's keyword parameter (`a:`, `b: 1`) or its `**opts` (rest).
type defKeyword struct {
	name string
	def  parser.Node // nil: required
	rest bool
}

// defKeywords lists a def's keyword parameters in order, `**opts` last.
func (c *Compiler) defKeywords(m *Method, ps *parser.ParametersNode) []defKeyword {
	if ps == nil {
		return nil
	}
	var out []defKeyword
	for _, k := range ps.Keywords {
		switch k := k.(type) {
		case *parser.RequiredKeywordParameterNode:
			out = append(out, defKeyword{name: k.Name})
		case *parser.OptionalKeywordParameterNode:
			out = append(out, defKeyword{name: k.Name, def: k.Value})
		default:
			c.errorf(m.File, k, "unsupported keyword parameter")
		}
	}
	switch r := ps.KeywordRest.(type) {
	case nil, *parser.ForwardingParameterNode: // `...` is resolveForwarding's
	case *parser.KeywordRestParameterNode:
		name := anonKwrest // `def f(**)`: g(**) reads it
		if r.Name != nil {
			name = *r.Name
		}
		out = append(out, defKeyword{name: name, rest: true})
	default:
		c.errorf(m.File, r, "unsupported keyword rest parameter")
	}
	return out
}

// defParams reads a def's parameter list: positional names, their literal
// defaults, the rest parameter, and the &block parameter's name.
func (c *Compiler) defParams(m *Method, ps *parser.ParametersNode) (names []string, defaults []parser.Node, rest string) {
	if ps == nil {
		return nil, nil, ""
	}
	for _, p := range ps.Requireds {
		rp, ok := p.(*parser.RequiredParameterNode)
		if !ok {
			c.errorf(m.File, p, "unsupported parameter form")
		}
		names = append(names, rp.Name)
		defaults = append(defaults, nil)
	}
	for _, p := range ps.Optionals {
		op, ok := p.(*parser.OptionalParameterNode)
		if !ok {
			c.errorf(m.File, p, "unsupported parameter form")
		}
		names = append(names, op.Name)
		defaults = append(defaults, op.Value)
	}
	if ps.Rest != nil {
		rp, ok := ps.Rest.(*parser.RestParameterNode)
		if !ok {
			c.errorf(m.File, ps.Rest, "unsupported rest parameter")
		}
		rest = anonRest // `def f(*)`: g(*) reads it
		if rp.Name != nil {
			rest = *rp.Name
		}
	}
	for _, p := range ps.Posts {
		rp, ok := p.(*parser.RequiredParameterNode)
		if !ok {
			c.errorf(m.File, p, "unsupported parameter form")
		}
		names = append(names, rp.Name)
		defaults = append(defaults, nil)
	}
	if ps.Block != nil {
		if m.Block == nil && m.sigText == "" && !m.File.isPrelude() { // unannotated: an untyped block, any arguments, optional (decision 183)
			m.Block = &BlockSig{Params: []Type{TAny{}}, Rest: true, Ret: TAny{}, Optional: true, Untyped: true, Src: blockSrcAt(m.File, ps.Block.GetLocation().StartOffset)}
		}
		if m.Block == nil {
			c.errorf(m.File, ps, "a &block parameter needs a block in the signature (`#: () { (T) -> U } -> R`)")
		}
		m.BlockParam = anonBlock // `def f(&)`: g(&) forwards it
		if amperParam(ps).Name != nil {
			m.BlockParam = *amperParam(ps).Name
		}
	}
	return distinctForSuper(m, names), defaults, rest
}

// distinctForSuper names a repeated `_` parameter apart where a bare `super` passes each one's own value (httpx's `def
// initialize(_, _, options)`): by name, the parent would get the first one's twice (decision 672).
func distinctForSuper(m *Method, names []string) []string {
	if m.Node == nil || m.Node.Body == nil {
		return names
	}
	var zsuper, asked bool
	for i, name := range names {
		if !strings.HasPrefix(name, "_") || !slices.Contains(names[:i], name) {
			continue
		}
		if !asked {
			zsuper, asked = zsuperIn(m.Node.Body) != nil, true
		}
		if zsuper {
			names[i] = name + "_again" + strconv.Itoa(i)
		}
	}
	return names
}

// addConstSingletonDef is `X = K.new(...)` then `def X.m`: X's singleton class becomes a hidden subclass of K holding
// m, and X is built from it (ponytail: X.class names the subclass; give it K's name if a program prints it).
func (c *Compiler) addConstSingletonDef(f *File, n *parser.DefNode, r *parser.ConstantReadNode, scope []*Class) {
	c.addObjectSingletonDef(f, n, c.consts[qualify(scope, r.Name)], r.Name, r.Name, scope)
}

// addObjectSingletonDef is addConstSingletonDef for the object k holds, a constant's or a class variable's (`def
// @@eats_errors.puts(*) end`), written name in the source; prefix names the hidden class.
func (c *Compiler) addObjectSingletonDef(f *File, n *parser.DefNode, k *Const, name, prefix string, scope []*Class) {
	call, ok := k.Value.(*parser.CallNode)
	if !ok || call.Receiver == nil {
		c.errorf(f, n, "def %s.%s: rugaroo gives a singleton method only to a constant or class variable built by `Klass.new(...)` or `Klass[...]`", name, n.Name)
	}
	subName := prefix + "__Singleton"
	sub := c.classes[qualify(scope, subName)]
	if sub == nil {
		sub = c.declareClass(f, qualify(scope, subName), f.line(n.Location.StartOffset), false)
		sub.superRef = &constRef{node: call.Receiver, scope: k.Scope, file: k.File}
		sub.constSingleton = true
		built := *call
		built.Receiver = &parser.ConstantReadNode{Name: subName, Location: call.Receiver.GetLocation()}
		k.Value = &built
	}
	d := *n
	d.Receiver = nil
	c.addDef(f, sub, &d, false, scope)
}

// isIdentMethod reports a method name callable as written (`to_a`, `empty?`), not an operator (`==`, `[]`).
func isIdentMethod(name string) bool {
	for i, r := range name {
		ok := r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) && i > 0 || (r == '?' || r == '!') && i == len(name)-1
		if !ok {
			return false
		}
	}
	return name != ""
}

// singletonAlias is `singleton_class.alias_method(:a, :b)` or `singleton_class.send(:alias_method, :a, :b)` in a class
// body, as the `alias_method :a, :b` of a `class << self` body, and the same for the attr family (liquid's
// `singleton_class.send(:attr_accessor, :cache_classes)`, decision 331); nil for anything else.
func singletonAlias(n *parser.CallNode) *parser.CallNode {
	r, ok := n.Receiver.(*parser.CallNode)
	if !ok || r.Name != "singleton_class" || r.Receiver != nil && !isSelf(r.Receiver) || r.Arguments != nil {
		return nil
	}
	args := callArgs(n)
	name := n.Name
	if (name == "send" || name == "__send__") && len(args) > 1 {
		sym, ok := args[0].(*parser.SymbolNode)
		if !ok {
			return nil
		}
		name, args = sym.Unescaped.Value, args[1:]
	}
	switch {
	case name == "alias_method" && len(args) == 2:
	case singletonAttrs[name] && len(args) > 0 && allLiteralNames(args):
	default:
		return nil
	}
	return &parser.CallNode{Location: n.Location, Name: name, Arguments: &parser.ArgumentsNode{Location: n.Location, Arguments: args}}
}

// aliasNewReq is a class's `alias_method :x, :new` waiting for its synthesized new.
type aliasNewReq struct {
	d    singletonMisc
	m    *Class
	name string // of an `alias name new`, or one the class's own `def new` follows; else "" (aliasNew)
}

// applyAliasNews makes each queued alias of a synthesized new (decision 253).
func (c *Compiler) applyAliasNews(ctx context.Context) {
	for len(c.aliasNews) > 0 {
		r := c.aliasNews[0]
		c.aliasNews = c.aliasNews[1:]
		if r.name != "" {
			c.aliasClassNew(ctx, r)
			continue
		}
		c.aliasNew(ctx, r.d, r.m, r.d.node.(*parser.CallNode)) //nolint:forcetypeassert // queued from a CallNode
	}
}

// aliasNew is a class's `alias_method :[], :new` on its synthesized new: a class method forwarding initialize's
// required parameters to new (`Node[value, next]`); an initialize taking any other kind of parameter keeps the plain
// alias (decision 253).
func (c *Compiler) aliasNew(ctx context.Context, d singletonMisc, m *Class, n *parser.CallNode) {
	args := callArgs(n)
	newName, ok := args[0].(*parser.SymbolNode)
	init := m.metaOf.lookup("initialize")
	var names []string
	if ok && init != nil && init.M.Node != nil {
		names = []string{}
		if ps := init.M.Node.Parameters; ps != nil {
			if len(ps.Optionals) > 0 || ps.Rest != nil || len(ps.Posts) > 0 || len(ps.Keywords) > 0 || ps.KeywordRest != nil || ps.Block != nil {
				names = nil
			}
			for _, r := range ps.Requireds {
				rp, isReq := r.(*parser.RequiredParameterNode)
				if !isReq {
					names = nil
					break
				}
				names = append(names, rp.Name)
			}
		}
	}
	if names == nil {
		c.addAlias(d.file, m, n, args[0], args[1])
		return
	}
	list := strings.Join(names, ", ")
	untyped := strings.TrimSuffix(strings.Repeat("untyped, ", len(names)), ", ")
	// untyped: what callers pass goes to initialize as it is, typing its parameters from the calls
	src := "#: (" + untyped + ") -> untyped\ndef " + newName.Unescaped.Value + "(" + list + ") = new(" + list + ")\n"
	sf, err := parseFile(ctx, c.parser, d.file.Name, []byte(src), originSource)
	if err != nil || len(sf.Root.Statements.Body) != 1 {
		c.addAlias(d.file, m, n, args[0], args[1])
		return
	}
	sf.path, sf.pinLine = d.file.path, d.file.line(n.Location.StartOffset)
	c.addDef(sf, m, c.synthDefs(d.file, n, "alias new", sf)[0], false, d.scope)
}

// singletonAttrs are the attr calls singletonAlias takes onto a class's singleton.
var singletonAttrs = map[string]bool{"attr_reader": true, "attr_writer": true, "attr_accessor": true}

// fittingSig is the sig files' declaration of a def, nil when a gem's fits none of its parameters: a stale shipped sig
// (prism 1.9.0's `Source.for: (String) -> Source` for a 3-param def) is inferred, as without one (decision 427).
func (c *Compiler) fittingSig(f *File, cls *Class, n *parser.DefNode) *rbs.MethodDecl {
	sd := c.sigMethod(cls, n.Name)
	if sd != nil && n.Name == "<=>" && c.gemFile(f) && len(sd.Overloads) == 1 && untypedCompare(sd.Overloads[0]) {
		sd = nil // money's `def <=>: (untyped) -> untyped`: says nothing, and would undo what Comparable says it answers (decision 663)
	}
	if sd == nil || !c.gemFile(f) || slices.ContainsFunc(sd.Overloads, func(o *rbs.MethodType) bool { return sigFitsDef(o, n.Parameters) }) {
		return sd
	}
	if c.env.GemWarnings {
		c.warn(f, n, "the signature of %s does not fit its parameters and is ignored", n.Name)
	}
	return nil
}

// untypedCompare reports `(untyped) -> untyped`, a <=> signature no more than the def says.
func untypedCompare(o *rbs.MethodType) bool {
	if _, ok := o.Return.(rbs.Untyped); !ok || len(o.Params) != 1 {
		return false
	}
	_, ok := o.Params[0].Type.(rbs.Untyped)
	return ok
}

// sigFitsDef reports a sig arm the def can bind: as many positional params, a rest on both sides or neither, and each
// keyword one the def names (prism's `lex_compat: (String, ?command_line: String, ...)` is `def lex_compat(source, **options)`).
func sigFitsDef(o *rbs.MethodType, ps *parser.ParametersNode) bool {
	n, rest, kwrest := 0, false, false
	var kws []string
	for _, p := range o.Params {
		switch p.Kind {
		case rbs.ParamPositional:
			n++
		case rbs.ParamRest:
			rest = true
		case rbs.ParamKeyword:
			kws = append(kws, p.Name)
		case rbs.ParamKwRest:
			kwrest = true
		}
	}
	if ps == nil {
		return n == 0 && !rest && len(kws) == 0 && !kwrest
	}
	if _, ok := ps.KeywordRest.(*parser.KeywordRestParameterNode); ok != kwrest || len(kws) != len(ps.Keywords) {
		return false // rack's `BodyProxy#method_missing: (Symbol, *untyped, **untyped)` for a def with no ** (decision 648)
	}
	for _, kw := range kws {
		if !slices.ContainsFunc(ps.Keywords, func(k parser.Node) bool {
			switch k := k.(type) {
			case *parser.RequiredKeywordParameterNode:
				return k.Name == kw
			case *parser.OptionalKeywordParameterNode:
				return k.Name == kw
			}
			return false
		}) {
			return false
		}
	}
	return n == len(ps.Requireds)+len(ps.Optionals)+len(ps.Posts) && rest == (ps.Rest != nil)
}

// splatConstSymbols spreads `*CONST` where CONST, already assigned, is a literal Array of Symbols (`%i[...]`, maybe
// `.freeze`): parser's `attr_accessor(*FLAGS)` (decision 427). Anything else stays as it is.
func (c *Compiler) splatConstSymbols(f *File, args []parser.Node, scope []*Class) []parser.Node {
	var out []parser.Node
	for i, a := range args {
		sp, ok := a.(*parser.SplatNode)
		var syms []parser.Node
		if ok {
			var k *Const
			_ = catchCompileError(func() { _, k = c.lookupConst(f, sp.Expression, scope) })
			if k != nil {
				syms = literalSymbols(k.Value)
			}
		}
		if syms == nil {
			if out != nil {
				out = append(out, a)
			}
			continue
		}
		if out == nil {
			out = append(out, args[:i]...)
		}
		out = append(out, syms...)
	}
	if out == nil {
		return args
	}
	return out
}

// literalSymbols is v's elements when v is an Array literal of Symbols, maybe `.freeze`d; else nil.
func literalSymbols(v parser.Node) []parser.Node {
	if call, ok := v.(*parser.CallNode); ok && call.Name == "freeze" && call.Arguments == nil {
		v = call.Receiver
	}
	arr, ok := v.(*parser.ArrayNode)
	if !ok || len(arr.Elements) == 0 {
		return nil
	}
	for _, e := range arr.Elements {
		if _, isSym := e.(*parser.SymbolNode); !isSym {
			return nil
		}
	}
	return arr.Elements
}

// fixedArity is how many required positional parameters n takes when it takes nothing else; -1 otherwise.
func fixedArity(n *parser.DefNode) int {
	if n == nil {
		return -1
	}
	ps := n.Parameters
	if ps == nil {
		return 0
	}
	if len(ps.Optionals) > 0 || ps.Rest != nil || len(ps.Posts) > 0 || len(ps.Keywords) > 0 || ps.KeywordRest != nil || ps.Block != nil {
		return -1
	}
	for _, r := range ps.Requireds {
		if _, plain := r.(*parser.RequiredParameterNode); !plain {
			return -1
		}
	}
	return len(ps.Requireds)
}

// aliasClassNew is a class's `alias new! new` where new is Class#new, which has no def to copy: a def with initialize's
// own parameters and `#:`, whose super, under the name it aliases, is Class#new (superNew).
func (c *Compiler) aliasClassNew(ctx context.Context, r aliasNewReq) {
	params, call, sig := "*args, &block", "super(*args, &block)", ""
	if init := r.m.metaOf.lookup("initialize"); init == nil || init.M.Node == nil || init.M.Node.Parameters == nil {
		params, call = "", "super()"
	} else if ps := init.M.Node.Parameters; len(ps.Optionals) == 0 && ps.Rest == nil && ps.KeywordRest == nil && requiredKeywords(ps) {
		// ponytail: a default's expression would read initialize's scope, so those take the rest form
		params, call = init.M.File.text(ps.Location), "super"
		if t := init.M.sigText; strings.HasSuffix(t, "-> void") {
			sig = strings.TrimSuffix(t, "void") + r.m.metaOf.RubyName
		}
	}
	c.addForwarderSig(ctx, pendingAlias{f: r.d.file, cls: r.m, n: r.d.node, newName: r.name, oldName: "new"}, sig, "("+params+") = "+call)
	r.m.Methods[r.name].aliasOf = "new"
}

// requiredKeywords reports parameters whose keywords, if any, all lack a default.
func requiredKeywords(ps *parser.ParametersNode) bool {
	return !slices.ContainsFunc(ps.Keywords, func(k parser.Node) bool {
		_, req := k.(*parser.RequiredKeywordParameterNode)
		return !req
	})
}
