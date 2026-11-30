package compiler

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// strGemSeamOff is the measuring switch of decision NNN §11: the named gems' methods take mutable Strings as user code does; never set in a build.
var strGemSeamOff = os.Getenv("RUGAROO_STRBUF_GEM_SEAM") == "off" || strGemSeamWalk

// strGemSeamWalk lifts the seam only where the walk does not prove a reader: a proven reader still takes a snapshot.
var strGemSeamWalk = os.Getenv("RUGAROO_STRBUF_GEM_SEAM") == "walk"

var strOpenGemPath = func() *regexp.Regexp {
	if p := os.Getenv("RUGAROO_STRBUF_GEM_MATCH"); p != "" {
		return regexp.MustCompile(p)
	}
	return regexp.MustCompile(`/(kramdown|liquid)-[0-9][^/]*/`)
}()

// strOpenGem: f belongs to a gem whose seam the switch lifted.
func (c *Compiler) strOpenGem(f *File) bool {
	if !strGemSeamOff || f == nil || !c.gemFile(f) {
		return false
	}
	if f.strOpen == 0 {
		f.strOpen = 1
		if strOpenGemPath.MatchString(f.path) {
			f.strOpen = 2
		}
	}
	return f.strOpen == 2
}

// strLib: f's methods are behind the seam, where a mutable String enters only as a snapshot.
func (c *Compiler) strLib(f *File) bool {
	return f.isPrelude() || c.gemFile(f) && !c.strOpenGem(f)
}

// strGemNote appends one line to RUGAROO_STRBUF_GEM_REPORT.
func (c *Compiler) strGemNote(format string, args ...any) { strGemNote(format, args...) }

func strGemNote(format string, args ...any) {
	path := os.Getenv("RUGAROO_STRBUF_GEM_REPORT")
	if path == "" {
		return
	}
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the developer's own path, as RUGAROO_STRBUF_REPORT
	if err != nil {
		return
	}
	defer fh.Close() //nolint:errcheck // a measuring aid
	_, _ = fmt.Fprintf(fh, format+"\n", args...)
}

func (c *Compiler) strWhere(f *File, n parser.Node) string {
	origin := "user"
	if c.gemFile(f) {
		origin = "gem"
	}
	return fmt.Sprintf("%s\t%s:%d", origin, f.Name, f.line(n.GetLocation().StartOffset))
}

// strParamNode is the syntax of m's parameter p, the place the alias analysis keys it by.
func strParamNode(m *Method, p Param) parser.Node {
	if m == nil || m.Node == nil || m.Node.Parameters == nil || p.Rest || p.KwRest || p.Post {
		return nil
	}
	ps := m.Node.Parameters
	for _, list := range [][]parser.Node{ps.Requireds, ps.Optionals, ps.Keywords} {
		for _, x := range list {
			switch x := x.(type) {
			case *parser.RequiredParameterNode:
				if x.Name == p.Name {
					return x
				}
			case *parser.OptionalParameterNode:
				if x.Name == p.Name {
					return x
				}
			case *parser.RequiredKeywordParameterNode:
				if x.Name == p.Name+":" || x.Name == p.Name {
					return x
				}
			case *parser.OptionalKeywordParameterNode:
				if x.Name == p.Name+":" || x.Name == p.Name {
					return x
				}
			}
		}
	}
	return nil
}

// strSeedErr asks for another compile with the place at (file, n) mutable; it returns only in a collecting compile.
func (f *fctx) strSeedErr(file *File, seedNode, at parser.Node, format string, args ...any) {
	ce := catchCompileError(func() { f.errorf(at, format, args...) })
	ce.proof = true
	ce.seed = strKeyOf(file, seedNode)
	f.c.strGemNote("seed\t%s\t%s", f.c.strWhere(f.f, at), fmt.Sprintf(format, args...))
	if g := f.c.strGem; g != nil && !slices.Contains(g.seeds, ce.seed) {
		g.seeds = append(g.seeds, ce.seed)
	}
	if f.c.strCollect != nil {
		*f.c.strCollect = append(*f.c.strCollect, ce.seed)
		return
	}
	panic(*ce)
}

// strGemArg: with the seam lifted, a flavor mismatch at an argument into or out of an open gem makes the other side mutable too, as between two user methods.
func (f *fctx) strGemArg(m *Method, p Param, an parser.Node, a expr, written bool) expr {
	if f.pass != 2 || m == nil || m.File == nil || m.Node == nil || m.File.isPrelude() || !f.strOn() || !f.c.strOpenGem(m.File) && !f.c.strOpenGem(f.f) {
		return a
	}
	if f.c.strLib(m.File) || an == nil {
		return a
	}
	owner := ""
	if m.Owner != nil {
		owner = m.Owner.RubyName + "#"
	}
	pt := stripOpt(p.Type)
	switch {
	case isStrBuf(stripOpt(a.typ)) && !isStrBuf(pt) && !mentionsVar(p.Type):
		pn := strParamNode(m, p)
		if pn == nil {
			return a
		}
		if ok, _ := f.strArgRule(m, p); strGemSeamWalk && ok {
			return a
		}
		f.strSeedErr(m.File, pn, an, "mutable String into %s%s's parameter %s (%v), at %s:%d", owner, m.Name, p.Name, p.Type, m.File.Name, m.File.line(m.Node.GetLocation().StartOffset))
		return f.strSnap(a)
	case isStrBuf(pt) && isClass(stripOpt(a.typ), "String"):
		if _, isExpr := an.(*exprNode); isExpr || !written {
			return a
		}
		f.strSeedErr(f.f, an, an, "plain String `%s` into %s%s's mutable parameter %s", firstLine(f.f.text(an.GetLocation())), owner, m.Name, p.Name)
		return expr{code: "rbStrBufView(" + a.code + ")", typ: TStrBuf{}}
	}
	return a
}

// strGemState is what one seam-off compile found: places to make mutable next, and refusals a gem's lenient paths swallowed.
type strGemState struct {
	seeds   []strKey
	refused []string
}

// strGemRefuse records a mutable-String refusal raised in an open gem: there a method that does not compile is stubbed to raise (decision 205), which would hide it.
func (f *fctx) strGemRefuse(n parser.Node, msg string) {
	g := f.c.strGem
	if g == nil || f.pass != 2 || f.f == nil || !f.c.strOpenGem(f.f) {
		return
	}
	in := ""
	if f.m != nil {
		in = f.m.String()
	}
	f.c.strGemRefuseAt(fmt.Sprintf("%s:%d", f.f.Name, f.f.line(n.GetLocation().StartOffset)), in, msg)
}

func (c *Compiler) strGemRefuseAt(at, in, msg string) {
	row := fmt.Sprintf("%s: %s (in %s)", at, msg, in)
	if g := c.strGem; g != nil && !slices.Contains(g.refused, row) {
		g.refused = append(g.refused, row)
		c.strGemNote("refused\tgem\t%s\t%s\t%s", at, in, msg)
	}
}

// strGemSynthNew refuses a class object's `new` whose initialize took a mutable parameter: a dynamic call there passes a plain String (decision NNN, code D).
func (c *Compiler) strGemSynthNew(m *Method, cls *Class, body string) string {
	init := cls.lookup("initialize")
	if init == nil || init.M == nil {
		return body
	}
	for i, p := range init.M.Params {
		if i < len(m.Params) && isStrBuf(stripOpt(p.Type)) && !isStrBuf(stripOpt(m.Params[i].Type)) {
			at := cls.RubyName
			if init.M.File != nil && init.M.Node != nil {
				at = fmt.Sprintf("%s:%d", init.M.File.Name, init.M.File.line(init.M.Node.GetLocation().StartOffset))
			}
			c.strGemRefuseAt(at, cls.RubyName+".new", "initialize's parameter "+p.Name+" is mutable and the class object's new is callable dynamically (code D)")
			return `panic("rugaroo: mutable String parameter behind a class object's new")`
		}
	}
	return body
}

// strGemRetry decides what follows a seam-off compile: again with the places it asked for, or the first refusal a lenient path hid.
func (o *options) strGemRetry(err error, retries int) (bool, error) {
	g := o.strGem
	if g == nil {
		return false, nil
	}
	strGemNote("attempt-end\t%d\tseeds=%d\trefused=%d\terr=%v", retries, len(g.seeds), len(g.refused), err != nil)
	added := false
	for _, k := range g.seeds {
		if !slices.Contains(o.strSeeds, k) {
			o.strSeeds = append(o.strSeeds, k)
			added = true
		}
	}
	if added && retries < 60 {
		o.strReset()
		return true, nil
	}
	if err == nil && len(g.refused) > 0 {
		return false, errors.New(g.refused[0] + fmt.Sprintf(" [%d refusals in gem code]", len(g.refused))) //nolint:err113 // a measuring switch's report
	}
	return false, nil
}

// strGemPoison: an open gem's method is about to be stubbed for a mutable-String refusal, in whatever pass raised it.
func (f *fctx) strGemPoison(err *compileError) {
	if f.c.strGem == nil || !err.proof || f.c.strMut == nil || !f.c.strOpenGem(f.f) || !f.c.ivarsDiscovered {
		return
	}
	at := err.pos.File
	if at == nil {
		at = f.f
	}
	f.c.strGemRefuseAt(fmt.Sprintf("%s:%d", at.Name, err.pos.Line), f.m.String(), err.msg)
}
