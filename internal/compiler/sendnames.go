package compiler

import (
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Decision 509: what the walk cannot follow is Top, so a bounded name set is a proof and a site may switch over it alone.

const snMaxLits = 512

var (
	snGoIface  = regexp.MustCompile(`interface ?\{([^}]*)\}`)
	snGoMethod = regexp.MustCompile(`([A-Z][A-Za-z0-9_]*)\(`)
)

type namePat struct{ pre, suf string }

func (p namePat) match(name string) bool {
	return len(name) >= len(p.pre)+len(p.suf) && strings.HasPrefix(name, p.pre) && strings.HasSuffix(name, p.suf)
}

// nameSet: lits maps each name to 1 (a Symbol), 2 (a String) or both; Strings can be edited in place.
type nameSet struct {
	top   bool
	other bool
	lits  map[string]uint8
	pats  []namePat
	why   string
}

func snTop(why string) nameSet { return nameSet{top: true, other: true, why: why} }

var snOther = nameSet{other: true}

func snLit(s string, kind uint8) nameSet { return nameSet{lits: map[string]uint8{s: kind}} }

func (s *nameSet) empty() bool { return !s.top && len(s.lits) == 0 && len(s.pats) == 0 }

func (s *nameSet) add(v nameSet) bool {
	if s.top {
		return false
	}
	grew := false
	if v.other && !s.other {
		s.other, grew = true, true
	}
	if v.top {
		s.top, s.other, s.lits, s.pats, s.why = true, true, nil, nil, v.why
		return true
	}
	for k, b := range v.lits {
		if s.lits == nil {
			s.lits = map[string]uint8{}
		}
		if s.lits[k]|b != s.lits[k] {
			s.lits[k] |= b
			grew = true
		}
	}
	for _, p := range v.pats {
		if !slices.Contains(s.pats, p) {
			s.pats = append(s.pats, p)
			grew = true
		}
	}
	if len(s.lits) > snMaxLits {
		s.top, s.lits, s.pats, s.why = true, nil, nil, fmt.Sprintf("more than %d names", snMaxLits)
	}
	return grew
}

func snJoin(a, b nameSet) nameSet {
	out := nameSet{}
	out.add(a)
	out.add(b)
	return out
}

// nval is a value: its names, and its element class ("" for no container the walk follows, snTopClass for any).
type nval struct {
	n nameSet
	e string
}

const snTopClass = "⊤"

type ncls struct {
	name   string
	parent *ncls // nil for a representative
	n      nameSet
	hash   bool // a Hash literal's values: a two-parameter block binds them second
}

// snSlot is what one variable may hold.
type snSlot struct {
	nameSet
	key     string
	cls     string // its element class
	nonName bool
}

type snDef struct {
	name, key string
	ret       string // the slot of what it returns
	node      *parser.DefNode
}

// snCall is a call by the name it runs, a `send`'s own.
type snCall struct {
	node *parser.CallNode
	name string
}

type snTargets struct {
	defs   []*snDef
	opaque bool
}

func newSnDef(n *parser.DefNode, key string) *snDef {
	return &snDef{name: n.Name, key: key, ret: "r:" + key, node: n}
}

type sendNames struct {
	c           *Compiler
	slots       map[string]*snSlot
	cls         map[string]*ncls
	changed     bool
	defs        map[string][]*snDef
	allDefs     []*snDef
	byNode      map[*parser.DefNode]*snDef
	live        map[*parser.DefNode]bool
	nonName     map[string]bool
	attrR       map[string]bool
	attrW       map[string]bool
	opaque      map[string]bool // names a prelude class answers: what such a call returns is not followed
	topNames    map[string]bool // defs of these names may be called with anything (by Ruby, the runtime, a Method object)
	aliasNames  map[string]bool // names an `alias`/`alias_method` with literal names makes or copies
	coreHas     map[string]bool // a core library method has this name
	coreRet     map[string]bool // some core library method of this name may return a String or Symbol (its declared return)
	nodeMethods map[*parser.DefNode][]*Method
	reached     map[snCall]snTargets // targets' answers, the same in every pass
	params      map[*parser.RequiredParameterNode]*snSlot
	written     map[string]bool // constants and globals some write fills
	poison      map[string]bool // String texts edited in place through a receiver the walk cannot name
	mutParam    map[string]bool // "name:i": that def edits its i-th parameter in place, which the caller sees (decision 405)
	from        map[string]string
	sites       map[string]nameSet
	sitePos     map[string]string
	respondLits map[string]bool
	printed     map[string]bool
	allTop      string // why every parameter may hold anything: a computed reflective call nothing bounds
	constTop    string
	constPats   map[namePat]bool // the patterns of a computed const_set's bounded names: a constant read whose name matches may hold its value

	file    *File
	ctx     string
	cur     *snDef
	prelude bool
	lambda  int
	blocks  []*nameSet
	breaks  bool
}

func (s *sendNames) key(f *File, n parser.Node) string {
	if x, ok := n.(*exprNode); ok {
		n = x.Node
	}
	loc := n.GetLocation()
	return f.Name + ":" + strconv.Itoa(loc.StartOffset) + ":" + strconv.Itoa(loc.Length)
}

// sendNameSites solves the name sets once per compile.
func (c *Compiler) sendNameSites() *sendNames {
	if c.sendNames != nil {
		return c.sendNames
	}
	s := &sendNames{c: c, cls: map[string]*ncls{snTopClass: {name: snTopClass, n: snTop("an element the walk does not follow")}},
		defs: map[string][]*snDef{}, byNode: map[*parser.DefNode]*snDef{}, live: map[*parser.DefNode]bool{}, nonName: map[string]bool{}, attrR: map[string]bool{}, attrW: map[string]bool{}, opaque: map[string]bool{},
		topNames: map[string]bool{}, constPats: map[namePat]bool{}, aliasNames: map[string]bool{}, coreHas: map[string]bool{}, coreRet: map[string]bool{}, nodeMethods: map[*parser.DefNode][]*Method{}, reached: map[snCall]snTargets{}, params: map[*parser.RequiredParameterNode]*snSlot{}, written: map[string]bool{}, poison: map[string]bool{}, mutParam: map[string]bool{}, from: map[string]string{}, respondLits: map[string]bool{}, printed: map[string]bool{}}
	c.sendNames = s
	s.index()
	for pass := 0; ; pass++ {
		if pass == 40 { // a lattice of bounded height settles long before this: stop sound
			s.allTop = "the name sets did not settle"
			break
		}
		s.slots, s.sites, s.sitePos, s.changed = s.keepSlots(), map[string]nameSet{}, map[string]string{}, false
		s.walkAll()
		if !s.changed {
			break
		}
	}
	if s.allTop != "" {
		for k := range s.sites {
			s.sites[k] = snTop(s.allTop)
		}
	}
	return s
}

func (s *sendNames) keepSlots() map[string]*snSlot {
	if s.slots == nil {
		return map[string]*snSlot{}
	}
	return s.slots
}

func (s *sendNames) files() []*File { return s.c.codeFiles() }

// programCode is the program's own code and its gems': the sources, ERB templates, and the strings a trace saw evaluated.
// A question about what the program may do (freeze, send, write) walks these, not userFiles alone.
func (c *Compiler) programCode() []*File {
	return slices.DeleteFunc(c.codeFiles(), func(f *File) bool { return f == nil || f.isPrelude() || f.Root == nil })
}

// allCode is programCode and the strings gems class_eval, whose calls the type graph does not walk.
func (c *Compiler) allCode() []*File {
	out := c.programCode()
	for _, e := range c.gemEvalFiles {
		if e.file.Root != nil {
			out = append(out, e.file)
		}
	}
	return out
}

// codeFiles is every file of Ruby the compile holds: sources, ERB templates and evaluated strings.
func (c *Compiler) codeFiles() []*File {
	out := slices.Clone(c.files)
	for _, k := range slices.SortedFunc(maps.Keys(c.erbSnippets), func(a, b *parser.CallNode) int { return a.Location.StartOffset - b.Location.StartOffset }) {
		out = append(out, c.erbSnippets[k])
	}
	for _, units := range c.runEvals {
		for _, u := range units {
			out = append(out, u.file)
		}
	}
	return out
}

func (s *sendNames) walkAll() {
	for _, f := range s.files() {
		if f == nil || f.Root == nil {
			continue
		}
		s.file, s.ctx, s.cur, s.prelude, s.lambda, s.blocks = f, "body:"+f.Name, nil, f.isPrelude(), 0, nil
		s.ev(f.Root)
	}
	for _, k := range s.c.constList { // boot's recorded const_set values and constants a pass synthesized
		if k.Value == nil || k.File == nil {
			continue
		}
		s.file, s.ctx, s.cur, s.prelude, s.lambda, s.blocks = k.File, "body:"+k.File.Name, nil, k.File.isPrelude(), 0, nil
		name := k.RubyName[strings.LastIndex(k.RubyName, ":")+1:]
		s.written["k:"+name] = true
		s.flow("k:"+name, s.ev(k.Value))
	}
}

// index finds the defs, attrs and the names a call the walk cannot see may reach.
func (s *sendNames) index() { //nolint:gocognit,cyclop // one pass per kind of name the walk cannot see called
	for _, m := range s.c.allMethods() {
		if m.Node != nil {
			s.live[m.Node] = true
		}
	}
	for _, cls := range s.c.classList {
		for name, e := range cls.Methods {
			if e.File == nil || e.File.isPrelude() {
				s.opaque[name] = true
			}
		}
	}
	for _, m := range s.c.allMethods() {
		if m.Node != nil {
			s.nodeMethods[m.Node] = append(s.nodeMethods[m.Node], m)
		}
		if m.File == nil || m.File.isPrelude() { // the core library's, or one the compiler synthesizes (a class object's name)
			s.coreHas[m.Name] = true
			if m.sig == nil || m.Ret == nil || s.coreMayName(m.Ret) { // only a signature's return is final while the walk runs
				s.coreRet[m.Name] = true
			}
		}
	}
	for _, n := range implicitNames {
		s.topNames[n] = true
	}
	delete(s.topNames, "initialize") // `new` and `raise K, msg` are followed; an Exception's own one is not (below)
	for _, n := range s.c.keepNames {
		s.topNames[n] = true
	}
	goNames := map[string]bool{} // Go reaches a Ruby object's method through an interface assertion or its Dyn wrapper; a plain `.Push(` is a core value's
	for _, v := range s.c.verbatim {
		for _, m := range snGoIface.FindAllStringSubmatch(v.code, -1) {
			for _, x := range snGoMethod.FindAllStringSubmatch(m[1], -1) {
				goNames[x[1]] = true
			}
		}
		goCallNames(v.code, func(n string) {
			if g, ok := strings.CutPrefix(n, "Dyn"); ok {
				goNames[g] = true
			}
		})
	}
	for _, f := range s.files() {
		if f == nil || f.Root == nil || f.isPrelude() {
			continue
		}
		walkNode(f.Root, func(n parser.Node) (bool, bool) {
			switch n := n.(type) {
			case *parser.DefNode:
				d := newSnDef(n, s.key(f, n))
				s.defs[n.Name] = append(s.defs[n.Name], d)
				s.byNode[n] = d
				s.allDefs = append(s.allDefs, d)
				if goNames[goMethodName(n.Name)] {
					s.topNames[n.Name] = true
				}
			case *parser.CallNode:
				s.indexCall(n)
			case *parser.AliasMethodNode:
				s.aliasNames[literalName(n.OldName)], s.aliasNames[literalName(n.NewName)] = true, true
			}
			return false, true
		})
	}
	s.aliasEdges()
	mayName := map[string]bool{}
	for _, m := range s.c.allMethods() {
		d := s.byNode[m.Node]
		if m.Node == nil || d == nil {
			continue
		}
		for _, p := range m.Params {
			if p.Rest || p.KwRest || p.Name == "" {
				continue
			}
			k := "l:" + d.key + ":" + p.Name
			t := p.Type
			if t == nil && p.Pending != "" && s.c.infer != nil { // the round that solves the graph has the types before its methods do
				t = s.c.infer.Types[p.Pending]
			}
			if t == nil || s.c.mayHoldName(t) {
				mayName[k] = true
			} else if !mayName[k] {
				s.nonName[k] = true
			}
		}
	}
	for _, m := range s.c.allMethods() { // a return a signature declares as no String or Symbol (prism's `-> Integer` count); an inferred one may still widen
		d := s.byNode[m.Node]
		if m.Node == nil || d == nil {
			continue
		}
		k := "r:" + d.key
		if m.sig == nil || m.Ret == nil || s.c.mayHoldName(m.Ret) {
			mayName[k] = true
		} else if !mayName[k] {
			s.nonName[k] = true
		}
	}
	for k := range mayName { // a def shared by several compiled methods (an includer's copy, an instance) is typed by all of them
		delete(s.nonName, k)
	}
	for _, cls := range s.c.classList {
		if s.c.isExceptionClass(cls) {
			if e := cls.Methods["initialize"]; e != nil && e.Node != nil && e.File != nil && !e.File.isPrelude() {
				s.topNames["initialize:"+e.File.Name+":"+strconv.Itoa(e.Node.Location.StartOffset)] = true
			}
		}
	}
}

func (s *sendNames) indexCall(n *parser.CallNode) {
	args := callArgs(n)
	switch n.Name {
	case "attr_reader", "attr_accessor", "attr", "attr_writer":
		for _, a := range args {
			if lit := literalName(a); lit != "" {
				if n.Name != "attr_writer" {
					s.attrR[lit] = true
				}
				if n.Name == "attr_writer" || n.Name == "attr_accessor" {
					s.attrW[lit] = true
				}
			}
		}
	case "alias_method": // the new name reaches the old def (index's alias edges)
		for _, a := range args {
			if lit := literalName(a); lit != "" {
				s.aliasNames[lit] = true
			}
		}
	case "method", "public_method", "instance_method", "public_instance_method", "singleton_method", "define_method", "to_proc":
		for _, a := range args { // a Method object, an alias or a method from one: called with anything
			if lit := literalName(a); lit != "" {
				s.topNames[lit] = true
			}
		}
		if lit := literalName(n.Receiver); lit != "" && n.Name == "to_proc" {
			s.topNames[lit] = true
		}
	}
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok {
		if lit := literalName(ba.Expression); lit != "" { // `&:name`: each element's name, with what the iteration passes
			s.topNames[lit] = true
		}
	}
}

func (c *Compiler) isExceptionClass(cls *Class) bool {
	for k := cls; k != nil; k = k.Super {
		if k.RubyName == "Exception" {
			return true
		}
	}
	return false
}

// aliasEdges: an alias is a copy of the old method under the new name (copyAlias), so a call by the new name runs the
// old def: it joins that name's defs and its arguments bind the old def's parameters. A name whose copy the walk did not
// index (an alias forwarder) stays Top: what a call by it passes is not followed.
func (s *sendNames) aliasEdges() {
	unresolved := map[string]bool{}
	for _, m := range s.c.allMethods() {
		if m.aliasOf == "" || m.File != nil && m.File.isPrelude() && !s.aliasNames[m.Name] {
			continue
		}
		d := s.byNode[m.Node]
		if m.Node == nil || d == nil {
			if m.File == nil || !m.File.isPrelude() {
				unresolved[m.Name], unresolved[m.aliasOf] = true, true
			}
			continue
		}
		if !slices.Contains(s.defs[m.Name], d) {
			s.defs[m.Name] = append(s.defs[m.Name], d)
		}
	}
	for name := range s.aliasNames {
		if unresolved[name] {
			s.topNames[name] = true
		}
	}
}

// find is the class k's representative.
func (s *sendNames) find(k string) *ncls {
	c := s.cls[k]
	if c == nil {
		c = &ncls{name: k}
		s.cls[k] = c
	}
	return c.root()
}

// root is c's representative; it points what it passed on the way straight at it, as the defs of one name (rubocop's
// hundreds of `on_send`) join into chains as long as their number.
func (c *ncls) root() *ncls {
	r := c
	for r.parent != nil {
		r = r.parent
	}
	for c != r {
		c, c.parent = c.parent, r
	}
	return r
}

func (s *sendNames) unify(a, b string) {
	if a == "" || b == "" {
		return
	}
	ca, cb := s.find(a), s.find(b)
	if ca == cb {
		return
	}
	if cb.name == snTopClass { // the top class stays the representative
		ca, cb = cb, ca
	}
	cb.parent = ca
	if ca.n.add(cb.n) || cb.hash && !ca.hash {
		s.changed = true
	}
	ca.hash = ca.hash || cb.hash
}

func (s *sendNames) store(cls string, v nameSet) {
	if cls == "" {
		return
	}
	if s.find(cls).n.add(v) {
		s.changed = true
	}
}

// elems is what an element of v may hold.
func (s *sendNames) elems(v nval) nameSet {
	if v.e == "" {
		return snTop("an element of a value the walk does not follow")
	}
	return snJoin(s.find(v.e).n, snOther)
}

// join is a value that is one of vs: a container stays the one it is, so what is stored through the value reaches it.
func (s *sendNames) join(vs ...nval) nval {
	out := nval{}
	for _, v := range vs {
		out.n.add(v.n)
		if out.e == "" {
			out.e = v.e
		} else {
			s.unify(out.e, v.e)
		}
	}
	return out
}

func (s *sendNames) slotCls(k string) string { return "s:" + k }

// flow joins v into slot k.
func (s *sendNames) flow(k string, v nval) { s.flowTo(s.slot(k), v) }

func (s *sendNames) slot(k string) *snSlot {
	sl := s.slots[k]
	if sl == nil {
		sl = &snSlot{key: k, cls: s.slotCls(k), nonName: s.nonName[k]}
		s.slots[k] = sl
	}
	return sl
}

func (s *sendNames) flowTo(sl *snSlot, v nval) {
	if sl.nonName { // a parameter the compiled program types as no String or Symbol converts what it is passed, or raises
		v.n = snOther
	}
	if v.n.top && !sl.top && v.n.why != "" && strings.Count(v.n.why, " <- ") < 6 {
		v.n.why = sl.key + " <- " + v.n.why
	}
	if sl.add(v.n) {
		s.changed = true
	}
	s.unify(sl.cls, v.e)
}

func (s *sendNames) read(k string) nval {
	sl := s.slots[k]
	if sl == nil {
		return nval{e: s.slotCls(k)}
	}
	return nval{n: sl.nameSet, e: sl.cls}
}

// escape: v is stored where the walk does not follow, so its elements may be anything.
func (s *sendNames) escape(v nval) { s.unify(v.e, snTopClass) }

func (s *sendNames) local(name string) string { return "l:" + s.ctx + ":" + name }

func (s *sendNames) topVal(why string) nval { return nval{n: snTop(why), e: snTopClass} }

// record keeps a name operand's set for code generation.
func (s *sendNames) record(n parser.Node, v nameSet) {
	k := s.key(s.file, n)
	if old, ok := s.sites[k]; ok {
		v = snJoin(old, v)
	}
	s.sites[k] = v
	s.sitePos[k] = fmt.Sprintf("%s:%d", s.file.Name, s.file.line(n.GetLocation().StartOffset))
}

func (s *sendNames) ev(n parser.Node) nval { //nolint:cyclop,gocyclo,funlen,gocognit,maintidx // one case per node kind
	if n != nil && reflect.ValueOf(n).IsNil() { // an absent clause arrives as a typed nil
		return nval{n: snOther}
	}
	switch n := n.(type) {
	case nil:
		return nval{n: snOther}
	case *exprNode:
		return s.ev(n.Node)
	case *parser.ProgramNode:
		return s.ev(n.Statements)
	case *parser.StatementsNode:
		if n == nil {
			return nval{n: snOther}
		}
		v := nval{n: snOther}
		for _, x := range n.Body {
			v = s.ev(x)
		}
		return v
	case *parser.ParenthesesNode:
		return s.ev(n.Body)
	case *parser.SymbolNode:
		return nval{n: snLit(n.Unescaped.Value, 1)}
	case *parser.StringNode:
		return nval{n: snLit(n.Unescaped.Value, 2)}
	case *parser.InterpolatedStringNode:
		return nval{n: s.interp(n, n.Parts, 2)}
	case *parser.InterpolatedSymbolNode:
		return nval{n: s.interp(n, n.Parts, 1)}
	case *parser.IntegerNode, *parser.FloatNode, *parser.RationalNode, *parser.ImaginaryNode, *parser.NilNode, *parser.TrueNode,
		*parser.FalseNode, *parser.RegularExpressionNode, *parser.SourceFileNode, *parser.SourceLineNode, *parser.SourceEncodingNode:
		return nval{n: snOther}
	case *parser.InterpolatedRegularExpressionNode, *parser.RangeNode, *parser.DefinedNode:
		s.children(n)
		return nval{n: snOther}
	case *parser.ArrayNode:
		k := s.key(s.file, n)
		for _, el := range n.Elements {
			if sp, ok := el.(*parser.SplatNode); ok {
				s.store(k, s.elems(s.ev(sp.Expression)))
				continue
			}
			v := s.ev(el)
			s.store(k, v.n)
			s.escape(v)
		}
		s.find(k)
		return nval{n: snOther, e: k}
	case *parser.HashNode:
		return s.hash(n, n.Elements)
	case *parser.KeywordHashNode:
		return s.hash(n, n.Elements)
	case *parser.LambdaNode:
		s.lambdaBody(n.Parameters, n.Body)
		return nval{n: snOther}
	case *parser.LocalVariableReadNode:
		return s.read(s.local(n.Name))
	case *parser.ItLocalVariableReadNode:
		return s.read(s.local("it"))
	case *parser.LocalVariableWriteNode:
		v := s.ev(n.Value)
		s.flow(s.local(n.Name), v)
		return v
	case *parser.LocalVariableOrWriteNode:
		v := s.ev(n.Value)
		s.flow(s.local(n.Name), v)
		return s.read(s.local(n.Name))
	case *parser.LocalVariableAndWriteNode:
		v := s.ev(n.Value)
		s.flow(s.local(n.Name), v)
		return s.read(s.local(n.Name))
	case *parser.LocalVariableOperatorWriteNode:
		s.ev(n.Value)
		s.flow(s.local(n.Name), s.topVal("`"+n.BinaryOperator+"=`"))
		return s.topVal("`" + n.BinaryOperator + "=`")
	case *parser.InstanceVariableReadNode:
		return s.ivar(n.Name)
	case *parser.InstanceVariableWriteNode:
		v := s.ev(n.Value)
		s.flow("i:"+n.Name, v)
		return v
	case *parser.InstanceVariableOrWriteNode:
		s.flow("i:"+n.Name, s.ev(n.Value))
		return s.ivar(n.Name)
	case *parser.InstanceVariableAndWriteNode:
		s.flow("i:"+n.Name, s.ev(n.Value))
		return s.ivar(n.Name)
	case *parser.InstanceVariableOperatorWriteNode:
		s.ev(n.Value)
		s.flow("i:"+n.Name, s.topVal("`"+n.BinaryOperator+"=`"))
		return s.topVal("`" + n.BinaryOperator + "=`")
	case *parser.ClassVariableReadNode:
		return s.ivar(n.Name)
	case *parser.ClassVariableWriteNode:
		v := s.ev(n.Value)
		s.flow("i:"+n.Name, v)
		return v
	case *parser.ClassVariableOrWriteNode:
		s.flow("i:"+n.Name, s.ev(n.Value))
		return s.ivar(n.Name)
	case *parser.ClassVariableAndWriteNode:
		s.flow("i:"+n.Name, s.ev(n.Value))
		return s.ivar(n.Name)
	case *parser.GlobalVariableReadNode:
		return s.global("g:" + n.Name)
	case *parser.GlobalVariableWriteNode:
		v := s.ev(n.Value)
		s.written["g:"+n.Name] = true
		s.flow("g:"+n.Name, v)
		return v
	case *parser.GlobalVariableOrWriteNode:
		s.written["g:"+n.Name] = true
		s.flow("g:"+n.Name, s.ev(n.Value))
		return s.global("g:" + n.Name)
	case *parser.ConstantReadNode:
		return s.constant(n.Name)
	case *parser.ConstantPathNode:
		if n.Name == nil {
			return s.topVal("a constant path")
		}
		return s.constant(*n.Name)
	case *parser.ConstantWriteNode:
		v := s.ev(n.Value)
		s.written["k:"+n.Name] = true
		s.flow("k:"+n.Name, v)
		return v
	case *parser.ConstantOrWriteNode:
		s.written["k:"+n.Name] = true
		s.flow("k:"+n.Name, s.ev(n.Value))
		return s.constant(n.Name)
	case *parser.ConstantPathWriteNode:
		v := s.ev(n.Value)
		if n.Target != nil && n.Target.Name != nil {
			s.written["k:"+*n.Target.Name] = true
			s.flow("k:"+*n.Target.Name, v)
		}
		return v
	case *parser.ConstantPathOrWriteNode:
		v := s.ev(n.Value)
		if n.Target != nil && n.Target.Name != nil {
			s.written["k:"+*n.Target.Name] = true
			s.flow("k:"+*n.Target.Name, v)
			return s.constant(*n.Target.Name)
		}
		return v
	case *parser.MultiWriteNode:
		if arr, ok := n.Value.(*parser.ArrayNode); ok && n.Rest == nil && len(n.Rights) == 0 && !slices.ContainsFunc(arr.Elements, isSplat) {
			for i, t := range n.Lefts { // `a, @x = @x, nil`: each value goes to its own target, nothing is stored in an Array
				v := nval{n: snOther}
				if i < len(arr.Elements) {
					v = s.ev(arr.Elements[i])
				}
				s.target(t, v)
			}
			for _, el := range arr.Elements[min(len(n.Lefts), len(arr.Elements)):] {
				s.ev(el)
			}
			return nval{n: snOther, e: snTopClass}
		}
		v := s.ev(n.Value)
		el := nval{n: snJoin(s.elems(v), v.n), e: snTopClass}
		if v.e == "" {
			el.n = v.n
		}
		for _, t := range n.Lefts {
			s.target(t, el)
		}
		for _, t := range n.Rights {
			s.target(t, el)
		}
		if sp, ok := n.Rest.(*parser.SplatNode); ok && sp.Expression != nil {
			s.target(sp.Expression, nval{n: snOther, e: v.e})
		}
		return v
	case *parser.IfNode:
		s.ev(n.Predicate)
		return s.join(s.ev(n.Statements), s.ev(n.Subsequent))
	case *parser.UnlessNode:
		s.ev(n.Predicate)
		var els parser.Node
		if n.ElseClause != nil {
			els = n.ElseClause
		}
		return s.join(s.ev(n.Statements), s.ev(els))
	case *parser.ElseNode:
		return s.ev(n.Statements)
	case *parser.CaseNode:
		s.ev(n.Predicate)
		out := nval{}
		for _, w := range n.Conditions {
			if w, ok := w.(*parser.WhenNode); ok {
				for _, c := range w.Conditions {
					s.ev(c)
				}
				out = s.join(out, s.ev(w.Statements))
			}
		}
		if n.ElseClause != nil {
			out = s.join(out, s.ev(n.ElseClause))
		} else {
			out.n.add(snOther)
		}
		return out
	case *parser.CaseMatchNode:
		s.ev(n.Predicate)
		for _, c := range n.Conditions {
			s.bindTop(c, "a pattern")
			s.children(c)
		}
		s.ev(n.ElseClause)
		return s.topVal("a pattern match")
	case *parser.AndNode:
		return s.join(s.ev(n.Left), s.ev(n.Right))
	case *parser.OrNode:
		return s.join(s.ev(n.Left), s.ev(n.Right))
	case *parser.BeginNode:
		v := s.ev(n.Statements)
		if n.RescueClause != nil {
			v = s.join(v, s.ev(n.RescueClause))
		}
		if n.ElseClause != nil {
			v = s.join(v, s.ev(n.ElseClause))
		}
		if n.EnsureClause != nil {
			s.ev(n.EnsureClause.Statements)
		}
		return v
	case *parser.RescueNode:
		for _, x := range n.Exceptions {
			s.ev(x)
		}
		if n.Reference != nil {
			s.target(n.Reference, s.topVal("an exception"))
		}
		v := s.ev(n.Statements)
		if n.Subsequent != nil {
			v = s.join(v, s.ev(n.Subsequent))
		}
		return v
	case *parser.RescueModifierNode:
		return s.join(s.ev(n.Expression), s.ev(n.RescueExpression))
	case *parser.WhileNode:
		s.ev(n.Predicate)
		s.ev(n.Statements)
		return nval{n: snOther}
	case *parser.UntilNode:
		s.ev(n.Predicate)
		s.ev(n.Statements)
		return nval{n: snOther}
	case *parser.ForNode:
		v := s.ev(n.Collection)
		s.target(n.Index, nval{n: s.elems(v), e: snTopClass})
		s.ev(n.Statements)
		return v
	case *parser.ReturnNode:
		v := s.argsValue(n.Arguments)
		if s.lambda == 0 && s.cur != nil {
			s.flow(s.cur.ret, v)
		}
		return nval{n: snOther}
	case *parser.NextNode:
		if len(s.blocks) > 0 {
			v := s.argsValue(n.Arguments)
			s.escape(v)
			s.blocks[len(s.blocks)-1].add(v.n) // a per-pass accumulator: the slots it flows into report change
		} else {
			s.argsValue(n.Arguments)
		}
		return nval{n: snOther}
	case *parser.BreakNode:
		s.argsValue(n.Arguments)
		s.breaks = true
		return nval{n: snOther}
	case *parser.YieldNode:
		for _, a := range argList(n.Arguments) {
			if sp, ok := a.(*parser.SplatNode); ok {
				s.yieldVal(nval{n: s.elems(s.ev(sp.Expression)), e: snTopClass})
				continue
			}
			s.yieldVal(s.ev(a))
		}
		if s.cur == nil {
			return s.topVal("a block's value")
		}
		return s.read("b:" + s.cur.key)
	case *parser.SuperNode:
		return s.superCall(n.Arguments, n.Block, false)
	case *parser.ForwardingSuperNode:
		var b parser.Node
		if n.Block != nil {
			b = n.Block
		}
		return s.superCall(nil, b, true)
	case *parser.DefNode:
		s.def(n)
		return nval{n: snLit(n.Name, 1)}
	case *parser.ClassNode:
		s.ev(n.Superclass)
		s.inBody(n.Body)
		return nval{n: snOther, e: snTopClass}
	case *parser.ModuleNode:
		s.inBody(n.Body)
		return nval{n: snOther, e: snTopClass}
	case *parser.SingletonClassNode:
		s.ev(n.Expression)
		s.inBody(n.Body)
		return nval{n: snOther, e: snTopClass}
	case *parser.CallNode:
		return s.call(n)
	case *parser.CallOperatorWriteNode:
		r := s.ev(n.Receiver)
		s.ev(n.Value)
		s.callNamed(n, r, n.Receiver, n.ReadName, nil, nil)
		s.callWrite(r, n.Receiver, n.WriteName, s.topVal("`"+n.BinaryOperator+"=`"))
		return s.topVal("`" + n.BinaryOperator + "=`")
	case *parser.CallOrWriteNode:
		r := s.ev(n.Receiver)
		v := s.ev(n.Value)
		cur := s.callNamed(n, r, n.Receiver, n.ReadName, nil, nil)
		s.callWrite(r, n.Receiver, n.WriteName, v)
		return nval{n: snJoin(cur.n, v.n), e: snTopClass}
	case *parser.CallAndWriteNode:
		r := s.ev(n.Receiver)
		v := s.ev(n.Value)
		cur := s.callNamed(n, r, n.Receiver, n.ReadName, nil, nil)
		s.callWrite(r, n.Receiver, n.WriteName, v)
		return nval{n: snJoin(cur.n, v.n), e: snTopClass}
	case *parser.IndexOperatorWriteNode:
		r := s.ev(n.Receiver)
		s.argList(argList(n.Arguments))
		s.ev(n.Value)
		s.store(r.e, snTop("`[]"+n.BinaryOperator+"=`"))
		s.mutate(n.Receiver, r)
		return s.topVal("`[]" + n.BinaryOperator + "=`")
	case *parser.IndexOrWriteNode:
		r := s.ev(n.Receiver)
		s.argList(argList(n.Arguments))
		v := s.ev(n.Value)
		s.store(r.e, v.n)
		s.escape(v)
		return nval{n: snJoin(s.elems(r), v.n), e: snTopClass}
	case *parser.IndexAndWriteNode:
		r := s.ev(n.Receiver)
		s.argList(argList(n.Arguments))
		v := s.ev(n.Value)
		s.store(r.e, v.n)
		s.escape(v)
		return nval{n: snJoin(s.elems(r), v.n), e: snTopClass}
	case *parser.XStringNode, *parser.InterpolatedXStringNode, *parser.SelfNode:
		s.children(n)
		return s.topVal(strings.TrimPrefix(fmt.Sprintf("%T", n), "*parser."))
	}
	s.children(n)
	return s.topVal(strings.TrimPrefix(fmt.Sprintf("%T", n), "*parser."))
}

func (s *sendNames) children(n parser.Node) {
	for _, ch := range n.CompactChildNodes() {
		s.ev(ch)
	}
}

func argList(a *parser.ArgumentsNode) []parser.Node {
	if a == nil {
		return nil
	}
	return a.Arguments
}

func (s *sendNames) argsValue(a *parser.ArgumentsNode) nval {
	args := argList(a)
	switch len(args) {
	case 0:
		return nval{n: snOther}
	case 1:
		if _, ok := args[0].(*parser.SplatNode); !ok {
			return s.ev(args[0])
		}
	}
	k := s.key(s.file, a)
	for _, x := range args {
		if sp, ok := x.(*parser.SplatNode); ok {
			s.store(k, s.elems(s.ev(sp.Expression)))
			continue
		}
		v := s.ev(x)
		s.store(k, v.n)
		s.escape(v)
	}
	return nval{n: snOther, e: k}
}

func (s *sendNames) hash(n parser.Node, els []parser.Node) nval {
	k := s.key(s.file, n)
	c := s.find(k)
	if !c.hash {
		c.hash, s.changed = true, true
	}
	for _, el := range els {
		switch el := el.(type) {
		case *parser.AssocNode:
			s.escape(s.ev(el.Key))
			v := s.ev(el.Value)
			s.store(k, v.n)
			s.escape(v)
		case *parser.AssocSplatNode:
			s.store(k, s.elems(s.ev(el.Value)))
		default:
			s.escape(s.ev(el))
		}
	}
	return nval{n: snOther, e: k}
}

// hashNew is `Hash.new { |h, k| h[k] = :"convert_#{k}" }` (kramdown's dispatcher): a Hash holding what the block stores
// through its first parameter, and what the block answers, which `[]` may return without storing it.
func (s *sendNames) hashNew(n, recvN parser.Node, args []parser.Node, block parser.Node) (nval, bool) {
	cr, ok := recvN.(*parser.ConstantReadNode)
	b, isBlock := block.(*parser.BlockNode)
	if !ok || cr.Name != "Hash" || !isBlock || len(args) > 0 || s.ownHash() {
		return nval{}, false
	}
	ps, plain := snBlockParams(b)
	if !plain || len(ps) > 2 {
		return nval{}, false
	}
	k := s.key(s.file, n)
	c := s.find(k)
	if !c.hash {
		c.hash, s.changed = true, true
	}
	held := nval{n: snOther, e: k}
	for i, p := range ps {
		rp, ok := p.(*parser.RequiredParameterNode)
		switch {
		case !ok:
			s.bindTop(p, "a destructured block parameter")
		case i == 0:
			s.flow(s.local(rp.Name), held)
		default:
			s.flow(s.local(rp.Name), s.topVal("a Hash key"))
		}
	}
	acc, breaks := &nameSet{}, s.breaks // what its `next`s answer
	s.breaks = false
	s.blocks = append(s.blocks, acc)
	v := s.ev(b.Body)
	s.blocks = s.blocks[:len(s.blocks)-1]
	s.store(k, snJoin(*acc, v.n))
	s.escape(v)
	if s.breaks {
		s.store(k, snTop("a break's value"))
	}
	s.breaks = breaks
	return held, true
}

// ownHash reports a program or gem class named Hash in some namespace, which a bare `Hash` there may be.
func (s *sendNames) ownHash() bool {
	return slices.ContainsFunc(s.c.classList, func(k *Class) bool { return strings.HasSuffix(k.RubyName, "::Hash") })
}

// interp: every combination when each part's names are known, else the literal text at its ends, else Top.
func (s *sendNames) interp(n parser.Node, parts []parser.Node, kind uint8) nameSet {
	combos := []string{""}
	exact := true
	for _, p := range parts {
		var v nameSet
		switch p := p.(type) {
		case *parser.StringNode:
			v = snLit(p.Unescaped.Value, 2)
		case *parser.EmbeddedStatementsNode:
			v = s.ev(p.Statements).n
		default:
			s.ev(p)
			exact = false
			continue
		}
		if v.top || v.other || len(v.pats) > 0 || len(v.lits) == 0 || len(combos)*len(v.lits) > snMaxLits {
			exact = false
			continue
		}
		if !exact {
			continue
		}
		var next []string
		for _, c := range combos {
			for l := range v.lits {
				next = append(next, c+l)
			}
		}
		combos = next
	}
	if exact {
		out := nameSet{lits: map[string]uint8{}}
		for _, c := range combos {
			out.lits[c] = kind
		}
		return out
	}
	if pre, suf, ok := namePattern(n); ok {
		return nameSet{pats: []namePat{{pre, suf}}}
	}
	return snTop("an interpolation with no literal end")
}

func (s *sendNames) ivar(name string) nval {
	v := s.read("i:" + name)
	if w := s.slots["i:*"]; w != nil { // a computed instance_variable_set may have written any ivar
		v.n = snJoin(v.n, w.nameSet)
		s.unify(v.e, w.cls)
	}
	return v
}

func (s *sendNames) global(k string) nval {
	if !s.written[k] {
		return s.topVal("global " + k[2:] + ", which no Ruby writes")
	}
	return s.read(k)
}

func (s *sendNames) constant(name string) nval {
	if s.constTop != "" {
		return s.topVal(s.constTop)
	}
	var out nval
	matched := false
	for p := range s.constPats {
		if p.match(name) {
			pv := s.read(constPatKey(p))
			if !matched {
				out, matched = s.read("k:"+name), true
			}
			out.n = snJoin(out.n, pv.n)
			s.unify(out.e, pv.e)
		}
	}
	if matched {
		return out
	}
	if !s.written["k:"+name] {
		return s.topVal("constant " + name + ", which no Ruby assigns")
	}
	return s.read("k:" + name)
}

func constPatKey(p namePat) string { return "kp:" + p.pre + "*" + p.suf }

// target writes v to an assignment's target.
func (s *sendNames) target(t parser.Node, v nval) {
	switch t := t.(type) {
	case *parser.LocalVariableTargetNode:
		s.flow(s.local(t.Name), v)
	case *parser.RequiredParameterNode:
		s.flow(s.local(t.Name), v)
	case *parser.InstanceVariableTargetNode:
		s.flow("i:"+t.Name, v)
	case *parser.ClassVariableTargetNode:
		s.flow("i:"+t.Name, v)
	case *parser.GlobalVariableTargetNode:
		s.written["g:"+t.Name] = true
		s.flow("g:"+t.Name, v)
	case *parser.ConstantTargetNode:
		s.written["k:"+t.Name] = true
		s.flow("k:"+t.Name, v)
	case *parser.ConstantPathTargetNode:
		if t.Name != nil {
			s.written["k:"+*t.Name] = true
			s.flow("k:"+*t.Name, v)
		}
	case *parser.IndexTargetNode:
		r := s.ev(t.Receiver)
		s.argList(argList(t.Arguments))
		s.store(r.e, v.n)
		s.escape(v)
		s.mutate(t.Receiver, r)
	case *parser.CallTargetNode:
		r := s.ev(t.Receiver)
		s.callWrite(r, t.Receiver, t.Name, v)
	case *parser.SplatNode:
		if t.Expression != nil {
			s.target(t.Expression, nval{n: snOther, e: snTopClass})
		}
	default:
		s.bindTop(t, "a nested target")
	}
}

// bindTop: every local a pattern or nested target binds may hold anything.
func (s *sendNames) bindTop(n parser.Node, why string) {
	switch p := n.(type) { // a def's or block's absent parameter list arrives as a typed nil
	case *parser.ParametersNode:
		if p == nil {
			return
		}
	case *parser.BlockParametersNode:
		if p == nil {
			return
		}
	}
	walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.LocalVariableTargetNode:
			s.flow(s.local(x.Name), s.topVal(why))
		case *parser.RequiredParameterNode:
			s.flow(s.local(x.Name), s.topVal(why))
		case *parser.OptionalParameterNode:
			s.flow(s.local(x.Name), s.topVal(why))
		case *parser.RestParameterNode:
			if x.Name != nil {
				s.flow(s.local(*x.Name), s.topVal(why))
			}
		case *parser.RequiredKeywordParameterNode:
			s.flow(s.local(x.Name), s.topVal(why))
		case *parser.OptionalKeywordParameterNode:
			s.flow(s.local(x.Name), s.topVal(why))
		case *parser.KeywordRestParameterNode:
			if x.Name != nil {
				s.flow(s.local(*x.Name), s.topVal(why))
			}
		case *parser.BlockParameterNode:
			if x.Name != nil {
				s.flow(s.local(*x.Name), nval{n: snOther})
			}
		case *parser.ImplicitRestNode, *parser.NumberedParametersNode, *parser.ItParametersNode:
			for i := 1; i <= 9; i++ {
				s.flow(s.local("_"+strconv.Itoa(i)), s.topVal(why))
			}
			s.flow(s.local("it"), s.topVal(why))
		}
		return false, true
	})
}

func (s *sendNames) inBody(body parser.Node) {
	ctx, cur, lam, blocks := s.ctx, s.cur, s.lambda, s.blocks
	s.ctx, s.cur, s.lambda, s.blocks = "body:"+s.file.Name, nil, 0, nil
	s.ev(body)
	s.ctx, s.cur, s.lambda, s.blocks = ctx, cur, lam, blocks
}

func (s *sendNames) lambdaBody(params, body parser.Node) {
	s.bindTop(params, "a lambda's parameter")
	s.defaults(params)
	s.lambda++
	s.ev(body)
	s.lambda--
}

// defaults evaluates parameter defaults into their slots.
func (s *sendNames) defaults(params parser.Node) {
	var ps *parser.ParametersNode
	switch p := params.(type) {
	case *parser.BlockParametersNode:
		ps = p.Parameters
	case *parser.ParametersNode:
		ps = p
	}
	if ps == nil {
		return
	}
	for _, o := range ps.Optionals {
		if o, ok := o.(*parser.OptionalParameterNode); ok {
			s.flow(s.local(o.Name), s.ev(o.Value))
		}
	}
	for _, o := range ps.Keywords {
		if o, ok := o.(*parser.OptionalKeywordParameterNode); ok {
			s.flow(s.local(o.Name), s.ev(o.Value))
		}
	}
	if ps.Block != nil && amperParam(ps).Name != nil {
		s.flow(s.local(*amperParam(ps).Name), nval{n: snOther}) // a block is a Proc or nil, never a name
	}
}

func (s *sendNames) def(n *parser.DefNode) {
	if !s.live[n] && s.c.gemFile(s.file) { // a gem method decision 169 pruned is never compiled, so its body never runs
		return
	}
	ctx, cur, lam, blocks, pre := s.ctx, s.cur, s.lambda, s.blocks, s.prelude
	d := newSnDef(n, s.key(s.file, n))
	s.ctx, s.cur, s.lambda, s.blocks = d.key, d, 0, nil
	if s.prelude || s.topNames[n.Name] || s.topNames["initialize:"+s.file.Name+":"+strconv.Itoa(n.Location.StartOffset)] || s.allTop != "" {
		why := "a parameter of " + n.Name + ", which Ruby or the runtime may call with anything"
		if s.prelude {
			why = "a core library parameter"
		}
		if s.allTop != "" {
			why = s.allTop
		}
		s.bindTop(n.Parameters, why)
	}
	if n.Parameters != nil {
		if _, ok := n.Parameters.KeywordRest.(*parser.ForwardingParameterNode); ok {
			s.bindTop(n.Parameters, "a `...` parameter")
		}
	}
	s.defaults(n.Parameters)
	s.flow(d.ret, s.ev(n.Body))
	s.ctx, s.cur, s.lambda, s.blocks, s.prelude = ctx, cur, lam, blocks, pre
}

func (s *sendNames) yieldVal(v nval) {
	if s.cur == nil {
		return
	}
	s.flow("y:"+s.cur.key, nval{n: v.n})
	s.escape(v)
}

func (s *sendNames) superCall(an *parser.ArgumentsNode, block parser.Node, zsuper bool) nval {
	if s.cur == nil {
		s.argList(argList(an))
		return s.topVal("super outside a def")
	}
	var args []parser.Node
	if zsuper {
		args = s.ownParamReads(s.cur.node)
	} else {
		args = argList(an)
	}
	vals := s.argList(args)
	defs := s.defs[s.cur.name]
	s.flowArgs(defs, args, vals)
	s.passBlock(block, s.cur.name)
	if out, ok := s.superResult(s.cur); ok {
		return nval{n: out, e: snTopClass}
	}
	return s.topVal("super")
}

// callWrite is `recv.x = v`: an attr writer's ivar, or each def of the writer's name.
func (s *sendNames) callWrite(recv nval, recvN parser.Node, name string, v nval) {
	if base := strings.TrimSuffix(name, "="); s.attrW[base] {
		s.flow("i:@"+base, v)
	}
	if name == "[]=" {
		s.store(recv.e, v.n)
		s.escape(v)
		s.mutate(recvN, recv)
	}
	for _, d := range s.defs[name] {
		if ps := d.node.Parameters; ps != nil && len(ps.Requireds) > 0 {
			if rp, ok := ps.Requireds[len(ps.Requireds)-1].(*parser.RequiredParameterNode); ok {
				s.flow("l:"+d.key+":"+rp.Name, v)
				continue
			}
		}
		s.topReach(nameSet{lits: map[string]uint8{name: 1}}, "a writer of another shape")
	}
	if len(s.defs[name]) == 0 && !s.attrW[strings.TrimSuffix(name, "=")] {
		s.escape(v)
	}
}

// ownParamReads are reads of a def's own parameters, as a zsuper passes them.
func (s *sendNames) ownParamReads(n *parser.DefNode) []parser.Node {
	ps := n.Parameters
	if ps == nil {
		return nil
	}
	var out []parser.Node
	rd := func(p parser.Node) {
		switch p := p.(type) {
		case *parser.RequiredParameterNode:
			out = append(out, &parser.LocalVariableReadNode{Location: p.Location, Name: p.Name})
		case *parser.OptionalParameterNode:
			out = append(out, &parser.LocalVariableReadNode{Location: p.Location, Name: p.Name})
		case *parser.RestParameterNode:
			if p.Name != nil {
				out = append(out, &parser.SplatNode{Location: p.Location, Expression: &parser.LocalVariableReadNode{Location: p.Location, Name: *p.Name}})
			} else {
				out = append(out, &parser.SplatNode{Location: p.Location})
			}
		default:
			out = append(out, &parser.SplatNode{Location: p.GetLocation()})
		}
	}
	for _, p := range ps.Requireds {
		rd(p)
	}
	for _, p := range ps.Optionals {
		rd(p)
	}
	if ps.Rest != nil {
		rd(ps.Rest)
	}
	for _, p := range ps.Posts {
		rd(p)
	}
	if len(ps.Keywords) > 0 || ps.KeywordRest != nil {
		var els []parser.Node
		for _, k := range ps.Keywords {
			var name string
			switch k := k.(type) {
			case *parser.RequiredKeywordParameterNode:
				name = k.Name
			case *parser.OptionalKeywordParameterNode:
				name = k.Name
			}
			loc := k.GetLocation()
			els = append(els, &parser.AssocNode{Location: loc, Key: &parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: strings.TrimSuffix(name, ":")}},
				Value: &parser.LocalVariableReadNode{Location: loc, Name: strings.TrimSuffix(name, ":")}})
		}
		if ps.KeywordRest != nil {
			els = append(els, &parser.AssocSplatNode{Location: ps.KeywordRest.GetLocation()})
		}
		out = append(out, &parser.KeywordHashNode{Location: n.Location, Elements: els})
	}
	return out
}

// argList evaluates a call's arguments: a splat's value is its operand's, a keyword hash's the Hash.
func (s *sendNames) argList(args []parser.Node) []nval {
	vals := make([]nval, len(args))
	for i, a := range args {
		switch a := a.(type) {
		case *parser.SplatNode:
			if a.Expression == nil {
				vals[i] = s.topVal("an anonymous splat")
			} else {
				vals[i] = s.ev(a.Expression)
			}
		case *parser.BlockArgumentNode:
			vals[i] = nval{n: snOther}
		case *parser.ForwardingArgumentsNode:
			vals[i] = s.topVal("`...`")
		default:
			vals[i] = s.ev(a)
		}
	}
	return vals
}

// flowArgs binds a call's arguments to each def's parameters as Ruby does: leading, optional, rest, trailing, keywords.
func (s *sendNames) flowArgs(defs []*snDef, args []parser.Node, vals []nval) { //nolint:cyclop,gocognit // Ruby's argument binding
	if len(defs) == 0 {
		return
	}
	var pos []nval
	var kw parser.Node
	splat := -1
	for i, a := range args {
		switch a.(type) {
		case *parser.KeywordHashNode:
			if i == len(args)-1 {
				kw = a
			}
		case *parser.SplatNode, *parser.ForwardingArgumentsNode:
			if splat < 0 {
				splat = len(pos)
			}
		}
		if a == kw {
			continue
		}
		pos = append(pos, vals[i])
	}
	if splat >= 0 { // from the splat on, any argument may land in any later slot
		rest := nameSet{}
		for i := splat; i < len(pos); i++ {
			rest.add(snJoin(s.elems(pos[i]), pos[i].n))
			s.escape(pos[i])
		}
		for i := splat; i < len(pos); i++ {
			pos[i] = nval{n: rest, e: snTopClass}
		}
	}
	var kwPos []nval // pos and the keywords as a Hash, for the defs that take none
	for _, d := range defs {
		ps := d.node.Parameters
		ctx := d.key
		slot := func(name string) string { return "l:" + ctx + ":" + name }
		if ps == nil {
			continue
		}
		hasKw := len(ps.Keywords) > 0 || ps.KeywordRest != nil
		p := pos
		if kw != nil && !hasKw {
			if kwPos == nil {
				kwPos = append(slices.Clone(pos), s.ev(kw))
			}
			p = kwPos
		}
		bind := func(param parser.Node, v nval) {
			switch param := param.(type) {
			case *parser.RequiredParameterNode:
				sl := s.params[param]
				if sl == nil {
					sl = s.slot(slot(param.Name))
					s.params[param] = sl
				}
				s.flowTo(sl, v)
			case *parser.OptionalParameterNode:
				s.flow(slot(param.Name), v)
			default:
				ctxSave := s.ctx
				s.ctx = ctx
				s.bindTop(param, "a destructured parameter")
				s.ctx = ctxSave
			}
		}
		req, post, opt := len(ps.Requireds), len(ps.Posts), len(ps.Optionals)
		n := len(p)
		if splat < 0 && (n < req+post || ps.Rest == nil && n > req+post+opt) { // an ArgumentError: the body does not run
			continue
		}
		if splat >= 0 { // a splat's length is not known: every positional slot from it may take any of its values
			for i, r := range ps.Requireds {
				bind(r, s.posVal(p, i, splat))
			}
			for i, o := range ps.Optionals {
				bind(o, s.posVal(p, req+i, splat))
			}
			for i, r := range ps.Posts {
				bind(r, s.posVal(p, req+opt+i, splat))
			}
			if rp, ok := ps.Rest.(*parser.RestParameterNode); ok && rp.Name != nil {
				s.flow(slot(*rp.Name), nval{n: snOther})
				for _, v := range p {
					s.store(s.slotCls(slot(*rp.Name)), v.n)
				}
			}
		} else {
			avail := max(n-req-post, 0)
			i := 0
			for _, r := range ps.Requireds {
				if i < n {
					bind(r, p[i])
				}
				i++
			}
			for k, o := range ps.Optionals {
				if k < avail && i < n {
					bind(o, p[i])
					i++
				}
			}
			restN := max(avail-opt, 0)
			if rp, ok := ps.Rest.(*parser.RestParameterNode); ok && rp.Name != nil {
				s.flow(slot(*rp.Name), nval{n: snOther})
				for k := 0; k < restN && i+k < n; k++ {
					s.store(s.slotCls(slot(*rp.Name)), p[i+k].n)
					s.escape(p[i+k])
				}
			}
			for k, r := range ps.Posts {
				if j := n - post + k; j >= 0 && j < n {
					bind(r, p[j])
				}
			}
		}
		if hasKw {
			s.flowKeywords(ctx, ps, kw)
		}
		if _, ok := ps.KeywordRest.(*parser.ForwardingParameterNode); ok {
			ctxSave := s.ctx
			s.ctx = ctx
			s.bindTop(ps, "a `...` parameter")
			s.ctx = ctxSave
		}
	}
	for i, a := range args { // a def that edits its parameter in place edits the caller's String too (decision 405)
		if i < len(pos) && s.mutParam[defsName(defs)+":"+strconv.Itoa(i)] {
			s.mutate(a, vals[i])
		}
	}
}

func defsName(defs []*snDef) string {
	if len(defs) == 0 {
		return ""
	}
	return defs[0].name
}

func (s *sendNames) posVal(p []nval, i, splat int) nval {
	if i < splat && i < len(p) {
		return p[i]
	}
	if splat < len(p) {
		return p[splat]
	}
	return nval{n: snOther}
}

func (s *sendNames) flowKeywords(ctx string, ps *parser.ParametersNode, kw parser.Node) {
	slot := func(name string) string { return "l:" + ctx + ":" + strings.TrimSuffix(name, ":") }
	given := map[string]nval{}
	splat := false
	if kh, ok := kw.(*parser.KeywordHashNode); ok {
		for _, el := range kh.Elements {
			switch el := el.(type) {
			case *parser.AssocNode:
				v := s.ev(el.Value)
				if lit := literalName(el.Key); lit != "" {
					given[lit] = v
				} else {
					splat = true
				}
			default:
				splat = true
			}
		}
	}
	for _, k := range ps.Keywords {
		var name string
		switch k := k.(type) {
		case *parser.RequiredKeywordParameterNode:
			name = k.Name
		case *parser.OptionalKeywordParameterNode:
			name = k.Name
		}
		name = strings.TrimSuffix(name, ":")
		if v, ok := given[name]; ok {
			s.flow(slot(name), v)
		} else if splat {
			s.flow(slot(name), s.topVal("a `**` argument"))
		}
		delete(given, name)
	}
	if kr, ok := ps.KeywordRest.(*parser.KeywordRestParameterNode); ok && kr.Name != nil {
		s.flow(slot(*kr.Name), nval{n: snOther})
		for _, v := range given {
			s.store(s.slotCls(slot(*kr.Name)), v.n)
		}
		if splat {
			s.store(s.slotCls(slot(*kr.Name)), snTop("a `**` argument"))
		}
	}
}

// mutate: the String n holds is edited in place.
func (s *sendNames) mutate(n parser.Node, v nval) {
	if !v.n.top && len(v.n.lits) == 0 && len(v.n.pats) == 0 {
		return
	}
	why := "a String edited in place"
	if x, ok := n.(*exprNode); ok {
		n = x.Node
	}
	switch n := n.(type) {
	case *parser.LocalVariableReadNode:
		s.flow(s.local(n.Name), s.topVal(why))
		if src, ok := s.from[s.local(n.Name)]; ok { // a block parameter edited in place edits its element (decision 444)
			s.store(src, snTop(why))
		}
		if s.cur != nil && s.cur.node.Parameters != nil {
			for i, p := range s.cur.node.Parameters.Requireds {
				if rp, ok := p.(*parser.RequiredParameterNode); ok && rp.Name == n.Name && !s.mutParam[s.cur.name+":"+strconv.Itoa(i)] {
					s.mutParam[s.cur.name+":"+strconv.Itoa(i)], s.changed = true, true
				}
			}
		}
		return
	case *parser.InstanceVariableReadNode:
		s.flow("i:"+n.Name, s.topVal(why))
		return
	case *parser.ClassVariableReadNode:
		s.flow("i:"+n.Name, s.topVal(why))
		return
	case *parser.GlobalVariableReadNode:
		s.flow("g:"+n.Name, s.topVal(why))
		return
	}
	for l, k := range v.n.lits { // through an alias the walk cannot name: every set holding the text is Top
		if k&2 != 0 && !s.poison[l] {
			s.poison[l], s.changed = true, true
		}
	}
	if call, ok := n.(*parser.CallNode); ok && call.Receiver != nil && s.attrR[call.Name] {
		s.flow("i:@"+call.Name, s.topVal(why))
	}
}

var (
	snSame = map[string]bool{"freeze": true, "dup": true, "clone": true, "itself": true, "-@": true, "+@": true, "then": true, "tap": true,
		"yield_self": true, "each": true, "each_with_index": true, "each_value": true, "each_pair": true, "each_entry": true, "reverse_each": true,
		"select": true, "filter": true, "reject": true, "sort": true, "sort_by": true, "uniq": true, "compact": true, "reverse": true, "take": true,
		"drop": true, "take_while": true, "drop_while": true, "to_a": true, "entries": true, "values": true, "to_set": true, "lazy": true,
		"grep": true, "grep_v": true, "shuffle": true, "rotate": true, "min": false, "values_at": true, "select!": true, "reject!": true,
		"uniq!": true, "compact!": true, "sort!": true, "sort_by!": true, "reverse!": true, "shuffle!": true, "delete_if": true, "keep_if": true,
		"filter!": true, "rotate!": true, "slice": false, "-": true, "&": true}
	snElem = map[string]bool{"first": true, "last": true, "[]": true, "fetch": true, "dig": true, "sample": true, "min": true, "max": true,
		"shift": true, "pop": true, "at": true, "find": true, "detect": true, "min_by": true, "max_by": true, "delete": true, "slice!": true,
		"delete_at": true}
	snNameConv = map[string]bool{"to_sym": true, "intern": true, "to_s": true, "to_str": true, "id2name": true, "name": true}
	snPush     = map[string]bool{"<<": true, "push": true, "append": true, "unshift": true, "prepend": true, "insert": true, "add": true,
		"add?": true, "store": true, "[]=": true}
	snMerge = map[string]bool{"concat": true, "replace": true, "merge!": true, "update": true, "|": true, "+": true, "merge": true,
		"union": true}
	snIter = map[string]bool{"each": true, "each_with_index": true, "each_with_object": true, "map": true, "collect": true, "flat_map": true,
		"collect_concat": true, "select": true, "filter": true, "reject": true, "find": true, "detect": true, "find_index": true, "index": true,
		"any?": true, "all?": true, "none?": true, "one?": true, "count": true, "sort_by": true, "min_by": true, "max_by": true,
		"group_by": true, "partition": true, "filter_map": true, "sum": true, "each_entry": true, "reverse_each": true, "inject": true,
		"reduce": true, "each_value": true, "each_pair": true, "transform_values": true, "delete_if": true, "keep_if": true,
		"select!": true, "reject!": true, "map!": true, "collect!": true, "filter!": true, "take_while": true, "drop_while": true,
		"uniq": true, "sort_by!": true, "each_slice": false, "chunk_while": false, "to_h": false, "tally_by": true, "sum_by": false,
		"find_all": true, "then": true, "tap": true, "yield_self": true}
	snOtherResult = map[string]bool{"==": true, "!=": true, "<": true, ">": true, "<=": true, ">=": true, "<=>": true, "===": true,
		"=~": true, "!": true, "size": true, "length": true, "count": true, "empty?": true, "nil?": true, "is_a?": true, "kind_of?": true,
		"instance_of?": true, "respond_to?": true, "equal?": true, "eql?": true, "hash": true, "object_id": true, "frozen?": true,
		"include?": true, "key?": true, "has_key?": true, "member?": true, "start_with?": true, "end_with?": true, "any?": true,
		"all?": true, "none?": true, "one?": true, "puts": true, "print": true, "p": true, "raise": true, "fail": true, "warn": true,
		"method": true, "public_method": true, "instance_method": true, "lambda": true, "proc": true, "to_proc": true, "class": true,
		"is_?": true, "block_given?": true, "require": true, "require_relative": true, "loop": true, "times": true, "upto": true,
		"to_i": true, "to_f": true, "abs": true, "zero?": true, "positive?": true, "negative?": true, "define_method": false,
		"instance_variable_defined?": true, "const_defined?": true, "method_defined?": true, "private_method_defined?": true, "protected_method_defined?": true,
		"public_method_defined?": true, "attr_reader": true, "attr_accessor": true, "attr_writer": true, "private": false,
		"index": true, "find_index": true, "sum": true, "join": true}
	// a String argument these keep or edit in place (an outbuf), so its text may change behind the walk
	snArgKeep = map[string]bool{"read": true, "readpartial": true, "sysread": true, "read_nonblock": true, "recv": true,
		"recv_nonblock": true, "recvfrom": true, "gets": true}
)

func (s *sendNames) call(n *parser.CallNode) nval {
	var recv nval
	if n.Receiver != nil {
		recv = s.ev(n.Receiver)
	}
	return s.callNamed(n, recv, n.Receiver, n.Name, callArgs(n), n.Block)
}

func (s *sendNames) callNamed(n parser.Node, recv nval, recvN parser.Node, name string, args []parser.Node, block parser.Node) nval { //nolint:cyclop,gocyclo,funlen,gocognit,maintidx // one case per call the walk models
	switch name {
	case "send", "public_send", "__send__":
		if name == "send" && s.prelude && s.cur != nil && s.cur.name == "send" { // a socket's or Ractor port's own send, forwarded to its handle
			s.argList(args)
			return s.topVal("a socket's send")
		}
		if len(args) > 0 && !isSplat(args[0]) {
			if lit := literalName(args[0]); lit != "" {
				return s.callNamed(n, recv, recvN, lit, args[1:], block)
			}
			v := s.ev(args[0])
			s.record(args[0], v.n)
			vals := s.argList(args[1:])
			defs := s.reachOn(n, v.n)
			if v.n.top && len(args) > 1 && len(defs) == len(s.allDefs) && s.c.env.PruneDebug && !s.printed[s.pos(n)] {
				s.printed[s.pos(n)] = true
				fmt.Fprintf(os.Stderr, "rugaroo: send names %s: its arguments reach every def: %s\n", s.pos(n), v.n.why)
			}
			s.flowArgs(defs, args[1:], vals)
			s.passBlock(block, "")
			return s.topVal("a computed send")
		}
		vals := s.argList(args)
		for _, v := range vals {
			s.escape(v)
		}
		s.passBlock(block, "")
		if defs, ok := s.scalarSend(n); ok {
			s.mutate(recvN, recv) // the name may be a String's `<<`
			s.flowArgs(defs, args, vals)
			return s.topVal("a computed send")
		}
		if s.allTop == "" {
			s.allTop, s.changed = "a send of a splat's first element", true
		}
		return s.topVal("a computed send")
	case "respond_to?":
		if len(args) > 0 && literalName(args[0]) != "" {
			s.respondLits[literalName(args[0])] = true
		}
		if len(args) > 0 && literalName(args[0]) == "" {
			v := s.ev(args[0])
			s.record(args[0], v.n)
			s.argList(args[1:])
			return nval{n: snOther}
		}
	case "method", "public_method", "instance_method", "public_instance_method", "singleton_method", "define_method":
		if len(args) > 0 && literalName(args[0]) == "" && !isSplat(args[0]) {
			v := s.ev(args[0])
			if name != "define_method" { // a Method object of a computed name is called with anything
				s.topReach(v.n, "a Method object of a computed name at "+s.pos(args[0]))
			}
			s.argList(args[1:])
			s.passBlock(block, "")
			if name == "define_method" {
				return nval{n: v.n}
			}
			return nval{n: snOther}
		}
	case "instance_variable_get":
		if len(args) == 1 {
			if lit := literalName(args[0]); lit != "" {
				return s.ivar(lit)
			}
			s.ev(args[0])
			return s.topVal("instance_variable_get of a computed name")
		}
	case "instance_variable_set", "class_variable_set":
		if len(args) == 2 {
			v := s.ev(args[1])
			if lit := literalName(args[0]); lit != "" {
				s.flow("i:"+lit, v)
			} else {
				s.ev(args[0])
				s.flow("i:*", v)
			}
			return v
		}
	case "const_set":
		if len(args) == 2 {
			v := s.ev(args[1])
			if lit := literalName(args[0]); lit != "" {
				s.written["k:"+lit] = true
				s.flow("k:"+lit, v)
			} else {
				// a bounded name writes only the constants it names (decision 558)
				nv := s.ev(args[0])
				switch {
				case nv.n.top:
					if s.constTop == "" {
						s.constTop, s.changed = "const_set of a computed name at "+s.pos(args[0])+" ("+nv.n.why+")", true
					}
				default:
					for l := range nv.n.lits {
						s.written["k:"+l] = true
						s.flow("k:"+l, v)
					}
					for _, p := range nv.n.pats {
						if !s.constPats[p] {
							s.constPats[p], s.changed = true, true
						}
						s.flow(constPatKey(p), v)
					}
				}
			}
			return v
		}
	case "__method__", "__callee__":
		if s.cur != nil && len(args) == 0 && recvN == nil {
			return nval{n: snLit(s.cur.name, 1)}
		}
	case "new", "exception":
		if v, ok := s.hashNew(n, recvN, args, block); ok && name == "new" {
			return v
		}
		vals := s.argList(args)
		if !s.prelude { // a core library `new` passes on its own parameters; an Exception's initialize takes anything (index)
			s.flowArgs(s.defs["initialize"], args, vals)
		}
		s.passBlock(block, "")
		if cr, ok := recvN.(*parser.ConstantReadNode); ok && cr.Name == "Set" && len(vals) == 1 {
			return nval{n: snOther, e: vals[0].e}
		}
		return nval{n: snOther, e: snTopClass}
	case "raise", "fail":
		vals := s.argList(args)
		if len(args) >= 2 && !s.prelude {
			s.flowArgs(s.defs["initialize"], args[1:], vals[1:])
		}
		return nval{n: snOther}
	case "lambda", "proc":
		if b, ok := block.(*parser.BlockNode); ok && recvN == nil {
			s.lambdaBody(b.Parameters, b.Body)
			return nval{n: snOther}
		}
	}
	vals := s.argList(args)
	defs, opaque := s.targets(n, name)
	if !s.prelude {
		s.flowArgs(defs, args, vals)
	}
	out := nameSet{}
	known := false // the result is the defs' and models' only
	rets := make([]nval, 0, len(defs)+1)
	for _, d := range defs {
		rets = append(rets, s.read(d.ret))
	}
	if len(args) == 0 && s.attrR[name] {
		rets = append(rets, s.ivar("@"+name))
	}
	ret := s.join(rets...) // what the defs and attrs return: joined once, not once per def
	out.add(ret.n)
	if strings.HasSuffix(name, "=") && len(args) == 1 && s.attrW[strings.TrimSuffix(name, "=")] {
		s.flow("i:@"+strings.TrimSuffix(name, "="), vals[0])
	}
	if recvN != nil && name == "[]=" && len(vals) > 0 { // a Hash or Array store; a String's `[]=` edits it in place
		last := vals[len(vals)-1]
		s.store(recv.e, last.n)
		s.escape(last)
		s.mutate(recvN, recv)
	}
	var e string
	switch {
	case snNameConv[name] && recvN != nil && len(args) == 0:
		if !recv.n.other {
			out.add(recv.n)
			known = true
		}
	case snElem[name] && recvN != nil:
		switch {
		case len(args) > 0 && (name == "first" || name == "last" || name == "sample" || name == "min" || name == "max"):
			e, known = recv.e, true
			out.add(snOther)
		case recv.n.empty() || name != "[]" && name != "slice!" && name != "delete": // a String's `[]` is any substring
			out.add(s.elems(recv))
			known = true
		}
		if name == "fetch" && len(vals) > 1 {
			out.add(vals[1].n)
		}
	case snSame[name] && recvN != nil:
		out.add(recv.n)
		e, known = recv.e, true
	case snMerge[name] && recvN != nil && len(vals) == 1:
		if name == "+" && !recv.n.empty() {
			out.add(snTop("`+` of a name"))
			s.escape(vals[0])
		} else {
			s.unify(recv.e, vals[0].e)
			if vals[0].e == "" {
				s.store(recv.e, snTop(name+" of a value the walk does not follow"))
			}
			out.add(snOther)
			e, known = recv.e, true
		}
		if name == "concat" || name == "replace" || name == "prepend" {
			s.mutate(recvN, recv)
		}
	case snPush[name] && recvN != nil && len(vals) > 0:
		for i, v := range vals {
			if name == "insert" && i == 0 || name == "store" && i == 0 {
				continue
			}
			s.store(recv.e, v.n)
			s.escape(v)
		}
		if name == "<<" || name == "prepend" || name == "insert" {
			s.mutate(recvN, recv)
		}
		out.add(snOther)
		e, known = recv.e, true
	case snOtherResult[name], strings.HasSuffix(name, "?") && len(defs) == 0:
		out.add(snOther)
		known = true
	}
	if strings.HasSuffix(name, "!") && recvN != nil && name != "!" && !snSame[name] { // `sub!`, `upcase!`: the String is edited in place
		s.mutate(recvN, recv)
	}
	if !known && opaque {
		out.add(s.coreResult(name))
		e = snTopClass
		for _, v := range vals {
			s.escape(v)
		}
		if snArgKeep[name] {
			for i, a := range args {
				s.mutate(a, vals[i])
			}
		}
	}
	switch {
	case e == "" && ret.e == "":
		e = snTopClass
	case e == "":
		e = ret.e
	default:
		s.unify(e, ret.e)
	}
	res := s.block(recv, name, block, defs, opaque, vals)
	if snIter[name] && (name == "map" || name == "collect" || name == "flat_map" || name == "filter_map" || name == "collect_concat" || name == "transform_values") && res != nil {
		k := s.key(s.file, n) + ":map"
		s.store(k, res.n)
		if name == "flat_map" || name == "collect_concat" {
			s.store(k, s.elems(*res))
		} else {
			s.escape(*res)
		}
		return nval{n: snOther, e: k}
	}
	if res != nil && (name == "map!" || name == "collect!") {
		s.store(recv.e, res.n)
		s.escape(*res)
	}
	if res != nil && (name == "then" || name == "yield_self") { // the block's value, not the receiver
		out.add(res.n)
		s.unify(e, res.e)
	}
	if s.breaks {
		out.add(snTop("a break's value"))
	}
	s.breaks = false
	return nval{n: out, e: e}
}

// coreMayName is mayHoldName for a core method's declared return, where a module type (Numeric, which `/` returns)
// holds a name only when a String or Symbol class includes it: a core library value is made by its class.
func (s *sendNames) coreMayName(t Type) bool {
	switch t := t.(type) {
	case TOpt:
		return s.coreMayName(t.Elem)
	case TUnion:
		return slices.ContainsFunc(t.Members, s.coreMayName)
	case TClass:
		if t.C != nil && t.C.IsModule && !t.C.universal {
			str, sym := s.c.classes["String"], s.c.classes["Symbol"]
			for _, k := range s.c.classList {
				if k.metaOf == nil && (str != nil && k.isSubclassOf(str) || sym != nil && k.isSubclassOf(sym)) && k.isSubclassOf(t.C) {
					return true
				}
			}
			return false
		}
	default:
	}
	return s.c.mayHoldName(t)
}

// superResult is what `super` in d returns: the def each of its classes' ancestors reach next (decision 509's
// amendment), a core method's by its declared return, else method_missing's. False when d is a module's (its super
// depends on the includer) or the next method is not one the walk can read.
func (s *sendNames) superResult(d *snDef) (nameSet, bool) {
	ms := s.nodeMethods[d.node]
	if len(ms) == 0 {
		return nameSet{}, false
	}
	out := nameSet{}
	for _, m := range ms {
		k := m.Owner
		if k == nil || k.IsModule || k.universal {
			return nameSet{}, false
		}
		var next *Method
		for _, a := range k.ancestors()[1:] {
			if a.undefs[d.name] {
				return nameSet{}, false
			}
			if next = a.Methods[d.name]; next != nil {
				break
			}
		}
		if next == nil {
			if e := s.c.classes["Object"].lookup(d.name); e != nil {
				next = e.M
			}
		}
		switch {
		case next == nil:
			out.add(s.missingResult())
		case next.Node != nil && s.byNode[next.Node] != nil:
			out.add(s.read("r:" + s.byNode[next.Node].key).n)
		case (next.File == nil || next.File.isPrelude()) && next.sig != nil && next.Ret != nil && !s.coreMayName(next.Ret):
			out.add(snOther)
		default:
			return nameSet{}, false
		}
	}
	return out, true
}

// missingResult is what method_missing returns: each program def of it, else BasicObject's raises; a core one
// (OpenStruct's field values) returns anything.
func (s *sendNames) missingResult() nameSet {
	if s.coreHas["method_missing"] {
		return snTop("what a core method_missing returns")
	}
	out := nameSet{other: true}
	for _, d := range s.defs["method_missing"] {
		out.add(s.read("r:" + d.key).n)
	}
	return out
}

// coreResult is what a call that a core method, or no method, may answer returns: by the declared returns of every core
// method of the name, and what each program method_missing returns. A name no core method has (an intrinsic), or a core
// method_missing (OpenStruct's field values), returns anything.
func (s *sendNames) coreResult(name string) nameSet {
	if !s.coreHas[name] || s.coreRet[name] {
		return snTop("what " + name + " returns")
	}
	return s.missingResult()
}

// targets is the gem and user defs a call may run, and whether a core method, or no method, may answer it: by the
// settled graph's receiver classes when it typed the receiver, else by name.
func (s *sendNames) targets(n parser.Node, name string) ([]*snDef, bool) {
	if call, ok := n.(*parser.CallNode); ok {
		at, ok := s.reached[snCall{call, name}]
		if !ok {
			at.defs, at.opaque = s.targetsOf(call, name)
			s.reached[snCall{call, name}] = at
		}
		return at.defs, at.opaque
	}
	return s.namedDefs(name)
}

func (s *sendNames) targetsOf(call *parser.CallNode, name string) ([]*snDef, bool) {
	if t, ok := s.recv(call); ok {
		if ks, ok := s.c.recvClasses(t, nil); ok {
			return s.lookupIn(ks, name)
		}
	}
	return s.namedDefs(name)
}

// namedDefs is every def of the name, for a receiver the graph does not know.
func (s *sendNames) namedDefs(name string) ([]*snDef, bool) {
	return s.defs[name], s.opaque[name] || len(s.defs[name]) == 0 && !s.attrR[name]
}

func (s *sendNames) lookupIn(ks []*Class, name string) ([]*snDef, bool) {
	var defs []*snDef
	opaque := false
	seen := map[*snDef]bool{}
	add := func(d *snDef) {
		if !seen[d] {
			seen[d] = true
			defs = append(defs, d)
		}
	}
	for _, k := range ks {
		e := k.lookup(name)
		switch {
		case e == nil || e.M == nil || e.M.File == nil || e.M.File.isPrelude():
			opaque = true // method_missing, a core method, or NoMethodError
		case e.M.Node == nil:
			if e.M.Kind != kindAttrReader && e.M.Kind != kindAttrWriter {
				opaque = true
			}
		case s.byNode[e.M.Node] != nil:
			add(s.byNode[e.M.Node])
		default: // a copy the walk did not index: every def of the name
			for _, d := range s.defs[name] {
				add(d)
			}
		}
	}
	return defs, opaque
}

// recvClasses is every class a value of type t may be an instance of; false when the graph's type does not say.
func (c *Compiler) recvClasses(t Type, out []*Class) ([]*Class, bool) {
	switch t := t.(type) {
	case TStrBuf:
		panic(strBufUnhandled("recvClasses"))
	case TOpt:
		out = append(out, c.classes["NilClass"])
		return c.recvClasses(t.Elem, out)
	case TUnion:
		for _, m := range t.Members {
			var ok bool
			if out, ok = c.recvClasses(m, out); !ok {
				return nil, false
			}
		}
		return out, true
	case TClass:
		if t.C == nil || t.C.universal || t.C.IsModule || t.C.metaOf != nil {
			return nil, false
		}
		var walk func(k *Class)
		walk = func(k *Class) {
			out = append(out, k)
			for _, sub := range k.Subclasses {
				walk(sub)
			}
		}
		walk(t.C)
		return out, true
	case TNil:
		return append(out, c.classes["NilClass"]), true
	case TAny, TFunc, TTuple, TVar, TVoid:
	}
	return nil, false
}

// scalarSend is what a send of any name may call on a String, Symbol, number or nil, as the settled graph types the
// receiver: the methods the program and its gems gave those classes, and the top-level defs. False for any other
// receiver (sinatra's `def method_missing(*args) = to_str.send(*args)`; decision 644).
func (s *sendNames) scalarSend(n parser.Node) ([]*snDef, bool) {
	call, ok := n.(*parser.CallNode)
	if !ok {
		return nil, false
	}
	t, ok := s.recv(call)
	if !ok || t == nil {
		return nil, false
	}
	ks, ok := s.c.recvClasses(t, nil)
	if !ok || len(ks) == 0 || slices.ContainsFunc(ks, func(k *Class) bool {
		return !slices.Contains([]string{"String", "Symbol", "Integer", "Float", "NilClass"}, k.RubyName)
	}) {
		return nil, false
	}
	defs := s.reachOn(n, snTop("a computed send"))
	for _, m := range s.c.topDefs {
		if d := s.byNode[m.Node]; m.Node != nil && d != nil && !slices.Contains(defs, d) {
			defs = append(defs, d)
		}
	}
	return defs, true
}

// reachOn is reach narrowed to the receiver's classes when the settled graph typed the receiver (decision 316's scope).
func (s *sendNames) reachOn(n parser.Node, v nameSet) []*snDef {
	call, ok := n.(*parser.CallNode)
	if !ok {
		return s.reach(v)
	}
	t, ok := s.recv(call)
	if !ok {
		return s.reach(v)
	}
	names := func(name string) bool {
		return v.top || v.lits[name] > 0 || slices.ContainsFunc(v.pats, func(p namePat) bool { return p.match(name) })
	}
	ks, ok := s.c.recvClasses(t, nil)
	if !ok && !v.top && !slices.ContainsFunc(snClassReflect, names) { // a class object's core methods that move arguments elsewhere are not modelled
		ks, ok = metaRecvClasses(t)
	}
	if !ok {
		return s.reach(v)
	}
	seen := map[*snDef]bool{}
	var out []*snDef
	add := func(e *entry) {
		if e == nil || e.M == nil || e.M.Node == nil {
			return
		}
		ds := []*snDef{s.byNode[e.M.Node]}
		if ds[0] == nil {
			ds = s.defs[e.M.Name]
		}
		for _, d := range ds {
			if d != nil && !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	for _, k := range ks {
		for _, e := range k.methodSet() {
			if e.M != nil && names(e.M.Name) {
				add(&e)
			}
		}
		if k.metaOf != nil && !k.metaOf.IsModule && names("new") { // Class#new passes its arguments to initialize
			add(k.metaOf.lookup("initialize"))
		}
	}
	return out
}

// snClassReflect: core methods of a class object that send, define, alias, bind or store their arguments where a
// computed send's argument flow does not follow; a name set that may hold one keeps reach's every-def flow.
var snClassReflect = []string{"send", "__send__", "public_send", "method", "public_method", "instance_method",
	"public_instance_method", "singleton_method", "define_method", "define_singleton_method", "alias_method",
	"const_set", "const_get", "instance_variable_set", "class_variable_set", "instance_exec", "class_exec",
	"module_exec", "instance_eval", "class_eval", "module_eval", "attr_accessor", "attr_reader", "attr_writer",
	"attr", "remove_method", "undef_method", "extend", "include", "prepend", "tap", "then", "yield_self"}

// metaRecvClasses is every class object a value of metaclass type t may be: the class's and each subclass's (every
// class has a metaclass, and a subclass's is a subclass of its parent's). Their method sets run up through Class,
// Module and Object, so a computed name sent to a class reaches its class methods, its extends, Object's and Kernel's
// defs, and (through `new`) each class's initialize. False for any other type.
func metaRecvClasses(t Type) ([]*Class, bool) {
	tc, ok := t.(TClass)
	if !ok || tc.C == nil || tc.C.metaOf == nil {
		return nil, false
	}
	var out []*Class
	var walk func(k *Class)
	walk = func(k *Class) {
		out = append(out, k)
		for _, sub := range k.Subclasses {
			walk(sub)
		}
	}
	walk(tc.C)
	return out, true
}

// reach is the defs a computed name may call: every def for Top.
func (s *sendNames) reach(v nameSet) []*snDef {
	if v.top {
		return s.allDefs
	}
	var out []*snDef
	for l := range v.lits {
		out = append(out, s.defs[l]...)
	}
	for _, d := range s.allDefs {
		for _, p := range v.pats {
			if p.match(d.name) && v.lits[d.name] == 0 {
				out = append(out, d)
				break
			}
		}
	}
	return out
}

// topReach: what a Method object of these names is called with is not followed.
func (s *sendNames) topReach(v nameSet, why string) {
	if v.top {
		if s.allTop == "" {
			s.allTop, s.changed = why, true
		}
		return
	}
	for _, d := range s.reach(v) {
		if !s.topNames[d.name] {
			s.topNames[d.name], s.changed = true, true
		}
	}
}

// block binds a call's block parameters and walks its body; it returns the block's value, nil without a literal block.
func (s *sendNames) block(recv nval, name string, block parser.Node, defs []*snDef, opaque bool, vals []nval) *nval {
	switch b := block.(type) {
	case *parser.BlockArgumentNode:
		if b.Expression == nil || literalName(b.Expression) != "" {
			return nil
		}
		v := s.ev(b.Expression)
		s.record(b.Expression, v.n)                                                              // `&x` may be a Symbol when it runs: each element's __send__ of it (procBlock)
		if !snIter[name] || name == "inject" || name == "reduce" || name == "each_with_object" { // a one-value iteration's `&sym` calls each element's method with no arguments
			s.topReach(v.n, "a computed name passed as a block to "+name+" at "+s.pos(b)+" ("+v.n.why+")")
		}
		if rd, ok := b.Expression.(*parser.LocalVariableReadNode); ok && s.cur != nil && s.cur.node.Parameters != nil &&
			s.cur.node.Parameters.Block != nil && amperParam(s.cur.node.Parameters).Name != nil && *amperParam(s.cur.node.Parameters).Name == rd.Name {
			s.forwardBlock(recv, name, defs, opaque)
		}
		return nil
	case *parser.BlockNode:
		acc := &nameSet{}
		s.bindBlock(b, recv, name, defs, opaque, vals)
		s.blocks = append(s.blocks, acc)
		saveBreaks := s.breaks
		v := s.ev(b.Body)
		s.breaks = saveBreaks
		s.blocks = s.blocks[:len(s.blocks)-1]
		acc.add(v.n)
		for _, d := range defs {
			s.flow("b:"+d.key, nval{n: *acc, e: v.e})
		}
		return &nval{n: *acc, e: v.e}
	}
	return nil
}

// forwardBlock: a def passes its own &block on, so what that call yields reaches the def's block.
func (s *sendNames) forwardBlock(recv nval, name string, defs []*snDef, opaque bool) {
	for _, d := range defs {
		s.flow("y:"+s.cur.key, nval{n: s.read("y:" + d.key).n})
		s.flow("b:"+d.key, nval{n: s.read("b:" + s.cur.key).n})
	}
	switch {
	case snIter[name] && recv.e != "":
		s.flow("y:"+s.cur.key, nval{n: s.elems(recv)})
	case opaque:
		s.flow("y:"+s.cur.key, s.topVal("what "+name+" yields"))
	}
}

func (s *sendNames) passBlock(block parser.Node, name string) {
	b, ok := block.(*parser.BlockNode)
	if !ok {
		s.block(nval{}, name, block, nil, true, nil)
		return
	}
	s.bindTop(b.Parameters, "a block parameter of "+name)
	s.blocks = append(s.blocks, &nameSet{})
	s.ev(b.Body)
	s.blocks = s.blocks[:len(s.blocks)-1]
}

// snBlockParams are a block's positional parameter nodes; nil when it has other kinds.
func snBlockParams(b *parser.BlockNode) ([]parser.Node, bool) {
	bp, ok := b.Parameters.(*parser.BlockParametersNode)
	if !ok || bp.Parameters == nil {
		return nil, b.Parameters == nil
	}
	ps := bp.Parameters
	if len(ps.Optionals) > 0 || ps.Rest != nil || len(ps.Posts) > 0 || len(ps.Keywords) > 0 || ps.KeywordRest != nil {
		return nil, false
	}
	return ps.Requireds, true
}

// bindBlock binds a block's parameters: an iteration's elements, what the gem defs of the name yield, else anything.
func (s *sendNames) bindBlock(b *parser.BlockNode, recv nval, name string, defs []*snDef, opaque bool, vals []nval) { //nolint:cyclop,gocognit // one case per iteration shape
	s.defaults(b.Parameters)
	ps, plain := snBlockParams(b)
	yielded := nameSet{}
	for _, d := range defs {
		yielded.add(s.read("y:" + d.key).n)
	}
	modeled := snIter[name] && recv.e != ""
	if !plain || !modeled && opaque {
		s.bindTop(b.Parameters, "a block parameter of "+name)
		return
	}
	bind := func(i int, v nameSet) {
		if i >= len(ps) {
			return
		}
		rp, ok := ps[i].(*parser.RequiredParameterNode)
		if !ok {
			s.bindTop(ps[i], "a destructured block parameter")
			return
		}
		s.flow(s.local(rp.Name), nval{n: v, e: snTopClass})
		if modeled && v.top == s.elems(recv).top {
			s.from[s.local(rp.Name)] = recv.e
		}
	}
	for i := range ps {
		v := yielded
		if !modeled {
			bind(i, v)
			continue
		}
		el := s.elems(recv)
		hash := s.find(recv.e).hash
		switch {
		case name == "inject" || name == "reduce":
			if i == 1 {
				v = snJoin(v, el)
			} else {
				v = snTop("inject's memo")
			}
		case name == "each_with_object":
			switch {
			case i == 0 && !hash:
				v = snJoin(v, el)
			case i == 1 && len(vals) > 0:
				v = snJoin(v, vals[0].n)
			default:
				v = snTop("a block parameter of " + name)
			}
		case name == "each_with_index":
			switch {
			case i == 0 && !hash:
				v = snJoin(v, el)
			case i == 1:
				v = snJoin(v, snOther)
			default:
				v = snTop("a block parameter of " + name)
			}
		case name == "each_value" || name == "transform_values":
			if i == 0 {
				v = snJoin(v, el)
			} else {
				v = snTop("a block parameter of " + name)
			}
		case hash && len(ps) == 2:
			if i == 1 {
				v = snJoin(v, el)
			} else {
				v = snTop("a Hash key")
			}
		case len(ps) == 1 && !hash:
			v = snJoin(v, el)
		default:
			v = snTop("a destructured element")
		}
		bind(i, v)
	}
}

// ---- code generation side ----

// boundedSendNames is the method names a computed send's name operand n may hold, when the walk bounds them.
func (c *Compiler) boundedSendNames(f *File, n parser.Node) ([]string, bool) {
	s := c.sendNameSites()
	set, ok := s.sites[s.key(f, n)]
	if !ok || set.top {
		return nil, false
	}
	for l, k := range set.lits {
		if k&2 != 0 && s.poison[l] {
			return nil, false
		}
	}
	seen := map[string]bool{}
	for l := range set.lits {
		seen[l] = true
	}
	if len(set.pats) > 0 {
		for _, name := range c.allMethodNames(false) {
			for _, p := range set.pats {
				if p.match(name) {
					seen[name] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(seen)), true
}

// sendNamesWhy is why a site keeps the every-name switch, for RUGAROO_PRUNE_DEBUG.
func (c *Compiler) sendNamesWhy(f *File, n parser.Node) string {
	s := c.sendNameSites()
	set, ok := s.sites[s.key(f, n)]
	switch {
	case !ok:
		return "not walked"
	case set.top:
		return set.why
	}
	return "a String edited in place"
}

// noteSendIn keys by a hash of the names, so the suffix does not depend on noting order (decision 432).
func (c *Compiler) noteSendIn(names []string) string {
	h := fnv.New32a()
	for _, n := range names {
		_, _ = h.Write([]byte(n))
		_, _ = h.Write([]byte{0})
	}
	key := fmt.Sprintf("%08x", h.Sum32())
	if c.sendIn == nil {
		c.sendIn = map[string][]string{}
	}
	if _, ok := c.sendIn[key]; ok {
		return key
	}
	c.sendIn[key] = names
	for _, n := range names {
		c.noteRespond(n)
		if c.definesMethod(n) {
			c.noteDyn(n)
		}
	}
	return key
}

// definesMethod: some class answers name, so its dispatcher has a case to reach.
func (c *Compiler) definesMethod(name string) bool {
	if c.methodNameSet == nil {
		c.methodNameSet = map[string]bool{}
		for _, n := range c.allMethodNames(false) {
			c.methodNameSet[n] = true
		}
	}
	return c.methodNameSet[name]
}

// emitSendIn emits each noted name set's rbSendIn_K and rbResponds_in_K: rbSendByName over those names only.
func (c *Compiler) emitSendIn() {
	for _, key := range slices.Sorted(maps.Keys(c.sendIn)) {
		var names []string
		for _, n := range c.sendIn[key] {
			if c.definesMethod(n) {
				names = append(names, n)
			}
		}
		c.emitSendPair("In", key, names, c.sendIn[key])
	}
}

// debugSendSite prints a computed site on an untyped receiver and its name set (RUGAROO_PRUNE_DEBUG).
func (c *Compiler) debugSendSite(f *File, call, name parser.Node, names []string, ok bool) {
	if !c.env.PruneDebug {
		return
	}
	pos := fmt.Sprintf("%s:%d", f.Name, f.line(call.GetLocation().StartOffset))
	if ok {
		sort.Strings(names)
		if len(names) > 8 {
			names = append(names[:8:8], fmt.Sprintf("... %d names", len(names)))
		}
		fmt.Fprintf(os.Stderr, "rugaroo: send names %s: %s\n", pos, strings.Join(names, " "))
		return
	}
	fmt.Fprintf(os.Stderr, "rugaroo: send names %s: every name: %s\n", pos, c.sendNamesWhy(f, name))
}

func (s *sendNames) pos(n parser.Node) string {
	return fmt.Sprintf("%s:%d", s.file.Name, s.file.line(n.GetLocation().StartOffset))
}

func (s *sendNames) recv(call *parser.CallNode) (Type, bool) { return s.c.settledRecv(s.file, call) }

// settledRecv is the receiver type this compile's solve gave call (in f), else the solve's that typed this compile (a
// cache hit's by callKey); the name walk and the ivar-question marks (decision 583) both ask it.
func (c *Compiler) settledRecv(f *File, call *parser.CallNode) (Type, bool) {
	inf := c.infer
	if len(c.callRecv) > 0 || inf == nil {
		t, ok := c.callRecv[call]
		return t, ok
	}
	k := callKey(f, call)
	if inf.RecvAt != nil {
		t, ok := inf.RecvAt[k]
		if ok {
			t = c.rehome(t)
		}
		return t, ok
	}
	t, ok := inf.callRecv[call]
	if !ok { // a file this pass parsed again: its calls are new nodes at the same places
		if t, ok = inf.recvKey[k]; ok {
			t = c.rehome(t)
		}
	}
	inf.noteRecv(k, t, ok)
	return t, ok
}

// forwardNames is every defined name a respond_to_missing? that passes its name on may be asked (decision 509): the
// names the program spells as symbols or asks respond_to? of literally, and every bounded site's names.
func (c *Compiler) forwardNames() []string {
	s := c.sendNameSites()
	seen := map[string]bool{}
	for l := range c.symbolLiterals() {
		seen[l] = true
	}
	for l := range s.respondLits {
		seen[l] = true
	}
	for _, set := range s.sites {
		if set.top {
			continue
		}
		for l := range set.lits {
			seen[l] = true
		}
		for _, name := range c.allMethodNames(false) {
			for _, p := range set.pats {
				if p.match(name) {
					seen[name] = true
				}
			}
		}
	}
	var out []string
	for n := range seen {
		if c.definesMethod(n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// respondForward is `respond_to?(name)` on another object inside respond_to_missing?(name): SimpleDelegator's, which
// asks only what some other respond_to? asked first.
func (f *fctx) respondForward(arg parser.Node) bool {
	rd, ok := arg.(*parser.LocalVariableReadNode)
	if !ok || f.m == nil || f.m.Name != "respond_to_missing?" || f.m.Node == nil || f.m.Node.Parameters == nil || len(f.m.Node.Parameters.Requireds) == 0 {
		return false
	}
	p, ok := f.m.Node.Parameters.Requireds[0].(*parser.RequiredParameterNode)
	return ok && p.Name == rd.Name
}

// answersMissing: some class of on, or a subclass, has its own respond_to_missing?, which a typed respond_to?'s
// unmatched name reaches.
func (c *Compiler) answersMissing(on []*Class) bool {
	var walk func(k *Class) bool
	walk = func(k *Class) bool {
		if e := k.lookup("respond_to_missing?"); e != nil && e.Owner != nil && !e.Owner.universal {
			return true
		}
		return slices.ContainsFunc(k.Subclasses, walk)
	}
	return slices.ContainsFunc(on, walk)
}

// dumpSendNames is RUGAROO_PRUNE_DEBUG under RUGAROO_TYPEGRAPH_STOP: every name operand's set, without generating code.
func (c *Compiler) dumpSendNames() {
	s := c.sendNameSites()
	lines := make([]string, 0, len(s.sites))
	for k, set := range s.sites {
		desc := set.why
		if !set.top {
			var parts []string
			for l := range set.lits {
				parts = append(parts, l)
			}
			sort.Strings(parts)
			for _, p := range set.pats {
				parts = append(parts, p.pre+"*"+p.suf)
			}
			desc = fmt.Sprintf("%d: %s", len(parts), strings.Join(parts, " "))
		}
		lines = append(lines, "rugaroo: send names site "+s.sitePos[k]+": "+desc)
	}
	sort.Strings(lines)
	fmt.Fprintln(os.Stderr, strings.Join(lines, "\n"))
}

// mayHoldName: a value of type t may be a String or a Symbol.
func (c *Compiler) mayHoldName(t Type) bool {
	switch t := t.(type) {
	case TStrBuf:
		return true
	case TOpt:
		return c.mayHoldName(t.Elem)
	case TUnion:
		return slices.ContainsFunc(t.Members, c.mayHoldName)
	case TFunc:
		return false
	case TClass:
		if t.C == nil || t.C.universal || t.C.IsModule {
			return true
		}
		for k := t.C; k != nil; k = k.Super {
			if k.RubyName == "String" || k.RubyName == "Symbol" {
				return true
			}
		}
		for _, name := range []string{"String", "Symbol"} { // a String subclass held as its parent
			if s := c.classes[name]; s != nil && s.isSubclassOf(t.C) {
				return true
			}
		}
		return false
	case TNil, TTuple, TVoid:
		return false
	case TAny, TVar:
	}
	return true
}

// noteForwardNames: a forwarding respond_to_missing? asks the names forwardNames lists, unless a typed respond_to? with
// an unbounded name can reach it.
func (c *Compiler) noteForwardNames() {
	if !c.respondFwd {
		return
	}
	if c.respondFwdOpen {
		c.dynAll = true
		return
	}
	if c.dynAll {
		return
	}
	for _, name := range append(c.forwardNames(), c.objectNames()...) {
		c.noteRespond(name)
	}
}
