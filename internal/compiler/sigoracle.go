package compiler

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// RUGAROO_SIG_ORACLE=1 (debug only, with RUGAROO_UNTYPED_REPORT) compiles the program's gems without any signature and
// appends to the report what each signature says beside what inference found, with the dynamic calls each one is behind:
// which rule is missing, and what the answer is. Any other value is the sig/gems folders to keep applied (`rackup,roda`),
// for a program that does not compile without them. A signature is a claim, not the truth: read the gem before believing it.

// loadGemSigSources reads every signature written for a gem: ours, the bundled collection's and each gem's own.
func (c *Compiler) loadGemSigSources(sources []Source, seen map[string]bool, shipped func()) {
	all := func(string) bool { return true }
	if c.env.SigOracle == "" {
		c.loadGemSigs(all)
		c.loadBundledCollection(c.loadRBSCollections(sources, seen))
		shipped()
		return
	}
	kept := strings.Split(c.env.SigOracle, ",")
	c.loadGemSigs(func(gem string) bool { return slices.Contains(kept, gem) })
	own := c.sigs
	c.sigs = map[string]*rbs.ClassDecl{}
	c.loadGemSigs(all)
	c.loadBundledCollection(c.loadRBSCollections(sources, seen))
	shipped()
	c.oracle, c.sigs = c.sigs, own
	if path := os.Getenv("RUGAROO_SIG_ORACLE_TELL"); path != "" {
		c.tellOracle(path)
	}
}

// tellOracle applies the signatures of the `Class#method` and `Class@ivar` names path lists, one a line: what the program
// gains when inference finds those, so what a rule that does is worth.
func (c *Compiler) tellOracle(path string) {
	data, err := os.ReadFile(path) //nolint:gosec // the developer's own path
	if err != nil {
		c.errorf(nil, nil, "%v", err)
	}
	told := map[string]bool{}
	for l := range strings.Lines(string(data)) {
		told[strings.TrimSpace(l)] = true
	}
	for name, d := range c.oracle {
		part := &rbs.ClassDecl{Name: d.Name, IsModule: d.IsModule, Line: d.Line}
		for _, m := range d.Methods {
			if told[name+"#"+m.Name] {
				part.Methods = append(part.Methods, m)
			}
		}
		for _, a := range d.Attrs {
			if told[name+"@"+a.Name] {
				part.Attrs = append(part.Attrs, a)
			}
		}
		for _, k := range d.Ivars {
			if told[name+k.Name] {
				part.Ivars = append(part.Ivars, k)
			}
		}
		if len(part.Methods)+len(part.Attrs)+len(part.Ivars) > 0 {
			c.addSig(part)
		}
	}
}

type oracleRow struct {
	verdict, kind, name, sig, found, pos, why string
	sites                                     int
}

// sigOracle is the report's section: one tab-separated line per slot a signature types.
func (c *Compiler) sigOracle() string {
	if c.env.SigOracle == "" {
		return ""
	}
	sites := map[string]int{}
	for _, w := range c.Warnings {
		if o, ok := c.dynSites[w]; ok && strings.HasPrefix(w, dynSiteMark) {
			sites[o.root.name]++
			if o.via != "" && o.via != o.root.name {
				sites[o.via]++
			}
		}
	}
	own := c.sigs
	c.sigs = c.oracle
	defer func() { c.sigs = own }()
	var rows []oracleRow
	add := func(kind, name string, sig rbs.Type, found Type, pos srcPos, why string) {
		if sig == nil || found == nil {
			return
		}
		rows = append(rows, oracleRow{oracleVerdict(sig, found), kind, name, sig.String(), typeString(found), pos.String(), why, sites[name]})
	}
	for _, cls := range c.classList {
		for _, m := range cls.Methods {
			if m.Node == nil || !c.gemFile(m.File) || m.Owner != cls {
				continue
			}
			c.oracleMethod(m, c.sigMethod(cls, m.Name), add)
		}
		if cls.metaOf != nil || cls.File == nil || !c.gemFile(cls.File) {
			continue
		}
		for _, iv := range cls.Ivars {
			root := untypedRoot{kind: "ivar", iv: iv}
			name := cls.RubyName + iv.Name
			if a := c.sigAttr(cls, strings.TrimPrefix(iv.Name, "@")); a != nil {
				add("ivar", name, a.Type, iv.Type, srcPos{cls.File, cls.Line}, c.rootReason(root))
			} else if d := c.sigs[cls.RubyName]; d != nil {
				for _, k := range d.Ivars {
					if k.Name == iv.Name {
						add("ivar", name, k.Type, iv.Type, srcPos{cls.File, cls.Line}, c.rootReason(root))
					}
				}
			}
		}
	}
	slices.SortFunc(rows, func(a, b oracleRow) int {
		return cmp.Or(cmp.Compare(a.verdict, b.verdict), cmp.Compare(b.sites, a.sites), cmp.Compare(a.name, b.name))
	})
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "oracle\t%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", r.verdict, r.sites, r.kind, r.name, r.sig, r.found, r.pos, strings.Join(strings.Fields(r.why), " "))
	}
	return b.String()
}

// oracleMethod adds each parameter and the return of m that md types alike in every overload.
func (c *Compiler) oracleMethod(m *Method, md *rbs.MethodDecl, add func(kind, name string, sig rbs.Type, found Type, pos srcPos, why string)) {
	if md == nil || len(md.Overloads) == 0 {
		return
	}
	mt := md.Overloads[0]
	if len(md.Overloads) > 1 {
		mt = mergeArms(md)
	}
	if mt == nil {
		return
	}
	label := methodLabel(m)
	add("return", label, mt.Return, m.Ret, m.srcPos, c.rootReason(untypedRoot{kind: "return", m: m}))
	var positional []rbs.Param
	named := map[string]rbs.Type{}
	for _, p := range mt.Params {
		if p.Kind == rbs.ParamPositional {
			positional = append(positional, p)
		} else {
			named[fmt.Sprint(p.Kind)+p.Name] = p.Type
		}
	}
	i := 0
	for _, p := range m.Params {
		var sig rbs.Type
		switch {
		case p.Rest || p.KwRest:
			continue
		case p.Keyword:
			sig = named[fmt.Sprint(rbs.ParamKeyword)+p.Name]
		case i < len(positional):
			sig = positional[i].Type
			i++
		}
		root := untypedRoot{kind: "param", key: p.Pending, note: "no key: not typed from use"}
		add("param", label+"("+p.Name+")", sig, p.Type, m.srcPos, c.rootReason(root))
	}
}

// oracleVerdict compares by the types' text: `miss` where inference has untyped and the signature a type, `part` where
// untyped is inside a container, `sig-untyped` where only the signature is, `same`, and `differ`.
func oracleVerdict(sig rbs.Type, found Type) string {
	s, f := oracleText(sig.String()), oracleText(typeString(found))
	switch {
	case s == "void" || s == "bot":
		return "sig-void"
	case strings.Contains(s, "untyped"):
		if strings.Contains(f, "untyped") {
			return "both-untyped"
		}
		return "sig-untyped"
	case f == "untyped" || f == "untyped?":
		return "miss"
	case strings.Contains(f, "untyped"):
		return "part"
	case s == f:
		return "same"
	}
	return "differ"
}

func oracleText(s string) string { return strings.ReplaceAll(s, "::", "") }
