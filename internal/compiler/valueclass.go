package compiler

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// valueKind is which of Struct.new / Data.define declared a value class.
type valueKind uint8

const (
	valueStruct valueKind = iota
	valueData
)

// String is the Ruby-facing name: it prints into errors and the generated inspect/pp text.
func (k valueKind) String() string {
	if k == valueData {
		return "data"
	}
	return "struct"
}

// superName is the core class a value class inherits from.
func (k valueKind) superName() string {
	if k == valueData {
		return "Data"
	}
	return "Struct"
}

// valueSpec is what a Struct.new / Data.define class declared.
type valueSpec struct {
	members  []string // in order
	kind     valueKind
	kwInit   bool // Struct.new(..., keyword_init: true): new takes keywords only
	inferred bool // a Struct whose members take their types from its `new` calls and writers (decision 358)
}

// classLiteralRecv is the class constant a receiver names without running
// code: the constant, a parenthesised one, or a literal Array's element at a
// literal index when every element is a constant or a literal (decision 555).
func classLiteralRecv(n parser.Node) *parser.ConstantReadNode {
	switch x := n.(type) {
	case *parser.ConstantReadNode:
		return x
	case *parser.ParenthesesNode:
		if st := soleStmt(x.Body); st != nil {
			return classLiteralRecv(st)
		}
	case *parser.CallNode:
		arr, ok := x.Receiver.(*parser.ArrayNode)
		args := callArgs(x)
		if x.Name != "[]" || !ok || len(args) != 1 || x.Block != nil {
			return nil
		}
		idx, ok := args[0].(*parser.IntegerNode)
		if !ok {
			return nil
		}
		for _, e := range arr.Elements {
			if _, isConst := e.(*parser.ConstantReadNode); !isConst && !isLiteral(e) {
				return nil
			}
		}
		i := int(idx.Value)
		if i < 0 {
			i += len(arr.Elements)
		}
		if i < 0 || i >= len(arr.Elements) {
			return nil
		}
		return classLiteralRecv(arr.Elements[i])
	}
	return nil
}

// valueClass recognizes `Struct.new(...)` and `Data.define(...)`.
func valueClass(n parser.Node) (*parser.CallNode, valueKind) {
	call, ok := n.(*parser.CallNode)
	if !ok {
		return nil, valueStruct
	}
	r := classLiteralRecv(call.Receiver)
	switch {
	case r == nil:
	case r.Name == "Struct" && call.Name == "new":
		return call, valueStruct
	case r.Name == "Data" && call.Name == "define":
		return call, valueData
	}
	return nil, valueStruct
}

// collectValueClass declares `Name = Struct.new(:a, :b) do ... end` or
// `Name = Data.define(...)` as a class. Member types come from a `#: T`
// after each member on its own line (rbs-inline's form), or a trailing
// `#: [A, B]` on the assignment. The generated members are written as Ruby
// and parsed; they and the block body live in the outer lexical scope, as
// a block does not open a constant scope in Ruby.
func (c *Compiler) collectValueClass(ctx context.Context, f *File, n *parser.ConstantWriteNode, call *parser.CallNode, kind valueKind, scope []*Class) {
	c.collectValueClassAs(ctx, f, n, call, kind, scope, false)
}

// valueClassAt is valueClass, or `Base.new(:a, :b)` where Base is a class over Struct with no members of its own (`class Base < Struct`): MRI
// makes the struct class a subclass of Base (decision 624).
func (c *Compiler) valueClassAt(f *File, n parser.Node, scope []*Class) (*parser.CallNode, valueKind) {
	if call, kind := valueClass(n); call != nil {
		return call, kind
	}
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != "new" || f.isPrelude() || len(callArgs(call)) == 0 {
		return nil, valueStruct
	}
	for _, a := range callArgs(call) { // cheap, and first: most `X.new(...)` are no struct class
		switch a.(type) {
		case *parser.SymbolNode, *parser.StringNode, *parser.KeywordHashNode:
		default:
			return nil, valueStruct
		}
	}
	if len(c.structBases(f, call, scope)) == 0 {
		return nil, valueStruct
	}
	return call, valueStruct
}

// structBases is call's receiver and its superclasses below Struct, nearest first, when they lead to Struct and none has members; nil otherwise.
func (c *Compiler) structBases(f *File, call *parser.CallNode, scope []*Class) []*Class {
	switch call.Receiver.(type) {
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
	default:
		return nil
	}
	cls, _ := c.lookupConst(f, call.Receiver, scope)
	var out []*Class
	for cls != nil && cls.value == nil && !cls.IsModule && !slices.Contains(out, cls) {
		if cls.RubyName == "Struct" {
			return out
		}
		r := cls.superRef
		if r == nil {
			return nil
		}
		out = append(out, cls)
		cls, _ = c.lookupConst(r.file, r.node, r.scope)
	}
	return nil
}

// addBaseDefs gives cls its own copy of the instance methods bases define. MRI looks a struct's method up on it, then on Base, then on Struct, while the
// members' helpers rugaroo generates sit on cls itself, below Base: without the copy they would win over Base's, and Base's super would find nothing.
func (c *Compiler) addBaseDefs(cls *Class, bases []*Class) {
	from := map[string]*Class{}
	var defs []*Method
	for _, b := range bases {
		for _, m := range b.MethodList {
			if m.Node == nil || m.Kind != kindDef {
				continue
			}
			if o := from[m.Name]; o != nil && o != b {
				c.errorAt(m.srcPos, "%s and %s, both under a struct class of %s, define %s; only one may (decision 624)", b.RubyName, o.RubyName, cls.RubyName, m.Name)
			}
			from[m.Name] = b
			defs = append(defs, m)
		}
	}
	for _, m := range defs {
		c.addMethod(m.File, cls, m.Node, m.Private, m.Scope)
	}
}

// keepOverridden keeps each method of gen that cls has another def of now under a hidden private name, where that def's super finds it.
func keepOverridden(cls *Class, gen []*Method, tag string) {
	for _, g := range gen {
		m := cls.Methods[g.Name]
		if m == nil || m == g || g.Kind != kindDef { // nil: the block undef'd it
			continue
		}
		m.structDef = g
		g.Name, g.GoName, g.Private = "__"+tag+"_"+g.Name, g.GoName+"_"+tag, true
		cls.Methods[g.Name] = g
		cls.MethodList = append(cls.MethodList, g)
	}
}

// structNameArg refuses Struct.new's leading String, MRI's class name under Struct, where Data takes a String member.
func (c *Compiler) structNameArg(f *File, a parser.Node, kind valueKind, first bool) {
	if s, str := a.(*parser.StringNode); str && kind == valueStruct && first {
		c.errorf(f, a, "Struct.new with a class name (Struct::%s) is not supported; assign the class to a constant", s.Unescaped.Value)
	}
}

// collectValueClassAs is collectValueClass; hidden: no constant names the class (a bare `Struct.new(:a)`, a `< Struct.new(:a)` super).
func (c *Compiler) collectValueClassAs(ctx context.Context, f *File, n *parser.ConstantWriteNode, call *parser.CallNode, kind valueKind, scope []*Class, hidden bool) {
	members := make([]string, 0, len(callArgs(call)))
	syms := make([]parser.Node, 0, len(callArgs(call)))
	kwInit := "nil"
	for _, a := range callArgs(call) {
		if kw, ok := a.(*parser.KeywordHashNode); ok && kind == valueStruct && len(kw.Elements) == 1 { // `keyword_init: true` (decision 189)
			if as, ok := kw.Elements[0].(*parser.AssocNode); ok {
				if k, ok := as.Key.(*parser.SymbolNode); ok && k.Unescaped.Value == "keyword_init" {
					switch as.Value.(type) {
					case *parser.TrueNode:
						kwInit = "true"
					case *parser.FalseNode:
						kwInit = "false"
					case *parser.NilNode:
					default:
						c.errorf(f, a, "keyword_init must be true, false or nil")
					}
					continue
				}
			}
		}
		c.structNameArg(f, a, kind, len(syms) == 0)
		m, ok := c.memberSymbol(f, a, scope)
		if !ok {
			c.errorf(f, a, "%s members must be symbols", kind)
		}
		if !isIdentMethod(m) || strings.HasSuffix(m, "?") || strings.HasSuffix(m, "!") { // it is spliced into generated Ruby (`@m`, `self.m`)
			c.errorf(f, a, "%s member :%q is not a valid member name (letters, digits and _ only)", kind, m)
		}
		members = append(members, m)
		syms = append(syms, a)
	}
	if len(syms) != len(callArgs(call)) {
		trimmed := *call
		trimmed.Arguments = &parser.ArgumentsNode{Location: call.Arguments.Location, Arguments: syms}
		call = &trimmed
	}
	fromNew := c.membersFromNew(f, n, kind, kwInit, len(members))
	types, annotated := c.memberTypes(f, n, call, members, fromNew)
	inferred := fromNew && !annotated
	full := qualify(scope, n.Name)
	line := f.line(n.Location.StartOffset)
	declare := c.declareClass
	if hidden {
		declare = c.declareHidden
	}
	cls := declare(f, full, line, false)
	if hidden {
		cls.Display = fmt.Sprintf("#<Class:%s:%d>", f.Name, line)
	}
	cls.superRef = &constRef{node: &parser.ConstantReadNode{Name: kind.superName()}, file: f}
	bases := c.structBases(f, call, scope)
	if kind == valueStruct && len(bases) > 0 {
		cls.superRef = &constRef{node: call.Receiver, scope: scope, file: f}
	}
	// ponytail: a base's own each (Faraday::Options' yields name and value) does not answer Enumerable's one-element each, so such a class has no Enumerable
	baseEach := slices.ContainsFunc(bases, func(b *Class) bool { return b.Methods["each"] != nil })
	cls.value = &valueSpec{members: members, kind: kind, kwInit: kwInit == "true", inferred: inferred}
	label := "internal error: generated " + kind.String() + " does not parse"
	sf := c.synthFile(ctx, f, n, label, valueClassSource(kind, full, members, types, kwInit, inferred, blockKwInit(call), baseEach), synthOpt{Origin: f.synthOrigin(), Pad: line - 1, Pin: true, NoPath: true})
	sf.valueGen = true
	gen, ok := sf.Root.Statements.Body[0].(*parser.ClassNode)
	if !ok {
		c.errorf(f, n, "%s: no class generated", label)
	}
	c.collectBody(ctx, sf, cls, gen.Body, scope, false)
	for _, m := range cls.MethodList {
		m.valueGen = true
		// a writer no call types is untyped silently, as attr_writer's (decision 179)
		m.attrWriter = inferred && strings.HasSuffix(m.Name, "=") && slices.Contains(members, strings.TrimSuffix(m.Name, "="))
	}
	if len(bases) > 0 {
		gen := slices.Clone(cls.MethodList)
		c.addBaseDefs(cls, bases)
		keepOverridden(cls, gen, "struct")
	}
	if bn, ok := call.Block.(*parser.BlockNode); ok && bn.Body != nil {
		gen := slices.Clone(cls.MethodList)
		c.collectBody(ctx, f, cls, bn.Body, scope, false)
		// MRI defines the accessors on the new class but the rest on
		// Struct/Data, so a block def overrides those and super reaches
		// them: keep each one under a hidden private name.
		tag := "struct"
		if len(bases) > 0 {
			tag = "base"
		}
		keepOverridden(cls, gen, tag)
	}
}

// memberTypes reads member types: one `#: T` per member line, else a
// trailing `#: [A, B]` tuple on the assignment; annotated is false when there is neither.
func (c *Compiler) memberTypes(f *File, n *parser.ConstantWriteNode, call *parser.CallNode, members []string, fromNew bool) (types []rbs.Type, annotated bool) {
	args := callArgs(call)
	perLine := true
	types = make([]rbs.Type, len(members))
	for i, a := range args {
		ln := f.line(a.GetLocation().StartOffset)
		t, ok := f.trailing[ln]
		if !ok || ln == f.line(n.Location.StartOffset) || (i > 0 && ln == f.line(args[i-1].GetLocation().StartOffset)) {
			perLine = false
			break
		}
		rt, err := rbs.ParseType(t)
		if err != nil {
			c.errorf(f, a, "%v", err)
		}
		types[i] = rt
	}
	if perLine {
		return types, true
	}
	ann := f.trailingAnnotation(n)
	if ann == "" { // untyped members, as gem code's (decision 172): rack's `MultipartInfo = Struct.new :params, :tmp_files`
		if !c.gemFile(f) && !fromNew {
			c.warn(f, n, "%s's members are untyped; give them types (`:a, #: T` per line, or `#: [A, B]` after the definition) for static calls (decision 179)", n.Name)
		}
		for i := range types {
			types[i] = rbs.Untyped{}
		}
		return types, false
	}
	t, err := rbs.ParseType(ann)
	tup, ok := t.(rbs.Tuple)
	if err != nil || !ok || len(tup.Elems) != len(members) {
		c.errorf(f, n, "`#: %s` must be a %d-element tuple of member types", ann, len(members))
	}
	return tup.Elems, true
}

// namesEach reports a member named as a method Enumerable calls on self.
func namesEach(members []string) bool {
	return slices.Contains(members, "each") || slices.Contains(members, "to_a")
}

// valueClassSource is the Ruby for a Struct's or Data's generated members.
func valueClassSource(kind valueKind, full string, members []string, types []rbs.Type, kwInit string, inferred, ownKwInit, ownEach bool) string {
	var b strings.Builder
	b.WriteString("class GeneratedValueClass\n")
	if kind == valueStruct {
		// MRI's Struct includes Enumerable over its values. Here each struct class does: through the Struct base, the
		// generated to_h's Symbol keys would fail the override check against Enumerable#to_h.
		if !ownEach && !namesEach(members) { // Enumerable calls both on self, so a member of either name has no Enumerable (ponytail: MRI's would call the accessor)
			b.WriteString("  include Enumerable #[untyped]\n")
		}
		fmt.Fprintf(&b, "  #: () -> bool?\n  def self.keyword_init? = %s\n", kwInit)
	}
	for i, m := range members {
		if slices.Contains(members[:i], m) { // a duplicate member raises at run time; declare its accessors once
			continue
		}
		if inferred {
			fmt.Fprintf(&b, "  attr_reader :%s\n  def %s=(__v)\n    raise FrozenError, \"can't modify frozen #{self.class}: #{inspect}\" if __frozen_flag?\n    @%s = __v\n  end\n", m, m, m)
			continue
		}
		fmt.Fprintf(&b, "  attr_reader :%s #: %s\n", m, types[i])
		if kind == valueStruct { // a writer, not attr_writer: a frozen struct raises, as MRI's
			fmt.Fprintf(&b, "  #: (%s) -> %s\n  def %s=(__v)\n    raise FrozenError, \"can't modify frozen #{self.class}: #{inspect}\" if __frozen_flag?\n    @%s = __v\n  end\n", types[i], types[i], m, m)
		}
	}
	// A struct's trailing nilable members may be omitted (Ruby fills in
	// nil); every Data member is required.
	firstOpt := len(members)
	for kind == valueStruct && !inferred && firstOpt > 0 && nilableRBS(types[firstOpt-1]) {
		firstOpt--
	}
	// Parameters are __v0, __v1, ... and members are read as @m (MRI reads the slot, whatever accessor the class defines over it), so
	// a member may be named like a keyword (:end) or like a generated
	// parameter (:other).
	sigs := make([]string, len(members))
	params := make([]string, len(members))
	vars := make([]string, len(members))
	syms := make([]string, len(members))
	reads := make([]string, len(members))
	eqs := make([]string, len(members))
	insp := make([]string, len(members))
	pairs := make([]string, len(members))
	for i, m := range members {
		vars[i] = fmt.Sprintf("__v%d", i)
		sigs[i], params[i] = types[i].String(), vars[i]
		if i >= firstOpt {
			sigs[i], params[i] = "?"+sigs[i], vars[i]+" = nil"
		}
		syms[i] = ":" + m
		reads[i] = "@" + m
		eqs[i] = "self." + m + " == __other." + m
		if kind == valueStruct && !scalarMember(types[i]) { // a Struct can hold itself: a member that could lead back compares through StructEq.same (decision 407)
			eqs[i] = "::StructEq.same(self." + m + ", __other." + m + ")"
		}
		insp[i] = m + "=#{@" + m + ".inspect}"
		pairs[i] = m + ": @" + m
	}
	if !inferred {
		fmt.Fprintf(&b, "  #: (%s) -> void\n", strings.Join(sigs, ", "))
	}
	fmt.Fprintf(&b, "  def initialize(%s)\n", strings.Join(params, ", "))
	for i, m := range members {
		fmt.Fprintf(&b, "    @%s = %s\n", m, vars[i])
	}
	if kind == valueData {
		b.WriteString("    __freeze_data\n")
	}
	b.WriteString("  end\n")
	fmt.Fprintf(&b, "  #: () -> ::Array[Symbol]\n  def self.members = [%s]\n", strings.Join(syms, ", "))
	// a member's accessor wins over a same-named helper, as in MRI; generated code calls the always-emitted `__` twins
	pub := func(name, src string) {
		if !slices.Contains(members, name) {
			b.WriteString(src)
		}
	}
	fmt.Fprintf(&b, "  #: () -> ::Array[Symbol]\n  def __members = [%s]\n", strings.Join(syms, ", "))
	pub("members", "  #: () -> ::Array[Symbol]\n  def members = __members\n")
	fmt.Fprintf(&b, "  #: () -> ::Hash[Symbol, untyped]\n  def __to_h = { %s }\n", strings.Join(pairs, ", "))
	pub("to_h", "  #: () -> ::Hash[Symbol, untyped]\n  def to_h = __to_h\n")
	// MRI's ==/eql? want the same class, not a subclass
	if len(eqs) == 0 {
		eqs = []string{"true"}
	}
	loops := kind == valueStruct && slices.ContainsFunc(types, func(t rbs.Type) bool { return !scalarMember(t) }) // some member could lead back to the struct (a scalar-only struct cannot, and keeps the plain code)
	if loops {                                                                                                    // a Struct can hold itself (x[:a] = x), so ==, eql? and hash stop at a pair or object already in progress, as MRI's
		fmt.Fprintf(&b, "  #: (untyped) -> bool\n  def ==(__other)\n    return false unless __other.is_a?(::%s)\n    return false unless __other.class.equal?(self.class)\n    %s\n  end\n", full, strings.Join(eqs, " && "))
		fmt.Fprintf(&b, "  #: (untyped) -> bool\n  def eql?(__other)\n    return false unless __other.is_a?(::%s)\n    return false unless __other.class.equal?(self.class)\n    return true if ::Struct.__rec_enter(1, self, __other)\n    begin\n      __to_h.eql?(__other.__to_h)\n    ensure\n      ::Struct.__rec_leave\n    end\n  end\n", full)
		pub("hash", "  #: () -> Integer\n  def hash = ::Struct.__hash_rec(self) { __to_h.hash }\n")
	} else {
		fmt.Fprintf(&b, "  #: (untyped) -> bool\n  def ==(__other)\n    return false unless __other.is_a?(::%s)\n    return false unless __other.class.equal?(self.class)\n    %s\n  end\n", full, strings.Join(eqs, " && "))
		fmt.Fprintf(&b, "  #: (untyped) -> bool\n  def eql?(__other)\n    return false unless __other.is_a?(::%s)\n    return false unless __other.class.equal?(self.class)\n    __to_h.eql?(__other.__to_h)\n  end\n", full)
		pub("hash", "  #: () -> Integer\n  def hash = __to_h.hash\n")
	}
	named := " #{__class_name}"
	if strings.Contains(full, anonPrefix) { // no name to print, unless a subclass's
		b.WriteString("  #: () -> ::String\n  def __named = __class_name.start_with?(\"#<\") ? \"\" : \" \" + __class_name\n")
		named = "#{__named}"
	}
	b.WriteString(inspectSource(kind, named, members, types, insp))
	pub("inspect", "  #: () -> ::String\n  def inspect = __inspect\n")
	pub("to_s", "  #: () -> ::String\n  def to_s = __inspect\n") // MRI's to_s is inspect's C function, not a call of the method
	// pp's Struct/Data layout (decision 113): the kind and the values, in members order
	fmt.Fprintf(&b, "  #: () -> ::String\n  def __pp_kind = %q\n", kind)
	fmt.Fprintf(&b, "  #: () -> ::Array[untyped]\n  def __pp_values = [%s]\n", strings.Join(reads, ", "))
	b.WriteString("  #: () -> ::Array[Symbol]\n  def __pp_members = __members\n")
	// MRI's deconstruct_keys: every member for nil, {} for more keys than members, else the requested keys up to the first non-member (decision 143)
	whens := make([]string, len(members))
	for i, m := range members {
		whens[i] = fmt.Sprintf("      when %s then __h[%s] = @%s\n", syms[i], syms[i], m)
	}
	if len(members) == 0 {
		whens = []string{"      when nil then return __h\n"} // no member names: the first key ends it
	}
	pub("deconstruct_keys", fmt.Sprintf("  #: (::Array[Symbol]?) -> ::Hash[Symbol, untyped]\n  def deconstruct_keys(__keys)\n    return __to_h if __keys.nil?\n"+
		"    __h = {} #: ::Hash[Symbol, untyped]\n    return __h if __keys.size > %d\n    __i = 0\n    while __i < __keys.size\n      case __keys.fetch(__i)\n%s      else return __h\n      end\n      __i += 1\n    end\n    __h\n  end\n",
		len(members), strings.Join(whens, "")))
	if kind == valueStruct {
		fmt.Fprintf(&b, "  #: () -> ::Array[untyped]\n  def __to_a = [%s]\n", strings.Join(reads, ", "))
		pub("to_a", "  #: () -> ::Array[untyped]\n  def to_a = __to_a\n")
		pub("values", "  #: () -> ::Array[untyped]\n  def values = __to_a\n")
		pub("deconstruct", "  #: () -> ::Array[untyped]\n  def deconstruct = __to_a\n")
		pub("size", fmt.Sprintf("  #: () -> Integer\n  def size = %d\n", len(members)))
		pub("length", fmt.Sprintf("  #: () -> Integer\n  def length = %d\n", len(members)))
		// each and each_pair answer self (untyped, so an override may answer anything), and blockless an Enumerator (decision 12's __name_enum)
		pub("each", "  #: () { (untyped) -> void } -> untyped\n  def each\n    __to_a.each { |__x| yield __x }\n    self\n  end\n")
		fmt.Fprintf(&b, "  #: () -> Enumerator[untyped]\n  def __each_enum = ::Struct.__enum_of(__to_a, self, \"each\")\n")
		pub("each_pair", "  #: () { ([Symbol, untyped]) -> void } -> untyped\n  def each_pair\n    __to_h.each { |__kv| yield __kv }\n    self\n  end\n")
		fmt.Fprintf(&b, "  #: () -> Enumerator[[Symbol, untyped]]\n  def __each_pair_enum = ::Struct.__enum_of(__to_h.to_a, self, \"each_pair\")\n")
		// [] and []= take a member's index, Symbol or String, with MRI's errors
		gets, sets := make([]string, 0, len(members)+1), make([]string, 0, len(members)+1)
		for _, m := range members {
			gets = append(gets, fmt.Sprintf("    when %q then @%s\n", m, m))
			sets = append(sets, fmt.Sprintf("    when %q then @%s = __v\n", m, m))
		}
		if len(members) == 0 {
			gets, sets = []string{"    when nil then nil\n"}, []string{"    when nil then nil\n"} // a case needs a when
		}
		index := fmt.Sprintf("      __i = __k < 0 ? __k + %d : __k\n      raise IndexError, \"offset #{__k} too small for struct(size:%d)\" if __i < 0\n      raise IndexError, \"offset #{__k} too large for struct(size:%d)\" if __i >= %d\n", len(members), len(members), len(members), len(members))
		fmt.Fprintf(&b, "  #: (Integer | Symbol | String) -> untyped\n  def [](__k)\n    if __k.is_a?(Integer)\n%s      return __to_a.fetch(__i)\n    end\n    case __k.to_s\n%s    else raise NameError, \"no member '#{__k}' in struct\"\n    end\n  end\n", index, strings.Join(gets, ""))
		fmt.Fprintf(&b, "  #: (Integer | Symbol | String, untyped) -> untyped\n  def []=(__k, __v)\n    raise FrozenError, \"can't modify frozen #{self.class}: #{inspect}\" if __frozen_flag?\n    __name = __k.to_s\n    if __k.is_a?(Integer)\n%s      __name = __members.fetch(__i).to_s\n    end\n    case __name\n%s    else raise NameError, \"no member '#{__k}' in struct\"\n    end\n    __v\n  end\n", index, strings.Join(sets, ""))
		extra := pub
		extra("values_at", "  #: (*Integer) -> ::Array[untyped]\n  def values_at(*__is) = __is.map { |__i| self[__i] }\n")
		extra("dig", fmt.Sprintf("  # @dynamic\n  #: (Integer | Symbol | String, *untyped) -> untyped\n  def dig(__k, *__rest)\n    return nil unless __k.is_a?(Integer) ? __k.between?(-%d, %d) : __members.include?(__k.to_sym)\n    __v = self[__k]\n    return __v if __rest.empty? || __v.nil?\n    return __v.dig(__rest.fetch(0)) if __rest.size == 1\n    __v.dig(__rest.fetch(0), __rest.fetch(1))\n  end\n", len(members), len(members)-1)) // ponytail: no splat into a dynamic call, so dig goes 3 deep; build the call per depth when deeper is needed
		extra("select", "  #: () { (untyped) -> bool } -> ::Array[untyped]\n  def select(&__blk) = __to_a.select(&__blk)\n")
		extra("filter", "  #: () { (untyped) -> bool } -> ::Array[untyped]\n  def filter(&__blk) = __to_a.select(&__blk)\n")
		b.WriteString(selectEnumsSource(members))
	} else {
		pub("deconstruct", fmt.Sprintf("  #: () -> ::Array[untyped]\n  def deconstruct = [%s]\n", strings.Join(reads, ", ")))
		// `with(k: v)` compiles to this: a copy of the receiver's class
		fmt.Fprintf(&b, "  #: (%s) -> ::%s\n  def __with(%s) = self.class.new(%s)\n", strings.Join(sigs, ", "), full, strings.Join(vars, ", "), newArgs(members, vars, ownKwInit))
	}
	// to_h { |name, value| } is the class's own twin, found before Enumerable's one-argument __to_h_block (decision 547); after the generated lines above, so they keep their numbers
	b.WriteString("  # @dynamic\n  #: () { (Symbol, untyped) -> untyped } -> ::Hash[untyped, untyped]\n  def __to_h_block\n    out = {} #: ::Hash[untyped, untyped]\n    __to_h.each do |__k, __x|\n      __r = yield(__k, __x)\n      __pair = Array.try_convert(__r)\n      raise TypeError, \"wrong element type #{__r.nil? || __r == true || __r == false ? __r.inspect : __r.class} (expected array)\" if __pair.nil?\n      raise ArgumentError, \"element has wrong array length (expected 2, was #{__pair.size})\" unless __pair.size == 2\n\n      out[__pair[0]] = __pair[1]\n    end\n    out\n  end\n")
	b.WriteString(kwHelpersSource(kind, full, members, types, inferred, ownKwInit)) // last, so the generated lines above keep their numbers
	b.WriteString("end\n")
	return b.String()
}

// blockKwInit is whether a Struct.new/Data.define block has its own initialize that takes keywords.
func blockKwInit(call *parser.CallNode) bool {
	bn, ok := call.Block.(*parser.BlockNode)
	if !ok {
		return false
	}
	st, ok := bn.Body.(*parser.StatementsNode)
	if !ok {
		return false
	}
	for _, s := range st.Body {
		if d, ok := s.(*parser.DefNode); ok && d.Name == "initialize" && d.Receiver == nil {
			return defTakesKeywords(d)
		}
	}
	return false
}

// dataKeywords are the arguments of a `new` by position on a Data class whose own initialize takes keywords, by member
// name, as MRI's Data.new passes them; false when args need no change. splat: only __pos_new can name them, at run time.
func dataKeywords(cls *Class, args []parser.Node) (kw []parser.Node, splat, ok bool) {
	vr := cls.valueRoot()
	if vr == nil || vr.value.kind != valueData || len(args) == 0 || generatedInit(cls) || !defTakesNames(cls.lookup("initialize").M.Node) {
		return nil, false, false
	}
	if _, named := args[len(args)-1].(*parser.KeywordHashNode); named {
		return nil, false, false
	}
	if slices.ContainsFunc(args, isSplat) {
		return nil, true, true
	}
	hash := &parser.KeywordHashNode{Location: args[0].GetLocation()}
	for i, a := range args {
		if i >= len(vr.value.members) {
			return nil, false, false
		}
		loc := a.GetLocation()
		hash.Elements = append(hash.Elements, &parser.AssocNode{Location: loc, Key: &parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: vr.value.members[i]}}, Value: a})
	}
	return []parser.Node{hash}, false, true
}

// memberArity is how many arguments a Data's new takes by position, as MRI words it.
func memberArity(vr *Class) string {
	if len(vr.value.members) == 0 {
		return "0"
	}
	return "0.." + strconv.Itoa(len(vr.value.members))
}

// addPositionalNews gives each Data class with its own keyword initialize the twin a `new(*args)` calls (dataKeywords).
func (c *Compiler) addPositionalNews(ctx context.Context) {
	for _, cls := range slices.Clone(c.classList) {
		vr, init := cls.valueRoot(), cls.Methods["initialize"]
		if vr == nil || vr.value.kind != valueData || init == nil || init.valueGen || init.File == nil || !defTakesNames(init.Node) {
			continue
		}
		var b strings.Builder
		b.WriteString("#: (*untyped) -> instance\ndef self.__pos_new(*__a)\n  case __a.size\n")
		args := []string{}
		for i := 0; i <= len(vr.value.members); i++ {
			if err := keywordMismatch(init.Node, vr.value.members[:i]); err != "" {
				fmt.Fprintf(&b, "  when %d then raise ArgumentError, %q\n", i, err)
			} else {
				fmt.Fprintf(&b, "  when %d then new(%s)\n", i, strings.Join(args, ", "))
			}
			if i < len(vr.value.members) {
				args = append(args, fmt.Sprintf("%s: __a.fetch(%d)", vr.value.members[i], i))
			}
		}
		fmt.Fprintf(&b, "  else raise ArgumentError, \"wrong number of arguments (given #{__a.size}, expected %s)\"\n  end\nend\n", memberArity(vr))
		sf, def := c.synthDef(ctx, init.File, init.Node, cls.RubyName+".new", b.String(), synthOpt{Origin: originSource, Pin: true})
		cls.singletonDefs = append(cls.singletonDefs, singletonDef{node: def, file: sf})
	}
}

// keywordMismatch is MRI's error for calling d with the keywords names, "" when they fit.
func keywordMismatch(d *parser.DefNode, names []string) string {
	var missing, known, unknown []string
	for _, k := range d.Parameters.Keywords {
		switch k := k.(type) {
		case *parser.RequiredKeywordParameterNode:
			known = append(known, k.Name)
			if !slices.Contains(names, k.Name) {
				missing = append(missing, k.Name)
			}
		case *parser.OptionalKeywordParameterNode:
			known = append(known, k.Name)
		}
	}
	for _, m := range names {
		if d.Parameters.KeywordRest == nil && !slices.Contains(known, m) {
			unknown = append(unknown, m)
		}
	}
	what, bad := "missing", missing
	if len(missing) == 0 {
		what, bad = "unknown", unknown
	}
	switch len(bad) {
	case 0:
		return ""
	case 1:
		return what + " keyword: :" + bad[0]
	}
	return what + " keywords: :" + strings.Join(bad, ", :")
}

// defTakesNames is defTakesKeywords or a `**rest`.
func defTakesNames(d *parser.DefNode) bool {
	if d == nil || d.Parameters == nil {
		return false
	}
	_, rest := d.Parameters.KeywordRest.(*parser.KeywordRestParameterNode)
	return rest || defTakesKeywords(d)
}

// valueIndexNew reads `Point[1, 2]` on a Struct or Data class as `Point.new(1, 2)`: MRI's [] is new under another name.
func valueIndexNew(cls *Class, n *parser.CallNode) (*parser.CallNode, bool) {
	if n.Name != "[]" || cls.valueRoot() == nil || cls.meta != nil && cls.meta.lookup("[]") != nil {
		return n, false
	}
	call := *n
	call.Name = "new"
	return &call, true
}

// selectEnumsSource is a Struct's `select` and `filter` with no block, which name the Struct as MRI's do.
func selectEnumsSource(members []string) string {
	var b strings.Builder
	for _, name := range []string{"select", "filter"} {
		if !namesEach(members) && !slices.Contains(members, name) {
			fmt.Fprintf(&b, "  #: () -> Enumerator::Select[untyped]\n  def __%s_enum = Enumerator::Select.__of(__to_a, false, %q, __inspect)\n", name, name)
		}
	}
	return b.String()
}

// structIndexWriter reads `pt[0] = v`, `pt[:x] = v` and `pt["x"] = v` on a Struct whose members take their types from
// its uses as `pt.x = v`, so v types the member as the writer's would (decision 358); "" for any other call.
func structIndexWriter(recv Type, name string, args []parser.Node) string {
	tc, ok := recv.(TClass)
	if !ok || name != "[]=" || len(args) != 2 {
		return ""
	}
	vr := tc.C.valueRoot()
	if vr == nil || !vr.value.inferred {
		return ""
	}
	if e := tc.C.lookup(name); e == nil || !e.M.valueGen {
		return ""
	}
	member := ""
	switch k := args[0].(type) {
	case *parser.IntegerNode:
		i, size := k.Value, int64(len(vr.value.members))
		if i < 0 {
			i += size
		}
		if i >= 0 && i < size {
			member = vr.value.members[i]
		}
	case *parser.SymbolNode:
		member = k.Unescaped.Value
	case *parser.StringNode:
		member = k.Unescaped.Value
	}
	if !slices.Contains(vr.value.members, member) {
		return ""
	}
	if e := tc.C.lookup(member + "="); e == nil || !e.M.valueGen { // a def of the block's own is not what []= runs
		return ""
	}
	return member + "="
}

// indexNew is valueIndexNew on a constant's class.
func (f *fctx) indexNew(n *parser.CallNode) *parser.CallNode {
	if n.Name == "[]" && isConstNode(n.Receiver) {
		if cls := f.classRef(n.Receiver); cls != nil {
			n, _ = valueIndexNew(cls, n)
		}
	}
	return n
}

func defTakesKeywords(d *parser.DefNode) bool {
	return d != nil && d.Parameters != nil && len(d.Parameters.Keywords) > 0
}

// newArgs is the generated code's arguments to new for every member: `v0, v1`, or `a: v0, b: v1` for a class whose own initialize takes keywords.
func newArgs(members, vars []string, kw bool) string {
	if !kw {
		return strings.Join(vars, ", ")
	}
	out := make([]string, len(members))
	for i, m := range members {
		out[i] = m + ": " + vars[i]
	}
	return strings.Join(out, ", ")
}

func nilableRBS(t rbs.Type) bool {
	switch t.(type) {
	case rbs.Optional, rbs.Nil, rbs.Untyped:
		return true
	case rbs.Bool, rbs.Bot, rbs.Intersection, rbs.Name, rbs.Proc, rbs.Self, rbs.Instance, rbs.Singleton, rbs.Tuple, rbs.Union, rbs.Void, rbs.Literal, rbs.Record: // never holds nil
	}
	return false
}

// valueRoot finds the Struct/Data class that declared cls's members.
func (c *Class) valueRoot() *Class {
	for k := c; k != nil; k = k.Super {
		if k.value != nil {
			return k
		}
	}
	return nil
}

// fullNews reports whether root's only uses of constant name are as a call receiver, at least one a `new` with exactly
// n plain arguments and none a `new` with others: a subclass, a stored class or a short `new` keeps the members
// untyped (decision 358). ponytail: this file only; a short `new` in another file fails to compile instead.
func fullNews(root parser.Node, name string, n int) bool {
	refs, recvs, news := 0, 0, 0
	ok := true
	walkNode(root, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.ConstantReadNode, *parser.ConstantPathNode:
			if lastConstName(x) == name {
				refs++
			}
		case *parser.CallNode:
			if lastConstName(x.Receiver) != name {
				return false, true
			}
			recvs++
			if x.Name != "new" {
				return false, true
			}
			news++
			args := callArgs(x)
			if len(args) != n || x.Block != nil || slices.ContainsFunc(args, func(a parser.Node) bool {
				switch a.(type) {
				case *parser.SplatNode, *parser.KeywordHashNode, *parser.BlockArgumentNode:
					return true
				}
				return false
			}) {
				ok = false
			}
		}
		return false, true
	})
	return ok && news > 0 && refs == recvs
}

// lastConstName is a constant reference's own name: `B` of `A::B`.
func lastConstName(n parser.Node) string {
	switch n := n.(type) {
	case *parser.ConstantReadNode:
		return n.Name
	case *parser.ConstantPathNode:
		if n.Name != nil {
			return *n.Name
		}
	}
	return ""
}

// membersFromNew: a user Struct with no member types, every `new` of it in its file passing each member, is typed
// from its calls, as unannotated defs are (decision 358).
func (c *Compiler) membersFromNew(f *File, n *parser.ConstantWriteNode, kind valueKind, kwInit string, members int) bool {
	return kind == valueStruct && kwInit != "true" && !c.gemFile(f) && fullNews(f.Root, n.Name, members)
}

// inspectSource is the generated __inspect: insp holds each member's `name=#{...}`. A class with a member that may lead
// back to the object passes down what is being inspected, as an Array's inspect does (emitStructRec; decision 638).
func inspectSource(kind valueKind, named string, members []string, types []rbs.Type, insp []string) string {
	loops := false
	for i, m := range members {
		if !scalarMember(types[i]) {
			insp[i], loops = m+"=#{::Struct.__inspect_in(@"+m+", __seen)}", true
		}
	}
	fields := strings.Join(insp, ", ")
	if fields != "" {
		fields = " " + fields
	}
	if !loops { // the class's own name: MRI does not call an overridden `name`
		return fmt.Sprintf("  #: () -> ::String\n  def __inspect = \"#<%s%s%s>\"\n", kind, named, fields)
	}
	return fmt.Sprintf("  #: (untyped) -> ::String\n  def __inspect_rec(__seen) = ::Struct.__inspect_rec(self, \"#<%s #{__class_name}:...>\", __seen) { |__seen| \"#<%s%s%s>\" }\n", kind, kind, named, fields) +
		"  #: () -> ::String\n  def __inspect = __inspect_rec(nil)\n"
}

// scalarMember is a member type that cannot hold a Struct, Array or Hash, so comparing it cannot recurse into the struct that holds it.
func scalarMember(t rbs.Type) bool {
	switch strings.TrimSuffix(t.String(), "?") {
	case "Integer", "Float", "String", "Symbol", "bool", "nil", "true", "false":
		return true
	}
	return false
}

// kwHelpersSource is the keyword twins of the generated initialize (decision 549): `super(**kw)` and `X.new(**h)`
// reach them, since the positional initialize cannot take keywords. They check as MRI's initialize does: a Data
// reports missing members before unknown keys, a Struct only unknown ones, with its own wording.
func kwHelpersSource(kind valueKind, full string, members []string, types []rbs.Type, inferred, ownKwInit bool) string {
	var b strings.Builder
	syms := make([]string, len(members))
	reads := make([]string, len(members))
	for i, m := range members {
		syms[i] = ":" + m
		reads[i] = "__kw[:" + m + "]"
	}
	list := "[" + strings.Join(syms, ", ") + "]"
	b.WriteString("  #: (::Hash[Symbol, untyped]) -> void\n  def self.__kw_check(__kw)\n")
	if kind == valueData {
		fmt.Fprintf(&b, "    __miss = %s.reject { |__m| __kw.key?(__m) }\n", list)
		b.WriteString("    raise ArgumentError, \"missing keyword#{__miss.size > 1 ? 's' : ''}: #{__miss.map(&:inspect).join(', ')}\" unless __miss.empty?\n")
		fmt.Fprintf(&b, "    __bad = __kw.keys.reject { |__k| %s.include?(__k) }\n", list)
		b.WriteString("    raise ArgumentError, \"unknown keyword#{__bad.size > 1 ? 's' : ''}: #{__bad.map(&:inspect).join(', ')}\" unless __bad.empty?\n")
	} else {
		fmt.Fprintf(&b, "    __bad = __kw.keys.reject { |__k| %s.include?(__k) }\n", list)
		b.WriteString("    raise ArgumentError, \"unknown keywords: #{__bad.map(&:to_s).join(', ')}\" unless __bad.empty?\n")
	}
	b.WriteString("  end\n  def __kw_initialize(**__kw)\n")
	fmt.Fprintf(&b, "    ::%s.__kw_check(__kw)\n", full)
	vars := make([]string, len(members))
	for i, m := range members {
		vars[i] = fmt.Sprintf("__v%d", i)
		fmt.Fprintf(&b, "    @%s = %s%s\n", m, reads[i], kwCast(types[i], inferred))
	}
	b.WriteString("  end\n  def self.__kw_new(**__kw)\n    __kw_check(__kw)\n")
	for i := range members {
		fmt.Fprintf(&b, "    %s = %s%s\n", vars[i], reads[i], kwCast(types[i], inferred))
	}
	fmt.Fprintf(&b, "    new(%s)\n  end\n", newArgs(members, vars, ownKwInit))
	return b.String()
}

// kwCast is the `#:` cast a keyword twin puts on a read of its untyped Hash: none when the members are inferred.
func kwCast(t rbs.Type, inferred bool) string {
	if inferred {
		return ""
	}
	return " #: " + t.String()
}

// memberSymbol is the Symbol a Struct/Data member argument folds to at compile time (decision 553): a Symbol
// literal, a constant holding one, or a literal Array of side-effect-free literals indexed by an Integer literal.
func (c *Compiler) memberSymbol(f *File, n parser.Node, scope []*Class) (string, bool) {
	switch n := n.(type) {
	case *parser.SymbolNode:
		return n.Unescaped.Value, true
	case *parser.StringNode: // MRI takes a String member as its Symbol (Data.define("title"))
		return n.Unescaped.Value, true
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		var lit rbs.Literal
		var ok bool
		if catchCompileError(func() { lit, ok = c.literalOf(f, n, scope) }) != nil {
			return "", false
		}
		return lit.Value, ok && lit.Kind == rbs.LitSymbol
	case *parser.CallNode:
		if (n.Name == "to_sym" || n.Name == "to_s") && n.Arguments == nil && n.Block == nil && n.Receiver != nil { // `:each.to_sym`, `"a".to_sym`
			switch n.Receiver.(type) {
			case *parser.SymbolNode, *parser.StringNode:
				return c.memberSymbol(f, n.Receiver, scope)
			}
			return "", false
		}
		if n.Name != "[]" || n.Block != nil || n.Arguments == nil || len(n.Arguments.Arguments) != 1 {
			return "", false
		}
		idx, ok := n.Arguments.Arguments[0].(*parser.IntegerNode)
		if !ok {
			return "", false
		}
		recv := n.Receiver
		if fz, ok := recv.(*parser.CallNode); ok && fz.Name == "freeze" && fz.Arguments == nil && fz.Block == nil {
			recv = fz.Receiver
		}
		arr, ok := recv.(*parser.ArrayNode)
		if !ok {
			return "", false
		}
		for _, e := range arr.Elements {
			if !isLiteral(e) {
				return "", false
			}
		}
		i := idx.Value
		if i < 0 {
			i += int64(len(arr.Elements))
		}
		if i < 0 || i >= int64(len(arr.Elements)) {
			return "", false
		}
		if sym, ok := arr.Elements[i].(*parser.SymbolNode); ok {
			return sym.Unescaped.Value, true
		}
	}
	return "", false
}
