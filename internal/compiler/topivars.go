package compiler

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// A top-level def that uses an `@x` of main's (decision 667). Main is one object, so its ivars and the defs that use them
// become a hidden object's: `MAIN__SELF.add(1)` for `add(1)`, `MAIN__SELF.__iv_x` for an `@x` a top-level statement reads.
// Every pass then types them as any object's. A def another object may run keeps its error, as its `@x` is that object's.

const (
	mainClass  = "Main__Self"
	mainObject = "MAIN__SELF"
)

// topReflect ask main for its ivars by name; topByName take a method's.
var (
	topReflect = setOf("instance_variable_get", "instance_variable_set", "instance_variable_defined?", "instance_variables", "remove_instance_variable")
	topByName  = setOf("method", "send", "__send__", "public_send")
	topRenames = setOf("respond_to?", "public_method", "instance_method", "define_method", "alias_method", "undef_method", "remove_method", "public", "private", "module_function", "protected")
	topSelfish = setOf("inspect", "to_s", "class", "singleton_class", "object_id", "hash", "frozen?", "freeze", "dup", "clone", "extend", "define_singleton_method",
		"is_a?", "kind_of?", "instance_of?", "binding", "singleton_methods", "methods", "respond_to?", "instance_eval", "instance_exec")
	topKeepsSelf = setOf("Thread", "Fiber", "Enumerator", "Hash", "Array", "Proc", "Set", "Ractor")
)

type topDef struct {
	file   *File
	node   *parser.DefNode
	ivars  map[string]bool
	calls  map[string]bool
	self   string // what reads self itself: the hidden object would show
	other  string // why another object may run it
	moved  bool
	yields bool // its block runs with its caller's self: nothing but a yield or a b.call takes it
}

type topCtx struct {
	def   *topDef
	other string          // self is not main here, and why
	own   map[string]bool // the methods the class around defines
}

type topIvars struct {
	defs    map[string]*topDef
	shared  map[string]bool // the ivars the object holds
	anns    map[string]string
	reflect bool            // main asks for its ivars by name: all of them are the object's
	mains   map[string]bool // used by a top-level statement
	written map[string]bool // assigned by one
	set     map[string]bool // assigned anywhere main is self
	file    *File
	first   *File // whose first statement makes the object
	erb     bool
	early   map[string]bool // assigned before anything could read it, so never nil by that
	change  bool            // the second walk, which rewrites
	why     string
}

// topLevelIvars finds the defs and rewrites the program's own files, all parsed and none collected yet.
func (c *Compiler) topLevelIvars(sources []Source) {
	files := make([]*File, 0, len(c.parsed))
	for _, path := range slices.Sorted(maps.Keys(c.parsed)) {
		files = append(files, c.parsed[path])
	}
	t := &topIvars{defs: map[string]*topDef{}, shared: map[string]bool{}, anns: map[string]string{}, mains: map[string]bool{}, written: map[string]bool{}, set: map[string]bool{}}
	files = slices.DeleteFunc(files, func(f *File) bool { return f == nil || f.Root == nil || f.Root.Statements == nil || c.gemFile(f) })
	for _, f := range files {
		for _, st := range f.Root.Statements.Body {
			if d, ok := st.(*parser.DefNode); ok && d.Receiver == nil {
				td := &topDef{file: f, node: d, ivars: map[string]bool{}, calls: map[string]bool{}, yields: yieldsOnly(d)}
				if t.defs[d.Name] != nil {
					td.other = "it is defined twice"
				} else if c.defines(d.Name, "Object", "Kernel", "BasicObject") {
					td.other = "every object has a method of that name"
				}
				t.defs[d.Name] = td
			}
		}
	}
	for _, f := range files {
		t.file = f
		t.walk(reflect.ValueOf(f.Root), topCtx{})
	}
	if !t.plan() {
		c.topWhy = t.why
		return
	}
	first := files[0]
	if f := c.parsed[realPath(sourceName(sources[0]))]; slices.Contains(files, f) { // the program's first statement makes it
		first = f
	}
	t.first = first
	t.noteEarly(files)
	t.change = true
	for _, f := range files {
		t.file = f
		t.rewrite(f)
	}
	c.topIvars = t
	loc := first.Root.Location
	loc.Length = 0
	made := &parser.CallNode{Location: loc, Receiver: &parser.ConstantReadNode{Location: loc, Name: mainClass}, Name: "new", MessageLoc: &loc}
	body := &first.Root.Statements.Body
	*body = append([]parser.Node{&parser.ClassNode{Location: loc, ConstantPath: &parser.ConstantReadNode{Location: loc, Name: mainClass}, Name: mainClass}, &parser.ConstantWriteNode{Location: loc, Name: mainObject, NameLoc: loc, Value: made}}, *body...)
	t.erb = slices.ContainsFunc(files, func(f *File) bool { return bytes.Contains(f.Src, []byte("ERB")) }) // a template is parsed later: it may read any
}

// plan picks the defs to move and the ivars they share with main; false when there are none, or one cannot move.
func (t *topIvars) plan() bool {
	for changed := true; changed; { // what a def another object runs calls, that object runs too
		changed = false
		for _, name := range slices.Sorted(maps.Keys(t.defs)) {
			d := t.defs[name]
			for callee := range d.calls {
				if e := t.defs[callee]; d.other != "" && e != nil && e.other == "" {
					e.other, changed = fmt.Sprintf("`%s` calls it, and %s", name, d.other), true
				}
			}
		}
	}
	var todo []string
	for _, name := range slices.Sorted(maps.Keys(t.defs)) {
		if d := t.defs[name]; len(d.ivars) > 0 {
			d.moved = true
			todo = append(todo, name)
			maps.Copy(t.shared, d.ivars)
		}
	}
	if t.reflect {
		maps.Copy(t.shared, t.mains)
	}
	for seen := map[string]bool{}; len(todo) > 0; {
		name := todo[0]
		d := t.defs[name]
		if todo = todo[1:]; seen[name] {
			continue
		}
		seen[name] = true
		if d.self != "" { // the hidden object would show
			d.moved = true
		}
		why := d.other
		if why == "" && d.self != "" {
			why = "it uses " + d.self + ", main itself"
		}
		if d.moved && why != "" {
			t.why = fmt.Sprintf("; `%s` cannot keep main's: %s", name, why)
			return false
		}
		for callee := range d.calls {
			if t.defs[callee] != nil {
				todo = append(todo, callee)
			}
		}
	}
	maps.DeleteFunc(t.shared, func(n string, _ bool) bool { return !t.set[n] }) // one nothing writes is nil
	return len(t.shared) > 0 || slices.ContainsFunc(slices.Collect(maps.Values(t.defs)), func(d *topDef) bool { return d.moved })
}

// defines: one of owners itself has a method of the name. No class is linked yet, so its ancestors are not asked.
func (c *Compiler) defines(name string, owners ...string) bool {
	return slices.ContainsFunc(owners, func(o string) bool { k := c.classes[o]; return k != nil && k.Methods[name] != nil })
}

// yieldsOnly: d gives its block to nothing that could run it with another self.
func yieldsOnly(d *parser.DefNode) bool {
	if d.Parameters == nil {
		return true
	}
	b := amperParam(d.Parameters)
	if b == nil {
		return true
	}
	if b.Name == nil {
		return false
	}
	return !walkNode(d.Body, func(n parser.Node) (bool, bool) {
		if call, ok := n.(*parser.CallNode); ok && call.Name == "call" && call.Block == nil {
			if r, ok := call.Receiver.(*parser.LocalVariableReadNode); ok && r.Name == *b.Name {
				return call.Arguments != nil && anyNode(call.Arguments, func(x parser.Node) bool { return varName(x) == *b.Name }), false
			}
		}
		r, ok := n.(*parser.LocalVariableReadNode)
		return ok && r.Name == *b.Name, true
	})
}

// blockCtx is the self a call's literal block runs with.
func (t *topIvars) blockCtx(x *parser.CallNode, at topCtx) topCtx {
	k, _ := x.Receiver.(*parser.ConstantReadNode)
	switch {
	case x.Name == "new" && k != nil && topKeepsSelf[k.Name]:
		return at
	case selfChangingBlocks[x.Name]:
	case x.Receiver != nil || mainSelfCalls[x.Name]:
		return at
	case t.defs[x.Name] != nil && t.defs[x.Name].yields:
		return at
	}
	return topCtx{other: fmt.Sprintf("the block of `%s` on line %d may run with another self", x.Name, t.file.line(x.Location.StartOffset))}
}

// walk visits each child slot of the node v points to.
func (t *topIvars) walk(v reflect.Value, at topCtx) {
	if !v.IsValid() || v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return
	}
	s := v.Elem()
	for i := range s.NumField() {
		fv := s.Field(i)
		switch {
		case !fv.CanSet():
		case fv.Type() == nodeIface:
			t.visit(fv, at)
		case fv.Kind() == reflect.Pointer && fv.Type().Implements(nodeIface):
			t.walk(fv, at)
		case fv.Kind() == reflect.Slice && fv.Type().Elem() == nodeIface:
			for j := range fv.Len() {
				t.visit(fv.Index(j), at)
			}
		}
	}
}

func (t *topIvars) visit(slot reflect.Value, at topCtx) {
	n, _ := slot.Interface().(parser.Node)
	if n == nil || reflect.ValueOf(n).IsNil() {
		return
	}
	main := at.other == "" && at.def == nil
	if main && t.change {
		t.loopTarget(n)
		if d, ok := n.(*parser.DefinedNode); ok {
			if name := t.sharedRead(d.Value); name != "" {
				slot.Set(reflect.ValueOf(topDefined(d, name)))
				return
			}
		}
		if r := t.accessor(n); r != nil {
			slot.Set(reflect.ValueOf(r))
			n = r
		}
	}
	if r, ok := n.(*parser.InstanceVariableReadNode); ok && t.change && at.def != nil && !t.set[r.Name] {
		slot.Set(reflect.ValueOf(&parser.NilNode{Location: r.Location}))
		return
	}
	switch x := n.(type) {
	case *parser.DefNode:
		t.def(x, at)
		return
	case *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
		t.walk(reflect.ValueOf(n), topCtx{other: fmt.Sprintf("the class or module on line %d calls it", t.file.line(n.GetLocation().StartOffset)), own: ownDefs(n)})
		return
	case *parser.SelfNode:
		if at.def != nil {
			at.def.self = "`self`"
		}
	case *parser.AliasMethodNode:
		t.taint(x.OldName, "it is aliased")
		t.taint(x.NewName, "it is aliased")
	case *parser.CallNode:
		if r := t.byName(x); main && t.change && r != nil {
			slot.Set(reflect.ValueOf(r))
			x = r
		}
		t.call(x, at)
		return
	}
	if !t.change {
		t.note(n, at)
	}
	t.walk(reflect.ValueOf(n), at)
}

func (t *topIvars) def(x *parser.DefNode, at topCtx) {
	d := t.defs[x.Name]
	switch {
	case d != nil && d.node == x:
		t.walk(reflect.ValueOf(x), topCtx{def: d})
	case at.own == nil && d != nil: // in an `if`, another method or a block: which one a call reaches is not known
		d.other = "it is defined twice"
	default:
		t.walk(reflect.ValueOf(x), topCtx{other: cmp.Or(at.other, "a method that is not a top-level statement calls it"), own: at.own})
	}
}

// ownDefs are the methods a class body defines: a call of one there is the class's.
func ownDefs(n parser.Node) map[string]bool {
	own := map[string]bool{}
	anyNode(n, func(x parser.Node) bool {
		if d, ok := x.(*parser.DefNode); ok {
			own[d.Name] = true
		}
		return false
	})
	return own
}

func (t *topIvars) taint(name parser.Node, why string) {
	if s, ok := name.(*parser.SymbolNode); ok {
		if d := t.defs[s.Unescaped.Value]; d != nil && d.other == "" {
			d.other = why
		}
	}
}

// call notes or rewrites a call, then walks its parts; its block may have another self.
func (t *topIvars) call(x *parser.CallNode, at topCtx) {
	_, onSelf := x.Receiver.(*parser.SelfNode)
	bare := x.Receiver == nil || onSelf
	args := callArgs(x)
	if t.change {
		t.retarget(x, bare, args, at)
	} else {
		t.noteCall(x, bare, args, at)
	}
	if !onSelf {
		t.visit(reflect.ValueOf(x).Elem().FieldByName("Receiver"), at)
	}
	t.walk(reflect.ValueOf(x.Arguments), at)
	if x.Block == nil {
		return
	}
	in := at
	if _, lit := x.Block.(*parser.BlockNode); lit {
		in = t.blockCtx(x, at)
	}
	t.visit(reflect.ValueOf(x).Elem().FieldByName("Block"), in)
}

func (t *topIvars) noteCall(x *parser.CallNode, bare bool, args []parser.Node, at topCtx) {
	refer := func(name string) {
		d := t.defs[name]
		switch {
		case d == nil || at.own[name]:
		case at.other != "":
			d.other = cmp.Or(d.other, at.other)
		case at.def != nil:
			at.def.calls[name] = true
		}
	}
	sym, _ := firstArg(args).(*parser.SymbolNode)
	switch {
	case bare && topReflect[x.Name]:
		if at.other == "" && at.def == nil {
			t.reflect = true
			if x.Name == "instance_variable_set" && sym != nil {
				name := sym.Unescaped.Value
				t.mains[name], t.set[name], t.written[name] = true, true, true
			}
		}
		if at.def != nil {
			at.def.self = "`" + x.Name + "`"
		}
	case bare && topByName[x.Name] && sym != nil:
		refer(sym.Unescaped.Value)
	case topByName[x.Name] || topRenames[x.Name]:
		for _, a := range args {
			t.taint(a, fmt.Sprintf("`%s` on line %d names it", x.Name, t.file.line(x.Location.StartOffset)))
			if d, ok := a.(*parser.DefNode); ok && t.defs[d.Name] != nil {
				t.defs[d.Name].other = "it is defined twice"
			}
		}
	}
	if !bare {
		return
	}
	refer(x.Name)
	if at.def != nil && topSelfish[x.Name] && t.defs[x.Name] == nil {
		at.def.self = "`" + x.Name + "`"
	}
	if x.Name == "extend" && at.other == "" && at.def == nil {
		for _, d := range t.defs {
			d.other = cmp.Or(d.other, fmt.Sprintf("main is extended on line %d", t.file.line(x.Location.StartOffset)))
		}
	}
}

// retarget sends a call main makes of a moved def, or of its ivars by name, to the object.
func (t *topIvars) retarget(x *parser.CallNode, bare bool, args []parser.Node, at topCtx) {
	if !bare || at.other != "" || at.def != nil && at.def.moved { // a moved def's self is the object
		return
	}
	name := x.Name
	if sym, ok := firstArg(args).(*parser.SymbolNode); ok && topByName[name] {
		name = sym.Unescaped.Value
	}
	if d := t.defs[name]; d != nil && d.moved || at.def == nil && topReflect[x.Name] {
		x.Receiver = topConst(x.Location)
	}
}

// note records an ivar's use: main's, or a top-level def's.
func (t *topIvars) note(n parser.Node, at topCtx) {
	if at.other != "" {
		return
	}
	name, write := ivarUse(n)
	left := name != "" // parse time left it an ivar: no top-level statement writes it
	if !left {
		name = mainLocal(n)
		_, read := n.(*parser.LocalVariableReadNode)
		write = name != "" && !read
	}
	if name == "" {
		name = t.file.mainNils[nilOf(n)]
	}
	t.set[name] = t.set[name] || write
	switch {
	case name == "":
	case at.def != nil:
		at.def.ivars[name] = true
	default:
		t.mains[name] = true
		t.written[name] = t.written[name] || write
		if left {
			t.shared[name] = true
		}
		if ann := t.file.trailingAnnotation(n); ann != "" && t.anns[name] == "" {
			if _, whole := n.(*parser.LocalVariableWriteNode); whole {
				t.anns[name] = ann
			}
		}
	}
}

func nilOf(n parser.Node) *parser.NilNode {
	x, _ := n.(*parser.NilNode)
	return x
}

// mainLocal is the `@x` a local node stands for (lowerMainIvars), or "".
func mainLocal(n parser.Node) string {
	name := ""
	switch x := n.(type) {
	case *parser.LocalVariableReadNode:
		name = x.Name
	case *parser.LocalVariableWriteNode:
		name = x.Name
	case *parser.LocalVariableOperatorWriteNode:
		name = x.Name
	case *parser.LocalVariableOrWriteNode:
		name = x.Name
	case *parser.LocalVariableAndWriteNode:
		name = x.Name
	case *parser.LocalVariableTargetNode:
		name = x.Name
	}
	if !strings.HasPrefix(name, "@") {
		return ""
	}
	return name
}

func topConst(loc parser.Location) parser.Node {
	return &parser.ConstantReadNode{Location: loc, Name: mainObject}
}

func topReader(name string) string { return "__iv_" + strings.TrimPrefix(name, "@") }

// attrIvar is the ivar an attr_accessor's reader or writer of the name stands for.
func attrIvar(name string) string {
	return "@" + strings.TrimPrefix(strings.TrimSuffix(name, "="), "__iv_")
}

// sharedRead is the shared ivar n reads, or "".
func (t *topIvars) sharedRead(n parser.Node) string {
	name := ""
	switch x := n.(type) {
	case *parser.LocalVariableReadNode:
		name = mainLocal(x)
	case *parser.InstanceVariableReadNode:
		name = x.Name
	case *parser.NilNode:
		name = t.file.mainNils[x]
	}
	if !t.shared[name] {
		return ""
	}
	return name
}

// topDefined is `defined?(@x)`: whether the object's is assigned.
func topDefined(d *parser.DefinedNode, name string) parser.Node {
	loc := d.Location
	ask := &parser.CallNode{Location: loc, Receiver: topConst(loc), Name: "instance_variable_defined?", MessageLoc: &loc,
		Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{&parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: name}}}}}
	str := &parser.StringNode{Location: loc, Unescaped: parser.RubyString{Value: "instance-variable"}}
	return &parser.IfNode{Location: loc, Predicate: ask, Statements: &parser.StatementsNode{Location: loc, Body: []parser.Node{str}}}
}

// accessor is a statement's use of a shared ivar as a call on the object, nil for any other node.
func (t *topIvars) accessor(n parser.Node) parser.Node {
	if name := t.sharedRead(n); name != "" {
		if _, null := n.(*parser.NilNode); null && t.file.mainNilDefined[nilOf(n)] {
			return topDefined(&parser.DefinedNode{Location: n.GetLocation()}, name)
		}
		loc := n.GetLocation()
		return &parser.CallNode{Location: loc, Receiver: topConst(loc), Name: topReader(name), MessageLoc: &loc}
	}
	name, _ := ivarUse(n)
	if name = cmp.Or(name, mainLocal(n)); !t.shared[name] {
		return nil
	}
	loc := n.GetLocation()
	recv, rd := topConst(loc), topReader(name)
	write := func(v parser.Node) parser.Node {
		return &parser.CallNode{Location: loc, Receiver: recv, Name: rd + "=", MessageLoc: &loc, Arguments: &parser.ArgumentsNode{Location: v.GetLocation(), Arguments: []parser.Node{v}}}
	}
	or := func(op parser.Location, v parser.Node) parser.Node {
		return &parser.CallOrWriteNode{Location: loc, Receiver: recv, MessageLoc: &loc, ReadName: rd, WriteName: rd + "=", OperatorLoc: op, Value: v}
	}
	and := func(op parser.Location, v parser.Node) parser.Node {
		return &parser.CallAndWriteNode{Location: loc, Receiver: recv, MessageLoc: &loc, ReadName: rd, WriteName: rd + "=", OperatorLoc: op, Value: v}
	}
	with := func(op string, at parser.Location, v parser.Node) parser.Node {
		return &parser.CallOperatorWriteNode{Location: loc, Receiver: recv, MessageLoc: &loc, ReadName: rd, WriteName: rd + "=", BinaryOperator: op, BinaryOperatorLoc: at, Value: v}
	}
	switch x := n.(type) {
	case *parser.LocalVariableWriteNode:
		return write(x.Value)
	case *parser.InstanceVariableWriteNode:
		return write(x.Value)
	case *parser.LocalVariableOrWriteNode:
		return or(x.OperatorLoc, x.Value)
	case *parser.InstanceVariableOrWriteNode:
		return or(x.OperatorLoc, x.Value)
	case *parser.LocalVariableAndWriteNode:
		return and(x.OperatorLoc, x.Value)
	case *parser.InstanceVariableAndWriteNode:
		return and(x.OperatorLoc, x.Value)
	case *parser.LocalVariableOperatorWriteNode:
		return with(x.BinaryOperator, x.BinaryOperatorLoc, x.Value)
	case *parser.InstanceVariableOperatorWriteNode:
		return with(x.BinaryOperator, x.BinaryOperatorLoc, x.Value)
	case *parser.LocalVariableTargetNode, *parser.InstanceVariableTargetNode:
		return &parser.CallTargetNode{Location: loc, Receiver: recv, Name: rd + "=", MessageLoc: loc}
	}
	return nil
}

// loopTarget gives `for @x in xs` and `rescue => @x` a local of their own, which the body then assigns to @x.
func (t *topIvars) loopTarget(n parser.Node) {
	var slot *parser.Node
	var body **parser.StatementsNode
	switch x := n.(type) {
	case *parser.ForNode:
		slot, body = &x.Index, &x.Statements
	case *parser.BeginNode:
		for r := x.RescueClause; r != nil; r = r.Subsequent {
			t.loopTarget(r)
		}
		return
	case *parser.RescueNode:
		slot, body = &x.Reference, &x.Statements
	default:
		return
	}
	at, ok := (*slot).(*parser.LocalVariableTargetNode)
	if !ok || !t.shared[mainLocal(at)] {
		return
	}
	name := "__at_" + strings.TrimPrefix(at.Name, "@")
	if !slices.Contains(t.file.Root.Locals, name) {
		t.file.Root.Locals = append(t.file.Root.Locals, name)
	}
	*slot = &parser.LocalVariableTargetNode{Location: at.Location, Name: name, Depth: at.Depth}
	set := &parser.LocalVariableWriteNode{Location: at.Location, Name: at.Name, Depth: at.Depth, NameLoc: at.Location,
		Value: &parser.LocalVariableReadNode{Location: at.Location, Name: name, Depth: at.Depth}}
	if *body == nil {
		*body = &parser.StatementsNode{Location: at.Location}
	}
	(*body).Body = append([]parser.Node{set}, (*body).Body...)
}

// rewrite moves f's defs into the object, where the first one stood, and sends what main does with them there.
func (t *topIvars) rewrite(f *File) {
	t.walk(reflect.ValueOf(f.Root), topCtx{})
	f.Root.Locals = slices.DeleteFunc(f.Root.Locals, func(n string) bool { return t.shared[n] })
	defs := &parser.StatementsNode{}
	var body []parser.Node
	for _, st := range f.Root.Statements.Body {
		d, ok := st.(*parser.DefNode)
		if !ok || t.defs[d.Name] == nil || t.defs[d.Name].node != d || !t.defs[d.Name].moved {
			body = append(body, st)
			continue
		}
		if len(defs.Body) == 0 {
			defs.Location = d.Location
			body = append(body, &parser.ClassNode{Location: d.Location, ConstantPath: &parser.ConstantReadNode{Location: d.Location, Name: mainClass}, Name: mainClass, Body: defs})
		}
		defs.Body = append(defs.Body, d)
	}
	f.Root.Statements.Body = body
}

// declareTopIvars gives the object's class what main's statements reach its ivars by, as attr_accessor's defs.
func (c *Compiler) declareTopIvars() {
	t := c.topIvars
	if t == nil {
		return
	}
	cls := c.classes[mainClass]
	at := &parser.CallNode{Location: t.first.Root.Location}
	at.Location.Length = 0
	defs := cls.MethodList
	cls.MethodList = nil
	defer func() { cls.MethodList = append(cls.MethodList, defs...) }() // an attr_accessor leads its class: discovery sees its reader first, so what may be nil is
	for _, n := range slices.Sorted(maps.Keys(t.shared)) {
		kind := attrReader
		if t.written[n] {
			kind = attrAccessor
		}
		if t.mains[n] || t.erb {
			c.addIvarAttr(t.first, cls, at, kind, topReader(n), n, nil, false, nil)
		}
		if ann := t.anns[n]; ann != "" {
			ty, err := rbs.ParseType(ann)
			if err != nil {
				c.errorf(t.first, at, "%s's `#: %s` is not a type: %v", n, ann, err)
			}
			cls.ivarDecls = append(cls.ivarDecls, ivarDecl{name: n, rbs: ty, line: 1})
		}
	}
}

// lowerTopSnippet sends an ERB template's use of main's shared ivars and moved defs to the object.
func (c *Compiler) lowerTopSnippet(f *File) {
	if t := c.topIvars; t != nil {
		t.file = f
		t.walk(reflect.ValueOf(f.Root), topCtx{})
	}
}

// byName is main's `instance_variable_get(:@x)` or `_set(:@x, v)` of a shared ivar as its accessor, else nil.
func (t *topIvars) byName(x *parser.CallNode) *parser.CallNode {
	args := callArgs(x)
	sym, ok := firstArg(args).(*parser.SymbolNode)
	if _, self := x.Receiver.(*parser.SelfNode); !ok || x.Receiver != nil && !self || !t.shared[sym.Unescaped.Value] {
		return nil
	}
	loc, rd := x.Location, topReader(sym.Unescaped.Value)
	switch {
	case x.Name == "instance_variable_get" && len(args) == 1:
		return &parser.CallNode{Location: loc, Receiver: topConst(loc), Name: rd, MessageLoc: &loc}
	case x.Name == "instance_variable_set" && len(args) == 2:
		return &parser.CallNode{Location: loc, Receiver: topConst(loc), Name: rd + "=", MessageLoc: &loc, Arguments: &parser.ArgumentsNode{Location: args[1].GetLocation(), Arguments: args[1:]}}
	}
	return nil
}

// noteEarly finds the ivars the program's first statements assign, up to the first that may run code reading one.
func (t *topIvars) noteEarly(files []*File) {
	t.early = map[string]bool{}
	reads := func(n parser.Node) bool {
		return anyNode(n, func(x parser.Node) bool {
			if call, ok := x.(*parser.CallNode); ok {
				return t.defs[call.Name] != nil || topByName[call.Name] || topReflect[call.Name]
			}
			name := mainLocal(x)
			if name == "" {
				name, _ = ivarUse(x)
			}
			return t.shared[name] && !t.early[name]
		})
	}
	runs := func(n parser.Node) bool {
		switch n.(type) {
		case *parser.DefNode, *parser.ClassNode, *parser.ModuleNode: // no class body runs a moved def
			return false
		}
		return true
	}
	for _, f := range files {
		if f != t.first && slices.ContainsFunc(f.Root.Statements.Body, func(n parser.Node) bool { return runs(n) && reads(n) }) {
			return // when it is required, it reads one
		}
	}
	for _, st := range t.first.Root.Statements.Body {
		if w, ok := st.(*parser.LocalVariableWriteNode); ok && t.shared[mainLocal(w)] && !reads(w.Value) {
			t.early[w.Name] = true
			continue
		}
		if runs(st) && reads(st) {
			return
		}
	}
}

// mayBeUnset: a statement or a def may read main's ivar before it is assigned.
func (c *Compiler) mayBeUnset(owner *Class, name string) bool {
	return c.topIvars != nil && owner.RubyName == mainClass && !c.topIvars.early[name]
}
