package compiler

import (
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// strCheckPlace is a place of the alias class as RUGAROO_STRBUF_CHECK reports it (decision NNN, §5).
type strCheckPlace struct {
	kind  sfKind
	name  string
	at    string
	why   string
	key   strKey // a fresh site's node, a parameter's or return's def
	param int
	owner string // an ivar's
}

// strCheckState is what the emitting pass records for the check mode.
type strCheckState struct {
	wrapped  map[strKey]bool // fresh sites built as *StrBuf
	cuts     map[string]int  // snapshots taken, by the function that took them
	disagree []string        // appends to a place in the class that did not compile to the *StrBuf's own methods
}

// strCheckOn: RUGAROO_STRBUF_CHECK is set and this pass emits the program's Go.
func (f *fctx) strCheckOn() bool {
	return f.c.env.StrbufCheck != "" && f.c.strMut != nil && f.pass == 2 && f.c.strCheck != nil
}

// strCheckCut counts a snapshot by the function that took it.
func (f *fctx) strCheckCut() {
	if !f.strCheckOn() {
		return
	}
	pc, _, _, _ := runtime.Caller(2)
	name := "?"
	if fn := runtime.FuncForPC(pc); fn != nil {
		name = fn.Name()[strings.LastIndex(fn.Name(), ".")+1:]
	}
	f.c.strCheck.cuts[name]++
}

// strCheckAppend flags an append on n that compiled to decision 382's or 405's buffer although the analysis put n in the class.
func (f *fctx) strCheckAppend(n parser.Node, how string) {
	if !f.strCheckOn() || !f.c.strMut.nodes[strKeyOf(f.f, n)] {
		return
	}
	f.c.strCheck.disagree = append(f.c.strCheck.disagree, fmt.Sprintf("DISAGREE %s:%d: `%s` is in the class, and its append compiled to %s", f.f.Name, f.f.line(n.GetLocation().StartOffset), f.f.text(n.GetLocation()), how))
}

// strNoteAll is RUGAROO_STRBUF_ALL: every receiver user code appends to as a plain String seeds the next compile (§5).
func (f *fctx) strNoteAll(n parser.Node) {
	if !f.c.env.StrbufAll || f.c.strSeen == nil || f.f.isPrelude() || f.c.gemFile(f.f) {
		return
	}
	*f.c.strSeen = append(*f.c.strSeen, strKeyOf(f.f, n))
}

// strCheckReport writes the check mode's report: each place of the class with whether the Go agrees, each cut by kind.
func (c *Compiler) strCheckReport() {
	if c.env.StrbufCheck == "" || c.strMut == nil || c.strCheck == nil || c.strDoomed != nil {
		return
	}
	methods := map[strKey]*Method{}
	add := func(m *Method) {
		if m.Node != nil && m.File != nil {
			methods[strKeyOf(m.File, m.Node)] = m
		}
	}
	for _, k := range c.classList {
		for _, m := range k.MethodList {
			add(m)
		}
	}
	for _, m := range c.topDefList {
		add(m)
	}
	var b strings.Builder
	bad := 0
	for _, p := range c.strMut.places {
		verdict := "-" // a local or an element: typed forward, checked by its appends below
		switch p.kind {
		case sfFresh:
			verdict = agreeWord(c.strCheck.wrapped[p.key])
		case sfLocal:
			if m := methods[p.key]; m != nil && p.param >= 0 && p.param < len(m.Params) {
				verdict = agreeWord(isStrBuf(stripOpt(m.Params[p.param].Type)))
			}
		case sfRet:
			if m := methods[p.key]; m != nil && m.Ret != nil && mayHoldStr(m.Ret) {
				verdict = agreeWord(holdsStrBuf(m.Ret))
			}
		case sfIvar:
			verdict = c.strCheckIvar(p.owner, p.name)
		case sfElem, sfAnon, sfOpaque:
		}
		if verdict == "DISAGREE" {
			bad++
		}
		fmt.Fprintf(&b, "place %s %s %s why=%s %s\n", sfKindName(p.kind), p.name, p.at, p.why, verdict)
	}
	for _, name := range slices.Sorted(maps.Keys(c.strCheck.cuts)) {
		fmt.Fprintf(&b, "cut %s %d\n", name, c.strCheck.cuts[name])
	}
	for _, d := range c.strCheck.disagree {
		b.WriteString(d + "\n")
	}
	fmt.Fprintf(&b, "strbuf check: %d places, %d DISAGREE\n", len(c.strMut.places), bad+len(c.strCheck.disagree))
	if c.env.StrbufCheck == "1" {
		fmt.Fprint(os.Stderr, b.String())
		return
	}
	_ = os.WriteFile(c.env.StrbufCheck, []byte(b.String()), 0o600)
}

func (c *Compiler) strCheckIvar(owner, name string) string {
	if owner == "" {
		return "-"
	}
	for _, k := range c.classList {
		if sfLastSeg(k.RubyName) != owner {
			continue
		}
		if iv := k.Ivars[name]; iv != nil && iv.Type != nil {
			return agreeWord(holdsStrBuf(iv.Type))
		}
	}
	return "-"
}

func agreeWord(ok bool) string {
	if ok {
		return "agree"
	}
	return "DISAGREE"
}

func sfKindName(k sfKind) string {
	switch k {
	case sfLocal:
		return "local"
	case sfRet:
		return "return"
	case sfElem:
		return "element"
	case sfAnon:
		return "value"
	case sfFresh:
		return "fresh"
	case sfOpaque:
		return "opaque"
	case sfIvar:
		return "ivar"
	}
	return "?"
}
