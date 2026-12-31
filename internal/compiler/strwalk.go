package compiler

import (
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// strUse is what a Ruby-bodied prelude or gem method does with one parameter (decision 543, §3.2).
type strUse uint8

const (
	strUseRead    strUse = iota // only read: a mutable String may pass its snapshot
	strUseGo                    // a %x{} body: the walk cannot see it
	strUseKeeps                 // stored, returned, appended to or passed on
	strUseUnknown               // a use the walk does not follow: refused like a keeper
)

func (u strUse) String() string {
	return [...]string{"read", "go", "keeps", "unknown"}[u]
}

type strVerdict struct {
	use strUse
	why string
}

// strSelf names the receiver where a parameter name is expected: no Ruby parameter is spelled this way.
const strSelf = "self"

// strWalkReads are calls that compare or test an argument whatever the receiver is, and keep nothing.
var strWalkReads = setOf("==", "!=", "eql?", "===", "=~", "!~", "<=>", "is_a?", "kind_of?", "instance_of?", "respond_to?",
	"include?", "start_with?", "end_with?", "match?", "key?", "has_key?", "member?", "index", "rindex", "count", "<", ">", "<=", ">=", "+", "*", "%")

// strWalkRestReads ask a rest parameter about itself and hand out no element.
var strWalkRestReads = setOf("size", "length", "empty?", "any?", "none?", "join", "inspect")

// strWalkIters run their block before they return and do not keep it, so a read inside one is a read during the call.
var strWalkIters = setOf("each", "each_with_index", "each_with_object", "map", "collect", "select", "filter", "reject", "times", "any?", "all?", "none?",
	"find", "detect", "each_char", "each_line", "each_byte", "each_key", "each_value", "each_pair", "sum", "count", "flat_map", "inject", "reduce", "upto", "downto", "step", "loop", "gsub", "sub", "scan")

type strWalker struct {
	c      *Compiler
	m      *Method
	p      string
	rest   bool // p is *rest or **opts: the argument is an element, so only the container's own reads are reads
	bad    *strVerdict
	reads  int
	yields bool
}

// strParamUse classifies parameter p of m (strSelf for the receiver); a method being classified counts as a reader, the answer its cycle converges to.
func (c *Compiler) strParamUse(m *Method, p string) strVerdict {
	if m == nil || m.Node == nil {
		return strVerdict{strUseUnknown, "no Ruby body"}
	}
	if c.strUses == nil {
		c.strUses = map[*Method]map[string]strVerdict{}
	}
	if v, ok := c.strUses[m][p]; ok {
		return v
	}
	if c.strUses[m] == nil {
		c.strUses[m] = map[string]strVerdict{}
	}
	c.strUses[m][p] = strVerdict{use: strUseRead}
	v := c.strWalk(m, p)
	c.strUses[m][p] = v
	return v
}

// strFamilyUse is the worst answer among m and every method that may run in its place: an override in a subclass, or any method of the name when m's owner is a module.
func (c *Compiler) strFamilyUse(m *Method, idx int) strVerdict {
	worst := c.strParamUse(m, strParamName(m, idx))
	for _, o := range c.strNamed(m.Name) {
		if o == m || o.Owner == nil || m.Owner == nil || worst.use == strUseKeeps {
			continue
		}
		if !m.Owner.IsModule && !o.Owner.IsModule && !o.Owner.isSubclassOf(m.Owner) {
			continue
		}
		name := strParamName(o, idx)
		if name == "" {
			return strVerdict{strUseUnknown, fmt.Sprintf("%s#%s overrides it with other parameters", o.Owner.RubyName, o.Name)}
		}
		if v := c.strParamUse(o, name); v.use > worst.use {
			worst = strVerdict{v.use, fmt.Sprintf("overridden in %s: %s", o.Owner.RubyName, v.why)}
		}
	}
	return worst
}

// strNamed are the program's methods of that name.
func (c *Compiler) strNamed(name string) []*Method {
	if c.strByName == nil {
		c.strByName = map[string][]*Method{}
		for _, o := range c.allMethods() {
			c.strByName[o.Name] = append(c.strByName[o.Name], o)
		}
	}
	return c.strByName[name]
}

// strNameReads: some method has that name, each that does only reads its idx-th parameter, and no gem's or program's
// method_missing may answer it.
func (c *Compiler) strNameReads(name string, idx int) bool {
	missing := func(m *Method) bool { return m.File != nil && !m.File.isPrelude() }
	ms := c.strNamed(name)
	return len(ms) > 0 && !slices.ContainsFunc(c.strNamed("method_missing"), missing) && !slices.ContainsFunc(ms, func(m *Method) bool {
		p := strParamName(m, idx)
		return p == "" || c.strParamUse(m, p).use != strUseRead
	})
}

// strParamName is m's idx-th positional parameter (-1 is self), or "" where it has none or collects several.
func strParamName(m *Method, idx int) string {
	if idx < 0 {
		return strSelf
	}
	pos := 0
	for _, p := range m.Params {
		if p.Keyword || p.KwRest {
			continue
		}
		if p.Rest {
			return ""
		}
		if pos == idx {
			return p.Name
		}
		pos++
	}
	return ""
}

func strParamIndex(m *Method, name string) int {
	pos := 0
	for _, p := range m.Params {
		if p.Keyword || p.KwRest {
			continue
		}
		if p.Name == name {
			if p.Rest {
				return -2
			}
			return pos
		}
		pos++
	}
	return -2
}

func (c *Compiler) strWalk(m *Method, p string) strVerdict {
	body := m.Node.Body
	switch soleStmt(body).(type) {
	case *parser.XStringNode, *parser.InterpolatedXStringNode:
		return strVerdict{strUseGo, "%x{} body"}
	}
	if anyNode(body, func(x parser.Node) bool {
		switch x.(type) {
		case *parser.XStringNode, *parser.InterpolatedXStringNode:
			return true
		}
		return false
	}) {
		return strVerdict{strUseGo, "%x{} inside the body"}
	}
	w := &strWalker{c: c, m: m, p: p}
	for _, mp := range m.Params {
		w.rest = w.rest || mp.Name == p && (mp.Rest || mp.KwRest)
	}
	if ps := m.Node.Parameters; ps != nil {
		for _, o := range ps.Optionals {
			if d, ok := o.(*parser.OptionalParameterNode); ok {
				w.expr(d.Value, true)
			}
		}
		for _, k := range ps.Keywords {
			if d, ok := k.(*parser.OptionalKeywordParameterNode); ok {
				w.expr(d.Value, true)
			}
		}
	}
	w.expr(body, true)
	if w.bad != nil {
		return *w.bad
	}
	if w.yields && w.reads > 0 {
		return strVerdict{strUseUnknown, "the method yields: a read after the block ran would see a stale snapshot"}
	}
	return strVerdict{use: strUseRead}
}

func (w *strWalker) fail(use strUse, n parser.Node, format string, args ...any) {
	if w.bad == nil {
		line := 0
		if n != nil && w.m.File != nil {
			line = w.m.File.line(n.GetLocation().StartOffset)
		}
		w.bad = &strVerdict{use, fmt.Sprintf("line %d: ", line) + fmt.Sprintf(format, args...)}
	}
}

func (w *strWalker) is(n parser.Node) bool {
	switch x := n.(type) {
	case *parser.LocalVariableReadNode:
		return w.p != strSelf && x.Name == w.p
	case *parser.SelfNode:
		return w.p == strSelf
	case *parser.ParenthesesNode:
		if st := soleStmt(x.Body); st != nil {
			return w.is(st)
		}
	case *parser.CallNode: // `p.to_s` of a String is p itself, as gem code spells an untyped parameter it reads
		if (x.Name == "to_s" || x.Name == "to_str" || x.Name == "itself") && x.Receiver != nil && x.Arguments == nil && x.Block == nil && !w.rest {
			return w.is(x.Receiver)
		}
	}
	return false
}

func (w *strWalker) expr(n parser.Node, kept bool) {
	if n == nil || w.bad != nil {
		return
	}
	if w.is(n) {
		w.reads++
		if kept {
			w.fail(strUseKeeps, n, "`%s` is stored, returned or passed on", w.p)
		}
		return
	}
	switch x := n.(type) {
	case *parser.StatementsNode:
		for i, s := range x.Body {
			w.expr(s, kept && i == len(x.Body)-1)
		}
	case *parser.ParenthesesNode:
		w.expr(x.Body, kept)
	case *parser.IfNode:
		w.expr(x.Predicate, false)
		w.expr(x.Statements, kept)
		w.expr(x.Subsequent, kept)
	case *parser.UnlessNode:
		w.expr(x.Predicate, false)
		w.expr(x.Statements, kept)
		if x.ElseClause != nil {
			w.expr(x.ElseClause, kept)
		}
	case *parser.ElseNode:
		w.expr(x.Statements, kept)
	case *parser.AndNode:
		w.expr(x.Left, kept)
		w.expr(x.Right, kept)
	case *parser.OrNode:
		w.expr(x.Left, kept)
		w.expr(x.Right, kept)
	case *parser.InterpolatedStringNode:
		for _, part := range x.Parts {
			if e, ok := part.(*parser.EmbeddedStatementsNode); ok {
				w.expr(e.Statements, false)
			}
		}
	case *parser.LocalVariableWriteNode:
		w.expr(x.Value, true)
	case *parser.YieldNode:
		w.yields = true
		if x.Arguments != nil {
			for _, a := range x.Arguments.Arguments {
				w.expr(a, true)
			}
		}
	case *parser.ForwardingSuperNode:
		w.fail(strUseUnknown, n, "a bare `super` passes every parameter on")
	case *parser.LambdaNode:
		if w.mentions(n) {
			w.fail(strUseUnknown, n, "`%s` is captured by a lambda, which may run after the call", w.p)
		}
	case *parser.DefNode, *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
	case *parser.CallNode:
		w.call(x, kept)
	default:
		for _, ch := range n.CompactChildNodes() {
			w.expr(ch, true)
		}
	}
}

func (w *strWalker) mentions(n parser.Node) bool {
	return anyNode(n, func(x parser.Node) bool {
		if _, cl := x.(*parser.CallNode); cl && w.p == strSelf && x.(*parser.CallNode).Receiver == nil {
			return true
		}
		return w.is(x)
	})
}

func (w *strWalker) call(n *parser.CallNode, kept bool) {
	args := callArgs(n)
	if n.Receiver == nil && w.p != strSelf && w.m.BlockParam != "" && n.Name == "call" {
		w.yields = true
	}
	if r, ok := n.Receiver.(*parser.LocalVariableReadNode); ok && w.m.BlockParam != "" && r.Name == w.m.BlockParam {
		w.yields = true
	}
	switch {
	case n.Receiver != nil && w.is(n.Receiver):
		w.reads++
		w.recvCall(n, len(args))
	case n.Receiver == nil && w.p == strSelf:
		w.reads++
		w.selfCall(n)
	default:
		w.expr(n.Receiver, true) // `(t || s) << x`: what the receiver evaluates to may be the parameter
	}
	for i, a := range args {
		if !w.is(a) {
			if kw, ok := a.(*parser.KeywordHashNode); ok {
				for _, e := range kw.Elements {
					w.expr(e, true)
				}
				continue
			}
			w.expr(a, true)
			continue
		}
		w.reads++
		if kept && n.Receiver == nil && (n.Name == "p" || n.Name == "pp") {
			w.fail(strUseKeeps, n, "`%s(%s)` is the argument itself", n.Name, w.p)
		}
		w.argCall(n, i, len(args))
	}
	switch b := n.Block.(type) {
	case *parser.BlockNode:
		if !w.mentions(b) {
			w.yieldsIn(b)
			return
		}
		if !strWalkIters[n.Name] || !w.runsBlockNow(n.Receiver) {
			w.fail(strUseUnknown, n, "`%s` is read inside the block of %s, which may keep the block", w.p, n.Name)
			return
		}
		w.expr(b.Body, true)
	case *parser.BlockArgumentNode:
		if b.Expression == nil && w.m.BlockParam == "" {
			w.yields = true // an anonymous `&` forwards the caller's block
		}
		w.expr(b.Expression, true)
	}
}

// runsBlockNow: the receiver is the parameter or a literal, so the iterator is a core one, which runs its block before it returns.
func (w *strWalker) runsBlockNow(recv parser.Node) bool {
	switch recv.(type) {
	case *parser.IntegerNode, *parser.RangeNode, *parser.ArrayNode, *parser.StringNode:
		return true
	}
	return recv != nil && w.is(recv)
}

// yieldsIn notes a yield inside a block that does not mention the parameter: the caller's block still runs during the call.
func (w *strWalker) yieldsIn(b parser.Node) {
	if anyNode(b, func(x parser.Node) bool { _, y := x.(*parser.YieldNode); return y }) {
		w.yields = true
	}
}

// recvCall is `p.name(...)`: on a snapshot that is a read unless MRI's method hands back or keeps its receiver.
func (w *strWalker) recvCall(n *parser.CallNode, argc int) {
	name := n.Name
	switch {
	case w.rest && !strWalkRestReads[name] || w.rest && n.Block != nil:
		w.fail(strUseUnknown, n, "`%s.%s` reads an element of the rest parameter, which the walk does not follow", w.p, name)
	case strAppendFamily[name] || strings.HasSuffix(name, "!") && name != "!" || name == "[]=" || name == "setbyte" || name == "insert" || name == "prepend":
		w.fail(strUseKeeps, n, "`%s.%s` changes it", w.p, name)
	case n.Block == nil && strRecvKept[fmt.Sprintf("%s/%d", name, argc)] != "" || strRecvKept[name] != "" || strBufDeny[name] && !strWalkIters[name]:
		w.fail(strUseKeeps, n, "`%s.%s` is or keeps the String itself", w.p, name)
	case n.Block != nil && !strWalkIters[name]:
		w.fail(strUseUnknown, n, "`%s.%s` takes a block", w.p, name)
	case name == "equal?" || name == "object_id" || name == "__id__" || name == "frozen?":
		w.fail(strUseUnknown, n, "`%s.%s` asks for the String's identity, which a snapshot does not have", w.p, name)
	}
}

// selfCall is a call on the implicit receiver while self is classified: the callee's own use of self decides.
func (w *strWalker) selfCall(n *parser.CallNode) {
	callee := w.callee(n.Name)
	if callee == nil {
		w.fail(strUseUnknown, n, "self calls %s, which the walk cannot resolve", n.Name)
		return
	}
	if v := w.c.strFamilyUse(callee, -1); v.use != strUseRead {
		w.fail(v.use, n, "self calls %s: %s", n.Name, v.why)
	}
}

func (w *strWalker) callee(name string) *Method {
	if w.m.Owner != nil {
		if e := w.m.Owner.lookup(name); e != nil {
			return e.M
		}
	}
	if m := w.c.topDefs[name]; m != nil {
		return m
	}
	for _, k := range []string{"Kernel", "Object"} {
		if cls := w.c.classes[k]; cls != nil {
			if e := cls.lookup(name); e != nil {
				return e.M
			}
		}
	}
	return nil
}

// argCall is `recv.name(..., p, ...)`: a read only where the callee is known to read that parameter.
func (w *strWalker) argCall(n *parser.CallNode, i, argc int) {
	if strArgKept[fmt.Sprintf("%s/%d", n.Name, argc)] != "" {
		w.fail(strUseKeeps, n, "%s is or keeps its argument `%s`", n.Name, w.p)
		return
	}
	if n.Receiver != nil {
		if _, self := n.Receiver.(*parser.SelfNode); !self {
			if !strWalkReads[n.Name] {
				w.fail(strUseUnknown, n, "`%s` is passed to %s on a receiver the walk does not type", w.p, n.Name)
			}
			return
		}
	}
	callee := w.callee(n.Name)
	if callee == nil {
		w.fail(strUseUnknown, n, "`%s` is passed to %s, which the walk cannot resolve", w.p, n.Name)
		return
	}
	if callee.Owner == nil || callee.Owner.RubyName == "Kernel" || callee.Owner.RubyName == "Object" {
		if strSnapKernel[n.Name] {
			return
		}
	}
	if slices.ContainsFunc(callArgs(n), isSplat) {
		w.fail(strUseUnknown, n, "`%s` is passed to %s beside a splat", w.p, n.Name)
		return
	}
	if strParamName(callee, i) == "" {
		w.fail(strUseUnknown, n, "`%s` is passed to %s into a rest parameter or past its parameters", w.p, n.Name)
		return
	}
	if v := w.c.strFamilyUse(callee, i); v.use != strUseRead {
		w.fail(v.use, n, "`%s` is passed to %s: %s", w.p, n.Name, v.why)
	}
}

// strReport prints, under RUGAROO_STRBUF_REPORT, what the walk says of every String or untyped parameter of the library methods compiled in (decision 543, §10).
func (c *Compiler) strReport() {
	path := os.Getenv("RUGAROO_STRBUF_REPORT")
	if path == "" {
		return
	}
	var rows []string
	for _, m := range c.allMethods() {
		if m.Node == nil || m.File == nil || !m.File.isPrelude() && !c.gemFile(m.File) {
			continue
		}
		origin, owner := "prelude", ""
		if !m.File.isPrelude() {
			origin = "gem"
		}
		if m.Owner != nil {
			owner = m.Owner.RubyName
		}
		for _, p := range m.Params {
			t := stripOpt(p.Type)
			if p.Type != nil && !isClass(t, "String") && !isAny(t) {
				continue
			}
			v := c.strParamUse(m, p.Name)
			hand := "-"
			if m.File.isPrelude() && strArgHand(m) {
				hand = "hand"
			}
			rows = append(rows, fmt.Sprintf("%s\t%s\t%s\t%s\t%v\t%s\t%s\t%s\t%s", origin, m.File.Name, owner, m.Name, p.Type, p.Name, v.use, v.why, hand))
		}
		if owner == "String" || owner == "Comparable" || owner == "Kernel" || owner == "Object" {
			v := c.strParamUse(m, strSelf)
			rows = append(rows, fmt.Sprintf("%s\t%s\t%s\t%s\tString\t%s\t%s\t%s", origin, m.File.Name, owner, m.Name, strSelf, v.use, v.why))
		}
	}
	sort.Strings(rows)
	rows = append(rows, c.strReached...)
	_ = os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600) //nolint:gosec // the developer's own path, as RUGAROO_TYPEGRAPH_DUMP
}

// strReach notes one library callee a mutable String reached and what the compiler did there, for strReport.
func (f *fctx) strReach(m *Method, p string, did string) {
	if os.Getenv("RUGAROO_STRBUF_REPORT") == "" || m == nil || m.File == nil || f.pass != 2 {
		return
	}
	owner := ""
	if m.Owner != nil {
		owner = m.Owner.RubyName
	}
	v := strVerdict{strUseGo, ""}
	if m.Node != nil {
		v = f.c.strParamUse(m, p)
	}
	row := fmt.Sprintf("reached\t%s\t%s\t%s\t\t%s\t%s\t%s", m.File.Name, owner, m.Name, p, v.use, did)
	if !slices.Contains(f.c.strReached, row) {
		f.c.strReached = append(f.c.strReached, row)
	}
}
