package compiler

import (
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A subclass of a core class that is its own Go type (StringIO, String, Array) embeds the core value, and where the core
// class is expected it is that value: `[StringIO.new, MyIO.new]` holds two StringIOs, and a call there runs the core
// method, not the subclass's (decision 614). Both ends are noted here, and a call that may miss an override warns.

// baseCall is a call whose receiver is typed as a core class.
type baseCall struct {
	file *File
	node parser.Node
	base *Class
	name string
}

// noteHeldAsBase records that a value of sub becomes its core value.
func (f *fctx) noteHeldAsBase(sub *Class) {
	if f.pass != 2 || f.quiet != 0 {
		return
	}
	if f.c.heldAsBase == nil {
		f.c.heldAsBase = map[*Class]bool{}
	}
	f.c.heldAsBase[sub] = true
}

// noteBaseCall records a call of name on a core class a subclass overrides it in.
func (f *fctx) noteBaseCall(n parser.Node, recv Type, name string) {
	tc, ok := stripOpt(recv).(TClass)
	if f.pass != 2 || f.quiet != 0 || f.f.isPrelude() || n == nil || !ok || tc.C.GoType == "" || len(tc.C.Subclasses) == 0 {
		return
	}
	if f.c.overriddenBelow(tc.C, name) {
		f.c.baseCalls = append(f.c.baseCalls, baseCall{f.f, n, tc.C, name})
	}
}

// overriddenBelow reports that a class of the program's below base has its own name: a gem's Hash subclass would warn at every h[k].
func (c *Compiler) overriddenBelow(base *Class, name string) bool {
	return c.baseOverrides.get(c, mixedKey{base, name}, func() bool {
		return slices.ContainsFunc(c.inheritors(base)[1:], func(k *Class) bool { return k.Methods[name] != nil && c.userFile(k.File) })
	})
}

// warnBaseCalls warns of each noted call that may be on a subclass's value held as the core one.
func (c *Compiler) warnBaseCalls() {
	for _, b := range c.baseCalls {
		for _, k := range c.inheritors(b.base)[1:] {
			if c.heldAsBase[k] && k.Methods[b.name] != nil && c.userFile(k.File) {
				c.warn(b.file, b.node, "%s here is %s's own: %s's is not called on one held as a %s (decision 614)", b.name, b.base.RubyName, k.RubyName, b.base.RubyName)
				break
			}
		}
	}
}
