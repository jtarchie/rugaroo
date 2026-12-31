package main

import (
	"regexp"
	"strconv"
	"strings"
)

// language are the areas about Ruby itself, not its library. Each makes one case.
var language = map[string]func(gen) Case{
	"locals": gen.locals, "order": gen.order, "pattern": gen.pattern, "rescue": gen.rescue, "params": gen.params, "assign": gen.assign,
}

// stmt is a statement: one line, or a head with a body and an end. Shrinking takes statements out, so what is left always parses.
type stmt struct {
	head string
	body []stmt
	end  string // "" for a line
}

func line(s string) stmt { return stmt{head: s} }

var clause = regexp.MustCompile(`^(rescue|else|ensure|in)\b`)

func ruby(tree []stmt, indent string) string {
	var out strings.Builder
	for _, s := range tree {
		in := indent
		if clause.MatchString(s.head) {
			in = strings.TrimSuffix(indent, "  ")
		}
		out.WriteString(in + s.head + "\n")
		if s.end != "" {
			out.WriteString(ruby(s.body, indent+"  ") + indent + s.end + "\n")
		}
	}
	return out.String()
}

// smallerTree lists the tree with one statement taken out, or replaced by its body.
func smallerTree(tree []stmt) [][]stmt {
	out := make([][]stmt, 0, len(tree))
	for i, s := range tree {
		with := func(mid ...stmt) {
			t := append([]stmt{}, tree[:i]...)
			out = append(out, append(append(t, mid...), tree[i+1:]...))
		}
		with()
		if s.end != "" {
			with(s.body...)
			for _, b := range smallerTree(s.body) {
				with(stmt{s.head, b, s.end})
			}
		}
	}
	return out
}

func treeCase(key, decl string, tree []stmt) Case {
	return shrinkable(tree, func(t []stmt) Case { return Case{Key: key, Decl: decl, Body: ruby(t, "")} })
}

func shrinkable(tree []stmt, write func([]stmt) Case) Case {
	c := write(tree)
	c.smaller = func() []Case {
		trees := smallerTree(tree)
		out := make([]Case, 0, len(trees))
		for _, t := range trees {
			out = append(out, shrinkable(t, write))
		}
		return out
	}
	return c
}

// locals: a few variables, most of them nil at first, that take each other's values in a loop.
func (g gen) locals() Case {
	names := []string{"a", "b", "c", "d"}[:2+g.IntN(3)]
	item := pick(g, "i", "i", "i.to_s", "[i]", "i * 1.5")
	value := func() string {
		return pick(g, pick(g, names...), pick(g, names...), item, item, "nil", pick(g, names...)+" || "+item, "(i > 1 ? "+pick(g, names...)+" : "+item+")", "("+pick(g, names...)+")")
	}
	simple := func() stmt {
		x, y := pick(g, names...), pick(g, names...)
		return line(pick(g, x+" = "+value(), x+" = "+value(), x+" = "+value(), x+" = "+y+" = "+value(), x+", "+y+" = "+value()+", "+value(),
			x+" ||= "+value(), x+" = "+value()+" if "+y, x+" = "+value()+" unless "+y, "p "+x, "p "+x+" if "+x))
	}
	var body []stmt
	for range 2 + g.IntN(4) {
		if g.chance(15) {
			body = append(body, stmt{"if " + pick(g, "i > 1", "i == 1", pick(g, names...), "!"+pick(g, names...)), []stmt{simple(), simple()}, "end"})
			continue
		}
		body = append(body, simple())
	}
	tree := make([]stmt, 0, len(names)+3)
	if g.chance(20) {
		tree = append(tree, line(strings.Join(names, " = ")+" = nil"))
	} else {
		for _, n := range names {
			tree = append(tree, line(n+" = "+pick(g, "nil", "nil", "nil", "nil", "0", `""`)))
		}
	}
	switch g.IntN(4) {
	case 0:
		tree = append(tree, line("i = 0"), stmt{"while i < 3", append([]stmt{line("i += 1")}, body...), "end"})
	default:
		tree = append(tree, stmt{pick(g, "3.times do |i|", "[1, 2, 3].each do |i|", "1.upto(3) do |i|", "(1..3).each do |i|", "for i in [1, 2, 3]"), body, "end"})
	}
	return treeCase("locals", "", append(tree, line("p "+strings.Join(names, ", "))))
}

// order: an expression whose parts say when they are run.
func (g gen) order() Case {
	n := 0
	mark := func(x string) string {
		n++
		return "e(" + strconv.Itoa(n) + ", " + x + ")"
	}
	num := func() string { return mark(pick(g, "1", "2", "3")) }
	var expr func(depth int) string
	expr = func(depth int) string {
		if depth == 0 {
			return num()
		}
		switch g.IntN(9) {
		case 0:
			return "(" + expr(depth-1) + pick(g, " + ", " * ", " - ") + expr(depth-1) + ")"
		case 1:
			return "[" + expr(depth-1) + ", " + expr(depth-1) + "].sum"
		case 2:
			return "{ " + mark(":a") + " => " + expr(depth-1) + ", b: " + expr(depth-1) + " }.size"
		case 3:
			return "keys_ID(" + expr(depth-1) + ", k: " + expr(depth-1) + ", j: " + expr(depth-1) + ")"
		case 4:
			return "keys_ID(" + expr(depth-1) + ", j: " + expr(depth-1) + ", k: " + expr(depth-1) + ")"
		case 5:
			return "\"#{" + expr(depth-1) + "}#{" + expr(depth-1) + "}\".size"
		case 6:
			return "(" + expr(depth-1) + " > 1 ? " + expr(depth-1) + " : " + expr(depth-1) + ")"
		case 7:
			return mark("[1, 2, 3]") + ".fetch(" + mark("5") + ", " + expr(depth-1) + ")"
		}
		return expr(depth-1) + ".clamp(" + mark("1") + ", " + mark("2") + ")"
	}
	count := 1 + g.IntN(2)
	tree := append(make([]stmt, 0, count+3), line("a = [1, 2, 3, 4]"), line("h = { a: 1 }"))
	for range count {
		x := expr(1 + g.IntN(2))
		tree = append(tree, line(pick(g, "p("+x+")", "p("+x+")", "x = "+x+"\np x", mark("a")+"["+mark("0")+"] = "+x, mark("a")+"["+mark("1")+"] += "+x, mark("h")+"[:b] ||= "+x,
			mark("a")+"["+mark("0")+"], "+mark("a")+"["+mark("1")+"] = "+mark("7")+", "+x, "x, y = "+x+", "+mark("8")+"\np x, y")))
	}
	tree = append(tree, line("p a, h"))
	return shrinkable(tree, func(t []stmt) Case {
		c := Case{Key: "order", Body: ruby(t, "")}
		if strings.Contains(c.Body, "keys_ID") {
			c.Decl = "def keys_ID(x, k: 0, j: 0) = x + k - j"
		}
		return c
	})
}

var patternVar = regexp.MustCompile(`\bv\d+`)

// pattern: case/in over a value that may or may not match.
func (g gen) pattern() Case {
	n := 0
	name := func() string { n++; return "v" + strconv.Itoa(n) }
	var pat func(depth int) (string, string) // the pattern, and a value of its shape
	pat = func(depth int) (string, string) {
		v := pick(g, "1", "2", `"a"`, ":b", "nil", "1.5")
		if depth > 0 {
			p1, v1 := pat(depth - 1)
			p2, v2 := pat(depth - 1)
			switch g.IntN(6) {
			case 0:
				return "[" + p1 + ", " + p2 + "]", "[" + v1 + ", " + v2 + "]"
			case 1:
				return "[" + p1 + ", *" + name() + "]", "[" + v1 + ", " + v2 + ", 3]"
			case 2:
				return "{ a: " + p1 + ", b: " + p2 + " }", "{ a: " + v1 + ", b: " + v2 + " }"
			case 3:
				return "{ a: " + p1 + ", **" + name() + " }", "{ a: " + v1 + ", c: 1 }"
			case 4:
				return "{ a: " + p1 + ", **nil }", "{ a: " + v1 + " }"
			}
		}
		return pick(g, name(), v, "Integer", "String | Symbol", "Integer => "+name(), "1..5", "nil", "_"), v
	}
	var arms []stmt
	var value string
	for i := range 1 + g.IntN(3) {
		n = 0
		p, v := pat(1 + g.IntN(2))
		if value == "" || g.chance(40) {
			value = v
		}
		used := strings.Join(append([]string{""}, patternVar.FindAllString(p, -1)...), ", ")
		guard := ""
		if g.chance(15) {
			guard = pick(g, " if true", " unless false", " if false")
		}
		arms = append(arms, line("in "+p+guard+" then p "+strconv.Itoa(i)+used))
	}
	if g.chance(70) {
		arms = append(arms, line("else p :none"))
	}
	if g.chance(80) { // a pattern that can never match a type that is known is a compile error
		value = "u(" + value + ")"
	}
	return treeCase("pattern", "", []stmt{line("x = " + value), {"case x", arms, "end"}})
}

// rescue: nested begin blocks that raise, leave early and clean up.
func (g gen) rescue() Case {
	n := 0
	var block func(depth int) []stmt
	block = func(depth int) []stmt {
		var out []stmt
		for range 1 + g.IntN(2) {
			n++
			s := strconv.Itoa(n)
			if depth == 0 || g.chance(40) {
				out = append(out, line(pick(g, "puts "+s, "puts "+s, "x = "+s, "raise \"r"+s+"\" if i == 1", "raise ArgumentError, \"a"+s+"\" if i == 2", "Integer(\"z\") if i == 0",
					"next if i == 1", "return "+s+" if i == 2", "break if i == 2")))
				continue
			}
			parts := block(depth - 1)
			if g.chance(80) {
				parts = append(parts, stmt{head: pick(g, "rescue ArgumentError => err", "rescue => err", "rescue TypeError, RuntimeError => err")}, line("puts \"rescued "+s+" #{err.message}\""))
				parts = append(parts, block(0)...)
				if g.chance(30) {
					parts = append(parts, line("else"), line("puts \"else "+s+"\""))
				}
			}
			if g.chance(60) {
				parts = append(parts, line("ensure"), line("puts \"ensure "+s+"\""))
			}
			out = append(out, stmt{"begin", parts, "end"})
		}
		return out
	}
	loop := stmt{pick(g, "3.times do |i|", "[0, 1, 2].each do |i|", "for i in 0..2"), append(block(2), line("puts \"end #{i} #{x}\"")), "end"}
	tree := []stmt{line("x = 0"), loop, line("x")}
	return shrinkable(tree, func(t []stmt) Case {
		return Case{Key: "rescue", Decl: "def try_ID\n" + ruby(t, "  ") + "end", Body: "p try_ID"}
	})
}

// params: a method with every kind of parameter, called with some of them.
func (g gen) params() Case {
	var ps, shown, args []string
	add := func(p, name string, as ...string) {
		ps, shown = append(ps, p), append(shown, name)
		args = append(args, as...)
	}
	val := func() string { return pick(g, "1", "2", `"s"`, ":t", "nil", "[1, 2]", "{ z: 1 }") }
	for i := range 1 + g.IntN(2) {
		add("a"+strconv.Itoa(i), "a"+strconv.Itoa(i), val())
	}
	if g.chance(50) {
		add("o = "+pick(g, "5", "a0", "nil"), "o")
		if g.chance(50) {
			args = append(args, val())
		}
	}
	if g.chance(40) {
		add("*r", "r")
		for range g.IntN(3) {
			args = append(args, val())
		}
		if g.chance(40) {
			args = append(args, "*["+val()+", "+val()+"]")
		}
	}
	if g.chance(30) {
		add("z", "z", val())
	}
	if g.chance(50) {
		add("k: "+pick(g, "7", "a0"), "k")
		if g.chance(60) {
			args = append(args, "k: "+val())
		}
	}
	if g.chance(30) {
		add("**kw", "kw")
		if g.chance(60) {
			args = append(args, pick(g, "y: 1", "**{ y: 2 }"))
		}
	}
	decl := "def params_ID(" + strings.Join(ps, ", ") + ")\n  p [" + strings.Join(shown, ", ") + "]\nend"
	return treeCase("params", decl, []stmt{line("params_ID(" + strings.Join(args, ", ") + ")")})
}

// assign: several variables at once, from fewer or more values, nested or splatted.
func (g gen) assign() Case {
	n := 0
	var targets func(depth int) string
	targets = func(depth int) string {
		count := 2 + g.IntN(2)
		ts := make([]string, 0, count)
		splat := false
		for range count {
			n++
			v := "v" + strconv.Itoa(n)
			switch {
			case !splat && g.chance(25):
				v, splat = "*"+v, true
			case depth > 0 && g.chance(25):
				n--
				v = "(" + targets(depth-1) + ")"
			}
			ts = append(ts, v)
		}
		return strings.Join(ts, ", ")
	}
	left := targets(1)
	val := func() string { return pick(g, "1", "2", "nil", `"s"`, "[3, 4]", "[5, [6, 7]]", "{ a: 1 }", "*[8, 9]") }
	vals := make([]string, 1+g.IntN(4))
	for i := range vals {
		vals[i] = val()
	}
	right := strings.Join(vals, ", ")
	switch g.IntN(4) {
	case 0:
		right = "[" + right + "]"
	case 1:
		right = "u([" + right + "])"
	}
	names := make([]string, n)
	for i := range names {
		names[i] = "v" + strconv.Itoa(i+1)
	}
	tree := []stmt{line(left + " = " + right), line("p " + strings.Join(names, ", "))}
	if g.chance(30) {
		tree = append(tree, line("v1, v2 = v2, v1"), line("p v1, v2"))
	}
	return treeCase("assign", "", tree)
}
