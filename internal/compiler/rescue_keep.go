package compiler

import (
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// quietReads are the core methods that read an exception without handing it on or asking for its backtrace.
var quietReads = map[string]bool{"message": true, "to_s": true, "class": true, "inspect": true, "detailed_message": true}

// clauseKeeps reports a rescue clause after which something can still ask for the exception's backtrace, so that it is recorded
// (decision 343). It is not for `=> e` where the method only reads e (`e.message`, `"#{e}"`, an attribute) and the program has no
// other way to the exception.
func (f *fctx) clauseKeeps(rc *parser.RescueNode) bool {
	if readsErrorInfo(rc.Statements) {
		return true
	}
	if rc.Reference == nil {
		return false
	}
	e, ok := rc.Reference.(*parser.LocalVariableTargetNode)
	if !ok || f.f.isPrelude() || f.f.Root == nil || f.c.holdsRaised() {
		return true
	}
	if rc.Statements != nil && anyNode(rc.Statements, func(x parser.Node) bool { // a re-raise, or the cause of another
		c, call := x.(*parser.CallNode)
		return call && isRaise(c.Name)
	}) {
		return true
	}
	scope := parser.Node(f.f.Root)
	if f.m != nil && f.m.Node != nil && f.m.Node.Body != nil {
		scope = f.m.Node.Body
	}
	return f.c.handsOn(scope, e.Name)
}

func isRaise(name string) bool { return name == "raise" || name == "fail" }

// handsOn reports a use of the local name under n other than a quiet read.
func (c *Compiler) handsOn(n parser.Node, name string) bool {
	reads := func(x parser.Node) bool {
		r, ok := x.(*parser.LocalVariableReadNode)
		return ok && r.Name == name
	}
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.LocalVariableReadNode:
			return x.Name == name, false
		case *parser.LocalVariableOrWriteNode:
			return x.Name == name, true
		case *parser.LocalVariableAndWriteNode:
			return x.Name == name, true
		case *parser.LocalVariableOperatorWriteNode:
			return x.Name == name, true
		case *parser.EmbeddedStatementsNode:
			if x.Statements != nil && len(x.Statements.Body) == 1 && reads(x.Statements.Body[0]) {
				return !c.readsQuietly("to_s"), false
			}
		case *parser.CallNode:
			if x.Name == "binding" && x.Receiver == nil {
				return true, false
			}
			if x.Receiver != nil && reads(x.Receiver) {
				return x.Block != nil || len(callArgs(x)) > 0 || !c.readsQuietly(x.Name), false
			}
		}
		return false, true
	})
}

// readsQuietly reports whether name, called on any exception of the program, is an attribute or one of quietReads as core defines it.
func (c *Compiler) readsQuietly(name string) bool {
	exc, found := c.classes["Exception"], quietReads[name]
	for _, k := range c.classes {
		if k == exc || !k.isSubclassOf(exc) {
			continue
		}
		e := k.lookup(name)
		switch {
		case e == nil: // NoMethodError, or Object's class
		case e.M.Kind == kindAttrReader:
			found = true
		case e.M.File == nil || !e.M.File.isPrelude() || !quietReads[name]:
			return false
		}
	}
	return found
}

// holdsRaised reports a program in which something besides a rescue clause may hold an exception that was raised: $! or a cause is read,
// a thread keeps what ended it, an object is raised that was made elsewhere, or an exception class passes its self on.
func (c *Compiler) holdsRaised() bool {
	return c.raisedHeld.get(func() bool {
		if c.tracksErrinfo() {
			return true
		}
		exc := c.classes["Exception"]
		for _, k := range c.classes {
			if !k.isSubclassOf(exc) {
				continue
			}
			for _, m := range k.Methods {
				if m.File != nil && !m.File.isPrelude() && m.Node != nil && anyNode(m.Node, func(x parser.Node) bool { _, self := x.(*parser.SelfNode); return self }) {
					return true
				}
			}
		}
		for _, file := range c.allCode() {
			if c.fileHoldsRaised(file) {
				return true
			}
		}
		return false
	})
}

func (c *Compiler) fileHoldsRaised(file *File) bool {
	caught, written := map[string]bool{}, map[string]bool{}
	var raised []string
	held := anyNode(file.Root, func(x parser.Node) bool {
		switch x := x.(type) {
		case *parser.RescueNode:
			if e, ok := x.Reference.(*parser.LocalVariableTargetNode); ok {
				caught[e.Name] = true
			}
		case *parser.LocalVariableWriteNode:
			written[x.Name] = true
		case *parser.SymbolNode:
			return isRaise(x.Unescaped.Value)
		case *parser.ConstantReadNode:
			return x.Name == "Thread" || x.Name == "Ractor"
		case *parser.CallNode:
			if !isRaise(x.Name) {
				return false
			}
			args := callArgs(x)
			if len(args) == 0 {
				return false
			}
			if e, ok := args[0].(*parser.LocalVariableReadNode); ok && len(args) == 1 {
				raised = append(raised, e.Name)
				return false
			}
			return !c.raisesFresh(args[0])
		}
		return false
	})
	for _, n := range raised { // `raise e` of a clause's own e, which that clause records
		held = held || !caught[n] || written[n]
	}
	return held
}

// raisesFresh reports a raise's first argument that makes the exception there: a message, a class or its new.
func (c *Compiler) raisesFresh(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.StringNode, *parser.InterpolatedStringNode, *parser.KeywordHashNode:
		return true
	case *parser.ConstantReadNode:
		return c.namesClass(n.Name)
	case *parser.ConstantPathNode:
		return n.Name != nil && c.namesClass(*n.Name)
	case *parser.CallNode:
		return n.Name == "new"
	}
	return false
}

// namesClass reports whether every thing the program calls by this last name is a class, no constant that holds an exception.
func (c *Compiler) namesClass(name string) bool {
	last := func(n string) bool { return n == name || strings.HasSuffix(n, "::"+name) }
	for _, k := range c.constList {
		if last(k.RubyName) {
			return false
		}
	}
	for _, k := range c.classes {
		if last(k.RubyName) {
			return true
		}
	}
	return false
}
