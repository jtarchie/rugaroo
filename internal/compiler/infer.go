package compiler

import (
	"errors"
	"fmt"
	"go/ast"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Parameter types from use (decision 146). A def parameter with no
// annotation takes the join of what the program passes it. A compile that
// meets one first aborts (errNeedInfer); compile then runs rounds in which
// such parameters are untyped and every user body is dry-run to record the
// arguments' types, each round typing what the last one learned, until
// nothing changes. The final compile uses the types; a parameter no call
// types keeps the missing-annotation error, and a call whose argument does
// not join the earlier ones (in source order) fails at that call, as a
// mismatch does against an annotation.

var (
	errNeedInfer  = errors.New("parameter types to infer")
	errInferRound = errors.New("inference round done")
)

// Inference carries parameter types from use from one compile to the next
// of nearly the same sources (cmd/rubyspec recompiles after each cut): a
// compile starts from them, and runs no rounds while they still cover every
// untyped parameter.
type Inference struct{ inf *inference }

// NewInference is an empty Inference.
func NewInference() *Inference { return &Inference{} }

// needInfer is the panic that aborts a compile meeting an untyped parameter before inference ran.
type needInfer struct{}

// inference is what the rounds learned: each parameter key's type, from
// the last round's compile (rehome moves it into the next one's classes).
type inference struct {
	types    map[pendingKey]Type
	callRecv map[*parser.CallNode]Type // the settled graph's receiver types, for the compile that follows (decision 509)
	recvKey  map[string]Type           // the same by callKey: a file whose tree a pass rewrote is parsed again (decision 583)
	seen     *tgRecord                 // RUGAROO_CODEGEN_CHECK: the last solve's node values, callees and slots
	recvAt   map[string]Type           // a cache hit's: what the cold final pass found, by callKey, as its nodes are another process's
	recvUsed map[string]Type           // the final pass's lookups that found a type (a re-parsed file's calls, a Struct's generated members, find none), for the cache
	recvMiss map[string]bool           // and those that did not
	recvBad  bool                      // a key both found and missed, or found two types: the cache could not answer as the pass did
	noUnion  map[pendingKey]bool       // parameters whose union type broke their method's body: joined without unions from then on (decision 150)
	fresh    map[pendingKey]bool       // parameters the last solve gave an Array literals' element union (decision 538)
	noFresh  map[pendingKey]bool       // and those a failed final pass demoted: their p: join from then on
	none     map[pendingKey]bool       // pending in the last round and typed by no call: a seeded compile reports them without rounds
	noDrop   map[pendingKey]bool       // still untyped when rounds converged with its method's untyped returns dropped: no longer dropped (decision 383)
	from     map[pendingKey]string     // the first call each type came from, file:line, for a mismatch's message
	hardAny  map[pendingKey]bool       // a method (by its first pending parameter) that returned untyped with every parameter typed: its result is never provisional again (decision 466)
	why      map[pendingKey]string     // RUGAROO_UNTYPED_REPORT: the rule that decided each key in the last round, and the uses it read (noteWhy)
	changed  bool
	// resolved: the rounds reached their fixed point with not-known-yet values (RUGAROO_INFER_UNKNOWN); what is still
	// not known is untyped from here on, and the rounds go on so a typed parameter such a value reaches is untyped too
	resolved bool
	// settling: the step between. The rounds first run with types only (an untyped result is dropped: it may be a
	// value whose type arrives a round later), then, at that fixed point, with untyped results kept while values
	// may still be not known yet (a parameter that really is untyped now makes its calls dynamic, and those calls'
	// arguments type what only they reach: liquid's Tag#render(context)), and last resolved
	settling bool
	// procAlias: lambda literals one slot holds (`@xfrm = flag ? @plain : @skip`), each mapped to the first of them in
	// source order. During the not-known-yet rounds they share that one's parameter keys, so every call types them
	// alike and the slot holds one Go func type, not a union of two that only a dynamic call can call
	procAlias    map[lambdaSrc]lambdaSrc
	graphForce   map[pendingKey]bool // RUGAROO_TYPEGRAPH=only: parameters a failed method made untyped (graphRepair)
	graphRepairs int
	// noOptStore: parameters whose container elements stay what callers pass under --nil-check=runtime (decision 537)
	noOptStore      map[pendingKey]bool
	optStoreRepairs int
	voidOpen        map[pendingKey]bool // whether each method annotated void or nil answers what its bodies do, as its value is read (decision 630)
	graphUnions     bool                // the last graph solve typed a user parameter as a union
	graphShapes     bool                // and gave a parameter a record shape (infer_record.go)
	// mixed: user parameters a call passes a container holding untyped that their type cannot hold (mixedRepair, decision 526)
	mixed        map[pendingKey]bool
	mixedRepairs int
	mixable      []pendingKey        // the parameters the last solve would widen for them (mixedRetry)
	unfit        []pendingKey        // and those whose literal argument did not compile as their type
	graphKeep    map[pendingKey]Type // and those a final pass widened (widenRedo), kept over the next solve
}

// awaited is the type of a slot no call has typed: not known yet while a round may still type it, else untyped.
func (c *Compiler) awaited(how pendingOutcome) TAny {
	return TAny{Unknown: how == pendRound && c.unknownNow()}
}

// notKnownYet marks a value of a not-known-yet type provisional: it widens and declares nothing this round.
func notKnownYet(val expr) expr {
	val.provisional = val.provisional || isUnknown(val.typ)
	return val
}

// procSrc is the lambda whose parameter keys src's lambda reads and its calls write, in a not-known-yet round.
func (c *Compiler) procSrc(src lambdaSrc) lambdaSrc {
	if c.infer == nil || !c.round || !c.env.InferUnknown {
		return src
	}
	for {
		to, ok := c.infer.procAlias[src]
		if !ok {
			return src
		}
		src = to
	}
}

// aliasProcs notes two lambda literals of one arity joined into one value (procAlias).
func (f *fctx) aliasProcs(a, b Type) {
	if a == nil || b == nil {
		return
	}
	fa, ok1 := stripOpt(a).(TFunc)
	fb, ok2 := stripOpt(b).(TFunc)
	c := f.c
	if !ok1 || !ok2 || c.infer == nil || !c.round || !c.env.InferUnknown || len(fa.Params) != len(fb.Params) || fa.Rest != fb.Rest {
		return
	}
	if fa.Src == "" || fb.Src == "" || fa.Src.storedBlock() || fb.Src.storedBlock() {
		return
	}
	x, y := c.procSrc(fa.Src), c.procSrc(fb.Src)
	if x == y {
		return
	}
	if y < x {
		x, y = y, x
	}
	if c.infer.procAlias == nil {
		c.infer.procAlias = map[lambdaSrc]lambdaSrc{}
	}
	c.infer.procAlias[y], c.infer.changed = x, true
}

// plainRounds: the not-known-yet rounds need none of the per-shape exemptions of decisions 358, 383 and 466 (gate 1 of
// docs/research/inference-2026-11.md).
func (c *Compiler) plainRounds() bool {
	return c.env.InferUnknown
}

// unknownNow reports a round in which a value no call has typed is "not known yet" instead of untyped.
// So is ivar discovery's walk over the classes, in any compile: a method read there before the class that declares its
// ivars has been walked answers "not known yet", not an untyped value that would declare the reader's ivars untyped.
func (c *Compiler) unknownNow() bool {
	return c.env.InferUnknown && (c.discovering || c.round && (c.infer == nil || !c.infer.resolved))
}

// pendingParam is a parameter whose type comes from use: its key across compiles, and its name for messages.
type pendingParam struct {
	key  pendingKey
	name string
}

// paramUse is one argument passed to a pending parameter.
type paramUse struct {
	typ     Type
	file    *File
	off     int
	anyRest bool   // a gem's untyped value into a rest parameter: its elements are anything (decision 253)
	widen   bool   // a gem's untyped value into an overridden method: the parameter is untyped (decision 324)
	dyn     bool   // a gem's dynamic call by this name, which may reach another class's method of that name (decision 331)
	why     string // RUGAROO_UNTYPED_REPORT: the root of an untyped argument (untypedWhy)
}

// pendingKey names, stably across compiles, a parameter typed from use (decisions 146, 277): the key of its
// recorded arguments and of its inferred type. Its text is printed by RUGAROO_INFER_DEBUG and quoted in warnings, so
// it is built only by the constructors below.
type pendingKey string

// paramKey is def m's parameter name.
func paramKey(m *Method, name string) pendingKey {
	owner := ""
	if m.Owner != nil { // one template's defs in several classes (concurrent-ruby's attr_atomic class_eval) share a position (decision 253)
		owner = m.Owner.Name + "#"
	}
	return pendingKey(m.File.posKey(m.Node.Location.StartOffset) + owner + name)
}

// yieldKey is the i-th value def m yields to its block.
func yieldKey(m *Method, i int) pendingKey { return paramKey(m, "&"+strconv.Itoa(i)) }

// selfKey is the self of def m's block once it escapes (decision 164).
func selfKey(m *Method) pendingKey { return paramKey(m, "&self") }

// lambdaSrc names a lambda literal typed from its calls: the prefix of its parameters' keys.
type lambdaSrc string

// blockSrcAt is the unannotated def's &block parameter at offset off of f (decision 307): its Proc's calls record
// each argument by position, and their count under argc.
func blockSrcAt(f *File, off int) lambdaSrc { return lambdaSrc(f.posKey(off) + "&") }

func (s lambdaSrc) storedBlock() bool { return strings.HasSuffix(string(s), "&") }

func (s lambdaSrc) argc(n int) pendingKey { return pendingKey(string(s) + "n" + strconv.Itoa(n)) }

// typeStoredBlock types an unannotated def's &block from the calls of the Proc it became (`@order = block`, then
// `@order[a, b]`): when every call passed the same count, the block takes those parameters, each the join of what
// was passed there (untyped where nothing typed it), in place of decision 183's `(*untyped)`. Its result stays
// untyped. In a round, or with no calls, it stays variadic.
func (c *Compiler) typeStoredBlock(b *BlockSig) {
	if b == nil || b.Src == "" || c.infer == nil || c.round && !c.env.InferUnknown {
		return
	}
	n := -1
	for k := range maxStoredBlockArgs + 1 {
		if _, ok := c.infer.types[b.Src.argc(k)]; ok {
			if n >= 0 {
				return // calls disagree on the count: a Proc takes any, so it stays variadic
			}
			n = k
		}
	}
	if n <= 0 || n > maxStoredBlockArgs { // none, or a splat or more than this many: any count
		return
	}
	ps := make([]Type, n)
	for i := range ps {
		ps[i] = TAny{}
		if t, ok := c.infer.types[b.Src.arg(i)]; ok && !isNil(t) {
			ps[i] = c.rehome(t)
		}
	}
	b.Params, b.Rest = ps, false
}

const maxStoredBlockArgs = 8

// lambdaSrcAt is the lambda literal at offset off of f.
func lambdaSrcAt(f *File, off int) lambdaSrc { return lambdaSrc(f.posKey(off) + "#") }

// arg is the lambda's i-th parameter.
func (s lambdaSrc) arg(i int) pendingKey { return pendingKey(string(s) + strconv.Itoa(i)) }

// posKey is a source position as file:line:column:, which a rewrite that
// keeps lines (cmd/rubyspec's) keeps too, unlike a byte offset.
func (f *File) posKey(off int) string {
	path := f.path
	if path == "" {
		path = f.Name
	}
	ln := f.line(off)
	return path + ":" + strconv.Itoa(ln) + ":" + strconv.Itoa(off-f.lines[ln-1]) + ":"
}

// pendingOutcome is how a pending key stands in this compile (pendingType).
type pendingOutcome int

const (
	pendTyped pendingOutcome = iota // the last round's type
	pendRound                       // untyped: this round's calls will teach it
	pendGem                         // a gem's, no typed call reached it (decision 169): only a dynamic call can
	pendNone                        // the rounds ran and no call typed it: the caller reports or defaults it
)

// pendingType is the one state machine every inferred-from-use key goes through (parameter, yield, lambda
// argument, escaped self): the last round's type if any; else untyped during a round; else the abort that runs
// the rounds; else, once they ran, a gem's untyped or the caller's own say. The type is set only for pendTyped.
func (c *Compiler) pendingType(key pendingKey, file *File) (Type, pendingOutcome) {
	c.noteRead(key)
	if c.infer != nil {
		if t, ok := c.infer.types[key]; ok {
			return c.rehome(t), pendTyped
		}
	}
	switch {
	case c.round:
		return nil, pendRound
	case !c.inferDone && (c.infer == nil || !c.infer.none[key]):
		panic(needInfer{})
	case c.pruneGems && c.gemFile(file):
		return nil, pendGem
	}
	return nil, pendNone
}

// resolvePending types a parameter that has no annotation (resolveMethod).
func (c *Compiler) resolvePending(m *Method, prm *Param, pp pendingParam) {
	if hookNames[m.Name] && c.gemFile(m.File) { // a gem hook's base is whichever class or module includes, extends or inherits (decision 241)
		prm.Type = TAny{}
		return
	}
	prm.Pending = pp.key
	c.notePending(pp.key)
	t, how := c.pendingType(pp.key, m.File)
	switch {
	case how == pendTyped:
		prm.Type = t
		if isNil(prm.Type) && c.pruneGems && c.gemFile(m.File) { // a gem's adapters and dynamic calls pass it what no typed call did
			prm.Type = TAny{}
		}
	case how != pendNone: // learned from this round's calls, or only a dynamic call can reach it (decision 169)
		prm.Type = c.awaited(how)
	case m.attrWriter, m.Owner != nil && m.Owner.isTemplate(): // a template's body is never compiled: its instances' are (decision 308)
		prm.Type = TAny{}                 // an attr writer no call types: only a dynamic call can reach it (decision 179)
		prm.UncalledWriter = m.attrWriter // until discovery gives it its ivar's type (decision 445)
	default: // untyped, as a gem def's: only a dynamic call (send, a hook, an untyped receiver) can pass it anything (decision 183)
		c.warn(m.File, m.Node, "method %s's parameter %s is untyped: no call in the program gives it a type (`# @rbs %s: T` for static calls; decision 183)", m.Name, strings.TrimLeft(pp.name, "*"), pp.name)
		prm.Type = TAny{}
	}
}

// yieldValueUsed reports whether a yield in m's body is not a statement of its own (`out << yield`): the block's value
// is then used, so it returns untyped rather than void (decision 183). With tailUsed (gem code), so is a yield whose
// value the method returns (`@lock.synchronize { yield }` last, decision 226).
func yieldValueUsed(body parser.Node, tailUsed bool, ampDefs, answers map[string]bool) bool {
	used := false
	valueBlocks := map[parser.Node]bool{} // blocks whose callee takes their value: `Array.new(n) { |i| yield i }` (matrix's build, decision 414)
	anyNode(body, func(x parser.Node) bool {
		if c, ok := x.(*parser.CallNode); ok && c.Block != nil && (takesBlockValue(c) || ampDefs[c.Name]) {
			valueBlocks[c.Block] = true
		}
		return false
	})
	var walk func(parser.Node, bool, bool)
	walk = func(x parser.Node, stmt, tail bool) {
		if x == nil || opensScope(x) {
			return
		}
		if valueBlocks[x] {
			for _, ch := range x.CompactChildNodes() {
				walk(ch, true, true) // the body's last statement is the callee's value
			}
			return
		}
		switch x := x.(type) {
		case *parser.CallNode:
			if b, ok := x.Block.(*parser.BlockNode); ok && answers[x.Name] { // its value is its block's: `def sync = @mutex.synchronize { yield }`
				walk(x.Receiver, false, tail)
				walk(b.Body, stmt, tail)
				return
			}
		case *parser.DefinedNode:
			return
		case *parser.YieldNode:
			if !stmt || tail {
				used = true
			}
		case *parser.StatementsNode: // the last statement is in the body's own position: `found = (c ? yield : true)` uses it
			for i, ch := range x.Body {
				last := i == len(x.Body)-1
				walk(ch, stmt || !last, tail && last)
			}
			return
		case *parser.BlockNode, *parser.LambdaNode:
			tail = false // a block's value goes to its callee (each drops it), not to the method's caller
			stmt = true  // its body's value is the callee's business
		case *parser.WhileNode, *parser.UntilNode:
			stmt = true // a loop body's value is dropped
		}
		control := false
		switch x.(type) {
		case *parser.IfNode, *parser.UnlessNode, *parser.ElseNode, *parser.CaseNode, *parser.WhenNode, *parser.InNode,
			*parser.BeginNode, *parser.RescueNode, *parser.EnsureNode, *parser.ParenthesesNode,
			*parser.BlockNode, *parser.LambdaNode, *parser.WhileNode, *parser.UntilNode:
			control = true
		}
		for _, ch := range x.CompactChildNodes() {
			switch ch.(type) {
			case *parser.StatementsNode, *parser.ElseNode, *parser.WhenNode, *parser.InNode, *parser.RescueNode, *parser.EnsureNode:
				if control { // a branch body is where its node is: a statement `if` leaves its arms' values unused
					walk(ch, stmt, tail)
					continue
				}
			}
			walk(ch, false, tail)
		}
	}
	walk(body, true, tailUsed)
	return used
}

// blockValueTaken are the core methods that use their block's value (a constructor's `new` included: Array.new, Hash.new).
var blockValueTaken = map[string]bool{"map": true, "collect": true, "flat_map": true, "collect_concat": true, "select": true,
	"filter": true, "reject": true, "filter_map": true, "find": true, "detect": true, "find_index": true, "sort_by": true,
	"min_by": true, "max_by": true, "group_by": true, "partition": true, "sum": true, "count": true, "any?": true, "all?": true,
	"none?": true, "one?": true, "inject": true, "reduce": true, "to_h": true, "uniq": true, "take_while": true,
	"drop_while": true, "new": true, "fetch": true, "map!": true, "collect!": true, "select!": true, "reject!": true,
	"keep_if": true, "delete_if": true, "sort": true, "min": true, "max": true, "sum_by": true, "then": true, "yield_self": true,
	"fill": true, "sub": true, "gsub": true, "bsearch": true, "bsearch_index": true, "index": true, "rindex": true, "find_all": true,
	"each_with_object": false, "minmax_by": true, "chunk_while": true, "slice_when": true, "sort!": true, "sort_by!": true, "uniq!": true, "tally_by": true,
	"filter!": true, "transform_values": true, "transform_values!": true, "transform_keys": true, "transform_keys!": true, "merge": true, "merge!": true, "update": true, "match": true,
	"grep": true, "grep_v": true, "slice_before": true, "slice_after": true, "chunk": true, "minmax": true, "rfind": true, "classify": true, "divide": true,
	"sub!": true, "gsub!": true, "to_set": true}

// takesBlockValue is blockValueTaken by the call: `map.with_index { }` maps, `each.with_index { }` drops.
func takesBlockValue(c *parser.CallNode) bool {
	if c.Name == "with_index" {
		r, ok := c.Receiver.(*parser.CallNode)
		return ok && blockValueTaken[r.Name]
	}
	return blockValueTaken[c.Name]
}

// answersBlock are the core methods whose value is their block's; blockAnswerers adds the program's own.
var answersBlock = []string{"synchronize", "open", "catch", "timeout", "chdir", "handle_interrupt", "mktmpdir"}

// blockDropped are the core methods, beside each and its kin, that drop their block's value: a class's own def of that name may end in a yield, and
// a call by that name is as likely core's.
var blockDropped = map[string]bool{"reverse_each": true, "times": true, "upto": true, "downto": true, "step": true, "loop": true, "cycle": true, "tap": true}

// blockAnswerers is the names of the methods that answer what their block answers: answersBlock, and each def of the program or its gems whose
// last value is its yield's, straight or through another of them (`def redis = POOL.with { |c| yield c }`). A yield last in a block passed to
// one is that call's value, not a dropped one (decision 624).
func (c *Compiler) blockAnswerers() map[string]bool {
	if c.blockAnswers != nil {
		return c.blockAnswers
	}
	c.blockAnswers = map[string]bool{}
	for _, n := range answersBlock {
		c.blockAnswers[n] = true
	}
	var defs []*parser.DefNode
	for _, f := range c.userFiles {
		anyNode(f.Root, func(x parser.Node) bool {
			if d, ok := x.(*parser.DefNode); ok && d.Body != nil && !strings.HasPrefix(d.Name, "each") && !blockDropped[d.Name] && !blockValueTaken[d.Name] {
				defs = append(defs, d)
			}
			return false
		})
	}
	for again := true; again; {
		again = false
		for _, d := range defs {
			if !c.blockAnswers[d.Name] && answersYield(d.Body, c.blockAnswers) {
				c.blockAnswers[d.Name], again = true, true
			}
		}
	}
	return c.blockAnswers
}

// answersYield reports whether n's value may be a yield's: its last statement, through branches, begin and the blocks of answers' methods.
func answersYield(n parser.Node, answers map[string]bool) bool {
	switch n := n.(type) {
	case *parser.YieldNode:
		return true
	case *parser.CallNode:
		b, ok := n.Block.(*parser.BlockNode)
		return ok && answers[n.Name] && b.Body != nil && answersYield(b.Body, answers)
	case *parser.StatementsNode:
		return len(n.Body) > 0 && answersYield(n.Body[len(n.Body)-1], answers)
	case *parser.BeginNode:
		if n.ElseClause != nil {
			return answersYield(n.ElseClause, answers)
		}
		return n.Statements != nil && answersYield(n.Statements, answers)
	case *parser.IfNode, *parser.UnlessNode, *parser.ElseNode, *parser.CaseNode, *parser.WhenNode, *parser.ParenthesesNode:
		for _, ch := range n.CompactChildNodes() {
			if answersYield(ch, answers) {
				return true
			}
		}
	}
	return false
}

// ampBlockDefs is the names of the user program's defs that keep their block as a named `&param` and hand it
// to a callee that uses its value (forwardsBlockToValue), so a yield in a block passed to one is a used value (decision 595).
func (c *Compiler) ampBlockDefs() map[string]bool {
	if c.ampDefs == nil {
		c.ampDefs = map[string]bool{}
		for _, f := range c.userFiles {
			if c.gemFile(f) {
				continue
			}
			anyNode(f.Root, func(x parser.Node) bool {
				if d, ok := x.(*parser.DefNode); ok && d.Parameters != nil && d.Body != nil {
					if b := amperParam(d.Parameters); b != nil && b.Name != nil && forwardsBlockToValue(d.Body, *b.Name) {
						c.ampDefs[d.Name] = true
					}
				}
				return false
			})
		}
	}
	return c.ampDefs
}

// forwardsBlockToValue reports whether body passes its block parameter blk (`&blk`) to a call that uses the block's
// value: a core method of blockValueTaken, or a send/__send__/public_send, whose callee may be one (decision 595). A def
// that only hands its block to `each` keeps a caller's `{ yield }` block a statement, so that caller stays a Go iterator.
func forwardsBlockToValue(body parser.Node, blk string) bool {
	return anyNode(body, func(x parser.Node) bool {
		cn, ok := x.(*parser.CallNode)
		if !ok {
			return false
		}
		ba, ok := cn.Block.(*parser.BlockArgumentNode)
		if !ok {
			return false
		}
		if r, ok := ba.Expression.(*parser.LocalVariableReadNode); !ok || r.Name != blk {
			return false
		}
		switch cn.Name {
		case "send", "__send__", "public_send":
			return true
		}
		return takesBlockValue(cn)
	})
}

// callValueUsed reports a call named name (with a block, if withBlock) somewhere in the program's own files whose value is used
// (not a statement of its own; a def's or block's last statement counts as used): only then is a def's tail yield or
// tail core each its value, as MRI's, and a def that only yields otherwise stays a Go iterator (decision 365).
func (c *Compiler) callValueUsed(name string, withBlock bool) bool {
	if c.valueCalls == nil {
		c.valueCalls = map[string]int{}
		for _, f := range c.programCode() {
			if !c.gemFile(f) {
				callsUsed(f.Root, c.valueCalls)
			}
		}
	}
	return c.valueCalls[name] > 1 || !withBlock && c.valueCalls[name] > 0
}

// callsUsed records each call's name in n whose value is used: 2 for a call with a block, else 1; a super whose value is
// used for more than the method's own as "super" and its def's name.
func callsUsed(n parser.Node, used map[string]int) {
	var walk func(parser.Node, bool, bool)
	def := ""
	walk = func(x parser.Node, stmt, tail bool) {
		switch x := x.(type) {
		case nil:
			return
		case *parser.SuperNode, *parser.ForwardingSuperNode:
			if !stmt {
				used["super "+def] = 1
			}
		case *parser.CallNode:
			if !stmt || tail {
				used[x.Name] = max(used[x.Name], map[bool]int{true: 2, false: 1}[x.Block != nil])
			}
		case *parser.StatementsNode:
			for i, ch := range x.Body {
				last := i == len(x.Body)-1
				walk(ch, stmt || !last, tail && last)
			}
			return
		case *parser.DefNode, *parser.BlockNode, *parser.LambdaNode: // their value may be used: their last statement's is
			stmt, tail = true, true
		case *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode, *parser.WhileNode, *parser.UntilNode:
			stmt, tail = true, false
		}
		if d, ok := x.(*parser.DefNode); ok {
			outer := def
			def = d.Name
			defer func() { def = outer }()
		}
		control := false
		switch x.(type) {
		case *parser.IfNode, *parser.UnlessNode, *parser.ElseNode, *parser.CaseNode, *parser.WhenNode, *parser.InNode,
			*parser.BeginNode, *parser.RescueNode, *parser.EnsureNode, *parser.ParenthesesNode, *parser.DefNode,
			*parser.BlockNode, *parser.LambdaNode, *parser.WhileNode, *parser.UntilNode, *parser.ClassNode, *parser.ModuleNode,
			*parser.SingletonClassNode, *parser.ProgramNode:
			control = true
		}
		for _, ch := range x.CompactChildNodes() {
			switch ch.(type) {
			case *parser.StatementsNode, *parser.ElseNode, *parser.WhenNode, *parser.InNode, *parser.RescueNode, *parser.EnsureNode:
				if control {
					walk(ch, stmt, tail)
					continue
				}
			}
			walk(ch, false, tail)
		}
	}
	walk(n, true, false)
}

// splatYields reports a body with a yield that passes a splat, `yield(*xs)`: its block takes any count.
func splatYields(body parser.Node) bool {
	found := false
	walkNode(body, func(x parser.Node) (bool, bool) {
		if opensScope(x) || isDefined(x) {
			return false, false
		}
		if y, ok := x.(*parser.YieldNode); ok && y.Arguments != nil && slices.ContainsFunc(y.Arguments.Arguments, isSplat) {
			found = true
		}
		return false, true
	})
	return found
}

// yieldShape is the block an unannotated def yields to: how many values
// each yield passes (all must agree), and whether block_given? makes it
// optional. ok is false for a def that does not yield, or names its block.
func (c *Compiler) yieldShape(m *Method) (n int, optional, ok bool) {
	if m.Node == nil || m.Node.Body == nil || m.BlockParam != "" {
		return 0, false, false
	}
	n = -1
	agree := true
	if splatYields(m.Node.Body) { // `yield(*args)`, user or gem code: a *rest block (decisions 363, 497)
		n = 1 // the *rest (decision 363)
		walkNode(m.Node.Body, func(x parser.Node) (bool, bool) {
			if c, ok := x.(*parser.CallNode); ok && c.Receiver == nil && c.Name == "block_given?" {
				optional = true
			}
			return false, !opensScope(x)
		})
		return n, optional, true
	}
	walkNode(m.Node.Body, func(x parser.Node) (bool, bool) {
		if opensScope(x) {
			return false, false
		}
		switch x := x.(type) {
		case *parser.YieldNode:
			k := 0
			if x.Arguments != nil {
				k = len(x.Arguments.Arguments)
			}
			if n >= 0 && k != n && agree {
				agree = false // reported at this yield when the body compiles, not at link, where it would stop every round
				m.yieldDisagree = fmt.Sprintf("method %s yields %d values here and %d before; annotate its block (`#: (...) { (T, ...) -> void } -> R`)", m.Name, k, n)
				m.yieldDisagreeAt = x
			}
			n = k
		case *parser.CallNode:
			if x.Receiver == nil && x.Name == "block_given?" {
				optional = true
			}
		case *parser.DefinedNode: // `defined?(yield)` asks what block_given? does, and yields nothing
			if _, ok := x.Value.(*parser.YieldNode); ok {
				optional = true
			}
			return false, false
		}
		return false, true
	})
	return n, optional, n >= 0 && agree
}

func isDefined(n parser.Node) bool {
	_, ok := n.(*parser.DefinedNode)
	return ok
}

// includeFromEach types `include Enumerable` written without type args
// from the includer's own `each`: what it yields is the element type, as
// MRI's Enumerable has whatever each yields.
func (c *Compiler) includeFromEach() {
	for _, cls := range c.classList {
		for i := range cls.Includes {
			inc := &cls.Includes[i]
			if !inc.fromEach {
				continue
			}
			each := cls.Methods["each"]
			c.resolveMethod(each)
			if neverYields(each) { // nothing is ever an element: nil types them, unobservably (decision 149)
				var elem Type = TNil{}
				if overriddenEach(cls) { // a subclass's each fills the empty one's slot with elements of its own
					elem = TAny{}
				}
				inc.Args = make([]Type, len(inc.Mod.TypeParams))
				for i := range inc.Args {
					inc.Args[i] = elem
				}
				each.Block = &BlockSig{Params: slices.Clone(inc.Args), Ret: TVoid{}}
				resetMsets(cls)
				continue
			}
			if each.Block == nil || len(each.Block.Params) != len(inc.Mod.TypeParams) {
				if c.round {
					continue // untyped this round; the final compile reports it
				}
				c.errorAt(inc.srcPos, "include %s needs %d type args (`include %s #[...]`): %s#each does not yield %d values to infer them from", inc.Mod.RubyName, len(inc.Mod.TypeParams), inc.Mod.RubyName, cls.RubyName, len(inc.Mod.TypeParams))
			}
			inc.Args = slices.Clone(each.Block.Params)
			resetMsets(cls)
		}
	}
}

// overriddenEach: a class below k has an each that is not empty too.
func overriddenEach(k *Class) bool {
	return slices.ContainsFunc(k.Subclasses, func(s *Class) bool {
		m := s.Methods["each"]
		return m != nil && !neverYields(m) || overriddenEach(s)
	})
}

// resetMsets drops method sets built while an include held placeholder args.
func resetMsets(k *Class) {
	k.msetCache, k.msetIndex = nil, nil
	for _, s := range k.Subclasses {
		resetMsets(s)
	}
}

// neverYields is an unannotated each with no block that yields nothing.
func neverYields(m *Method) bool {
	if m.Block != nil || m.BlockParam != "" || m.Node == nil {
		return false
	}
	return !anyNode(m.Node.Body, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.YieldNode, *parser.BlockArgumentNode:
			return true
		case *parser.CallNode:
			return n.Name == "block_given?" || n.Name == "to_enum" || n.Name == "enum_for"
		}
		return false
	})
}

// typesInclude reports an `each` whose class's include takes its type args
// from it: it has its own signature, not the module's.
func typesInclude(m *Method) bool {
	if m.Name != "each" || m.Owner == nil {
		return false
	}
	for _, inc := range m.Owner.Includes {
		if inc.fromEach {
			return true
		}
	}
	return false
}

// lambdaParams types a lambda's parameters from its calls, when nothing
// gives it an expected type: the last round's types, untyped during a
// round, else the error an annotation would have prevented.
func (f *fctx) lambdaParams(n parser.Node, names blockParams, body parser.Node) ([]Type, lambdaSrc) {
	src := f.c.procSrc(lambdaSrcAt(f.f, n.GetLocation().StartOffset))
	ps := make([]Type, len(names))
	for i := range ps {
		f.c.notePending(src.arg(i))
		t, how := f.c.pendingType(src.arg(i), f.f)
		switch {
		case how == pendTyped:
			ps[i] = t
		case how != pendNone: // untyped this round (not known yet), or a gem's lambda no call types (decision 169)
			ps[i] = f.c.awaited(how)
		case !readsParam(body, names[i].Name):
			ps[i] = TAny{} // a parameter the body never reads loses nothing untyped (decision 179)
		default: // untyped, its calls dynamic, as a gem lambda's (decision 180)
			if f.pass == 2 && i == 0 {
				f.warn(n, "a lambda's parameters are untyped: no call in the program gives them types (annotate `#: ^(T) -> R` for static calls; decision 180)")
			}
			ps[i] = TAny{}
		}
	}
	return ps, src
}

func readsParam(body parser.Node, name string) bool {
	return anyNode(body, func(n parser.Node) bool {
		r, ok := n.(*parser.LocalVariableReadNode)
		return ok && r.Name == name
	})
}

// sameParamShape reports whether def m's parameter list fits parent's
// signature: positional count, rest and keyword names. An unannotated
// override inherits the signature only then.
func (c *Compiler) sameParamShape(m, parent *Method) bool {
	if m.Node == nil || m.Kind != kindDef {
		return true
	}
	// read off the node, not defParams: that rejects a &block before m.Block is known
	own, ownRest := 0, false
	if ps := m.Node.Parameters; ps != nil {
		own, ownRest = len(ps.Requireds)+len(ps.Optionals)+len(ps.Posts), ps.Rest != nil
	}
	npos, hasRest, hasKwRest := 0, false, false
	var kws []string
	for _, p := range parent.Params {
		switch {
		case p.Keyword && !p.KwRest:
			kws = append(kws, p.Name)
		case p.Keyword:
			hasKwRest = true
		case p.Rest:
			hasRest = true
		default:
			npos++
		}
	}
	var ownKws []string
	ownKwRest := false
	for _, k := range c.defKeywords(m, m.Node.Parameters) {
		if !k.rest {
			ownKws = append(ownKws, k.name)
		} else {
			ownKwRest = true
		}
	}
	slices.Sort(kws)
	slices.Sort(ownKws)
	// a `**` too: drb's DRbProtocol#open(uri, config, first = true) is not Kernel#open(path, mode, perm, **opts) (decision 416)
	return npos == own && hasRest == ownRest && hasKwRest == ownKwRest && slices.Equal(kws, ownKws)
}

// rehome rebuilds a type from an earlier compile with this one's classes, by name.
func (c *Compiler) rehome(t Type) Type {
	switch t := t.(type) {
	case TStrBuf:
		return t // a leaf, as nil is (decision 543, §10.6)
	case TClass:
		var cls *Class
		if t.C.metaOf != nil {
			if o := c.classes[t.C.metaOf.RubyName]; o != nil {
				cls = o.meta
			}
		} else {
			cls = c.classes[t.C.RubyName]
		}
		if t.C.template != nil { // an instance by its key: absent until this compile creates it (decision 308)
			if cls = c.insts[instKey(t.C.template, t.C.instArgs)]; cls == nil && c.classes[t.C.RubyName] != nil {
				args := make([]Type, len(t.C.instArgs))
				for i, a := range t.C.instArgs {
					args[i] = c.rehome(a)
				}
				return c.classType(c.classes[t.C.RubyName], args, srcPos{})
			}
		}
		if cls == nil {
			return TAny{}
		}
		args := make([]Type, len(t.Args))
		for i, a := range t.Args {
			args[i] = c.rehome(a)
		}
		return TClass{C: cls, Args: args}
	case TOpt:
		return TOpt{Elem: c.rehome(t.Elem)}
	case TTuple:
		els := make([]Type, len(t.Elems))
		for i, e := range t.Elems {
			els[i] = c.rehome(e)
		}
		return TTuple{Elems: els}
	case TFunc:
		ps := make([]Type, len(t.Params))
		for i, p := range t.Params {
			ps[i] = c.rehome(p)
		}
		t.Params, t.Ret, t.Self = ps, c.rehome(t.Ret), c.rehome(t.Self)
		return t
	case TUnion:
		ms := make([]Type, 0, len(t.Members))
		for _, m := range t.Members {
			if r := c.rehome(m); !isAny(r) { // a member this compile lacks is left out, not an untyped union (its uses are reported at their calls)
				ms = append(ms, r)
			}
		}
		if !slices.ContainsFunc(ms, func(m Type) bool { return !isNil(m) }) {
			return TAny{} // every member's class is gone (nil alone is no type for it): untyped, as one class would be (unionOf() is nil)
		}
		return unionOf(ms...)
	case TAny, TNil, TVar, TVoid: // no classes inside
	}
	return t
}

// notePending records, during a round, a parameter key waiting on its uses.
func (c *Compiler) notePending(key pendingKey) {
	if c.round {
		if c.pendingSeen == nil {
			c.pendingSeen = map[pendingKey]bool{}
		}
		c.pendingSeen[key] = true
	}
}

// noteYield records what a yield passes to a block parameter typed from the yields.
func (f *fctx) noteYield(i int, n parser.Node, t Type) {
	if i < len(f.blockSig.Pending) && f.blockSig.Pending[i] != "" {
		f.noteUse(Param{Pending: f.blockSig.Pending[i]}, n, t)
	}
}

// noteUse records an argument for a pending parameter, during a round.
func (f *fctx) noteUse(p Param, n parser.Node, t Type) {
	if p.Pending == "" || f.c.uses == nil || n == nil {
		return
	}
	if f.superTarget != nil && slices.ContainsFunc(f.superTarget.Params, func(q Param) bool { return q.Pending == p.Pending }) {
		return
	}
	if f.c.env.InferUnknown && holdsUnknown(t) {
		return // not known yet: it neither types the parameter nor untypes it
	}
	if f.c.env.InferUnknown {
		t = f.concreteSelf(t) // `Strings.new(self)` in a method generic over Self passes its class (parser's LexerStrings#initialize(lexer))
	}
	if en, ok := n.(*exprNode); ok && en.use != nil { // one use per source argument, not a member per arm: the param would flip between them (decision 150)
		t = en.use
	}
	f.c.uses[p.Pending] = append(f.c.uses[p.Pending], paramUse{typ: t, file: f.f, off: n.GetLocation().StartOffset, why: f.useWhy(n, t)})
	if f.c.round && realType(t) {
		if f.typedUse == nil {
			f.typedUse = map[pendingKey]bool{}
		}
		f.typedUse[p.Pending] = true
	}
}

// typedThisCall reports a round's call of m that passes a real type to each of m's parameters still untyped from
// use: the next round types them from this call, so m's untyped result now says nothing yet (decision 466). Not
// once m has returned untyped with its parameters typed: the caller would flip between the two every round.
func (f *fctx) typedThisCall(m *Method) bool {
	if !f.c.round || f.c.infer == nil || len(f.typedUse) == 0 || f.c.plainRounds() {
		return false
	}
	waits := false
	for _, p := range m.Params {
		if p.Pending == "" || !isAny(p.Type) {
			continue
		}
		if !f.typedUse[p.Pending] {
			return false
		}
		waits = true
	}
	return waits && !f.c.infer.hardAny[firstPending(m)]
}

// firstPending is m's first parameter typed from use, its key in inference.hardAny.
func firstPending(m *Method) pendingKey {
	for _, p := range m.Params {
		if p.Pending != "" {
			return p.Pending
		}
	}
	var none pendingKey
	return none
}

// noteHardAny records a round's untyped return of m with every from-use parameter typed (decision 466).
func (c *Compiler) noteHardAny(m *Method, ret Type) {
	if !c.round || c.infer == nil || !isAny(ret) {
		return
	}
	var zero pendingKey
	k := firstPending(m)
	if k == zero || slices.ContainsFunc(m.Params, func(p Param) bool { return p.Pending != "" && isAny(p.Type) }) {
		return
	}
	if c.infer.hardAny == nil {
		c.infer.hardAny = map[pendingKey]bool{}
	}
	c.infer.hardAny[k] = true
}

// pendingWant is the expected type for an argument: none for a pending parameter in a round, so the argument types itself.
func (f *fctx) pendingWant(p Param, t Type) Type {
	if p.Pending != "" && f.c.round && isAny(p.Type) {
		return nil
	}
	return t
}

// demoteUnions marks m's parameters typed as unions when m's body did not
// compile: their uses join as before unions from the next round, a use
// that does not join being reported at its call rather than breaking the
// method every call shares (decision 150).
func (c *Compiler) demoteUnions(m *Method) {
	if c.infer == nil {
		return
	}
	for _, p := range m.Params {
		if p.Pending == "" || !holdsUnion(p.Type) {
			continue
		}
		if c.infer.noUnion == nil {
			c.infer.noUnion = map[pendingKey]bool{}
		}
		c.infer.noUnion[p.Pending] = true
	}
}

// holdsUnion reports whether t is or contains a union.
func holdsUnion(t Type) bool {
	switch t := t.(type) {
	case TStrBuf: // a leaf, as nil is (decision 543, §10.6)
		return false
	case TUnion:
		return true
	case TOpt:
		return holdsUnion(t.Elem)
	case TClass:
		return slices.ContainsFunc(t.Args, holdsUnion)
	case TTuple:
		return slices.ContainsFunc(t.Elems, holdsUnion)
	case TFunc:
		return slices.ContainsFunc(t.Params, holdsUnion) || holdsUnion(t.Ret)
	case TAny, TNil, TVar, TVoid:
	}
	return false
}

// debugInfer prints what a method's trial compile (inferRet) could not compile, under RUGAROO_INFER_DEBUG.
func (c *Compiler) debugInfer(err *compileError) {
	if err != nil && c.env.InferDebug {
		fmt.Fprintln(os.Stderr, "rugaroo: infer:", err.Error())
	}
}

func (c *Compiler) userMethods() []*Method {
	var out []*Method
	for _, m := range c.topDefList {
		if !m.File.isPrelude() && m.Kind == kindDef {
			out = append(out, m)
		}
	}
	for _, cls := range c.classList {
		if cls.isTemplate() {
			continue
		}
		for _, m := range cls.MethodList {
			if !m.File.isPrelude() && m.Kind == kindDef {
				out = append(out, m)
			}
		}
	}
	return out
}

// realType is a use's type that says something: not nil, void, Ruby nil or untyped.
func realType(t Type) bool { return t != nil && !isVoid(t) && !isNil(t) && !isAny(stripOpt(t)) }

// coercePending is coerceArg's check for a parameter typed from use: a
// mismatch names the call its type came from.
func (f *fctx) coercePending(p Param, code func() ast.Expr) ast.Expr {
	if p.Pending == "" || f.c.infer == nil || f.c.round {
		return code()
	}
	var out ast.Expr
	err := catchCompileError(func() { out = code() })
	if err != nil {
		if from := f.c.infer.from[p.Pending]; from != "" {
			err.msg += fmt.Sprintf("; parameter %s takes its type from the call at %s (decision 146): annotate it to take both", strings.TrimLeft(p.Name, "*"), from)
		}
		panic(*err)
	}
	return out
}

// gemMethodsNamed lists the gem methods (instance and class) named name, built once per compile.
func (c *Compiler) gemMethodsNamed(name string) []*Method {
	if c.gemByName == nil {
		c.gemByName = map[string][]*Method{}
		for _, cls := range c.classList {
			for _, m := range cls.MethodList {
				if m.Node != nil && m.File != nil && c.gemFile(m.File) && m.Owner == cls {
					c.gemByName[m.Name] = append(c.gemByName[m.Name], m)
				}
			}
		}
	}
	return c.gemByName[name]
}
