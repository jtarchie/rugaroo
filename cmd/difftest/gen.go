package main

import (
	_ "embed"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
)

//go:embed methods.txt
var methodsText string

//go:embed header.rb
var headerText string

// method is one line's worth of methods.txt for one name: one way to call it.
type method struct {
	name  string
	args  []string
	block string
}

// parseMethods reads methods.txt into the ways to call each area's methods.
func parseMethods(text string) map[string][]method {
	areas := map[string][]method{}
	area := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "# ") || line == "#":
			continue
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && !strings.Contains(line, " "):
			area = strings.Trim(line, "[]")
			continue
		}
		names, forms, _ := strings.Cut(line, " : ")
		for form := range strings.SplitSeq(forms, " | ") {
			args, block, _ := strings.Cut(form, "{")
			var m method
			m.block = strings.TrimSuffix(strings.TrimSpace(block), "}")
			if args = strings.TrimSpace(args); args != "-" && args != "" {
				m.args = strings.Split(args, ", ")
			}
			for name := range strings.FieldsSeq(names) {
				m.name = name
				areas[area] = append(areas[area], m)
			}
		}
	}
	return areas
}

var headerPiece = regexp.MustCompile(`(?m)^# needs: (\w+)\n`)

// header is the shared definitions that text uses.
func header(text string) string {
	names := headerPiece.FindAllStringSubmatch(headerText, -1)
	bodies := headerPiece.Split(headerText, -1)[1:]
	var out strings.Builder
	for i, n := range names {
		use := `(^|[^\w.:"])` + n[1] + `\b`
		if n[1] == strings.ToLower(n[1]) { // a method: u(x)
			use += `\(`
		}
		if regexp.MustCompile(use).MatchString(text) {
			out.WriteString(bodies[i])
		}
	}
	return out.String()
}

// call is a generated case before it is written out: a method on a value, and everything the issue lists around it.
type call struct {
	area  string
	recv  value
	view  string // known, nilable, union, untyped, elems: how rugaroo sees the receiver's type
	state string // fresh, freeze, dup, clone, frozen dup, frozen clone, each
	method
	vals  []value
	loose bool // the arguments are untyped
	block block
	use   string // where the result goes
	typed bool   // the receiver's type is asked at the end too
}

type block struct {
	shape string // |x|, |*a|, &:name, ...
	exit  string // "", next, break, return
	body  string // in terms of X, what the block was given
}

var (
	views  = []string{"known", "known", "known", "nilable", "union", "untyped", "untyped", "elems"}
	states = []string{"fresh", "fresh", "fresh", "fresh", "freeze", "dup", "clone", "frozen dup", "frozen clone", "each"}
	uses   = []string{"keep", "keep", "keep", "ignore", "if", "part", "text", "show", "kind", "last"}
)

func (g gen) call(area string, methods []method) call {
	c := call{area: area, method: pick(g, methods...), view: pick(g, views...), state: pick(g, states...), use: pick(g, uses...), loose: g.chance(20), typed: g.chance(25)}
	var elem, val string
	c.recv, elem, val = g.receiver(area)
	for _, a := range c.args {
		if g.chance(5) {
			a = "any" // a wrong one, most likely
		}
		c.vals = append(c.vals, g.arg(a, c.recv, elem, val))
	}
	if c.method.block != "" {
		c.block = g.block(c.method.block, elem)
		if c.view == "untyped" || c.view == "union" { // a block on either is always a compile error
			c.view = "elems"
		}
	}
	if c.block.exit == "return" {
		c.use = "last"
	}
	if c.state == "each" && (c.use == "last" || c.view == "untyped" || c.view == "union" || !slices.Contains([]string{"arr", "hash", "set"}, c.recv.kind)) {
		c.state = "fresh"
	}
	if c.view == "elems" && c.recv.kind != "arr" && c.recv.kind != "hash" && c.recv.kind != "set" {
		c.view = "known"
	}
	return c
}

// arg makes an argument of the kind methods.txt names. A word it does not know is Ruby.
func (g gen) arg(kind string, recv value, elem, val string) value {
	own := func(i int) (value, bool) { // a part of the receiver itself, so that looking for it succeeds
		if len(recv.parts) == 0 || recv.kind == "own" || g.chance(40) {
			return value{}, false
		}
		p := pick(g, recv.parts...)
		if p.kind == "pair" {
			p = p.parts[i]
		}
		return p, true
	}
	switch kind {
	case "elem", "key":
		if v, ok := own(0); ok {
			return v
		}
		return g.elem(elem)
	case "hval":
		if v, ok := own(1); ok {
			return v
		}
		return g.elem(val)
	case "arr":
		return g.related(g.many("arr", "[", elem, g.IntN(5)), recv)
	case "set":
		return g.related(g.many("set", "Set[", elem, g.IntN(5)), recv)
	case "hash":
		return g.related(g.hash(elem, val, g.IntN(4)), recv)
	case "len":
		return leaf("int", "Integer", pick(g, "0", "1", "2", "3", "7", "-1"))
	case "pos":
		return leaf("int", "Integer", pick(g, "1", "2", "3"))
	case "width":
		return leaf("int", "Integer", pick(g, "0", "4", "9", "14"))
	case "base":
		return leaf("int", "Integer", pick(g, "2", "10", "16", "36", "1"))
	case "pat":
		return g.leaf(pick(g, "re", "str"))
	case "pt":
		return g.elem("Pt")
	case "same":
		if g.chance(30) {
			return recv
		}
		if recv.kind == "Card" {
			return g.elem("Card")
		}
		return g.leaf(pick(g, "int", "str", "float"))
	case "any":
		return g.elem(pick(g, "int", "str", "sym", "float", "nil", "ints", "own"))
	}
	if pools[kind] != nil {
		return g.leaf(kind)
	}
	return leaf("ruby", "untyped", kind)
}

// related is v, or now and then a value with some of the receiver's own parts too, in another order: two unrelated ones
// rarely share enough for an intersection or a comparison to matter.
func (g gen) related(v, recv value) value {
	if len(recv.parts) == 0 || recv.fixed || (recv.kind == "hash") != (v.kind == "hash") || g.chance(50) {
		return v
	}
	parts := slices.Clone(recv.parts)
	g.Shuffle(len(parts), func(i, j int) { parts[i], parts[j] = parts[j], parts[i] })
	v.parts = append(parts[:1+g.IntN(len(parts))], v.parts...)
	return v.retype()
}

var bodies = map[string][]string{
	"map":   {"X", "[X]", "X.inspect", "X == V", "(X unless X == V)", "[X, [1]]"},
	"key":   {"X.inspect", "[X.inspect]", "X.inspect.size.to_s + X.inspect"}, // no ties: Ruby's sort is not stable, so their order is nobody's promise
	"pred":  {"X == V", "X != V", "X.inspect > \"2\"", "true", "false", "nil", "X"},
	"each":  {"puts X.inspect"},
	"cmp":   {"a.inspect <=> b.inspect", "b.inspect <=> a.inspect", "a <=> b", "b <=> a"},
	"acc":   {"[a, b]", "a.inspect + b.inspect", "b"},
	"merge": {"[a, b, c]", "b", "c"},
	"pair":  {"[X.inspect, 1]", "[1, X]", "X"},
	"idx":   {"X.to_s", "X"},
	"num":   {"1", "1.5", "X.inspect.size"},
	"memo":  {"b << a", "b << a.inspect"},
}

// block makes a block of the kind methods.txt names. X in its body stands for all it was given.
func (g gen) block(kind, elem string) block {
	base := strings.TrimSuffix(kind, "2")
	b := block{shape: "|x|"}
	b.body = strings.ReplaceAll(pick(g, bodies[base]...), "V", g.elem(elem).String())
	switch {
	case base == "cmp" || base == "acc" || base == "memo":
		b.shape = "|a, b|"
	case base == "merge":
		b.shape = "|a, b, c|"
	case kind != base:
		b.shape = pick(g, "|x, i|", "|(a, b), i|", "|x|", "|*x|", "_1, _2", "_1", "it", "|a, *x|")
	default:
		b.shape = pick(g, "|x|", "|x|", "|x|", "|a, b|", "|*x|", "|a, *x|", "|(a, b)|", "_1", "it", "&:inspect", "&method", "lambda")
	}
	if g.chance(12) && b.shape[0] != '&' {
		b.exit = pick(g, "next", "break", "return")
	}
	return b
}

var param = regexp.MustCompile(`\w+`)

// write is the block as Ruby: what goes before the call, in a top-level method, inside the parentheses, and after them.
func (b block) write() (decl, before, arg, after string) {
	if b.shape == "" {
		return "", "", "", ""
	}
	names := param.FindAllString(b.shape, -1)
	x := strings.Join(names, ", ")
	if len(names) > 1 {
		x = "[" + x + "]"
	}
	params := b.shape + " "
	switch {
	case b.shape == "&:inspect":
		return "", "", "&:inspect", ""
	case b.shape == "&method":
		return "#: (untyped) -> untyped\ndef block_ID(x) = " + inBody(b.body, "x") + "\n", "", "&method(:block_ID)", ""
	case b.shape == "lambda":
		return "", "f = ->(x) { " + inBody(b.body, "x") + " }\n", "&f", ""
	case b.shape[0] != '|':
		params = ""
	}
	body := inBody(b.body, x)
	switch b.exit {
	case "next":
		body = "next if " + x + ".inspect.size > 2; " + body
	case "break":
		body = "break if " + x + ".inspect.size > 2; " + body
	case "return":
		body = "return 9 if " + x + ".inspect.size > 2; " + body
	}
	return "", "", "", " { " + params + body + " }"
}

func inBody(body, x string) string { return regexp.MustCompile(`\bX\b`).ReplaceAllString(body, x) }

// expr is the call itself, on r.
func (c call) expr(blockArg, after string) string {
	args := make([]string, 0, len(c.vals)+1)
	for _, v := range c.vals {
		s := v.String()
		if c.loose && v.kind != "ruby" {
			s = "u(" + s + ")"
		}
		args = append(args, s)
	}
	if blockArg != "" {
		args = append(args, blockArg)
	}
	list := strings.Join(args, ", ")
	op := !regexp.MustCompile(`^[\w.]+[?!]?$`).MatchString(c.name)
	switch {
	case c.name == "[]":
		return "r[" + list + "]"
	case c.name == "[]=":
		return "(r[" + strings.Join(args[:len(args)-1], ", ") + "] = " + args[len(args)-1] + ")"
	case strings.HasSuffix(c.name, "=") && regexp.MustCompile(`^[a-z_]+=$`).MatchString(c.name):
		return "(r." + strings.TrimSuffix(c.name, "=") + " = " + list + ")"
	case op && len(args) == 0:
		return "(" + strings.TrimSuffix(c.name, "@") + "r)"
	case op:
		return "(r " + c.name + " " + list + ")"
	case list != "":
		list = "(" + list + ")"
	}
	return "r." + c.name + list + after
}

// Case writes the call out.
func (c call) Case() Case {
	decl, before, blockArg, after := c.block.write()
	recv := c.recv.String()
	if t := c.sigType(); t != "" {
		decl += "#: () -> " + t + "\ndef value_ID = " + recv + "\n"
		recv = "value_ID"
	} else if len(c.recv.parts) == 0 && (c.recv.kind == "arr" || c.recv.kind == "hash" || c.recv.kind == "set") {
		recv += " #: " + c.recv.typ
	}
	set := func(name, more string) string {
		v, note, _ := strings.Cut(recv, " #:")
		if note != "" {
			note = " #:" + note
		}
		if more != "" && note != "" {
			return name + " = " + v + note + "\n" + name + more + "\n"
		}
		return name + " = " + v + more + note + "\n"
	}
	var body strings.Builder
	end := "p r\n"
	if c.typed {
		end += "puts kind(r)\n"
	}
	switch c.state {
	case "freeze":
		body.WriteString(set("r", ".freeze"))
	case "dup", "clone":
		body.WriteString(set("o", "") + "r = o." + c.state + "\n")
		end += "p o\n"
	case "frozen dup", "frozen clone":
		body.WriteString(set("o", ".freeze") + "r = o." + strings.TrimPrefix(c.state, "frozen ") + "\n")
		end += "p r.frozen?\n"
	default:
		body.WriteString(set("r", ""))
	}
	body.WriteString(before)
	if c.name == "" {
		return Case{Key: c.key(), Decl: strings.TrimSpace(decl), Body: body.String() + end, smaller: c.smallerCases}
	}
	used, more := c.used(before, c.expr(blockArg, after))
	if slices.ContainsFunc(c.vals, func(v value) bool { return v.kind == "re" }) {
		used += "p $~\n"
	}
	if c.state == "each" {
		used = "n = 0\nr.each do |_|\n  break if (n += 1) > 3\n  " + strings.ReplaceAll(strings.TrimSpace(used), "\n", "\n  ") + "\nend\n"
	}
	return Case{Key: c.key(), Decl: strings.TrimSpace(decl + more), Body: body.String() + used + end, smaller: c.smallerCases}
}

// sigType is the type rugaroo is told the receiver has, or "" for a plain literal.
func (c call) sigType() string {
	switch c.view {
	case "nilable":
		if !strings.HasPrefix(c.recv.typ, "untyped") {
			return "(" + c.recv.typ + ")?"
		}
	case "union":
		return c.recv.typ + " | " + unionWith[c.recv.kind]
	case "untyped":
		return "untyped"
	case "elems":
		return regexp.MustCompile(`\[.*\]$`).ReplaceAllStringFunc(c.recv.typ, func(string) string {
			if c.recv.kind == "hash" {
				return "[untyped, untyped]"
			}
			return "[untyped]"
		})
	}
	return ""
}

// unionWith is a class with many of the same methods, since a method only one of the two has is a compile error.
var unionWith = map[string]string{
	"arr": "Set[Integer]", "hash": "Array[Integer]", "set": "Array[Integer]", "text": "Symbol", "int": "Float", "float": "Integer",
	"range": "Array[Integer]", "Str": "Symbol", "Card": "Integer", "own": "Array[Integer]",
}

// used puts the call where its result goes, and gives what that needs at the top level.
func (c call) used(before, expr string) (string, string) {
	switch c.use {
	case "ignore":
		return expr + "\n", ""
	case "if":
		return "puts(" + expr + " ? \"yes\" : \"no\")\n", ""
	case "part":
		return "p [" + expr + ", 1]\n", ""
	case "text":
		return "puts \"<#{" + expr + "}>\"\n", ""
	case "show", "kind":
		return map[string]string{"show": "show(", "kind": "puts kind("}[c.use] + expr + ")\n", ""
	case "last":
		return "x = last_ID(r)\np x\n", "def last_ID(r)\n  " + before + "  " + expr + "\nend\n"
	}
	return "x = " + expr + "\np x\n", ""
}

// key is what the report groups by: the parts that a shrunk case still needs.
func (c call) key() string {
	parts := []string{c.recv.kind + "#" + c.name}
	if c.recv.kind == "own" {
		parts[0] = c.recv.typ + "#" + c.name
	}
	if c.name == "" {
		parts[0] = strings.TrimSuffix(parts[0], "#") + " itself"
	}
	if c.block.shape != "" {
		parts = append(parts, strings.TrimSpace("{"+c.block.shape+"} "+c.block.exit))
	}
	if c.view != "known" {
		parts = append(parts, c.view)
	}
	if c.state != "fresh" {
		parts = append(parts, c.state)
	}
	if c.use != "keep" {
		parts = append(parts, "result: "+c.use)
	}
	return strings.Join(parts, " ")
}

func (c call) smallerCases() []Case {
	calls := c.smaller()
	out := make([]Case, 0, len(calls))
	for _, d := range calls {
		out = append(out, d.Case())
	}
	return out
}

// smaller lists the call with one part made simpler, the biggest steps first.
func (c call) smaller() []call {
	var out []call
	try := func(ok bool, change func(*call)) {
		if ok {
			d := c
			d.vals = slices.Clone(c.vals)
			change(&d)
			out = append(out, d)
		}
	}
	simple := func(d *call) {
		d.view, d.state, d.loose, d.typed = "known", "fresh", false, false
		if d.block.exit != "return" {
			d.use = "keep"
		}
	}
	none := func(d *call) { d.method, d.vals, d.block, d.use = method{}, nil, block{}, "keep" }
	try(c.name != "", func(d *call) { none(d); d.view, d.state, d.typed = "known", "fresh", false })
	try(c.name != "", none)
	try(c.view != "known" || c.state != "fresh" || c.use != "keep" || c.loose, simple)
	try(c.view != "known", func(d *call) { d.view = "known" })
	try(c.state != "fresh", func(d *call) { d.state = "fresh" })
	try(strings.HasPrefix(c.state, "frozen "), func(d *call) { d.state = strings.TrimPrefix(c.state, "frozen ") })
	try(c.use != "keep" && c.block.exit != "return", func(d *call) { d.use = "keep" })
	try(c.loose, func(d *call) { d.loose = false })
	try(c.typed, func(d *call) { d.typed = false })
	try(c.block.exit != "", func(d *call) { d.block.exit = "" })
	try(c.block.shape != "" && c.block.shape != "|x|" && !strings.HasPrefix(c.block.shape, "|a, b"), func(d *call) { d.block.shape = "|x|" })
	try(strings.Contains(c.block.body, "X") && c.block.body != "X", func(d *call) { d.block.body = "X" })
	for _, v := range c.recv.smaller() {
		try(true, func(d *call) { d.recv = v })
	}
	for i, a := range c.vals {
		for _, v := range a.smaller() {
			try(true, func(d *call) { d.vals[i] = v })
		}
	}
	return out
}

// generator makes programs. The same seed and number give the same program.
type generator struct {
	seed    uint64
	areas   []string
	methods map[string][]method
	size    int // cases in a program
}

func (gr generator) program(n int) []Case {
	g := gen{rand.New(rand.NewPCG(gr.seed, uint64(n)))} //nolint:gosec // repeatable on purpose
	cases := make([]Case, 0, gr.size+4)
	for range gr.size {
		area := pick(g, gr.areas...)
		if f := language[area]; f != nil {
			cases = append(cases, f(g))
		} else {
			cases = append(cases, g.call(area, gr.methods[area]).Case())
		}
	}
	for range g.IntN(5) {
		cases = append(cases, pick(g, features...))
	}
	g.Shuffle(len(cases), func(i, j int) { cases[i], cases[j] = cases[j], cases[i] })
	return cases
}

// allAreas is every area, the language ones included, or an error that names the one asked for that is none.
func allAreas(methods map[string][]method, only string) ([]string, error) {
	all := make([]string, 0, len(methods)+len(language))
	for a := range methods {
		all = append(all, a)
	}
	for a := range language {
		all = append(all, a)
	}
	slices.Sort(all)
	if only == "" {
		return all, nil
	}
	want := strings.Split(only, ",")
	for _, a := range want {
		if !slices.Contains(all, a) {
			return nil, fmt.Errorf("no area %q: there are %s", a, strings.Join(all, ", "))
		}
	}
	return want, nil
}
