package compiler

import "github.com/rugaroo-ruby/go-ruby-prism/parser"

// descendantCall is a gem's call on a cls of a method cls does not define and its subclasses do (parser's Base calling
// `version`): the join of what each of them answers, as descendantRet types it in code generation. false where no
// subclass defines it or one could answer through method_missing.
func (g *typeGraph) descendantCall(m *Method, n *parser.CallNode, cls *Class, args []Type) (Type, bool) {
	if m.File == nil || !g.c.gemFile(m.File) || n.Block != nil || !cls.isStruct() || cls.RubyName == "Module" || cls.RubyName == "Class" ||
		cls.lookup("method_missing") != nil || g.c.isDelegator(cls) {
		return nil, false
	}
	var ts []Type
	found, ok := false, true
	var walk func(k *Class)
	walk = func(k *Class) {
		for _, sub := range k.Subclasses {
			if sub.metaOf != nil && k.metaOf == nil {
				continue
			}
			ok = ok && sub.Methods["method_missing"] == nil
			if e := sub.lookup(n.Name); e != nil && definesBelow(sub, e) {
				found = true
				if t := g.answers(m, n, sub, e.M); t != nil {
					ts = append(ts, t)
				}
			}
			walk(sub)
		}
	}
	walk(cls)
	if !found || !ok {
		return nil, false
	}
	g.dynCall(m, n, args) // made through the dispatcher: its arguments are a dynamic call's uses, as where the answer is untyped
	t := g.joinAll(ts)
	if t != nil && (holdsAny(t) || holdsUnion(t)) && !holdsUnknown(t) {
		return g.gapOf("definitions of " + cls.RubyName + "#" + n.Name + " below it that do not join"), true
	}
	return t, true
}

// definesBelow reports that e is sub's own method, or one of a module sub itself includes.
func definesBelow(sub *Class, e *entry) bool {
	if e.M.File == nil || e.M.File.isPrelude() {
		return false
	}
	if sub.Methods[e.M.Name] == e.M {
		return true
	}
	for _, inc := range sub.Includes {
		if inc.Mod != nil && !inc.Mod.universal && inc.Mod.lookup(e.M.Name) != nil {
			return true
		}
	}
	return false
}

// answers is what method e of sub answers, with no use of its parameters noted.
func (g *typeGraph) answers(m *Method, n *parser.CallNode, sub *Class, e *Method) Type {
	if e.Kind == kindDef && e.Node != nil {
		return g.returns(e)
	}
	if len(callArgs(n)) > 0 {
		return TAny{}
	}
	return g.callOn(m, n, TClass{C: sub}, nil) // an attr_reader
}
