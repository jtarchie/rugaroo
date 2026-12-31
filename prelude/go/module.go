//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type rbConst struct {
	name      string
	value     any
	inherited bool // from a superclass; `inherit = false` skips it
}

type rbModule interface {
	_Desc() *rbClassDesc
	Name() String
}

// rbClassDesc is a class object's generated metadata: one static value per class behind one `_Desc` method, where
// each piece was a method of its own on every class object (decision 506). Only its reader selects a field, and the
// pruner drops an unselected field from every literal, so the tables (and every class they name) stay only in
// programs that reflect (decision 49).
type rbClassDesc struct {
	descKind                    string // "class" or "module", for messages
	descID                      int    // the class it describes (decision 82); -1 for Module's and Class's own instances
	descAll                     bool   // every value is an instance: Object, Kernel, BasicObject
	descAncestors               []any
	descLatent                  []any // run-time includes boot saw (decision 331)
	descDescendants             []any // definition order
	descSubclasses              []any // newest first
	descSuperclass              any
	descMethods                 []rbConst
	descPrivateMethods          []rbConst
	descProtectedMethods        []rbConst
	descSingletonMethods        []rbConst
	descPrivateSingletonMethods []rbConst
	descTempName                string // an anonymous module's set_temporary_name
}

// rbDescOf is a class object's descriptor, or nil for any other value.
func rbDescOf(m any) *rbClassDesc {
	if t, ok := m.(interface{ _Desc() *rbClassDesc }); ok {
		return t._Desc()
	}
	return nil
}

// rbUnnamed reports a module no constant names: its name is the place it was made, or a temporary one.
func rbUnnamed(m ModuleI) bool {
	return rbDescOf(m).descTempName != "" || strings.HasPrefix(string(m.Name()), "#<")
}

// rbIsModuleObj reports whether m is a module's object (not a class's).
func rbIsModuleObj(m any) bool {
	d := rbDescOf(m)
	return d != nil && d.descKind == "module"
}

// rbAncestorsOf is Module#ancestors' generated list; false for a value that has none (not a class object, or a
// Module.new one). The list is shared: a caller copies before changing it.
func rbAncestorsOf(m any) ([]any, bool) {
	d := rbDescOf(m)
	if d == nil || d.descID < 0 {
		return nil, false
	}
	if d.descLatent != nil {
		return rbActiveAncestors(m, d), true
	}
	return d.descAncestors, true
}

// rbModuleSpaceship is Module#<=>: -1 when other is an ancestor, 1 when a descendant, 0 for itself, nil for an
// unrelated module or anything else. Go code reaches it here (rbCmpFailed): a class object has no Go method for it.
func rbModuleSpaceship(self, other any) rbOpt[Integer] {
	o, ok := rbAncestorsOf(other)
	t, ok2 := rbAncestorsOf(self)
	if !ok || !ok2 {
		return rbOpt[Integer]{}
	}
	if rbIdentical(self, other) {
		return rbSome(Integer(0))
	}
	for _, k := range t {
		if rbIdentical(k, other) {
			return rbSome(Integer(-1))
		}
	}
	for _, k := range o {
		if rbIdentical(k, self) {
			return rbSome(Integer(1))
		}
	}
	return rbOpt[Integer]{}
}

// rbMethodNames is a generated method-name table as Symbols, the inherited ones left out unless inherit.
func rbMethodNames(table []rbConst, inherit bool) *Array[Symbol] {
	out := &Array[Symbol]{}
	for _, m := range table {
		if inherit || !m.inherited {
			out.s = append(out.s, Symbol(m.name))
		}
	}
	return out
}

// rbConstTable is a class object's generated constant table. Only constant reflection asks for
// it, and no generated interface declares it, so the pruner keeps the tables (and every class
// they name) only in programs that reflect (decision 49).
type rbConstTable interface{ _Consts(name string) []rbConst }

func rbConstName(name any) string {
	switch n := rbUnbox(name).(type) { // a String? held untyped arrives boxed (liquid's `send(method, *args)` with a filter name)
	case Symbol:
		return string(n)
	case String:
		return string(n)
	}
	panic(NewTypeError(Ref(rbInspect(name) + " is not a symbol nor a string")))
}

func rbConstFind(m rbModule, name string, inherit bool) (any, bool) {
	for _, c := range m.(rbConstTable)._Consts(name) {
		if c.name == name && (inherit || !c.inherited) {
			if p, ok := c.value.(rbEvalConst); ok { // a class a string eval defines: there once that eval has run (decision 324)
				if !*p.defined {
					return nil, false
				}
				return p.value, true
			}
			return c.value, true
		}
	}
	return nil, false
}

// rbEvalConst is a constant table's entry for a class a string eval defines at run time (bindata's Int and BitField
// classes): MRI has no such constant until the eval runs, so const_defined? is false and const_get reaches const_missing.
type rbEvalConst struct {
	defined *bool
	value   any
}

// rbConstMissingHook calls a module's const_missing (bindata's IntFactory); set when the program defines one.
var rbConstMissingHook func(m rbModule, name string) (any, bool)

// rbConstRead reads a constant that code may reach before main assigns
// it; MRI raises NameError there.
func rbConstRead[T any](set bool, v T, name string) T {
	if !set {
		panic(NewNameError(Ref(String("uninitialized constant " + name))))
	}
	return v
}

// MRI's rule: uppercase first letter, then identifier (or any non-ASCII) characters.
func rbIsConstName(s string) bool {
	for i, r := range s {
		switch {
		case i == 0:
			if !unicode.IsUpper(r) && !unicode.IsTitle(r) {
				return false
			}
		case r < utf8.RuneSelf && r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r):
			return false
		}
	}
	return s != ""
}

// rbConstResolve walks an "A::B" path from m; the first segment also
// falls back to the top level, as Module#const_get does. Errors are
// raised segment by segment, in MRI's order. On a miss it returns the
// NameError message.
func rbConstResolve(m rbModule, name any, inherit bool) (any, string) {
	return rbConstLookup(m, name, inherit, true)
}

// rbConstLookup is rbConstResolve; missing says whether an absent name reaches const_missing (const_get) or not
// (const_defined?, as MRI's).
func rbConstLookup(m rbModule, name any, inherit, missing bool) (any, string) {
	var parts []string
	var path string
	switch n := rbUnbox(name).(type) {
	case Symbol:
		path = string(n)
		parts = []string{path}
	case String:
		path = string(n)
		rest := path
		if len(rest) > 2 && strings.HasPrefix(rest, "::") {
			rest, m = rest[2:], Object_class
		}
		parts = strings.Split(rest, "::")
	default:
		what := string(rbInspect(name))
		if _, ok := name.(Boolean); !ok && name != nil {
			what = rbClassName(name)
		}
		panic(NewTypeError(Ref(String("no implicit conversion of " + what + " into String"))))
	}
	var val any
	for i, p := range parts {
		if p == "" || strings.Contains(p, ":") || (i == len(parts)-2 && parts[i+1] == "") {
			panic(NewNameError(Ref(String("wrong constant name " + path))))
		}
		if i > 0 {
			next, ok := val.(rbModule)
			if !ok {
				panic(NewTypeError(Ref(String(path + " does not refer to class/module"))))
			}
			m = next
		}
		if !rbIsConstName(p) {
			panic(NewNameError(Ref(String("wrong constant name " + p))))
		}
		v, ok := rbConstFind(m, p, inherit)
		if !ok && i == 0 && inherit {
			v, ok = rbConstFind(Object_class, p, true)
		}
		if !ok && missing && rbConstMissingHook != nil {
			v, ok = rbConstMissingHook(m, p)
		}
		if !ok {
			if owner := string(m.Name()); owner != "Object" {
				return nil, "uninitialized constant " + owner + "::" + p
			}
			return nil, "uninitialized constant " + p
		}
		val = v
	}
	return val, ""
}

// rbIsInstanceOf is Module#===, and is_a? with a class value: the class's ID in the value's ancestry (decision 76).
func rbIsInstanceOf(k, v any) bool {
	d := rbDescOf(rbUnbox(k))
	if d == nil {
		panic(NewTypeError(Ref(String("class or module required"))))
	}
	return d.descAll || d.descID >= 0 && rbKindOf(v, d.descID)
}

// rbRescueModule is k, what a rescue clause computed to match with: MRI takes only a class or module there.
func rbRescueModule(k any) any {
	k = rbUnbox(k)
	if _, ok := k.(ModuleI); !ok {
		panic(NewTypeError(Ref(String("class or module required for rescue clause"))))
	}
	return k
}

// rbDescendants is a class object's generated descendant list, in definition order.
func rbDescendants(k any) []any {
	return rbDescOf(k).descDescendants
}

// rbClassVarRead is a class variable first assigned in a method, read
// before any assignment ran: MRI's NameError.
func rbClassVarRead[T any](set bool, v T, name, owner string) T {
	if !set {
		panic(NewNameError(Ref(String("uninitialized class variable " + name + " in " + owner))))
	}
	return v
}

// rbModuleCmp is a class or module's <, <=, > or >= (decision 255): self below other when other is among self's
// ancestors, above when self is among other's; true or false when related, nil when not, TypeError for a non-module.
// orEqual is <= and >=; above is > and >=.
func rbModuleCmp(self, other any, above, orEqual bool) *Boolean {
	if rbDescOf(other) == nil {
		panic(NewTypeError(Ref(String("compared with non class/module"))))
	}
	if above {
		self, other = other, self
	}
	anc := func(m any) []any {
		all, _ := rbAncestorsOf(m)
		return all
	}
	switch {
	case self == other:
		return Ref(Boolean(orEqual))
	case slices.Contains(anc(self), other):
		return Ref(Boolean(true))
	case slices.Contains(anc(other), self):
		return Ref(Boolean(false))
	}
	return nil
}

// rbActiveAncestors is a class object's ancestors without the latent includes (decision 331) its own include calls
// have not made yet. ponytail: a subclass object sees its parent's latent includes only once it includes them itself.
func rbActiveAncestors(self any, d *rbClassDesc) []any {
	on, _ := rbIvarGet(self, Symbol("@__rugaroo_included")).(*Array[any])
	out := make([]any, 0, len(d.descAncestors))
	for _, k := range d.descAncestors {
		if slices.Contains(d.descLatent, k) && (on == nil || !slices.Contains(on.s, k)) {
			continue
		}
		out = append(out, k)
	}
	return out
}

// rbIncludeAtRun is Module#include called at run time (decision 331): a latent include boot saw becomes visible to
// include? and ancestors on this class object; a module the class already has is MRI's no-op; any other is a module
// the closed world cannot add, so it raises.
func rbIncludeAtRun(self, mod any) {
	if d := rbDescOf(self); d != nil && slices.Contains(d.descLatent, mod) {
		on, _ := rbIvarGet(self, Symbol("@__rugaroo_included")).(*Array[any])
		if on == nil {
			on = &Array[any]{}
		}
		if !slices.Contains(on.s, mod) {
			on.s = append(on.s, mod)
		}
		rbIvarSet(self, Symbol("@__rugaroo_included"), on)
		return
	}
	if all, _ := rbAncestorsOf(self); slices.Contains(all, mod) {
		return
	}
	panic(NewNotImplementedError(Ref(String("rugaroo: " + rbClassName(mod) + " is included at run time where the traced run did not include it (decision 331)"))))
}

// rbSetTemporaryName is Module#set_temporary_name, called directly: as a method, every class object would carry it.
func rbSetTemporaryName(mod, name any) any {
	m, ok := mod.(ModuleI)
	if !ok {
		panic(rbNoMethod("set_temporary_name", mod, false))
	}
	var s String
	if name != nil {
		s = rbAs[String](name, "String")
	}
	switch {
	case !rbUnnamed(m):
		panic(NewRuntimeError(Ref(String("can't change permanent name"))))
	case name != nil && s == "":
		panic(NewArgumentError(Ref(String("empty class/module name"))))
	case rbConstPath(string(s)):
		panic(NewArgumentError(Ref(String("the temporary name must not be a constant path to avoid confusion"))))
	}
	rbDescOf(m).descTempName = string(s)
	return mod
}

// rbDeprecateConstant is Module#deprecate_constant without the warning: its module.
func rbDeprecateConstant(mod any, _ ...any) any {
	if _, ok := mod.(ModuleI); !ok {
		panic(rbNoMethod("deprecate_constant", mod, false))
	}
	return mod
}

func rbConstPath(s string) bool {
	for part := range strings.SplitSeq(s, "::") {
		if part == "" || !unicode.IsUpper([]rune(part)[0]) || strings.ContainsFunc(part, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			return false
		}
	}
	return true
}

// rbRunClassReady checks a class `Class.new(k)` made before its first object: the modules boot saw it end with are in, as
// its object has their methods (decision 616).
func rbRunClassReady(k any) {
	on, _ := rbIvarGet(k, Symbol("@__rugaroo_included")).(*Array[any])
	for _, mod := range rbDescOf(k).descLatent {
		if on == nil || !slices.Contains(on.s, mod) {
			panic(NewNotImplementedError(Ref(String("rugaroo: an object of " + rbClassName(k) + " is made before it includes " + rbClassName(mod) + ", as the traced run did (decision 616)"))))
		}
	}
}

// rbNoRunClass is a `Class.new(k)` of a class boot never saw there.
func rbNoRunClass(k any, site string) any {
	return NewNotImplementedError(Ref(String("rugaroo: Class.new(" + rbDescribe(k) + ") at " + site + " makes a class the traced run did not make, or made with different modules (decision 616)")))
}

// rbExtendAtRun is Module#extend called at run time: a no-op for a class that has mod, else an error, as the closed
// world cannot add it.
func rbExtendAtRun(self, mod any) {
	if !rbIsInstanceOf(mod, self) {
		panic(NewNotImplementedError(Ref(String("rugaroo: " + rbClassName(self) + " is extended at run time with a module the traced run did not extend it with (decision 612)"))))
	}
}

// rbNilAny is nil itself for a NilClass-typed value, which Go holds as a typed nil pointer (decision 331).
func rbNilAny[T any](_ T) any { return nil }

// rbPtrAny boxes a leaf class's *C (decision 359): a nil one (a gem's sig that did not hold) is Ruby's nil, not a typed nil pointer.
func rbPtrAny[T any](p *T) any {
	if p == nil {
		return nil
	}
	return p
}

// rbRescueMissing is a rescue clause naming a constant no loaded file defines: MRI reads it when an exception reaches
// the clause, and raises NameError (decision 444).
func rbRescueMissing(name string) bool {
	panic(NewNameError(Ref(String("uninitialized constant " + strings.TrimPrefix(name, "::")))))
}
