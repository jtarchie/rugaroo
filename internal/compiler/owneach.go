package compiler

import (
	"go/ast"
	"strings"
)

// enumOwned are the methods each container leaves to Enumerable in MRI (`Enumerable.instance_methods.select { |m|
// Hash.instance_method(m).owner == Enumerable }`): they go through each, so a subclass's own each is what they see,
// where the container's own (Hash#to_a, Array#map) read its storage.
var enumOwned = map[string]map[string]bool{
	"Hash": setOf(strings.Fields(`all? chain chunk chunk_while collect collect_concat count cycle detect drop drop_while each_cons
		each_entry each_slice each_with_index each_with_object entries filter_map find find_all find_index first flat_map grep grep_v
		group_by inject lazy map max max_by min min_by minmax minmax_by none? one? partition reduce reverse_each slice_after
		slice_before slice_when sort sort_by sum take take_while tally to_set uniq zip`)...),
	"Array": setOf(strings.Fields(`chain chunk chunk_while collect_concat each_cons each_entry each_slice each_with_index
		each_with_object entries filter_map find_all flat_map grep grep_v group_by inject lazy max_by member? min_by minmax_by partition
		reduce slice_after slice_before slice_when sort_by tally to_set`)...),
	"Set": setOf(strings.Fields(`all? any? chain chunk chunk_while collect collect_concat compact count cycle detect drop drop_while
		each_cons each_entry each_slice each_with_index each_with_object entries filter filter_map find find_all find_index first
		flat_map grep grep_v group_by inject lazy map max max_by min min_by minmax minmax_by none? one? partition reduce reject
		reverse_each select slice_after slice_before slice_when sort sort_by sum take take_while tally to_h uniq zip`)...),
}

// throughOwnEach reports Enumerable's method m called on cls, a container's subclass with an each of its own: it
// enumerates what that each yields, not what the container holds (rouge's InheritableHash, decision 665).
func (cls *Class) throughOwnEach(m *Method) bool {
	return cls.hashBase && m.Owner != nil && m.Owner.RubyName == "Enumerable" && cls.ownEachSeen(m)
}

// enumerableOwn is Enumerable's method where the prelude gives the container one of its own that MRI's leaves to
// Enumerable (Array#each_with_index), for a cls with its own each; nil otherwise.
func (cls *Class) enumerableOwn(e entry) *entry {
	if !cls.hashBase || e.Owner != cls.embedder().Super || !cls.ownEachSeen(e.M) {
		return nil
	}
	for _, inc := range e.Owner.Includes {
		if inc.Mod == nil || inc.Mod.RubyName != "Enumerable" {
			continue
		}
		own := inc.Mod.lookup(e.M.Name)
		if own == nil {
			return nil
		}
		env := map[string]Type{}
		for i, p := range inc.Mod.TypeParams {
			if i < len(inc.Args) {
				env[p] = inc.Args[i]
			}
		}
		return &entry{M: own.M, Owner: own.Owner, Env: composeEnv(own.Env, env), Entry: e.Entry}
	}
	return nil
}

// ownEachSeen reports that m goes through each in MRI, and that cls or a superclass below the container defines each.
func (cls *Class) ownEachSeen(m *Method) bool {
	top := cls.embedder()
	if !leftToEnumerable(enumOwned[top.Super.RubyName], m.Name) {
		return false
	}
	for k := cls; k != nil && k != top.Super; k = k.Super {
		if writtenEach(k.Methods["each"]) {
			return true
		}
	}
	return false
}

// writtenEach reports an each the program or a gem wrote, not the container's own in a family's slot (concurrent-ruby's
// Set, a subclass of a Set subclass).
func writtenEach(m *Method) bool { return m != nil && m.File != nil && !m.File.isPrelude() }

// leftToEnumerable reports name among owned. An overload's name (`__min_by_1`) is the longest Enumerable name it starts
// with; the prelude's other helpers (`__fold_pairs`, inject over pairs) all go through each.
func leftToEnumerable(owned map[string]bool, name string) bool {
	rest, over := strings.CutPrefix(name, "__")
	if !over {
		return owned[name]
	}
	base := ""
	for _, set := range enumOwned {
		for o := range set {
			if b := overloadBase(o); len(o) > len(base) && (rest == b || strings.HasPrefix(rest, b+"_")) {
				base = o
			}
		}
	}
	if base == "" {
		return !strings.HasPrefix(rest, "to_a") && !strings.HasPrefix(rest, "include_q")
	}
	return owned[base]
}

// ownEachArm is a type switch's case for the objects of every container subclass with its own each.
type ownEachArm struct {
	head ast.Expr
	fn   string // the method that answers an Enumerator over that each
}

// ownEachArms are the cases an untyped receiver's name needs before the container's: name goes through each.
func (c *Compiler) ownEachArms(name string) []ownEachArm {
	var out []ownEachArm
	for _, base := range []string{"Hash", "Array", "Set"} {
		if name != "each" && !enumOwned[base][name] {
			continue
		}
		for _, cls := range c.classList {
			if c.ownsEach(cls) && cls.embedder().Super.RubyName == base {
				out = append(out, ownEachArm{head: goExpr("interface{ _OwnEach" + base + "() *Enumerator[any] }"), fn: "_OwnEach" + base})
				break
			}
		}
	}
	return out
}

// ownsEach reports a program's or gem's subclass of a container, or a class below one, with an each of its own.
func (c *Compiler) ownsEach(cls *Class) bool {
	if !cls.hashBase || cls.metaOf != nil || cls.File == nil || cls.File.isPrelude() || cls.embedder().Super == nil {
		return false
	}
	e := cls.lookup("each")
	return e != nil && enumOwned[cls.embedder().Super.RubyName] != nil && writtenEach(e.M)
}

// emitOwnEach is that method of cls.
func (c *Compiler) emitOwnEach(cls *Class, recv string) {
	if !c.ownsEach(cls) || cls.lookup("each").Owner != cls && !cls.family {
		return
	}
	x := ast.Expr(id("x"))
	if cls.embedder().Super.RubyName == "Hash" {
		x = methodCall(x, "_ToAny")
	}
	seq := goCall("rbSeq", "", seqLit("(y func(any))", callOf(methodCall(id("self"), "Each"), lineLit("(x "+c.ownEachElem(cls)+") bool", exprS(callOf(id("y"), x)), retX(leaf("true"))))))
	c.declTight(c.funcOf("(self "+recv+")", "_OwnEach"+cls.embedder().Super.RubyName, "", "", "*Enumerator[any]",
		retX(goCall("rbEnumOf", "[any]", seq, id("nil"), strLit("each"), id("nil"), id("nil")))), false)
}

// ownEachElem is the Go type of what cls's Each yields.
func (c *Compiler) ownEachElem(cls *Class) string {
	if cls.embedder().Super.RubyName != "Hash" {
		return "any"
	}
	self := TClass{C: cls}
	for _, p := range cls.TypeParams {
		self.Args = append(self.Args, TVar{Name: p})
	}
	inner, _ := containerInst(self)
	return "Tuple2[any, " + c.goType(inner.Args[1]) + "]"
}
