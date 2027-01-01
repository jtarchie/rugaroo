package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// fctx is the per-function code generation context.
type fctx struct {
	strViewOK        int                           // > 0 while the arguments of a container's comparing method are coerced: a plain String is wrapped as a view
	strViewPop       int                           // strContainerCall's raise of strViewOK, which genMethodCall0 undoes when the call is generated
	strArgShape      string                        // that call's name/argc, the key of MRI's kept-argument table
	strArgM          *Method                       // the method whose arguments are being generated (genArgs), for the snapshot rule
	strSnapOK        int                           // > 0 while an argument is coerced for a reader that keeps no String: a mutable one passes its snapshot (decision 543)
	iterValue        *tail                         // the value tail the next genIterLoop gives its loop frame, for `break v` (decision 410)
	iterBroke        *brokeTarget                  // the label the next genIterLoop's valueless break jumps to (decision 417)
	iterBreakValue   bool                          // the next genIterCall is a gem's iterator in value position whose block breaks (decision 417)
	splittingForward bool                          // splitBlockForward's with-a-block side: the plain union loop (decision 418)
	fwdSplit         bool                          // genFwdSplit's with-a-block side (decision 556)
	fwdOverload      bool                          // overload took a `__name_block` version for the method's own `&block` (decision 556)
	untypedRows      int                           // f.closures of a gem's `Array.new(n) { row }` block whose rows are untyped elements (decision 420)
	storageWrite     bool                          // discovery: the ivar write generating stores a value read out of a container (decision 392)
	copying          *parser.CallNode              // the deep copy deepCopy is generating as the plain call
	openStore        openStore                     // the store into a list decision 658 types that is generating
	destructuring    bool                          // discovery: a multiple assignment's targets take fields of a container (decision 392)
	eachSlots        []eachSlot                    // the loops around the code being generated whose parameter's edits write the list back (decision 661)
	aliasSrc         map[localKey]*parser.CallNode // a gem local holding an Array slot's String, which its bang edits write back (decision 331)
	noStrIndexSet    bool                          // generating an untyped local's `[]=` as other receivers take it (genStringBang's fallback)
	noStrObj         bool                          // untypedStringEdit is in its arm for a receiver that is no String subclass's object
	noFuse           *parser.CallNode              // the `h[k] = (h[k] || d) op v` whose miss arm is generating unfused (genFusedIndexAssign)
	nilRecv          Type                          // the receiver of the call whose arguments genArgs is about to generate (decision 393)
	nilArg           nilCall                       // the call whose argument is being coerced: a nil one raises MRI's error for it (decision 393)
	wideRefined      map[localKey]bool             // the locals of f.refined that decision 652 typed
	probeDepth       int                           // inside probe: output is discarded
	loopWrites       map[string][]Type             // the loop being probed: the types written to each narrowed local it writes (reNarrowLoop)
	quiet            int                           // inside reNarrowLoop's probe, whose views may be the stale ones: warn says nothing
	unionArm         int                           // inside a union argument's arm: a call it cannot make raises there, not dynamic (unionArgCall)
	erbDepth         int                           // inside a spliced template, where a bare name may be the caller's local
	curBlock         parser.Node                   // the block of the call overload is resolving
	lambdaClosure    int                           // f.closures inside the innermost lambda body, whose `return` is its own
	inDynContainer   bool                          // dynContainerCall is generating its default arm: the plain dispatcher
	asGiven          bool                          // enumAsGiven's own call
	retHint          Type                          // the expected type of retHintNode's result, for type params its arguments leave open
	retHintNode      parser.Node
	anyValue         parser.Node // a call whose value an untyped slot takes, whatever its class (indexAny)
	c                *Compiler
	f                *File
	owner            *Class
	m                *Method
	adapter          bool     // an override's parent-slot adapter: what it passes on types no parameter
	looseLit         bool     // a user file's argument to a gem's untyped parameter: its Hash and Array literals hold anything, as what the gem stores in them may be (decision 603)
	implicitCall     bool     // calling method_missing/respond_to_missing? on the program's behalf
	plainCalls       bool     // a struct's Dyn wrapper body: calls stay `self.M()`, the form dynShareable and freeCall read
	exactMeta        bool     // a class object's Dyn wrapper body: self is that class itself, not a subclass (newBySubclass)
	staticDef        *Method  // an UnboundMethod's dyn: this definition is called by its free func, not dispatched to an override (decision 141)
	lex              []*Class // lexical scope for constant lookup
	selfType         Type
	selfCode         string
	selfClassObj     bool     // self is exactly a class constant (a class body)
	argcPass         string   // set while an adapter forwards its slot's arguments: the rbArgc to pass on
	iterAsValue      bool     // inside callEntry's statement form of a gem iterator used as a value: no second try
	selfInit         []string // gem locals whose assignment is being generated: a read of one not yet declared is nil
	missingCalls     int      // receiverless calls compiled to self's method_missing, so far: a DSL block that needs them is rebound (blockArg)
	ret              Type
	iterator         bool
	lastMatch        string      // the Go variable of the frame's last match, when the body reads $~ or $1..$9 (decision 171)
	lastMatchDone    parser.Node // the call being generated whose $~ is already seen to (lastMatchCall, genMatchSet)
	blockSig         *BlockSig
	buf              *stmtList
	indent           int
	tmp              int
	pass             int  // 0 = ivar discovery, 1 = local analysis, 2 = emit
	bodyUnit         bool // a class body's grouped statements: its constant assignments are statements (decision 170)
	discover         bool
	convSite         string // RUGAROO_CODEGEN_CHECK: what the coerce in progress binds (an argument, return, ivar)
	convDepth        int
	nilGuarded       map[parser.Node]bool // calls on a T? local that raise NoMethodError on nil: the local survives them non-nil (decision 357)
	nestedDone       map[parser.Node]bool // discovery: compound statements whose branch bodies discoverNested already dry-ran
	promoted         map[string]bool      // --int-overflow=promote: locals typed Bignum from their first write (decision 372)
	nilElemLocals    map[string]bool      // a gem method's locals that store nil into an element (`segment[i] = nil`, decision 411)
	dropFailing      bool                 // a recursive method's first inference pass: a statement that fails drops out of the return join (decision 355)
	locals           map[localKey]*localInfo
	refined          map[localKey]Type        // `x = []`/`{}` typed by what is put in it (analyze)
	nilReads         map[localKey]bool        // locals the first pass read while they held only nil (#309)
	nilFlows         [][2]localKey            // of those reads, the ones a loop or a multiple assignment stored: the local read, the local written
	laterTyped       map[localKey]Type        // and what they were given further on: a loop's next turn reads that
	laterHeld        bool                     // a first pass failed on such a read, so those locals hold that type from their nil on: a check narrows it
	openArgs         map[int]localKey         // an open literal passed as a memo (`each_with_object({})`): its offset -> the block param it binds (decision 344)
	convs            map[int]bool             // pass 1's rbAs/OptOf conversion sites, by offset
	nilDefer         *nilDeferral             // the nil sites the local typings analyze kept are checked at (decision 440)
	retTypes         *[]Type                  // `return` values, while inferring the method's return type
	unset            map[localKey]bool        // locals read where they may be unassigned (maybeUnset)
	rebinds          map[parser.Node]bool     // statement writes that may start a new version of their local (rebindWrites, decision 507)
	rebindNames      map[string]bool          // the body's local names, which a version's name avoids
	rebindAt         map[parser.Node]localKey // pass 1's verdict: the version each rebinding write declares
	declVersion      *versionDecl             // the version declareAssign is declaring
	stmtNode         parser.Node              // the statement genStmt is generating
	stmtScope        *scope                   // its Go scope: a version declared there is read by the statements after it
	mainBody         bool                     // main's top level (a file's own statements), which versions locals as a method does
	scope            *scope
	block            string
	rbScope          string    // the block path where the current Ruby scope (method or block) starts
	rbFrames         []rbFrame // the Ruby blocks enclosing the current position, outermost first
	blockCtr         int
	loops            []*loopFrame
	switches         int  // nesting depth of emitted Go switch statements
	patQuiet         bool // matching a pattern: its dynamic calls are the match itself, so they do not warn (decision 143)
	labels           int  // not rewound by probe, so labels stay unique
	closures         int  // nesting depth of Go closures (non-iterator blocks)
	storing          int  // generating what a gem stores (an element added, an ivar assigned): only its conversions veto an ivar's typing (decision 307)
	nextTail         tail // the innermost closure's result, for `next`
	begins           int  // nesting depth of rescue wrappers
	retVar           string
	wrap             *wrapFrame               // the innermost begin wrapper
	retryFlag        string                   // set by `retry` in the rescue clauses being generated
	declBin          bool                     // declareAssign's value is a binary String: declareLocal leaves the local's bin state to it
	armBlock         armBlock                 // the literal block being passed to a method with overloads (decision 612)
	inBranch         int                      // the gem branches around this code that raise if it does not compile (genBranch)
	armParams        []Type                   // armBlock's types, while that block's parameters are bound
	optMissing       map[string]ast.Expr      // the innermost block's optional parameters whose value may be a given nil: the test that none was given
	instBlock        instBlock                // the literal block being passed to a `[self: instance]` one (decision 603)
	binNext          bool                     // the next closure is a `@binary block` method's: its String params are binary (decision 352)
	binNoted         strKey                   // the call whose binFact its twin just noted
	encOff           bool                     // inside a call encCall already settled
	binParams        bool                     // binding that closure's params
	viewSplat        bool                     // binding a windowSafe block's params: destructuring copies out of the window (decision 386)
	zipOpen          string                   // the iterator loop is zip's [E, U?]: Val when its pairs open to rbOpt (decision 396), Flat to a leaf's *C (decision 360)
	bodyStmts        parser.Node              // the statements of the method or block body being generated (noteBinStmt)
	noOwnSend        bool                     // generating ownSendOrName's by-name arm: Kernel#send, not a class's own
	retryDepth       int                      // f.closures where retryFlag was set: a block's retry can't reach it
	branchLenient    bool                     // a gem method's retry: an if/else branch that does not compile raises if reached (decision 251)
	retTok           string                   // a gem method whose block returns: the per-call token its rbReturn panics carry (decision 247)
	flagRet          *flagRet                 // the call whose block's returns set its flag (decision 541)
	unreadCall       parser.Node              // the call genCallStmt is generating whose value nothing takes
	stmtCall         parser.Node              // the call genCallStmt is generating as a statement
	unread           parser.Node              // the call being generated whose value nothing reads (decision 38)
	stopParam        string                   // a returned-flag twin's flag parameter
	blockCalls       []blockCall              // the calls whose literal blocks enclose the current position, innermost last (decision 541)
	rescues          int                      // nesting depth of rescue clause bodies, where `raise` sets the new exception's cause (r_)
	yielderFed       *[]Type                  // what a probed Enumerator.new block feeds its yielder (inferYielder)
	yielderElems     map[parser.Node]Type     // inferYielder's answer from pass 1, reused in pass 2 (whose locals already hold the bound Yielder[X])
	recLocals        map[string]recShape      // recOfLocal's answers, this def
	mwProvisional    bool                     // destructuring a round's provisional value: its targets are as provisional (decision 466)
	paramWiden       map[string]Type          // a gem method's params reassigned what their type does not hold: their widened type (decision 241)
	anyOrigin        map[localKey]why         // RUGAROO_UNTYPED_WHY: where an untyped local's value came from (untypedWhy)
	blockWhy         why                      // RUGAROO_UNTYPED_WHY: the root of the call whose block params are being bound (blockParam)
	paramWidenWhy    map[string]string        // RUGAROO_UNTYPED_REPORT: the reassignment that widened a parameter (widenParam)
	targetWhy        why                      // RUGAROO_UNTYPED_REPORT: the root of the value a multiple assignment stores (noteTargetWhy)
	anyArm           bool                     // dynEnumBlock compiles the block for one class of an untyped receiver: its values are untyped
	breakCatch       *breakCatch              // the statement call whose closure block `break`s out of it (decision 241)
	inMarker         bool                     // markerCall's own Boolean arm: past its check (decision 241)
	scopeRoot        parser.Node              // the method or program body genBody is generating: where an appended local's proof looks (decision 382)
	appendProofs     map[localKey]string      // appendWhy's answers for scopeRoot
	strHoists        map[*localInfo]*strHoist // String locals the enclosing loops hoisted (decision 399)
	ivarBufs         map[string]bool          // initialize's setbyte'd ivars, whose buffers hoistLocals declares (decision 395)
}

// genEnd is `END { }`: Kernel#at_exit with that block, registered the
// first time the statement runs only, as MRI's.
func (f *fctx) genEnd(n *parser.PostExecutionNode) {
	guard := fmt.Sprintf("rbEnd%d_%d", slices.Index(f.c.files, f.f), n.Location.StartOffset) // offsets repeat across files
	f.c.addPkgVar("var " + guard + " bool")
	call := f.c.rewrite(n, func() parser.Node {
		blk := &parser.BlockNode{Location: n.Location, Body: n.Statements}
		return &parser.CallNode{Location: n.Location, Name: "at_exit", Block: blk}
	})
	f.openIf(nil, &ast.UnaryExpr{Op: token.NOT, X: goExpr(guard)})
	f.indent++
	f.assignTo(goExpr(guard), leaf("true"))
	f.genStmt(call, tail{})
	f.indent--
	f.closeBlock()
}

// localKey names one Ruby local: Ruby scopes are the method and each
// block, so the same name in two blocks (or in a block and the method) is
// two variables with their own type, hoisting and use counts.
type localKey struct {
	scope int // the block's source offset; methodScope for the method
	name  string
}

const methodScope = -1

// blockCall is a call whose literal block is being generated: depth is f.closures inside the block.
type blockCall struct {
	depth  int
	callee *Method
}

// rbFrame is a Ruby block scope: the names prism puts in it (params,
// `|x; y|` block locals, locals first assigned inside) are its own.
type rbFrame struct {
	key    int
	locals []string
}

type localInfo struct {
	declBlock string
	declRuby  string // Ruby scope (method or block) the local belongs to
	declPass  int    // the generation pass that last saw its first assignment
	hoist     bool
	reads     int
	typ       Type
	annotated bool
	appended  bool       // a user String local appended to in place (decision 382)
	plusBuf   bool       // appended by `s += x`: pass 1 may type the write where pass 2 falls back to String#+, so the buffer gets a use
	noHoist   bool       // params and block params: declared by Go syntax
	param     bool       // a method parameter
	open      bool       // an unannotated `[]`/`{}` that later writes may type (analyze)
	seeded    bool       // a non-empty `[...]` open to widening: elems start with its own element type (decision 193)
	filled    bool       // seeded by a gem's `Array.new(n, x)`: an untyped write widens it to untyped (decision 414)
	elems     [2][]Type  // what those writes put in it: elements, or keys and values
	hashLit   bool       // assigned a Hash literal with elements, which no write but overDefault's widens
	over      Type       // what an open Hash.new(default)'s values are, where a store gives one of another class (overDefault)
	wide      Type       // the container type its stores of Integers among Floats need (decision 652)
	aliasOf   []aliasSrc // the locals, ivars and elements its writes read: another name of the same container
	targs     [][]Type   // an open generic `X.new`: what later calls bind each type parameter to (decision 310)
	// bin/text: some write of the first passes held a binary String, or anything else; binDeps are the locals those
	// binary values were read from (decision 352)
	bin, text bool
	binDeps   []*localInfo
	enc       string       // the encoding a force_encoding statement gave it, until it is written again (decision 657)
	encAt     int          // where that statement is: a read before it is of the String as it was
	wasBin    bool         // that one was binary
	tags      []encTag     // every such statement, in order: encAt is the last one's
	writes    []int        // where the local is assigned, for a read between two of them
	ver       *versionDecl // a version of a local, from a rebinding write (decision 507)
}

// noteBinStmt: `s.force_encoding("BINARY")` as a statement retags s in place in MRI, so the local is binary from here
// (its writes so far count as binary; decision 352). A pure-Ruby statement keeps the flag; the Go value is unchanged.
func (f *fctx) noteBinStmt(n parser.Node) {
	c, ok := n.(*parser.CallNode)
	if !ok || c.Name != "force_encoding" || f.pass >= 2 || c.Arguments == nil || len(c.Arguments.Arguments) != 1 {
		return
	}
	enc := f.encArg(c.Arguments.Arguments[0])
	lv, ok := c.Receiver.(*parser.LocalVariableReadNode)
	st, direct := f.bodyStmts.(*parser.StatementsNode)
	if !ok || !direct || !slices.Contains(st.Body, n) { // under an if or loop it may not run: the local stays text
		return
	}
	if v := f.scope.lookup(lv.Name); v != nil && isClass(stripOpt(v.typ), "String") {
		if info := v.owner(); info != nil && info.declRuby == f.rbScope {
			off := c.Location.StartOffset
			if !slices.ContainsFunc(info.tags, func(t encTag) bool { return t.off == off }) {
				if len(info.tags) == 0 {
					info.wasBin = info.isBin(nil)
				}
				info.tags = append(info.tags, encTag{off: off, enc: enc})
			}
			if enc == encBinary {
				info.bin, info.text, info.enc = true, false, ""
			} else {
				info.bin, info.text, info.enc = false, true, enc
			}
			info.encAt = off
		}
	}
}

// encTag is a statement that retags a local's String.
type encTag struct {
	off int
	enc string // "" for an encoding the compiler does not know
}

// encBetween is the encoding of a read at off between two retags, false when it is not between two.
func (li *localInfo) encBetween(off int) (string, bool) {
	if len(li.tags) < 2 || off < li.tags[0].off || off >= li.encAt {
		return "", false
	}
	i := len(li.tags) - 1
	for li.tags[i].off > off {
		i--
	}
	if slices.ContainsFunc(li.writes, func(w int) bool { return w > li.tags[i].off && w < li.encAt }) {
		return "", true
	}
	return li.tags[i].enc, true
}

// noteBin records what a write of the first passes put in the local: a binary String or not (decision 352).
func (li *localInfo) noteBin(pass int, at parser.Node, val expr) {
	if li != nil && pass < 2 && at != nil && !slices.Contains(li.writes, at.GetLocation().StartOffset) {
		li.writes = append(li.writes, at.GetLocation().StartOffset)
	}
	switch {
	case li == nil || pass >= 2:
	case val.bin:
		li.bin = true
		for _, d := range val.binDeps { // each probe run writes again
			if !slices.Contains(li.binDeps, d) {
				li.binDeps = append(li.binDeps, d)
			}
		}
	default:
		li.text, li.enc = true, ""
	}
}

// isBin reports whether every write of the local holds a binary String, through the locals they were read from.
func (li *localInfo) isBin(seen map[*localInfo]bool) bool {
	if li == nil || !li.bin || li.text {
		return false
	}
	if seen[li] {
		return true
	}
	if seen == nil {
		seen = map[*localInfo]bool{}
	}
	seen[li] = true
	for _, d := range li.binDeps {
		if !d.isBin(seen) {
			return false
		}
	}
	return true
}

type scope struct {
	parent *scope
	vars   map[string]*local
	killed []killedView // outer narrowed views a write in this scope dropped; leaveBranch may put them back (decision 357)
}

// killedView is a narrowed view unnarrow removed from an enclosing scope: sc held view, and holds repl since.
type killedView struct {
	sc         *scope
	name       string
	view, repl *local
}

type local struct {
	node     ast.Expr // goName as a node, when a narrowed view built one
	name     string
	goName   string
	typ      Type
	base     *local     // non-nil for a narrowed view of another local
	view     ast.Expr   // see expr.view
	info     *localInfo // the Ruby local this binds; nil when not tracked
	assigned bool       // a view narrowAssign made: a Go var a later write of its class updates in place (decision 283)
	isStr    bool       // held untyped, and found to be a String: a gem's may be a mutable one (strRead)
	contains bool       // a type switch's Array or Hash arm, whose Go variable is the class's interface: never a String
}

// owner is the Ruby local v binds, looking through narrowed views.
func (v *local) owner() *localInfo {
	if v.base != nil {
		return v.base.owner()
	}
	return v.info
}

func (s *scope) lookup(name string) *local {
	for sc := s; sc != nil; sc = sc.parent {
		if v := sc.vars[name]; v != nil {
			return v
		}
	}
	return nil
}

func (f *fctx) push() { f.scope = &scope{parent: f.scope, vars: map[string]*local{}} }
func (f *fctx) pop() {
	inner := f.scope
	f.scope = inner.parent
	for _, k := range inner.killed { // still dropped for the enclosing scope, unless it is where the view lived
		if k.sc != f.scope && f.scope != nil {
			f.scope.killed = append(f.scope.killed, k)
		}
	}
}
func (f *fctx) errorf(n parser.Node, format string, args ...any) {
	f.c.errorf(f.f, n, format, args...)
}

// warn reports from the emitting pass only: earlier passes see provisional types.
func (f *fctx) warn(n parser.Node, format string, args ...any) {
	if f.pass == 2 && f.quiet == 0 {
		f.c.warn(f.f, n, format, args...)
	}
}

// emitStmt writes s; a statement that opens a block leaves the following statements in it until closeBlock.
func (f *fctx) emitStmt(s ast.Stmt) { f.emitStmtIn("", s) }

// emitStmtIn is emitStmt with the line led by tabs beyond the current indent.
func (f *fctx) emitStmtIn(tabs string, s ast.Stmt) {
	f.buf = f.buf.pushNode(s, f.indent+len(tabs), "")
}

func (f *fctx) openIf(init ast.Stmt, cond ast.Expr) {
	f.emitStmt(&ast.IfStmt{Init: init, Cond: cond, Body: &ast.BlockStmt{}})
}

// openSwitch with a nil tag is a tagless switch.
func (f *fctx) openSwitch(init ast.Stmt, tag ast.Expr) {
	f.emitStmt(&ast.SwitchStmt{Init: init, Tag: tag, Body: &ast.BlockStmt{}})
}

// openTypeSwitch binds bind to x's dynamic value; an empty bind binds nothing.
func (f *fctx) openTypeSwitch(bind string, x ast.Expr) {
	var assign ast.Stmt = &ast.ExprStmt{X: &ast.TypeAssertExpr{X: x}}
	if bind != "" {
		assign = &ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(bind)}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: x}}}
	}
	f.emitStmt(&ast.TypeSwitchStmt{Assign: assign, Body: &ast.BlockStmt{}})
}

// openFor with a nil cond loops forever.
// emitTree writes s and, for an if built with its body, that body and the closer.
func (f *fctx) emitTree(s ast.Stmt) { f.emitTreeIn("", s) }

func (f *fctx) emitTreeIn(tabs string, s ast.Stmt) {
	f.emitStmtIn(tabs, s)
	if is, ok := s.(*ast.IfStmt); ok && is.Body != nil && len(is.Body.List) > 0 {
		for _, b := range is.Body.List {
			f.emitTreeIn(tabs+"\t", b)
		}
		f.closeIn(len(tabs))
	}
}

// emitStmtNote writes s with a trailing comment, kept apart from the node for the printer.
func (f *fctx) emitStmtNote(s ast.Stmt, note string) {
	f.buf = f.buf.pushNode(s, f.indent, note)
}

// label writes name: before the statement it labels.
func (f *fctx) label(name string) {
	f.emitStmt(&ast.LabeledStmt{Label: ast.NewIdent(name), Stmt: &ast.EmptyStmt{Implicit: true}})
}

func (f *fctx) openFor(cond ast.Expr) { f.emitStmt(&ast.ForStmt{Cond: cond, Body: &ast.BlockStmt{}}) }

func (f *fctx) openRange(x ast.Expr) { f.emitStmt(&ast.RangeStmt{X: x, Body: &ast.BlockStmt{}}) }

// caseClause with a nil list is default.
func (f *fctx) caseClause(list ast.Expr) {
	c := &ast.CaseClause{}
	if list != nil {
		c.List = []ast.Expr{list}
	}
	f.emitStmt(c)
}

func (f *fctx) define(lhs ast.Expr, rhs ast.Expr) {
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{lhs}, Tok: token.DEFINE, Rhs: []ast.Expr{rhs}})
}

func (f *fctx) assignTo(lhs ast.Expr, rhs ast.Expr) {
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{lhs}, Tok: token.ASSIGN, Rhs: []ast.Expr{rhs}})
}

// discardStmt is `_ = x`; nil itself has nothing to use, and Go rejects `_ = nil`.
func (f *fctx) discardStmt(x ast.Expr) {
	if !isNilIdent(x) {
		f.assignTo(leaf("_"), x)
	}
}

func (f *fctx) exprStmt(x ast.Expr) { f.emitStmt(&ast.ExprStmt{X: x}) }

func (f *fctx) returnStmt(x ast.Expr) {
	r := &ret1{x: [1]ast.Expr{x}} // one allocation for the statement and its list
	r.s.Results = r.x[:]
	f.emitStmt(&r.s)
}

type ret1 struct {
	s ast.ReturnStmt
	x [1]ast.Expr
}

func (f *fctx) bareReturn() { f.emitStmt(&ast.ReturnStmt{}) }

func (f *fctx) varDecl(name, typ string, val ast.Expr) {
	spec := &ast.ValueSpec{Names: []*ast.Ident{{Name: name}}, Type: goExpr(typ)}
	if val != nil {
		spec.Values = []ast.Expr{val}
	}
	f.emitStmt(&ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{spec}}})
}

// closeBlock closes the block the last opener left open, with the closer that opener's node names (}, or }() and }) after a func literal).
func (f *fctx) closeBlock() { f.closeIn(0) }

func (f *fctx) closeIn(extra int) {
	if f.buf.parent == nil {
		f.unopened("}", extra)
		return
	}
	f.buf = f.buf.pushSeg(segClose, nil, f.indent+extra)
}

// elseBlock ends an if's body and opens its else.
func (f *fctx) elseBlock() {
	if f.buf.parent == nil {
		f.unopened("} else {", 0)
		return
	}
	f.buf = f.buf.pushSeg(segElse, nil, f.indent)
}

// unopened writes a closer with no open block as text, as a probe may; outside one it is a codegen bug.
func (f *fctx) unopened(closer string, extra int) {
	if f.probeDepth == 0 {
		panic("rugaroo: codegen closed a block it did not open: " + closer)
	}
	f.buf.items = append(f.buf.items, stmtItem{text: tabs(f.indent+extra) + closer + "\n"})
	if closer != "}" {
		body := &stmtList{parent: f.buf}
		f.buf.items[len(f.buf.items)-1].body = body
		f.buf = body
	}
}

// lineOf emits a //line directive (column 1) for node n.
func (f *fctx) lineOf(n parser.Node) {
	f.buf.WriteString(fmt.Sprintf("//line %s:%d\n", f.f.Name, f.f.shownLine(n.GetLocation().StartOffset)))
}

func (f *fctx) newTmp() string {
	f.tmp++
	return fmt.Sprintf("t%d_", f.tmp)
}

// enterBlock starts a new Go block scope (for local hoisting analysis).
func (f *fctx) enterBlock() string {
	saved := f.block
	f.blockCtr++
	f.block = fmt.Sprintf("%s.%d", f.block, f.blockCtr)
	f.push()
	return saved
}

// enterRubyBlock starts a Go block that is also a Ruby block (a closure or
// an iterator's loop body): locals first assigned inside stay inside.
func (f *fctx) enterRubyBlock(block parser.Node, params []string) (string, string) {
	if b, ok := block.(*parser.BlockNode); ok && f.lenient() {
		renameReassignedParams(b, params)
	}
	saved := f.enterBlock()
	savedRuby := f.rbScope
	f.rbScope = f.block
	fr := rbFrame{key: block.GetLocation().StartOffset, locals: params}
	switch b := block.(type) {
	case *parser.BlockNode:
		fr.locals = append(fr.locals, b.Locals...)
	case *parser.LambdaNode:
		fr.locals = append(fr.locals, b.Locals...)
	}
	f.rbFrames = append(f.rbFrames, fr)
	return saved, savedRuby
}

func (f *fctx) leaveRubyBlock(saved, savedRuby string) {
	f.scope.killed = nil // a block may run any time later: what it dropped stays dropped
	f.rbFrames = f.rbFrames[:len(f.rbFrames)-1]
	f.rbScope = savedRuby
	f.leaveBlock(saved)
}

// localKey resolves name as Ruby does: to the innermost enclosing block
// that owns it, else to the method.
func (f *fctx) localKey(name string) localKey {
	k := f.rootLocalKey(name)
	if dv := f.declVersion; dv != nil && dv.base == k {
		return dv.key
	}
	if len(f.rebindAt) > 0 && f.scope != nil { // a version in scope is the local here (decision 507)
		if v := f.scope.lookup(name); v != nil {
			if o := v.owner(); o != nil && o.ver != nil && o.ver.base == k {
				return o.ver.key
			}
		}
	}
	return k
}

// rootLocalKey is the Ruby local name resolves to, whichever version of it is in scope.
func (f *fctx) rootLocalKey(name string) localKey {
	for i := len(f.rbFrames) - 1; i >= 0; i-- {
		if slices.Contains(f.rbFrames[i].locals, name) {
			return localKey{f.rbFrames[i].key, name}
		}
	}
	return localKey{methodScope, name}
}

func (f *fctx) localInfo(name string) *localInfo { return f.locals[f.localKey(name)] }

// visibleLocal is the Go binding of the Ruby local name in scope here,
// skipping a same-named local of an outer Ruby scope that a block param or
// a `|x; y|` block local shadows.
func (f *fctx) visibleLocal(name string) *local {
	v := f.scope.lookup(name)
	if v != nil && v.owner() != nil && v.owner() != f.localInfo(name) {
		return nil
	}
	return v
}

// sameScopeLocal finds a local assigned earlier in the same Ruby scope but
// inside another Go block (an if branch, a begin body read from ensure):
// Ruby locals are method- or block-scoped, not branch-scoped. It is
// hoisted to a var at the top of its Ruby scope (hoistLocals).
func (f *fctx) sameScopeLocal(name string) *local {
	info := f.localInfo(name)
	if info == nil || info.noHoist || info.typ == nil || info.declPass != f.pass || !isAncestorBlock(info.declRuby, f.rbScope) {
		return nil
	}
	info.hoist = true
	return &local{name: name, goName: goLocalName(f.localKey(name).name), typ: info.typ, info: info}
}

func (f *fctx) leaveBlock(saved string) {
	f.pop()
	f.block = saved
}

// arm writes the body of the branch or case just opened, a Go scope of its own.
func (f *fctx) arm(body func()) {
	f.indent++
	saved := f.enterBlock()
	body()
	f.leaveBlock(saved)
	f.indent--
}

// ifElseInto is an if whose two arms each store a value in the temp res.
func (f *fctx) ifElseInto(res string, init ast.Stmt, cond ast.Expr, then, els func() ast.Expr) {
	f.openIf(init, cond)
	f.arm(func() { f.assignTo(goExpr(res), then()) })
	f.elseBlock()
	f.arm(func() { f.assignTo(goExpr(res), els()) })
	f.closeBlock()
}

// noMethod raises NoMethodError for name on recv, a Go value.
func noMethod(name string, recv ast.Expr) *ast.CallExpr {
	return goCall("panic", "", goCall("rbNoMethod", "", strLit(name), recv, leaf("false")))
}

// probeErr is why gen does not compile, nil when it does; it writes nothing.
func (f *fctx) probeErr(gen func()) (err *compileError) {
	f.probe(func() { err = catchCompileError(gen) })
	return err
}

func isAncestorBlock(decl, use string) bool {
	return use == decl || strings.HasPrefix(use, decl+".")
}

// ---- tails

type tailKind int

const (
	tailNone tailKind = iota
	tailReturn
	tailAssign
)

type tail struct {
	kind   tailKind
	target string
	typ    Type    // nil: infer (probe)
	types  *[]Type // collector while inferring
	lits   *[]bool // with types: whether each value was an Array or Hash literal (untypedContainerJoin, decision 414)
	optArm bool    // the non-nil side of an `if` without `else` in a predicate block: a `T?`'s truthiness (decision 567)
	hint   Type    // while inferring: what the value is expected to be, for literals (`T.let(if c then [[], x] ... end, [A, B])`)
}

// want is the expected type of the value in tail position: its type, or while inferring the hint.
func (t tail) want() Type {
	if t.typ != nil {
		return t.typ
	}
	return t.hint
}

func (t tail) record(ty Type) { t.recordFrom(nil, ty) }

// recordFrom records the type of n's value.
func (t tail) recordFrom(n parser.Node, ty Type) {
	if t.types != nil {
		*t.types = append(*t.types, ty)
	}
	if t.lits != nil {
		*t.lits = append(*t.lits, isContainerLit(n))
	}
}

// applyTail finishes a value-producing statement in tail position.
func (f *fctx) applyTail(n parser.Node, e expr, t tail) {
	if e.noreturn {
		if live := liveStringEval(e.x); live != nil && t.kind == tailNone {
			f.exprStmt(live)
			return
		}
		f.exprStmt(nodeOf(e))
		return
	}
	if _, void := e.typ.(TVoid); void && t.kind != tailNone && t.typ != nil && (isAny(t.typ) || isOpt(t.typ)) {
		// a void call where an untyped or optional value is wanted (`tap { work }`, `yield if c` last in a method answering
		// bool?) runs as a statement and yields nil (decision 364)
		f.emitExprStmt(n, e)
		e = expr{x: leaf("nil"), typ: TNil{}}
	}
	switch t.kind {
	case tailNone:
		f.emitExprStmt(n, e)
	case tailReturn:
		if t.typ == nil {
			if t.types == f.retTypes {
				e.typ = f.emptyRet(n, e.typ)
			}
			t.recordFrom(n, e.typ)
			f.discardStmt(nodeOf(e))
			return
		}
		if f.predicateResult(n, e, t) {
			return
		}
		e = f.untypedRow(n, e, t)
		if isVoid(t.typ) {
			f.emitExprStmt(n, e)
			return
		}
		var code ast.Expr
		if f.m != nil && f.m.inherited != nil && f.block == "" && f.lenient() && isAny(e.typ) && !isAny(t.typ) && typeEq(t.typ, f.m.Ret) {
			// a gem override's untyped value under the return type it inherits: what fits, else its zero, as an adapter's
			// (rubocop's ProgressFormatter#started ends in `output.puts` under SimpleTextFormatter#started's `@count = 0`;
			// decisions 428, 444)
			code = f.c.asOrZero(t.typ, e.x)
		} else {
			code = f.coerceSite("ret", n, e, t.typ)
		}
		if f.begins > 0 {
			f.assignTo(goExpr(f.retVar), code)
			return
		}
		f.returnStmt(code)
	case tailAssign:
		if t.typ == nil {
			t.recordFrom(n, e.typ)
			f.discardStmt(nodeOf(e))
			return
		}
		if f.predicateResult(n, e, t) {
			return
		}
		f.assignTo(goExpr(t.target), f.coerce(n, e, t.typ))
	}
}

// predicateTail: t is a Ruby block's Boolean result, returned from its closure or stored in the closure's ret_ by a
// begin around it (decision 567). f.block names any Go block (an if branch too), so f.closures is what tells a block's
// result from a method's.
func (f *fctx) predicateTail(t tail) bool {
	if f.closures == 0 || t.typ == nil || !isClass(t.typ, "Boolean") {
		return false
	}
	return t.kind == tailReturn || t.kind == tailAssign && t.target != "" && t.target == f.retVar
}

// predicateResult finishes a predicate block's nil or void result (it runs, and is false) and an else-less if's arm
// (its truthiness; decisions 334, 567). It reports false when e is left to the usual coercion.
func (f *fctx) predicateResult(n parser.Node, e expr, t tail) bool {
	if !f.predicateTail(t) {
		return false
	}
	var code ast.Expr
	switch {
	case isVoid(e.typ):
		f.emitExprStmt(n, e)
		code = goCall("Boolean", "", leaf("false"))
	case t.optArm && !isClass(e.typ, "Boolean"):
		var ok bool
		code, ok = f.truthinessX(e)
		if !ok {
			f.emitExprStmt(n, e)
			code = goCall("Boolean", "", leaf("true"))
		}
	default:
		return false
	}
	if t.kind == tailAssign {
		f.assignTo(goExpr(t.target), code)
		return true
	}
	f.emitTailValue(code)
	return true
}

// emitTailValue returns code as the value of the function, or stores it where a deferred return reads it.
func (f *fctx) emitTailValue(code ast.Expr) {
	if f.begins > 0 {
		f.assignTo(goExpr(f.retVar), code)
		return
	}
	f.returnStmt(code)
}

func (f *fctx) emitExprStmt(n parser.Node, e expr) {
	f.noteBinStmt(n)
	if e.x == nil || isIdent(e.x, "") || isIdent(e.x, "nil") || e.done || e.lit {
		return
	}
	switch n.(type) {
	case *parser.NilNode, *parser.SelfNode, *parser.InstanceVariableReadNode:
		return
	case *parser.LocalVariableReadNode: // a read alone (`{ |x| x }`) still counts as a use, or Go rejects the variable
		f.discardStmt(nodeOf(e))
		return
	}
	if e.view != nil {
		e.x = e.view // the same call, without converting its result
	}
	switch n.(type) {
	case *parser.CallNode, *parser.YieldNode, *parser.SuperNode, *parser.ForwardingSuperNode,
		*parser.LocalVariableWriteNode, *parser.InstanceVariableWriteNode,
		*parser.LocalVariableOperatorWriteNode, *parser.InstanceVariableOperatorWriteNode,
		*parser.CallOperatorWriteNode, *parser.CallOrWriteNode, *parser.IndexOrWriteNode, *parser.IndexOperatorWriteNode,
		*parser.CallAndWriteNode, *parser.IndexAndWriteNode:
		if e.stmt || endsCall(e) && !e.assert && (e.typ == nil || !srcHasPrefix(e.x, f.c.goType(e.typ)+"(")) && !srcHasPrefix(e.x, "Float(") { // a conversion is no statement
			f.exprStmt(nodeOf(e))
			return
		}
	}
	if e.stmt || isVoid(e.typ) && endsCall(e) { // a void call has no value to drop
		f.exprStmt(nodeOf(e))
		return
	}
	f.discardStmt(nodeOf(e))
}

// ---- statements

func (f *fctx) genStmts(n parser.Node, t tail) {
	stmts, ok := n.(*parser.StatementsNode)
	// An empty body arrives as a typed-nil *StatementsNode, which is != nil.
	if n == nil || ok && stmts == nil {
		var at parser.Node
		if f.m != nil && f.m.Node != nil {
			at = f.m.Node // an empty def's nil, reported at the def
		}
		f.emptyTail(at, t)
		return
	}
	if !ok {
		f.genStmt(n, t)
		return
	}
	if len(stmts.Body) == 0 {
		f.emptyTail(n, t)
		return
	}
	for i, s := range stmts.Body {
		if f.m == nil && f.owner == nil && f.block == "" && f.lenient() && !f.c.round && !f.discover {
			// decision 205: a gem file's top-level statement that does not compile is skipped, warned
			err := f.tryClean(func() { f.genStmt(s, tail{}) })
			if err != nil {
				f.c.warn(f.f, s, "a top-level statement does not compile, so it is skipped: %s (decision 205)", err.Error())
			}
			continue
		}
		if f.genStmtPastFailure(s, i == len(stmts.Body)-1, t) {
			continue
		}
		switch {
		case i == len(stmts.Body)-1:
			f.genStmt(s, t)
		case f.absentReturn(s):
			f.genStmt(s, tail{}) // `return unless defined?(Gem)`: it always returns, so what follows (which names Gem) is dead
			return
		default:
			f.genStmt(s, tail{})
			if f.endsUnreachable() || f.raisesLoadError(s) { // `require 'rouge'` when rouge is not compiled in: LoadError, so `AVAILABLE = true` after it never runs
				return
			}
			f.applyNarrow(f.guardNarrowing(s))
			f.applyNarrow(f.callNarrowing(s))
		}
	}
}

// genStmtPastFailure generates s where a dry run reads past what does not compile, reporting whether it did.
func (f *fctx) genStmtPastFailure(s parser.Node, last bool, t tail) bool {
	switch {
	case f.dropFailing:
		tt := tail{}
		if last {
			tt = t
		}
		n := len(*f.retTypes)
		if f.try(func() { f.genStmt(s, tt) }) != nil {
			*f.retTypes = (*f.retTypes)[:n] // a failed statement's half-recorded returns are not paths
			return true
		}
	case (f.c.round || f.discover) && !last:
		// an inference round reads calls, and ivar discovery assignments, past a statement it cannot compile (decisions 146, 191)
		err := f.try(func() { f.genStmt(s, tail{}) })
		f.c.debugInfer(err)
		if err != nil && f.discover {
			f.discoverNested(s)
		}
	case f.discover:
		err := f.try(func() { f.genStmt(s, t) })
		if err != nil {
			f.discoverNested(s)
			panic(*err)
		}
		return true
	default:
		return false
	}
	f.applyNarrow(f.guardNarrowing(s))
	f.applyNarrow(f.callNarrowing(s))
	return true
}

// discoverNested: a condition reading a not-yet-typed ivar (`if empty_p`) must not hide the writes in its branches (decision 356).
func (f *fctx) discoverNested(s parser.Node) {
	if f.nestedDone[s] { // an enclosing failure re-runs its descendants: without this, doubling per level
		return
	}
	if f.nestedDone == nil {
		f.nestedDone = map[parser.Node]bool{}
	}
	f.nestedDone[s] = true
	var bodies []parser.Node
	add := func(b *parser.StatementsNode) {
		if b != nil {
			bodies = append(bodies, b)
		}
	}
	addElse := func(e *parser.ElseNode) {
		if e != nil {
			add(e.Statements)
		}
	}
	switch n := s.(type) {
	case *parser.IfNode:
		add(n.Statements)
		switch e := n.Subsequent.(type) {
		case *parser.ElseNode:
			addElse(e)
		case *parser.IfNode:
			f.discoverNested(e)
		}
	case *parser.UnlessNode:
		add(n.Statements)
		addElse(n.ElseClause)
	case *parser.WhileNode:
		add(n.Statements)
	case *parser.UntilNode:
		add(n.Statements)
	case *parser.CaseNode:
		for _, w := range n.Conditions {
			if w, ok := w.(*parser.WhenNode); ok {
				add(w.Statements)
			}
		}
		addElse(n.ElseClause)
	case *parser.BeginNode:
		add(n.Statements)
		for r := n.RescueClause; r != nil; r = r.Subsequent {
			add(r.Statements)
		}
		addElse(n.ElseClause)
		if n.EnsureClause != nil {
			add(n.EnsureClause.Statements)
		}
	}
	for _, b := range bodies {
		saved := f.enterBlock()
		_ = f.try(func() { f.genStmts(b, tail{}) })
		f.leaveBlock(saved)
	}
}

// endsUnreachable reports whether the code just emitted ends in a call that never returns (expr.noreturn's marker), at
// this level: a statement after it is dead, and go vet rejects it.
func (f *fctx) endsUnreachable() bool {
	return f.buf.hasSuffix("\npanic(\"rugaroo: unreachable\")\n")
}

// raisesLoadError reports a require of a library that is not installed, or an if whose both arms come to one (racc's
// `if jruby then require 'jruby' ... else require 'racc/cparse' end`): what follows is dead (decision 664).
func (f *fctx) raisesLoadError(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.CallNode:
		return n.Receiver == nil && f.c.missingLib(f.f, n)
	case *parser.IfNode:
		els, ok := n.Subsequent.(*parser.ElseNode)
		return ok && f.anyRaisesLoadError(n.Statements) && f.anyRaisesLoadError(els.Statements)
	}
	return false
}

func (f *fctx) anyRaisesLoadError(st *parser.StatementsNode) bool {
	return st != nil && slices.ContainsFunc(st.Body, f.raisesLoadError)
}

// emptyTail handles an empty body in value position: its value is nil.
func (f *fctx) emptyTail(n parser.Node, t tail) {
	if t.kind == tailNone {
		return
	}
	if t.typ == nil {
		t.record(TNil{})
		return
	}
	if isVoid(t.typ) {
		return
	}
	f.applyTail(n, expr{x: leaf("nil"), typ: TNil{}}, t)
}

func (f *fctx) genStmt(n parser.Node, t tail) {
	f.reNarrowLoop(func(name string) bool { return f.blockWrites(n, name) }, func() { f.genStmt(n, t) }) // a block that writes a narrowed local
	savedStmt, savedScope := f.stmtNode, f.stmtScope
	f.stmtNode, f.stmtScope = n, f.scope
	defer func() { f.stmtNode, f.stmtScope = savedStmt, savedScope }()
	if f.genStandIn(n, t) || f.noopStmt(n, t) || f.genLogicJump(n, t) {
		return
	}
	f.lineOf(n)
	if c, ok := n.(*parser.CallNode); ok {
		if r, done := f.eachEdit(c); r != nil {
			defer done()
			n = r
		}
	}
	if f.breakCatchForm(n, t) {
		return
	}
	switch n := n.(type) {
	case *parser.IfNode:
		f.genIf(n, n.Predicate, n.Statements, n.Subsequent, false, t)
	case *parser.UnlessNode:
		var els parser.Node
		if n.ElseClause != nil {
			els = n.ElseClause
		}
		f.genIf(n, n.Predicate, n.Statements, els, true, t)
	case *parser.CaseNode:
		f.genCase(n, t)
	case *parser.CaseMatchNode:
		f.genCaseMatch(n, t)
	case *parser.BeginNode:
		f.genBegin(n, t)
	case *parser.WhileNode:
		f.genWhile(n.Predicate, n.Statements, false, n.IsBEGIN_MODIFIER(), t)
	case *parser.UntilNode:
		f.genWhile(n.Predicate, n.Statements, true, n.IsBEGIN_MODIFIER(), t)
	case *parser.ForNode:
		f.genFor(n, t)
	case *parser.ReturnNode:
		f.genReturn(n)
	case *parser.BreakNode:
		f.genBreak(n)
	case *parser.NextNode:
		f.genNext(n)
	case *parser.PostExecutionNode:
		f.genEnd(n)
	case *parser.RedoNode:
		var l *loopFrame
		if len(f.loops) > 0 {
			l = f.loops[len(f.loops)-1]
		}
		if l == nil || l.redo == "" || l.closures != f.closures || l.begins != f.begins {
			f.errorf(n, "redo is only supported directly in a loop or block body (not inside a begin/rescue)")
		}
		f.emitStmt(&ast.BranchStmt{Tok: token.GOTO, Label: ast.NewIdent(l.redo)})
	case *parser.RetryNode:
		if f.retryFlag == "" || f.closures != f.retryDepth {
			f.errorf(n, "retry is only supported directly in a rescue clause")
		}
		f.assignTo(goExpr(f.retryFlag), leaf("true"))
		f.bareReturn()
	case *parser.ParenthesesNode:
		f.genStmts(n.Body, t)
	case *parser.CallNode:
		f.genCallNodeStmt(n, t)
	default:
		e := f.genExpr(n, t.want())
		f.applyTail(n, e, t)
	}
}

// genCallNodeStmt is a call in statement position: Sorbet's `T.bind(self, X)`, a loop with a rescue modifier, or a call.
func (f *fctx) genCallNodeStmt(n *parser.CallNode, t tail) {
	f.noteWindowChain(n)
	f.noteZipChain(n)
	if isTCall(n, "bind") && bindsSelf(n) {
		f.genSelfBind(n)
		f.emptyTail(n, t)
		return
	}
	if r := f.loopRescue(n); r != nil {
		f.genBegin(r, t)
		return
	}
	f.genCallStmt(n, t)
}

// genSelfBind is Sorbet's `T.bind(self, X)`: from here to the end of the block or method, self is X where X is a
// subclass of self's static type (Homebrew's `satisfy(build_env: false) do T.bind(self, MacOSRequirement); ... end`
// on a block bound to Requirement), asserted once; otherwise the closed world already knows self's class.
func (f *fctx) genSelfBind(n *parser.CallNode) {
	t := f.parseTypeAnn(n, sorbetType(callArgs(n)[1]))
	to, ok := t.(TClass)
	from := classOf(f.selfType)
	if !ok || from == nil || to.C == from || !to.C.isSubclassOf(from) || to.C.metaOf != nil {
		return
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), f.coerce(n, expr{x: goCall("any", "", goExpr(f.selfCode)), typ: TAny{}}, t))
	f.selfType, f.selfCode, f.owner = t, tmp, to.C // its ivars are self's (ArchRequirement's `@arch`)
}

// absentReturn reports whether s is an if/unless on an absent constant (absentGuard) whose taken branch ends in return.
func (f *fctx) absentReturn(s parser.Node) bool {
	var taken *parser.StatementsNode
	switch n := s.(type) {
	case *parser.UnlessNode:
		if !f.c.absentGuard(f.f, n.Predicate, f.lex) {
			return false
		}
		taken = n.Statements
	case *parser.IfNode:
		if !f.c.absentGuard(f.f, n.Predicate, f.lex) {
			return false
		}
		if e, ok := n.Subsequent.(*parser.ElseNode); ok {
			taken = e.Statements
		}
	}
	if taken == nil || len(taken.Body) == 0 {
		return false
	}
	switch last := taken.Body[len(taken.Body)-1].(type) {
	case *parser.ReturnNode:
		return true
	case *parser.CallNode: // liquid's `raise "Profiler not loaded" unless defined?(Liquid::Profiler)`: what follows is dead (decision 331)
		return last.Receiver == nil && (last.Name == "raise" || last.Name == "fail")
	}
	return false
}

func (f *fctx) genReturn(n *parser.ReturnNode) {
	defer f.orderOperands(n)()
	if f.closures > 0 && f.closures == f.lambdaClosure {
		f.closureValue(n, n.Arguments) // a lambda's return leaves only the lambda
		return
	}
	if f.closures > 0 {
		if f.genFlagReturn(n) {
			return
		}
		f.userClosureReturn(n)
	}
	if f.closures > 0 && f.retTok != "" { // unwinds to the method (decision 247)
		e := expr{x: leaf("nil"), typ: TNil{}}
		switch {
		case n.Arguments != nil && len(n.Arguments.Arguments) > 1: // `return row, col` (matrix's index) is [row, col] (decision 414)
			e = f.genExpr(&parser.ArrayNode{Location: n.Arguments.Location, Elements: n.Arguments.Arguments}, f.ret)
		case n.Arguments != nil:
			e = f.genExpr(n.Arguments.Arguments[0], f.ret)
		}
		if f.retTypes != nil {
			*f.retTypes = append(*f.retTypes, e.typ)
		}
		v := "nil"
		switch {
		case f.ret != nil && !isVoid(f.ret):
			v = f.newTmp() // typed, so an untyped constant (`return false`) is boxed as the method's Boolean, not Go's bool
			f.varDecl(v, f.c.goType(f.ret), f.coerceSite("ret", n, e, f.ret))
		case n.Arguments != nil:
			f.emitExprStmt(n, e)
		}
		f.exprStmt(goCall("panic", "", goCall("rbReturnOf", "", goExpr(f.retTok), goExpr(v))))
		return
	}
	if f.closures > 0 && f.lenient() { // gem code (decision 172): fails only if it runs
		f.exprStmt(goCall("panic", "", goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit(fmt.Sprintf("rugaroo: non-local return from a block at %s:%d (decision 4)", f.f.Name, f.f.line(n.Location.StartOffset))))))))
		return
	}
	if f.closures > 0 {
		f.errorf(n, "non-local return from a block is not supported (docs/design.md decision 4)")
	}
	var e expr
	hasVal := false
	if n.Arguments != nil {
		val := n.Arguments.Arguments[0]
		if len(n.Arguments.Arguments) > 1 { // `return a, b` returns [a, b]
			val = &parser.ArrayNode{Location: n.Arguments.Location, Elements: n.Arguments.Arguments}
		}
		e = f.genExpr(val, f.ret)
		hasVal = true
	}
	if f.retTypes != nil && f.closures == 0 {
		t := e.typ
		if hasVal && len(n.Arguments.Arguments) == 1 {
			t = f.emptyRet(n.Arguments.Arguments[0], t)
		}
		*f.retTypes = append(*f.retTypes, t)
	}
	if f.iterator || isVoid(f.ret) || f.ret == nil {
		if hasVal {
			f.emitExprStmt(n.Arguments.Arguments[0], e)
		}
		f.emitReturn()
		return
	}
	if !hasVal {
		e = expr{x: leaf("nil"), typ: TNil{}}
	}
	if f.begins > 0 {
		f.assignTo(goExpr(f.retVar), f.coerceSite("ret", n, e, f.ret))
		f.leaveWrapper(jumpReturn)
		return
	}
	f.returnStmt(f.coerceSite("ret", n, e, f.ret))
}

// rewrite returns n's desugared form, building it once so every pass (probe and emit) sees the same nodes.
func (c *Compiler) rewrite(n parser.Node, build func() parser.Node) parser.Node {
	if r := c.rewrites[n]; r != nil {
		return r
	}
	if c.rewrites == nil {
		c.rewrites = map[parser.Node]parser.Node{}
	}
	c.rewrites[n] = build()
	return c.rewrites[n]
}

// capture runs gen and returns the statements it emitted instead of
// emitting them, for code that must run conditionally.
func (f *fctx) capture(gen func()) *stmtList {
	saved, l := f.buf, &stmtList{}
	f.buf = l
	defer func() { f.buf = saved }()
	gen()
	f.balanced()
	return l
}

// symbolBlock desugars `&:name` to `{ |x_| x_.name }`, with a parameter for each of the count values the block is given.
func symbolBlock(ba *parser.BlockArgumentNode, name string, count int) *parser.BlockNode {
	loc := ba.Location
	call := &parser.CallNode{Location: loc, Receiver: &parser.LocalVariableReadNode{Location: loc, Name: "x_"}, Name: name}
	locals := []string{"x_"}
	ps := []parser.Node{&parser.RequiredParameterNode{Location: loc, Name: "x_"}}
	var args []parser.Node // the other values are the call's arguments: `each_with_index(&:center)` is x.center(i)
	for i := 1; i < count; i++ {
		y := "y" + strconv.Itoa(i) + "_"
		locals = append(locals, y)
		ps = append(ps, &parser.RequiredParameterNode{Location: loc, Name: y})
		args = append(args, &parser.LocalVariableReadNode{Location: loc, Name: y})
	}
	if len(args) > 0 {
		call.Arguments = &parser.ArgumentsNode{Location: loc, Arguments: args}
	}
	return &parser.BlockNode{
		Location:   loc,
		Locals:     locals,
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Requireds: ps}},
		Body:       &parser.StatementsNode{Location: loc, Body: []parser.Node{call}},
	}
}

// genCallStmt is a call in statement position: an iterator with a block
// (literal, `&:name` or `&proc`) becomes a loop.
func (f *fctx) genCallStmt(n *parser.CallNode, t tail) {
	n = f.eachBang(n)
	if t.kind == tailNone {
		n = f.encEachChar(n)
	}
	defer f.orderOperands(n)()
	if f.c.dmStores[n] && f.c.smSites[n] != nil { // before a form reads its block or `singleton_class`, no value here (decision 626)
		n = f.c.smSites[n]
	}
	if ba, ok := n.Block.(*parser.BlockArgumentNode); ok && !f.isBlockParam(ba.Expression) {
		c := *n
		outer := f.buf
		f.buf = &stmtList{} // what `&make` runs first, dropped when n is no iterator: genCall then converts it itself
		if sym, ok := ba.Expression.(*parser.SymbolNode); ok {
			c.Block = symbolBlock(ba, sym.Unescaped.Value, f.blockArity(n)) // `workers.each(&:join)`
		} else if mb := f.methodRefBlock(ba, f.blockArity(n)); mb != nil {
			c.Block = mb // `xs.each(&method(:show))`
		} else if pb := f.procBlock(n, ba, f.blockArity(n)); pb != nil {
			c.Block = pb // `xs.each(&printer)`
		}
		isIter := c.Block != n.Block && f.genIterCall(&c, t)
		if isIter {
			outer.insert(outer.Len(), f.buf)
		}
		f.buf = outer
		if isIter {
			return
		}
	}
	if n.Block != nil {
		ba, forwards := n.Block.(*parser.BlockArgumentNode)
		if _, ok := n.Block.(*parser.BlockNode); ok || (forwards && f.isBlockParam(ba.Expression)) {
			if f.genIterCall(n, t) {
				return
			}
		}
	}
	savedStmt := f.stmtCall
	f.stmtCall = n
	savedUnread := f.unread
	if f.unreadTail(t) {
		f.unread = n
	}
	defer func() { f.stmtCall, f.unread = savedStmt, savedUnread }()
	var e expr
	if t.kind == tailNone || t.kind == tailReturn && t.typ != nil && isVoid(t.typ) {
		saved := f.unreadCall
		f.unreadCall = n
		defer func() { f.unreadCall = saved }()
		e = f.genCall(n, t.typ) // value unused: a setter needs no temp for it
	} else {
		e = f.genExpr(n, t.want())
	}
	f.applyTail(n, e, t)
}

// cannotRespond reports `x.respond_to?(:m)` that is false for x's static class: a @go_type or a class no subclass
// extends, without m or method_missing (decision 167: the branch it guards cannot run).
func (f *fctx) cannotRespond(pred parser.Node) bool {
	call, ok := pred.(*parser.CallNode)
	if !ok || call.Name != "respond_to?" || call.Receiver == nil || len(callArgs(call)) != 1 {
		return false
	}
	sym, ok := callArgs(call)[0].(*parser.SymbolNode)
	if !ok {
		return false
	}
	var recv expr
	if f.probeErr(func() { recv = f.genExpr(call.Receiver, nil) }) != nil {
		return false
	}
	rc, ok := recv.typ.(TClass)
	if !ok || rc.C.universal || rc.C.IsModule || rc.C.metaOf != nil || len(rc.C.Subclasses) > 0 && rc.C.GoType == "" {
		return false
	}
	return rc.C.lookup(sym.Unescaped.Value) == nil && !f.c.respondsBeyond(rc.C, sym.Unescaped.Value, false, f.lenient()) && rc.C.lookup("method_missing") == nil && rc.C.lookup("respond_to_missing?") == nil
}

// unwindsReturn: a gem method (decision 172) with a `return` inside a block that is a Go closure: the return panics
// rbReturn with this call's token, and the method recovers it as its result (decision 247). An iterator recovers in
// its range function instead (emitBody).
func (c *Compiler) unwindsReturn(m *Method) bool {
	return !m.Iterator && (m.closureRet || c.pruneGems && m.Node != nil && c.gemFile(m.File) && blockReturns(m.Node.Body, false))
}

// userBlockReturn: a user method, or a gem's iterator, whose own token unwindsReturn does not foresee (decisions 541, 637).
func (f *fctx) userBlockReturn() bool {
	return f.m != nil && f.m.Node != nil && (f.m.Iterator || !f.lenient()) && f.m.File != nil && !f.m.File.isPrelude()
}

// asyncBlocks run their block on another goroutine, where no recover of the method's call can take its `return`.
var asyncBlocks = map[string]bool{"Thread.new": true, "Thread.start": true, "Thread.fork": true, "Fiber.new": true, "Ractor.new": true}

// asyncBlockCall is the enclosing call, inside the method or lambda, whose block runs on another goroutine.
func (f *fctx) asyncBlockCall() *Method {
	for _, b := range f.blockCalls {
		if b.depth > f.lambdaClosure && b.depth <= f.closures && b.callee.Owner != nil && b.callee.Owner.metaOf != nil &&
			asyncBlocks[b.callee.Owner.metaOf.RubyName+"."+b.callee.Name] {
			return b.callee
		}
	}
	return nil
}

// ownLastMatch gives a block another goroutine runs its own $~, starting nil, as MRI's is thread- and fiber-local (decision 589); the caller restores f.lastMatch.
func (f *fctx) ownLastMatch() {
	if f.lastMatch == "" || !f.asyncBlockHere() {
		return
	}
	f.lastMatch = "rbLM" + f.newTmp()
	f.varDecl(f.lastMatch, f.c.goType(TOpt{Elem: f.cls("MatchData")}), nil)
	f.discardStmt(goExpr(f.lastMatch))
}

// asyncBlockHere: the innermost literal block being generated is the one an asyncBlocks call runs on another goroutine.
func (f *fctx) asyncBlockHere() bool {
	if len(f.blockCalls) == 0 {
		return false
	}
	b := f.blockCalls[len(f.blockCalls)-1]
	return b.depth == f.closures && b.callee.Owner != nil && b.callee.Owner.metaOf != nil && asyncBlocks[b.callee.Owner.metaOf.RubyName+"."+b.callee.Name]
}

// unwindRetry: the token's header and prologue precede the body that discovers it needs them (decision 541).
func (c *Compiler) unwindRetry(m *Method, emit func()) {
	before := m.closureRet
	saved := c.out
	c.out = strings.Builder{}
	emit()
	if !before && m.closureRet {
		c.out = saved
		emit()
		return
	}
	body := c.out.String()
	c.out = saved
	c.out.WriteString(body)
}

// blockReturns reports a `return` inside a block of n (inBlock: n is one), not in a lambda's or a nested def.
func blockReturns(n parser.Node, inBlock bool) bool {
	switch x := n.(type) {
	case nil:
		return false
	case *parser.ReturnNode:
		if inBlock {
			return true
		}
	case *parser.DefNode, *parser.LambdaNode, *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
		return false
	case *parser.CallNode:
		var args parser.Node
		if x.Arguments != nil { // a nil *ArgumentsNode is a non-nil Node
			args = x.Arguments
		}
		if x.Receiver == nil && x.Name == "lambda" { // `lambda do return end` returns from the lambda
			return blockReturns(args, inBlock)
		}
		if b, ok := x.Block.(*parser.BlockNode); ok {
			return blockReturns(x.Receiver, inBlock) || blockReturns(args, inBlock) || b.Body != nil && blockReturns(b.Body, true)
		}
	}
	for _, ch := range n.CompactChildNodes() {
		if blockReturns(ch, inBlock) {
			return true
		}
	}
	return false
}

// returnUnwind opens a method whose blocks return from it (decision 247): its call's token, and the recover that
// takes a block's rbReturn as the method's result.
func (f *fctx) returnUnwind(m *Method, namedRet bool) {
	f.retTok = "rbRetTok_"
	f.indent = 1
	f.define(ast.NewIdent("rbRetTok_"), goCall("new", "", ast.NewIdent("byte")))
	switch gt := f.c.goType(m.Ret); {
	case !namedRet:
		f.emitStmt(&ast.DeferStmt{Call: goCall("rbReturnRecover", "", ast.NewIdent("rbRetTok_"), leaf("nil"))})
	case gt == "any":
		f.emitStmt(&ast.DeferStmt{Call: goCall("rbReturnRecover", "", ast.NewIdent("rbRetTok_"), &ast.FuncLit{Type: funcLit("(v any)").Type, Body: &ast.BlockStmt{List: []ast.Stmt{&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("ret_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{ast.NewIdent("v")}}}}})})
	default:
		f.emitStmt(&ast.DeferStmt{Call: goCall("rbReturnRecover", "", ast.NewIdent("rbRetTok_"), funcLit("(v any)"))})
		f.emitStmtIn("\t", &ast.IfStmt{Init: nil, Cond: &ast.BinaryExpr{X: ast.NewIdent("v"), Op: token.NEQ, Y: leaf("nil")}, Body: &ast.BlockStmt{}}) // a nil-valued result stays ret_'s zero value
		f.emitStmtIn("\t\t", &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("ret_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: ast.NewIdent("v"), Type: goExpr(gt)}}})
		f.closeBlock()
		f.closeBlock()
	}
}

// noopStmt is a boot-recorded define_method statement whose value nothing reads (decision 198), or a parameter's default
// that optionalGiven settled: it emits nothing more, not even a //line a closing brace would follow (the whitespace linter's
// trailing newline).
func (f *fctx) noopStmt(n parser.Node, t tail) bool {
	if c, ok := n.(*parser.CallNode); ok && f.memoOfMissing(c) {
		f.emptyTail(n, t)
		return true
	}
	if f.optionalGiven(n) {
		return true
	}
	call, ok := n.(*parser.CallNode)
	return ok && f.c.dmSites[call] && f.c.smSites[call] == nil && (t.kind == tailNone || isVoid(t.typ)) // an object's singleton method still records (decision 324)
}

// genLogicJump compiles a statement `x and return v` as `return v if x` (`or`: unless; kramdown's table parser,
// decision 334). A void x's value is lost (`a, b = c, d` as a method's last statement), so that stays unsupported.
func (f *fctx) genLogicJump(n parser.Node, t tail) bool {
	l, r, isOr, ok := jumpLogic(n)
	if !ok || isVoid(f.probeType(l, nil)) {
		return false
	}
	f.lineOf(n)
	f.genIf(n, l, &parser.StatementsNode{Location: r.GetLocation(), Body: []parser.Node{r}}, nil, isOr, t)
	return true
}

// jumpLogic splits a statement `l and j` / `l or j` whose right side j leaves the method or loop (return, break,
// next): its condition, its jump, and whether the jump is taken when l is falsy.
func jumpLogic(n parser.Node) (l, j parser.Node, isOr, ok bool) {
	switch n := n.(type) {
	case *parser.AndNode:
		l, j = n.Left, n.Right
	case *parser.OrNode:
		l, j, isOr = n.Left, n.Right, true
	default:
		return nil, nil, false, false
	}
	switch l.(type) {
	case *parser.LocalVariableWriteNode, *parser.InstanceVariableWriteNode: // `x = v or return`: x would also need narrowing after it
		return nil, nil, false, false
	}
	switch j.(type) {
	case *parser.ReturnNode, *parser.BreakNode, *parser.NextNode:
		return l, j, isOr, true
	}
	return nil, nil, false, false
}
