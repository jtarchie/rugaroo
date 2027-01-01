package compiler

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/boot"
)

// MRI's Class.new/Module.new make a class at run time; a closed world
// declares one per literal at compile time, as describe does (decision 145).

// anonClassCall recognizes `Class.new(Super?) { ... }` and `Module.new { ... }`.
func anonClassCall(n parser.Node) (*parser.CallNode, bool) {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != "new" {
		return nil, false
	}
	r := classLiteralRecv(call.Receiver)
	if r == nil || r.Name != "Class" && r.Name != "Module" {
		return nil, false
	}
	return call, r.Name == "Module"
}

// collectNamedAnon declares `Name = Class.new(Super) do ... end` as
// `class Name < Super`: the constant names the class, as in MRI.
func (c *Compiler) collectNamedAnon(ctx context.Context, f *File, n *parser.ConstantWriteNode, call *parser.CallNode, isModule bool, scope []*Class) {
	cls := c.declareAnon(ctx, f, call, isModule, qualify(scope, n.Name), scope, false)
	if !isModule && !f.isPrelude() {
		c.hooks = append(c.hooks, classHook{name: "inherited", cls: cls, node: n, file: f})
	}
}

// scanAnon declares a hidden class for each Class.new/Module.new inside n
// (a method body, a block, a top-level statement). Class and module
// statements are collected where they stand; an anonymous class's block is
// its body, collected by declareAnon.
func (c *Compiler) scanAnon(ctx context.Context, f *File, n parser.Node, scope []*Class) {
	if n == nil || f.isPrelude() {
		return
	}
	switch n := n.(type) {
	case *parser.ClassNode, *parser.ModuleNode:
		if c.inBlockScan > 0 && !c.gemFile(f) {
			c.hoistClass(ctx, f, n, scope)
		}
		return
	case *parser.BlockNode, *parser.LambdaNode:
		c.inBlockScan++
		defer func() { c.inBlockScan-- }()
	case *parser.CallNode:
		if call, kind := c.valueClassAt(f, n, scope); call != nil && len(callArgs(call)) > 0 && c.anonClasses[call] == nil {
			name := c.anonName(f, call)
			// `Struct.new(:a)` anywhere but a constant assignment: a hidden value class per literal, as Class.new's
			c.anonDepth++
			err := catchCompileError(func() {
				c.collectValueClassAs(ctx, f, &parser.ConstantWriteNode{Name: name, Location: call.Location}, call, kind, scope, true)
				c.anonClasses[call] = c.classes[qualify(scope, name)]
			})
			c.anonDepth--
			if err != nil {
				if c.anonErrors == nil {
					c.anonErrors = map[*parser.CallNode]compileError{}
				}
				c.anonErrors[call] = *err
			}
			return
		}
		if call, isModule := anonClassCall(n); call != nil {
			c.scanAnonClass(ctx, f, call, isModule, scope)
			return
		}
	}
	for _, ch := range n.CompactChildNodes() {
		c.scanAnon(ctx, f, ch, scope)
	}
}

// scanAnonClass declares the hidden class of one Class.new/Module.new literal, once.
func (c *Compiler) scanAnonClass(ctx context.Context, f *File, call *parser.CallNode, isModule bool, scope []*Class) {
	if _, failed := c.anonErrors[call]; c.anonClasses[call] != nil || failed {
		return // visited before: a second class for one literal would carry another name
	}
	name := c.anonName(f, call)
	// an anonymous class's body fails where the literal stands (a test's
	// skip, decision 127), not for the whole program: the error waits there
	c.anonDepth++
	err := catchCompileError(func() { c.declareAnon(ctx, f, call, isModule, name, scope, true) })
	c.anonDepth--
	if err != nil {
		if c.anonErrors == nil {
			c.anonErrors = map[*parser.CallNode]compileError{}
		}
		c.anonErrors[call] = *err
	}
	cls := c.anonClasses[call] // not c.classes[name]: that may be a user's class the error was about
	if cls == nil {
		return
	}
	// MRI's anonymous class prints its address; one class per literal has none, so its place stands in
	cls.Display = fmt.Sprintf("#<%s:%s:%d>", map[bool]string{true: "Module", false: "Class"}[isModule], f.Name, f.line(call.Location.StartOffset))
	if !isModule {
		if c.unnamedAnon == nil {
			c.unnamedAnon = map[*parser.CallNode]bool{}
		}
		c.unnamedAnon[call] = true
	}
}

// anonPrefix starts the Go name of a class no constant names.
const anonPrefix = "RbAnon"

// anonName names a literal's hidden class by its file and offset, not by a counter: decision 146's rounds carry a
// parameter's type from one compile to the next by class name, and a counter renumbers every later literal when an
// earlier one is added or dropped (ruby/spec core/kernel: `extended(o)` typed singleton(RbAnon18) met RbAnon17).
func (c *Compiler) anonName(f *File, call *parser.CallNode) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(f.Name))
	base := fmt.Sprintf(anonPrefix+"%08x_%d", h.Sum32(), call.Location.StartOffset)
	name := base
	for i := 2; c.classes[name] != nil; i++ { // one literal seen in two parses of its file
		name = fmt.Sprintf("%s_%d", base, i)
	}
	return name
}

func (c *Compiler) declareAnon(ctx context.Context, f *File, call *parser.CallNode, isModule bool, name string, scope []*Class, hidden bool) *Class {
	line := f.line(call.Location.StartOffset)
	args := callArgs(call)
	if isModule && len(args) > 0 || len(args) > 1 {
		c.errorf(f, call, "wrong number of arguments (given %d, expected 0%s)", len(args), map[bool]string{true: "", false: "..1"}[isModule])
	}
	if c.classes[name] != nil {
		c.errorf(f, call, "%s is already defined", name)
	}
	declare := c.declareClass
	if hidden {
		declare = c.declareHidden
	}
	cls := declare(f, name, line, isModule)
	c.anonClasses[call] = cls
	cls.anonMade = true
	if len(args) == 1 {
		sup := args[0]
		switch a := sup.(type) {
		case *parser.ConstantReadNode:
		case *parser.ConstantPathNode:
			if isSelf(a.Parent) && len(scope) > 0 && scope[len(scope)-1].IsModule { // Roda's inherited: expandInherited writes a class per subclass
				if k, _ := c.lookupConst(f, a, scope); k == nil {
					c.errorf(f, a, "Class.new's superclass %s is another class for each class that extends %s (decision 604)", f.text(a.Location), scope[len(scope)-1].RubyName)
				}
			}
		case *parser.ClassVariableReadNode: // `Class.new(@@global_strainer)`: the class that cvar's own Class.new literal made (decision 331)
			hidden := c.cvarAnonClass(a.Name, scope)
			if hidden == nil {
				c.errorf(f, a, "Class.new's superclass %s must hold a Class.new literal of its class body (decision 331)", a.Name)
			}
			sup = &parser.ConstantReadNode{Name: hidden.Name, Location: a.Location}
		default:
			c.errorf(f, args[0], "Class.new's superclass must be a constant (decision 145)")
		}
		cls.superRef = &constRef{node: sup, scope: scope, file: f}
	}
	if call.Block == nil {
		return cls
	}
	blk, ok := call.Block.(*parser.BlockNode)
	if !ok || blk.Parameters != nil {
		c.errorf(f, call, "%s.new needs a block without parameters (decision 145)", map[bool]string{true: "Module", false: "Class"}[isModule])
	}
	// a block opens no constant scope in Ruby: the body's constants are the enclosing scope's
	var run []parser.Node
	saved := c.anonRun
	if !isModule {
		c.anonRun = &run
	}
	defer func() { c.anonRun = saved }()
	loads := c.mixinLoads
	c.mixinLoads = false // not for a literal inside this one
	if loads && isModule && !anyNode(blk.Body, declaresConst) {
		c.collectBody(ctx, f, cls, blk.Body, append(slices.Clip(scope), cls), true)
		return cls
	}
	c.collectBody(ctx, f, cls, blk.Body, scope, false)
	if len(run) > 0 {
		c.declareAnonRun(f, call, cls, run, scope)
	}
	return cls
}

// declaresConst reports a statement that makes a constant.
func declaresConst(n parser.Node) bool {
	switch n.(type) { // ponytail: not every form writesConst knows; no program shows the difference
	case *parser.ConstantWriteNode, *parser.ConstantOrWriteNode, *parser.ConstantPathWriteNode, *parser.ClassNode, *parser.ModuleNode:
		return true
	}
	return false
}

// declareAnonRun makes a Class.new block's statements (`@x = v`, `desc st.desc`, ...) the class's singleton
// `__rugaroo_body`, its parameters the enclosing method's locals they read: each evaluation of the literal makes a
// fresh class object and calls it there, so each class object holds its own class-level state (decision 259).
func (c *Compiler) declareAnonRun(f *File, call *parser.CallNode, cls *Class, run []parser.Node, scope []*Class) {
	caps := []string{}
	var walk func(n parser.Node, nest uint32)
	walk = func(n parser.Node, nest uint32) {
		if name, depth, write := localUse(n); depth > nest {
			if write {
				c.errorf(f, n, "a Class.new block assigns the enclosing local %s (decision 259)", name)
			}
			if !slices.Contains(caps, name) {
				caps = append(caps, name)
			}
		}
		switch n := n.(type) {
		case nil, *parser.DefNode:
			return
		case *parser.BlockNode, *parser.LambdaNode:
			for _, ch := range n.CompactChildNodes() {
				walk(ch, nest+1)
			}
			return
		}
		for _, ch := range n.CompactChildNodes() {
			walk(ch, nest)
		}
	}
	for _, n := range run {
		walk(n, 0)
	}
	ps := &parser.ParametersNode{Location: call.Location}
	for _, name := range caps {
		ps.Requireds = append(ps.Requireds, &parser.RequiredParameterNode{Name: name, Location: call.Location})
	}
	if len(caps) == 0 {
		ps = nil
	}
	def := &parser.DefNode{Name: anonBodyName, Receiver: &parser.SelfNode{Location: call.Location}, Parameters: ps,
		Body: &parser.StatementsNode{Body: run, Location: call.Location}, Location: call.Location, NameLoc: call.Location}
	cls.singletonDefs = append(cls.singletonDefs, singletonDef{node: def, scope: scope, file: f})
	cls.perRun, cls.isPerRun = caps, true
	if !slices.Contains(c.keepNames, anonBodyName) { // the literal calls it; its statements are walked where they stand (decision 169)
		c.keepNames = append(c.keepNames, anonBodyName)
	}
}

// anonBodyName is a per-run Class.new block's statements as a singleton method (decision 259); not a Ruby identifier
// a program can call by accident.
const anonBodyName = "rugaroo_class_body"

// outerLocal is the first local body reads or writes from outside its block: any such use (`v ||= 1`, `v, w = ...`) diverges once it becomes a def.
func outerLocal(body parser.Node) string {
	found := ""
	var walk func(n parser.Node, nest uint32)
	walk = func(n parser.Node, nest uint32) {
		if n == nil || found != "" {
			return
		}
		switch n.(type) {
		case *parser.BlockNode, *parser.LambdaNode:
			nest++
		}
		name, depth, _ := localUse(n)
		if depth > nest {
			found = name
			return
		}
		for _, ch := range n.CompactChildNodes() {
			walk(ch, nest)
		}
	}
	walk(body, 0)
	return found
}

// dmBlock is the literal block a define_method call takes and its other arguments: its own `{ }`, or that of the proc or
// lambda its `&m` or second argument names, where m is a local or constant the same body assigned once, to the literal,
// above the call (decision 638); nil for any other.
func dmBlock(f *File, n *parser.CallNode) (*parser.BlockNode, []parser.Node) {
	args := callArgs(n)
	if blk, ok := n.Block.(*parser.BlockNode); ok {
		return blk, args
	}
	var held parser.Node
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok {
		held = ba.Expression
	} else if n.Block == nil && len(args) == 2 {
		held, args = args[1], args[:1]
	}
	if blk := literalBlock(held); blk != nil { // `define_method(:x, &-> { })`
		return blk, args
	}
	var name string
	switch h := held.(type) {
	case *parser.LocalVariableReadNode:
		name = h.Name
	case *parser.ConstantReadNode:
		name = h.Name
	default:
		return nil, args
	}
	return literalBlock(assignedOnceAbove(f, n, name)), args
}

// literalBlock is the block of `proc { }`, `lambda { }`, `Proc.new { }` or `-> { }`, nil for anything else.
func literalBlock(n parser.Node) *parser.BlockNode {
	switch n := n.(type) {
	case *parser.LambdaNode:
		return &parser.BlockNode{Location: n.Location, Locals: n.Locals, Parameters: n.Parameters, Body: n.Body, OpeningLoc: n.OpeningLoc, ClosingLoc: n.ClosingLoc}
	case *parser.CallNode:
		b, ok := n.Block.(*parser.BlockNode)
		if ok && len(callArgs(n)) == 0 && (n.Receiver == nil && (n.Name == "proc" || n.Name == "lambda") || n.Name == "new" && isTopConst(n.Receiver, "Proc")) {
			return b
		}
	}
	return nil
}

// assignedOnceAbove is the value the statements holding the call at assign to the local or constant name, as one of them
// above it and nowhere else above it; nil otherwise. A later write changes nothing: the method is defined by then.
func assignedOnceAbove(f *File, at *parser.CallNode, name string) parser.Node {
	var value parser.Node
	writes := 0
	anyNode(f.Root, func(x parser.Node) bool {
		st, ok := x.(*parser.StatementsNode)
		if !ok || st == nil {
			return false
		}
		i := slices.Index(st.Body, parser.Node(at))
		if i < 0 {
			return false
		}
		for _, s := range st.Body[:i] {
			switch w := s.(type) {
			case *parser.LocalVariableWriteNode:
				if w.Name == name {
					value = w.Value
				}
			case *parser.ConstantWriteNode:
				if w.Name == name {
					value = w.Value
				}
			}
			walkNode(s, func(x parser.Node) (bool, bool) {
				if w, ok := x.(*parser.ConstantWriteNode); ok && w.Name == name {
					writes++
				} else if n, _, write := localUse(x); write && n == name {
					writes++
				}
				return false, !opensScope(x)
			})
		}
		return true
	})
	if writes != 1 {
		return nil
	}
	return value
}

// anonDefineMethod: a literal name and block are known at compile time, so the call is a def and a no-op (decisions 198, 259, 540); cls nil is the top level, which MRI makes a public Object method.
func (c *Compiler) anonDefineMethod(ctx context.Context, f *File, cls *Class, n *parser.CallNode, vis *visibility, scope []*Class) bool {
	user := c.anonRun == nil
	if user && cls == nil && n.Name == "define_method" && n.Receiver != nil { // `Foo.define_method(:x) { }` at the top level, on the program's own class: public, in the top level's scope
		r, _ := n.Receiver.(*parser.ConstantReadNode)
		if r == nil || c.classes[r.Name] == nil || c.classes[r.Name].File == nil || c.classes[r.Name].File.isPrelude() || c.gemFile(c.classes[r.Name].File) {
			return false
		}
		cls = c.classes[r.Name]
	} else if n.Receiver != nil {
		return false
	}
	if n.Name != "define_method" || user && (c.dmSites[n] || f.isPrelude() || c.gemFile(f)) { // a per-run Class.new defines the same site once per class
		return false
	}
	blk, args := dmBlock(f, n)
	if blk == nil || len(args) != 1 {
		return false
	}
	name, ok := symbolName(args[0])
	if !ok {
		return false
	}
	if _, plain := blk.Parameters.(*parser.BlockParametersNode); blk.Parameters != nil && !plain {
		c.errorf(f, n, "define_method %s: a block with numbered or `it` parameters has no def form; name them (`|x|`)", name)
	}
	if user {
		if outer := outerLocal(blk.Body); outer != "" {
			c.errorf(f, n, "define_method %s uses the enclosing local %s, which the def it compiles to cannot see; use a constant or an argument (decision 540)", name, outer)
		}
		if anyNode(blk.Body, func(x parser.Node) bool { _, z := x.(*parser.ForwardingSuperNode); return z }) {
			c.errorf(f, n, "define_method %s: bare super in its block raises in MRI; pass the arguments (`super(a)`) (decision 540)", name)
		}
	}
	site := &dmSite{file: f, call: n, block: blk, scope: scope}
	if caps := c.dmCaptures(site); len(caps) > 0 {
		c.errorf(f, n, "define_method %s in a Class.new block reads the enclosing local %s; store it on the class (`@x = %s`) and read that (decision 259)", name, caps[0], caps[0])
	}
	src := c.defineMethodSource(site, boot.MethodInfo{Name: name})
	sf, def := c.synthDef(ctx, f, n, "define_method "+name, src, synthOpt{Origin: originSource, Pin: true})
	def.Name = name
	switch {
	case cls == nil:
		c.addDef(sf, c.classes["Object"], def, false, nil)
	case vis != nil:
		c.addDef(sf, cls, def, vis.private || vis.moduleFunction, scope)
		c.applyVisibility(sf, cls, def, vis, scope)
	default:
		c.addDef(sf, cls, def, false, scope)
	}
	if c.dmSites == nil {
		c.dmSites = map[*parser.CallNode]bool{}
	}
	c.dmSites[n] = true
	return true
}

// cvarAnonClass is the hidden class of the Class.new literal a class body assigned to class variable name, in the
// innermost class of scope; nil when it holds anything else.
func (c *Compiler) cvarAnonClass(name string, scope []*Class) *Class {
	if len(scope) == 0 {
		return nil
	}
	k := scope[len(scope)-1].cvars[name]
	if k == nil {
		return nil
	}
	call, isModule := anonClassCall(k.Value)
	if call == nil || isModule {
		return nil
	}
	return c.anonClasses[call]
}
