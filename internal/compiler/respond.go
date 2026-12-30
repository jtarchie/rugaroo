package compiler

import (
	"go/ast"
	"maps"
	"slices"
	"strconv"
)

// intrinsicMethods are methods of a core class the compiler answers itself, so no prelude class lists them.
var intrinsicMethods = map[string]map[string]bool{"Data": setOf("with")}

// objectAnswers: every object has name as a public method. Kernel's that the compiler answers itself (class, send,
// instance_exec) have no Method to find.
func (c *Compiler) objectAnswers(name string) bool {
	if e := c.classes["Object"].lookup(name); e != nil && !rubyPrivate[name] {
		return !e.M.Private
	}
	return mriObject[name]
}

// objectAnswersPrivate: every object has name as a private method (puts, a top-level def).
func (c *Compiler) objectAnswersPrivate(name string) bool {
	if e := c.classes["Object"].lookup(name); e != nil && e.M.Private {
		return true
	}
	return c.topDefs[name] != nil || mriPrivate[name] && !notImplemented[name]
}

// lacksObjects: cls has not what every object has under name: it undefines it, or descends from BasicObject alone.
func (c *Compiler) lacksObjects(cls *Class, name string) bool {
	for k := cls; k != nil && !k.IsModule; k = k.Super {
		if k.undefs[name] {
			return true
		}
		if k.RubyName == "Object" {
			return false
		}
		if k.RubyName == "BasicObject" && k.metaOf == nil {
			return c.classes["BasicObject"].lookup(name) == nil
		}
	}
	return false
}

// coreAnswers: MRI's cls has a public method name that no class of the program lists (decision 629). A gem asks
// respond_to? to find out what it may call, so there only what rugaroo compiles counts.
func (c *Compiler) coreAnswers(cls *Class, name string, gem bool) bool {
	has := func(core string) bool { return intrinsicMethods[core][name] || !gem && mriMethods[core][name] }
	if cls.metaOf != nil {
		return !cls.undefs[name] && (has("Module") || !cls.metaOf.IsModule && has("Class"))
	}
	for _, k := range cls.ancestors() {
		if k.undefs[name] {
			return false
		}
		if k.File != nil && k.File.isPrelude() && has(k.RubyName) {
			return true
		}
	}
	return false
}

// respondsBeyond is respond_to? of a name cls's method tables do not list: what every object answers, and MRI's core.
func (c *Compiler) respondsBeyond(cls *Class, name string, priv, gem bool) bool {
	if cls.lookup(name) != nil || c.lacksObjects(cls, name) {
		return false
	}
	return c.objectAnswers(name) || priv && c.objectAnswersPrivate(name) || c.coreAnswers(cls, name, gem)
}

// descendantLacks: a subclass of c took name away, so only the value's own class can tell.
func (c *Class) descendantLacks(comp *Compiler, name string) bool {
	return slices.ContainsFunc(c.Subclasses, func(k *Class) bool {
		e := k.lookup(name)
		return e == nil && comp.lacksObjects(k, name) || e != nil && (e.M.Private || e.M.Protected) || k.descendantLacks(comp, name)
	})
}

// objectExceptions are the classes that do not answer an objectAnswers name publicly: those that lack it, and those
// that made it private or protected.
func (c *Compiler) objectExceptions(name string) (lack, hidden []*Class) {
	for _, cls := range c.classList {
		if cls.IsModule || cls.universal {
			continue
		}
		if c.lacksObjects(cls, name) {
			if e := cls.lookup(name); e == nil {
				lack = append(lack, cls)
				continue
			}
		}
		if e := cls.lookup(name); e != nil && (e.M.Private || e.M.Protected) && !e.Owner.universal {
			hidden = append(hidden, cls)
		}
	}
	return lack, hidden
}

// respondToObjects is rbRespondsName's body for a name every object answers, but for objectExceptions.
func (c *Compiler) respondToObjects(name string) []ast.Stmt {
	lack, hidden := c.objectExceptions(name)
	var arms []ast.Stmt
	arm := func(classes []*Class, body ...ast.Stmt) {
		if len(classes) == 0 {
			return
		}
		ids := make([]ast.Expr, len(classes))
		for i, cls := range classes {
			ids[i] = intLit(strconv.Itoa(c.classID(cls)))
		}
		arms = append(arms, caseOf(ids, body...))
	}
	arm(hidden, retX(goCall("Boolean", "", id("priv"))))
	arm(lack, respondMissing(strLit(name))...)
	if len(arms) == 0 {
		return []ast.Stmt{retX(id("true"))}
	}
	cid, ok := id("id"), id("ok")
	return []ast.Stmt{
		ifThen(define(xs(cid, ok), &ast.TypeAssertExpr{X: id("recv"), Type: typeX("interface{ _ClassID() int }")}), ok,
			&ast.SwitchStmt{Tag: methodCall(cid, "_ClassID"), Body: &ast.BlockStmt{List: append(arms, caseOf(nil))}}),
		retX(id("true")),
	}
}

// objectNames are the names a computed respond_to? may ask that allMethodNames does not list: what every object
// answers, and MRI's core methods rugaroo lacks, where the program spells them as symbols.
func (c *Compiler) objectNames() []string {
	var out []string
	for name := range c.symbolLiterals() {
		core := !c.pruneGems && slices.ContainsFunc(slices.Collect(maps.Values(mriMethods)), func(names map[string]bool) bool { return names[name] })
		if mriObject[name] || mriPrivate[name] || c.topDefs[name] != nil || core {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
