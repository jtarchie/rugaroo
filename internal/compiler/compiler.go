// Package compiler turns typed Ruby (rbs-inline) into Go.
package compiler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/build/constraint"
	goparser "go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
	"github.com/rugaroo-ruby/rugaroo/internal/boot"
	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
	"github.com/tetratelabs/wazero"
)

// Compiler holds the whole program: the prelude and the user files, one closed world.
type Compiler struct {
	orderGraph *callGraph // what each def assigns and calls, for operands' order (evalorder.go)
	// grouped state; fields are promoted, so c.name still works
	accessorAny classMemo[string, bool] // anyClassHasAccessor's
	blockKept   classMemo[string, bool] // anyBlockKept's
	ownStr      map[*File]*ownStrs      // ownStrsOf's
	userFreezes lazyBool                // keepsFrozen's: a user's file names freeze or freezes its literals
	disk        *disk                   // every look at the file system, recorded for the caches' manifest (decisions 430, 633)
	dynState
	memoState
	bootFacts
	marshalState
	instState
	pathCache
	tableState
	refineState
	windowState

	genCount, genLimit    *int                        // test hook (decision 240): genExpr calls, and the count after which they fail the compile
	erbSnippets           map[*parser.CallNode]*File  // compiled ERB templates by their result call (decision 111)
	rewrites              map[parser.Node]parser.Node // desugared nodes, built once so every pass sees one tree
	loopInner             map[*parser.CallNode]bool   // the loop calls loopRescue wrapped, not wrapped again
	sureTake              map[*parser.CallNode]bool   // shift/pop an emptiness guard proves non-nil (decision 391)
	erbCounter            int
	erbEnd                map[*File]int     // where a file's next template's offsets start
	erbHosts              map[*File]*File   // the source file of each compiled template
	labels                map[string]string // Go function (its table key) → Ruby backtrace label, for every function emitted (decision 106)
	classes               map[string]*Class
	classList             []*Class
	topDefs               map[string]*Method
	programNames          map[string]bool // programDefines: method names a program class or module defines
	consts                map[string]*Const
	topConstNames         []string        // constants declared at top level: Object's table
	ivarsDiscovered       bool            // discoverIvars has run: a gem body that fails now is poisoned for good (decision 220)
	keepNames             []string        // method names the gem pruner keeps though no call names them (decision 230)
	heldGo                map[string]bool // Go types of core classes the program subclasses, once linked (markHeldGo)
	anyTested             map[string]bool // generic core classes the program's own code tests a value against (testsAny)
	modIsA                map[*Class]bool // modules an untyped value's is_a? tests at run time (decision 228)
	symLits               map[string]bool // symbol literals in gem and user files (symbolLiterals)
	warned                map[string]bool
	dataVar               bool                         // rbDATA is declared
	beginStmts            map[*File][]parser.Node      // BEGIN { } bodies, run first in their file
	regexpVars            map[string]string            // literal → its variable, to share one per pattern
	fiddleAliases         map[*Class]map[string]string // Fiddle::Importer typealiases read so far, per module (decision 326)
	ffiNamed              map[*Class]map[string]string // FFI::Library callbacks ("callback") and enums ("enum") read so far, per module
	ffiAliases            map[*Class]map[string]string // FFI::Library typedefs read so far, per module (decision 375)
	ffiLayouts            map[string]*ffiLayout        // FFI::Struct subclasses' literal layouts, by Ruby name (decision 426)
	ffiStubs              []string                     // C stubs for by-value struct signatures under --cgo (decision 426)
	ffiStubTypes          []string                     // their struct typedefs
	fiddleSlots           map[*Class]int               // extern/bind methods synthesized so far, per module: each one's __fiddle_func_at slot (decision 329)
	aliasNews             []aliasNewReq                // `alias_method :[], :new` on a synthesized new, made in link (decision 253)
	needRequireTable      bool                         // a require of a computed name: rbRequireComputed checks it against the compiled files (decision 246)
	programFile           *File                        // the file $0 names: the main file, or a traced compile's -main (decisions 241, 288)
	constList             []*Const
	openCvars             map[string]*Const // openClassVars, once asked
	globals               map[string]*Const // a program's own $globals, by name (decision 361)
	hooks                 []classHook       // main.rb's inherited/included/extended sites
	topDefList            []*Method
	verbatim              []verbatim
	mainStmts             []parser.Node
	classStmts            []*classStmt                      // class/module body statements that run at load time (decision 166)
	classBodyLits         []classBodyLit                    // unannotated class-body `@x = 1`s, declared after discovery if still untyped (decision 383)
	bodyGroup             *classStmt                        // collecting a class body with locals: its statements, as one unit (decision 170)
	mainFile              *File                             // the first user file: $0, and the generated header
	userFiles             []*File                           // in load order
	binNote               binNote                           // what this compile's calls say of binary Strings (#150)
	binNodes              map[strKey]encMark                // options.binMarked: the encodings of expressions' Strings
	encAsks               *encAsks                          // out of binFlow, and options.encAsksIn
	encPlan               encPlan                           // out: the method copies binFlow chose; in: those to make
	encTab                *encTable                         // the prelude's encodings, once asked for
	strMut                *strMutable                       // the mutable Strings this compile's alias analysis chose, or nil (decision 543)
	strCheck              *strCheckState                    // RUGAROO_STRBUF_CHECK: what the emitting pass did with them
	strLitBufs            map[strKey]string                 // a frozen literal built as a *StrBuf: its package variable
	strUses               map[*Method]map[string]strVerdict // the walk's answer per library method and parameter (decision 543, §3.2)
	strByName             map[string][]*Method              // every method by name, for the overrides of a walked callee
	strIvarErr            *compileError                     // the first mutable String stored in an ivar, raised after discoverIvars
	strReached            []string                          // RUGAROO_STRBUF_REPORT: the library callees a mutable String reached
	strGem                map[pendingKey]bool               // options.strGem
	strCopy               []strKey                          // options.strCopy
	strToS                map[strKey]bool                   // keepToS: to_s calls whose value the program keeps, answered untyped
	strSites              map[strKey]bool                   // options.strSites
	strLoose              []strKey                          // options.strLoose
	topIvars              *topIvars                         // the top-level defs moved to the object that holds main's ivars (decision 667)
	topWhy                string                            // why one could not move, for its error
	strLooseOn            bool                              // options.strLoose has some
	strSoft               int                               // options.strSoft
	strSeen               *[]strKey                         // options.strSeen
	strEdits              []strKey                          // receivers held untyped that the program's own code edits as a String
	strCollecting         bool                              // options.strCollecting
	sharedStrs            lazyBool                          // hasSharedStrs
	strDoomed             *compileError                     // the first refused append a collecting compile noted: what it reports, whatever follows
	strDynLate            []compileError                    // code D refusals an eager pass deferred to its pruned output (strDynLateBody)
	loadCode              map[*File]*stmtList               // a required file's top level, generated, for the loadFile that splices it
	required              map[*File]bool                    // user files require_relative loaded: they run where required, not as a top level of their own
	stmtFile              map[parser.Node]*File
	selfTyped             map[*Class]bool // a module whose constraint names Self (decision 208)
	files                 []*File
	preludeFS             fs.FS
	parser                *parser.Parser
	loaded                map[string]bool            // prelude names, and user files' real paths
	parsed                map[string]*File           // user files by real path, parsed by scanRequires before the prelude loads
	resolvingAliases      []string                   // sig `type` aliases being resolved, innermost last: a recursive one is untyped
	promote               bool                       // the flag or some file's comment is int_overflow promote: Bignum is loaded (decision 381)
	loadPath              []string                   // -I directories (decision 131)
	gemDirs               []string                   // installed gems' lib dirs, searched after loadPath: their files are gem code (decision 173)
	sigs                  map[string]*rbs.ClassDecl  // .rbs signatures by qualified class name (decision 160)
	oracle                map[string]*rbs.ClassDecl  // RUGAROO_SIG_ORACLE: the gems' signatures, set aside
	gemSigs               fs.FS                      // vendored gem `.rbs` signatures (decision 160), or nil
	autoloaded            map[string]bool            // boot-resolved autoload files: loaded where their autoload registers (decision 175)
	lazyAutoloads         map[string]bool            // autoload files boot registered and never loaded (decision 444)
	droppedLazy           map[string]bool            // of those, the ones that did not compile (options.droppedLazy)
	flagTwin              bool                       // emitting a top-level def's returned-flag twin (decision 541)
	flagTwins             []*Method                  // the defs whose twins calls asked for, in order
	flagTwinSeen          map[*Method]bool           // flagTwins as a set
	pruneGems             bool                       // a gem program: unreached gem methods are dropped (decision 169)
	usedBundled           bool                       // a bundled gem's lib joined the gem dirs (decision 427)
	gemNilIvars           []gemNilIvar               // gem ivars discovery saw only nil assigned to (decision 169)
	inBlockScan           int                        // scanAnon is inside a block or def body: a class statement there is hoisted (decision 451)
	inDefScan             int                        // scanAnon is inside a def body, where self is an instance (decision 459)
	hoisted               map[parser.Node]bool       // those class and module statements: each compiles to nil where it stands
	untypedIvars          map[ivarKey]*pendingIvar   // gem ivars discovery saw only untyped values assigned to, so far (decision 392)
	strCacheIvars         map[*Class]map[string]bool // per class, the String ivars its methods index (strCached, decision 454)
	uncalledWriters       map[*Method]ivarKey        // attr writers no call types, by the ivar they write (decision 445)
	writerReach           map[string]bool            // writerReachable's memo
	nilIvars              map[ivarKey]bool           // class#@ivar assigned nil where no type was known: a subclass's assignment types it (decision 182)
	autoloads             map[string]bool            // `autoload :X` constants by qualified name: defined? answers for them (decision 167)
	pendingAutoloads      []pendingAutoload          // gem autoloads whose path is computed: placed by the constant's file once every file is collected (decision 175)
	out                   strings.Builder
	gout                  *goOut              // emitProgram's units, parsed (decision 587)
	nodes                 []*nodeUnit         // declarations c.out holds as markers until flushGo
	types                 map[string]ast.Expr // typeNode's parse per type text, nil where it does not parse as one
	nodeOut               bool                // emitProgram: decl and funcDecl hand goOut nodes, not text
	codegen               *codegenCheck       // RUGAROO_CODEGEN_CHECK, nil without it
	quietTypes            bool                // goType without noting what the program needs: the check must not change the output
	convs                 map[string]bool     // conversion sites emitted during a refineIvars dry run
	Warnings              []string
	methodRequiresRuntime bool                                    // traced mode (-main): a require in a method resolves at run time, not at compile time (decisions 197, 288)
	prepends              []pendingPrepend                        // prepends in load order, applied at link (decision 199)
	badClasses            map[*Class]compileError                 // gem classes that cannot compile, an error where reachable code names them
	goFuncs               map[string]goFunc                       // each gem method's Go func name -> its key and name (decision 303)
	kept                  []string                                // RUGAROO_KEEP_GOING: collect errors recorded instead of stopping
	anonDepth             int                                     // collecting an anonymous class body, whose errors scanAnon defers
	constChain            []string                                // constants whose types are being inferred, for a cycle's message
	classIDs              map[*Class]int                          // index in classList: the class's ID in the generated tables
	specClasses           int                                     // describes declared, for their classes' Go names
	specAt                int                                     // where the outermost loop being unrolled into describes and examples starts, -1 outside one
	specLoops             map[parser.Node]int                     // the statements unrolled from a loop, with its start
	specHolders           int                                     // the hidden modules of describe locals so far (#162)
	anonClasses           map[*parser.CallNode]*Class             // each literal's class
	packed                map[*parser.YieldNode]*parser.YieldNode // packedYield's
	packsYields           bool                                    // some each packs its yields (enumpack.go)
	spreadBlocks          map[parser.Node]parser.Node             // spreadBlock's
	blockAskers           map[*parser.DefNode]bool                // asksOwnBlock's
	yieldedValues         map[parser.Node]bool                    // yielderArgs' Arrays
	pendingVis            []pendingVisibility                     // `private :x` of a method not defined above it
	inheritedAliases      []pendingAlias                          // aliases of an ancestor's method, copied once supers resolve
	runSites              map[*parser.CallNode]*runSite           // Class.new calls whose superclass is known when they run (decision 616)
	unnamedAnon           map[*parser.CallNode]bool               // Class.new literals no constant names: they run inherited where evaluated
	anonRun               *[]parser.Node                          // collecting a Class.new block inside a method: its statements that run per evaluation (decision 259)
	ivarInitFirst         map[ivarKey]bool                        // owner#@x an initialize assigned, before any read of it, a value not known yet: its T? is not evidence of nil (decision 629)
	ivarReadFirst         map[ivarKey]bool                        // owner#@x read before any assignment typed it, in discovery: declared T?
	initWrites            map[*Class]*initWrites                  // what each class's construction settles before other methods run (decision 394)
	interpOnly            map[pendingKey]bool                     // a gem parameter its body only interpolates: any value does (decision 330)
	gemByName             map[string][]*Method                    // gem methods by name, for a dynamic call's uses (decision 331)
	gemParams             map[pendingKey]bool                     // a gem method's parameters: every caller's disagreeing uses widen them (decision 331)
	ivarBitsMarked        bool                                    // markIvarBits ran: an unmarked defined?(@x) is a bug, not discovery
	privateConsts         map[string]bool                         // private_constant's full names: no `M::X` path reaches them
	anonErrors            map[*parser.CallNode]compileError       // a literal whose body did not collect: raised where it is generated
	specUses              []specUse                               // Minitest::Spec DSL calls, checked after link
	fiddleTwins           map[*parser.DefNode]fiddleTwin          // an extern's typed twin, by the extern's def (decision 442)

	// parameter types from use (decision 146)
	infer     *inference
	round     bool      // the solving pass: pending parameters are untyped until the type graph types them (decision 504)
	inferDone bool      // the solve ran: a parameter still untyped is an error
	noPrune   bool      // formatGo keeps every declaration
	cPreamble string    // the C above `import "C"` under --cgo (decision 426)
	env       envConfig // the RUGAROO_* environment, read when this compile started
}

// dynState: dispatchers, wrappers and forwarders for calls on untyped values (dynamic*.go, dispatch.go).
type dynState struct {
	dynNames      []string        // method names called on untyped values
	dynByUser     map[string]bool // those of them the program's own files call, not a gem's or the prelude's
	blocklessTwin map[string]bool // gem method names with a synthesized `__name_enum` (decision 418)
	usesLineNo    bool            // the program reads $. (decision 425)
	methodsNamed  bool            // a gem's `x.method(name)` with a computed name (emitMethodInfoNamed, decision 665)
	dynArities    map[string]bool // names an untyped `x.method(:name).arity` asks for (emitDynArities, decision 664)
	aliasKeys     map[string]bool // names a dynamic method(:name) keys by def, for aliases (emitAliasKeys, decision 418)
	dynSeen       map[string]bool
	sends         map[string]sendSpec // rbSend_ dispatchers calls named (dispatch.go)
	sendOut       map[string]bool     // dispatchers emitted
	dynAll        bool                // a computed send/respond_to?: every method may be named
	dynAllStrict  bool                // ... from user code: prelude-only names too (gem code narrows, decision 235)
	respondNames  []string            // names asked about with respond_to? at run time
	respondSeen   map[string]bool
	markers       map[string]bool            // rbHas<marker> helpers emitted
	classOf       bool                       // `.class` on a value only known at run time: emit rbClassOf
	dynGo         map[string]string          // Go name → the Ruby name its dispatchers serve
	dynWrapped    map[*Class][]dynWrapped    // wrappers emitted, per class, for _Call
	sendOn        map[string][]*Class        // per Go suffix, the struct classes a computed send/respond_to? on a receiver of known class may hold (decision 316)
	blockAnswers  map[string]bool            // blockAnswerers' memo (decision 624)
	ampDefs       map[string]bool            // user defs that forward a named &block to a callee using its value (decision 595)
	dynBlockNames map[string]bool            // names a gem calls with a block on an untyped receiver: their block-taking methods get Dyn wrappers (decision 243)
	dynBlockAll   bool                       // a gem sends a block to a computed name: every block-taking method gets a block wrapper (decision 243)
	dynEvery      bool                       // emit every noted dispatcher and forwarder up front: computed send is reachable, or a lazy pass came up short
	respondEvery  bool                       // emit every noted rbResponds up front: a computed respond_to? on an untyped value is reachable (decision 319); dispatchers stay lazy
	dynLazy       map[string]bool            // names noted before any dispatcher went out: emitted only when reached (emitDynamic)
	dynOut        map[string]bool            // dispatchers emitted
	dynGen        map[*Class][]dynGenCase    // a generic class's wrappers of this emitDynamic batch, emitted as one switch (decision 209)
	anyViewElems  map[string]map[string]bool // per class of anyViewClasses, the Go element types the program's values have
	anyViewOut    map[*Class]bool            // classes whose _AnyView is out
	anyTwinOut    map[string]bool            // names asked of emitAnyTwin, true when it is out
	anyViewTVar   bool                       // the program's own generic code makes a Range of its type parameter
	dynGenRound   int                        // batches whose generic wrappers are out: names the next _DynGen method
	respondOut    map[string]bool            // respond_to? checks emitted
	fwdOut        map[*Class]bool            // forwarders emitted
	callable      map[string]bool            // what the _Call tables switch over, once kept code asks for _Call (callableNames)
	dynEach       bool                       // a gem file calls each with a block on an untyped receiver: emit rbEachAny (decision 176)
	dynEachV      bool                       // ... forwarding a block whose value each reads: emit rbEachAnyV (decision 418)

	sendIn         map[string][]string       // per hash suffix, the names a computed send on an untyped receiver may hold (decision 509)
	sendNames      *sendNames                // the name sets, solved once per type-graph solve (sendNameSites)
	methodNameSet  map[string]bool           // allMethodNames(false), for definesMethod
	callRecv       map[*parser.CallNode]Type // the settled graph's receiver type at each call it walked
	recvKey        map[string]Type           // callRecv by callKey (decision 583)
	respondFwd     bool                      // a respond_to_missing? passes its name on: rbResponds_byName over the names forwardNames lists
	sendFwd        sendForward               // a method_missing passes its name on: rbSendFwd over the names the program calls
	respondFwdOpen bool                      // a typed respond_to? with an unbounded name reaches a respond_to_missing?: the forwarder needs every name
}

// classMemo keeps answers that hold until a class is added: classList only grows (a metaclass is made on demand, metaclass.go).
type classMemo[K comparable, V any] struct {
	answers map[K]V
	classes int
}

func (m *classMemo[K, V]) get(c *Compiler, k K, ask func() V) V {
	if m.answers == nil || len(c.classList) != m.classes {
		m.answers, m.classes = map[K]V{}, len(c.classList)
	}
	v, ok := m.answers[k]
	if !ok {
		v = ask()
		m.answers[k] = v
	}
	return v
}

// lazyBool is a question about the program, asked once.
type lazyBool struct{ asked, yes bool }

func (l *lazyBool) get(ask func() bool) bool {
	if !l.asked {
		l.asked = true // before asking: a question that comes back to itself reads no
		l.yes = ask()
	}
	return l.yes
}

// memoState: memos and re-entrancy flags of the analysis helpers.
type memoState struct {
	universalNames      map[string]bool                    // memo of universalHas
	dispatchMemo        map[*Method]bool                   // memo of dispatchable
	sendArmsMemo        classMemo[sendKey, []*Class]       // sendArms'
	below               classMemo[*Class, map[*Class]bool] // classesBelow's
	rootMemo            classMemo[includerKey, *entry]     // includerRoot's
	privateInMemo       classMemo[string, []*Class]        // privateIn's
	protectedInMemo     classMemo[string, []*Class]        // protectedIn's
	baseOverrides       classMemo[mixedKey, bool]          // overriddenBelow's
	dataFreezeMemo      lazyBool                           // dataFreeze
	freezeNameMemo      lazyBool                           // namesFreeze
	freezableMemo       *freezable                         // freezables' answer
	wholePrelude        bool                               // compiling for prelude/go's stubs and TestPreludeWhole: every class carries what some program needs
	moduleHosts         map[*Class][]*Class                // runsOn, per module
	initCalled          lazyBool                           // callsInitialize
	freshMemo           map[*Method]map[int]bool           // freshWrites, per initialize
	recMemo             map[pendingKey]recShape            // paramShape's answers, this compile
	ivarNodes           map[parser.Node][]parser.Node      // eachIvarName's nodes by body, this compile
	srcCache            *fileCache                         // the compile's parsed source files, kept across its passes (decision 479)
	filesUsed           []fileKey                          // those this pass took or put
	blockWrites         map[blockWriteKey]bool             // blockWritesLocal's answers, this compile: a pure walk of a body, asked per call in it
	rebindCache         map[parser.Node]rebindResult       // rebindWrites per body, this compile (decision 507)
	discovering         bool                               // discoverIvars is walking the classes (unknownNow)
	pendingSigs         int                                // signatures rendered while their return was still being inferred: memos taken across one are provisional
	goCalledNames       map[string]bool                    // memo of goCalled
	renderingConstraint bool                               // constraintNamesSelf is rendering a module interface
	coerceOwned         lazyBool                           // ownCoerce
	coerceUser          lazyBool                           // userDefinesCoerce
	bareRaise           lazyBool                           // gemBareRaise
	readsCause          lazyBool                           // tracksErrinfo
	raisedHeld          lazyBool                           // holdsRaised
	throwsOpen          lazyBool                           // openThrows
}

// branchKey is where an if/unless/case starts: its line and the column on it (boot.BranchInfo's Loc and Col).
type branchKey struct {
	boot.Loc
	col int
}

// bootFacts: what the MRI boot run recorded about a gem program (decisions 198-204, 241, 301, 324).
type bootFacts struct {
	dmSites          map[*parser.CallNode]bool             // define_method calls boot recorded: no-ops at run time (decision 198)
	dmStores         map[*parser.CallNode]bool             // those of them that fill a cell with a value Ruby makes anew each run (decision 626)
	dmUnset          map[string]string                     // the methods neverStored noted, by name, and what to say of each
	dmStoreSeq       int                                   // storeUnstable's methods, numbered
	unstableConsts   map[boot.Loc]bool                     // const_set calls of such a value
	dmDefined        map[*parser.CallNode]bool             // the define_method calls boot's methods became defs from
	valueCalls       map[string]int                        // names of calls whose value is used, 2 with a block (callValueUsed)
	slotReads        map[string]int                        // overrideRead's calls
	inherited        map[*Class][]*Class                   // inheritors' answers
	inheritedAt      int                                   // classList's length when inherited was filled
	heldAsBase       map[*Class]bool                       // the core subclasses a value of became its core value (heldasbase.go)
	baseCalls        []baseCall                            // calls on a core class a subclass overrides
	nameReads        map[string]bool                       // nameRead's names
	voidMaybe        map[pendingKey][]*Method              // the void methods decideVoids asks the graph about (decision 630)
	readResults      map[string]int                        // resultRead's calls, over every file but the prelude
	bootState        []boot.ClassStateInfo                 // every class-level ivar boot left
	dmCells          map[int]string                        // the constant each variable define_method blocks share became (decision 611)
	gemEvals         []boot.EvalInfo                       // a plain (not traced) compile's boot evals not collected yet (collectGemEvals, decision 603)
	macroLoads       []macroLoad                           // where each class a macro made has its class body run (decision 604)
	reboundProcs     map[parser.Node]bool                  // Proc literals that become a method's body (decision 603)
	reboundBlocks    map[parser.Node]bool                  // class-body blocks whose ivars are those of the object that runs them (decision 665)
	isaOwners        []*Class                              // isaClasses' answer
	inheritedMacros  map[*parser.DefNode]*inheritedMacro   // per `inherited` hook, the classes it builds for each subclass, or nil (decision 604)
	gemDepth         int                                   // how many gem files loadUserFile is inside
	smSites          map[*parser.CallNode]*parser.CallNode // a gem's run-time define_singleton_method: the call recording it (decision 324)
	bootBranches     map[branchKey]boot.BranchInfo         // each if/unless boot ran, by where it starts (decision 201)
	branchReads      map[string]string                     // options.branchReads
	bootConstClasses map[string]string                     // constant -> the class boot saw it name (decision 203)
	gemEvalFiles     []gemEvalFile                         // the string class_evals of gem files, with the module each ran on
	evalSites        map[boot.Loc]bool                     // where each string eval boot compiled is: a no-op (decision 204)
	evalUnits        map[boot.Loc][]evalUnit               // where an instance_eval boot ran that defined classes: each source and its parsed file, whose load-time statements run at the call (decision 324)
	runEvals         map[boot.Loc][]evalUnit               // where a run-time instance_eval the trace saw was called: each source, compiled to run there (decision 374)
	evalClasses      map[*Class]bool                       // classes a run-time string eval defines: constant lookups see them once it has run (decision 324)
	evalSources      map[boot.Loc][]boot.EvalInfo          // the class_evals boot ran at each site, for a source computed there
	blockEvalSites   map[*parser.CallNode]bool             // `klass.class_eval do ... end` boot ran: its block is that module's body (decision 204)
	bootDelegators   map[boot.Loc][]string                 // def_delegators' names boot saw, by call site (decision 204)
	bootAutoloads    []boot.AutoloadInfo                   // each autoload boot saw registered, and the file it loaded (bootedAutoload)
	bootLoadPath     []string                              // $LOAD_PATH as boot left it, nil without a boot (decision 301)
	booted           bool                                  // a boot snapshot ran: a gem autoload it did not resolve is never reached (decision 175)
	bootLoaded       map[string]bool                       // real paths of the files boot loaded
	bootOrder        []string                              // the same, in the order their loads finished
	mixinLoads       bool                                  // the Module.new literals being named belong to a mixin of a class body that runs at load (mixinOnce)
	computedRequires []computedSite                        // gem requires of a computed name (loadComputedRequires)
	nestedRequired   map[string]bool                       // real paths a gem file requires inside a block or method, compiled in (loadNestedRequires)
	bootStructs      map[string][]boot.StructProp          // each T::Struct's props boot saw (decision 241)
}

// marshalState: Marshal's generated cases (decision 137).
type marshalState struct {
	marshalSeen    map[string]Type // concrete container and tuple types of values, by Ruby type: Marshal's cases (decision 137)
	marshalGo      map[string]bool // their Go types with a case emitted
	marshalSkipped []string        // types left out of Marshal's cases as unreached: reaching one later recompiles eagerly
	marshalCode    []ast.Decl      // rbMDumpGen/rbMLoadGen, built before the tables and written when they go out
	marshalErr     *compileError   // a bad marshal_dump/marshal_load, raised once Marshal is reached
	marshalAt      int             // len(marshalSeen) then
	marshalOut     bool            // rbMDumpGen/rbMLoadGen emitted
	marshalLate    bool            // rbMDumpObjGen/rbMLoadObjGen emitted
}

// instState: generic class instances (decision 308).
type instState struct {
	insts       map[string]*Class // generic instances by instKey (decision 308)
	instReqs    *[]string         // instKeys to create before link: grows when a compile names a new one
	instAt      map[string]srcPos // where each instance was first named (checkBounds)
	instOpen    bool              // makeInstances is running: instOf may create
	instMissing bool              // this compile named an instance it lacks: its result is discarded for a restart
}

// pathCache: per-compile caches of path and pattern lookups.
type pathCache struct {
	gemDirsReal    []string                  // gemDirs with symlinks resolved, once (gemFile)
	realPaths      map[string]string         // realPath per path, for this compile (c.real)
	requireTargets map[string]string         // findRequire per required name, for this compile
	reCache        map[string]*regexp.Regexp // c.re's compiled patterns
	bodyScratch    []byte                    // dynWrapperBody renders each body here before copying it out
	wrapFctx       *fctx                     // dynWrapperBody's fctx, between bodies
	typeXs         map[string]ast.Expr       // goTypeX's nodes, by Go type text
}

// tableState: what emitTables reads (see tableInputs) and the tables' bookkeeping.
type refineState struct {
	refineIn, refineOut map[string]*refineRecord    // decision 433: the cache's records and this compile's
	inDryRun            bool                        // inside dryRunIvarUsers
	dryTry              bool                        // inside a refineIvars try (not its untyped baseline)
	baseFailed          map[*Method]bool            // gem methods that fail in refineIvars' untyped baseline: their failure vetoes nothing
	mixedPending        map[pendingKey]bool         // widenUserContainer's parameters (mixedRepair)
	widenPending        map[pendingKey]Type         // noteWidenPending's parameters (decision 444)
	aliasErrs           []compileError              // container copies a callee may write to or keep (decision 526): errors once the pass stands
	optStorePending     map[pendingKey]compileError // such copies only T? element stores made (decision 537): narrowed in the next solve, else the error
	optArgNil           map[pendingKey]bool         // parameters some call passes a container holding nil: never narrowed
	heldMemo            map[string]bool             // paramHeld's answers
	pendingMethods      map[pendingKey]*Method      // pendingMethod's index
	widenAt             map[pendingKey]string       // RUGAROO_TIMING: the call that widened each
	retStack            []*Method                   // the methods whose returns are being inferred, innermost last
	generic             map[pendingKey]bool         // decision 503's candidates (options.generic)
	typesFixed          bool                        // the pass stands: what formatGo still emits (dispatchers) may widen no parameter, as nothing runs again (decision 624)
	widenChain          bool                        // this pass runs again if it widens a parameter, so it may widen in place (decision 480)
	pendingParams       map[pendingKey]*Param       // each inferred parameter by its key, built on first use
	dynSites            map[string]why              // RUGAROO_UNTYPED_REPORT: each dynamic call's root, by its entry in Warnings (noteDynSite)
	ivarNotes           map[*Ivar]ivarNote          // RUGAROO_UNTYPED_REPORT: why each untyped ivar is (noteIvar)
	ivarDeclWhy         string                      // RUGAROO_UNTYPED_REPORT: the rule declaring ivars just now, for declareIvar's note
	refineDrops         map[*Ivar]Type              // RUGAROO_UNTYPED_REPORT: the element typing refineIvars tried for an open ivar and dropped
	localSeeds          map[*Method]localSeed       // decision 444
	nilDefer            *nilDeferral                // the nil sites the ivar typings refineIvars kept are checked at (decision 440)
	noNilDefer          bool                        // options.noNilDefer
	keptOpen            map[string]bool             // options.KeptOpen
	openTyped           map[string]Type             // the ivars openIvarType typed, by Class@name
	gemIvarEncs         map[string]string           // gemIvarEnc's answers by ivar name
	openTrying          map[*Ivar]Type              // those refineIvars is trying
	openUsed            *[]string                   // options.openUsed
	openVetoed          *[]string                   // options.openVetoed
	noFloatWiden        bool                        // options.NoFloatWiden
	floatWidened        *bool                       // options.floatWidened
	noSharedArrays      bool                        // options.NoSharedArrays
	sharedUsed          *bool                       // options.sharedUsed
	sharedLits          map[litKey]bool             // the mixed literals built as Arrays (decision 656)
	noIterArrays        bool                        // options.NoIterArrays
	pairRows            bool                        // options.PairRows
	pairLits            map[litKey]bool             // the literals of one element type it makes tuples (findPairLits)
	iterUsed            *bool                       // options.iterUsed
	blocksAny           bool                        // options.BlocksAny
	blocksAsked         *bool                       // options.blocksAsked
	iterLits            map[litKey]bool             // those built so because something loops over them (decision 656)
	sharedChanged       map[sharedPlace]bool        // the parameters whose Array, Hash or Set the program changes
	setMerged           map[sharedPlace]bool        // the ones it calls merge on, which changes a Set
	nilDeferUsed        *bool                       // options.nilDeferred: a typing kept by decision 440
}

type tableState struct {
	pkgVars             map[string]bool // package-level var declarations (regexp literals, rbDATA, once-guards), named by what they are; the pruner drops the unnamed
	strLits             map[string]bool // String literal texts: String#frozen? knows them by identity
	tablesOut           bool
	tablesAt            tableInputs           // tableInputs when the tables went out
	dynHitIDs           map[string]int        // RUGAROO_DYN_COUNT: a dynamic call site's counter, by "file:line name on type" (dynhits.go)
	dynHitKeys          []string              // the same, by id
	fastOps, fastOpsOut map[string]bool       // decision 535: the Integer fast-path helpers sites call ("< I"), and those written
	dynHitsOut          bool                  // the counters and their table are emitted (emitNext's last round)
	procBlocks          bool                  // a gem's proc or lambda literal takes `&blk` (decision 609)
	procsOut            bool                  // rbIsProc/rbDyn_procCall emitted, after every other table (emitProcTables)
	procsAt             int                   // len(keptProcs()) then
	strLitsOut          bool                  // rbStringLits emitted, after the proc tables
	strLitsAt           int                   // len(keptStrLits()) then
	optConv             map[string]bool       // class T?s bound to a method type parameter: rbOptClassFrom's cases (decision 295)
	coIncludedMemo      map[*Class][]*Class   // coIncluded's answer per module (decision 497)
	procTypes           map[string]bool       // Proc Go types rendered (*func(...)), probes and dry-runs too: rbIsProc lists those keptProcs finds in kept code (decision 431)
	procFuncs           map[string]TFunc      // the type each procTypes entry renders, for rbDyn_procCall
	procShapes          map[string]string     // per procTypes entry: its funcShape, once (keptProcs)
	keptView            keptCode              // the pruner's view of the kept program (emitNext sets it)
	procSplat           map[lambdaSrc]bool    // proc literals that split a lone Array argument of call across their parameters (decision 546)
	procKinds           map[string]procKind   // per Go type of a Proc: whether proc literals, lambdas or both make it
	procLits            map[lambdaSrc]procLit // each Proc literal by its source: a proc or a lambda, and its parameters
	procCurried         map[string]bool       // the procTypes entries a curried Proc has: a dynamic call passes several arguments on
	procMinArity        map[string]int        // per procTypes entry: the fewest arguments a gem lambda of that Go type takes (decision 416)
	argBoxes            map[string]bool       // T? boxes of generic type arguments, which generic code may hold
	// concrete T? Go types (*T) rendered anywhere, for rbUnbox; the value
	// says whether T is itself optional
	boxes     map[string]bool
	leafBoxes map[string]bool   // a leaf's C? rendered somewhere (decision 360): the box helpers' nil *C is nil
	unions    map[string]TUnion // rbUnion_<hash>: an untyped value checked into a union (decision 150), by Go name
	unionsOut map[string]bool   // those emitted: a body emitted after the tables can name a new one (emitNext)
}

type verbatim struct {
	srcPos
	code string
}

type compileError struct {
	pos     srcPos   // where; zero for an error with no location, or one whose text names it
	msg     string   // without the location
	untyped bool     // a parameter inference left untyped (decision 146): a failed round's own error explains it better
	proof   bool     // an in-place String edit the alias proof refused (decisions 382, 395, 405): no untyped retry may hide it
	copied  bool     // a container a callee may change would reach it as a copy (decision 526)
	nilVeto bool     // decision 20's T? where T is expected (decision 440)
	seed    strKey   // a proof error's receiver, which the mutable-String retry starts from (decision 543)
	drop    []strKey // the seeds whose alias class the mutable-String analysis refused: dropRefusedSeeds retries without them
}

// Error is `file:line: msg`, or msg alone when there is no position.
func (e compileError) Error() string {
	if e.pos.File == nil {
		return e.msg
	}
	return e.pos.String() + ": " + e.msg
}

// errorf aborts compilation. If n is non-nil the error is located at n's line in f.
func (c *Compiler) errorf(f *File, n parser.Node, format string, args ...any) {
	if n != nil && f != nil {
		c.errorAt(srcPos{f, f.shownLine(n.GetLocation().StartOffset)}, format, args...)
	}
	panic(compileError{msg: fmt.Sprintf(format, args...)})
}

func (c *Compiler) unsupported(f *File, n parser.Node) {
	if os.Getenv("RUGAROO_UNSUPPORTED_STACK") != "" {
		debug.PrintStack()
	}
	c.errorf(f, n, "unsupported syntax: %s", nodeType(n))
}

func nodeType(n parser.Node) string {
	return strings.TrimPrefix(fmt.Sprintf("%T", n), "*parser.")
}

// sharedParser is one Prism pool per process: instantiating the WASM module costs ~0.5s, more than the rest of a compile.
var sharedParser = sync.OnceValues(func() (*parser.Parser, error) {
	opts := []parser.ParserOption{parser.WithVersion(parser.SyntaxVersionLatest), parser.WithPoolSize(runtime.GOMAXPROCS(0))}
	if cfg := wazeroConfig(); cfg != nil {
		opts = append(opts, parser.WithRuntimeConfig(cfg))
	}
	return parser.NewParser(context.Background(), opts...)
})

// wazeroConfig carries a compilation cache under the user's cache directory, so AOT-compiling prism.wasm (~150 ms)
// happens once per wazero version and machine, not per process (#81 item 4). nil when no cache directory is usable,
// or RUGAROO_NO_WASM_CACHE is set; wazero validates the cache against its own version and the wasm's hash.
func wazeroConfig() wazero.RuntimeConfig {
	if loadEnv().NoWasmCache {
		return nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return nil
	}
	cache, err := wazero.NewCompilationCacheWithDir(filepath.Join(base, "rugaroo", "wazero"))
	if err != nil {
		return nil
	}
	return wazero.NewRuntimeConfig().WithCompilationCache(cache)
}

// Compile transpiles the prelude (prelude.rb in preludeFS, plus whatever it
// require_relatives) and the main source into one Go file.
func Compile(ctx context.Context, preludeFS fs.FS, mainName string, mainSrc []byte) ([]byte, error) {
	out, _, err := CompileWithWarnings(ctx, preludeFS, mainName, mainSrc)
	return out, err
}

// Source is one user file: its name as messages and //line show it, and its text.
type Source struct {
	Name string
	Src  []byte
	Path string // where it is on disk, for require_relative; Name when empty
}

// options are a compile's settings beyond its sources.
// passState is what one pass decides for the next besides opts.infer: with solveState, all a final pass depends on that is
// not an input. The inference cache stores the struct whole, so a field added here is kept with no more code (decision 634).
type passState struct {
	InferDone      bool
	DynEvery       bool                // the pass emitted every dispatcher (errPruneIncomplete's fallback)
	NoNilDefer     bool                // decision 440 off: the recompile after a nil error its dry runs did not see
	NoFloatWiden   bool                // decision 652 off: the recompile after an error its typings may have made
	NoSharedArrays bool                // decision 656 off: the recompile after an error its Arrays may have made
	PairRows       bool                // the recompile after a nil error: literals read as a fixed number of fields are tuples (decision 629)
	NoIterArrays   bool                // decision 656 off for the literals a loop reaches, as NoSharedArrays
	BlocksAny      bool                // decision 669 on: the recompile after a block on an untyped receiver was refused
	KeptOpen       map[string]bool     // ivars whose element type decision 658 found and code generation could not keep: untyped
	Generic        map[pendingKey]bool // RUGAROO_INFER_GENERIC: the parameters the final pass types with a type parameter (decision 503)
	Instances      []string            // generic instances to create before link, by instKey (decision 308)
	WidenRedo      int                 // final passes rerun by noteWidenPending
	DroppedLazy    map[string]bool     // lazy autoload files that did not compile: left out (collectLazy)
}

type options struct {
	passState
	final         *passState    // out: the state the pass that made the program ran from; nil when the inference cache cannot store it
	dynEvery      bool          // out: that pass emitted every dispatcher
	files         *fileCache    // parsed source files, for the compile's next rounds and passes (decision 479)
	openUsed      []string      // out: the ivars the last compile gave the type decision 658 found
	openVetoed    []string      // out: those of them the program's Go would copy, or a method would not compile with: the next compile leaves them untyped (decision 658)
	floatWidened  bool          // out: the last compile typed a container Float | Integer (decision 652)
	sharedUsed    bool          // out: the last compile built a mixed literal as an Array (decision 656)
	iterUsed      bool          // out: and one only a loop reaches
	nilStopped    bool          // out: a compile, maybe one before a retry, stopped at decision 20's error (compilePairs)
	blocksAsked   bool          // out: the program's own code has a block on an untyped receiver, which was refused (decision 669)
	keepTypings   bool          // a compile that may fail (compileUntypedEdits): it never gives up decisions 652 and 656 to succeed
	nilDeferred   bool          // out: the last compile kept a typing decision 440's run-time checks allowed
	purego        bool          // Fiddle's default backend whatever RUGAROO_CGO says: PreludeWhole type-checks without cgo (decision 426)
	skipTests     bool          // a test_ method that fails to compile becomes a skip (SkippedTest) instead of an error
	skipped       []SkippedTest // what skipTests skipped
	warnings      []string
	encPlan       encPlan  // out: the method copies binNodes goes with
	encAsks       *encAsks // out: the comparisons of two encodings, which the pass after it may settle
	encAsksIn     *encAsks // encAsks, for that pass
	encMarked     encPlan  // encPlan, for the pass that makes them
	flowWarnings  []string // out: those of the walk binNodes came from, which the pass after it does not make
	loadPath      []string // -I directories, which a user `require` searches first
	gemDirs       []string // gem lib dirs, searched after loadPath (decision 173)
	infer         *inference
	round         bool
	graphCheck    bool                     // and this one tries the bodies of user methods the graph gave a union parameter
	seed          *Inference               // types from an earlier compile of these sources, updated by this one
	allLibs       bool                     // load every prelude lib, required or not (the stub generator, decision 154)
	gemSigs       fs.FS                    // vendored `.rbs` signatures for gems (decision 160), or nil
	pruneGems     bool                     // drop gem methods no reachable code names (decision 169)
	autoloaded    map[string][]string      // real path -> constants of each file boot's autoloads loaded (decision 175)
	mainLast      bool                     // traced mode: the last source is the program's main file, and a require in a method resolves at run time (decisions 197, 288)
	boot          *boot.Manifest           // what boot recorded: define_method calls (decision 198), branches taken (decision 201)
	bootRaw       *boot.Manifest           // boot as recorded, once boot is without the values another run makes otherwise (settleBoot)
	unstable      []boot.Unstable          // those values
	goFuncs       map[string]goFunc        // out: each gem method's Go func name -> its methodKey and name
	noPrune       bool                     // keep every declaration (RUGAROO_NO_PRUNE=1 also sets it): the whole-prelude program (decision 207)
	env           envConfig                // the RUGAROO_* environment, read once by compile
	testHook      func()                   // tests only: runs at the start of compileWith, to inject a panic
	testEager     bool                     // tests only: every compile emits every dispatcher, as errPruneIncomplete's fallback does
	genCount      *int                     // test hook: genExpr calls, summed over every pass
	genLimit      *int                     // test hook: the count after which genExpr fails the compile
	instAt        map[string]srcPos        // where each was first named
	instRestarts  int                      // compiles and rounds rerun for a missing instance (RUGAROO_TIMING)
	disk          *disk                    // what every pass of this compile looked at, when a cache is on
	inputs        map[string]string        // out: disk's record and the sources' files, as diskState has them (decisions 430, 633)
	branchReads   map[string]string        // out: each boot branch any pass asked about, and what it ran (branchRan): the caches' key, as MRI's counts vary
	post          func([]byte) []byte      // runs on the compiled Go before the output cache keeps it (the traced compile's gocheck)
	refineIn      map[string]*refineRecord // refineIvars' records from the cache, by refineKind (decision 433)
	refineOut     map[string]*refineRecord // out: this compile's, for the cache
	whyReport     string                   // RUGAROO_UNTYPED_REPORT: the last compile's report (emitUntypedReport)
	binNodes      map[strKey]encMark       // out: the expressions whose Strings are only ever of one encoding, when a pass did not read them so (decisions 352, 657)
	binMarked     map[strKey]encMark       // binNodes, for the pass that reads them so
	strSeeds      []strKey                 // receivers whose append an earlier compile refused: the alias analysis starts from them (decision 543)
	strSeen       *[]strKey                // non-nil: the compile notes every receiver whose append it refuses, in any pass
	strCollecting bool                     // a refused append on a receiver not in strSeeds is noted and the compile goes on to find the others
	strDoomed     bool                     // the collecting compile noted one: its own result is not the program's
	strGem        map[pendingKey]bool      // gem parameters a user's mutable String reaches (decision 618): untyped, so the String goes in by reference
	strCopy       []strKey                 // seeds the analysis refused: each goes into a gem as a copy, with a warning
	strLoose      []strKey                 // seeds whose Strings the typed analysis refused: held untyped (decision 619)
	strSites      map[strKey]bool          // and where their Strings are made, found by every pass; the value is a frozen literal's
	strEdits      []strKey                 // out: the untyped receivers whose edit a String of the program may reach (decision 642)
	strSoft       int                      // strSoftOn: the compile notes them; strSoftOff: their retry was refused, and they pass a copy, with a warning
}

// ErrInternal marks an error that is a compiler bug (a panic that was neither a compile error nor an inference request), not a fault in the user's program.
var ErrInternal = errors.New("internal error")

// internalError is a recovered non-compile panic (decision 263).
type internalError struct {
	val  any
	file string
}

func (e internalError) Error() string {
	msg := fmt.Sprintf("internal error: %v", e.val)
	if e.file != "" {
		msg += " while compiling " + e.file
	}
	return msg
}

func (e internalError) Is(target error) bool { return target == ErrInternal }

// SkippedTest is a test method skipTests turned into a minitest skip.
type SkippedTest struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Name   string `json:"name"`   // the Go method's Ruby name: test_0001_desc for an `it`
	Reason string `json:"reason"` // the compile error, without its file:line

	nilVeto bool // the error was decision 20's (compilePairs)
}

const (
	strSoftOn = iota
	strSoftOff
)

// compileFresh is compileSeeded, once more without the user Strings gems may change when the analysis cannot make them
// mutable: the program compiled before they were looked for, so it still does, with a warning (decision 618).
func compileFresh(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) ([]byte, error) {
	opts.strStart()
	if loadEnv().StrbufLoose && !opts.skipTests {
		return compileForcedLoose(ctx, preludeFS, sources, opts)
	}
	out, err := compileSeeded(ctx, preludeFS, sources, opts)
	if err == nil {
		return compileUntypedEdits(ctx, preludeFS, sources, opts, out), nil
	}
	out, err = compileLoose(ctx, preludeFS, sources, opts, out, err)
	if err != nil && len(opts.strGem) > 0 {
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: mutable Strings: a gem's cannot be shared (%v), compiling again with copies\n", err)
		}
		opts.strGem, opts.strSoft, opts.strSeeds = map[pendingKey]bool{}, strSoftOff, nil
		opts.strReset()
		out, err = compileSeeded(ctx, preludeFS, sources, opts)
	}
	return out, err
}

// strStart is the mutable-String state a program's first pass runs from.
func (o *options) strStart() {
	o.strGem, o.strSoft, o.strCopy = map[pendingKey]bool{}, strSoftOn, nil
	o.strLoose, o.strSites = nil, map[strKey]bool{}
}

// strPlain reports the state strStart left and no String found to share: what a hit runs from, so all the cache can store.
func (o *options) strPlain() bool {
	return o.strSoft == strSoftOn && len(o.strSeeds)+len(o.strGem)+len(o.strCopy)+len(o.strLoose)+len(o.strSites) == 0
}

// noteFinal keeps the state of a pass that made a program, for the inference cache.
func (o *options) noteFinal(dynEvery bool) {
	o.final, o.dynEvery = nil, dynEvery
	if o.strPlain() { // ponytail: a mutable-String compile keeps no inference; the output cache still answers it
		st := o.passState
		st.DynEvery = dynEvery
		o.final = &st
	}
}

// compileLoose is the retry for Strings the typed analysis cannot share: they are held untyped, as a gem's are, so
// every holder still sees an append, at the cost of dynamic calls on them (decision 619).
func compileLoose(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, out []byte, first error) ([]byte, error) {
	if first == nil || opts.skipTests || len(opts.strSeeds) == 0 {
		return out, first
	}
	err := first
	seen, done := opts.noteRefused()
	defer done()
	for range 8 {
		var ce compileError
		if !errors.As(err, &ce) {
			break
		}
		move := ce.drop
		for _, k := range *seen { // each edit of a String the loose ones turned untyped
			if !slices.Contains(opts.strLoose, k) && !slices.Contains(move, k) {
				move = append(move, k)
			}
		}
		if len(move) == 0 && ce.seed.file != "" && !slices.Contains(opts.strLoose, ce.seed) {
			move = []strKey{ce.seed}
		}
		if len(move) == 0 { // code generation refused: which class it was is not known
			move = opts.strSeeds
		}
		if len(move) == 0 {
			break
		}
		opts.strLoose = append(opts.strLoose, move...)
		opts.strSeeds = slices.DeleteFunc(slices.Clone(opts.strSeeds), func(k strKey) bool { return slices.Contains(move, k) })
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: mutable Strings: %d held untyped (%v), compiling again\n", len(opts.strLoose), err)
		}
		out, err = compileAgain(ctx, preludeFS, sources, opts, true)
		if err == nil {
			return out, nil
		}
	}
	if opts.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: mutable Strings: holding them untyped failed: %v\n", err)
	}
	opts.strLoose, opts.strSites = nil, map[strKey]bool{}
	return nil, first
}

// compileUntypedEdits compiles a program that edits a String through an untyped receiver again with the Strings that
// reach it held untyped and mutable (compileLoose): as they were, each edit raised NoMethodError. When that fails, out,
// the program as it compiled, is kept (decision 642).
func compileUntypedEdits(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, out []byte) []byte {
	if len(opts.strEdits) == 0 || opts.skipTests || opts.boot != nil || len(opts.strLoose) > 0 {
		return out
	}
	saved := *opts
	seen, done := opts.noteRefused()
	opts.strLoose, opts.keepTypings = slices.Clone(opts.strEdits), true
	for range 8 {
		again, err := compileAgain(ctx, preludeFS, sources, opts, true)
		if err == nil {
			done()
			opts.keepTypings = false
			return again
		}
		var ce compileError
		errors.As(err, &ce)
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: mutable Strings: %d held untyped for an untyped edit: %v\n", len(opts.strLoose), err)
		}
		if !addStrKeys(&opts.strLoose, slices.Concat(*seen, []strKey{ce.seed}, ce.drop)) {
			break
		}
	}
	saved.strSites = map[strKey]bool{}
	*opts = saved
	return out
}

// compileForcedLoose is RUGAROO_STRBUF_LOOSE: compileLoose for every program, from every String its code changes.
func compileForcedLoose(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) (out []byte, err error) {
	seen, done := opts.noteRefused()
	defer done()
	opts.strLoose = []strKey{{}} // no String's key: the mode is on before any edit is found
	for range 40 {
		out, err = compileAgain(ctx, preludeFS, sources, opts, true)
		var ce compileError
		errors.As(err, &ce)
		if !addStrKeys(&opts.strLoose, slices.Concat(*seen, []strKey{ce.seed}, ce.drop)) {
			break
		}
	}
	return out, err
}

// compileSeeded compiles once; on a refused append, again with the alias analysis seeded and every other refusal noted (decision 543, §2.1).
func compileSeeded(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) (out []byte, err error) {
	seen, done := opts.noteRefused()
	defer done()
	out, err = compileFreshOnce(ctx, preludeFS, sources, opts)
	if err == nil && opts.skipTests { // a suite that compiled with skips keeps that program when the seeded one fails
		first, warnings, skipped, goFuncs := out, opts.warnings, opts.skipped, opts.goFuncs
		defer func() {
			if err != nil {
				if opts.env.Timing {
					fmt.Fprintf(os.Stderr, "rugaroo: mutable Strings: the seeded compile failed, keeping the first: %v\n", err)
				}
				out, err, opts.warnings, opts.skipped, opts.goFuncs = first, nil, warnings, skipped, goFuncs
			}
		}()
	}
	for attempt := range 2 {
		var ce compileError
		refused := errors.As(err, &ce) && ce.proof && ce.seed.file != ""
		// StrbufAll's stress lane, or a test suite whose refused appends became skips (cmd/rubyspec): seeded again too
		all := err == nil && (loadEnv().StrbufAll || opts.skipTests) && slices.ContainsFunc(*seen, func(k strKey) bool { return !slices.Contains(opts.strSeeds, k) })
		if !refused && !opts.strDoomed && !all {
			break
		}
		added := addStrKeys(&opts.strSeeds, append(*seen, ce.seed))
		if !added && !opts.strDoomed { // a collecting compile's verdict comes from a plain compile, never its own
			break
		}
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: mutable Strings: compiling again from %d refused appends\n", len(opts.strSeeds))
		}
		out, err = compileAgain(ctx, preludeFS, sources, opts, attempt == 0)
	}
	if opts.skipTests || len(opts.strGem) > 0 {
		out, err = dropRefusedSeeds(ctx, preludeFS, sources, opts, out, err)
	}
	return out, err
}

// dropRefusedSeeds drops the seeds the analysis refused and compiles again: one refusal skips only its tests in a suite, and
// copies only its own Strings into a gem (decision 618).
func dropRefusedSeeds(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, out []byte, err error) ([]byte, error) {
	for range 30 {
		var ce compileError
		if err == nil || !errors.As(err, &ce) || len(ce.drop) == 0 {
			break
		}
		opts.strSeeds = slices.DeleteFunc(opts.strSeeds, func(k strKey) bool { return slices.Contains(ce.drop, k) })
		opts.strCopy = append(opts.strCopy, ce.drop...)
		if len(opts.strSeeds) == 0 {
			break
		}
		if opts.env.Timing {
			fmt.Fprintf(os.Stderr, "rugaroo: mutable Strings: %d seeds refused (%v), compiling again from %d\n", len(ce.drop), err, len(opts.strSeeds))
		}
		out, err = compileAgain(ctx, preludeFS, sources, opts, false)
	}
	return out, err
}

// noteRefused has the compiles until done note every receiver whose append they refuse in seen.
func (o *options) noteRefused() (seen *[]strKey, done func()) {
	o.strSeen = &[]strKey{}
	return o.strSeen, func() { o.strSeen, o.strCollecting, o.strDoomed = nil, false, false }
}

// compileAgain is a mutable-String retry: a compile with nothing left of the last one. collecting: it goes on past a refused append.
func compileAgain(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, collecting bool) ([]byte, error) {
	*opts.strSeen = (*opts.strSeen)[:0]
	opts.strCollecting, opts.strDoomed = collecting, false
	opts.strReset()
	return compileFreshOnce(ctx, preludeFS, sources, opts)
}

// addStrKeys adds the keys of ks that name a place and are not in list yet, and reports whether there were any.
func addStrKeys(list *[]strKey, ks []strKey) bool {
	n := len(*list)
	for _, k := range ks {
		if k.file != "" && !slices.Contains(*list, k) {
			*list = append(*list, k)
		}
	}
	return len(*list) > n
}

// strReset drops what a failed compile left in opts before the mutable-String retry.
func (o *options) strReset() {
	if o.seed == nil {
		o.infer = nil
	}
	o.warnings, o.skipped, o.goFuncs, o.refineIn, o.refineOut = nil, nil, nil, nil, nil
}

// compilePairs compiles, and where decision 20's nil error stops the program, or makes a test of a suite a skip, again
// with the literals read as a fixed number of fields as tuples, whose fields are never nil: `r, c = pos` of a `[1, 2]`
// (decision 629). The second is kept only when it compiles, or skips fewer tests; else the first stands, error and all.
func compilePairs(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) ([]byte, error) {
	opts.nilStopped = false
	out, err := compileRestarted(ctx, preludeFS, sources, opts)
	nilStopped := opts.nilStopped // err may be a later retry's, which says something else
	if err == nil {
		nilStopped = slices.ContainsFunc(opts.skipped, func(s SkippedTest) bool { return s.nilVeto })
	}
	if opts.PairRows || opts.seed != nil || opts.keepTypings || opts.strCollecting || !nilStopped {
		return out, err
	}
	was := *opts
	opts.PairRows, opts.BlocksAny, opts.NoFloatWiden, opts.NoIterArrays, opts.NoSharedArrays = true, false, false, false, false // each retry afresh (decision 669)
	opts.strReset()
	pairs, perr := compileRestarted(ctx, preludeFS, sources, opts)
	if opts.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: compiled again with literals read as a fixed number of fields as tuples (decision 629): %v\n", perr)
	}
	if perr != nil || err == nil && len(opts.skipped) >= len(was.skipped) {
		*opts = was
		return out, err
	}
	return pairs, nil
}

// compileFreshOnce compiles once. A suite where the typings of decision 652 may have made a test a skip is compiled
// without them too, and the program with fewer skips is kept.
func compileFreshOnce(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) ([]byte, error) {
	out, err := compilePairs(ctx, preludeFS, sources, opts)
	if err != nil || !opts.skipTests || !opts.floatWidened || opts.NoFloatWiden || len(opts.skipped) == 0 {
		return out, err
	}
	warnings, skipped, goFuncs := opts.warnings, opts.skipped, opts.goFuncs
	opts.NoFloatWiden = true
	opts.strReset()
	plain, perr := compileRestarted(ctx, preludeFS, sources, opts)
	if perr == nil && len(opts.skipped) < len(skipped) {
		return plain, nil
	}
	opts.NoFloatWiden = false
	opts.warnings, opts.skipped, opts.goFuncs = warnings, skipped, goFuncs
	return out, nil
}

// compileRestarted compiles until no compile asks for another.
func compileRestarted(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) ([]byte, error) { //nolint:cyclop,gocognit // one step per kind of retry
	var first error  // what stopped the compile before the one with blocks on untyped receivers
	var shared error // what stopped the compile before the one with tuples, which says more than that one's error
	for range maxInstanceRestarts {
		opts.round, opts.InferDone, opts.openVetoed, opts.openUsed = false, false, nil, nil
		out, err := compileOnce(ctx, preludeFS, sources, opts)
		var drop lazyDrop
		if errors.As(err, &drop) && !opts.DroppedLazy[drop.path] { // compile again without it
			if opts.DroppedLazy == nil {
				opts.DroppedLazy = map[string]bool{}
			}
			opts.DroppedLazy[drop.path] = true
			continue
		}
		var ce compileError
		if opts.floatWidened && !opts.NoFloatWiden && !opts.keepTypings && errors.As(err, &ce) { // maybe a typing of decision 652: compile as before it
			if opts.env.Timing {
				fmt.Fprintf(os.Stderr, "rugaroo: compiling again without Float | Integer containers (decision 652): %v\n", err)
			}
			opts.NoFloatWiden = true
			opts.strReset()
			continue
		}
		if errors.As(err, &ce) && !opts.keepTypings {
			opts.openVetoed = opts.openUsed // maybe a typing of decision 658: compile as before it
		}
		if (err == nil || errors.As(err, &ce)) && opts.keepOpen() {
			continue
		}
		if opts.iterUsed && !opts.NoIterArrays && !opts.keepTypings && errors.As(err, &ce) {
			if opts.env.Timing {
				fmt.Fprintf(os.Stderr, "rugaroo: compiling again with the mixed literals a loop reaches as tuples (decision 656): %v\n", err)
			}
			opts.NoIterArrays, shared = true, err
			opts.strReset()
			continue
		}
		if opts.sharedUsed && !opts.NoSharedArrays && !opts.keepTypings && errors.As(err, &ce) {
			if opts.env.Timing {
				fmt.Fprintf(os.Stderr, "rugaroo: compiling again with every mixed literal a tuple (decision 656): %v\n", err)
			}
			opts.NoSharedArrays = true
			if shared == nil {
				shared = err
			}
			opts.strReset()
			continue
		}
		if shared != nil && errors.As(err, &ce) {
			err = shared
		}
		if first != nil && errors.As(err, &ce) {
			return nil, first
		}
		if opts.blocksAsked && !opts.BlocksAny && !opts.keepTypings && errors.As(err, &ce) && !ce.proof {
			if opts.env.Timing {
				fmt.Fprintf(os.Stderr, "rugaroo: compiling again with blocks on untyped receivers (decision 669): %v\n", err)
			}
			first, shared = err, nil
			opts.BlocksAny, opts.NoFloatWiden, opts.NoIterArrays, opts.NoSharedArrays = true, false, false, false
			opts.strReset()
			continue
		}
		if shared != nil && errors.As(err, &ce) {
			return nil, err
		}
		if !errors.Is(err, errNeedInstances) {
			if opts.instRestarts > 0 && opts.env.Timing {
				fmt.Fprintf(os.Stderr, "rugaroo: %d compiles restarted for generic instances (%d instances)\n", opts.instRestarts, len(opts.Instances))
			}
			if err == nil {
				emitUntypedReport(opts)
			}
			return out, err
		}
		opts.instRestarts++
	}
	return nil, fmt.Errorf("generic instances still missing after %d compiles: %s", maxInstanceRestarts, strings.Join(opts.Instances, ", "))
}

// lazyDrop: a file only an autoload the traced run never resolved would load (decision 444) does not compile. It is
// optional, so the compile runs again without it, and its constant raises NameError if the program ever names it, as
// before such files were offered (kramdown's Unidecoder, whose module body branches on a run-time `if`).
type lazyDrop struct {
	path string
	err  compileError
}

func (d lazyDrop) Error() string { return d.err.Error() }

// collectLazy is collect, with a lazily offered file's compile error a lazyDrop.
func (c *Compiler) collectLazy(ctx context.Context, path string, uf *File) {
	if !c.lazyAutoloads[path] {
		c.collect(ctx, uf)
		return
	}
	kept := len(c.kept)
	err := catchCompileError(func() { c.collect(ctx, uf) })
	if err != nil {
		panic(lazyDrop{path: path, err: *err})
	}
	if len(c.kept) > kept {
		panic(lazyDrop{path: path, err: compileError{msg: c.kept[kept]}})
	}
}

// errGraphRepair: a final pass under the graph's types left methods that do not compile; their parameters are
// untyped in the next solve.
var errGraphRepair = errors.New("graph repaired")

const maxGraphRepairs = 6

// graphPass links the program and types its parameters with the type graph (decision 504): one solve and its repairs.
func graphPass(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) error {
	for i := range maxGraphRepairs {
		err := graphSolve(ctx, preludeFS, sources, opts)
		if err == nil && i == 0 && opts.infer.graphShapes { // ivar discovery ran before the record shapes existed: once more with them
			opts.infer.graphShapes = false
			err = graphSolve(ctx, preludeFS, sources, opts)
		}
		if err != nil || !opts.infer.graphUnions {
			return err
		}
		// a user parameter the graph typed as a union: its methods' bodies are tried once under the graph's types, and
		// a union that breaks one is joined without unions in the next solve (decision 150)
		opts.infer.graphUnions, opts.graphCheck = false, true
		demoted := len(opts.infer.NoUnion)
		_ = graphSolve(ctx, preludeFS, sources, opts)
		opts.graphCheck = false
		if len(opts.infer.NoUnion) == demoted {
			return nil
		}
	}
	return nil
}

func graphSolve(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) error {
	inferDone := opts.InferDone
	opts.round, opts.InferDone = true, false
	_, err := compileWith(ctx, preludeFS, sources, opts, false)
	for i := 0; errors.Is(err, errNeedInstances) && i < maxInstanceRestarts; i++ {
		opts.instRestarts++
		_, err = compileWith(ctx, preludeFS, sources, opts, false)
	}
	opts.round, opts.InferDone = false, inferDone
	opts.infer.Resolved = true
	if errors.Is(err, errInferRound) {
		return nil
	}
	return err
}

// redo is why the final pass has to run again, nil when it stands.
func (c *Compiler) redo(opts *options) error {
	if c.mixedRepair(opts) {
		return errGraphRepair
	}
	if c.widenRedo(opts) {
		return errWidenRedo
	}
	if c.graphRepair(opts) {
		return errGraphRepair
	}
	if c.optStoreRepair(opts) {
		return errGraphRepair
	}
	if len(c.aliasErrs) > 0 { // only a pass that stands: a widened parameter may take the copy away (decision 526)
		err := c.aliasErrs[0]
		err.copied = true
		return err
	}
	if len(c.optStorePending) > 0 { // no repair left to narrow them in: decision 526's error, never the copy
		return c.optStorePending[slices.Min(slices.Collect(maps.Keys(c.optStorePending)))]
	}
	return nil
}

// mixedRepair has the next solve widen the parameters a call passes a container their type cannot hold, so what they reach is
// typed from it too (decision 526); true when it must run.
func (c *Compiler) mixedRepair(opts *options) bool {
	if len(c.mixedPending) == 0 || opts.infer == nil {
		return false
	}
	opts.infer.widenMixed(slices.Collect(maps.Keys(c.mixedPending)))
	opts.infer.MixedRepairs++
	if c.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: typegraph repair (decision 526) %d: %d parameters widened\n", opts.infer.MixedRepairs, len(c.mixedPending))
	}
	return true
}

// optStoreRepair narrows the held parameters (decision 537) in the next solve; true when it must run.
func (c *Compiler) optStoreRepair(opts *options) bool {
	for _, k := range slices.Sorted(maps.Keys(c.optStorePending)) {
		if c.optArgNil[k] { // a caller really passes nil elements: the copy stays decision 526's error
			c.aliasErrs = append(c.aliasErrs, c.optStorePending[k])
			delete(c.optStorePending, k)
		}
	}
	if len(c.optStorePending) == 0 || opts.infer == nil || opts.infer.OptStoreRepairs >= maxGraphRepairs {
		return false
	}
	if opts.infer.NoOptStore == nil {
		opts.infer.NoOptStore = map[pendingKey]bool{}
	}
	for k := range c.optStorePending {
		opts.infer.NoOptStore[k] = true
	}
	opts.infer.OptStoreRepairs++
	if c.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: typegraph repair (decision 537) %d: %d parameters narrowed\n", opts.infer.OptStoreRepairs, len(c.optStorePending))
	}
	return true
}

// graphRepair notes the typed parameters of each gem method that did not compile, the solve's feedback from
// code generation; true when the graph has to be solved again without them.
func (c *Compiler) graphRepair(opts *options) bool {
	if opts.infer == nil || opts.infer.GraphRepairs >= maxGraphRepairs {
		return false
	}
	added := 0
	for _, m := range c.allMethods() {
		if m.poison == "" {
			continue
		}
		for _, p := range m.Params {
			if p.Pending != "" && !isAny(p.Type) && !opts.infer.GraphForce[p.Pending] {
				if opts.infer.GraphForce == nil {
					opts.infer.GraphForce = map[pendingKey]bool{}
				}
				opts.infer.GraphForce[p.Pending] = true
				added++
			}
		}
	}
	if added == 0 {
		return false
	}
	opts.infer.GraphRepairs++
	if c.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: typegraph repair %d: %d parameters of methods that did not compile are untyped\n", opts.infer.GraphRepairs, added)
	}
	return true
}

// errWidenRedo: the final pass widened parameters the rounds typed too narrowly; it runs again (decision 444).
var errWidenRedo = errors.New("parameters widened")

const maxWidenRedo = 4

// widenRedo reports a final pass that widened parameters (noteWidenPending), with the widened types in opts for the
// next one.
func (c *Compiler) widenRedo(opts *options) bool {
	if len(c.widenPending) == 0 || opts.WidenRedo >= maxWidenRedo {
		return false
	}
	opts.WidenRedo++
	for k, t := range c.widenPending {
		opts.infer.amendWhy(k, fmt.Sprintf("the final pass passed it a value that does not fit %s, the rounds' type: %s now (decision 444)", typeString(opts.infer.Types[k]), typeString(t)))
		opts.infer.Types[k] = t
		if opts.infer.GraphKeep == nil {
			opts.infer.GraphKeep = map[pendingKey]Type{}
		}
		opts.infer.GraphKeep[k] = t
	}
	if opts.env.Timing {
		fmt.Fprintf(os.Stderr, "rugaroo: final pass again: %d parameters widened to an untyped container\n", len(c.widenPending))
		for _, k := range slices.Sorted(maps.Keys(c.widenPending)) {
			fmt.Fprintf(os.Stderr, "rugaroo: final pass again: %s is %s (%s)\n", k, typeString(c.widenPending[k]), c.widenAt[k])
		}
	}
	return true
}

// compileRepaired is the final pass, run again after each solve it asks for.
func compileRepaired(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, dynEvery bool) ([]byte, error) {
	dynEvery = dynEvery || opts.testEager
	out, err := compileWith(ctx, preludeFS, sources, opts, dynEvery)
	var first error // before the last mixedRetry, a guess: its own errors say nothing about the program but a copied container
	for {
		for errors.Is(err, errWidenRedo) || errors.Is(err, errGraphRepair) {
			opts.skipped = nil
			if errors.Is(err, errGraphRepair) {
				gerr := graphPass(ctx, preludeFS, sources, opts)
				if gerr != nil {
					return nil, gerr
				}
			}
			out, err = compileWith(ctx, preludeFS, sources, opts, dynEvery)
		}
		var ce compileError
		opts.nilStopped = opts.nilStopped || errors.As(err, &ce) && ce.nilVeto
		if !mixedRetry(opts, err, false) && !demoteFresh(opts, err) {
			if first != nil && errors.As(err, &ce) && !ce.copied {
				err = first
			}
			was := err
			if !mixedRetry(opts, err, true) {
				return out, err
			}
			first = was
		}
		opts.skipped = nil
		gerr := graphPass(ctx, preludeFS, sources, opts)
		if gerr != nil {
			if first != nil {
				return nil, first
			}
			return nil, gerr
		}
		out, err = compileWith(ctx, preludeFS, sources, opts, dynEvery)
	}
}

func compileOnce(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options) ([]byte, error) {
	opts.env = loadEnv()
	if opts.seed != nil {
		opts.infer = opts.seed.inf
	}
	compileWith := compileRepaired
	out, err := compileWith(ctx, preludeFS, sources, opts, false)
	if errors.Is(err, errNeedInfer) {
		if opts.infer == nil {
			opts.infer = &inference{}
		}
		if opts.seed != nil {
			defer func() { opts.seed.inf = opts.infer }()
		}
		roundErr := graphPass(ctx, preludeFS, sources, opts)
		opts.InferDone = true
		out, err = compileWith(ctx, preludeFS, sources, opts, false)
		out, err = retryGeneric(ctx, preludeFS, sources, opts, compileWith, out, err)
		var ce compileError
		if roundErr != nil && errors.As(err, &ce) && ce.untyped {
			err = roundErr
		}
	}
	if errors.Is(err, errPruneIncomplete) {
		if opts.env.Timing {
			fmt.Fprintln(os.Stderr, "rugaroo: fallback: recompiling with every dispatcher")
		}
		opts.skipped = nil
		out, err = compileWith(ctx, preludeFS, sources, opts, true)
	}
	var ce compileError
	if opts.nilDeferred && !opts.NoNilDefer && errors.As(err, &ce) && ce.nilVeto { // a nil error decision 440's dry runs did not see (a reader's caller): compile as before it
		opts.NoNilDefer, opts.skipped = true, nil
		out, err = compileOnce(ctx, preludeFS, sources, opts)
		opts.NoNilDefer = false
	}
	return out, err
}

// mixedRetry: a final pass failed, and a call passes a parameter a container its type cannot hold: it is widened as mixedRepair
// does (decision 526). First those whose literal argument did not compile; all of them only when
// nothing else is left to try: the error may be in a body typed from
// the parameter (`@h[k] = v`).
func mixedRetry(opts *options, err error, all bool) bool {
	var ce compileError
	if opts.infer == nil || !errors.As(err, &ce) || opts.nilDeferred && !opts.NoNilDefer && ce.nilVeto {
		return false
	}
	if all {
		return opts.infer.widenMixed(opts.infer.mixable)
	}
	unfit := slices.DeleteFunc(opts.infer.unfit, func(k pendingKey) bool { return !slices.Contains(opts.infer.mixable, k) })
	opts.infer.unfit = nil
	return opts.infer.widenMixed(unfit)
}

// widenMixed has the next solves widen ks; false when they already do. A union that broke a body under the narrower types is
// tried again (decision 150).
func (inf *inference) widenMixed(ks []pendingKey) bool {
	added := false
	for _, k := range ks {
		if inf.Mixed[k] {
			continue
		}
		if inf.Mixed == nil {
			inf.Mixed = map[pendingKey]bool{}
		}
		inf.Mixed[k], added = true, true
	}
	if added {
		inf.NoUnion = nil
	}
	return added
}

// demoteFresh: a literal element union that fails the final pass falls back to the p: join, once (decision 538).
func demoteFresh(opts *options, err error) bool {
	var ce compileError
	if opts.infer == nil || len(opts.infer.fresh) == 0 || !errors.As(err, &ce) {
		return false
	}
	if opts.nilDeferred && !opts.NoNilDefer && ce.nilVeto { // compileOnce's retry without decision 440 comes first
		return false
	}
	if opts.infer.NoFresh == nil {
		opts.infer.NoFresh = map[pendingKey]bool{}
	}
	for k := range opts.infer.fresh {
		opts.infer.NoFresh[k] = true
		delete(opts.infer.Types, k) // the next solve's ivar discovery must not see the union again
	}
	opts.infer.fresh = nil
	if opts.env.Timing {
		fmt.Fprintln(os.Stderr, "rugaroo: typegraph: literal unions demoted after a compile error (decision 538)")
	}
	return true
}

// roundPass is the inference pass once the program is linked: the type graph solves it (decision 504).
func (c *Compiler) roundPass(opts *options, tick func(string)) error {
	if opts.graphCheck {
		for _, cls := range c.classList { // refineIvars has not run: a body that stores a union in such a Hash compiles with it
			for _, iv := range cls.Ivars {
				if iv.over != nil {
					iv.Type = withValues(iv.Type, iv.over)
				}
			}
		}
		c.checkUnionBodies()
		tick("graph-check")
		return errInferRound
	}
	c.fillFromGraph(opts.infer)
	tick("graph")
	if c.decideVoids(opts.infer) {
		return errNeedInstances
	}
	if c.instMissing { // the graph named a generic instance this compile lacks: the pass runs again with it
		return errNeedInstances
	}
	return errInferRound
}

// panicToError is compileWith's recover: compileError and needInfer are the compiler's own control flow; any other panic is a compiler bug, returned as an internalError so a CLI or server reports it instead of dying with a Go trace.
func panicToError(r any, sources []Source, mainLast, errStack bool) error {
	var err error
	switch r := r.(type) {
	case compileError:
		err = r
	case needInfer:
		return errNeedInfer
	case needInstances:
		return errNeedInstances
	case lazyDrop:
		return r
	default:
		ie := internalError{val: r}
		if len(sources) > 0 {
			ie.file = sources[0].Name
			if mainLast {
				ie.file = sources[len(sources)-1].Name
			}
		}
		err = ie
	}
	if errStack { // debugging: which pass raised it
		fmt.Fprintf(os.Stderr, "%s\n%s\n", err, debug.Stack())
	}
	return err
}

func compileWith(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, dynEvery bool) (out []byte, err error) { //nolint:cyclop // the passes, in order
	var c *Compiler
	defer func() {
		if r := recover(); r != nil {
			err = panicToError(r, sources, opts.mainLast, opts.env.ErrStack)
		}
		out, err = c.strDoomedErr(out, err, sources, opts) // the rest of the program ran on only to find its other refused appends
		if c != nil && c.instMissing {                     // whatever failed may be the template standing in for a missing instance
			out, err = nil, errNeedInstances
		}
	}()
	if opts.testHook != nil {
		opts.testHook()
	}
	tick := phaseTimer(opts.env.Timing)
	p, err := sharedParser()
	if err != nil {
		return nil, fmt.Errorf("prism: %w", err)
	}
	tick("parser")

	c = &Compiler{specAt: -1, classes: map[string]*Class{}, topDefs: map[string]*Method{}, consts: map[string]*Const{}, anonClasses: map[*parser.CallNode]*Class{}, regexpVars: map[string]string{}, warned: map[string]bool{},
		preludeFS: preludeFS, parser: p, loaded: map[string]bool{}, selfTyped: map[*Class]bool{}, labels: map[string]string{}, erbSnippets: map[*parser.CallNode]*File{}, sigs: map[string]*rbs.ClassDecl{},
		dynState:     dynState{dynEvery: dynEvery, dynSeen: map[string]bool{}, respondSeen: map[string]bool{}, markers: map[string]bool{}, dynGo: map[string]string{}, dynWrapped: map[*Class][]dynWrapped{}, dynOut: map[string]bool{}, respondOut: map[string]bool{}, fwdOut: map[*Class]bool{}},
		marshalState: marshalState{marshalSeen: map[string]Type{}, marshalGo: map[string]bool{}},
		tableState:   tableState{procTypes: map[string]bool{}, procFuncs: map[string]TFunc{}, procShapes: map[string]string{}, argBoxes: map[string]bool{}, boxes: map[string]bool{}, unions: map[string]TUnion{}, unionsOut: map[string]bool{}, strLits: map[string]bool{}, pkgVars: map[string]bool{}}}
	c.loadPath, c.gemDirs, c.pruneGems = opts.loadPath, opts.gemDirs, opts.pruneGems
	c.refineIn, c.refineOut = opts.refineMaps()
	c.gemSigs = opts.gemSigs
	c.infer, c.round, c.inferDone = opts.infer, opts.round, opts.InferDone
	c.generic = opts.Generic
	c.widenChain = opts.widenChain()
	c.noPrune = opts.noPrune
	c.methodRequiresRuntime = opts.mainLast
	c.env = compileEnv(opts)
	c.binNodes, c.encPlan, c.encAsks = opts.binMarked, opts.encMarked, opts.encAsksIn
	c.strLoose, c.strLooseOn = opts.strLoose, len(opts.strLoose) > 0
	c.genCount, c.genLimit = opts.genCount, opts.genLimit
	c.keptOpen, c.openVetoed, c.openUsed = opts.KeptOpen, &opts.openVetoed, &opts.openUsed
	c.noFloatWiden, c.floatWidened = opts.NoFloatWiden, &opts.floatWidened
	c.noSharedArrays, c.sharedUsed = opts.NoSharedArrays, &opts.sharedUsed
	c.noIterArrays, c.iterUsed = opts.NoIterArrays, &opts.iterUsed
	c.pairRows = opts.PairRows
	c.blocksAny, c.blocksAsked = opts.BlocksAny, &opts.blocksAsked
	c.noNilDefer, c.nilDeferUsed, opts.nilDeferred = opts.NoNilDefer, &opts.nilDeferred, false
	c.loadPreludeGo()
	c.srcCache, c.disk = opts.fileCache(), opts.disk
	c.noteBootLoaded(opts.boot)
	libs, parsed, perr := c.scanRequires(ctx, sources)
	if perr != nil {
		return nil, perr
	}
	c.parsed = parsed
	defer c.passTrees()()
	c.lazyAutoloads, c.droppedLazy = opts.lazyAutoloads(), opts.DroppedLazy
	c.autoloaded = c.neededAutoloads(ctx, c.bundledAutoloads(ctx, opts.autoloaded))
	var dms []boot.MethodInfo
	if opts.boot != nil {
		c.booted = true
		dms, c.bootState = opts.boot.DefineMethods, opts.boot.ClassState
		c.indexBootBranches(opts.boot.Branches)
		c.branchReads = opts.bootReads()
		c.bootConstClasses = opts.boot.ConstClasses
		c.bootDelegators = parseDelegators(opts.boot.Delegators)
		c.bootLoadPath = opts.boot.LoadPath
		c.bootAutoloads = opts.boot.Autoloads
		c.bootStructs = opts.boot.Structs
		if !opts.mainLast {
			c.gemEvals = opts.boot.Evals
		}
	}
	dms = c.withStaticDefineMethods(opts, dms)
	c.markDefineMethods(dms)
	c.loadPrelude(ctx, "prelude.rb")
	c.loadIntOverflow(ctx)
	c.loadLibs(ctx, libs, opts.allLibs || c.env.AllLibs)
	c.wholePrelude = opts.allLibs
	c.loadSigs(sources)
	tick("prelude")
	c.evalSites = c.classEvalSites(opts.boot)
	c.noteUnstableConsts(opts.boot)
	c.topLevelIvars(sources)
	for i, src := range sources {
		if i == len(sources)-1 && opts.mainLast && opts.boot != nil { // load-time evals run before the program's main file (decision 204)
			c.collectBootEvals(ctx, opts.boot.Evals)
		}
		path := realPath(sourceName(src))
		if c.loaded[path] { // a file an earlier one require_relative'd: Ruby loads it once
			continue
		}
		c.loaded[path] = true
		uf := parsed[path]
		c.files = append(c.files, uf)
		c.userFiles = append(c.userFiles, uf)
		c.collectLazy(ctx, path, uf)
	}
	c.declareTopIvars()
	c.collectGemEvals(ctx, true)
	for _, uf := range c.userFiles {
		c.keepGoing(func() { c.collectERB(ctx, uf) }) // templates need every constant collected (decision 111)
	}
	c.collectDefineMethods(ctx, dms)
	c.collectSingletonSlots(ctx, opts.boot)
	c.noteReboundLambdas()
	c.warnUnset(opts.unstable)
	if opts.boot != nil {
		c.collectBootAliases(opts.boot.Aliases, c.collectBootAttrs(ctx, opts.boot.Attrs))
		c.collectRunClasses(opts.boot.RunClasses)
		c.collectBootIncludes(opts.boot.Includes)
	}
	c.collectSingletonTemplates(ctx)
	c.collectObjectExtends(ctx)
	c.placePendingAutoloads()
	c.lowerProcExecs()
	if len(c.kept) > 0 {
		c.errorf(nil, nil, "%d collect errors:\n%s", len(c.kept), strings.Join(c.kept, "\n"))
	}
	tick("user")
	if c.pruneGems { // set by opts, or by a bundled gem's use (decision 427)
		c.pruneGemMethods()
	}
	c.findSharedArrays()
	c.mainFile = c.userFiles[0]
	c.programFile = c.mainFile
	if opts.mainLast { // a traced compile's -main is the program `ruby` ran: its $0 (decision 197)
		for _, uf := range c.userFiles {
			if !uf.synth {
				c.programFile = uf
			}
		}
	}
	if opts.instAt == nil {
		opts.instAt = map[string]srcPos{}
	}
	c.makeInstances(&opts.Instances, opts.instAt)
	c.nameGo()
	c.strSeen, c.strCollecting, c.strGem, c.strSoft, c.strCopy = opts.strSeen, opts.strCollecting, opts.strGem, opts.strSoft, opts.strCopy
	c.linkSupers()
	c.strSites = opts.strSites
	c.strFlowRun(opts.strSeeds, opts.strLoose)
	c.link(ctx)
	c.checkAbstractIncludes()
	c.guardConsts() // before any body is typed: defined?(X) on a guarded constant is String?
	tick("link")
	for _, cls := range c.classList {
		cls.shapeFixed = true
	}
	c.solveGems()
	c.discoverIvars()
	c.strRaiseIvarErr()
	tick("ivars")
	c.ivarsDiscovered = true
	if c.round {
		return nil, c.roundPass(opts, tick)
	}
	c.refineIvars()
	c.widenFloatIvars()
	tick("refine")
	c.markFreezables()
	c.markIvarBits() // ivars are final; inference below sees defined?(@x)'s String?
	c.markValueClasses()
	if opts.skipTests {
		opts.skipped = c.skipFailingTests()
	}
	c.inferReturns()
	c.relinkOverrides()
	c.addEncCopies()
	tick("infer")
	c.goFuncs = map[string]goFunc{}
	c.codegen = newCodegenCheck(c.env)
	c.emitProgram()
	c.warnBaseCalls()
	c.strReport()
	c.strCheckReport()
	opts.goFuncs = c.goFuncs
	opts.strEdits = c.untypedEdits(c.strEdits)
	if len(c.kept) > 0 {
		c.errorf(nil, nil, "%d errors:\n%s", len(c.kept), strings.Join(c.kept, "\n"))
	}
	tick("emit")
	err = c.redo(opts)
	if err != nil {
		return nil, err
	}
	c.typesFixed = true
	lazy := map[string]bool{}
	for _, k := range c.constList {
		if k.File.isPrelude() {
			lazy[k.GoName] = true
		}
	}
	api, roots := c.libraryAPI()
	formatted, ferr := formatGo(c.gout, lazy, c.emitNext, c.labels, c.noPrune, c.env, c.ffiStubPreamble()+c.cPreamble, roots, c.anyTested)
	formatted = api.append(formatted)
	tick("format")
	shown := len(c.Warnings)
	opts.binNodes = c.binFlow()
	opts.encPlan, opts.encAsks = c.encPlan, c.encAsks
	opts.flowWarnings = slices.Clone(c.Warnings[shown:])
	opts.warnings = c.shownWarnings() // the tail's bodies warn too
	if c.env.UntypedReport != "" {
		opts.whyReport = c.untypedReport() + c.sigOracle()
	}
	c.codegen.report(formatted, ferr)
	c.typeAgree(formatted)
	c.strDynLateCheck(formatted) // nil when formatGo failed: nothing kept
	if errors.Is(ferr, errPruneIncomplete) {
		return nil, ferr
	}
	if ferr != nil {
		// Keep the raw output around for debugging.
		return nil, fmt.Errorf("internal error: generated Go does not parse (%w); %s", ferr, dumpBadOutput([]byte(c.gout.bad+"\n// ---- tail ----\n"+c.out.String())))
	}
	opts.inputs = c.cacheInputs()
	opts.noteFinal(dynEvery)
	return formatted, nil
}

// sortedClasses returns classes in a stable emission order: prelude order
// first (as declared), then user classes.
func (c *Compiler) sortedClasses() []*Class {
	out := append([]*Class(nil), c.classList...)
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].File.isPrelude() && !out[j].File.isPrelude()
	})
	return out
}

// CompileWithWarnings is Compile plus the warnings collected.
func CompileWithWarnings(ctx context.Context, preludeFS fs.FS, mainName string, mainSrc []byte, loadPath ...string) ([]byte, []string, error) {
	return CompileFilesWithWarnings(ctx, preludeFS, []Source{{Name: filepath.Base(mainName), Src: mainSrc, Path: mainName}}, loadPath...)
}

// CompileFilesWithWarnings compiles several user files into one program, loaded in order (decision 84).
func CompileFilesWithWarnings(ctx context.Context, preludeFS fs.FS, sources []Source, loadPath ...string) ([]byte, []string, error) {
	if len(sources) == 0 {
		return nil, nil, errors.New("no Ruby files to compile")
	}
	opts := options{loadPath: loadPath}
	out, err := compile(ctx, preludeFS, sources, &opts)
	return out, opts.warnings, err
}

// CompileTestsSkipping is CompileFilesWithWarnings for a test suite that should run what compiles: each test_ method rugaroo cannot compile becomes a skip carrying the error, and is listed.
// seed, when not nil, carries inferred parameter types between compiles of nearly the same sources.
func CompileTestsSkipping(ctx context.Context, preludeFS fs.FS, sources []Source, seed *Inference) ([]byte, []string, []SkippedTest, error) {
	if len(sources) == 0 {
		return nil, nil, nil, errors.New("no Ruby files to compile")
	}
	opts := options{skipTests: true, seed: seed}
	out, err := compile(ctx, preludeFS, sources, &opts)
	return out, opts.warnings, opts.skipped, err
}

// loadPrelude parses and collects one prelude file. `require_relative` at
// its top level pulls in further files, in place, so emission order follows
// require order.
func (c *Compiler) loadPrelude(ctx context.Context, name string) {
	if c.loaded[name] {
		return
	}
	c.loaded[name] = true
	src, err := fs.ReadFile(c.preludeFS, name)
	if err != nil {
		panic(compileError{msg: fmt.Sprintf("prelude: %v", err)})
	}
	f, err := preludeFile(ctx, c.parser, name, src)
	if err != nil {
		panic(compileError{msg: err.Error()})
	}
	c.files = append(c.files, f)
	before := len(c.mainStmts) // a vendored file collected earlier may have its own
	c.collect(ctx, f)
	if len(c.mainStmts) > before {
		c.errorf(f, c.mainStmts[before], "prelude must not have top-level statements")
	}
}

// loadVendored loads a vendored gem's lib file from the prelude FS as user code (decision 328): the %x{} escape stays closed, extern
// signatures are compiled, dynamic calls warn, and its top-level statements run as a required file's would.
func (c *Compiler) loadVendored(ctx context.Context, name string) {
	if c.loaded[name] {
		return
	}
	c.loaded[name] = true
	src, err := fs.ReadFile(c.preludeFS, name)
	if err != nil {
		panic(compileError{msg: fmt.Sprintf("vendored gem: %v", err)})
	}
	var libs []string                                           // its own top-level `require "x"` lines: the require scan covers only the program's files
	root := strings.Join(strings.SplitN(name, "/", 3)[:2], "/") // vendored/<gem>
	for _, m := range vendoredRequire.FindAllSubmatch(src, -1) {
		// a file of the same gem (`require "sqlite3/database"`) is vendored too: loaded where MRI's require would load it
		if own := root + "/" + strings.TrimSuffix(string(m[1]), ".rb") + ".rb"; fileExists(c.preludeFS, own) {
			c.loadLibs(ctx, libs, false)
			libs = nil
			c.loadVendored(ctx, own)
			continue
		}
		libs = append(libs, string(m[1]))
	}
	c.loadLibs(ctx, libs, false)
	f, err := parseFile(ctx, c.parser, name, src, originUser)
	if err != nil {
		panic(compileError{msg: err.Error()})
	}
	c.files = append(c.files, f)
	c.userFiles = append(c.userFiles, f) // a user file, not a required one: its body is a file block before main's (no require site to splice it at)
	c.collect(ctx, f)
}

func fileExists(fsys fs.FS, name string) bool {
	_, err := fs.Stat(fsys, name)
	return err == nil
}

var vendoredRequire = regexp.MustCompile(`(?m)^require "([^"]+)"$`)

// preludeFiles caches each prelude file's parse for the process: the prelude is constant, a File is never written after parseFile, and under wasm Prism runs interpreted, where parsing it costs 2.5 s of a 5.5 s compile.
var preludeFiles sync.Map // name → *File

func preludeFile(ctx context.Context, p *parser.Parser, name string, src []byte) (*File, error) {
	if f, ok := preludeFiles.Load(name); ok {
		return f.(*File), nil
	}
	f, err := parseFile(ctx, p, name, src, originPrelude)
	if err != nil {
		return nil, err
	}
	preludeFiles.Store(name, f)
	return f, nil
}

// intOverflowComment is a source's `# int_overflow: mode` line (decision 372).
var intOverflowComment = regexp.MustCompile(`(?m)^# int_overflow: (\S+)\s*$`)

// loadIntOverflow loads Bignum when the flag or any file's comment says promote (decisions 372, 381).
func (c *Compiler) loadIntOverflow(ctx context.Context) {
	c.promote = c.env.IntOverflow == "promote" || slices.ContainsFunc(slices.Collect(maps.Values(c.parsed)), func(uf *File) bool { return uf.overflow == "promote" })
	if c.promote {
		c.loadPrelude(ctx, preludeLibs["__bignum"])
		for i := range c.verbatim { // unpack's unsigned 64-bit values past 2**63 are Bignums, as MRI's
			c.verbatim[i].code = strings.Replace(c.verbatim[i].code, rbUnpackBigRaise, "return rbBigOf(new(big.Int).SetUint64(u))", 1)
		}
	}
}

// rbUnpackBigRaise is rbUnpackBigU's body outside promote (prelude/go/pack.go).
const rbUnpackBigRaise = `panic(NewRangeError(Ref(String(strconv.FormatUint(u, 10) + " overflows Integer (64-bit; no Bignum)"))))`

// checkOverflowMode rejects a mode other than raise, wrap or promote ("" is raise).
func checkOverflowMode(where, mode string) string {
	if !slices.Contains([]string{"", "raise", "wrap", "promote"}, mode) {
		panic(compileError{msg: fmt.Sprintf("%s: %q is not raise, wrap or promote", where, mode)})
	}
	return mode
}

var intOps = map[string]token.Token{"Op_plus": token.ADD, "Op_minus": token.SUB, "Op_mul": token.MUL, "Op_neg": token.SUB}

// intMode is the overflow mode of the Integer arithmetic being compiled: its file's own comment, else the flag's.
func (f *fctx) intMode() string {
	if f.f != nil && f.f.overflow != "" {
		return f.f.overflow
	}
	return f.c.env.IntOverflow
}

// intOpCode writes Integer +, -, * and -@ in a file whose mode differs from the program's on wrapping: plain Go
// arithmetic in a wrap file, the checked helpers in a raise or promote file of a wrap program (decision 381).
func (f *fctx) intOpCode(m *Method, recv expr, args []ast.Expr) (ast.Expr, bool) {
	wrapFile, wrapProg := f.intMode() == "wrap", f.c.env.IntOverflow == "wrap"
	if wrapFile == wrapProg || m.Owner != f.c.classes["Integer"] || !isClass(recv.typ, "Integer") {
		return nil, false
	}
	op, ok := intOps[m.GoName]
	switch {
	case !ok:
		return nil, false
	case wrapFile && m.GoName == "Op_neg":
		return &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.SUB, X: xOf(recv)}}, true
	case wrapFile:
		var y ast.Expr = leaf(strings.Join(renderAll(args), ", ")) // an operator takes one argument; any other count stays as written
		if len(args) == 1 {
			y = args[0]
		}
		return &ast.ParenExpr{X: &ast.BinaryExpr{X: xOf(recv), Op: op, Y: y}}, true
	}
	return goCall("rbIntChecked"+strings.TrimPrefix(m.GoName, "Op_"), "", append([]ast.Expr{xOf(recv)}, args...)...), true
}

// classEvalSites are boot's class_eval call sites, known before any file is collected: a gem file the traced entry loads
// collects its class_eval before main's turn collects the evals (racc's do_parse, decision 427).
func (c *Compiler) classEvalSites(m *boot.Manifest) map[boot.Loc]bool {
	sites := map[boot.Loc]bool{}
	c.evalSources = map[boot.Loc][]boot.EvalInfo{}
	if m == nil {
		return sites
	}
	for _, e := range m.Evals {
		if l, ok := boot.ParseLoc(e.Caller); ok && e.Kind == "class_eval" && e.Self != "" {
			at := boot.Loc{File: c.real(l.File), Line: l.Line}
			sites[at] = true
			c.evalSources[at] = append(c.evalSources[at], e)
		}
	}
	return sites
}

// loadPreludeGo embeds prelude/go/*.go verbatim: pure Go with no self/param binding, so it skips Ruby parsing entirely.
// Each file is real Go (decision 154): its import block names the std packages its helpers use, which join stdImports,
// so the table only needs hand entries for `%x{}` bodies in .rb files.
func (c *Compiler) loadPreludeGo() {
	names, err := fs.Glob(c.preludeFS, "prelude/go/[a-z]*.go") // the embed pattern: a checkout on disk also holds the generated 0_stubs.go
	if err != nil {
		panic(compileError{msg: fmt.Sprintf("prelude: %v", err)})
	}
	sort.Strings(names)
	var imports []string
	for _, name := range names {
		src, err := fs.ReadFile(c.preludeFS, name)
		if err != nil {
			panic(compileError{msg: fmt.Sprintf("prelude: %v", err)})
		}
		body, line, fileImports, err := stripGoPackage(src)
		if err != nil {
			panic(compileError{msg: fmt.Sprintf("%s: %v", name, err)})
		}
		imports = append(imports, fileImports...) // every backend's, so the once-per-process table serves either lane
		if !c.goFileSelected(src) {
			continue
		}
		c.cPreamble += c.cgoPreamble(name, src)
		if c.env.IntOverflow == "wrap" {
			body = strings.Replace(body, "const rbIntWrap = false", "const rbIntWrap = true", 1) // decision 372
		}
		c.verbatim = append(c.verbatim, verbatim{srcPos: srcPos{&File{Name: name, origin: originPrelude}, line}, code: body})
	}
	preludeImports.Do(func() { mergeStdImports(stdImports, imports) })
}

// mergeStdImports adds each import to table under its last path element. A name the table already holds keeps its entry (the hand table wins); one held for a different path is returned, for TestPreludeImportsResolve to fail on.
func mergeStdImports(table map[string]string, imports []string) (collisions []string) {
	for _, imp := range imports {
		base := path.Base(imp)
		if cur, ok := table[base]; !ok {
			table[base] = imp
		} else if cur != imp {
			collisions = append(collisions, fmt.Sprintf("%s: table has %s, prelude/go imports %s", base, cur, imp))
		}
	}
	return collisions
}

// preludeImports guards the one-time merge of prelude/go's imports into stdImports: every compile runs loadPreludeGo
// before it reads the table, and Once orders those reads after the write.
var preludeImports sync.Once

// compileEnv is opts' environment with the modes checked; PreludeWhole's stays on purego and gc (decisions 426, 443).
func compileEnv(opts *options) envConfig {
	env := opts.env
	env.IntOverflow = checkOverflowMode("--int-overflow", env.IntOverflow)
	env.NilCheck = checkNilMode("--nil-check", env.NilCheck)
	env.UnionCheck = checkNilMode("--union-check", env.UnionCheck)
	env.RegexpCompile = checkRegexpMode("--regexp-compile", env.RegexpCompile)
	env.CGO = env.CGO && !opts.purego
	if !slices.Contains([]string{"", "gc", "tinygo"}, env.Compiler) {
		panic(compileError{msg: fmt.Sprintf("-compiler: %q is not gc or tinygo", env.Compiler)})
	}
	if opts.purego {
		env.Compiler = ""
	}
	return env
}

// goFileSelected evaluates a prelude/go file's //go:build line: rugaroo_prelude holds, rugaroo_cgo under --cgo, rugaroo_tinygo under -compiler tinygo (decisions 426, 443).
func (c *Compiler) goFileSelected(src []byte) bool {
	for line := range strings.Lines(string(src)) {
		if !constraint.IsGoBuild(line) {
			continue
		}
		expr, err := constraint.Parse(strings.TrimSpace(line))
		if err != nil {
			panic(compileError{msg: fmt.Sprintf("prelude: %v", err)})
		}
		return expr.Eval(func(tag string) bool {
			return tag == "rugaroo_prelude" || tag == "rugaroo_cgo" && c.env.CGO || tag == "rugaroo_tinygo" && c.env.Compiler == "tinygo"
		})
	}
	return true
}

// cgoPreamble is the comment above a file's `import "C"`, each `#include "x.h"` replaced by prelude/go/x.h, so the
// one emitted main.go carries the C (decision 426).
func (c *Compiler) cgoPreamble(name string, src []byte) string {
	f, err := goparser.ParseFile(token.NewFileSet(), name, src, goparser.ImportsOnly|goparser.ParseComments)
	if err != nil {
		panic(compileError{msg: fmt.Sprintf("%s: %v", name, err)})
	}
	var out strings.Builder
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.IMPORT || len(g.Specs) != 1 || g.Specs[0].(*ast.ImportSpec).Path.Value != `"C"` || g.Doc == nil {
			continue
		}
		for line := range strings.Lines(g.Doc.Text()) {
			hdr, ok := strings.CutPrefix(strings.TrimSpace(line), "#include \"")
			if !ok || !strings.HasSuffix(hdr, "\"") {
				out.WriteString(line)
				continue
			}
			text, err := fs.ReadFile(c.preludeFS, path.Join(path.Dir(name), strings.TrimSuffix(hdr, "\"")))
			if err != nil {
				panic(compileError{msg: fmt.Sprintf("%s: %v", name, err)})
			}
			out.Write(text)
		}
	}
	return out.String()
}

// stripGoPackage drops the file header, `package` clause and import block, keeping only what follows; line is where
// that remainder starts, for the //line directive. imports are the std packages the block named.
func stripGoPackage(src []byte) (string, int, []string, error) {
	fset := token.NewFileSet()
	f, err := goparser.ParseFile(fset, "", src, goparser.ImportsOnly)
	if err != nil {
		return "", 0, nil, fmt.Errorf("parse: %w", err)
	}
	end := f.Name.End()
	var imports []string
	for _, d := range f.Decls {
		end = d.End()
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			for _, s := range g.Specs {
				if p := strings.Trim(s.(*ast.ImportSpec).Path.Value, `"`); p != "C" { // cgo's pseudo-package: the preamble (cgoPreamble)
					imports = append(imports, p)
				}
			}
		}
	}
	off := fset.Position(end).Offset
	rest := string(src[off:])
	// emitProgram trims the leading blank lines, so the directive names the first non-blank line
	line := fset.Position(end).Line + strings.Count(rest[:len(rest)-len(strings.TrimLeft(rest, " \t\n"))], "\n")
	return rest, line, imports, nil
}

// requireRelative resolves `require_relative "x"` inside prelude file f.
func (c *Compiler) requireRelative(ctx context.Context, f *File, n *parser.CallNode) {
	args := callArgs(n)
	var str *parser.StringNode
	if len(args) == 1 {
		str, _ = args[0].(*parser.StringNode)
	}
	if str == nil {
		c.errorf(f, n, "require_relative needs a string literal")
	}
	target := path.Join(path.Dir(f.Name), str.Unescaped.Value)
	if !strings.HasSuffix(target, ".rb") {
		target += ".rb"
	}
	c.loadPrelude(ctx, target)
}

// userRequireRelative loads the file a user file's top-level
// `require_relative "x"` names (decision 130), as MRI does: by real path,
// once, its `__FILE__` that path. It returns nil when the file is already
// loaded.
func (c *Compiler) userRequireRelative(ctx context.Context, f *File, n *parser.CallNode) *File {
	args := callArgs(n)
	if len(args) != 1 {
		c.errorf(f, n, "require_relative needs a string literal")
	}
	str, ok := args[0].(*parser.StringNode)
	if !ok {
		c.errorf(f, n, "require_relative needs a string literal: rugaroo loads files at compile time")
	}
	target := relativeTarget(f, str.Unescaped.Value)
	if shadowedGemFile(target) != "" {
		return nil // the prelude lib the require scan loaded in its place
	}
	src, err := c.readUser(target)
	if err != nil {
		c.errorf(f, n, "cannot load such file -- %s", strings.TrimSuffix(target, ".rb"))
	}
	return c.loadUserFile(ctx, target, src)
}

// relativeTarget is the path `require_relative "name"` in user file f names: beside f, with `.rb` added.
func relativeTarget(f *File, name string) string {
	target := filepath.Join(filepath.Dir(f.path), filepath.FromSlash(name))
	if filepath.Ext(target) != ".rb" {
		target += ".rb"
	}
	return target
}

// userRequire loads the file a user file's top-level `require "x"` finds
// on the load path (-I, decision 131), as userRequireRelative does; ok is
// false when it names none, so the require is the prelude's to handle.
func (c *Compiler) userRequire(ctx context.Context, f *File, n *parser.CallNode) (*File, bool) {
	target := c.findRequire(f, n)
	if target == "" {
		return nil, false
	}
	src, err := c.readUser(target)
	if err != nil {
		c.errorf(f, n, "cannot load such file -- %s", strings.TrimSuffix(target, ".rb"))
	}
	return c.loadUserFile(ctx, target, src), true
}

// findRequire is the file `require "x"` names on the load path, the first
// -I directory holding x.rb, as MRI searches $LOAD_PATH; "" when none does.
func (c *Compiler) findRequire(f *File, n *parser.CallNode) string {
	if f.isPrelude() {
		return ""
	}
	args := callArgs(n)
	if len(args) != 1 {
		return ""
	}
	str, ok := args[0].(*parser.StringNode)
	if !ok {
		return ""
	}
	if t, ok := c.requireTargets[str.Unescaped.Value]; ok { // one stat per load-path dir per require was most of brew's gen syscalls
		return t
	}
	if c.requireTargets == nil {
		c.requireTargets = map[string]string{}
	}
	t := c.findRequireUncached(str.Unescaped.Value)
	c.requireTargets[str.Unescaped.Value] = t
	return t
}

func (c *Compiler) findRequireUncached(required string) string {
	name := filepath.FromSlash(required)
	if filepath.Ext(name) != ".rb" {
		name += ".rb"
	}
	dirs := c.loadPath
	first, _, _ := strings.Cut(required, "/")
	if !builtinLib(required) && !builtinLib(first) { // the prelude's lib wins over a gem's copy (base64, forwardable), as does a vendored gem's (sqlite3, its own `sqlite3/x` files too)
		dirs = append(slices.Clip(dirs), c.gemDirs...)
	} else if bundledGems[first] && preludeLibs[required] == "" && c.preludeFS != nil { // prism and prism/x, not the prism/prism backend
		dirs = append(slices.Clip(dirs), c.useBundled(first))
	}
	return c.disk.resolveOnPath(dirs, name)
}

// resolveOnPath is the file name (already `.rb`-suffixed, OS separators) names in dirs: an absolute name as itself, as MRI loads it, else its first match that stays inside its dir. The absent candidates before it are recorded too, as one created later shadows the match (decision 510).
func (d *disk) resolveOnPath(dirs []string, name string) string {
	if filepath.IsAbs(name) {
		dirs = []string{""}
	}
	for _, dir := range dirs {
		target := filepath.Join(dir, name)
		if dir != "" && !within(dir, target) { // `../x` climbs out of -I and the gem dirs
			continue
		}
		if d.isFile(target) {
			return target
		}
	}
	return ""
}

// loadUserFile parses and collects a required file, keyed by real path as
// MRI's loaded features are; nil when it is already loaded.
func (c *Compiler) loadUserFile(ctx context.Context, target string, src []byte) *File {
	path := c.real(target)
	if c.loaded[path] {
		return nil
	}
	c.loaded[path] = true
	uf := c.parsed[path] // scanRequires parsed it
	if uf == nil {
		var err error
		uf, err = c.parseSource(ctx, path, src)
		if err != nil {
			panic(compileError{msg: err.Error()})
		}
		uf.path = path
	}
	c.files = append(c.files, uf)
	c.userFiles = append(c.userFiles, uf)
	c.markRequired(uf)
	gem := c.gemFile(uf)
	if gem {
		c.gemDepth++
	}
	c.collect(ctx, uf)
	c.loadNestedRequires(ctx, uf)
	if gem {
		c.gemDepth--
		if c.gemDepth == 0 { // the gem a user file requires is in: what its load evaluated comes before the user's next statement
			c.loadComputedRequires(ctx, uf)
			c.collectGemEvals(ctx, false)
		}
	}
	return uf
}

// markRequired: uf's top level runs where a loadFile stands, not as a body of its own.
func (c *Compiler) markRequired(uf *File) {
	if c.required == nil {
		c.required = map[*File]bool{}
	}
	c.required[uf] = true
}

func (c *Compiler) noteBootLoaded(b *boot.Manifest) {
	if b == nil {
		return
	}
	c.bootLoaded = make(map[string]bool, len(b.LoadOrder))
	for _, p := range b.LoadOrder {
		p = c.real(p)
		c.bootLoaded[p] = true
		c.bootOrder = append(c.bootOrder, p)
	}
}

// loadNestedRequires compiles in the files a gem file requires inside a block or a method, when boot saw them load
// (redis-client's `register_driver(:ruby) { require "redis_client/ruby_connection"; RubyConnection }`): their
// load-time statements run after the file's own, and the require itself answers false (genInMethodRequire). One boot
// never ran names a file whose load nothing recorded, and stays an error.
func (c *Compiler) loadNestedRequires(ctx context.Context, uf *File) {
	if c.methodRequiresRuntime || !c.gemFile(uf) || len(c.bootLoaded) == 0 {
		return
	}
	walkNode(uf.Root, func(n parser.Node) (bool, bool) {
		call, ok := n.(*parser.CallNode)
		if !ok {
			return false, true
		}
		if prefix := c.computedRequire(uf, call); prefix != "" {
			c.computedRequires = append(c.computedRequires, computedSite{prefix, call})
			return false, true
		}
		target := c.nestedTarget(uf, call)
		if target == "" || !c.bootLoaded[target] {
			return false, true
		}
		if c.nestedRequired == nil {
			c.nestedRequired = map[string]bool{}
		}
		c.nestedRequired[target] = true
		if !c.loaded[target] {
			src, err := c.disk.readFile(target)
			if err != nil {
				panic(compileError{msg: err.Error()})
			}
			if nf := c.loadUserFile(ctx, target, src); nf != nil {
				c.addMainStmt(uf, &loadFile{call: call, file: nf})
			}
		}
		return false, true
	})
}

// computedSite is a gem's require of a name it builds behind a literal prefix.
type computedSite struct {
	prefix string
	call   *parser.CallNode
}

// computedRequire is the prefix of `require "roda/plugins/#{name}"`, or of `require_relative "pool/#{name}"` in a gem
// as the require name it means, "" for any other call.
func (c *Compiler) computedRequire(f *File, n *parser.CallNode) string {
	if n.Receiver != nil || n.Name != "require" && n.Name != "require_relative" {
		return ""
	}
	dir := ""
	if n.Name == "require_relative" {
		var ok bool
		if dir, ok = c.gemRelDir(f); !ok {
			return ""
		}
	}
	str, ok := firstArg(callArgs(n)).(*parser.InterpolatedStringNode)
	if !ok || len(str.Parts) == 0 {
		return ""
	}
	lit, ok := str.Parts[0].(*parser.StringNode)
	if !ok || !strings.Contains(lit.Unescaped.Value, "/") {
		return ""
	}
	return dir + lit.Unescaped.Value
}

// gemRelDir is the directory of a gem's file f as a require name spells it: `sequel/`, "" for a gem's lib itself.
func (c *Compiler) gemRelDir(f *File) (string, bool) {
	for _, dir := range c.gemDirs {
		rel, err := filepath.Rel(c.real(dir), filepath.Dir(c.real(f.path)))
		switch rel = filepath.ToSlash(rel); {
		case err != nil || rel == ".." || strings.HasPrefix(rel, "../"):
		case rel == ".":
			return "", true
		default:
			return rel + "/", true
		}
	}
	return "", false
}

// loadComputedRequires compiles in the files boot loaded under the prefix of a computed require of the gem uf just
// loaded (Roda's plugins, which the user's class body names after it), in boot's order; the require itself checks its
// name against them at run time (rbRequireComputed, decision 612).
func (c *Compiler) loadComputedRequires(ctx context.Context, uf *File) {
	for _, path := range c.bootOrder {
		if c.loaded[path] {
			continue
		}
		for _, site := range c.computedRequires { // a file loaded here may add its own
			if !c.underPrefix(path, site.prefix) {
				continue
			}
			src, err := c.disk.readFile(path)
			if err != nil {
				panic(compileError{msg: err.Error()})
			}
			c.gemDepth++ // one of the gem's own files, not a gem a user file requires
			nf := c.loadUserFile(ctx, path, src)
			c.gemDepth--
			if nf != nil {
				c.addMainStmt(uf, &loadFile{call: site.call, file: nf})
			}
			break
		}
	}
}

// underPrefix reports whether path is a gem file whose require name starts with prefix.
func (c *Compiler) underPrefix(path, prefix string) bool {
	return slices.ContainsFunc(c.gemDirs, func(dir string) bool {
		rel, err := filepath.Rel(c.real(dir), path)
		return err == nil && strings.HasPrefix(filepath.ToSlash(rel), prefix)
	})
}

// nestedTarget is the real path of the file a literal require names, "" for anything else.
func (c *Compiler) nestedTarget(f *File, n *parser.CallNode) string {
	if n.Receiver != nil || n.Name != "require" && n.Name != "require_relative" {
		return ""
	}
	target := ""
	if n.Name == "require" {
		target = c.findRequire(f, n)
	} else if str, ok := firstArg(callArgs(n)).(*parser.StringNode); ok {
		target = relativeTarget(f, str.Unescaped.Value)
	}
	if target == "" {
		return ""
	}
	return c.real(target)
}

// dumpBadOutput saves unparsable output for debugging in a fresh temp file (a fixed name follows a planted symlink and is shared by concurrent compiles) and says where, or why it could not.
func dumpBadOutput(raw []byte) string {
	f, err := os.CreateTemp("", "rugaroo-bad-output-*.go")
	if err != nil {
		return fmt.Sprintf("raw output not saved: %v", err)
	}
	_, werr := f.Write(raw)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Sprintf("raw output not saved to %s: %v", f.Name(), werr)
	}
	return "raw output written to " + f.Name()
}

// within reports whether p is dir or under it; a first element merely named `..foo` is inside, only `..` climbs out (ponytail: lexical, symlinks are followed as MRI's $LOAD_PATH does).
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// safeName is name fit for a `//line` directive and a `//` comment (a newline would land the rest as Go source); File.path keeps the real path for I/O.
func safeName(name string) string {
	if !strings.ContainsFunc(name, unsafeNameRune) && utf8.ValidString(name) {
		return name
	}
	return strings.Map(func(r rune) rune {
		if unsafeNameRune(r) || r == utf8.RuneError {
			return '_'
		}
		return r
	}, name)
}

func unsafeNameRune(r rune) bool {
	return r < 0x20 || (r >= 0x7f && r < 0xa0) || r == 0x2028 || r == 0x2029 || r == 0xfeff
}

// realPath is name absolute with symlinks resolved, as MRI keys loaded features; name itself when that fails.
// real is realPath, remembered for this compile: the require scan and loader resolve the same files many times.
func (c *Compiler) real(name string) string {
	if r, ok := c.realPaths[name]; ok {
		return r
	}
	if c.realPaths == nil {
		c.realPaths = map[string]string{}
	}
	r := c.disk.realPath(name)
	c.realPaths[name] = r
	return r
}

func realPath(name string) string {
	p, err := filepath.Abs(name)
	if err != nil {
		return name
	}
	if r, ok := realPaths.Load(p); ok {
		return r.(string) //nolint:forcetypeassert // only strings are stored
	}
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return p
	}
	realPaths.Store(p, r)
	return r
}

// realPaths memoizes realPath's resolved paths for the process: a traced compile resolves each boot branch's file
// once per pass, five passes (decision 303). A path that does not resolve yet is not cached.
var realPaths sync.Map

// warn records a warning once, with its source position.
func (c *Compiler) warn(f *File, n parser.Node, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if n != nil { // a nil node's message carries its own position, as errorf's
		msg = srcPos{f, f.shownLine(n.GetLocation().StartOffset)}.String() + ": " + msg
	}
	c.addWarning(f, msg)
}

// addWarning records msg once, unless it is gem code's.
func (c *Compiler) addWarning(f *File, msg string) {
	if c.gemFile(f) && !c.env.GemWarnings { // not the user's to act on: gem code is compiled leniently (decision 173)
		return
	}
	if c.warned[msg] {
		return
	}
	c.warned[msg] = true
	c.Warnings = append(c.Warnings, msg)
}

// dropWarnings forgets the warnings after the first n, for a re-run pass.
func (c *Compiler) dropWarnings(n int) {
	for _, w := range c.Warnings[n:] {
		delete(c.warned, w)
	}
	c.Warnings = c.Warnings[:n]
}

// noteDyn asks for dynamic wrappers of a method name.
func (c *Compiler) noteDyn(name string) {
	if c.dynSeen[name] {
		return
	}
	c.dynSeen[name] = true
	c.dynNames = append(c.dynNames, name)
	c.noteDyn("method_missing")
}

// noteRespond asks for a run-time respond_to? check of a method name.
func (c *Compiler) noteRespond(name string) {
	if c.respondSeen[name] {
		return
	}
	c.respondSeen[name] = true
	c.respondNames = append(c.respondNames, name)
	c.noteDyn("respond_to_missing?")
}

// phaseTimer reports each phase's duration to stderr when RUGAROO_TIMING is set: where a compile spends its time, natively or as wasm.
func phaseTimer(timing bool) func(string) {
	if !timing {
		return func(string) {}
	}
	last := time.Now()
	return func(name string) {
		now := time.Now()
		fmt.Fprintf(os.Stderr, "rugaroo: %-8s %6dms\n", name, now.Sub(last).Milliseconds())
		last = now
	}
}

// readUser reads a user file to compile.
func (c *Compiler) readUser(target string) ([]byte, error) {
	data, err := c.disk.readFile(target)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", target, err)
	}
	if c.methodRequiresRuntime && bundlerStandalone(target, data) {
		return nil, nil // its $LOAD_PATH is the trace's, resolved at compile time; the rest shims RubyGems (decision 296)
	}
	return data, nil
}

// bundlerStandalone is the setup.rb `bundle install --standalone` writes: RubyGems shims and $LOAD_PATH entries only.
func bundlerStandalone(path string, data []byte) bool {
	return strings.HasSuffix(path, "/bundler/setup.rb") && bytes.Contains(data, []byte("\n$:.unshift File.expand_path("))
}

// parseDelegators keys def_delegators' names by call site; a key with no line never matched a call.
func parseDelegators(m map[string][]string) map[boot.Loc][]string {
	out := make(map[boot.Loc][]string, len(m))
	for site, names := range m {
		if l, ok := boot.ParseLoc(site); ok {
			out[l] = names
		}
	}
	return out
}

// addPkgVar declares a package-level var once.
func (c *Compiler) addPkgVar(decl string) { c.pkgVars[decl] = true }

// widenChain reports a pass that runs again when it widens a parameter (decision 480).
func (o *options) widenChain() bool {
	return o.WidenRedo < maxWidenRedo
}

// retryGeneric is decision 503: a program that does not compile is compiled again with its disagreeing parameters as type
// parameters, kept only when that compiles; what compiles is as it was.
func retryGeneric(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options,
	compile func(context.Context, fs.FS, []Source, *options, bool) ([]byte, error), out []byte, err error,
) ([]byte, error) {
	var failed compileError
	cands := genericCandidates(opts)
	if !errors.As(err, &failed) || len(cands) == 0 {
		return out, err
	}
	opts.Generic, opts.skipped = cands, nil
	defer func() { opts.Generic = nil }()
	gout, gerr := compile(ctx, preludeFS, sources, opts, false)
	if gerr != nil {
		return out, err
	}
	return gout, nil
}
