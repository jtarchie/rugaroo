package compiler

import (
	"go/ast"
	"maps"
	"slices"
	"strings"
)

// anyViewClasses are the generic classes that only read through their elements' sequence. A wrapper of one is a free
// function, compiled for the element types the program's own values have (noteAnyViewed); any other instantiation, which
// only generic code names, answers as its `[any]` view (decision 302). Array and Hash have views of their own
// (prelude/go/view.go); a Set or Queue would copy its elements for each call.
var anyViewClasses = map[string]bool{"Range": true, "Enumerator": true}

// anyViewNames answer something new, or the receiver (rbAnyViewOut gives back the typed one). Left out: what reads or
// sets the object's own state (dup, freeze, next, rewind), what compares a value as the element type (==, eql?, ===,
// include?), and size, which is too cheap on an Array for one more arm before its own (as to_h on a Hash).
var anyViewNames = map[string]bool{
	"all?": true, "any?": true, "chain": true, "compact": true, "count": true, "cycle": true, "detect": true, "drop": true, "drop_while": true,
	"each": true, "each_cons": true, "each_entry": true, "each_slice": true, "each_with_index": true, "each_with_object": true,
	"entries": true, "filter": true, "find": true, "find_all": true, "find_index": true, "first": true, "grep": true, "grep_v": true,
	"hash": true, "inject": true, "inspect": true, "last": true, "max": true, "max_by": true, "min": true, "min_by": true, "minmax": true, "none?": true, "one?": true,
	"reduce": true, "reject": true, "reverse_each": true, "select": true, "sort": true, "sort_by": true, "sum": true,
	"take": true, "take_while": true, "to_a": true, "to_s": true, "uniq": true,
}

// noteAnyViewed records the element type of a Range or Enumerator an expression answers, so its wrappers are compiled
// for that type; a Range's or Set's elements are also those of the Enumerator its blockless methods answer.
func (c *Compiler) noteAnyViewed(t Type) {
	if o, ok := t.(TOpt); ok {
		t = o.Elem
	}
	tc, ok := t.(TClass)
	if !ok || len(tc.Args) != 1 || c.quietTypes || !anyViewClasses[tc.C.Name] && tc.C.Name != "Set" || mentionsVar(tc.Args[0]) {
		return
	}
	c.quietTypes = true // only the name: nothing here makes the program need the type
	elem := c.goType(tc.Args[0])
	c.quietTypes = false
	for _, name := range []string{tc.C.Name, "Enumerator"} {
		if c.anyViewElems[name] == nil {
			if c.anyViewElems == nil {
				c.anyViewElems = map[string]map[string]bool{}
			}
			c.anyViewElems[name] = map[string]bool{}
		}
		c.anyViewElems[name][elem] = true
	}
}

// noteDynViewed records the Enumerators a struct class's own blockless methods answer (`__each_with_index_enum` of a
// Struct's untyped elements), as a dynamic call makes those, not an expression, and, where generic code makes a Range
// no expression names the type of, the Ranges of a class with a succ, which a view cannot step.
func (c *Compiler) noteDynViewed() {
	for _, cls := range c.classList {
		if c.anyViewTVar && !cls.IsModule && !cls.universal && cls.metaOf == nil && len(cls.TypeParams) == 0 && cls.lookup("succ") != nil {
			c.noteAnyViewed(TClass{C: c.classes["Range"], Args: []Type{TClass{C: cls}}}) // a view has no typed succ to step with
		}
		if cls.IsModule || cls.universal || !cls.isStruct() || cls.metaOf != nil || len(cls.TypeParams) > 0 || cls.lookup("each") == nil {
			continue
		}
		for _, e := range cls.methodSet() {
			if strings.HasSuffix(e.M.Name, "_enum") && len(e.M.Params) == 0 && e.M.Ret != nil {
				c.noteAnyViewed(subst(e.M.Ret, e.Env))
			}
		}
	}
}

func (c *Compiler) anyViewed(w dynWrapper, name string) bool {
	return anyViewClasses[w.cls.Name] && anyViewNames[name] && !w.private && w.e.M.File != nil && w.e.M.File.isPrelude() && !c.dynAsserted(name)
}

// anyViewCases emits the wrappers of ws as free functions and answers the cases of a dispatcher's receiver switch (over r)
// that call them: typed for the element types noted, view for the `[any]` view of any other. A case waits for its types as
// any type-switch case does, so a program without an Enumerator keeps none of it.
func (c *Compiler) anyViewCases(ws []dynWrapper, name string) (typed []ast.Stmt, view ast.Stmt) {
	recv, args, r, v := id("recv"), id("args"), id("r"), id("v")
	views := make([]ast.Stmt, 0, len(ws)+1)
	for _, w := range ws {
		cls := w.cls
		if !c.anyViewOut[cls] {
			if c.anyViewOut == nil {
				c.anyViewOut = map[*Class]bool{}
			}
			c.anyViewOut[cls] = true
			c.decl(funcOf("(self "+c.recvType(cls)+")", "_AnyView", "", "", "any", retX(goCall("rb"+cls.Name+"View", "", id("self")))), false, "")
		}
		fn := "rbSeq_" + cls.Name + "_" + goMethodName(name)
		c.funcDecl(c.funcHead("", fn, "["+strings.Join(cls.TypeParams, ", ")+" comparable]", "self "+c.recvType(cls)+", args []any", "any"), textBody(w.body))
		elems := map[string]bool{"any": true}
		maps.Copy(elems, c.anyViewElems[cls.Name])
		for _, e := range slices.Sorted(maps.Keys(elems)) {
			typed = append(typed, caseOf(typesX("*"+cls.Name+"["+e+"]"), retX(goCall(fn, "", r, args))))
		}
		views = append(views, caseOf(typesX("*"+cls.Name+"[any]"), retX(goCall("rbAnyViewOut", "", goCall(fn, "", v, args), v, recv))))
	}
	views = append(views, caseOf(nil)) // default: gocritic rejects a one-case switch
	return typed, caseOf(typesX("rbAnyViewer"), typeSwitch("v", methodCall(r, "_AnyView"), views...))
}

// anyTwinned reports whether name's blockless form is one a wrapper cannot hold for every element type, as its Enumerator
// is of a bigger one (each_slice's of Array[E]): emitAnyTwin's one copy answers it for a Range or Enumerator.
func (c *Compiler) anyTwinned(name string) *entry {
	cls := c.classes["Enumerator"]
	if !anyViewNames[name] || cls == nil || c.dynAsserted(name) {
		return nil
	}
	tw := cls.lookup("__" + overloadBase(name) + "_enum")
	if tw == nil || tw.M.Block != nil || tw.M.generic() || len(tw.M.Params) == 0 && !growsTypeParams(cls, tw) {
		return nil
	}
	return tw
}

// emitAnyTwin emits, once, name's blockless form over an Enumerator; false when it has none.
func (c *Compiler) emitAnyTwin(name string) bool {
	if out, ok := c.anyTwinOut[name]; ok {
		return out
	}
	if c.anyTwinOut == nil {
		c.anyTwinOut = map[string]bool{}
	}
	c.anyTwinOut[name] = false
	tw := c.anyTwinned(name)
	if tw == nil {
		return false
	}
	cls := c.classes["Enumerator"]
	body := c.dynWrapperBodyOrWarn(cls, tw, name)
	if body == "" {
		return false
	}
	c.funcDecl(c.funcHead("", anyTwinFn(name), "["+strings.Join(cls.TypeParams, ", ")+" comparable]", "self "+c.recvType(cls)+", args []any", "any"), textBody(c.freeCall(cls, tw, body)))
	if !c.seqViewOut {
		c.seqViewOut = true
		for _, n := range slices.Sorted(maps.Keys(anyViewClasses)) {
			cls := c.classes[n]
			c.decl(funcOf("(self "+c.recvType(cls)+")", "_SeqView", "", "", "*Enumerator[any]", retX(goCall("rb"+n+"Seq", "", id("self")))), false, "")
		}
	}
	c.anyTwinOut[name] = true
	return true
}

func anyTwinFn(name string) string { return "rbTwin_" + goMethodName(name) }

// anyTwinCall is name's blockless form on viewer, with recv as the receiver its Enumerator names.
func (c *Compiler) anyTwinCall(name string, viewer, args, recv ast.Expr) ast.Expr {
	return goCall("rbAnyTwin", "", viewer, &ast.IndexExpr{X: id(anyTwinFn(name)), Index: id("any")}, args, recv)
}
