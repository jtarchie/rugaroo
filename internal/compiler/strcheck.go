package compiler

import (
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// strCheckPlace is a place of the alias class as RUGAROO_STRBUF_CHECK reports it (decision 543, §5).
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

// strNoteAll is RUGAROO_STRBUF_ALL (and RUGAROO_STRBUF_LOOSE, decision 619): every receiver user code appends to as a plain String seeds the next compile (§5).
func (f *fctx) strNoteAll(n parser.Node) {
	if !f.c.env.StrbufAll && !f.c.env.StrbufLoose || f.c.strSeen == nil || f.f.isPrelude() || f.c.gemFile(f.f) {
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
		case sfElem, sfAnon, sfOpaque, sfStatic:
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
	c.strCheckWrite(c.strMut.report + b.String())
}

// strCheckWrite writes a check-mode report to stderr (1) or to the file named.
func (c *Compiler) strCheckWrite(text string) {
	if c.env.StrbufCheck == "1" {
		fmt.Fprint(os.Stderr, text)
		return
	}
	_ = os.WriteFile(c.env.StrbufCheck, []byte(text), 0o600)
}

// sfRefusal is a place of the class the check refused, its fail-closed code and the seeds whose Strings reach it.
type sfRefusal struct {
	p     int
	code  string
	seeds []strKey
}

// strRefusalReport is the check mode's summary of the solve, written even when it refuses: the refused places by code
// and by seed, and each alias class (a connected part of the closure) with its size, seeds and refusals.
func (s *strFlow) strRefusalReport(m map[int]bool, refusals []sfRefusal, seeds []strKey) string {
	var b strings.Builder
	class := map[int]int{} // place -> its class, the lowest place id in it
	for _, p := range slices.Sorted(maps.Keys(m)) {
		if _, ok := class[p]; ok {
			continue
		}
		class[p] = p
		for todo := []int{p}; len(todo) > 0; {
			q := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			for _, r := range s.adj[q] {
				if _, ok := class[r]; !ok && m[r] {
					class[r] = p
					todo = append(todo, r)
				}
			}
		}
	}
	size, nseeds, nref := map[int]int{}, map[int]int{}, map[int]int{}
	for _, c := range class {
		size[c]++
	}
	seedClass := map[strKey]int{}
	for _, k := range seeds {
		for _, id := range s.seedAt[k] {
			if c, ok := class[s.find(id)]; ok {
				seedClass[k] = c
				nseeds[c]++
				break
			}
		}
	}
	byCode, bySeed := map[string]int{}, map[strKey]int{}
	for _, r := range refusals {
		byCode[r.code]++
		nref[class[r.p]]++
		for _, k := range r.seeds {
			bySeed[k]++
		}
	}
	fmt.Fprintf(&b, "strbuf solve: %d places in %d classes from %d seeds, %d refused\n", len(m), len(size), len(seeds), len(refusals))
	for _, code := range slices.Sorted(maps.Keys(byCode)) {
		fmt.Fprintf(&b, "refused %s %d\n", code, byCode[code])
	}
	for _, k := range seeds {
		fmt.Fprintf(&b, "seed %s refused=%d class=%d\n", s.seedLabel(k), bySeed[k], seedClass[k])
	}
	cs := slices.SortedFunc(maps.Keys(size), func(a, b int) int {
		if size[a] != size[b] {
			return size[b] - size[a]
		}
		return a - b
	})
	for _, c := range cs {
		fmt.Fprintf(&b, "class %d: %d places, %d seeds, %d refused\n", c, size[c], nseeds[c], nref[c])
	}
	return b.String()
}

// seedLabel is a seed's file:line and source text.
func (s *strFlow) seedLabel(k strKey) string {
	f := s.fileNamed(k.file)
	for t, host := range s.c.erbHosts {
		if host == f && k.off > len(f.Src) && k.off < len(t.Src) && t.Root.Statements != nil && k.off >= t.Root.Statements.Location.StartOffset {
			f = t
		}
	}
	if f == nil {
		return fmt.Sprintf("%s@%d", k.file, k.off)
	}
	t := f.text(parser.Location{StartOffset: k.off, Length: k.len})
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[:i] + "..."
	}
	return fmt.Sprintf("%s:%d `%s`", k.file, f.line(k.off), t)
}

// fileNamed is the program file a strKey names.
func (s *strFlow) fileNamed(name string) *File {
	for _, f := range s.c.userFiles {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func (c *Compiler) strCheckIvar(owner, name string) string {
	if owner == "" {
		return "-"
	}
	if k := c.classes[owner]; k != nil {
		for _, a := range k.ancestors() { // an ivar's field is on the topmost class of the chain that mentions it (declareIvar)
			if iv := a.Ivars[name]; iv != nil && iv.Type != nil {
				return agreeWord(holdsStrBuf(iv.Type))
			}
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
	case sfStatic:
		return "static"
	case sfFresh:
		return "fresh"
	case sfOpaque:
		return "opaque"
	case sfIvar:
		return "ivar"
	}
	return "?"
}
