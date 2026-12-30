package compiler

import (
	"fmt"
	"go/ast"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// codegenCheck is RUGAROO_CODEGEN_CHECK=1: where codegen's types and the graph's disagree at a run-time cost.
type codegenCheck struct {
	sites    map[string]codegenSite
	calls    map[string]codegenSite // "agree call" lines: a call whose type codegen and the graph give differently
	vals     map[parser.Node]Type   // the final pass's type of each expression, to tell a call's own rule from a receiver that already differed
	same     int                    // calls both type the same
	unwalked int                    // calls the graph has no value for: a synthesized node, or a flow it did not follow
}

type codegenSite struct {
	kind, line string
	m          *Method
	fn         string // the Go function the site is in, to drop sites the pruner removed
}

func argSite(p Param) string {
	if p.Pending != "" {
		return "arg " + string(p.Pending)
	}
	return "argsig " + p.Name
}

// argLabel keeps the outer call's label: coerceArg clears Pending before it coerces.
func (f *fctx) argLabel(p Param) string {
	if p.Pending == "" && strings.HasPrefix(f.convSite, "arg ") {
		return f.convSite
	}
	return argSite(p)
}

func (f *fctx) coerceSite(site string, n parser.Node, e expr, to Type) ast.Expr {
	return f.coerceSiteX(site, n, e, to)
}

// coerceSiteX is coerceSite as a node.
func (f *fctx) coerceSiteX(site string, n parser.Node, e expr, to Type) ast.Expr {
	if f.c.codegen == nil {
		return f.coerceX(n, e, to)
	}
	saved := f.convSite
	f.convSite = site
	defer func() { f.convSite = saved }()
	return f.coerceX(n, e, to)
}

// noteCodegen: only the final pass's code is the program.
func (f *fctx) noteCodegen(n parser.Node, e expr, to Type, code ast.Expr) {
	c := f.c
	if c.codegen == nil || f.pass != 2 || f.probeDepth > 0 || f.discover || c.round || c.inDryRun || f.f == nil || to == nil || isVoid(to) {
		return
	}
	kind := c.convKind(e, to, code)
	if kind == "" {
		return
	}
	site := f.convSite
	if site == "" {
		site = "other"
	}
	line := 0
	if n != nil {
		line = f.f.shownLine(n.GetLocation().StartOffset)
	}
	in := "main"
	fn := ""
	if f.m != nil {
		in = methodLabel(f.m)
		if f.m.Owner != nil {
			fn = f.m.Owner.Name + "_" + f.m.GoName
		}
	}
	l := fmt.Sprintf("%s:%d\t%s\t%s\t%s -> %s\tin %s", f.f.Name, line, kind, site, typeString(e.typ), typeString(to), in)
	if seen := c.graphSeen(); seen != nil {
		l += f.graphSide(seen, n, site)
	}
	if k, ok := strings.CutPrefix(site, "arg "); ok && kind == "copy" { // decision 526: whether the callee may see the copy's writes go missing
		h := "read"
		m := c.pendingMethod(pendingKey(k))
		switch {
		case deepCopy(e.typ, to):
			h = "deep"
		case m == nil:
			h = "unknown"
		case c.paramHeld(m, strings.TrimLeft(m.paramName(pendingKey(k)), "*&")):
			h = "held"
		}
		l += "\tH=" + h
	}
	c.codegen.sites[l] = codegenSite{kind: kind, line: l, m: f.m, fn: fn}
}

func (c *Compiler) graphSeen() *tgRecord {
	if c.infer == nil {
		return nil
	}
	return c.infer.seen
}

// graphFunc spells out the graph's type of a lambda literal for the comparison. The graph's is a handle (where it was
// written; typegraph.go's lambda): its claim is the parameter types it published under the literal's keys, and it has
// none on the result, so those are compared and the rest is code generation's.
func (c *Compiler) graphFunc(gr, cg Type) Type {
	gf, ok := gr.(TFunc)
	cf, ok2 := cg.(TFunc)
	if !ok || !ok2 || gf.Src == "" || len(gf.Params) > 0 {
		return gr
	}
	out := cf
	out.Params = slices.Clone(cf.Params)
	for i := range out.Params {
		if t, ok := c.infer.types[gf.Src.arg(i)]; ok {
			out.Params[i] = t
		}
	}
	return out
}

// graphSide: the value's origin, the graph's type for it, and the graph's type for the target (a return, an ivar).
func (f *fctx) graphSide(tgSeen *tgRecord, n parser.Node, site string) string {
	ts := func(t Type) string {
		if t == nil {
			return "-"
		}
		return typeString(t)
	}
	for {
		p, ok := n.(*parser.ParenthesesNode)
		if !ok {
			break
		}
		st, ok := p.Body.(*parser.StatementsNode)
		if !ok || len(st.Body) != 1 {
			break
		}
		n = st.Body[0]
	}
	slot := func(k string) string { return ts(tgSeen.slots[k]) }
	origin, ov := fmt.Sprintf("%T", n), "-"
	switch v := n.(type) {
	case *parser.CallNode:
		origin = "call " + v.Name
		if cm := tgSeen.callee[v]; cm != nil {
			origin = "callret " + methodLabel(cm)
			if !cm.inferRet {
				origin = "callsig " + methodLabel(cm)
			}
			ov = slot("r:" + walkKey(cm))
		}
	case *parser.InstanceVariableReadNode:
		origin = "ivar " + v.Name
		if f.m != nil && f.m.Owner != nil {
			ov = slot(ivarSlot(f.m.Owner, v.Name))
		}
	case *parser.LocalVariableReadNode:
		origin = "local " + v.Name
		if f.m != nil {
			ov = slot("l:" + walkKey(f.m) + ":" + v.Name)
		}
	}
	gv := "-"
	if n != nil {
		if t, ok := tgSeen.vals[n]; ok {
			gv = ts(t)
		}
	}
	gt := "-"
	switch {
	case site == "ret" && f.m != nil:
		gt = slot(retSlot(f.m))
	case strings.HasPrefix(site, "ivar ") && f.m != nil && f.m.Owner != nil:
		gt = slot(ivarSlot(f.m.Owner, strings.TrimPrefix(site, "ivar ")))
	}
	rk := "-"
	if site == "ret" && f.m != nil {
		switch {
		case f.closures > 0:
			rk, gt = "blk", "-"
		case f.m.inferRet:
			rk = "inf"
		default:
			rk = "sig"
		}
	}
	return fmt.Sprintf("\tO=%s\tOV=%s\tGV=%s\tGT=%s\tR=%s", origin, ov, gv, gt, rk)
}

// typeAgree prints how codegen's ivar and inferred-return types compare with the graph's slots.
func (c *Compiler) typeAgree(formatted []byte) {
	tgSeen := c.graphSeen()
	if tgSeen == nil || c.codegen == nil {
		return
	}
	funcs := goFuncNames(formatted)
	cmpT := agreeKind
	iv, rt := map[string]int{}, map[string]int{}
	for _, cls := range c.classList {
		for _, name := range slices.Sorted(maps.Keys(cls.Ivars)) {
			v := cls.Ivars[name]
			if v.Type == nil {
				continue
			}
			k := cmpT(v.Type, tgSeen.slots[ivarSlot(cls, name)])
			iv[k]++
			if c.env.CodegenCheck && k != "same" {
				fmt.Fprintf(os.Stderr, "rugaroo: agree ivar %s\t%s%s\tcodegen %s\tgraph %s\n", k, cls.Name, name, typeString(v.Type), typeString(tgSeen.slots[ivarSlot(cls, name)]))
			}
		}
		for _, m := range cls.MethodList {
			if !m.inferRet || m.Ret == nil || m.Node == nil {
				continue
			}
			if !funcs[cls.Name+"_"+m.GoName] {
				continue
			}
			ret := m.Ret
			if m.slotOwn != nil { // Ret is also what its overrides answer; the slot is the body's (decision 625)
				ret = m.slotOwn
			}
			k := cmpT(ret, tgSeen.slots[retSlot(m)])
			rt[k]++
			if k != "same" {
				fmt.Fprintf(os.Stderr, "rugaroo: agree ret %s\t%s\tcodegen %s\tgraph %s\n", k, methodLabel(m), typeString(ret), typeString(tgSeen.slots[retSlot(m)]))
			}
		}
	}
	fmt.Fprintf(os.Stderr, "rugaroo: agree summary ivars %v\nrugaroo: agree summary rets %v\n", iv, rt)
	calls := map[string]int{"same": c.codegen.same, "graph-unwalked": c.codegen.unwalked}
	var lines []string
	for _, s := range c.codegen.calls {
		if s.m != nil && s.m.poison != "" || s.fn != "" && !funcs[s.fn] {
			continue
		}
		calls[s.kind]++
		lines = append(lines, s.line)
	}
	slices.Sort(lines)
	for _, l := range lines {
		fmt.Fprintln(os.Stderr, "rugaroo: agree call "+l)
	}
	fmt.Fprintf(os.Stderr, "rugaroo: agree summary calls %v\n", calls)
}

// agreeKind is how codegen's type cg and the graph's type gr for one thing compare.
func agreeKind(cg, gr Type) string {
	switch {
	case gr == nil:
		return "graph-none"
	case typeString(cg) == typeString(gr):
		return "same"
	case typeString(stripOpt(cg)) == typeString(stripOpt(gr)):
		return "nil-only"
	case holdsAny(gr) && !holdsAny(cg):
		return "codegen-more-typed"
	case holdsAny(cg) && !holdsAny(gr):
		return "graph-more-typed"
	}
	return "both-typed-differ"
}

// noteCallAgree records a call of the final pass whose value codegen types differently from the settled graph. With
// the receiver typed the same on both sides ("own"), the call's rule is on one side only; with it typed differently
// ("recv") the call inherits a difference from upstream. The graph walks no prelude body, so only user and gem calls count.
func (f *fctx) noteCallAgree(n *parser.CallNode, e expr) {
	c := f.c
	if c.codegen == nil || f.pass != 2 || f.probeDepth > 0 || f.discover || c.round || c.inDryRun || f.f == nil || f.f.isPrelude() || e.typ == nil || isVoid(e.typ) {
		return
	}
	seen := c.graphSeen()
	if seen == nil {
		return
	}
	c.codegen.vals[n] = e.typ
	gr, walked := seen.vals[n]
	if !walked {
		c.codegen.unwalked++
		return
	}
	norm := func(t Type) string { // the graph's `T??` and codegen's mutable `String!` are the same value
		if t == nil {
			return "-"
		}
		return strings.ReplaceAll(strings.ReplaceAll(typeString(t), "??", "?"), "String!", "String")
	}
	gr = c.graphFunc(gr, e.typ)
	kind := agreeKind(e.typ, gr)
	if kind == "same" || norm(e.typ) == norm(gr) {
		c.codegen.same++
		return
	}
	ts := func(t Type) string {
		if t == nil {
			return "-"
		}
		return typeString(t)
	}
	recv, cause := "-", "own"
	if n.Receiver != nil {
		recv = ts(seen.vals[n.Receiver])
		if cr, ok := c.codegen.vals[n.Receiver]; ok && norm(cr) != norm(seen.vals[n.Receiver]) {
			recv += " (codegen " + ts(cr) + ")"
			cause = "recv"
		}
	}
	kind += " " + cause
	in, fn := "main", ""
	if f.m != nil {
		in = methodLabel(f.m)
		if f.m.Owner != nil {
			fn = f.m.Owner.Name + "_" + f.m.GoName
		}
	}
	l := fmt.Sprintf("%s\t%s:%d\t%s\tcodegen %s\tgraph %s\tgraph-recv %s\tin %s", kind, f.f.Name, f.f.shownLine(n.GetLocation().StartOffset), n.Name, ts(e.typ), ts(gr), recv, in)
	c.codegen.calls[l] = codegenSite{kind: kind, line: l, m: f.m, fn: fn}
}

// convKind is the cost class: "" free, "copy" a container rebuilt as another instantiation, "box", "assert", "opt" (into T?), "union", "other".
func (c *Compiler) convKind(e expr, to Type, code ast.Expr) string {
	c.quietTypes = true
	from, want := c.goType(e.typ), c.goType(to)
	c.quietTypes = false
	if sameSrc(code, e.x) || from == want || isVoid(e.typ) {
		return ""
	}
	fc, ok1 := stripOpt(e.typ).(TClass)
	tc, ok2 := stripOpt(to).(TClass)
	sameContainer := ok1 && ok2 && fc.C == tc.C && converts(tc)
	if u, ok := e.typ.(TUnion); ok && ok2 && c.reinstantiates(u, tc) {
		return "copy"
	}
	switch {
	case from != "any" && sameContainer && (strings.Contains(goRender(code), "rbAs[") || strings.Contains(goRender(code), "rbConv") || strings.Contains(goRender(code), "OptOf[")):
		return "copy"
	case want == "any":
		return "box"
	case from == "any":
		return "assert"
	case isOpt(to) && !isOpt(e.typ):
		return "opt"
	case isUnion(to) || isUnion(e.typ):
		return "union"
	}
	return "other"
}

// goFuncNames: the top-level funcs of the pruned Go, once, not a scan of the source per site (240 s on rubocop).
func goFuncNames(src []byte) map[string]bool {
	out := map[string]bool{}
	for _, l := range strings.Split(string(src), "\n") {
		if rest, ok := strings.CutPrefix(l, "func "); ok {
			if i := strings.IndexAny(rest, "(["); i > 0 {
				out[rest[:i]] = true
			}
		}
	}
	return out
}

func newCodegenCheck(env envConfig) *codegenCheck {
	if !env.CodegenCheck {
		return nil
	}
	return &codegenCheck{sites: map[string]codegenSite{}, calls: map[string]codegenSite{}, vals: map[parser.Node]Type{}}
}

// report skips sites in functions the pruner dropped or stubbed: they never run.
func (k *codegenCheck) report(formatted []byte, err error) {
	if k == nil || err != nil {
		return
	}
	funcs := goFuncNames(formatted)
	kept := map[string]map[string]int{}
	var lines []string
	for _, s := range k.sites {
		if s.m != nil && s.m.poison != "" {
			continue
		}
		if s.fn != "" && !funcs[s.fn] {
			continue
		}
		lines = append(lines, s.line)
		site, _, _ := strings.Cut(strings.Split(s.line, "\t")[2], " ")
		if kept[s.kind] == nil {
			kept[s.kind] = map[string]int{}
		}
		kept[s.kind][site]++
	}
	slices.Sort(lines)
	for _, l := range lines {
		fmt.Fprintln(os.Stderr, "rugaroo: codegen check: "+l)
	}
	for _, kind := range slices.Sorted(maps.Keys(kept)) {
		var parts []string
		total := 0
		for _, site := range slices.Sorted(maps.Keys(kept[kind])) {
			parts = append(parts, fmt.Sprintf("%s %d", site, kept[kind][site]))
			total += kept[kind][site]
		}
		fmt.Fprintf(os.Stderr, "rugaroo: codegen check: %s %d (%s)\n", kind, total, strings.Join(parts, ", "))
	}
}

// noteExprType keeps the final pass's type of a receiver that is not itself a call, for noteCallAgree.
func (f *fctx) noteExprType(n parser.Node, e expr) {
	if c := f.c; c.codegen != nil && f.pass == 2 && f.probeDepth == 0 && !f.discover && !c.round && !c.inDryRun {
		c.codegen.vals[n] = e.typ
	}
}
