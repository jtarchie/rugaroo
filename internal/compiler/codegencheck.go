package compiler

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// codegenCheck is RUGAROO_CODEGEN_CHECK=1: where codegen's types and the graph's disagree at a run-time cost.
type codegenCheck struct {
	sites map[string]codegenSite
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

func (f *fctx) coerceSite(site string, n parser.Node, e expr, to Type) string {
	if f.c.codegen == nil {
		return f.coerce(n, e, to)
	}
	saved := f.convSite
	f.convSite = site
	defer func() { f.convSite = saved }()
	return f.coerce(n, e, to)
}

// noteCodegen: only the final pass's code is the program.
func (f *fctx) noteCodegen(n parser.Node, e expr, to Type, code string) {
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
	cmpT := func(cg, gr Type) string {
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
			k := cmpT(m.Ret, tgSeen.slots[retSlot(m)])
			rt[k]++
			if k != "same" {
				fmt.Fprintf(os.Stderr, "rugaroo: agree ret %s\t%s\tcodegen %s\tgraph %s\n", k, methodLabel(m), typeString(m.Ret), typeString(tgSeen.slots[retSlot(m)]))
			}
		}
	}
	fmt.Fprintf(os.Stderr, "rugaroo: agree summary ivars %v\nrugaroo: agree summary rets %v\n", iv, rt)
}

// convKind is the cost class: "" free, "copy" a container rebuilt as another instantiation, "box", "assert", "opt" (into T?), "union", "other".
func (c *Compiler) convKind(e expr, to Type, code string) string {
	c.quietTypes = true
	from, want := c.goType(e.typ), c.goType(to)
	c.quietTypes = false
	if code == e.code || from == want || isVoid(e.typ) {
		return ""
	}
	fc, ok1 := stripOpt(e.typ).(TClass)
	tc, ok2 := stripOpt(to).(TClass)
	sameContainer := ok1 && ok2 && fc.C == tc.C && converts(tc)
	switch {
	case from != "any" && sameContainer && (strings.Contains(code, "rbAs[") || strings.Contains(code, "rbConv")):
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
	return &codegenCheck{sites: map[string]codegenSite{}}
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
