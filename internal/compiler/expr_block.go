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

// ---- blocks

// blockParam is one parameter of a block or lambda as written: a plain name (numbered `_1` and `it` too), a `*rest`
// (Name "" when anonymous) or a `(k, v)` destructuring of one yielded value (Sub).
type blockParam struct {
	Name string
	Rest bool
	Opt  bool         // `b = d`, which optionalBlockParams made a plain name
	Sub  []blockParam // non-nil: a destructuring tuple of plain names
}

type blockParams []blockParam

// hasRest reports a trailing `*rest` (a bare `|a, |` counts, as an anonymous one).
func (ps blockParams) hasRest() bool { return len(ps) > 0 && ps[len(ps)-1].Rest }

// special reports a rest or destructuring parameter, which the untyped-receiver forms do not take.
func (ps blockParams) special() bool {
	return slices.ContainsFunc(ps, func(p blockParam) bool { return p.Rest || p.Sub != nil })
}

// hasTuple reports a destructuring parameter.
func (ps blockParams) hasTuple() bool {
	return slices.ContainsFunc(ps, func(p blockParam) bool { return p.Sub != nil })
}

// locals are the names prism puts in the block's own Ruby scope: the plain ones, not a rest's or a tuple's.
func (ps blockParams) locals() []string {
	var names []string
	for _, p := range ps {
		if !p.Rest && p.Sub == nil {
			names = append(names, p.Name)
		}
	}
	return names
}

func (f *fctx) blockParamList(b parser.Node) blockParams {
	switch p := b.(type) {
	case nil:
		return nil
	case *parser.BlockParametersNode:
		if p.Parameters == nil {
			return nil
		}
		ps := p.Parameters
		if len(ps.Keywords) > 0 || ps.KeywordRest != nil || ps.Block != nil {
			f.errorf(b, "unsupported block parameter form: keyword and &block parameters work on a proc or lambda literal assigned once to a local that is only called (.call, .(), .yield, []) with its required arguments (decision 456)")
		}
		if len(ps.Optionals) > 0 || len(ps.Posts) > 0 {
			f.errorf(b, "unsupported block parameter form")
		}
		var names blockParams
		for _, r := range ps.Requireds {
			switch rp := r.(type) {
			case *parser.RequiredParameterNode:
				names = append(names, blockParam{Name: rp.Name})
			case *parser.MultiTargetNode:
				// `|(k, v), acc|`
				if rp.Rest != nil || len(rp.Rights) > 0 {
					f.errorf(r, "unsupported block parameter form")
				}
				sub := []blockParam{}
				for _, l := range rp.Lefts {
					lp, ok := l.(*parser.RequiredParameterNode)
					if !ok {
						f.errorf(l, "unsupported block parameter form")
					}
					sub = append(sub, blockParam{Name: lp.Name})
				}
				names = append(names, blockParam{Sub: sub})
			default:
				f.errorf(r, "unsupported block parameter form")
			}
		}
		for i := len(names) - f.f.movedOpts[p]; i < len(names); i++ {
			names[i].Opt = true
		}
		switch r := ps.Rest.(type) {
		case nil:
		case *parser.ImplicitRestNode: // `|a, |` splats a yielded Array as `|a, *|` does; `|a|` takes it whole
			names = append(names, blockParam{Rest: true})
		case *parser.RestParameterNode:
			name := ""
			if r.Name != nil {
				name = *r.Name
			}
			names = append(names, blockParam{Name: name, Rest: true}) // no name: an anonymous rest
		default:
			f.errorf(r, "unsupported block parameter form")
		}
		blankRepeated(names)
		return names
	case *parser.NumberedParametersNode:
		var names blockParams
		for i := 1; i <= int(p.Maximum); i++ {
			names = append(names, blockParam{Name: fmt.Sprintf("_%d", i)})
		}
		return names
	case *parser.ItParametersNode:
		return blockParams{{Name: "it"}}
	}
	f.c.unsupported(f.f, b)
	return nil
}

// bindLoneSub binds `|(x)|`, a destructuring of one target: x is the value's first element, where `|x|` would take the
// whole value (rubocop's `scan(RE).map { |(digits)| digits.to_i }`; decision 444).
func (f *fctx) bindLoneSub(sub []blockParam, t Type, src ast.Expr) bool {
	if len(sub) != 1 || sub[0].Sub != nil || sub[0].Rest {
		return false
	}
	var first expr
	switch tt := t.(type) {
	case TTuple:
		if len(tt.Elems) == 0 {
			return false
		}
		first = expr{x: selX(src, "F0"), typ: tt.Elems[0]}
	case TClass:
		if tt.C.RubyName != "Array" || len(tt.Args) != 1 {
			return false
		}
		first = genericOpt(expr{x: callOf(&ast.IndexExpr{X: ast.NewIdent("Array_Op_idx"), Index: f.c.goTypeX(tt.Args[0])}, src, intLit("0")), typ: TOpt{Elem: tt.Args[0]}})
	case TAny:
		first = expr{x: goCall("Opt", "", callOf(&ast.IndexExpr{X: ast.NewIdent("Array_Op_idx"), Index: leaf("any")}, goCall("rbToAry", "", src), intLit("0"))), typ: TAny{}}
	default:
		return false
	}
	v := f.blockParam(sub[0].Name, first.typ)
	if v.goName != "_" {
		f.define(goExpr(v.goName), nodeOf(first))
		f.noteUnused(v)
	}
	return true
}

// bindRestParams binds `|a, *rest|`: one yielded tuple or Array is split
// across the params when there are leading ones (Ruby's auto-splat);
// otherwise rest collects the yielded values past the leading params.
func (f *fctx) bindRestParams(n parser.Node, names blockParams, yields []Type) ([]string, func()) {
	lead, rest := names[:len(names)-1], names[len(names)-1].Name
	if ac, ok := firstType(yields).(TClass); rest == procArgs && len(lead) == 0 && len(yields) == 1 && ok && ac.C.RubyName == "Array" {
		p := f.newTmp() // a lowered block of several names splats a lone yielded Array, as MRI's proc does (decision 367)
		return []string{p}, func() { f.bindBlockParam(rest, expr{x: goExpr(p), typ: ac}) }
	}
	if _, untyped := firstType(yields).(TAny); rest == procArgs && len(lead) == 0 && len(yields) == 1 && untyped {
		p := f.newTmp() // an untyped lone value splats when it is an Array (rbAutoSplat)
		return []string{p}, func() {
			f.bindBlockParam(rest, expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: goCall("rbAutoSplat", "", &ast.CompositeLit{Type: &ast.ArrayType{Elt: leaf("any")}, Elts: []ast.Expr{goExpr(p)}})}}}}}, typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}})
		}
	}
	if len(yields) == 1 && len(lead) > 0 {
		if ps, pro := f.bindSplatParams(n, yields[0], lead, rest); pro != nil {
			return ps, pro
		}
	}
	if len(lead) > len(yields) {
		f.errorf(n, "block takes %d params but only %d values are yielded", len(lead), len(yields))
	}
	tmps := make([]string, len(yields))
	for i := range tmps {
		tmps[i] = f.newTmp()
	}
	return tmps, func() {
		parts := make([]expr, len(yields))
		for i, y := range yields {
			parts[i] = expr{x: goExpr(tmps[i]), typ: y}
		}
		for i, nm := range lead {
			f.bindBlockParam(nm.Name, parts[i])
		}
		f.bindBlockParam(rest, f.blockArrayOf(n, parts[len(lead):]))
		for i := len(lead); i < len(tmps) && rest == ""; i++ {
			f.discardStmt(goIdentOr(tmps[i]))
		}
	}
}

// bindSplatParams destructures the single yielded value of a block that also
// has a rest param (a tuple, an Array, or to_ary); nil means the value does
// not splat and the caller takes the plain path.
func (f *fctx) bindSplatParams(n parser.Node, y Type, lead blockParams, rest string) ([]string, func()) {
	p := f.newTmp()
	switch t := y.(type) {
	case TTuple:
		if len(t.Elems) < len(lead) {
			f.errorf(n, "block takes %d params but the tuple has %d elements", len(lead), len(t.Elems))
		}
		return []string{p}, func() {
			parts := make([]expr, len(t.Elems))
			for i, et := range t.Elems {
				parts[i] = expr{x: selX(goExpr(p), "F"+strconv.Itoa(i)), typ: et}
			}
			for i, nm := range lead {
				f.bindBlockParam(nm.Name, parts[i])
			}
			f.bindBlockParam(rest, f.blockArrayOf(n, parts[len(lead):]))
		}
	case TClass:
		if t.C.RubyName == "Array" {
			return []string{p}, func() {
				for i, nm := range lead {
					f.bindBlockParam(nm.Name, genericOpt(expr{x: goCall("rbSplatAt", "", goExpr(p), intLit(strconv.Itoa(i))), typ: TOpt{Elem: t.Args[0]}}))
				}
				f.bindBlockParam(rest, expr{x: goCall("rbMidSplat", "", goExpr(p), intLit(strconv.Itoa(len(lead))), intLit("0")), typ: t})
			}
		}
	case TAny: // MRI's to_ary: an Array splits, anything else is the first param
		return []string{p}, func() {
			a := f.newTmp()
			f.define(goExpr(a), goCall("rbToAry", "", goExpr(p)))
			for i, nm := range lead {
				f.bindBlockParam(nm.Name, flatOpt(expr{x: goCall("rbSplatAt", "", goExpr(a), intLit(strconv.Itoa(i))), typ: TOpt{Elem: TAny{}}}))
			}
			f.bindBlockParam(rest, expr{x: goCall("rbMidSplat", "", goExpr(a), intLit(strconv.Itoa(len(lead))), intLit("0")), typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}})
		}
	case TFunc, TNil, TOpt, TStrBuf, TUnion, TVar, TVoid: // a lone value: no splat
	}
	return nil, nil
}

// bindBlockParam declares a block parameter local and emits its binding; an
// empty name is a blank destructuring slot.
func (f *fctx) bindBlockParam(name string, e expr) {
	if name == "" {
		return
	}
	v := f.blockParam(name, e.typ)
	switch {
	case v.goName == "_": // `_ := x` declares nothing: Go rejects it
	case isNilIdent(e.x): // a slot past a pair's end (liquid's `|output, (name, args, kwargs)|` over a Hash's pairs, decision 331)
		f.varDecl(v.goName, f.c.goType(v.typ), nil)
	default:
		f.define(goExpr(v.goName), nodeOf(e))
	}
	f.noteUnused(v)
}

// blockArrayOf packs the tail of a splat into an Array of the parts' joined type.
func (f *fctx) blockArrayOf(n parser.Node, parts []expr) expr {
	ts := make([]Type, len(parts))
	for i, p := range parts {
		ts[i] = p.typ
	}
	et := joinOrAny(ts)
	codes := make([]ast.Expr, len(parts))
	for i, p := range parts {
		codes[i] = f.coerce(n, p, et)
	}
	return expr{x: arrayLit(f.c.goType(et), codes), typ: TClass{C: f.c.classes["Array"], Args: []Type{et}}}
}

// bindTupleParams destructures one yielded tuple across several block params.
func (f *fctx) bindTupleParams(n parser.Node, names blockParams, tt TTuple) ([]string, func()) {
	if len(names) != len(tt.Elems) && f.lenient() || len(names) > len(tt.Elems) && names[len(tt.Elems)].Opt { // a gem's proc: extra fields dropped, missing params nil (decision 233)
		return f.bindLenientTuple(n, names, tt)
	}
	if len(names) != len(tt.Elems) {
		f.errorf(n, "block takes %d params but the tuple has %d elements", len(names), len(tt.Elems))
	}
	p := f.newTmp()
	return []string{p}, func() {
		lhs := make([]ast.Expr, 0, len(names))
		rhs := make([]ast.Expr, 0, len(names))
		vars := make([]*local, 0, len(names))
		var nested []func()
		for i, nm := range names {
			if nm.Sub != nil { // `|(k, v), i|`
				sub, t, src := nm.Sub, tt.Elems[i], ast.Expr(&ast.SelectorExpr{X: goExpr(p), Sel: ast.NewIdent("F" + strconv.Itoa(i))})
				nested = append(nested, func() {
					if f.bindLoneSub(sub, t, src) {
						return
					}
					gp, pro := f.bindBlockParams(n, sub, []Type{t})
					f.define(goExpr(gp[0]), src)
					pro()
				})
				continue
			}
			f.noteOptional(nm, tt.Elems[i], ast.NewIdent("false"))
			v := f.blockParam(nm.Name, tt.Elems[i])
			vars = append(vars, v)
			if v.goName == "_" { // `|_, (token, _)|`: Go's `_ := x` declares nothing and does not compile
				continue
			}
			lhs = append(lhs, id(v.goName))
			rhs = append(rhs, selX(goExpr(p), "F"+strconv.Itoa(i)))
		}
		if len(lhs) > 0 {
			f.emitStmt(define(lhs, rhs...))
		}
		for _, d := range nested {
			d()
		}
		for _, v := range vars {
			f.noteUnused(v)
		}
	}
}

// bindLenientTuple binds a tuple to a different count of plain block params, as a Ruby proc's arity does: the first
// fields, then nil.
func (f *fctx) bindLenientTuple(n parser.Node, names blockParams, tt TTuple) ([]string, func()) {
	if names.hasTuple() {
		f.errorf(n, "block takes %d params but the tuple has %d elements", len(names), len(tt.Elems))
	}
	p := f.newTmp()
	return []string{p}, func() {
		for i, nm := range names {
			e := expr{x: leaf("nil"), typ: TNil{}}
			if i < len(tt.Elems) {
				f.noteOptional(nm, tt.Elems[i], ast.NewIdent("false"))
				e = expr{x: selX(goExpr(p), "F"+strconv.Itoa(i)), typ: tt.Elems[i]}
			}
			f.bindBlockParam(nm.Name, e)
		}
		f.discardStmt(goIdentOr(p))
	}
}

// fixedWidthNames yield Arrays of exactly their Integer argument's length: `xs.combination(2)` gives pairs, never a
// short one (decision 557).
var fixedWidthNames = map[string]bool{"combination": true, "permutation": true, "each_cons": true, "repeated_combination": true, "repeated_permutation": true}

// fixedPassNames hand their block the elements of the Enumerator they are called on, unchanged.
var fixedPassNames = map[string]bool{
	"each": true, "map": true, "collect": true, "flat_map": true, "filter_map": true, "count": true, "select": true,
	"filter": true, "reject": true, "find": true, "detect": true, "find_all": true, "sum": true, "any?": true,
	"all?": true, "none?": true, "one?": true, "min_by": true, "max_by": true, "sort_by": true, "group_by": true,
	"partition": true, "to_h": true, "take_while": true, "drop_while": true, "find_index": true, "uniq": true,
}

// fixedWidth is the length of every Array n's block is handed, when the call proves one: `xs.combination(2) { }`,
// `xs.each_cons(3).count { }`; 0 when it does not (decision 557).
func fixedWidth(n parser.Node) int {
	c, ok := n.(*parser.CallNode)
	if !ok {
		return 0
	}
	if c.Name == "produce" && isTopConst(c.Receiver, "Enumerator") {
		return producedWidth(c)
	}
	if fixedPassNames[c.Name] && len(callArgs(c)) == 0 {
		if r, ok := c.Receiver.(*parser.CallNode); ok && r.Block == nil && fixedWidthNames[r.Name] {
			c = r
		}
	}
	if !fixedWidthNames[c.Name] {
		return 0
	}
	if a := callArgs(c); len(a) == 1 {
		if lit, ok := a[0].(*parser.IntegerNode); ok && lit.Value > 0 && lit.Value < 1<<16 {
			return int(lit.Value)
		}
	}
	return 0
}

// producedWidth is the length of every Array `Enumerator.produce([0, 1]) { |a, b| [b, a + b] }` makes: its first
// value's, where the block ends in a literal of that length too.
func producedWidth(c *parser.CallNode) int {
	args := callArgs(c)
	b, ok := c.Block.(*parser.BlockNode)
	if !ok || len(args) == 0 {
		return 0
	}
	body, ok := b.Body.(*parser.StatementsNode)
	if !ok || len(body.Body) == 0 {
		return 0
	}
	w := literalWidth(args[0])
	leaves := false
	walkNode(body, func(n parser.Node) (bool, bool) {
		if _, ok := n.(*parser.NextNode); ok {
			leaves = true
		}
		return false, true
	})
	if leaves || w != literalWidth(body.Body[len(body.Body)-1]) {
		return 0
	}
	return w
}

// literalWidth is an Array literal's length, 0 for anything else.
func literalWidth(n parser.Node) int {
	a, ok := n.(*parser.ArrayNode)
	if !ok || slices.ContainsFunc(a.Elements, isSplat) {
		return 0
	}
	return len(a.Elements)
}

// bindFixedSplat splats a yielded Array known to hold at least len(names) elements: each param is its element, not
// nil past the end.
func (f *fctx) bindFixedSplat(names blockParams, elem Type) ([]string, func()) {
	p := f.newTmp()
	return []string{p}, func() {
		for i, nm := range names {
			f.bindBlockParam(nm.Name, expr{x: &ast.IndexExpr{X: selX(goExpr(p), "s"), Index: intLit(strconv.Itoa(i))}, typ: elem})
		}
	}
}

// bindArraySplat splats a yielded Array[elem] across several block params;
// an untyped one (elem TAny) goes through rbToAry first, as MRI's to_ary.
func (f *fctx) bindArraySplat(n parser.Node, names blockParams, elem Type, untyped bool) ([]string, func()) {
	if w := fixedWidth(n); !untyped && w >= len(names) && !names.hasTuple() && !isOpt(elem) {
		return f.bindFixedSplat(names, elem) // decision 557
	}
	p := f.newTmp()
	splat := "rbSplatAt"
	if f.viewSplat && !untyped {
		splat = "rbSplatVal"
	}
	return []string{p}, func() {
		a := p
		if untyped {
			a = f.newTmp()
			f.define(goExpr(a), goCall("rbToAry", "", goExpr(p)))
		}
		for i, nm := range names {
			f.noteOptional(nm, elem, pastEnd(selX(goExpr(a), "s"), i))
			e := genericOpt(expr{x: callOf(goExpr(splat), goExpr(a), intLit(strconv.Itoa(i))), typ: TOpt{Elem: elem}})
			if nm.Sub != nil { // `|(k, v), i|`
				st, code := e.typ, reparsed(e)
				if o, ok := st.(TOpt); ok && strings.HasPrefix(f.c.goType(o.Elem), "*Array[") && f.c.goType(st) == "*"+f.c.goType(o.Elem) {
					// `|(a, b), (c, d)|` over pairs of pairs: a missing pair's targets are nil, as the splat of a nil Array's are
					st, code = o.Elem, callOf(ast.NewIdent("rbDerefOrNil"), code)
				}
				gp, pro := f.bindBlockParams(n, nm.Sub, []Type{st})
				f.define(goExpr(gp[0]), code)
				pro()
				continue
			}
			f.bindBlockParam(nm.Name, e)
		}
	}
}

// bindBlockParams declares block params for the yielded types, returning
// the Go loop/closure parameter names and a destructuring prologue.
func (f *fctx) bindBlockParams(n parser.Node, names blockParams, yields []Type) (goParams []string, prologue func()) { //nolint:cyclop // one case per shape of parameters and yields
	if f.c.env.why() {
		f.blockWhy = f.blockParamWhy(n)
		defer func() { f.blockWhy = why{} }()
	}
	if o, ok := firstType(yields).(TOpt); ok && len(yields) == 1 && len(names) > 1 && strings.HasPrefix(f.c.goType(o.Elem), "*Array[") && f.c.goType(o) == "*"+f.c.goType(o.Elem) {
		// `|file, line|` over Array? values (`map { |l| l.split(":")[0, 2] }`): an Array splats, nil's names are all nil (decision 603)
		p := f.newTmp()
		return []string{p}, func() {
			gp, pro := f.bindBlockParams(n, names, []Type{o.Elem})
			f.define(goExpr(gp[0]), callOf(ast.NewIdent("rbDerefOrNil"), goExpr(p)))
			pro()
		}
	}
	if names.hasRest() {
		return f.bindRestParams(n, names, yields)
	}
	if tt, ok := firstType(yields).(TTuple); ok && len(yields) == 1 && len(names) > 1 {
		return f.bindTupleParams(n, names, tt)
	}
	if tts := tupleUnionYield(names, yields); tts != nil {
		return f.bindTupleUnionParams(n, names, tts)
	}
	// Ruby splats a yielded Array across several block params; each gets
	// its element, or nil past the end.
	if ac, ok := firstType(yields).(TClass); len(yields) == 1 && len(names) > 1 && ok && ac.C.RubyName == "Array" && len(ac.Args) == 1 {
		return f.bindArraySplat(n, names, ac.Args[0], false)
	}
	if _, ok := firstType(yields).(TAny); ok && len(yields) == 1 && len(names) > 1 {
		return f.bindArraySplat(n, names, TAny{}, true)
	}
	var extra blockParams // a gem block's params past what is yielded: nil, as a proc's are (decision 241)
	if len(names) > len(yields) {
		if !f.lenient() && !names[len(yields)].Opt || names[len(yields):].hasTuple() {
			f.errorf(n, "block takes %d params but only %d values are yielded", len(names), len(yields))
		}
		extra = names[len(yields):]
	}
	var destructure []func()
	for _, nm := range extra {
		destructure = append(destructure, func() {
			v := f.blockParam(nm.Name, TAny{})
			f.varDecl(v.goName, "any", nil)
			f.noteUnused(v)
		})
	}
	for i := range yields {
		switch {
		case i < len(names) && names[i].Sub != nil:
			p := f.newTmp()
			goParams = append(goParams, p)
			sub, t := names[i].Sub, yields[i]
			destructure = append(destructure, func() {
				if f.bindLoneSub(sub, t, goExpr(p)) {
					return
				}
				gp, pro := f.bindBlockParams(n, sub, []Type{t})
				f.define(goExpr(gp[0]), goIdentOr(p))
				pro()
			})
		case i < len(names):
			f.noteYielded(n, names[i], yields[i])
			goParams = append(goParams, f.plainBlockParam(n, names[i].Name, yields[i], &destructure))
		default:
			goParams = append(goParams, "_")
		}
	}
	return goParams, func() {
		for _, d := range destructure {
			d()
		}
		for i := range yields {
			if i < len(names) && names[i].Sub == nil {
				if v := f.scope.lookup(names[i].Name); v != nil {
					f.noteUnused(v)
				}
			}
		}
	}
}

// plainBlockParam: a gem's param a branch or nested write rebinds may take any class (gemish's `word = sym if ...`): untyped over its Go param.
func (f *fctx) plainBlockParam(n parser.Node, name string, t Type, destructure *[]func()) string {
	if !f.lenient() || isAny(t) || !blockWritesParam(n, name) || f.writesKeepType(n, name, t) {
		return f.blockParam(name, t).goName
	}
	p := f.newTmp()
	*destructure = append(*destructure, func() {
		v := f.blockParam(name, TAny{})
		f.varDecl(v.goName, "any", f.coerce(n, expr{x: goExpr(p), typ: t}, TAny{}))
	})
	return p
}

// writesKeepType: each write of n's block param name is `name = v`, v a call on name itself that is a t again
// (`value = value.downcase if lower`), so the param keeps its type.
func (f *fctx) writesKeepType(n parser.Node, name string, t Type) bool {
	call, ok := n.(*parser.CallNode)
	if !ok {
		return false
	}
	blk, ok := call.Block.(*parser.BlockNode)
	if !ok || blk.Body == nil {
		return false
	}
	var values []parser.Node
	if anyNode(blk.Body, func(x parser.Node) bool {
		if writtenLocal(x) != name {
			return false
		}
		w, plain := x.(*parser.LocalVariableWriteNode)
		if !plain {
			return true
		}
		v, isCall := w.Value.(*parser.CallNode)
		if !isCall || v.Arguments != nil || v.Block != nil || !isLocalRead(v.Receiver, name) {
			return true
		}
		values = append(values, v)
		return false
	}) {
		return false
	}
	return f.attempt(func() {
		f.probe(func() {
			f.blockParam(name, t)
			for _, v := range values {
				if e := f.genExpr(v, nil); !typeEq(e.typ, t) {
					f.errorf(v, "%s is a %s", name, e.typ)
				}
			}
		})
	}) == nil
}

// blockWritesParam: the block of call n writes its param name, after renameReassignedParams took the top-level writes.
func blockWritesParam(n parser.Node, name string) bool {
	var body parser.Node
	switch x := n.(type) {
	case *parser.CallNode:
		if b, ok := x.Block.(*parser.BlockNode); ok {
			body = b.Body
		}
	case *parser.BlockNode:
		body = x.Body
	}
	return body != nil && walkNode(body, func(x parser.Node) (bool, bool) {
		switch b := x.(type) {
		case *parser.DefNode:
			return false, false
		case *parser.BlockNode:
			if slices.Contains(b.Locals, name) {
				return false, false
			}
		case *parser.LambdaNode:
			if slices.Contains(b.Locals, name) {
				return false, false
			}
		}
		return writtenLocal(x) == name, true
	})
}

// tupleUnionYield is the tuples of the one yielded value when it is a union of nothing else and the block names
// several plain parameters for it; nil otherwise.
func tupleUnionYield(names blockParams, yields []Type) []TTuple {
	u, ok := firstType(yields).(TUnion)
	if !ok || len(yields) != 1 || len(names) < 2 || names.hasTuple() {
		return nil
	}
	tts := make([]TTuple, 0, len(u.Members))
	for _, m := range u.Members {
		tt, ok := m.(TTuple)
		if !ok {
			return nil
		}
		tts = append(tts, tt)
	}
	return tts
}

// bindTupleUnionParams is `|el, kind|` over one yielded value that is a union of tuples (kramdown's
// `@stack.any? { |el, _| ... }` over a stack of `[tree, text_type]` and `[tree, src, ial]`): each name takes its
// position's field from whichever tuple the value is, typed as the join of that position across the members, nil
// where a member is shorter (decision 500). Without it the first name was bound to the whole tuple.
func (f *fctx) bindTupleUnionParams(n parser.Node, names blockParams, tts []TTuple) ([]string, func()) {
	p := f.newTmp()
	return []string{p}, func() {
		types := make([]Type, len(names))
		vars := make([]*local, len(names))
		for i, nm := range names {
			ts := make([]Type, len(tts))
			for j, tt := range tts {
				ts[j] = TNil{}
				if i < len(tt.Elems) {
					ts[j] = tt.Elems[i]
				}
			}
			types[i] = joinAllUnion(ts)
			vars[i] = f.blockParam(nm.Name, types[i])
			if vars[i].goName != "_" {
				f.varDecl(vars[i].goName, f.c.goType(types[i]), nil)
			}
		}
		t := f.newTmp()
		f.openTypeSwitch(t, goIdentOr(p))
		for _, tt := range tts {
			f.caseClause(goIdentOr(f.c.goType(tt)))
			f.indent++
			f.discardStmt(goIdentOr(t))
			for i, v := range vars {
				if v.goName != "_" && i < len(tt.Elems) {
					f.assignTo(goExpr(v.goName), f.coerce(n, expr{x: selX(goExpr(t), "F"+strconv.Itoa(i)), typ: tt.Elems[i]}, types[i]))
				}
			}
			f.indent--
		}
		ms := make([]Type, len(tts))
		for i, tt := range tts {
			ms[i] = tt
		}
		f.unionMiss(t, TUnion{Members: ms})
		f.closeBlock()
		for _, v := range vars {
			f.noteUnused(v)
		}
	}
}

// symbolBlockNames are a `&:name` block's params: x_ the receiver, the rest its arguments (`reduce(&:merge)`, decision 241).
func (f *fctx) symbolBlockNames(b parser.Node, name string, n int) blockParams {
	if n == 0 {
		f.errorf(b, "&:%s needs a block that takes a value", name)
	}
	names := blockParams{{Name: "x_"}}
	for i := 1; i < n; i++ {
		names = append(names, blockParam{Name: fmt.Sprintf("a%d_", i)})
	}
	return names
}

// symbolBlockCall is a `&:name` block's body: name called on its first value, the others its arguments.
func (f *fctx) symbolBlockCall(n, block parser.Node, name string, names blockParams) expr {
	v := f.scope.lookup("x_")
	args := make([]parser.Node, 0, len(names)-1)
	for _, nm := range names[1:] {
		args = append(args, &parser.LocalVariableReadNode{Name: nm.Name, Location: block.GetLocation()})
	}
	if name == "to_s" && len(args) == 0 && isAny(v.typ) && f.c.keepsToS(f.f, block) { // `map(&:to_s)` answers the Strings themselves (decision 619)
		return expr{x: goCall("rbToSKept", "", goExpr(v.goName)), typ: TAny{}}
	}
	e := f.genMethodCall(n, f.binMark(block, expr{x: goExpr(v.goName), typ: v.typ}), name, args, nil)
	e, _ = f.looseStr(block, e)
	return e
}

// checkPairResult: a `&:name` block whose call answers no pair where one is wanted (`pairs.reduce(&:join)`, the Hash arm
// of an untyped receiver) is a compile error the arm's caller turns into NoMethodError at run time (decision 444).
func (f *fctx) checkPairResult(n parser.Node, name string, e expr, t tail) {
	if _, want := t.typ.(TTuple); !want || f.heldAsAny(e.typ) {
		return
	}
	if _, got := stripOpt(e.typ).(TTuple); !got {
		f.errorf(n, "&:%s answers %s where the block must answer %s", name, e.typ, t.typ)
	}
}

// withClosureSelf binds self to an escaped block's self param (decision 164)
// for the duration of gen, restoring the enclosing self after.
func (f *fctx) withClosureSelf(self Type, gen func()) {
	if self == nil {
		gen()
		return
	}
	st, sc := f.selfType, f.selfCode
	f.selfType, f.selfCode = self, "self"
	gen()
	f.selfType, f.selfCode = st, sc
}

// funcBlockArg is a dynBlockArg block func passed as a block: itself when the block is that shape (nil when the call
// gave none), else boxed as the Proc genClosure adapts (optparse's on_tail rewritten to __on_tail_flag's (bool)).
func funcBlockArg(b *parser.BlockArgumentNode, want TFunc, self Type) (ast.Expr, *parser.BlockArgumentNode) {
	en, ok := b.Expression.(*exprNode)
	if !ok {
		return nil, b
	}
	ft, isFn := en.e.typ.(TFunc)
	switch {
	case !isFn || ft.Proc || self != nil:
		return nil, b
	case typeEq(ft, want):
		return reparsed(en.e), b
	case ft.Rest:
		return nil, b
	}
	ft.Proc = true
	return nil, &parser.BlockArgumentNode{Location: b.Location, Expression: &exprNode{Node: en.Node, e: expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: xOf(en.e)}}, typ: ft}}}
}

// closureHead opens a closure's func literal; wrapped when a generic `{ (E) -> U? }` wants Go's *U around the block's
// own U?: a leaf C's **C (decision 360), an Integer/Float rbOpt's *T (decision 396).
func (f *fctx) closureHead(sig *BlockSig, env map[string]Type, ps []string, ret Type, retS string) bool {
	if boxed := boxedLeafOpt(sig.Ret, env); boxed != nil {
		f.exprStmt(funcLit("(" + strings.Join(ps, ", ") + ") *" + f.c.goType(ret)))
		f.indent++
		f.returnStmt(callOf(&ast.IndexExpr{X: ast.NewIdent("rbBoxNil"), Index: boxed}, callOf(funcLit("()"+retS))))
		return true
	}
	if boxedValOpt(sig.Ret, env) {
		f.exprStmt(funcLit("(" + strings.Join(ps, ", ") + ") *" + f.c.goType(stripOpt(ret))))
		f.indent++
		f.returnStmt(goCall("rbOptToPtr", "", callOf(funcLit("()"+retS))))
		return true
	}
	f.exprStmt(funcLit("(" + strings.Join(ps, ", ") + ")" + retS))
	return false
}

// instBlock is a literal block whose self is a subclass of the one its method's signature names (blockSelfAt).
type instBlock struct {
	block *parser.BlockNode
	self  Type
}

// genClosure renders a block as a Go func literal.
func (f *fctx) genClosure(n parser.Node, block parser.Node, sig *BlockSig, env map[string]Type) ast.Expr { //nolint:cyclop,gocognit // a block's parameters, self and body
	bin := f.binNext
	f.binNext = false
	params := substAll(sig.Params, env)
	self := subst(sig.Self, env) // an escaped block's self, a leading Go param (decision 164)
	param, narrowed := self, false
	if b, ok := block.(*parser.BlockNode); ok && self != nil && f.instBlock.block == b {
		self, narrowed = f.instBlock.self, true
	}
	written := block != nil && !f.amperBlock(block)                                // `&@blk` reads the enclosing self's @blk
	if t, ok := self.(TClass); ok && t.C.isStruct() && f.owner != t.C && written { // an `@x` in it is that object's
		savedOwner := f.owner
		f.owner = t.C
		defer func() { f.owner = savedOwner }()
	}
	var body parser.Node
	var names blockParams
	var symbolCall string
	switch b := block.(type) {
	case *parser.BlockNode:
		names = f.blockParamList(b.Parameters)
		body = b.Body
	case *parser.LambdaNode:
		names = f.blockParamList(b.Parameters)
		body = b.Body
	case *parser.BlockArgumentNode:
		if f.isBlockParam(b.Expression) {
			return f.forwardClosure(b, sig, env)
		}
		if code, ok := restBlockFunc(b, sig); ok {
			return code
		}
		var code ast.Expr
		if code, b = funcBlockArg(b, TFunc{Params: params, Ret: subst(sig.Ret, env), Rest: sig.Rest}, self); code != nil {
			return code
		}
		sym, ok := b.Expression.(*parser.SymbolNode)
		if !ok {
			if code, ok := f.objectBlockArg(n, b, sig, env, self); ok {
				return code
			}
			b, held := f.maybeNoBlock(b, sig)
			code := f.genClosure(n, f.blockArgBlock(n, b, f.blockValues(n, b, params, sig.Rest)), sig, env)
			if held != nil {
				code = callOf(id("rbBlockIf"), held, code)
			}
			return code
		}
		if untypedRest(params, sig.Rest) && self == nil { // `super(&:<=)` into a gem's untyped &block
			return goExpr(f.symbolProcAny(sym.Unescaped.Value))
		}
		symbolCall = sym.Unescaped.Value
		names = f.symbolBlockNames(b, symbolCall, len(params))
	default:
		f.c.unsupported(f.f, block)
	}
	bindParams := func() ([]string, func()) {
		f.binParams, f.viewSplat = bin, f.windowSplat(block)
		if b, ok := block.(*parser.BlockNode); ok && f.armBlock.block == b {
			f.armParams = f.armBlock.params
		}
		defer func() { f.binParams, f.viewSplat, f.armParams = false, false, nil }()
		return f.bindClosureParams(n, names, params, sig.Rest)
	}
	gen := func(t tail) {
		if symbolCall != "" {
			e := f.symbolBlockCall(n, block, symbolCall, names)
			f.checkPairResult(n, symbolCall, e, t)
			f.applyTail(n, e, t)
			return
		}
		saved, savedLM := f.bodyStmts, f.lastMatch
		f.bodyStmts = body
		f.ownLastMatch()
		f.genStmts(body, t)
		f.bodyStmts, f.lastMatch = saved, savedLM
	}
	// A block is its own Go function: a begin around the call (or in the
	// method) must not route the block's value into the enclosing result.
	// A begin in the block keeps the value in the closure's own ret_.
	savedBegins, savedRetVar, savedWrap := f.begins, f.retVar, f.wrap
	f.begins, f.retVar, f.wrap = 0, "ret_", nil
	defer func() { f.begins, f.retVar, f.wrap = savedBegins, savedRetVar, savedWrap }()
	// probe the body's type if the block return has unbound vars
	ret := closed(sig.Ret, env)
	nilAcc := "" // `reduce(nil) { |acc, x| ... }`: A bound by a nil argument alone is what the block returns, or nil
	if tv, ok := sig.Ret.(TVar); ok && ret != nil && isNil(ret) {
		nilAcc, ret = tv.Name, nil
	}
	var writtenAcc Type // what the block assigns its first parameter, so far: the first pass types a read of it as it came in
	blockType := func() Type {
		var types []Type
		var lits []bool
		f.probe(func() {
			saved, savedRuby := f.enterRubyBlock(block, names.locals())
			f.closures++
			f.pushLoop(loopClosure)
			f.withClosureSelf(self, func() {
				_, pro := bindParams()
				pro()
				if c, ok := n.(*parser.CallNode); ok {
					f.openMemo(c, names)
				}
				f.redoLabel(body)
				f.withNextTail(tail{kind: tailReturn, types: &types, lits: &lits}, gen)
				if own := names.locals(); f.pass < 2 && len(own) > 0 && own[0] == names[0].Name {
					if info := f.localInfo(own[0]); info != nil {
						writtenAcc = info.typ
					}
				}
			})
			f.popLoop()
			f.closures--
			f.leaveRubyBlock(saved, savedRuby)
		})
		return f.joinAllFrom(n, types, lits)
	}
	if ret == nil {
		if f.bindBlockRet(n, sig, env, blockType(), nilAcc) {
			params = substAll(sig.Params, env) // the accumulator param is that type too
		}
		ret = subst(sig.Ret, env)
	} else if c, call := n.(*parser.CallNode); call && numberFold(c, ret) {
		if tv, ok := sig.Ret.(TVar); ok {
			bind := func(acc Type) {
				env[tv.Name], ret = acc, acc
				params = substAll(sig.Params, env)
			}
			bind(f.foldReturn(ret, func(acc Type) Type {
				bind(acc)
				got := blockType()
				if got != nil && isReal(got) {
					got = foldType(got, writtenAcc)
				}
				return got
			}))
		}
	}
	b := &stmtList{}
	savedBuf := f.buf
	f.buf = b
	saved, savedRuby := f.enterRubyBlock(block, names.locals())
	f.closures++
	f.pushLoop(loopClosure)
	savedSelfType, savedSelfCode := f.selfType, f.selfCode
	if self != nil {
		f.selfType, f.selfCode = self, "self"
	}
	ps, pro := bindParams()
	if self != nil {
		name := "self "
		if narrowed {
			name = "self_ "
		}
		ps = append([]string{name + f.c.goType(param)}, ps...)
	}
	retS := ""
	if !isVoid(ret) {
		retS = " " + f.c.goType(ret)
		if containsRescue(body) {
			retS = " (ret_" + retS + ")"
		}
	}
	wrapped := f.closureHead(sig, env, ps, ret, retS)
	f.indent++
	if narrowed {
		f.define(leaf("self"), rbAsCall(f.c.goType(self), id("self_"), self.String()))
		f.assignTo(leaf("_"), leaf("self"))
	}
	pro()
	if c, ok := n.(*parser.CallNode); ok {
		f.openMemo(c, names)
	}
	f.hoistLocals(f.rbFrames[len(f.rbFrames)-1].key)
	f.redoLabel(body) // redo reruns the block with the same arguments: a closure is its own Go function (#52)
	savedRows := f.untypedRows
	if f.untypedRowBlock(n, ret) {
		f.untypedRows = f.closures
	}
	if isVoid(ret) {
		f.withNextTail(tail{}, gen)
	} else {
		f.withNextTail(tail{kind: tailReturn, typ: ret}, gen)
	}
	f.untypedRows = savedRows
	f.indent--
	if b.hasDirective(true) {
		// the block's statements moved the line mapping; what follows it on the Go side is the call's line again. Only then: a block without its own directives (&:sym) would look to linters like it ends in blank lines.
		f.lineOf(n)
	}
	if wrapped {
		f.closeBlock()
		f.indent--
	}
	f.closeBlock()
	f.selfType, f.selfCode = savedSelfType, savedSelfCode
	f.popLoop()
	f.closures--
	f.leaveRubyBlock(saved, savedRuby)
	f.balanced()
	f.buf = savedBuf
	if lit := closureLit(b); lit != nil {
		return &closureExpr{FuncLit: lit, body: b}
	}
	return goExpr(strings.TrimSpace(b.String()))
}

// bindClosureParams binds a closure's params as bindBlockParams does,
// returning each Go param with its type. A variadic lambda's (rest) last
// param is a Go `...E`, which its `*name` holds as an Array (decision 152).
func (f *fctx) bindClosureParams(n parser.Node, names blockParams, params []Type, rest bool) ([]string, func()) {
	if rest && len(params) == 1 && !names.hasRest() {
		return f.bindFromRest(n, names, params[0])
	}
	if arm := f.armParams; arm != nil && !rest && len(names) <= len(params) && !names.hasTuple() && !names.hasRest() {
		return f.bindNarrowed(n, names, params, arm)
	}
	if rest && len(params) == 1 && isAny(params[0]) && len(names) > 0 && (len(names) > 1 || names[0].Name == procArgs) && !isLambdaCall(n) {
		goParams, pro := f.bindVariadic(n, names, params, rest)
		rp, _, _ := strings.Cut(goParams[0], " ")
		return goParams, func() { // `|a, *b|` and `|a, b = 2, *c|` spread a lone Array over their names, however the block is called (decision 367)
			f.assignTo(goExpr(rp), goCall("rbAutoSplat", "", goExpr(rp)))
			pro()
		}
	}
	return f.bindVariadic(n, names, params, rest)
}

// bindVariadic is bindClosureParams for a closure whose names take the Go params by position.
func (f *fctx) bindVariadic(n parser.Node, names blockParams, params []Type, rest bool) ([]string, func()) {
	k, lead, extra := len(params), names, blockParams(nil)
	restName := ""
	if rest {
		// Ruby fills `|a, b|` over `(Integer, *String)` positionally: b is the rest's first element, not the rest Array (only a `*name` is). A block with fewer names than leading params binds the ones it has.
		k = len(params) - 1
		if names.hasRest() {
			restName, lead = names[len(names)-1].Name, names[:len(names)-1]
		}
		if len(lead) > k {
			lead, extra = lead[:k], lead[k:]
		}
		if extra.hasTuple() {
			f.errorf(n, "unsupported block parameter form: a destructuring parameter over a variadic block's rest")
		}
	}
	goParams, pro := f.bindBlockParams(n, lead, params[:k])
	ps := make([]string, 0, len(goParams)+1)
	for i, gp := range goParams {
		ps = append(ps, gp+" "+f.c.goType(params[i]))
	}
	if !rest {
		return ps, pro
	}
	rp, et := f.newTmp(), f.c.goType(params[k])
	ps = append(ps, rp+" ..."+et)
	return ps, func() {
		pro()
		for i, nm := range extra {
			f.bindBlockParam(nm.Name, expr{x: goCall("rbArgAt", "", goExpr(rp), intLit(strconv.Itoa(i))), typ: params[k]})
		}
		if restName == "" {
			f.discardStmt(goIdentOr(rp))
			return
		}
		v := f.blockParam(restName, TClass{C: f.c.classes["Array"], Args: []Type{params[k]}})
		if v.goName != "_" {
			f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(v.goName)}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: goExpr(et)}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: &ast.SliceExpr{X: goExpr(rp), Low: goCall("min", "", intLit(strconv.Itoa(len(extra))), goCall("len", "", goExpr(rp)))}}}}}}})
		} else {
			f.discardStmt(goIdentOr(rp))
		}
		f.noteUnused(v)
	}
}

// bindFromRest binds `|a, b|` for a block the method calls as `{ (*T) -> R }`: each name is that argument, or nil
// (T's zero value) past the ones passed.
func (f *fctx) bindFromRest(n parser.Node, names blockParams, et Type) ([]string, func()) {
	arm := f.armParams
	rp := f.newTmp()
	return []string{rp + " ..." + f.c.goType(et)}, func() {
		if _, untyped := et.(TAny); untyped && len(names) > 1 {
			f.assignTo(goExpr(rp), goCall("rbAutoSplat", "", goExpr(rp))) // a proc of two or more params splats a lone Array, as MRI's (decision 302)
		}
		for i, nm := range names {
			f.noteOptional(nm, et, pastEnd(goExpr(rp), i))
			f.bindBlockParam(nm.Name, f.armParam(n, expr{x: goCall("rbArgAt", "", goExpr(rp), intLit(strconv.Itoa(i))), typ: et}, i, arm))
		}
		if len(names) == 0 {
			f.discardStmt(goIdentOr(rp))
		}
	}
}

// bindNarrowed binds a block's names to the types its call gives them (arm), each checked against the Go param's.
func (f *fctx) bindNarrowed(n parser.Node, names blockParams, params, arm []Type) ([]string, func()) {
	ps, tmps := make([]string, len(params)), make([]string, len(params))
	for i, p := range params {
		tmps[i] = "_"
		if i < len(names) {
			tmps[i] = f.newTmp()
		}
		ps[i] = tmps[i] + " " + f.c.goType(p)
	}
	return ps, func() {
		for i, nm := range names {
			f.bindBlockParam(nm.Name, f.armParam(n, expr{x: goExpr(tmps[i]), typ: params[i]}, i, arm))
		}
	}
}

// withNextTail runs gen(t) with t as the tail a bare `next` returns through.
func (f *fctx) withNextTail(t tail, gen func(tail)) {
	saved := f.nextTail
	defer func() { f.nextTail = saved }() // when gen panics too: an arm that does not compile is caught, and the enclosing block goes on
	f.nextTail = t
	gen(t)
}

// iterClassTwin is an iterator call's twin for its one argument's class, as other calls take: (1.0..2.0).step(0.5) is __step_float (decision 299).
func (f *fctx) iterClassTwin(n *parser.CallNode, e *entry, recvT Type) *entry {
	args := callArgs(n)
	if len(args) != 1 || isSplat(args[0]) { // `each(*args, &block)`: the splat's class is not an argument's
		return nil
	}
	f.curBlock = n.Block
	o := f.overload(e, recvT, args)
	f.curBlock = nil
	if o != nil && o.M.Iterator && o.M.Name != "__"+overloadBase(e.M.Name)+"_1" {
		return o
	}
	return nil
}

// iterTuple is the tuple a statement iterates (genTupleIterCall): not `[A.new, B.new].map(&:close)`, whose receiver would run twice.
func (f *fctx) iterTuple(n *parser.CallNode, recvT Type, t tail) (TTuple, bool) {
	tt, ok := recvT.(TTuple)
	if !ok || t.kind != tailNone {
		return tt, false
	}
	e := f.resolveIter(n, arrayOfAny(f.c))
	return tt, e != nil && e.M.Iterator
}

// genTupleIterCall is `[1.0, 42].each { }`: it iterates a copy of the fields as an Array of their union (decision 366).
func (f *fctx) genTupleIterCall(n *parser.CallNode, tt TTuple, t tail) bool {
	et := joinAllUnion(tt.Elems)
	tmp := f.newTmp()
	recv := f.genExpr(n.Receiver, nil)
	f.define(goExpr(tmp), f.materialize(recv))
	parts := make([]ast.Expr, len(tt.Elems))
	for i, ft := range tt.Elems {
		parts[i] = f.coerce(n, expr{x: selX(goExpr(tmp), "F"+strconv.Itoa(i)), typ: ft}, et)
	}
	at := TClass{C: f.c.classes["Array"], Args: []Type{et}}
	pinned := *n
	pinned.Receiver = &exprNode{Node: n.Receiver, e: expr{x: arrayLit(f.c.goType(et), parts), typ: at}}
	return f.genIterCall(&pinned, t)
}

// coreEachWanted is a user-code core each whose value is wanted: a typed slot, or a def's tail when a caller uses the
// def's value (decision 365).
func (f *fctx) coreEachWanted(m *Method, t tail) bool {
	if !coreEach(m) {
		return false
	}
	if t.typ != nil {
		return !isVoid(t.typ) && !f.eachUnread(t)
	}
	return t.kind == tailReturn && f.m != nil && f.c.callValueUsed(f.m.Name, false)
}

// eachUnread is such a tail of a def whose value no caller uses, once the def has its type: inference took the each for nil,
// so the T? is what the def's other returns answer (`return enum_for(:m) unless block_given?`; decision 668).
func (f *fctx) eachUnread(t tail) bool {
	ends := t.kind == tailReturn || t.kind == tailAssign && f.begins > 0 && t.target == f.retVar // or the body of a def with a rescue or ensure
	return ends && isOpt(t.typ) && f.closures == 0 && f.m != nil && f.m.inferRet && !f.lenient() && !f.c.callValueUsed(f.m.Name, false)
}

// genIterCall emits `for ... range recv.Each(...) { body }` for iterator
// methods called with a block. Returns false if the call is not one.
// A T? receiver is guarded first: `&.` skips the loop on nil, `.` raises.
func (f *fctx) genIterCall(n *parser.CallNode, t tail) bool {
	n = f.zipEachBlock(n, t)
	if f.withIndexChain(n) != nil { // `s.gsub(re).with_index { }` is a String, not the loop its Enumerator's with_index is
		return false
	}
	if cls := f.classRef(n.Receiver); cls != nil && cls.meta == nil {
		return false
	}
	var recvT Type
	var probed expr
	if n.Receiver == nil {
		recvT = f.selfType
	} else {
		f.probe(func() { probed = f.genExpr(n.Receiver, nil); recvT = probed.typ })
	}
	if u, ok := recvT.(TUnion); ok {
		if f.splitBlockForward(n, t) {
			return true
		}
		return f.genUnionIterCall(n, u, t)
	}
	if tt, ok := f.iterTuple(n, recvT, t); ok {
		return f.genTupleIterCall(n, tt, t)
	}
	opt, isOptRecv := recvT.(TOpt)
	if isOptRecv {
		recvT = opt.Elem
	}
	e := f.resolveIter(n, recvT)
	if e == nil || !e.M.Iterator {
		return false
	}
	e = f.iterTwin(n, e, recvT, probed)
	// a gem's `xs.each(&blk)` as a value is xs, as MRI's each returns its receiver (decision 172)
	selfValue := t.kind != tailNone && (eachReturnsSelf[n.Name] || coreEach(e.M)) && (f.lenient() || f.coreEachWanted(e.M, t))
	if !selfValue && t.kind != tailNone && t.typ != nil && !isVoid(t.typ) && (!isAny(t.typ) || n.Name != "loop" || !kernelRecv(n)) && !f.lenient() && !f.valuedLoop(n) && (!coreEach(e.M) || !f.eachUnread(t)) { // loopRescue's begin: a loop that ends without StopIteration was broken out of, nil
		f.errorf(n, "the value of an iterator call (%s) cannot be used", n.Name) // gem code: nil, a broken-out loop's (decision 233)
	}
	recv := f.iterRecv(n)
	safe := isOptRecv && n.IsSAFE_NAVIGATION()
	switch {
	case safe && selfValue:
		f.genSafeSelfIter(n, e, recv, opt, t)
		return true
	case safe:
		rt := f.newTmp()
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(rt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(recv.x)}}, optNotNil(goExpr(rt), opt))
		f.indent++
		recv = withDeref(goExpr(rt), opt, expr{typ: opt.Elem})
	case isOptRecv:
		recv = f.nilGuard(n, recv, n.Name)
	}
	if selfValue {
		f.genSelfValueIter(n, e, recv, t)
	} else {
		f.genIterCallLoop(n, e, recv, t, safe)
	}
	return true
}

func (f *fctx) iterRecv(n *parser.CallNode) expr {
	if n.Receiver == nil {
		return expr{x: goExpr(f.selfCode), typ: f.selfType, classObj: f.selfClassObj}
	}
	return f.genExpr(n.Receiver, nil)
}

// genIterCallLoop emits genIterCall's loop and its value; safe closes the `&.` guard opened around it.
func (f *fctx) genIterCallLoop(n *parser.CallNode, e *entry, recv expr, t tail, safe bool) {
	closeSafe := func() {
		if safe {
			f.indent--
			f.closeBlock()
		}
	}
	if f.iterBreakValue { // a gem's own iterator as a value: the break's value, nil when it runs to its end (decision 475)
		f.iterBreakValue = false
		f.genBrokenIterLoop(n, e, recv, t, false)
		closeSafe()
		return
	}
	if t.kind != tailNone && f.valuedLoop(n) {
		f.genValuedLoop(n, e, recv, t)
		return
	}
	valued := f.kernelLoopValue(n, t)
	f.iterValue = valued
	f.genIterLoop(n, e, recv)
	closeSafe()
	f.iterEmptyTail(n, t, valued)
}

// valuedLoop is a `loop do ... break v ... end` whose value the program's own code may read: only a break ends the loop
// (loopRescue has the StopIteration one), so the value is the breaks' (decision 638).
func (f *fctx) valuedLoop(n *parser.CallNode) bool {
	b, ok := n.Block.(*parser.BlockNode)
	if !ok || n.Name != "loop" || !kernelRecv(n) || f.lenient() || b.Body == nil || !blockBreaks(b.Body) && !blockBreaksValue(b.Body) {
		return false
	}
	recvT := f.selfType
	if n.Receiver != nil { // Kernel.loop
		f.probe(func() { recvT = f.genExpr(n.Receiver, nil).typ })
	}
	e := f.resolve(recvT, "loop")
	return e != nil && e.M.File.isPrelude()
}

func (f *fctx) genValuedLoop(n *parser.CallNode, e *entry, recv expr, t tail) {
	b, _ := n.Block.(*parser.BlockNode)
	if blockBreaks(b.Body) { // a valueless break is nil: the value starts so
		if t.kind == tailReturn { // and a method's is what follows the loop
			f.iterValue = &t
			f.genIterLoop(n, e, recv)
			f.emptyTail(n, t)
			return
		}
		f.emptyTail(n, t)
	}
	f.iterValue = &t
	f.genIterLoop(n, e, recv)
	if t.kind == tailReturn && t.typ != nil && !isVoid(t.typ) { // Go does not see that the range over loop never ends
		f.emitStmt(exprS(goCall("panic", "", strLit("unreachable"))))
	}
}

// genSelfValueIter is an iterator call whose value is its receiver, as MRI's each returns it (decision 172), or nil when
// its block breaks.
func (f *fctx) genSelfValueIter(n *parser.CallNode, e *entry, recv expr, t tail) {
	tmp := f.newTmp()
	f.varDecl(tmp, f.c.goType(recv.typ), nodeOf(recv)) // typed: a literal receiver (`4.times`) is an Integer, not Go's int
	recv.x = goExpr(tmp)
	if f.iterBreakValue || t.kind != tailNone && f.breaksNil(n) {
		f.iterBreakValue = false
		f.genBrokenIterLoop(n, e, recv, t, true)
		return
	}
	f.genIterLoop(n, e, recv)
	f.applyTail(n, f.eachValue(e.M, recv), t)
}

// breaksNil reports that n's block has a break that ends the call: a valueless one, or any in gem code (a program's own
// `break v` is an error).
func (f *fctx) breaksNil(n *parser.CallNode) bool {
	b, ok := n.Block.(*parser.BlockNode)
	return ok && b.Body != nil && (blockBreaks(b.Body) || f.lenient() && blockBreaksValue(b.Body))
}

// genSafeSelfIter is `xs&.each { }` as a value: xs, or nil when it is nil or the block breaks.
func (f *fctx) genSafeSelfIter(n *parser.CallNode, e *entry, recv expr, opt TOpt, t tail) {
	rt := f.newTmp()
	f.define(goExpr(rt), f.materialize(recv))
	inner := withDeref(goExpr(rt), opt, expr{typ: opt.Elem})
	res, bt, typ := f.brokenResult(f.eachValue(e.M, inner).typ)
	f.openIf(nil, optNotNil(goExpr(rt), opt))
	f.indent++
	f.iterBroke = bt
	f.genIterLoop(n, e, inner)
	f.iterBroke = nil
	f.assignTo(goExpr(res), f.coerce(n, f.eachValue(e.M, inner), typ))
	f.indent--
	f.closeBlock()
	if bt.used {
		f.label(bt.label)
	}
	f.applyTail(n, expr{x: goExpr(res), typ: typ}, t)
}

// brokenResult declares the value of a loop over a receiver of type t that may be nil instead: untyped in gem code, whose
// break may carry any value. It stands above the loop: the goto may not jump over a declaration.
func (f *fctx) brokenResult(t Type) (string, *brokeTarget, Type) {
	if f.lenient() || isAny(t) || isNil(t) {
		t = TAny{}
	} else {
		t = optOf(t)
	}
	res := f.newTmp()
	f.varDecl(res, f.c.goType(t), nil)
	return res, &brokeTarget{label: "broke" + res, res: res}, t
}

// genBrokenIterLoop is `r.times do ... break ... end` as a value (prime's miller_rabin_test): the receiver when
// the loop runs to its end, nil when a break leaves it, as MRI's; the break is a goto past the receiver's assignment.
// A gem's own iterator (ended false) has no receiver value: it is nil at its end (decision 475).
func (f *fctx) genBrokenIterLoop(n *parser.CallNode, e *entry, recv expr, t tail, ended bool) {
	var vt Type = TAny{}
	if ended {
		vt = f.eachValue(e.M, recv).typ
	}
	res, bt, typ := f.brokenResult(vt)
	f.iterBroke = bt
	f.genIterLoop(n, e, recv)
	f.iterBroke = nil
	if ended {
		f.assignTo(goExpr(res), f.coerce(n, f.eachValue(e.M, recv), typ))
	}
	if bt.used {
		f.label(bt.label)
	}
	f.applyTail(n, expr{x: goExpr(res), typ: typ}, t)
}

// iterTwin is the twin an iterator call takes: literal options (CSV.foreach(path, headers: true), decision 117), its
// argument's class, or a binary receiver's (`bin.each_char { }`, decision 352).
func (f *fctx) iterTwin(n *parser.CallNode, e *entry, recvT Type, probed expr) *entry {
	if rc, ok := recvT.(TClass); ok {
		if o := f.literalOverload(e.M, rc.C, callArgs(n)); o != nil && o.M.Iterator {
			e = o
		} else if o := f.iterClassTwin(n, e, recvT); o != nil {
			e = o
		}
	}
	if probed.bin {
		if o := f.binTwin(e.M, probed, callArgs(n)); o != nil && o.M.Iterator {
			e = o
		}
	}
	if o := f.windowViewIter(n, e, recvT); o != nil && o.M.Iterator {
		e = o
	}
	return e
}

// resolveIter is the method an iterator call names: its zero-argument twin for a call with none, Kernel's for a gem
// module's own `loop do ... end`.
func (f *fctx) resolveIter(n *parser.CallNode, recvT Type) *entry {
	e := f.resolve(recvT, n.Name)
	if e != nil && len(callArgs(n)) == 0 && slices.ContainsFunc(e.M.Params, func(p Param) bool { return p.Default == nil && !p.Rest && !p.Keyword && !p.KwRest }) {
		if z := f.resolve(recvT, "__"+n.Name+"_0"); z != nil && z.M.Iterator { // decision 12's arity twin (`0.step do ... end`)
			return z
		}
	}
	if c, ok := recvT.(TClass); ok && e != nil && e.M.Iterator && e.M.File.isPrelude() && !e.M.hasKeywords() && len(callArgs(n)) > len(e.M.Params) && !slices.ContainsFunc(e.M.Params, func(p Param) bool { return p.Rest }) {
		if z := c.C.lookup("__" + overloadBase(n.Name) + "_" + strconv.Itoa(len(callArgs(n)))); z != nil && z.M.Iterator { // `"a".upto("e", true) { }`
			return z
		}
	}
	if e == nil && n.Receiver == nil && f.owner != nil && f.owner.IsModule && f.lenient() {
		e = f.c.classes["Object"].lookup(n.Name)
	}
	if e != nil && e.M.Block == nil {
		if b := f.resolve(recvT, "__"+overloadBase(n.Name)+"_block"); b != nil && b.M.Iterator { // `xs.zip(ys) { }` (decision 389)
			if c, ok := recvT.(TClass); ok {
				if r := manyTwin(e.M, c.C, callArgs(n), true); r != nil { // `xs.zip(ys, zs) { }`
					return r
				}
			}
			return b
		}
	}
	return e
}

// untypedRowBlock is a gem's `Array.new(n) { ... }` whose elements are untyped (matrix's `@v = Array.new(@size) {
// Array.new(@size, 0) }`, later written with Floats): each row the block builds is an Array[untyped] (untypedRow).
func (f *fctx) untypedRowBlock(n parser.Node, ret Type) bool {
	c, ok := n.(*parser.CallNode)
	if !ok || !f.lenient() || !isAny(ret) || c.Name != "new" {
		return false
	}
	r, ok := c.Receiver.(*parser.ConstantReadNode)
	return ok && r.Name == "Array"
}

// untypedRow converts a fresh Array the untypedRowBlock returns into an Array[untyped], as MRI's row holds any value:
// an Array[Integer] row took `row[j] = 0.82` through the untyped view as a TypeError (decision 420). Fresh, so the copy
// aliases nothing.
func (f *fctx) untypedRow(n parser.Node, e expr, t tail) expr {
	if f.untypedRows == 0 || f.untypedRows != f.closures || !isAny(t.typ) {
		return e
	}
	at, ok := e.typ.(TClass)
	if !ok || at.C != f.c.classes["Array"] || len(at.Args) != 1 || isAny(at.Args[0]) {
		return e
	}
	switch x := n.(type) {
	case *parser.ArrayNode:
	case *parser.CallNode:
		if r, ok := x.Receiver.(*parser.ConstantReadNode); !ok || r.Name != "Array" || x.Name != "new" {
			return e
		}
	default:
		return e
	}
	return expr{x: callOf(&ast.IndexExpr{X: leaf("rbAs"), Index: &ast.StarExpr{X: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}}}, goCall("any", "", xOf(e)), strLit("Array[untyped]")), typ: TClass{C: at.C, Args: []Type{TAny{}}}}
}

// splitBlockForward is a gem's `generator.each(&block)` as its method's value, on a union, passing on the method's own
// optional block (prime's Prime#each): without one the call takes each member's block-less form (a `__each_enum` twin,
// decision 418), with one the loop runs as before; a union's iterator call has no value of its own.
func (f *fctx) splitBlockForward(n *parser.CallNode, t tail) bool {
	ba, ok := n.Block.(*parser.BlockArgumentNode)
	if !ok || !f.lenient() || t.kind == tailNone || f.splittingForward || f.m == nil || f.m.Block == nil || !f.m.Block.Optional && !f.m.Block.Untyped {
		return false
	}
	lv, ok := ba.Expression.(*parser.LocalVariableReadNode)
	if !ok || f.m.Node == nil || f.m.Node.Parameters == nil || f.m.Node.Parameters.Block == nil || amperParam(f.m.Node.Parameters).Name == nil || *amperParam(f.m.Node.Parameters).Name != lv.Name {
		return false
	}
	blk := f.genExpr(lv, nil)
	f.openIf(nil, &ast.BinaryExpr{X: xOf(blk), Op: token.EQL, Y: leaf("nil")})
	f.indent++
	without := *n
	without.Block = nil
	f.genStmt(&without, t)
	f.indent--
	f.elseBlock()
	f.indent++
	f.splittingForward = true
	if f.iteratesUnion(n) {
		f.genStmt(n, tail{})
		f.emptyTail(n, t) // a gem iterator call's value: nil (decision 233)
	} else {
		f.genStmt(n, t) // `config.redis(&block)` on a Capsule | Config answers what the block does (decision 648)
	}
	f.splittingForward = false
	f.indent--
	f.closeBlock()
	return true
}

// iteratesUnion reports a call on a union with a member whose method is an iterator, which has no value.
func (f *fctx) iteratesUnion(n *parser.CallNode) bool {
	u, ok := stripOpt(f.probeType(n.Receiver, nil)).(TUnion)
	return ok && slices.ContainsFunc(u.Members, func(m Type) bool {
		e := f.resolve(m, n.Name)
		return e != nil && !isNil(m) && e.M.Iterator
	})
}

// genUnionIterCall is genIterCall on a union (decision 150): a type switch
// whose arms loop over the members whose method is an iterator and call
// it on the others, as unionCall does. False when no member's is one.
func (f *fctx) genUnionIterCall(n *parser.CallNode, u TUnion, t tail) bool {
	entries := make([]*entry, len(u.Members))
	found := false
	for i, m := range u.Members {
		if e := f.resolve(m, n.Name); e != nil && e.M.Iterator && !isNil(m) {
			entries[i], found = e, true
		}
	}
	if !found {
		return false
	}
	if t.kind != tailNone && t.typ != nil && !isVoid(t.typ) {
		f.errorf(n, "the value of an iterator call (%s) cannot be used", n.Name)
	}
	recv := f.genExpr(n.Receiver, nil)
	sw := f.newTmp()
	f.openTypeSwitch(sw, nodeOf(recv))
	f.switches++
	for i, m := range u.Members {
		goT := "nil"
		if !isNil(m) {
			goT = f.c.goType(m)
		}
		f.caseClause(goIdentOr(goT))
		saved := f.enterBlock()
		f.indent++
		switch {
		case isNil(m):
			f.warn(n, "%s called on %s, which may be nil (raises NoMethodError on nil)", n.Name, u)
			f.exprStmt(noMethod(n.Name, leaf("nil")))
		case entries[i] != nil:
			f.genIterLoop(n, entries[i], expr{x: goExpr(sw), typ: m})
		case f.lenient() && isTuple(m) && f.resolve(arrayOfAny(f.c), n.Name) != nil && f.resolve(arrayOfAny(f.c), n.Name).M.Iterator:
			// a gem's mixed literal is a tuple in Go and an Array in Ruby: its loop is the Array's (decision 444)
			f.genIterLoop(n, f.resolve(arrayOfAny(f.c), n.Name), expr{x: methodCall(goExpr(sw), "_ToAny"), typ: arrayOfAny(f.c)})
		case f.lenient() && f.resolve(m, n.Name) == nil && f.c.isDelegator(classOf(m)): // a Delegator forwards the loop to its object (Homebrew's Requirements)
			obj := f.genMethodCall(n, expr{x: goExpr(sw), typ: m}, "__getobj__", nil, nil)
			f.genStmt(&parser.CallNode{Location: n.Location, Receiver: &exprNode{Node: n, e: obj}, Name: n.Name, Arguments: n.Arguments, Block: n.Block}, tail{})
		case f.lenient() && f.resolve(m, n.Name) == nil: // a gem's member without the method: NoMethodError if taken, as MRI's
			f.exprStmt(noMethod(n.Name, goExpr(sw)))
		default:
			f.emitExprStmt(n, f.genMethodCall(n, expr{x: goExpr(sw), typ: m}, n.Name, callArgs(n), n.Block))
		}
		f.indent--
		f.leaveBlock(saved)
	}
	f.unionMiss(sw, u)
	f.switches--
	f.closeBlock()
	if t.kind != tailNone {
		f.emptyTail(n, t)
	}
	return true
}

// genFor is `for x in coll`: coll.each as a range loop whose variables and
// body locals stay in the enclosing scope, since Ruby's for opens no block.
func (f *fctx) genFor(n *parser.ForNode, t tail) {
	f.reNarrowLoop(func(name string) bool {
		return f.writesKey(n.Index, name) || n.Statements != nil && f.writesKey(n.Statements, name)
	}, func() { f.genForLoop(n, t) })
	f.genForLoop(n, t)
}

func (f *fctx) genForLoop(n *parser.ForNode, t tail) {
	recvT := f.probeType(n.Collection, nil)
	e := f.resolve(recvT, "each")
	if e == nil || !e.M.Iterator {
		f.errorf(n.Collection, "for needs a collection whose each is an iterator (Array, Range, Hash, Set, ...), not %s", recvT)
	}
	coll := f.genExpr(n.Collection, nil)
	var val expr // the loop's value in a program's own code: the collection, nil when a break leaves it
	var res string
	var bt *brokeTarget
	valued := !f.lenient() && f.coreEachWanted(e.M, t)
	if valued {
		coll.x = f.held(coll)
		val = expr{x: coll.x, typ: coll.typ}
		if n.Statements != nil && blockBreaks(n.Statements) {
			res, bt, val.typ = f.brokenResult(coll.typ)
		}
	}
	recv := f.looseRange(coll, "each", 0)
	env := receiverEnv(e, recv)
	yields := substAll(e.M.Block.Params, env)
	call := f.callX(e, recv, nil, env)
	tmps := make([]string, len(yields))
	for i := range tmps {
		tmps[i] = f.newTmp()
	}
	f.pushLoop(loopIter)
	f.loops[len(f.loops)-1].broke = bt
	saved := f.enterBlock()
	if len(tmps) == 0 {
		f.openRange(call)
	} else {
		f.emitStmt(rangeOver(rangeVars(strings.Join(tmps, ", ")), call))
	}
	f.indent++
	vals := make([]expr, len(yields))
	for i, y := range yields {
		vals[i] = expr{x: goExpr(tmps[i]), typ: y}
	}
	switch ix := n.Index.(type) {
	case *parser.LocalVariableTargetNode:
		if len(vals) != 1 {
			f.errorf(ix, "for with one variable over a %d-value each", len(vals))
		}
		f.assignLocal(ix, ix.Name, vals[0], nil)
	case *parser.MultiTargetNode:
		if len(vals) == 1 {
			f.genMultiWrite(&parser.MultiWriteNode{Location: ix.Location, Lefts: ix.Lefts, Rest: ix.Rest, Rights: ix.Rights, Value: &exprNode{Node: ix, e: vals[0]}})
			break
		}
		if ix.Rest != nil || len(ix.Rights) > 0 || len(ix.Lefts) != len(vals) {
			f.errorf(ix, "for needs %d variables here", len(vals))
		}
		for i, l := range ix.Lefts {
			lt, ok := l.(*parser.LocalVariableTargetNode)
			if !ok {
				f.errorf(l, "unsupported for variable %s", nodeType(l))
			}
			f.assignLocal(lt, lt.Name, vals[i], nil)
		}
	default:
		f.errorf(n.Index, "unsupported for variable %s", nodeType(n.Index))
	}
	f.redoLabel(n.Statements)
	f.genStmts(n.Statements, tail{})
	f.indent--
	f.leaveBlock(saved)
	f.closeBlock()
	f.popLoop()
	if !valued {
		f.emptyTail(n, t)
		return
	}
	if bt != nil {
		f.assignTo(goExpr(res), f.coerce(n, expr{x: val.x, typ: coll.typ}, val.typ))
		val.x = goExpr(res)
		if bt.used {
			f.label(bt.label)
		}
	}
	f.applyTail(n, val, t)
}

// iterEmptyTail is an iterator call's value when the loop ends: nil, unless a valued loop's assignment already started it so.
func (f *fctx) iterEmptyTail(n parser.Node, t tail, valued *tail) {
	if t.kind != tailNone && (valued == nil || t.kind != tailAssign) {
		f.emptyTail(n, t)
	}
}

// kernelLoopValue is the tail a gem's `loop do ... break v ... end` in value position puts v in, or nil (prime's each,
// decision 410), as a valued while's (decision 364).
func (f *fctx) kernelLoopValue(n *parser.CallNode, t tail) *tail {
	blk, ok := n.Block.(*parser.BlockNode)
	if !ok || n.Name != "loop" || !kernelRecv(n) || !f.lenient() {
		return nil
	}
	st, ok := blk.Body.(*parser.StatementsNode)
	if !ok {
		return nil
	}
	return f.loopValue(st, t)
}

// genIterLoop emits the range loop of iterator entry e on recv.
func (f *fctx) genIterLoop(n *parser.CallNode, e *entry, recv expr) {
	if f.binNoting() {
		f.noteRecv(n, recv.typ)
	}
	n = f.c.spreadIter(f.yieldRecv(recv.typ), n)
	recv = f.looseRange(recv, n.Name, len(callArgs(n)))
	e, recv, args := f.numericIterArgs(e, recv, callArgs(n))
	m := e.M
	env := receiverEnv(e, recv)
	codes, _ := f.genArgs(n, m, env, args, nil)
	yields := substAll(m.Block.Params, env)
	call := f.callX(e, recv, codes, env)
	zipOpen := ""
	if m.Name == "__zip_2_block" { // zip's [E, U?, V?]
		p := m.Block.Params[0].(TTuple) //nolint:forcetypeassert // the prelude's signature
		if u, v := zipOpener(p.Elems[1], env), zipOpener(p.Elems[2], env); u != "rbSame" || v != "rbSame" {
			call = callOf(id("rbZip2AsSeq"), call, id(u), id(v))
		}
	}
	if len(m.Block.Params) == 1 { // zip's `{ ([E, U?]) -> void }`: generic Go yields Tuple2[E, *U] (decision 396)
		if p, ok := m.Block.Params[0].(TTuple); ok && len(p.Elems) == 2 && !isOpt(p.Elems[0]) {
			switch zipOpener(p.Elems[1], env) {
			case "rbOptFromPtr":
				zipOpen = "Val"
			case "rbFlatNil":
				zipOpen = "Flat"
			}
			if zipOpen != "" {
				call = callOf(ast.NewIdent("rbZip"+zipOpen+"Seq"), call)
			}
		}
	}
	blk, ok := n.Block.(*parser.BlockNode)
	if ba, isArg := n.Block.(*parser.BlockArgumentNode); isArg && !f.isBlockParam(ba.Expression) {
		// `2.times(&pr)` for a Proc value that is not the method's own &block: `{ |x| pr.call(x) }`, as genClosure does
		blk, ok = f.blockArgBlock(n, ba, f.blockValues(n, ba, yields, false)), true
	}
	if !ok {
		f.forwardIter(n, call, yields)
		return
	}
	names := f.blockParamList(blk.Parameters)
	saved, savedRuby := f.enterRubyBlock(blk, names.locals())
	f.viewSplat = f.windowSplat(blk)
	goParams, pro := f.bindBlockParams(n, names, yields)
	f.viewSplat = false
	allBlank := true
	for _, gp := range goParams {
		if gp != "_" {
			allBlank = false
		}
	}
	f.zipOpen = zipOpen
	head, pre := f.countedLoopHead(n, e, recv, codes, names, goParams) // its temps go above the label pushLoop places
	f.zipOpen = ""
	f.pushLoop(loopIter)
	f.loops[len(f.loops)-1].value, f.iterValue = f.iterValue, nil
	f.loops[len(f.loops)-1].broke, f.iterBroke = f.iterBroke, nil
	switch {
	case head != nil:
		f.emitStmt(head)
	case allBlank:
		f.openRange(call)
	default:
		f.emitStmt(rangeOver(slices.DeleteFunc(slices.Clone(goParams), func(s string) bool { return strings.TrimSpace(s) == "" }), call))
	}
	f.indent++
	for _, s := range pre {
		f.emitTree(s)
	}
	pro()
	f.hoistLocals(f.rbFrames[len(f.rbFrames)-1].key)
	f.redoLabel(blk.Body)
	f.genStmts(blk.Body, tail{})
	f.indent--
	f.leaveRubyBlock(saved, savedRuby)
	f.closeBlock()
	f.popLoop()
}

// genYield compiles `yield`: a direct call of the block, or a Proc call when the method's block is optional.
func (f *fctx) genYield(n *parser.YieldNode) expr {
	if f.m != nil && f.m.packsYield {
		n = f.c.packedYield(n)
	}
	if f.stopParam != "" {
		return f.stopAfterYield(n, f.genYield0(n))
	}
	return f.genYield0(n)
}

func (f *fctx) genYield0(n *parser.YieldNode) expr {
	args := []parser.Node{}
	if n.Arguments != nil {
		args = n.Arguments.Arguments
	}
	if name := f.m.optionalBlockLocal(); name != "" {
		if v := f.visibleLocal(name); v != nil && isOpt(v.typ) {
			return f.yieldMaybeMissing(n, v, args)
		}
		call := f.c.rewrite(n, func() parser.Node {
			return &parser.CallNode{Location: n.Location, Receiver: &parser.LocalVariableReadNode{Name: name, Location: n.Location}, Name: "call", Arguments: n.Arguments}
		})
		return f.genExpr(call, nil)
	}
	return f.yieldValues(n, args)
}

// genBlockCall is `blk.call(args)` on the method's own &block: a direct
// call of a required block; an optional one (a Proc? local) must be present.
func (f *fctx) genBlockCall(n *parser.CallNode) (expr, bool) {
	if n.Name != "call" || n.Block != nil {
		return expr{}, false
	}
	if name := f.m.optionalBlockLocal(); name != "" {
		if lv, ok := n.Receiver.(*parser.LocalVariableReadNode); ok && lv.Name == name && !n.IsSAFE_NAVIGATION() {
			if v := f.visibleLocal(name); v != nil && isOpt(v.typ) && f.m.Block != nil && f.m.Block.Untyped {
				// an unannotated def's block: missing, `blk.call` is MRI's NoMethodError on nil; past the check it is present
				f.openIf(nil, &ast.BinaryExpr{X: goExpr(v.goName), Op: token.EQL, Y: leaf("nil")})
				f.emitStmtIn("\t", &ast.ExprStmt{X: noMethod("call", leaf("nil"))})
				f.closeBlock()
				f.push()
				defer f.pop()
				f.applyNarrow([]narrowInfo{{local: v, typ: v.typ.(TOpt).Elem}})
				return f.genExpr(n, nil), true
			}
			f.checkBlockPresent(n, name)
		}
		return expr{}, false
	}
	if f.isBlockParam(n.Receiver) {
		return f.yieldValues(n, callArgs(n)), true
	}
	return expr{}, false
}

// yieldMaybeMissing is `yield args` where the optional block may be
// missing: MRI evaluates the arguments, then raises LocalJumpError (decision
// 132); past the check the block is narrowed to present.
func (f *fctx) yieldMaybeMissing(n *parser.YieldNode, v *local, args []parser.Node) expr {
	params := v.typ.(TOpt).Elem.(TFunc).Params
	nodes := make([]parser.Node, len(args))
	for i, a := range args {
		nodes[i] = a
		if _, splat := a.(*parser.SplatNode); splat || i >= len(params) {
			continue
		}
		e := f.genExpr(a, params[i])
		if !e.lit && !isSimpleX(e.x) {
			if e.view != nil { // the value itself, once: the call would evaluate the view a second time
				e = expr{x: e.view, typ: TAny{}}
			}
			tmp := f.newTmp()
			f.define(goExpr(tmp), nodeOf(e))
			e.x = goExpr(tmp)
		}
		nodes[i] = &exprNode{Node: a, e: e}
	}
	const msg = "no block given (yield)"
	f.c.strLits[msg] = true
	exc := f.withCause(f.genNew(n, f.c.classes["LocalJumpError"], nil, []expr{{x: strLit(msg), typ: f.cls("String"), lit: true}}, nil, nil).x)
	f.openIf(nil, &ast.BinaryExpr{X: goExpr(v.goName), Op: token.EQL, Y: leaf("nil")})
	f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("panic", "", exc)})
	f.closeBlock()
	f.push()
	defer f.pop()
	f.applyNarrow([]narrowInfo{{local: v, typ: v.typ.(TOpt).Elem}})
	var argsNode *parser.ArgumentsNode
	if n.Arguments != nil {
		argsNode = &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: nodes}
	}
	return f.genExpr(&parser.CallNode{Location: n.Location, Receiver: &parser.LocalVariableReadNode{Name: v.name, Location: n.Location}, Name: "call", Arguments: argsNode}, nil)
}

// checkBlockPresent rejects `blk.call` on an optional block (`?{ }`) where it
// may be missing: MRI's NoMethodError on nil, at compile time.
func (f *fctx) checkBlockPresent(n parser.Node, name string) {
	if v := f.visibleLocal(name); v != nil && isOpt(v.typ) {
		f.errorf(n, "the block is optional (?{ ... }) and may be missing here: check block_given? first, or call it with &.call")
	}
}

// yieldValues is `yield args` and `block.call(args)`.
func (f *fctx) yieldValues(n parser.Node, args []parser.Node) expr {
	if f.blockSig == nil && f.m != nil && f.m.yieldDisagree != "" {
		f.errorf(f.m.yieldDisagreeAt, "%s", f.m.yieldDisagree)
	}
	if f.blockSig == nil {
		f.errorf(n, "yield in a method whose signature has no block")
	}
	if f.blockSig.Rest && !f.iterator {
		return withNode(spreadCall(id("blk"), f.restArgs(n, args, f.blockSig.Params)...), f.blockSig.Ret)
	}
	codes := make([]ast.Expr, 0, len(args))
	if spread, ok := f.anySpread(args); ok && f.lenient() { // a gem's `yield(*args)`: each block parameter its position, nil past the end
		tmp := f.newTmp()
		f.define(goExpr(tmp), spread)
		for i, want := range f.blockSig.Params {
			codes = append(codes, f.coerce(n, expr{x: goCall("rbArgAt", "", goExpr(tmp), intLit(strconv.Itoa(i))), typ: TAny{}}, want))
		}
		args = nil
	} else if len(args) != len(f.blockSig.Params) {
		f.errorf(n, "yield passes %d values but the block takes %d", len(args), len(f.blockSig.Params))
	}
	for i, a := range args {
		want := f.blockSig.Params[i]
		if f.c.round && isAny(want) && i < len(f.blockSig.Pending) && f.blockSig.Pending[i] != "" {
			want = nil
		}
		e := f.genExpr(a, want)
		codes = append(codes, f.coerce(a, e, f.blockSig.Params[i]))
	}
	if f.iterator && f.closures > 0 { // inside a block the method passes on (`@lock.synchronize { yield x }`): it runs during the
		// iteration, so Go's yield may be called, but a consumer's break cannot return through it (decision 226)
		f.openIf(nil, &ast.UnaryExpr{Op: token.NOT, X: goCall("yield", "", codes...)})
		f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("panic", "", &ast.CompositeLit{Type: ast.NewIdent("rbIterBreak"), Elts: []ast.Expr{}})})
		f.closeBlock()
		return expr{x: nil, typ: TVoid{}, stmt: true}
	}
	if f.iterator {
		f.openIf(nil, &ast.UnaryExpr{Op: token.NOT, X: goCall("yield", "", codes...)})
		f.indent++
		f.emitReturn()
		f.indent--
		f.closeBlock()
		return expr{x: nil, typ: TVoid{}, stmt: true}
	}
	if f.blockSig.Self != nil { // an escaped block: its self is rebound by instance_eval, so a lexical call is a compile error (decision 164)
		f.errorf(n, "a block stored from &%s cannot also be called here (yield/blk.call): its self is rebound by instance_eval", f.m.BlockParam)
	}
	return withNode(goCall("blk", "", codes...), f.blockSig.Ret)
}

// blockParam declares a block parameter: a fresh local that Go syntax
// declares, so it is never hoisted.
func (f *fctx) blockParam(name string, typ Type) *local {
	key := f.localKey(name)
	info := f.locals[key]
	if info == nil {
		info = &localInfo{}
		f.locals[key] = info
	}
	if isAny(typ) && f.blockWhy.text != "" {
		f.setAnyOrigin(name, f.blockWhy)
	}
	info.noHoist = true
	f.declBin = f.binParams && isClass(typ, "String")
	v := f.declareLocal(name, typ)
	if f.declBin && f.pass < 2 {
		info.bin = true
	}
	f.declBin = false
	return v
}

// bindBlockRet binds sig's return variables from got, the probed block's type; true when a nil-bound accumulator
// (nilAcc, `reduce(nil)`) took it, so the block's params change too (decision 257).
func (f *fctx) bindBlockRet(n parser.Node, sig *BlockSig, env map[string]Type, got Type, nilAcc string) bool {
	if got == nil || isNil(got) {
		got = TNil{}
		if _, ok := sig.Ret.(TVar); ok {
			got = TAny{} // Go has no nil type
		}
	}
	// the probe typed `[k, v]` without the tuple it is wanted as: a
	// same-typed pair reads as Array[X], which the real pass builds as [X, X]
	if tt, ok := sig.Ret.(TTuple); ok {
		if ga, ok := got.(TClass); ok && ga.C.RubyName == "Array" && len(ga.Args) == 1 {
			elems := make([]Type, len(tt.Elems))
			for i := range elems {
				elems[i] = ga.Args[0]
			}
			got = TTuple{Elems: elems}
		}
	}
	if sa, ok := sig.Ret.(TClass); ok && sa.C.RubyName == "Array" && len(sa.Args) == 1 {
		// the other way: a pair where an Array is wanted (`flat_map { |a| [a, [v]] }`, rubocop's SpecialGlobalVars) is an
		// Array of what its elements join to, untyped when they are of different classes (decisions 22, 444)
		if gt, ok := got.(TTuple); ok {
			got = TClass{C: sa.C, Args: []Type{joinOrAny(gt.Elems)}}
		}
	}
	if nilAcc != "" {
		if j, ok := join(TNil{}, got); ok && !isNil(j) {
			env[nilAcc] = j
			return true
		}
	} else if !unify(sig.Ret, got, env) && !f.lenientBlockRet(sig.Ret, got, env) {
		f.errorf(n, "block returns %s, expected %s", got, subst(sig.Ret, env))
	}
	return false
}

func isTuple(t Type) bool { _, ok := t.(TTuple); return ok }

// arrayOfAny is Array[untyped].
func arrayOfAny(c *Compiler) TClass { return TClass{C: c.classes["Array"], Args: []Type{TAny{}}} }

// blankRepeated leaves one binding of a name Ruby lets a block list repeat (`|_a, _a|`, `_` names only; Go rejects
// the same name twice) and blanks the others, as MRI binds it: the plain parameters bind first, the destructuring
// tuples after, so the last tuple occurrence wins, else the first plain one (`|_a, *_a|` is the first argument).
func blankRepeated(names blockParams) {
	type slot struct {
		p   *blockParam
		sub bool
	}
	slots := map[string][]slot{}
	for i := range names {
		for j := range names[i].Sub {
			slots[names[i].Sub[j].Name] = append(slots[names[i].Sub[j].Name], slot{&names[i].Sub[j], true})
		}
		if names[i].Sub == nil && names[i].Name != "" {
			slots[names[i].Name] = append(slots[names[i].Name], slot{&names[i], false})
		}
	}
	for name, ss := range slots {
		if len(ss) < 2 || name == "_" {
			continue
		}
		win := 0
		for k, s := range ss {
			if s.sub {
				win = k
			}
		}
		for k, s := range ss {
			if k != win {
				s.p.Name = "_"
				if s.p.Rest {
					s.p.Name = "" // an anonymous rest
				}
			}
		}
	}
}

// amperBlock: block stands for a `&x` argument. A node made from another file's text has no place in this one.
func (f *fctx) amperBlock(block parser.Node) bool {
	at := block.GetLocation().StartOffset
	return at < len(f.f.Src) && f.f.Src[at] == '&'
}
