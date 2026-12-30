package compiler

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/boot"
)

// A gem's class method that defines class methods by computed name, `singleton_class.class_eval do define_method(name,
// &content) end` (Sinatra's `set`), runs again in the program with values of its own: RACK_ENV, a database handle. Each
// name it can define is a slot on every class object, which the boot-recorded def of that name asks first; a slot set
// at run time wins (decision 605). The names are boot's, and those the program both calls and spells as a Symbol.

// slotSite is one `singleton_class.class_eval do ... end` in a class method of cls.
type slotSite struct {
	cls        *Class
	def        int // its index in cls.singletonDefs
	call       *parser.CallNode
	blk        *parser.BlockNode
	first, end int
	names      []string
	own        []string // the names no boot def has, unset until the program sets them
}

func (s *slotSite) holds(f *File, loc string, c *Compiler) bool {
	lf, ln := c.callerFile(loc)
	return lf == f && ln >= s.first && ln <= s.end
}

// collectSingletonSlots compiles each such site of a gem.
func (c *Compiler) collectSingletonSlots(ctx context.Context, b *boot.Manifest) {
	if b == nil {
		return
	}
	for _, cls := range slices.Clone(c.classList) {
		for i := range cls.singletonDefs {
			if s := c.slotSiteOf(cls, i); s != nil {
				c.keepGoing(func() { c.compileSlots(ctx, s, b) })
			}
		}
	}
}

func (c *Compiler) slotSiteOf(cls *Class, i int) *slotSite {
	d := cls.singletonDefs[i]
	if d.booted > 0 || !c.gemFile(d.file) || d.node.Body == nil {
		return nil
	}
	var out *slotSite
	anyNode(d.node.Body, func(n parser.Node) bool {
		call, ok := n.(*parser.CallNode)
		if !ok || call.Name != "class_eval" || call.Receiver == nil || !singletonSelf(call.Receiver) || len(callArgs(call)) > 0 {
			return false
		}
		blk, ok := call.Block.(*parser.BlockNode)
		if !ok || blk.Parameters != nil || blk.Body == nil {
			return false
		}
		computed := anyNode(blk.Body, func(x parser.Node) bool {
			dm, ok := x.(*parser.CallNode)
			if !ok || dm.Receiver != nil || dm.Name != "define_method" || len(callArgs(dm)) != 1 {
				return false
			}
			_, literal := symbolName(callArgs(dm)[0])
			return !literal
		})
		if computed {
			out = &slotSite{cls: cls, def: i, call: call, blk: blk, first: d.file.line(call.Location.StartOffset), end: d.file.line(endOf(call))}
		}
		return computed
	})
	return out
}

// slotBody is the site's block over slots; false when it does something else to the singleton class.
func (s *slotSite) slotBody(f *File) (string, bool) {
	var edits []textEdit
	bad := anyNode(s.blk.Body, func(n parser.Node) bool {
		call, ok := n.(*parser.CallNode)
		if !ok || call.Receiver != nil {
			return isSelfNode(n)
		}
		args := callArgs(call)
		if len(args) != 1 || call.MessageLoc == nil {
			return true
		}
		arg := f.text(args[0].GetLocation())
		switch call.Name {
		case "method_defined?":
			edits = append(edits, textEdit{call.Location, "respond_to?(" + arg + ", true)"})
		case "undef_method", "remove_method":
			edits = append(edits, textEdit{call.Location, "__rugaroo_smset(" + arg + ", nil)"})
		case "class_eval", "module_eval":
			edits = append(edits, textEdit{call.Location, "__rugaroo_smeval(" + arg + ")"})
		case "define_method":
			ba, ok := call.Block.(*parser.BlockArgumentNode)
			if !ok {
				return true
			}
			edits = append(edits, textEdit{call.Location, "__rugaroo_smset(" + arg + ", " + f.text(ba.Expression.GetLocation()) + ")"})
		default:
			return true
		}
		return false
	})
	if bad {
		return "", false
	}
	return editText(f, s.blk.Body.GetLocation(), edits), true
}

func (c *Compiler) compileSlots(ctx context.Context, s *slotSite, b *boot.Manifest) {
	d := &s.cls.singletonDefs[s.def]
	f := d.file
	body, ok := s.slotBody(f)
	if !ok {
		return
	}
	made := map[string]bool{} // class + "." + name
	for _, e := range b.DefineMethods {
		if e.Singleton && s.holds(f, e.File+":"+strconv.Itoa(e.Line), c) {
			made[e.Owner+"."+e.Name] = true
			s.names = append(s.names, e.Name)
		}
	}
	var arms strings.Builder
	for _, e := range b.Evals {
		if e.Kind != "instance_eval" || !s.holds(f, e.Caller, c) {
			continue
		}
		sf, err := parseFile(ctx, c.parser, f.Name, []byte(e.Source), originSource)
		if err != nil || len(sf.Root.Statements.Body) != 1 {
			continue
		}
		def, ok := sf.Root.Statements.Body[0].(*parser.DefNode)
		if !ok {
			continue
		}
		made[e.Self+"."+def.Name] = true
		s.names = append(s.names, def.Name)
		if def.Body != nil && !slotLiteral(def, sf) && len(e.Unstable) == 0 { // a String without its value (decision 626) equals none the program evaluates
			fmt.Fprintf(&arms, "  when %s then return __rugaroo_smset(%s, proc { %s })\n", rubyQuote(e.Source), rubyQuote(def.Name), sf.text(def.Body.GetLocation()))
		}
	}
	slices.Sort(s.names)
	s.names = slices.Compact(s.names)
	s.own = c.programSlots(s)
	all := slices.Concat(s.names, s.own)
	index := map[string]int{}
	for i, n := range all {
		index[n] = i
	}
	from := d.node.Location
	src := editText(f, from, []textEdit{{s.call.Location, "begin\n" + body + "\nend"}})
	sf, def := c.synthDef(ctx, f, d.node, d.node.Name, src, synthOpt{Origin: originSource, Pin: true})
	d.file, d.node = sf, def
	for _, cls := range c.classList {
		for i := range cls.singletonDefs {
			sd := &cls.singletonDefs[i]
			if sd.booted > 0 && made[cls.RubyName+"."+sd.node.Name] {
				c.askSlot(ctx, sd, index[sd.node.Name])
				delete(c.dmUnset, cls.RubyName+"."+sd.node.Name)
			}
		}
	}
	c.addSlotDefs(ctx, s, all, arms.String())
}

// slotLiteral reports an evaluated def __rugaroo_literal_def reads at run time: `def x() :y; end`, `def x?() !!x; end`.
func slotLiteral(def *parser.DefNode, f *File) bool {
	if def.Parameters != nil {
		return false
	}
	st, ok := def.Body.(*parser.StatementsNode)
	if !ok || len(st.Body) != 1 {
		return false
	}
	switch n := st.Body[0].(type) {
	case *parser.SymbolNode, *parser.IntegerNode, *parser.TrueNode, *parser.FalseNode, *parser.NilNode:
		return true
	case *parser.CallNode:
		return f.text(n.Location) == "!!"+strings.TrimSuffix(def.Name, "?")
	}
	return false
}

// programSlots are the names the program can only have made at run time: it spells `greeting` as a Symbol (`set
// :greeting, "hi"`) and calls greeting, greeting= or greeting?, which no class method in reach answers.
func (c *Compiler) programSlots(s *slotSite) []string {
	symbols, calls := map[string]bool{}, map[string]bool{}
	files := slices.Clone(c.files)
	for _, f := range c.erbSnippets {
		files = append(files, f)
	}
	for _, f := range files {
		if f.isPrelude() || f.Root == nil {
			continue
		}
		user := c.userFile(f)
		anyNode(f.Root, func(n parser.Node) bool {
			switch n := n.(type) {
			case *parser.SymbolNode:
				symbols[n.Unescaped.Value] = symbols[n.Unescaped.Value] || user
			case *parser.CallNode:
				calls[strings.TrimRight(n.Name, "?=")] = true
			}
			return false
		})
	}
	var out []string
	for name, user := range symbols {
		if !user || !calls[name] || !isIdentMethod(name) || slices.Contains(s.names, name) ||
			reflectiveCalls[name] || declarationCalls[name] || slices.Contains(snClassReflect, name) { // the last three: core methods the compiler answers, with no def to find
			continue
		}
		if d := c.singletonInChain(s.cls, name); d != nil || slices.ContainsFunc([]string{"Class", "Module", "Object", "Kernel", "BasicObject"}, func(k string) bool {
			return c.classes[k].Methods[name] != nil
		}) {
			continue
		}
		out = append(out, name, name+"=", name+"?")
	}
	slices.Sort(out)
	return out
}

// askSlot has a boot-made class method run what slot i holds when the program has set it.
func (c *Compiler) askSlot(ctx context.Context, sd *singletonDef, i int) {
	d, f := sd.node, sd.file
	fwd, ok := defForwardArgs(d)
	if !ok {
		c.warn(f, d, "%s's parameters cannot be passed on: a later definition of it at run time is not seen (decision 605)", d.Name)
		return
	}
	params, body := "", ""
	if d.Parameters != nil {
		params = "(" + f.text(d.Parameters.Location) + ")"
	}
	if d.Body != nil {
		body = f.text(d.Body.GetLocation())
	}
	src := fmt.Sprintf("def %s%s\n  %s\n%s\nend\n", synthDefName, params, slotCall(i, fwd), body)
	sf, def := c.synthDef(ctx, f, d, d.Name, src, synthOpt{Origin: originSource, Pin: true})
	def.Name = d.Name
	sd.node, sd.file = def, sf
}

func slotCall(i int, fwd string) string {
	if fwd != "" {
		fwd = ", " + fwd
	}
	return fmt.Sprintf("if (__rugaroo_s = __rugaroo_smslot(%d)); return __rugaroo_smrun(__rugaroo_s%s); end", i, fwd)
}

// addSlotDefs gives the site's class the class methods that set, find and evaluate into its slots, and one per name
// only the program defines.
func (c *Compiler) addSlotDefs(ctx context.Context, s *slotSite, all []string, arms string) {
	var src, set, get strings.Builder
	for i, n := range all {
		fmt.Fprintf(&set, "  when %s then %d\n", rubyQuote(n), i)
		if isIdentMethod(n) {
			fmt.Fprintf(&get, "  when %s then %s\n", rubyQuote(n), n)
		}
	}
	const at = "@__rugaroo_slots"
	fmt.Fprintf(&src, `def __rugaroo_smindex(name)
  case name.to_s
%s  else -1
  end
end
def __rugaroo_smset(name, body)
  i = __rugaroo_smindex(name)
  return if i < 0
  %s ||= [] #: Array[untyped]
  %s[i] = body
  nil
end
def __rugaroo_smslot(i)
  slots = %s
  body = slots[i] if slots
  return body unless body.nil?
  up = superclass
  up.respond_to?(:__rugaroo_smslot) ? up.__rugaroo_smslot(i) : nil
end
def __rugaroo_smrun(body, *args) = instance_exec(*args, &body)
def __rugaroo_smget(name)
  case name
%s  else raise ::NoMethodError, "undefined method '#{name}' for #{inspect}"
  end
end
def __rugaroo_smeval(src)
`, set.String(), at, at, at, get.String())
	if arms != "" {
		src.WriteString("  case src\n" + arms + "  end\n")
	}
	src.WriteString(`  name, value, read = __rugaroo_literal_def(src)
  if read
    of = value.to_s
    __rugaroo_smset(name, proc { !!__rugaroo_smget(of) })
  else
    __rugaroo_smset(name, proc { value })
  end
end
`)
	for i, n := range s.own {
		i += len(s.names)
		p, fwd := "", ""
		if strings.HasSuffix(n, "=") {
			p, fwd = "(value)", "value"
		}
		fmt.Fprintf(&src, "def %s%s\n  %s\n  raise ::NoMethodError, \"undefined method '%s' for #{inspect}\"\nend\n", n, p, slotCall(i, fwd), n)
	}
	if len(s.own) > 0 {
		fmt.Fprintf(&src, `def respond_to?(name, all = false)
  i = __rugaroo_smindex(name)
  return !__rugaroo_smslot(i).nil? if i >= %d
  super
end
`, len(s.names))
	}
	d := s.cls.singletonDefs[s.def]
	const label = "singleton slots"
	sf := c.synthFile(ctx, d.file, d.node, label, src.String(), synthOpt{Origin: originSource, Pin: true})
	for _, def := range c.synthDefs(d.file, d.node, label, sf) {
		s.cls.singletonDefs = append(s.cls.singletonDefs, singletonDef{node: def, scope: d.scope, file: sf})
		anyNode(def.Body, func(n parser.Node) bool {
			if blk, ok := n.(*parser.BlockNode); ok {
				c.rebindProc(blk)
			}
			return false
		})
	}
}

// rebindProc notes a Proc literal that becomes a method's body: its self is what each call gives it.
func (c *Compiler) rebindProc(blk parser.Node) {
	if c.reboundProcs == nil {
		c.reboundProcs = map[parser.Node]bool{}
	}
	c.reboundProcs[blk] = true
}
