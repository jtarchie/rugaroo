package compiler

import (
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A gem's registry, `@@parsers = {}` in a class body that methods fill, starts with no element type. A class variable is
// reached by its name alone, so when every use of it calls the container and none lets it go, the type graph sees every
// store, and the elements have their type (decision 641).

// openClassVars are the gems' class variables whose element types the type graph finds, by RubyName.
func (c *Compiler) openClassVars() map[string]*Const {
	if c.openCvars != nil {
		return c.openCvars
	}
	c.openCvars = map[string]*Const{}
	names := map[string][]*Const{}
	for _, k := range c.constList {
		name := k.cvarName()
		if name == "" && k.File != nil && !k.File.isPrelude() { // a constant: reached by its name alone too (decision 671)
			name = shortConst(k.RubyName)
		} else if !c.gemFile(k.File) {
			continue
		}
		if name != "" && k.ann == "" && !k.inMethod && k.first == nil && isEmptyBrackets(k.Value) && c.sigConst(k) == nil {
			names[name] = append(names[name], k)
		}
	}
	if len(names) == 0 {
		return c.openCvars
	}
	for _, f := range c.files {
		if f.isPrelude() || f.Root == nil {
			continue
		}
		for name := range escapingClassVars(f.Root) {
			delete(names, name)
		}
	}
	for _, ks := range names {
		for _, k := range ks {
			c.openCvars[k.RubyName] = k
		}
	}
	return c.openCvars
}

// cvarName is the @@name k is, "" for a constant.
func (k *Const) cvarName() string {
	for i := len(k.RubyName) - 1; i > 0; i-- {
		if k.RubyName[i] == '@' && k.RubyName[i-1] == '@' {
			return k.RubyName[i-1:]
		}
	}
	return ""
}

// isEmptyBrackets reports `{}` or `[]`.
func isEmptyBrackets(n parser.Node) bool {
	_, call := n.(*parser.CallNode)
	return !call && isEmptyLit(n)
}

// cvarReads answer something other than the container, so it stays the class variable's alone.
var cvarReads = setOf("[]", "key?", "has_key?", "include?", "member?", "fetch", "dig", "size", "length", "count", "empty?", "any?", "keys",
	"values", "first", "last", "map", "[]=", "store", "delete")

// cvarSelfReturning answer the container, so they are taken only where a statement drops their value.
var cvarSelfReturning = setOf("<<", "push", "append", "each", "each_pair", "each_key", "each_value", "clear")

// escapingClassVars are the class variables under root with a use the type graph cannot follow: read as a value, a call
// that may answer the container, or a write of anything but `{}` or `[]`.
func escapingClassVars(root parser.Node) map[string]bool {
	followed := map[parser.Node]bool{}
	out := map[string]bool{}
	walkNode(root, func(n parser.Node) (bool, bool) {
		if body, ok := n.(*parser.StatementsNode); ok {
			for i, s := range body.Body {
				if call, ok := s.(*parser.CallNode); ok && i < len(body.Body)-1 && cvarSelfReturning[call.Name] {
					followed[call.Receiver] = true
				}
			}
		}
		if call, ok := n.(*parser.CallNode); ok && cvarReads[call.Name] {
			followed[call.Receiver] = true
		}
		name, write := classVarUse(n)
		if name == "" {
			name, write = constUse(n)
		}
		switch {
		case name == "":
		case write:
			if !emptyBracketsWrite(n) {
				out[name] = true
			}
		case !followed[n]:
			out[name] = true
		}
		return false, true
	})
	return out
}

// emptyBracketsWrite reports `@@x = {}`, `X = []` and the like.
func emptyBracketsWrite(n parser.Node) bool {
	switch w := n.(type) {
	case *parser.ClassVariableWriteNode:
		return isEmptyBrackets(w.Value)
	case *parser.ConstantWriteNode:
		return isEmptyBrackets(w.Value)
	case *parser.ConstantPathWriteNode:
		return isEmptyBrackets(w.Value)
	}
	return false
}

// shortConst is the last name of A::B::C.
func shortConst(name string) string {
	return name[strings.LastIndex(name, ":")+1:]
}

// constUse is the constant n reads or writes by its last name, "" when it does neither. A Symbol or String of a
// constant's name counts as a read no call follows: `const_get(:X)` answers the container.
func constUse(n parser.Node) (name string, write bool) {
	switch n := n.(type) {
	case *parser.ConstantReadNode:
		return n.Name, false
	case *parser.ConstantPathNode:
		if n.Name != nil {
			return *n.Name, false
		}
	case *parser.ConstantWriteNode:
		return n.Name, true
	case *parser.ConstantPathWriteNode:
		if n.Target != nil && n.Target.Name != nil {
			return *n.Target.Name, true
		}
	case *parser.ConstantTargetNode:
		return n.Name, true
	case *parser.ConstantOperatorWriteNode:
		return n.Name, true
	case *parser.ConstantOrWriteNode:
		return n.Name, true
	case *parser.ConstantAndWriteNode:
		return n.Name, true
	case *parser.SymbolNode:
		return shortConst(n.Unescaped.Value), false
	case *parser.StringNode:
		return shortConst(n.Unescaped.Value), false
	}
	return "", false
}

// cvarSlot is the slot of @@name in m's body: the class variable's own where its elements are inferred, else its name's.
func (g *typeGraph) cvarSlot(m *Method, name string) string {
	if k := g.c.openClassVar(m.Owner, m.Scope, name); k != nil {
		return "k:" + k.RubyName
	}
	return "cv:" + name
}

// openClassVar is @@name from owner's code where its elements are inferred, else nil.
func (c *Compiler) openClassVar(owner *Class, lex []*Class, name string) *Const {
	open := c.openClassVars()
	if len(open) == 0 {
		return nil
	}
	k := c.classVarFrom(owner, lex, name)
	if k == nil {
		return nil
	}
	return open[k.RubyName]
}

// cvarElems are the elements a store gives a class variable, untyped where the gem's Go could not hold the type: a class
// of the program's own (decision 636), a class object, a Proc or a mutable String.
func (g *typeGraph) cvarElems(args []Type) []Type {
	out := make([]Type, len(args))
	for i, t := range args {
		out[i] = t
		if holdsFunc(t) || holdsStrBuf(t) || typeHolds(t, inUnions|inProcs, func(t Type) bool { return g.ownClass(t) || isClassObject(t) }) {
			out[i] = TAny{}
		}
	}
	return out
}

// classVars is the type of each open class variable something typed.
func (g *typeGraph) classVars() typeMap[string] {
	var out typeMap[string]
	for name := range g.c.openClassVars() {
		t := g.read("k:" + name)
		if t == nil || isAny(t) || isOpt(t) || !complete(t) || holdsUnknown(t) {
			continue
		}
		if out == nil {
			out = typeMap[string]{}
		}
		out[name] = t
	}
	return out
}

// classVarType is the type the last solve gave k, nil with none.
func (c *Compiler) classVarType(k *Const) Type {
	if !c.round && !c.inferDone && c.infer == nil && k.cvarName() == "" && c.openClassVars()[k.RubyName] == k {
		panic(needInfer{}) // an empty constant's elements come from the type graph: solve it, as a parameter typed from use does
	}
	if c.infer == nil || c.infer.ClassVars[k.RubyName] == nil || c.openClassVars()[k.RubyName] == nil {
		return nil
	}
	t := c.rehome(c.infer.ClassVars[k.RubyName])
	if isAny(t) {
		return nil
	}
	return t
}
