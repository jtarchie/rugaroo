package compiler

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/boot"
)

// A gem's class macro makes a class of its arguments and a literal block (Mustermann's
// `translate(:node) { |a| ... }`, whose body is `Class.new(K) do register(*types); define_method(:translate, &block) end`).
// Called where a class body runs once, it is the class statement it stands for, collected there: the block a def, the
// macro's constants resolved in its own scope (decision 604).

// textEdit replaces the source text of loc.
type textEdit struct {
	loc  parser.Location
	text string
}

// editText is f's text of loc with edits, which do not overlap, applied.
func editText(f *File, loc parser.Location, edits []textEdit) string {
	slices.SortStableFunc(edits, func(a, b textEdit) int { return a.loc.StartOffset - b.loc.StartOffset })
	var b strings.Builder
	at := loc.StartOffset
	for _, e := range edits {
		b.Write(f.Src[at:e.loc.StartOffset])
		b.WriteString(e.text)
		at = e.loc.StartOffset + e.loc.Length
	}
	b.Write(f.Src[at : loc.StartOffset+loc.Length])
	return b.String()
}

// macroCall is one expansion: the def self.x that is the macro, the class it is called on, and the call's arguments.
type macroCall struct {
	c     *Compiler
	def   singletonDef
	recv  *Class
	file  *File // the call's
	args  []parser.Node
	block *parser.BlockNode
	scope []*Class // the call's
}

// superChain is cls and the program classes above it, by the superclass each names: none is linked yet.
func (c *Compiler) superChain(cls *Class) []*Class {
	var out []*Class
	for cls != nil && !slices.Contains(out, cls) {
		out = append(out, cls)
		if cls.superRef == nil {
			break
		}
		cls, _ = c.lookupConst(cls.superRef.file, cls.superRef.node, cls.superRef.scope)
	}
	return out
}

// singletonInChain is the class method name cls answers, nil when no program class defines it.
func (c *Compiler) singletonInChain(cls *Class, name string) *singletonDef {
	for _, k := range c.superChain(cls) {
		for i := len(k.singletonDefs) - 1; i >= 0; i-- {
			if k.singletonDefs[i].node.Name == name {
				return &k.singletonDefs[i]
			}
		}
	}
	return nil
}

// macroClassNew is the `Class.new(K, &block)` or `Class.new(K) do ... end` that is all of def's body, and whether the
// body goes on to instantiate it. nil when def is no macro.
func macroClassNew(def *parser.DefNode) (call *parser.CallNode, inst bool) {
	body, ok := def.Body.(*parser.StatementsNode)
	if !ok || len(body.Body) != 1 || def.Parameters == nil || def.Parameters.Block == nil || amperParam(def.Parameters).Name == nil {
		return nil, false
	}
	n := body.Body[0]
	if out, ok := n.(*parser.CallNode); ok && out.Name == "new" && out.Arguments == nil && out.Block == nil {
		if in, ok := out.Receiver.(*parser.CallNode); ok {
			n, inst = in, true
		}
	}
	call, isModule := anonClassCall(n)
	if call == nil || isModule || len(callArgs(call)) != 1 || call.Block == nil {
		return nil, false
	}
	return call, inst
}

// expandClassMacro is the class statement n's macro stands for, named name; "" when n calls no macro this can expand.
func (c *Compiler) expandClassMacro(f *File, recv *Class, n *parser.CallNode, name string, scope []*Class) (src string, inst bool) {
	blk, ok := n.Block.(*parser.BlockNode)
	if !ok || f.isPrelude() || outerLocal(blk.Body) != "" {
		return "", false
	}
	d := c.singletonInChain(recv, n.Name)
	if d == nil || !c.gemFile(d.file) {
		return "", false
	}
	call, inst := macroClassNew(d.node)
	if call == nil {
		return "", false
	}
	m := &macroCall{c: c, def: *d, recv: recv, file: f, args: callArgs(n), block: blk, scope: scope}
	sup, ok := m.superText(callArgs(call)[0])
	if !ok {
		return "", false
	}
	body, ok := m.bodyText(call)
	if !ok {
		return "", false
	}
	return "class " + name + " < " + sup + "\n" + body + "\nend\n", inst
}

// constPath is n, a constant of the macro's own text, spelled from the top; "" when it names no class.
func (m *macroCall) constPath(n parser.Node) string {
	cls, _ := m.c.lookupConst(m.def.file, n, m.def.scope)
	if cls == nil {
		return ""
	}
	return "::" + cls.RubyName
}

// superText is the superclass Class.new is given: a constant, self, or `const_get(:X)` on self, which finds the class
// the call's own class (or one above it) holds.
func (m *macroCall) superText(n parser.Node) (string, bool) {
	switch n := n.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		p := m.constPath(n)
		return p, p != ""
	case *parser.SelfNode:
		return "::" + m.recv.RubyName, true
	case *parser.CallNode:
		args := callArgs(n)
		if n.Receiver != nil || n.Name != "const_get" || len(args) != 1 {
			return "", false
		}
		name, ok := symbolName(args[0])
		if !ok {
			return "", false
		}
		for _, k := range m.c.superChain(m.recv) {
			if cls := m.c.classes[k.RubyName+"::"+name]; cls != nil {
				return "::" + cls.RubyName, true
			}
		}
	}
	return "", false
}

// bodyText is the class body: the call's block itself for `Class.new(K, &block)`, else the macro's block with what it
// takes from the call written in.
func (m *macroCall) bodyText(call *parser.CallNode) (string, bool) {
	param := *amperParam(m.def.node.Parameters).Name
	if ba, ok := call.Block.(*parser.BlockArgumentNode); ok {
		r, isLocal := ba.Expression.(*parser.LocalVariableReadNode)
		if !isLocal || r.Name != param || m.block.Parameters != nil {
			return "", false
		}
		if m.block.Body == nil {
			return "", true
		}
		return m.file.text(m.block.Body.GetLocation()), true
	}
	blk, ok := call.Block.(*parser.BlockNode)
	if !ok || blk.Parameters != nil {
		return "", false
	}
	body, ok := blk.Body.(*parser.StatementsNode)
	if !ok {
		return "", false
	}
	var edits []textEdit
	made := false
	for _, st := range body.Body {
		if def := m.blockDef(st, param); def != "" {
			edits, made = append(edits, textEdit{st.GetLocation(), def}), true
			continue
		}
		if !m.substitute(st, &edits) {
			return "", false
		}
	}
	if !made {
		return "", false
	}
	return editText(m.def.file, body.Location, edits), true
}

// blockDef is `define_method(:name, &block)` of the macro's own block as the def it makes, "" for another statement.
func (m *macroCall) blockDef(st parser.Node, param string) string {
	n, ok := st.(*parser.CallNode)
	if !ok || n.Receiver != nil || n.Name != "define_method" || len(callArgs(n)) != 1 {
		return ""
	}
	ba, ok := n.Block.(*parser.BlockArgumentNode)
	if !ok {
		return ""
	}
	name, ok := symbolName(callArgs(n)[0])
	if r, isLocal := ba.Expression.(*parser.LocalVariableReadNode); !ok || !isLocal || r.Name != param || !isIdentMethod(name) {
		return ""
	}
	if _, plain := m.block.Parameters.(*parser.BlockParametersNode); m.block.Parameters != nil && !plain {
		return ""
	}
	src := m.c.defineMethodSource(&dmSite{file: m.file, call: n, block: m.block, scope: m.scope}, boot.MethodInfo{Name: name})
	return strings.Replace(src, "def "+synthDefName, "def "+name, 1)
}

// substitute writes the call's arguments and absolute constants into one of the macro's statements; false when it
// reads anything the class statement would not see.
func (m *macroCall) substitute(st parser.Node, edits *[]textEdit) bool { //nolint:cyclop,gocognit // one case per kind of parameter and node
	ps := m.def.node.Parameters
	args, given := m.args, map[string]parser.Node{}
	if len(ps.Keywords) > 0 && len(args) > 0 {
		if kw, ok := args[len(args)-1].(*parser.KeywordHashNode); ok {
			args = args[:len(args)-1]
			for _, el := range kw.Elements {
				as, ok := el.(*parser.AssocNode)
				if !ok {
					return false
				}
				k, _ := symbolName(as.Key)
				given[k] = as.Value
			}
		}
	}
	arg := func(name string, splat bool) (string, bool) {
		if r, ok := ps.Rest.(*parser.RestParameterNode); ok && r.Name != nil && *r.Name == name {
			texts := make([]string, 0, len(args))
			for _, a := range args[min(len(ps.Requireds), len(args)):] {
				if !fixedArg(a) {
					return "", false
				}
				texts = append(texts, m.file.text(a.GetLocation()))
			}
			list := strings.Join(texts, ", ")
			if splat {
				return list, true
			}
			return "[" + list + "]", true
		}
		for i, p := range ps.Requireds {
			if r, ok := p.(*parser.RequiredParameterNode); ok && r.Name == name && i < len(args) && fixedArg(args[i]) {
				return m.file.text(args[i].GetLocation()), true
			}
		}
		for _, p := range ps.Keywords {
			switch k := p.(type) {
			case *parser.OptionalKeywordParameterNode:
				if v := given[name]; k.Name == name && v != nil && fixedArg(v) {
					return m.file.text(v.GetLocation()), true
				} else if k.Name == name && v == nil && fixedArg(k.Value) {
					return m.def.file.text(k.Value.GetLocation()), true
				}
			case *parser.RequiredKeywordParameterNode:
				if v := given[name]; k.Name == name && v != nil && fixedArg(v) {
					return m.file.text(v.GetLocation()), true
				}
			}
		}
		return "", false
	}
	ok := true
	anyNode(st, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.SplatNode:
			if r, isLocal := n.Expression.(*parser.LocalVariableReadNode); isLocal {
				var text string
				text, ok = arg(r.Name, true)
				*edits = append(*edits, textEdit{n.Location, text})
				return true
			}
		case *parser.LocalVariableReadNode:
			var text string
			text, ok = arg(n.Name, false)
			*edits = append(*edits, textEdit{n.Location, text})
		case *parser.LocalVariableWriteNode, *parser.ConstantReadNode, *parser.ConstantPathNode, *parser.BlockNode, *parser.LambdaNode:
			ok = false // ponytail: a macro whose class body does more than call its class with the arguments is not expanded
		}
		return !ok
	})
	return ok
}

// fixedArg is an argument that means the same inside the class the macro makes: a literal or a constant.
func fixedArg(n parser.Node) bool {
	switch n.(type) {
	case *parser.SymbolNode, *parser.StringNode, *parser.IntegerNode, *parser.ConstantReadNode, *parser.ConstantPathNode, *parser.NilNode, *parser.TrueNode, *parser.FalseNode:
		return true
	}
	return false
}

// collectClassMacro collects the class statement a class-body call of a macro on self stands for.
func (c *Compiler) collectClassMacro(ctx context.Context, f *File, cls *Class, n *parser.CallNode, scope []*Class) bool {
	if n.Receiver != nil {
		return false
	}
	name := macroClassName(n)
	src, inst := c.expandClassMacro(f, cls, n, name, scope)
	if src == "" || inst {
		return false
	}
	c.collectMacroClass(ctx, f, n, src, scope)
	return true
}

// collectMacroConst is `X = Recv.macro do ... end`: the class statement the macro stands for is collected, and the
// answer is what X is then assigned, that class (Tilt's `PlainTemplate = StaticTemplate.subclass { @data }`) or an
// instance of it (Mustermann's `SafeRenderer = AST::Translator.create do ... end`). value itself when it is no such call.
func (c *Compiler) collectMacroConst(ctx context.Context, f *File, value parser.Node, scope []*Class) (*File, parser.Node) {
	call, ok := value.(*parser.CallNode)
	if !ok || call.Receiver == nil || f.isPrelude() {
		return f, value
	}
	if _, isBlock := call.Block.(*parser.BlockNode); !isBlock {
		return f, value
	}
	switch call.Receiver.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
	default:
		return f, value
	}
	recv, _ := c.lookupConst(f, call.Receiver, scope)
	if recv == nil {
		return f, value
	}
	name := macroClassName(call)
	src, inst := c.expandClassMacro(f, recv, call, name, scope)
	if src == "" {
		return f, value
	}
	made := name
	if inst {
		made += ".new"
	}
	sf := c.collectMacroClass(ctx, f, call, src+made+"\n", scope)
	return sf, sf.Root.Statements.Body[1]
}

// mixinMacro is what a class-body call of a gem's class method adds to the class, when that is all the method does:
// Sinatra's `helpers(Mod) do ... end`, whose body is `class_eval(&block) if block_given?` and `include(*extensions) if
// extensions.any?`. The block's statements and the include are collected as the class body's own (decision 604).
func (c *Compiler) mixinMacro(f *File, cls *Class, n *parser.CallNode) ([]parser.Node, bool) { //nolint:cyclop // each check turns away a method that does more than mix in
	if n.Receiver != nil || f.isPrelude() {
		return nil, false
	}
	d := c.singletonInChain(cls, n.Name)
	if d == nil || !c.gemFile(d.file) || d.node.Parameters == nil {
		return nil, false
	}
	body, ok := d.node.Body.(*parser.StatementsNode)
	ps := d.node.Parameters
	rest, _ := ps.Rest.(*parser.RestParameterNode)
	blk := amperParam(ps)
	if !ok || len(ps.Requireds)+len(ps.Optionals)+len(ps.Posts)+len(ps.Keywords) > 0 {
		return nil, false
	}
	var out []parser.Node
	for _, st := range body.Body {
		call, test := guardedCall(st)
		if call == nil || call.Receiver != nil {
			return nil, false
		}
		args := callArgs(call)
		switch call.Name {
		case "class_eval", "module_eval", "class_exec", "module_exec":
			ba, isArg := call.Block.(*parser.BlockArgumentNode)
			if !isArg || len(args) > 0 || blk == nil || blk.Name == nil || !readsOnly(ba.Expression, *blk.Name) ||
				test != nil && !isBlockGiven(test) && !readsOnly(test, *blk.Name) {
				return nil, false
			}
			switch b := n.Block.(type) {
			case nil:
			case *parser.BlockNode:
				if b.Parameters != nil {
					return nil, false
				}
				if sts, ok := b.Body.(*parser.StatementsNode); ok {
					out = append(out, sts.Body...)
				}
			default:
				return nil, false
			}
		case "include":
			if len(args) != 1 || call.Block != nil || rest == nil || rest.Name == nil {
				return nil, false
			}
			sp, isSplat := args[0].(*parser.SplatNode)
			if !isSplat || !readsOnly(sp.Expression, *rest.Name) || test != nil && !asksAny(test, *rest.Name) {
				return nil, false
			}
			if len(callArgs(n)) > 0 {
				out = append(out, &parser.CallNode{Location: n.Location, Name: "include", Arguments: n.Arguments})
			}
		default:
			return nil, false
		}
	}
	return out, true
}

// guardedCall is st, a call, or the call of `call if test` and its test.
func guardedCall(st parser.Node) (*parser.CallNode, parser.Node) {
	var test parser.Node
	if i, ok := st.(*parser.IfNode); ok {
		if i.Subsequent != nil || i.Statements == nil || len(i.Statements.Body) != 1 {
			return nil, nil
		}
		st, test = i.Statements.Body[0], i.Predicate
	}
	call, _ := st.(*parser.CallNode)
	return call, test
}

func readsOnly(n parser.Node, name string) bool {
	r, ok := n.(*parser.LocalVariableReadNode)
	return ok && r.Name == name
}

func isBlockGiven(n parser.Node) bool {
	call, ok := n.(*parser.CallNode)
	return ok && call.Receiver == nil && call.Name == "block_given?"
}

// asksAny is `name.any?`.
func asksAny(n parser.Node, name string) bool {
	call, ok := n.(*parser.CallNode)
	return ok && call.Name == "any?" && call.Block == nil && len(callArgs(call)) == 0 && readsOnly(call.Receiver, name)
}

func macroClassName(n *parser.CallNode) string {
	return fmt.Sprintf("RbMacro%d", n.Location.StartOffset)
}

// collectMacroClass collects src's first statement, the class a macro call makes, where the call stands.
func (c *Compiler) collectMacroClass(ctx context.Context, f *File, n *parser.CallNode, src string, scope []*Class) *File {
	sf := c.synthFile(ctx, f, n, "class macro "+n.Name, src, synthOpt{Origin: originSource, Pin: true})
	k, ok := sf.Root.Statements.Body[0].(*parser.ClassNode)
	if !ok {
		c.errorf(f, n, "generated source has %T where a class belongs", sf.Root.Statements.Body[0])
	}
	name := c.declName(sf, k.ConstantPath, scope)
	c.loadMacroFile(f, n, sf)
	c.collectClass(ctx, sf, k, scope)
	if cls := c.classes[name]; cls != nil { // MRI's is anonymous
		cls.Display = fmt.Sprintf("#<Class:%s:%d>", f.Name, f.line(n.Location.StartOffset))
	}
	return sf
}

// inheritedMacro is what a gem's `inherited(sub)` hook builds for each subclass (Mustermann's Translator, Roda).
type inheritedMacro struct {
	file     *File
	scope    []*Class
	sub      string // the hook's parameter
	classes  []*hookClass
	consumed []parser.Node
}

// hookClass is one of them: `v = Class.new(K)`, what is done to v (class methods by define_singleton_method, `v.a = x`),
// and `sub.const_set(:N, v)`.
type hookClass struct {
	local string
	sup   parser.Node // K, which `self::K` makes the superclass's own
	name  string      // N
	defs  []*parser.CallNode
	sets  []*parser.CallNode
}

// expandInherited gives cls, just declared, the classes its superclass's hook builds for it, as `class N < K ... end` in
// its body, and takes those statements out of the hook (decision 604).
func (c *Compiler) expandInherited(ctx context.Context, f *File, n *parser.ClassNode, cls *Class, scope []*Class) {
	if f.isPrelude() || cls.superRef == nil {
		return
	}
	sup, _ := c.lookupConst(cls.superRef.file, cls.superRef.node, cls.superRef.scope)
	m := c.inheritedMacroOf(sup)
	if m == nil {
		return
	}
	var src strings.Builder
	for _, k := range m.classes {
		from := c.hookSuper(m, k, sup)
		if from == nil {
			c.errorf(m.file, k.sup, "inherited: no class %s for %s", m.file.text(k.sup.GetLocation()), cls.RubyName)
		}
		fmt.Fprintf(&src, "class %s < ::%s\n", k.name, from.RubyName)
		for _, call := range k.defs {
			name, _ := symbolName(callArgs(call)[0])
			blk, _ := call.Block.(*parser.BlockNode)
			fmt.Fprintf(&src, "def self.%s\n%s\nend\n", name, c.hookText(m, blk.Body, cls))
		}
		for _, call := range k.sets {
			fmt.Fprintf(&src, "self.%s = %s\n", strings.TrimSuffix(call.Name, "="), c.hookText(m, callArgs(call)[0], cls))
		}
		src.WriteString("end\n")
	}
	sf := c.synthFile(ctx, f, n, "inherited", src.String(), synthOpt{Origin: originSource, Pin: true})
	c.loadMacroFile(f, &parser.CallNode{Location: n.Location}, sf)
	for _, st := range sf.Root.Statements.Body {
		k, ok := st.(*parser.ClassNode)
		if !ok {
			c.errorf(f, n, "generated source has %T where a class belongs", st)
		}
		c.collectClass(ctx, sf, k, scope)
	}
	for _, k := range m.classes {
		if made := c.classes[cls.RubyName+"::"+k.name]; made != nil {
			made.hookBuilt = true
		}
	}
}

// hookSuper is the class k is built from for a subclass of sup.
func (c *Compiler) hookSuper(m *inheritedMacro, k *hookClass, sup *Class) *Class {
	if p, ok := k.sup.(*parser.ConstantPathNode); ok && isSelfNode(p.Parent) {
		for _, anc := range c.superChain(sup) {
			if own := c.classes[anc.RubyName+"::"+*p.Name]; own != nil {
				return own
			}
		}
		return nil
	}
	cls, _ := c.lookupConst(m.file, k.sup, m.scope)
	return cls
}

// hookText is n's text where cls stands for the hook's parameter and each constant is written from the top.
func (c *Compiler) hookText(m *inheritedMacro, n parser.Node, cls *Class) string {
	var edits []textEdit
	anyNode(n, func(x parser.Node) bool {
		switch x := x.(type) {
		case *parser.LocalVariableReadNode:
			if x.Name == m.sub {
				edits = append(edits, textEdit{x.Location, "::" + cls.RubyName})
			}
		case *parser.ConstantReadNode:
			if k, _ := c.lookupConst(m.file, x, m.scope); k != nil {
				edits = append(edits, textEdit{x.Location, "::" + k.RubyName})
			}
		}
		return false
	})
	return editText(m.file, n.GetLocation(), edits)
}

// macroLoad runs a synthesized file's class body at a place in the file its macro is called from.
type macroLoad struct {
	from *File
	load *loadFile
}

// loadMacroFile has sf's load-time statements run where at stands in f.
func (c *Compiler) loadMacroFile(f *File, at *parser.CallNode, sf *File) {
	c.files, c.userFiles = append(c.files, sf), append(c.userFiles, sf)
	c.markRequired(sf)
	c.macroLoads = append(c.macroLoads, macroLoad{from: f, load: &loadFile{call: at, file: sf}})
}

// inheritedHook is the `inherited` sup's subclasses run: a class method in its chain, or a method of a module one of
// those classes extends.
func (c *Compiler) inheritedHook(sup *Class) (node **parser.DefNode, f *File, scope []*Class) {
	for _, k := range c.superChain(sup) {
		for i := len(k.singletonDefs) - 1; i >= 0; i-- {
			if d := &k.singletonDefs[i]; d.node.Name == "inherited" {
				return &d.node, d.file, d.scope
			}
		}
		for _, ext := range slices.Backward(k.extends) {
			mod, _ := c.lookupConst(ext.ref.file, ext.ref.node, ext.ref.scope)
			if mod == nil {
				continue
			}
			if m := mod.Methods["inherited"]; m != nil {
				return &m.Node, m.File, m.Scope
			}
		}
	}
	return nil, nil, nil
}

// inheritedMacroOf is the class-building hook sup's subclasses run, nil when it has none; its statements leave the hook
// the first time.
func (c *Compiler) inheritedMacroOf(sup *Class) *inheritedMacro {
	node, f, scope := c.inheritedHook(sup)
	if node == nil || !c.gemFile(f) {
		return nil
	}
	if m, ok := c.inheritedMacros[*node]; ok {
		return m
	}
	if c.inheritedMacros == nil {
		c.inheritedMacros = map[*parser.DefNode]*inheritedMacro{}
	}
	m := c.readInheritedMacro(*node, f, scope)
	if m != nil {
		body, _ := (*node).Body.(*parser.StatementsNode)
		st, def := *body, **node
		st.Body = slices.DeleteFunc(slices.Clone(body.Body), func(n parser.Node) bool { return slices.Contains(m.consumed, n) })
		def.Body = &st
		*node = &def
	}
	c.inheritedMacros[*node] = m
	return m
}

func (c *Compiler) readInheritedMacro(def *parser.DefNode, f *File, scope []*Class) *inheritedMacro {
	body, ok := def.Body.(*parser.StatementsNode)
	if !ok || def.Parameters == nil || len(def.Parameters.Requireds) != 1 {
		return nil
	}
	p, ok := def.Parameters.Requireds[0].(*parser.RequiredParameterNode)
	if !ok {
		return nil
	}
	m := &inheritedMacro{file: f, scope: scope, sub: p.Name}
	for _, st := range body.Body {
		if w, ok := st.(*parser.LocalVariableWriteNode); ok {
			call, isModule := anonClassCall(w.Value)
			if call != nil && !isModule && call.Block == nil && len(callArgs(call)) == 1 {
				m.classes = append(m.classes, &hookClass{local: w.Name, sup: callArgs(call)[0]})
				m.consumed = append(m.consumed, st)
				continue
			}
		}
		if call, ok := st.(*parser.CallNode); ok && call.Name == "const_set" && isLocalRead(call.Receiver, m.sub) && len(callArgs(call)) == 2 {
			made, isModule := anonClassCall(callArgs(call)[1]) // `sub.const_set(:N, Class.new(K))`, no local between
			name, named := symbolName(callArgs(call)[0])
			if made != nil && !isModule && made.Block == nil && len(callArgs(made)) == 1 && named {
				m.classes = append(m.classes, &hookClass{name: name, sup: callArgs(made)[0]})
				m.consumed = append(m.consumed, st)
				continue
			}
		}
		for _, k := range m.classes {
			if !anyNode(st, func(n parser.Node) bool { return isLocalRead(n, k.local) }) {
				continue
			}
			if !c.readHookUse(m, k, st) {
				return nil // the class is used some other way
			}
			m.consumed = append(m.consumed, st)
			break
		}
	}
	if len(m.classes) == 0 || slices.ContainsFunc(m.classes, func(k *hookClass) bool { return k.name == "" }) {
		return nil
	}
	return m
}

// readHookUse takes one statement about k's class into k; false when it is none of the forms a class statement has.
func (c *Compiler) readHookUse(m *inheritedMacro, k *hookClass, st parser.Node) bool {
	call, ok := st.(*parser.CallNode)
	if !ok {
		return false
	}
	args := callArgs(call)
	switch {
	case call.Name == "define_singleton_method" && isLocalRead(call.Receiver, k.local) && len(args) == 1 && c.ownsBlock(call, m.sub):
		k.defs = append(k.defs, call)
	case call.Name == "const_set" && isLocalRead(call.Receiver, m.sub) && len(args) == 2 && isLocalRead(args[1], k.local):
		k.name, _ = symbolName(args[0])
	case strings.HasSuffix(call.Name, "=") && isIdentMethod(strings.TrimSuffix(call.Name, "=")) && isLocalRead(call.Receiver, k.local) && len(args) == 1 && c.hookValue(m, args[0]):
		k.sets = append(k.sets, call)
	default:
		return false
	}
	return true
}

// hookValue reports a value the class statement can compute: the subclass, a class, a literal, or a call on one of them.
func (c *Compiler) hookValue(m *inheritedMacro, n parser.Node) bool {
	return !anyNode(n, func(x parser.Node) bool {
		switch x := x.(type) {
		case *parser.LocalVariableReadNode:
			return x.Name != m.sub
		case *parser.ConstantReadNode:
			k, _ := c.lookupConst(m.file, x, m.scope)
			return k == nil
		case *parser.CallNode:
			return x.Receiver == nil || x.Block != nil
		case *parser.SymbolNode, *parser.StringNode, *parser.IntegerNode, *parser.NilNode, *parser.TrueNode, *parser.FalseNode, *parser.ArgumentsNode:
			return false
		}
		return true
	})
}

func isLocalRead(n parser.Node, name string) bool {
	r, ok := n.(*parser.LocalVariableReadNode)
	return ok && r.Name == name
}

// ownsBlock reports a define_singleton_method with a literal name and a parameterless literal block that reads no
// enclosing local but sub.
func (c *Compiler) ownsBlock(call *parser.CallNode, sub string) bool {
	blk, ok := call.Block.(*parser.BlockNode)
	name, named := symbolName(callArgs(call)[0])
	if !ok || !named || !isIdentMethod(name) || blk.Parameters != nil || blk.Body == nil {
		return false
	}
	return !anyNode(blk.Body, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.LocalVariableReadNode:
			return n.Name != sub
		case *parser.LocalVariableWriteNode, *parser.ConstantReadNode, *parser.ConstantPathNode, *parser.BlockNode:
			return true
		}
		return false
	})
}

// passesSelf reports a body that uses self as a value (`table[name] = self`), not only as a call's receiver.
func passesSelf(body parser.Node) bool {
	if body == nil {
		return false
	}
	return anyNode(body, func(n parser.Node) bool {
		call, ok := n.(*parser.CallNode)
		if !ok {
			return slices.ContainsFunc(n.CompactChildNodes(), isSelfNode)
		}
		return slices.ContainsFunc(callArgs(call), isSelfNode)
	})
}

func isSelfNode(n parser.Node) bool {
	_, ok := n.(*parser.SelfNode)
	return ok
}
