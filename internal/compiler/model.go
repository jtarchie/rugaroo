package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// Class is a Ruby class or module.
type Class struct {
	hookBuilt      bool   // an `inherited` hook built it for the class it is nested in (expandInherited)
	Name           string // Go identifier: "Resty_Actions_Show"
	RubyName       string // constant path: "Resty::Actions::Show"
	IsModule       bool
	GoType         string    // `@go_type` underlying Go type; "" for struct classes
	family         bool      // a container subclass laid out as a struct class: it, or its superclass, is one with subclasses (decision 614)
	numericUsers   []*Class  // Numeric's: the program's `class X < Numeric`, Objects to Go (decisions 365, 632)
	numericOf      *Class    // Numeric, of such a class
	hashBase       bool      // a user class extending Hash or Array: embeds a Hash[any, V] or an Array[E] (decisions 165, 202)
	constSingleton bool      // the hidden class of `X = K.new` with `def X.m`: live whenever the program is (no code names it)
	escapes        bool      // made by a class macro (decision 604): its body runs where the macro is called, whoever names it
	shapeFixed     bool      // link is done: its methods, subclasses and includers no longer change (staticPrivate caches)
	prunedDefs     []*Method // gem methods nothing reaches (decision 169): not compiled, still listed by reflection (decision 444)
	selfDefs       bool      // some method has `# @self` (selfOverload)
	TypeParams     []string
	superRef       *constRef   // superclass expression, resolved in link
	reSupers       []*constRef // superclasses named when reopening; must resolve to Super
	Super          *Class
	Includes       []Include
	Methods        map[string]*Method
	MethodList     []*Method
	Ivars          map[string]*Ivar
	IvarList       []*Ivar
	srcPos
	Subclasses []*Class
	// universal classes (BasicObject, Object, Kernel) are ancestors of the
	// primitive types too, so their free funcs take `Self any`.
	universal bool
	// ivar type annotations `# @rbs @x: T`, resolved in resolveSigs
	ivarDecls         []ivarDecl
	singletonDefs     []singletonDef
	instanceDelegator *instanceDelegator // `class << self; def method_added(m) = singleton_class.def_delegator(:instance, m)`: prime's (decision 410)
	perRun            []string           // a Class.new literal whose block runs statements: a fresh class object per evaluation, its body `self.rugaroo_class_body` taking these captured locals (decision 259)
	macroAlias        map[string]bool    // aliases a macro on a def made (defMacro)
	anonMade          bool               // made for a Class.new or Module.new literal
	isPerRun          bool
	isRunClass        bool              // made by a Class.new of a class held in a value (decision 616)
	singletonMisc     []singletonMisc   // attr_*/alias inside `class << self`, applied to the metaclass once it exists
	privateNew        bool              // `private_class_method :new`
	undefs            map[string]bool   // `undef x`: calls through this class find nothing, even inherited
	cvars             map[string]*Const // @@x first assigned in this body, emitted as package variables
	extends           []Include         // `extend M`: included into the class object
	hookAliases       []pendingAlias    // a module's `base.send(:alias_method, :a, :b)` in `included`: each includer's (decision 663)
	mixesIn           []Include         // Sorbet's `mixes_in_class_methods(M)` in a module: its includers extend M (decision 241)
	includers         []*Class          // a module's: the classes and modules that include it (linkInclude)
	instanceParam     bool              // a module only classes extend: `instance` is its last type parameter, the class at each call (decision 404)
	delegations       []delegation
	singleFwd         bool       // `extend SingleForwardable` seen: def_single_delegator(s) and single_delegate work
	fwdSingle         bool       // the later of Forwardable/SingleForwardable extended was SingleForwardable: def_delegator(s) and delegate define class methods
	meta              *Class     // the class object's class (holds `def self.` methods)
	metaOf            *Class     // for a metaclass: the class it describes
	constNames        []string   // constants (classes included) declared directly inside, in order
	value             *valueSpec // set on a Struct.new / Data.define class
	msetCache         []entry
	msetIndex         map[string]int // name → index in msetCache; the dynamic pass asks every class about every name
	selfCallCache     map[string]bool
	gemSelfCalls      map[string]bool   // what gem methods added to a core module call on self: dynamic, not in the constraint (selfCalls)
	scratchIvars      map[string]*Ivar  // a gem module a value class (Pathname) includes: its ivars are per-call locals
	prepended         []*Class          // modules prepended to it, in prepend order: ancestors lists them before it, last first
	slotsLinked       bool              // linkOverrides ran
	Display           string            // the name Ruby shows, when the declaration has none of its own (a describe's class)
	specChild         bool              // a nested describe's class: MRI undefines the test methods it inherits
	describe          bool              // a describe block's class: in MRI a block, so a class statement in it is not nested in it
	specTests         int               // its it/specify count, for MRI's test_0001_ names
	frozenWrites      bool              // `# @frozen_writes` on a prelude class: MRI's is written in Ruby too, so a write of its ivars asks the flag as user code's does (decision 221)
	hidden            bool              // `# @hidden` on a prelude module MRI lacks: left out of ancestors (decision 139)
	shownAs           string            // `# @shown_as Enumerator` on a prelude stand-in class: its values answer class, is_a? and instance_of? as that class (decision 576)
	ivarBits          bool              // its objects record which ivars were assigned (decision 153)
	ivarAsked         bool              // a defined?(@x) or an ivar question reaches it (decisions 153, 583): it gets _IvarDel
	unsetIvar         string            // its first ivar some path through initialize leaves unassigned (decision 585)
	template          *Class            // an instance's generic class (decision 308)
	instArgs          []Type            // an instance's type arguments
	instances         []*Class          // a template's instances
	superArgs         []rbs.Type        // `class Min < Base #[E]` / a sig's `< Base[E]`: the superclass's type arguments (decision 309)
	superInst         *Class            // the superclass instance superArgs name, made with the instances
	tmpl              bool              // a template: markTemplates decided before link
	bounds            map[string]string // a template's `generic P < Comparable` bounds, by parameter (decision 312)
	helperOf          *Class            // a helper template: the generic class it is nested in, whose arguments it takes (decision 311)
	valueAnn          bool              // `# @value`: the program asserts value semantics (decision 441)
	byValue           bool              // held as a Go value struct C, not *C (markValueClasses, decision 441)
}

// displayName is the class's name as Ruby shows it.
func (c *Class) displayName() string {
	if c.Display != "" {
		return c.Display
	}
	return c.RubyName
}

type ivarDecl struct {
	name  string
	rbs   rbs.Type
	line  int
	scope []*Class
}

// classBodyLit is a user class body's unannotated `@x = <scalar literal>`: the class object's ivar, typed by the
// literal when no method's write typed it (decision 383).
type classBodyLit struct {
	ivarDecl
	cls *Class
}

// constRef is a constant expression to resolve once every class is known.
type constRef struct {
	node  parser.Node
	scope []*Class
	file  *File
}

// Include is `include Mod #[Args]`.
type Include struct {
	Mod      *Class
	Args     []Type
	fromEach bool // no type args written: they are the includer's each's block parameters (decision 146)
	latent   bool // a run-time include boot saw (decision 331): its methods are there, include? and ancestors wait for the call
	ref      constRef
	args     []rbs.Type
	srcPos
	scope []*Class
}

// Const is a non-class constant (`VERSION = "1.0"`), emitted as a Go
// package-level variable.
type Const struct {
	RubyName string
	GoName   string
	Value    parser.Node
	srcPos
	Scope     []*Class // lexical scope of the assignment
	ann       string   // trailing `#: T`
	typeAlias string   // `X = T.type_alias { T }`: the RBS type X names in a sig (decision 196)
	poison    string   // a gem constant whose value does not compile: why; it stays nil (decision 205)
	Type      Type
	resolving bool
	guarded   bool         // may be read before its assignment runs (guardConsts)
	inMethod  bool         // a class variable first assigned in a method: no init in main, reads check its set flag
	inBody    bool         // reads a local of its class body: assigned in the body's grouped statements (decision 170)
	inArm     bool         // assigned in the arms of a load-time if or case only the run decides, with inBody (decision 638)
	inMain    bool         // a top-level constant reading a top-level local: assigned in place in its file's top level (decision 296)
	initAt    *int         // a constant lifted out of another's value: the offset it initializes at (decision 244)
	first     *Const       // a later `X = v` of the constant again: assigns first's variable, MRI's warning first (decision 363)
	rewrites  []*Const     // this constant's later assignments
	reopens   []reopenStmt // empty `class K`/`module K` statements on this constant, checked once it is typed (decision 552)
}

// reopenStmt is a `class K; end` (or `module K; end`) whose K only inference knows to name a class.
type reopenStmt struct {
	srcPos
	isModule bool
}

// Ivar is an instance variable of a struct class.
type Ivar struct {
	Name    string // with @
	Type    Type
	Owner   *Class
	open    bool      // first assigned an unannotated `[]`/`{}` (refineIvars)
	elems   [2][]Type // what the class's methods put in it
	scratch bool      // a value-included gem module's: a local of each method (declareGemModuleIvars)
	over    Type      // what an open Hash.new(default)'s values are, where a store gives one of another class (overDefault)
	wide    Type      // the container type its stores of Integers among Floats need (decision 652)
	held    Type      // the type of the parameter that changes it (decision 656)
	joins   bool      // a user ivar declared by its first write, unannotated: later writes join in (joinIvar)
	unset   bool      // some path through an initialize that runs for its owner leaves it unassigned (decision 585)
}

type methodKind int

const (
	kindDef methodKind = iota
	kindPrimitive
	kindAttrReader
	kindAttrWriter
	kindSynth // generated per metaclass: new, name, to_s, inspect
)

// Method is a Ruby method definition.
type Method struct {
	flagOK       int8                 // flagCallee's answer: 1 yes, -1 no, 0 not asked
	closureRet   bool                 // user code: a `return` inside one of its closure blocks returns from it (decision 541)
	ivarUse      *bool                // mentionsIvar's answer, once asked
	attrWriter   bool                 // an unannotated attr_writer/attr_accessor's `def x=(v) = @x = v` (addModuleAttr)
	gemKernelFn  bool                 // a gem's `module_function` method of Kernel: public on Kernel itself (decision 665)
	aliasOf      string               // an alias's copy: the name its body was defined under, which its `super` looks up (decision 444)
	superOf      string               // an alias's forwarder to an inherited method the class redefines: the name its super calls
	pendingIdx   map[int]pendingParam // sig param index → a parameter typed from use (decision 146)
	pendingBlock []pendingParam       // the block's parameters, typed from the yields
	// yields that disagree on their count, reported at the yield (yieldShape)
	yieldDisagree   string
	yieldDisagreeAt parser.Node
	Name            string
	GoName          string
	Owner           *Class // nil for top-level defs
	Kind            methodKind
	Attr            string // ivar for attr kinds
	Private         bool
	Protected       bool // callable with an explicit receiver only from inside the owner's family
	Node            *parser.DefNode
	srcPos
	Scope        []*Class // lexical scope (Module.nesting), innermost last
	sigText      string
	declared     bool        // a `#:` or Sorbet sig typed it: its param types are the author's, not guessed (decision 241)
	retWhy       string      // RUGAROO_UNTYPED_WHY: why inferRet left the return untyped
	retRoot      untypedRoot // RUGAROO_UNTYPED_REPORT: the root of the untyped value the body returns, when it has one
	retUnion     Type        // a gem sig's `U | String` return, untyped as declared (decision 172): a call that leaves U unbound gets String (decision 321)
	sig          *rbs.MethodType
	arms         []*rbs.MethodType // a `.rbs` sig's overloads; sig is their merge, the call site picks one (decision 12)
	TypeParams   []string
	Params       []Param
	Block        *BlockSig
	Ret          Type
	Iterator     bool   // block returns void → iter.Seq
	seqAdapter   bool   // a closure overriding an iterator: GoName gains _blk, an iter.Seq adapter keeps the name
	packsYield   bool   // an Enumerable's each that yields several values: its block takes them as one pair (packedYield)
	inheritedVis bool   // made by linkVisibility: it answers the slot of the method it hides
	staticPriv   int8   // staticPrivate's answer once class shapes are fixed (Class.shapeFixed): 0 unknown, 1 yes, 2 no
	protoOpt     bool   // a to_s or inspect whose parameters are all optional (ast's `inspect(indent=0)`): GoName gains _opt, a no-argument adapter keeps the name the runtime asserts
	shownAny     bool   // a user's to_s or inspect that may answer a mutable String held untyped: GoName gains _own, an adapter keeps the name the runtime asserts (looseShown)
	seqRest      bool   // an iterator `each(*args)` under Enumerable: GoName gains _rest, a no-argument iter.Seq adapter keeps the name
	shadowed     []slot // ancestors' interface slots this override's signature differs from, nearest first; adapters answer them
	BlockParam   string // name of an explicit &block parameter
	forwardAll   bool   // `def f(...)`: its signature is its forwarding target's (resolveForwarding)
	resolved     bool
	inherited    *Method // signature source for unannotated overrides
	bootMade     bool    // a define_method boot ran made it (decision 198)
	retTentative bool    // inheritSignature left Ret to inferRet: the inherited return stands only if the body's returns fit it (decision 564)
	openedRet    bool    // untyped, as an override answers another class than its body does (openRet)
	ownRet       bool    // retTentative, and the body's returns did not fit: relinkOverrides gives it its own Go name
	inheritedRet Type    // that inherited return
	slotOwn      Type    // of a nil slot's definitions (decision 625): what this body answers, where Ret is also its overrides'
	voidRet      Type    // the void or nil its annotation declares, where its bodies type it instead (decision 630)
	solving      bool    // its nil slot is being typed: Ret is the last pass's, or not known yet
	inferRet     bool    // no return annotation: Ret comes from the body (inferRet)
	advisoryRet  bool    // a sidecar's `untyped` return: a hint, so the body types it as an unannotated def's (decision 494)
	hintRet      Type    // that hint, resolved: what an inference that ends untyped falls back to
	newTail      bool    // its value is `new(...)` on self: an instance of the class it is called on, as `-> instance` says
	inferring    bool
	recursed     bool    // inferRet met a call to itself while inferring: its return is a fixpoint (decision 355)
	structDef    *Method // the generated Struct/Data method a block def overrides; super reaches it
	superTarget  *Method // a prepended module's copy: the class's own method it wraps, which super calls (decision 199)
	fwdTarget    *Class  // a delegation's `(...)` forwarder: the class it forwards to
	poison       string  // a gem method whose body does not compile: why; its body raises NotImplementedError (decision 205)
	freeName     string  // its free func's name when Owner_Name is taken by a class (separateFreeFuncs)
	valueGen     bool    // generated for Struct/Data: a pattern reads the members directly (decision 143)

	calleeDefaults bool   // Ruby runs defaults in the callee: Go takes rbArgc first, callers pass zero values for the rest
	superBridge    bool   // a module method whose `super` target depends on the includer (superBridges)
	quietDynamic   bool   // prelude `# @dynamic`: dynamic by design, so no dynamic-call warnings (decision 78)
	binary         int8   // prelude `# @binary`: 1 its String result is binary, 2 when its receiver is (`@binary self`, decision 352)
	encCopy        string // the name of the copy for callers' Strings in another encoding this is (decision 657)
	binBlock       bool   // `# @binary block`: its result and its block's String params are binary
	specForm       bool   // declared by a Minitest::Spec DSL call, not a def (decision 83)
	noReturn       bool   // RBS `bot`: a call ends its statement list, like raise (decision 91)
	selfText       string
	SelfType       Type // prelude `# @self T`: the receiver must unify with T, binding the method's type params (decision 92)
}

// root is the topmost struct class of c's hierarchy (below Object).
func (c *Class) root() *Class {
	k := c
	for k.Super != nil && !k.Super.universal {
		k = k.Super
	}
	return k
}

// Param is a positional parameter.
type Param struct {
	Name    string
	Type    Type
	Default parser.Node // literal default for optional params
	Rest    bool
	Keyword bool // `name:`: passed by name, a positional Go param after the positional ones
	Post    bool // after *rest or the optional params (`def f(a, *r, z)`): bound from the last arguments
	KwRest  bool // `**opts`: the call's other keywords, a Hash[Symbol, T]
	// Want is T for a `T | untyped` parameter (Type is untyped): typed
	// arguments are checked against T, untyped ones pass as they are.
	Want Type
	// Pending keys a parameter typed from use (decision 146): the
	// type graph's solve is recorded under it.
	Pending pendingKey
	// Out: a String parameter the method appends to, passed as *String: copied in, and back out on return (decision 405).
	Out bool
	// OutRet: an Out parameter the method may return, so a caller's use of the call's value is a use of its local (#128).
	OutRet bool
	// UncalledWriter: an unannotated attr writer's parameter no call types; it takes its ivar's type from the ivar's
	// other writes once discovery ran (decision 445).
	UncalledWriter bool
	NilWriter      bool // and every call passes it nil: a Struct member typed from its uses may then be nil (decision 358)
}

// BlockSig is the block a method takes.
type BlockSig struct {
	Params      []Type
	Ret         Type
	Optional    bool         // `?{ ... }`: a call may leave the block out, and the method sees a nil func
	Pending     []pendingKey // per param, the key of one typed from the yields (decision 146), or ""
	Rest        bool         // a lambda's: the last param is a `*rest`'s element type, a Go variadic (decision 152)
	Self        Type         // non-nil: the block escaped (stored, instance_eval'd) and takes `self` as a leading Go param (decision 164)
	SelfPending pendingKey   // the key Self's type is inferred from (decision 164): instance_eval records the receiver, Proc#call the lexical self
	Untyped     bool         // an unannotated def's &block (decision 183): calling it when missing is MRI's NoMethodError at run time
	Src         lambdaSrc    // an unannotated def's &block: the key its Proc's calls record their arguments under (decision 307)
}

func (m *Method) generic() bool { return len(m.TypeParams) > 0 }

// slot is method entry e as its Go signature appears in class in's interface.
type slot struct {
	e     entry
	in    *Class
	dyn   bool // a gem override no typed adapter fits: the slot boxes its arguments into a dynamic call (decision 249)
	raise bool // a gem override no adapter fits at all (another positional count, or keywords): the slot raises MRI's ArgumentError
}

// entry is a method as seen from a concrete class's method set.
type entry struct {
	M     *Method
	Owner *Class
	Env   map[string]Type // owner's type params → types in terms of the class's params
	Entry *Class          // class where the method entered the hierarchy (for Self)
}

func (c *Class) isSubclassOf(other *Class) bool {
	for k := c; k != nil; k = k.Super {
		if k == other || k.template != nil && k.template == other {
			return true
		}
		for _, inc := range k.Includes {
			if inc.Mod == other || inc.Mod.isSubclassOf(other) {
				return true
			}
		}
	}
	return false
}

// includedBelow reports whether a subclass of c includes mod.
func (c *Class) includedBelow(mod *Class) bool {
	for _, sub := range c.Subclasses {
		if sub.isSubclassOf(mod) || sub.includedBelow(mod) {
			return true
		}
	}
	return false
}

func (c *Class) isStruct() bool { return !c.IsModule && c.GoType == "" }

// mutable reports whether the @go_type is a reference-like Go type, in which
// case instances are handled as pointers.
func (c *Class) mutable() bool {
	g := c.GoType
	return strings.HasPrefix(g, "[]") || strings.HasPrefix(g, "map[") ||
		strings.HasPrefix(g, "struct") || strings.HasPrefix(g, "*")
}

func (c *Class) paramTypes() []Type {
	out := make([]Type, len(c.TypeParams))
	for i, p := range c.TypeParams {
		out[i] = TVar{Name: p}
	}
	return out
}

// instance is the type of an instance with the class's own params as vars.
func (c *Class) instance() TClass { return TClass{C: c, Args: c.paramTypes()} }

// methodSet returns the full method set in lookup order: own methods,
// included modules (last include first), then the superclass chain.
// stubImplementer is the superclass that defines what mod's abstract stubs stand for (Comparable's `<=>`), else c.
func (c *Class) stubImplementer(mod *Class) *Class {
	if mod == nil || c.IsModule || c.Super == nil {
		return c
	}
	for _, m := range mod.MethodList {
		if c.superDefines(m) {
			return c.Super.lookup(m.Name).Owner
		}
	}
	return c
}

// superDefines: m is a module's abstract stub a superclass of c defines for real.
func (c *Class) superDefines(m *Method) bool {
	if c.Super == nil || c.IsModule || !abstractStub(m) {
		return false
	}
	e := c.Super.lookup(m.Name)
	return e != nil && !e.Owner.universal && !e.Owner.IsModule && !abstractStub(e.M)
}

func (c *Class) methodSet() []entry {
	if c.msetCache != nil {
		return c.msetCache
	}
	seen := map[string]bool{}
	var out []entry
	add := func(e entry) {
		if seen[e.M.Name] {
			return
		}
		seen[e.M.Name] = true
		out = append(out, e)
	}
	identity := map[string]Type{}
	for _, p := range c.TypeParams {
		identity[p] = TVar{Name: p}
	}
	for _, m := range c.MethodList {
		add(entry{M: m, Owner: c, Env: identity, Entry: c})
	}
	var inSuper map[*Class]bool // a module the superclass already has stays where it is in the chain, as MRI's include skips it
	if c.Super != nil {
		inSuper = map[*Class]bool{}
		for _, a := range c.Super.ancestors() {
			inSuper[a] = true
		}
	}
	for i := len(c.Includes) - 1; i >= 0; i-- {
		inc := c.Includes[i]
		env := map[string]Type{}
		for j, p := range inc.Mod.TypeParams {
			if j < len(inc.Args) {
				env[p] = inc.Args[j]
			}
		}
		for _, e := range inc.Mod.methodSet() {
			if inSuper[e.Owner] {
				continue // AbstractDownloadStrategy's own ohai, not Utils::Output::Mixin's again through Utils::Curl
			}
			if c.superDefines(e.M) {
				continue // Comparable's `<=>` stub stands for a method MRI's Comparable lacks: a superclass's own answers
			}
			e2 := entry{M: e.M, Owner: e.Owner, Env: composeEnv(e.Env, env), Entry: c.stubImplementer(inc.Mod)} // Go has one Op_cmp per type: the module's Self is the class whose <=> answers it
			if c.IsModule {
				e2.Entry = e.Entry
			}
			add(e2)
		}
	}
	if c.Super != nil {
		for _, e := range c.Super.methodSet() {
			if e.M.Name == "dup" && (c.copiesContainer() || heldAs(c, c.Super)) || // Hash#dup makes a Hash; a subclass's copy is of its own class, as Object#dup's (decision 606)
				(e.M.Name == "freeze" || e.M.Name == "frozen?") && c.holdsString() {
				if o := c.objects(e.M.Name); o != nil {
					e = *o
				}
			}
			if o := c.enumerableOwn(e); o != nil {
				e = *o
			}
			add(c.fromContainer(e))
		}
	}
	c.msetCache = out
	return out
}

// copiesContainer is a subclass of a container (Hash, Array, Set), whose _Dup copies the container it embeds.
func (c *Class) copiesContainer() bool {
	if c.family {
		return true
	}
	if !c.hashBase || c.Super == nil || !c.Super.mutable() {
		return false
	}
	if c.Super.hashBase {
		return c.Super.copiesContainer()
	}
	e := c.Super.lookup("dup")
	return e != nil && e.Owner == c.Super
}

// markedContainer is a user or gem container subclass a type switch cannot list as one Go type: generic in V, or subclassed.
func (c *Class) markedContainer() bool {
	return !c.family && c.copiesContainer() && c.File != nil && !c.File.isPrelude() && (len(c.TypeParams) > 0 || len(c.Subclasses) > 0)
}

// holdsString is a program's subclass of String, direct or in a family of them, whose object, not the String it holds, is frozen and copied (emitStrState).
func (c *Class) holdsString() bool {
	top := c.embedder()
	return top.Super != nil && top.Super.RubyName == "String" && heldAs(top, top.Super)
}

// objects is Object's own method of that name.
func (c *Class) objects(name string) *entry {
	for k := c.Super; k != nil; k = k.Super {
		if k.universal {
			return k.lookup(name)
		}
	}
	return nil
}

func (c *Class) lookup(name string) *entry {
	set := c.methodSet()
	if c.msetIndex == nil {
		c.msetIndex = make(map[string]int, len(set))
		for i, e := range set {
			c.msetIndex[e.M.Name] = i
		}
	}
	if i, ok := c.msetIndex[name]; ok {
		e := set[i]
		for k := c; k != nil && k != e.Owner; k = k.Super {
			if k.undefs[name] {
				return nil
			}
		}
		return &e
	}
	return nil
}

// ancestors is c then what MRI's Module#ancestors lists after it, short of
// Object (whose constants are the top-level ones): included modules last
// first, each followed by its own, then the superclass's ancestors.
// Includes not yet resolved (during link) are skipped.
func (c *Class) ancestors() []*Class {
	out := []*Class{c}
	for i := len(c.Includes) - 1; i >= 0; i-- {
		if m := c.Includes[i].Mod; m != nil {
			out = append(out, m.ancestors()...)
		}
	}
	if c.Super != nil && !c.Super.universal {
		out = append(out, c.Super.ancestors()...)
	}
	return out
}

// nextEntry is what `super` in e's body reaches on an instance of c: the method of that name of the next ancestor that
// has one, or nil.
func (c *Class) nextEntry(e *entry) *entry {
	past := false
	for _, k := range c.ancestors() {
		if past {
			if n := k.lookup(e.M.Name); n != nil && n.Owner == k {
				return n
			}
		}
		past = past || k == e.Owner
	}
	return nil
}

// structChain is c and its superclasses up to (excluding) Object, nearest first; mixins are not included.
func (c *Class) structChain() []*Class {
	var out []*Class
	for k := c; k != nil && !k.universal; k = k.Super {
		if c.family && !k.family { // the container is a field of the topmost, not a struct of the chain
			break
		}
		out = append(out, k)
	}
	return out
}

// soleStmt is the one statement body holds, nil when it holds none or several, or a rescue.
func soleStmt(body parser.Node) parser.Node {
	if st, ok := body.(*parser.StatementsNode); ok && st != nil && len(st.Body) == 1 {
		return st.Body[0]
	}
	return nil
}

// unparen is n out of its parentheses, however many: `((x))` is x, `(a; b)` itself.
func unparen(n parser.Node) parser.Node {
	for {
		p, ok := n.(*parser.ParenthesesNode)
		if !ok {
			return n
		}
		in := soleStmt(p.Body)
		if in == nil {
			return n
		}
		n = in
	}
}

func callArgs(n *parser.CallNode) []parser.Node {
	if n.Arguments == nil {
		return nil
	}
	return n.Arguments.Arguments
}

// instanceDelegator is a class-body hook that makes each instance method defined after it a class method forwarding
// to the class's `instance` (prime's Prime.each, Prime.prime?): at offset in file.
type instanceDelegator struct {
	target string
	file   *File
	offset int
	at     parser.Node
}

type singletonDef struct {
	node    *parser.DefNode
	private bool
	scope   []*Class
	file    *File
	booted  int // from a boot record, the when-th boot made: it has no place among the source's defs and aliases
}

// singletonMisc is an attr_* call, an alias or a visibility call inside `class << self`.
type singletonMisc struct {
	node    parser.Node
	vis     *pendingVisibility // or a visibility call on a method not among the class's singletonDefs
	private bool
	scope   []*Class
	file    *File
	after   int // how many of the class's singletonDefs were written above it
}

// Decision 3's naming still merges capitals (`foo_bar`/`fooBar`) and digits after `_` (`utf_8`/`utf8`), so reject those here, not at go build.
func (c *Compiler) checkGoNames(where string, ms []*Method) {
	seen := map[string]*Method{}
	for _, m := range ms {
		if p := seen[m.GoName]; p != nil && p.Name != m.Name {
			c.errorAt(m.srcPos, "`%s` and `%s` (%s) both become Go %s in %s; rename one", m.Name, p.Name, p.srcPos, m.GoName, where)
		}
		seen[m.GoName] = m
	}
}

// defsOf lists every definition of name in c's lookup order (methodSet
// without the shadowing): a module method's `super` target follows it.
func (c *Class) defsOf(name string) []entry {
	var out []entry
	if m := c.Methods[name]; m != nil {
		identity := map[string]Type{}
		for _, p := range c.TypeParams {
			identity[p] = TVar{Name: p}
		}
		out = append(out, entry{M: m, Owner: c, Env: identity, Entry: c})
	}
	for i := len(c.Includes) - 1; i >= 0; i-- {
		inc := c.Includes[i]
		env := map[string]Type{}
		for j, p := range inc.Mod.TypeParams {
			if j < len(inc.Args) {
				env[p] = inc.Args[j]
			}
		}
		for _, e := range inc.Mod.defsOf(name) {
			e2 := entry{M: e.M, Owner: e.Owner, Env: composeEnv(e.Env, env), Entry: c}
			if c.IsModule {
				e2.Entry = e.Entry
			}
			out = append(out, e2)
		}
	}
	if c.Super != nil {
		for _, e := range c.Super.defsOf(name) {
			out = append(out, c.fromContainer(e))
		}
	}
	return out
}

// allAncestors: superclasses and included modules above c, transitively,
// with repeats, universal ones included (unlike ancestors).
func (c *Class) allAncestors() []*Class {
	var out []*Class
	for _, inc := range c.Includes {
		if inc.Mod != nil {
			out = append(append(out, inc.Mod), inc.Mod.allAncestors()...)
		}
	}
	if c.Super != nil {
		out = append(append(out, c.Super), c.Super.allAncestors()...)
	}
	return out
}

// hasKeywords reports keyword parameters (`a:` or `**opts`).
func (m *Method) hasKeywords() bool {
	return slices.ContainsFunc(m.Params, func(p Param) bool { return p.Keyword })
}

// optionalBlockLocal names the local that holds an optional block (`?{ }`)
// in a def: its &block name, or a hidden one for yield and block_given?.
// The local is a Proc?, so calling it unchecked is a compile error and
// `if block_given?` / `blk&.call` narrow it like any optional value.
func (m *Method) optionalBlockLocal() string {
	if m == nil || m.Block == nil || !m.Block.Optional || m.Kind != kindDef || m.Iterator {
		return ""
	}
	if m.BlockParam != "" {
		return m.BlockParam
	}
	return "__block"
}

// postCount is how many post params m has.
func (m *Method) postCount() int {
	n := 0
	for _, p := range m.Params {
		if p.Post {
			n++
		}
	}
	return n
}

// positionalCount is how many positional arguments m takes, *rest aside.
func (m *Method) positionalCount() int {
	n := 0
	for _, p := range m.Params {
		if !p.Keyword && !p.Rest {
			n++
		}
	}
	return n
}

func requiredArgs(m *Method) int {
	n := 0
	for _, p := range m.Params {
		if !p.Rest && !p.Keyword && p.Default == nil {
			n++
		}
	}
	return n
}

// kwMask reports a Go `rbKw int` parameter: which optional keywords the
// caller passed, for defaults run in the callee (calleeDefaults).
func (m *Method) kwMask() bool {
	return m.calleeDefaults && slices.ContainsFunc(m.Params, func(p Param) bool { return p.Keyword && !p.KwRest && p.Default != nil })
}

func (m *Method) String() string {
	owner := "main"
	switch {
	case m.Owner != nil && m.Owner.metaOf != nil:
		return m.Owner.RubyName + "." + m.Name
	case m.Owner != nil:
		owner = m.Owner.RubyName
	}
	return fmt.Sprintf("%s#%s", owner, m.Name)
}

// valueFamily is a family over a core class with no type parameters (String, StringIO): no container to build empty, its
// own new builds the value.
func (cls *Class) valueFamily() bool { return cls.family && len(cls.embedder().Super.TypeParams) == 0 }

// embedder is the class whose struct holds the container: a family's topmost class, else cls itself.
func (cls *Class) embedder() *Class {
	for cls.family && cls.Super != nil && cls.Super.family {
		cls = cls.Super
	}
	return cls
}

// fromContainer is a method cls inherits from the container it embeds, whose type parameters are untyped: all of them
// but a Hash subclass's V outside a family (decision 165).
func (cls *Class) fromContainer(e entry) entry {
	if !cls.hashBase || cls.Super.hashBase || !cls.containerOwned(e.Owner) {
		return e
	}
	vars := map[string]Type{}
	for _, p := range cls.Super.TypeParams {
		vars[p] = TAny{}
		if slices.Contains(cls.TypeParams, p) {
			vars[p] = TVar{Name: p}
		}
	}
	e.Env = composeEnv(e.Env, vars)
	return e
}

// containerOwned reports a method owner the embedded base brings: the base itself or what it includes.
func (cls *Class) containerOwned(owner *Class) bool {
	return cls.hashBase && owner != nil && !owner.universal && slices.Contains(cls.embedder().Super.ancestors(), owner)
}

// containerInst is the container a value of the subclass t embeds, at its type arguments: Array[untyped] for a
// `class MyA < Array`, a Hash's V as the subclass has it. False when t is no such subclass.
func containerInst(t TClass) (TClass, bool) {
	if t.C == nil || !t.C.hashBase {
		return TClass{}, false
	}
	base := t.C.embedder().Super
	inner := TClass{C: base}
	if base.RubyName == "Hash" && !t.C.family {
		inner.Args = append([]Type{TAny{}}, t.Args...)
		return inner, len(inner.Args) == len(base.TypeParams)
	}
	for range base.TypeParams {
		inner.Args = append(inner.Args, TAny{})
	}
	return inner, len(inner.Args) > 0
}

// containerEnv adds the embedded container's fixed type args to env: a Hash subclass's keys are untyped (decision 165).
func (cls *Class) containerEnv(env map[string]Type) {
	if !cls.hashBase || cls.Super == nil {
		return
	}
	base := cls.Super
	for base.hashBase && base.Super != nil { // Concurrent::Set < CRubySet < ::Set: the container itself
		base = base.Super
	}
	if base.RubyName == "Hash" {
		env["K"] = TAny{}
		if cls.family {
			env["V"] = TAny{}
		}
		return
	}
	for _, p := range base.TypeParams { // an Array (Set, Queue) subclass's elements are untyped
		env[p] = TAny{}
	}
}

// containerTargs are the Go type args of the embedded container's free funcs for a subclass instantiated with args.
func (c *Compiler) containerTargs(cls *Class, args []Type) string {
	base := cls.embedder().Super
	switch {
	case cls.family, base.RubyName != "Hash":
		return anyArgs(len(base.TypeParams))
	case len(args) == 0:
		return ""
	}
	return "[any, " + c.goTypes(args) + "]"
}

// anyArgs is `[any, ...]` for n type params, or "".
func anyArgs(n int) string {
	if n == 0 {
		return ""
	}
	return "[" + strings.Repeat("any, ", n-1) + "any]"
}

// embeddedSuper is how code reaches a @go_type subclass's embedded base: its address for a mutable base (Hash,
// Array), the value itself for a value type (Pathname).
func embeddedSuper(cls *Class, recv ast.Expr) ast.Expr {
	if cls.family { // recv may be an interface: the accessor every struct class has gives the struct that embeds it
		top := cls.embedder()
		held := selX(methodCall(recv, "_"+top.Name), superField(top.Super))
		if !top.Super.mutable() {
			return held
		}
		return &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: held}}
	}
	if cls.Super.mutable() {
		return &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: selX(recv, superField(cls.Super))}}
	}
	return selX(recv, superField(cls.Super))
}

// leaf is a user or gem class no class inherits from: its objects are exactly *C, so values typed as it are *C rather
// than its interface, and its methods take self as *C, direct field access the Go compiler inlines (decision 359). A
// module's singleton class is one too: nothing can subclass it (decision 398). A class's is not: its subclasses'
// metaclasses inherit its class methods, and that hierarchy lives on the class (metaOf.Subclasses), not the metaclass.
func (c *Class) leaf() bool {
	return c.isStruct() && !c.universal && len(c.Subclasses) == 0 && len(c.TypeParams) == 0 && (c.metaOf == nil || c.metaOf.IsModule) && !c.hashBase &&
		!c.isPerRun && !c.isTemplate() && c.template == nil && c.File != nil && !c.File.isPrelude() && !mixesUserModule(c)
}

// mixesUserModule reports a user or gem module among c's ancestors: its constraint may want `m() Self` of its
// includers, which a leaf's *C methods do not declare (ponytail: prelude modules only; check the constraint's
// signatures to let these in).
func mixesUserModule(c *Class) bool {
	for k := c; k != nil && !k.universal; k = k.Super {
		for _, inc := range k.Includes {
			if inc.Mod != nil && (inc.Mod.File == nil || !inc.Mod.File.isPrelude() || mixesUserModule(inc.Mod)) {
				return true
			}
		}
	}
	return false
}

// concreteType is the Go type a type switch matches cls's own objects by: *C, or C for a value class (decision 441).
func (c *Class) concreteType() string {
	if c.byValue {
		return c.Name
	}
	return "*" + c.Name
}

// objType is the Go type of a value of struct class c: C for a value class, *C for a leaf, else its interface.
func (c *Class) objType() string {
	if c.byValue {
		return c.Name
	}
	if c.leaf() {
		return "*" + c.Name
	}
	return c.ifaceName()
}

// reflected is the class's own methods as reflection lists them: the compiled ones, then those pruned as unreached,
// which MRI still defines (rubocop-ast's `def_node_matcher` asks method_defined? of a matcher no enabled cop calls).
func (c *Class) reflected() []*Method {
	if len(c.prunedDefs) == 0 {
		return c.MethodList
	}
	return append(slices.Clip(c.MethodList), c.prunedDefs...)
}
