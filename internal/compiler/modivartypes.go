package compiler

import (
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A gem module's ivar is laid out before any body is generated, so discovery cannot type it; the solve before the final
// pass has seen its writes, and its type is used there (decision 640).

// modIvars is each gem module ivar's type where the graph typed every write to it, in the module and in what includes it.
func (g *typeGraph) modIvars() typeMap[string] {
	c := g.c
	if !c.pruneGems {
		return nil
	}
	var out typeMap[string]
	var byName map[string]bool
	for _, mod := range c.classList {
		if !mod.IsModule || mod.File == nil || !c.gemFile(mod.File) {
			continue
		}
		for _, iv := range mod.IvarList {
			if byName == nil {
				byName = c.ivarsSetByName()
			}
			if byName[iv.Name] || !c.untypedModIvar(mod, iv) {
				continue
			}
			if t := g.modIvar(mod, iv.Name); t != nil {
				if out == nil {
					out = typeMap[string]{}
				}
				out[mod.Name+iv.Name] = t
			}
		}
	}
	return out
}

// solveGems asks for the solve in a program with gem code, though it has no untyped parameter to ask for it: the types of
// a gem's module variables, class variables and overridden returns come from nowhere else (decision 651).
func (c *Compiler) solveGems() {
	if c.pruneGems && !c.round && !c.inferDone && c.infer == nil && slices.ContainsFunc(c.files, c.gemFile) {
		panic(needInfer{})
	}
}

// untypedModIvar reports whether iv has no type but what a solve gives it: an annotation's stands.
func (c *Compiler) untypedModIvar(mod *Class, iv *Ivar) bool {
	return !iv.scratch && (isAny(iv.Type) || c.infer != nil && c.infer.ModIvars[mod.Name+iv.Name] != nil)
}

// modIvar joins the slots of mod's ivar name: an includer's own write has the includer's slot. nil when one is untyped.
func (g *typeGraph) modIvar(mod *Class, name string) Type {
	var t Type
	differ := false
	for _, k := range g.c.classList {
		if k != mod && !slices.Contains(k.allAncestors(), mod) {
			continue
		}
		slot := ivarSlot(k, name)
		if g.read("sw:"+slot) != nil {
			return nil
		}
		s := g.read(slot)
		if s == nil || k != mod && slot == ivarSlot(mod, name) {
			continue
		}
		differ = differ || t != nil || g.node(slot).differ
		if t != nil {
			s = g.join(t, s)
		}
		t = s
	}
	// a container of untyped is a write's own type, or a join no write has: storing one would copy it, and Ruby's is shared
	if t == nil || isNil(t) || isAny(stripOpt(t)) || holdsAny(t) && differ || holdsUnknown(t) || holdsFunc(t) || holdsStrBuf(t) || !complete(t) {
		return nil
	}
	// the gem's Go would name the program's class, and could not be a package of its own (decisions 597, 636); two class
	// objects join to Module, on which a call is dynamic all the same
	if typeHolds(t, inUnions|inProcs, func(t Type) bool { return g.ownClass(t) || isClassObject(t) }) {
		return nil
	}
	return optOf(t) // an includer's initialize need not call the module's: nil until written
}

// ivarsSetByName are the ivars some instance_variable_set names: the graph does not follow those writes.
func (c *Compiler) ivarsSetByName() map[string]bool {
	out := map[string]bool{}
	for _, m := range c.allMethods() {
		if m.Node == nil {
			continue
		}
		walkNode(m.Node.Body, func(n parser.Node) (bool, bool) {
			if call, ok := n.(*parser.CallNode); ok && call.Name == "instance_variable_set" {
				if args := callArgs(call); len(args) == 2 {
					out[literalName(args[0])] = true
				}
			}
			return false, true
		})
	}
	return out
}

// modIvarType is the type the last solve gave mod's ivar name, untyped with none.
func (c *Compiler) modIvarType(mod *Class, name string) Type {
	if c.infer == nil {
		return TAny{}
	}
	t := c.infer.ModIvars[mod.Name+name]
	if t == nil {
		return TAny{}
	}
	t = c.rehome(t)
	if isAny(stripOpt(t)) { // a class this compile lacks
		return TAny{}
	}
	return t
}

// isClassObject reports the type of a class or module itself.
func isClassObject(t Type) bool {
	c := classOf(t)
	return c != nil && (c.metaOf != nil || c.RubyName == "Module" || c.RubyName == "Class")
}
