package compiler

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/danielgatis/go-ruby-prism/parser"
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
	c.codegen.sites[l] = codegenSite{kind: kind, line: l, m: f.m, fn: fn}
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
	src := string(formatted)
	kept := map[string]map[string]int{}
	var lines []string
	for _, s := range k.sites {
		if s.m != nil && s.m.poison != "" {
			continue
		}
		if s.fn != "" && !strings.Contains(src, "func "+s.fn+"(") && !strings.Contains(src, "func "+s.fn+"[") {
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
