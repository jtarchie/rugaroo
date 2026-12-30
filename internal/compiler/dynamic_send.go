package compiler

import (
	"go/ast"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// emitMarkers emits rbHas<marker>(recv), true for the classes given: one
// switch on the class ID, where a marker method was a function per class
// (and per instantiation of a generic one), kept as a stub whenever the
// assertion was (decisions 87, 209). Boolean keeps a method: no value
// answers its ID.
func (c *Compiler) emitMarkers(marker string, classes []*Class) {
	if c.markers[marker] {
		return
	}
	c.markers[marker] = true
	checks := c.markerChecks(marker, classes)
	c.decl(c.funcOf("", "rbHas"+marker, "", "recv any", "bool", append(checks, retX(id("false")))...), false, "")
}

// markerChecks is the statements that return true when recv is one of classes: a switch on its class ID, and
// Boolean's marker method (emitted here), since no value answers Boolean's ID.
func (c *Compiler) markerChecks(marker string, classes []*Class) []ast.Stmt {
	var ids []ast.Expr
	var out []ast.Stmt
	recv, ok, tru := id("recv"), id("ok"), retX(id("true"))
	for _, cls := range classes {
		if cls == c.classes["Boolean"] { // true and false answer TrueClass's and FalseClass's IDs, never Boolean's
			c.decl(c.funcOf("(self "+c.recvType(cls)+")", marker, "", "", ""), true, "")
			out = append(out, ifThen(define(xs(id("_"), ok), &ast.TypeAssertExpr{X: recv, Type: typeX("interface{ " + marker + "() }")}), ok, tru))
		} else {
			ids = append(ids, intLit(strconv.Itoa(c.classID(cls))))
		}
	}
	if len(ids) > 0 {
		cid := id("id")
		out = append(out, ifThen(define(xs(cid, ok), &ast.TypeAssertExpr{X: recv, Type: typeX("interface{ _ClassID() int }")}), ok,
			&ast.SwitchStmt{Tag: methodCall(cid, "_ClassID"), Body: &ast.BlockStmt{List: []ast.Stmt{caseOf(ids, tru), caseOf(nil)}}}))
	}
	return out
}

// respondMissing is respond_to?'s fallback: a respond_to_missing? the receiver defines decides.
func respondMissing(name ast.Expr) []ast.Stmt {
	recv, r, ok := id("recv"), id("r"), id("ok")
	return []ast.Stmt{
		ifThen(define(xs(r, ok), &ast.TypeAssertExpr{X: recv, Type: dynIface("DynRespondToMissingQ")}), ok,
			retX(goCall("Boolean", "", goCall("rbTruthy", "", methodCall(r, "DynRespondToMissingQ", goCall("Symbol", "", name), goCall("Boolean", "", id("priv"))))))),
		retX(id("false")),
	}
}

// sendMissing is a send's fallback: method_missing when the receiver defines one, else NoMethodError.
func sendMissing() []ast.Stmt {
	recv, name, r, ok := id("recv"), id("name"), id("r"), id("ok")
	return []ast.Stmt{
		ifThen(define(xs(r, ok), &ast.TypeAssertExpr{X: recv, Type: dynIface("DynMethodMissing")}), ok,
			retX(spreadCall(selX(r, "DynMethodMissing"), spreadCall(id("append"), &ast.CompositeLit{Type: typeX("[]any"), Elts: xs(goCall("Symbol", "", name))}, id("args"))))),
		panicX(goCall("rbNoMethod", "", name, recv, id("false"))),
	}
}

// emitRespond emits rbRespondsName(recv, priv), backed by a
// marker method on every class that has the public method (with or without
// a block) and, when private methods count, the _PrivateName markers.
func (c *Compiler) emitRespond(name string) {
	gn := c.dynGoName(name)
	delete(c.dynLazy, "respond_to_missing?") // the fallback below needs its wrappers
	if c.objectAnswers(name) {
		c.decl(c.funcOf("", "rbResponds"+gn, "", "recv any, priv bool", "Boolean", c.respondToObjects(name)...), false, "")
		return
	}
	var public []*Class
	var protected []ast.Expr
	for _, cls := range c.classList {
		if cls.IsModule || cls.universal || rubyPrivate[name] {
			continue
		}
		e := cls.lookup(name)
		if e != nil && e.M.Protected && !e.M.Private {
			protected = append(protected, intLit(strconv.Itoa(c.classID(cls))))
			continue
		}
		if e != nil && !e.M.Private || e == nil && c.coreAnswers(cls, name, c.pruneGems) {
			public = append(public, cls)
		}
	}
	checks := c.markerChecks("_Responds"+gn, public) // inline: the table had this one reader, and was a function per name (decision 485)
	body := checks
	if c.strLooseOn && !rubyPrivate[name] { // a mutable String has String's methods and the edits String itself lacks here (decision 618)
		if e := c.classes["String"].lookup(name); e != nil && !e.M.Private || isEditName(name) {
			body = append(body, ifThen(define(xs(id("_"), id("ok")), &ast.TypeAssertExpr{X: id("recv"), Type: goExpr("*StrBuf")}), id("ok"), retX(id("true"))))
		}
	}
	if nc := c.classes["NilClass"]; slices.Contains(public, nc) { // nil has no Go method to ask its class by
		body = append(body, ifThen(nil, &ast.BinaryExpr{X: id("recv"), Op: token.EQL, Y: id("nil")}, retX(id("true"))))
	}
	if mriMethods["Proc"][name] { // a Proc is a Go func: no class table (liquid's `operation.respond_to?(:call)`, decision 331)
		body = append(body, ifThen(nil, goCall("rbIsProc", "", id("recv")), retX(id("true"))))
	}
	if len(protected) > 0 {
		body = append(body, ifThen(define(xs(id("id"), id("ok")), &ast.TypeAssertExpr{X: id("recv"), Type: typeX("interface{ _ClassID() int }")}), &ast.BinaryExpr{X: id("ok"), Op: token.LAND, Y: id("priv")},
			&ast.SwitchStmt{Tag: methodCall(id("id"), "_ClassID"), Body: &ast.BlockStmt{List: []ast.Stmt{caseOf(protected, retX(id("true"))), caseOf(nil)}}}))
	}
	if len(c.privateIn(name)) > 0 {
		body = append(body, ifThen(nil, &ast.BinaryExpr{X: id("priv"), Op: token.LAND, Y: goCall("rbHas_Private"+gn, "", id("recv"))}, retX(id("true"))))
	}
	if c.objectAnswersPrivate(name) { // `respond_to?(:puts, true)`
		body = append(body, ifThen(nil, id("priv"), retX(id("true"))))
	}
	body = append(body, respondMissing(strLit(name))...)
	c.decl(c.funcOf("", "rbResponds"+gn, "", "recv any, priv bool", "Boolean", body...), false, "")
}

// allMethodNames lists every method name a computed send may name.
func (c *Compiler) allMethodNames(gemOnly bool) []string {
	seen := map[string]bool{}
	lits := c.symbolLiterals()
	for _, cls := range c.classList {
		if cls.IsModule || cls.universal {
			continue
		}
		preludeOnly := gemOnly && cls.File != nil && cls.File.isPrelude() // its names count only as symbol literals in gem or user code (decision 235)
		for _, e := range cls.methodSet() {
			helper := strings.HasPrefix(e.M.Name, "_") && e.M.File != nil && e.M.File.isPrelude() // the views' accessors, _to_any ...
			if e.M.Name != "initialize" && !strings.HasPrefix(e.M.Name, "__") && !helper && (!preludeOnly || lits[e.M.Name]) {
				seen[e.M.Name] = true
			}
		}
	}
	if c.strLooseOn { // a mutable String's edits, which String itself lacks here (decision 619)
		for _, names := range []map[string]bool{strAppendFamily, strEditNames, setOf("insert", "prepend", "setbyte")} {
			maps.Copy(seen, names)
		}
		for n := range strBangs {
			seen[n] = true
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

var symbolLiteral = regexp.MustCompile(`(?:^|[^:\w]):([A-Za-z_]\w*[?!=]?|[<>=!~+\-*/%^&|\[\]]+@?)|%i\[([^\]\n]*)\]`)

// symbolLiterals is every symbol written in a gem or user file (`:name`, `&:name`, `%i[a b]`): what a computed send
// there can name without building a string. Over-approximate by regex; a wrong extra name only widens the set.
func (c *Compiler) symbolLiterals() map[string]bool {
	if c.symLits != nil {
		return c.symLits
	}
	c.symLits = map[string]bool{}
	word := regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*[?!=]?|[<>=!~+\-*/%^&|\[\]]+@?`)
	for _, f := range c.files {
		if f.isPrelude() {
			continue
		}
		for _, m := range symbolLiteral.FindAllSubmatch(f.Src, -1) {
			for _, w := range word.FindAll(append(m[1], m[2]...), -1) { // `:name`, `&:name` or `%i[a b]` (one group is empty)
				c.symLits[string(w)] = true
			}
		}
	}
	return c.symLits
}

// emitNameSwitches backs send and respond_to? with computed names.
func (c *Compiler) emitNameSwitches() {
	if c.dynEvery { // a forwarding respond_to_missing? alone (decision 509) asks respond_to? by name and sends nothing
		arms := make([]ast.Stmt, 0, len(c.dynNames))
		for _, name := range slices.Sorted(slices.Values(c.dynNames)) { // name order: noting order follows what discarded emissions noted (decision 432)
			arms = append(arms, caseOf(xs(strLit(name)), retX(spreadCall(id("rbDyn"+goMethodName(name)), id("how"), id("recv"), id("args")))))
		}
		c.decl(c.funcOf("", "rbSendByName", "", "recv any, name string, how int, args ...any", "any", append([]ast.Stmt{&ast.SwitchStmt{Tag: id("name"), Body: &ast.BlockStmt{List: arms}}}, sendMissing()...)...), false, "")
	}
	arms := make([]ast.Stmt, 0, len(c.respondNames))
	for _, name := range slices.Sorted(slices.Values(c.respondNames)) {
		arms = append(arms, caseOf(xs(strLit(name)), retX(goCall("rbResponds"+goMethodName(name), "", id("recv"), id("priv")))))
	}
	c.decl(c.funcOf("", "rbResponds_byName", "", "recv any, name string, priv bool", "Boolean", append([]ast.Stmt{&ast.SwitchStmt{Tag: id("name"), Body: &ast.BlockStmt{List: arms}}}, respondMissing(id("name"))...)...), false, "")
}

// noteSendOn asks for rbSendOn_K and rbResponds_on_K, K the Go names of the struct classes a computed send or
// respond_to?'s receiver may hold (decision 316), and returns K. The switch covers what those classes and their
// subclasses answer, so only those names need dispatchers, not every name in the program (rbSendByName).
func (c *Compiler) noteSendOn(classes []*Class) string {
	slices.SortFunc(classes, func(a, b *Class) int { return strings.Compare(a.Name, b.Name) })
	classes = slices.CompactFunc(classes, func(a, b *Class) bool { return a == b })
	names := make([]string, 0, len(classes))
	for _, cls := range classes {
		names = append(names, cls.Name)
	}
	key := strings.Join(names, "_")
	if _, ok := c.sendOn[key]; ok {
		return key
	}
	if c.sendOn == nil {
		c.sendOn = map[string][]*Class{}
	}
	c.sendOn[key] = classes
	for _, name := range c.sendOnNames(classes) {
		c.noteDyn(name)
		c.noteRespond(name)
	}
	for _, name := range c.objectNames() {
		c.noteRespond(name)
	}
	return key
}

// sendOnNames lists what an instance of one of classes or a subclass answers, filtered as allMethodNames does.
func (c *Compiler) sendOnNames(classes []*Class) []string {
	seen := map[string]bool{}
	var walk func(k *Class)
	walk = func(k *Class) {
		for _, e := range k.methodSet() {
			helper := strings.HasPrefix(e.M.Name, "_") && e.M.File != nil && e.M.File.isPrelude()
			if e.M.Name != "initialize" && !strings.HasPrefix(e.M.Name, "__") && !helper {
				seen[e.M.Name] = true
			}
		}
		for _, sub := range k.Subclasses {
			walk(sub)
		}
	}
	for _, cls := range classes {
		walk(cls)
	}
	return slices.Sorted(maps.Keys(seen))
}

// emitSendOn emits each noted class's rbSendOn_C and rbResponds_on_C (decision 316): rbSendByName and rbResponds_byName
// over that class's names only, with the same method_missing and respond_to_missing? fallbacks.
func (c *Compiler) emitSendOn() {
	for _, key := range slices.Sorted(maps.Keys(c.sendOn)) {
		names := c.sendOnNames(c.sendOn[key])
		c.emitSendPair("On", key, names, slices.Compact(slices.Sorted(slices.Values(slices.Concat(names, c.objectNames())))))
	}
}

// nameCases is switch name returning ret(name) per case; an if for one name, nothing for none (gocritic).
func nameCases(names []string, ret func(string) ast.Expr) []ast.Stmt {
	switch len(names) {
	case 0:
		return nil
	case 1:
		return []ast.Stmt{ifThen(nil, &ast.BinaryExpr{X: id("name"), Op: token.EQL, Y: strLit(names[0])}, retX(ret(names[0])))}
	}
	arms := make([]ast.Stmt, len(names))
	for i, n := range names {
		arms[i] = caseOf(xs(strLit(n)), retX(ret(n)))
	}
	return []ast.Stmt{&ast.SwitchStmt{Tag: id("name"), Body: &ast.BlockStmt{List: arms}}}
}

// emitSendPair emits rbSend<kind>_key and rbResponds_<kind>_key: rbSendByName and rbResponds_byName over the given names only, with the same method_missing and respond_to_missing? fallbacks.
func (c *Compiler) emitSendPair(kind, key string, sends, responds []string) {
	recv := id("recv")
	body := nameCases(sends, func(n string) ast.Expr {
		return spreadCall(id("rbDyn"+goMethodName(n)), id("how"), recv, id("args"))
	})
	c.decl(c.funcOf("", "rbSend"+kind+"_"+key, "", "recv any, name string, how int, args ...any", "any", append(body, sendMissing()...)...), false, "")
	body = nameCases(responds, func(n string) ast.Expr { return goCall("rbResponds"+goMethodName(n), "", recv, id("priv")) })
	body = append(body, respondMissing(id("name"))...)
	c.decl(c.funcOf("", "rbResponds_"+strings.ToLower(kind)+"_"+key, "", "recv any, name string, priv bool", "Boolean", body...), false, "")
}
