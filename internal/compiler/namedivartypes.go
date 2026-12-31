package compiler

import (
	"go/ast"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A gem module reading an ivar its includer's class assigns, or a class one only its subclasses have, reads it by name
// (decisions 324, 330). The solve has typed the holders' writes, so the value read has the type they share (decision 642).

// ivarHolders are the classes whose field a by-name read of cls's ivar name finds: those that have it and are cls's.
func (c *Compiler) ivarHolders(cls *Class, name string) []*Class {
	var out []*Class
	for _, k := range c.classList {
		if k == cls || k.IsModule || !k.isStruct() || c.findIvar(k, name) == nil {
			continue
		}
		if cls.IsModule && slices.Contains(k.allAncestors(), cls) || !cls.IsModule && k.isSubclassOf(cls) {
			out = append(out, k)
		}
	}
	return out
}

// readsByName reports that cls's code, a gem's, reads its ivar name by name.
func (c *Compiler) readsByName(cls *Class, name string) bool {
	if cls == nil || cls.File == nil || !c.pruneGems || !c.gemFile(cls.File) || c.findIvar(cls, name) != nil {
		return false
	}
	if cls.IsModule {
		return c.includerClassWrites(cls, name)
	}
	return cls.isStruct() && len(c.ivarHolders(cls, name)) > 0
}

// namedIvar is the type of a by-name read of cls's ivar name: what every holder's field joins to. cls's own
// write is stored into that field, as its type, so it has no say. nil where
// they share no type.
func (g *typeGraph) namedIvar(cls *Class, name string) Type {
	if cls == nil {
		return nil
	}
	key := cls.Name + name
	r, ok := g.named[key]
	if !ok {
		if g.named == nil {
			g.named = map[string]namedRead{}
		}
		r = namedRead{cls, name, g.c.readsByName(cls, name)}
		g.named[key] = r
	}
	if !r.yes {
		return nil
	}
	return g.namedIvarType(cls, name)
}

type namedRead struct {
	cls  *Class
	name string
	yes  bool // read by name, not a field
}

func (g *typeGraph) namedIvarType(cls *Class, name string) Type {
	var t Type
	seen := map[string]bool{}
	for _, k := range g.c.ivarHolders(cls, name) {
		slot := ivarSlot(k, name)
		if seen[slot] {
			continue
		}
		seen[slot] = true
		if g.read("sw:"+slot) != nil {
			return nil
		}
		s := g.ivar(k, name)
		switch {
		case s == nil:
			continue
		case t != nil:
			s = g.join(t, s)
		}
		t = s
	}
	if t == nil || isNil(t) || !g.namedIvarOK(t) { // no say, as before: untyped here would untype what other calls type (sidekiq's BasicFetch#initialize)
		return nil
	}
	return optOf(t) // nil on an object nothing has assigned it on
}

// namedIvarOK reports a type the gem's Go can name and a by-name read can be converted to without copying.
func (g *typeGraph) namedIvarOK(t Type) bool {
	return !isAny(stripOpt(t)) && !holdsFunc(t) && !holdsStrBuf(t) && !holdsUnion(t) &&
		!typeHolds(t, inUnions|inProcs, func(t Type) bool { return g.ownClass(t) || isClassObject(t) })
}

// namedIvars is the type of each by-name read the solve settled.
func (g *typeGraph) namedIvars() typeMap[string] {
	var out typeMap[string]
	for key, r := range g.named {
		if !r.yes {
			continue
		}
		t := g.namedIvarType(r.cls, r.name)
		if t == nil || isAny(t) || holdsUnknown(t) || !complete(t) {
			continue
		}
		if out == nil {
			out = typeMap[string]{}
		}
		out[key] = t
	}
	return out
}

// namedIvarRead gives the by-name read code of name the type the last solve found, when each holder's field, as this
// compile declared it, is that type: a container of another type would be copied, where Ruby shares it.
func (f *fctx) namedIvarRead(n parser.Node, name string, code ast.Expr) expr {
	e := expr{x: code, typ: TAny{}}
	if f.c.infer == nil || f.owner == nil {
		return e
	}
	t := f.c.infer.NamedIvars[f.owner.Name+name]
	if t == nil {
		return e
	}
	t = f.c.rehome(t)
	if isAny(stripOpt(t)) {
		return e
	}
	for _, k := range f.c.ivarHolders(f.owner, name) {
		if !f.c.sameField(f.c.findIvar(k, name).Type, t) {
			return e
		}
	}
	return expr{x: f.coerce(n, e, t), typ: t}
}

// sameField reports that a field of type have, boxed, is a want with no conversion: the same type, or a class under want's.
func (c *Compiler) sameField(have, want Type) bool {
	have, want = stripOpt(have), stripOpt(want)
	if typeEq(have, want) {
		return true
	}
	h, w := classOf(have), classOf(want)
	return h != nil && w != nil && h.isStruct() && w.isStruct() && !h.universal && !w.universal && len(h.TypeParams) == 0 && len(w.TypeParams) == 0 && h.isSubclassOf(w)
}
