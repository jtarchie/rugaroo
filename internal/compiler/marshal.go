package compiler

import (
	"fmt"
	"go/ast"
	"slices"
	"strconv"
	"strings"
)

// marshalKinds are the generic @go_type classes Marshal round-trips; the others (Enumerator, Queue) MRI cannot dump either.
var marshalKinds = map[string]bool{"Array": true, "Hash": true, "Set": true, "Range": true}

// noteMarshal records a value type Marshal may meet as its exact Go type (decision 137); one with a type variable is generic code's, never a value's.
func (c *Compiler) noteMarshal(t Type) {
	if c.quietTypes {
		return
	}
	switch t := t.(type) {
	case TOpt:
		c.noteMarshal(t.Elem)
		return
	case TClass:
		if len(t.Args) == 0 || !marshalKinds[t.C.Name] {
			return
		}
	case TTuple:
	default:
		return
	}
	var vars []string
	if freeVars(t, &vars); len(vars) > 0 {
		return
	}
	if k := marshalKey(t); c.marshalSeen[k] == nil {
		c.marshalSeen[k] = t
	}
}

// marshalKey: by Go class name, since two namespaces' classes may share a Ruby name and String() shows only that.
func marshalKey(t Type) string {
	switch t := t.(type) {
	case TClass:
		parts := make([]string, len(t.Args))
		for i, a := range t.Args {
			parts[i] = marshalKey(a)
		}
		return t.C.Name + "[" + strings.Join(parts, ",") + "]"
	case TTuple:
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			parts[i] = marshalKey(e)
		}
		return "(" + strings.Join(parts, ",") + ")"
	case TOpt:
		return marshalKey(t.Elem) + "?"
	default:
		return t.String()
	}
}

// Marshal's generated cases name their types weakly, so pruning keeps the program's own; nil/"" and default keep gocritic's singleCaseSwitch quiet.
type marshalGen struct{ dump, load []ast.Stmt }

func (g *marshalGen) add(typ string, dump []ast.Stmt, keyed, key string, load ...ast.Stmt) {
	g.dump = append(g.dump, caseOf(typesX(typ), dump...))
	g.load = append(g.load, caseOf(xs(goCall("rbKeyed", "["+keyed+"]", strLit(key))), load...))
}

// decls are the dump and load functions over g's cases.
func (c *Compiler) marshalDecls(g *marshalGen, dumpName, loadName string) []ast.Decl {
	no := retX(id("false"))
	dump := append(append([]ast.Stmt{caseOf(typesX("nil"), no)}, g.dump...), caseOf(nil, no))
	none := retX(id("nil"), id("false"))
	load := append(append([]ast.Stmt{caseOf(xs(strLit("")), none)}, g.load...), caseOf(nil, none))
	return []ast.Decl{c.funcOf("", dumpName, "", "w *rbMW, v any", "bool", typeSwitch("x", id("v"), dump...), retX(id("true"))),
		c.funcOf("", loadName, "", "r *rbMR, key string", "(any, bool)", &ast.SwitchStmt{Tag: id("key"), Body: &ast.BlockStmt{List: load}})}
}

// prepareMarshal renders rbMDumpGen/rbMLoadGen before the tables, whose boxes and tuples its types add to, for a later round to emit once Marshal is reached.
func (c *Compiler) prepareMarshal() {
	g := &marshalGen{}
	// the untyped forms always: rbMDumpAnyForm writes an instantiation only Go code builds as one
	for _, k := range []string{"Array", "Set", "Range"} {
		c.noteMarshal(TClass{C: c.classes[k], Args: []Type{TAny{}}})
	}
	c.noteMarshal(TClass{C: c.classes["Hash"], Args: []Type{TAny{}, TAny{}}})
	done := map[string]bool{}
	for {
		var todo []string
		for k := range c.marshalSeen {
			if !done[k] {
				todo = append(todo, k)
			}
		}
		if len(todo) == 0 {
			break
		}
		slices.Sort(todo)
		for _, k := range todo {
			done[k] = true
			c.emitMarshalType(g, c.marshalSeen[k]) // rendering notes the nested types: the loop takes them next
		}
	}
	for _, cls := range c.classList {
		if hook := cls.lookup("marshal_dump"); hook != nil && cls.metaOf == nil && cls.isStruct() && len(cls.TypeParams) == 0 {
			c.marshalHook(g, cls, hook)
		}
	}
	c.marshalCode = c.marshalDecls(g, "rbMDumpGen", "rbMLoadGen")
	c.marshalAt = len(c.marshalSeen)
}

// emitMarshalClasses comes last: only classes reached by then get a case, as thousands of pending cases slow the pruner, and reaching a skipped one later recompiles eagerly.
func (c *Compiler) emitMarshalClasses(reached func(string) bool) {
	use := func(goName string) bool {
		if c.dynEvery || reached(goName) {
			return true
		}
		c.marshalSkipped = append(c.marshalSkipped, goName)
		return false
	}
	g := &marshalGen{}
	w, x, r, tru := id("w"), id("x"), id("r"), id("true")
	for _, cls := range c.classList {
		if cls.metaOf != nil {
			continue
		}
		tag := cls.displayName()
		if cls.meta != nil && use(cls.meta.Name) {
			g.add("*"+cls.meta.Name, []ast.Stmt{exprS(methodCall(w, "record", goExpr("'c'"), strLit(tag)))}, "*"+cls.meta.Name, "c"+tag, retX(goExpr(classVar(cls)), tru))
		}
		if !cls.isStruct() || cls.universal || cls.byValue || len(cls.TypeParams) > 0 || cls.lookup("marshal_dump") != nil || !use(cls.Name) { // ponytail: a value class does not Marshal; load it by value when one must
			continue
		}
		load := "rbMLoadObj"
		if c.isData(cls) && c.dataFreeze() {
			load = "rbMLoadData"
		}
		g.add("*"+cls.Name, []ast.Stmt{exprS(goCall("rbMDumpObj", "", w, strLit(tag), x))}, "*"+cls.Name, "o"+tag, retX(goCall(load, "", r, addr(&ast.CompositeLit{Type: id(cls.Name)})), tru))
	}
	for _, d := range c.marshalDecls(g, "rbMDumpObjGen", "rbMLoadObjGen") {
		c.decl(d, false, "")
	}
}

// emitMarshalType: two Ruby types may share a Go type (an optional's box), so cases are keyed by the Go name.
func (c *Compiler) emitMarshalType(g *marshalGen, t Type) {
	name := strings.TrimPrefix(c.goType(t), "*")
	if c.marshalGo[name] {
		return
	}
	c.marshalGo[name] = true
	if tt, ok := t.(TTuple); ok {
		args := []ast.Expr{id("w"), strLit(name)}
		conv := make([]ast.Expr, len(tt.Elems))
		items := id("xs")
		for i, e := range tt.Elems {
			f := fmt.Sprintf("F%d", i)
			args = append(args, selX(id("x"), f))
			conv[i] = &ast.KeyValueExpr{Key: id(f), Value: goCall("rbMAs", "["+c.goType(e)+"]", &ast.IndexExpr{X: items, Index: intLit(strconv.Itoa(i))})}
		}
		g.add(name, []ast.Stmt{exprS(goCall("rbMDumpTuple", "", args...))}, name, "v"+name,
			define(xs(items), goCall("rbMTupleItems", "", id("r"), intLit(strconv.Itoa(len(tt.Elems))))),
			retX(&ast.CompositeLit{Type: typeX(name), Elts: conv}, id("true")))
		return
	}
	ct := t.(TClass)
	kind := ct.C.Name
	g.add("*"+name, []ast.Stmt{exprS(goCall("rbMDump"+kind, "", id("w"), strLit(name), id("x"), id("x")))}, "*"+name, "o"+name,
		retX(goCall("rbMLoad"+kind, "["+c.goTypes(ct.Args)+"]", id("r")), id("true")))
}

// marshalHook keeps a bad hook's compile error for when Marshal is reached: a program that never marshals may name a method marshal_dump.
func (c *Compiler) marshalHook(g *marshalGen, cls *Class, hook *entry) {
	defer func() {
		if r := recover(); r != nil {
			ce, ok := r.(compileError)
			if !ok {
				panic(r)
			}
			if c.marshalErr == nil {
				c.marshalErr = &ce
			}
		}
	}()
	c.emitMarshalHook(g, cls, hook)
}

// emitMarshalHook: the load allocates without initialize, as MRI does, so marshal_load sees a blank object.
func (c *Compiler) emitMarshalHook(g *marshalGen, cls *Class, hook *entry) {
	tag := cls.displayName()
	if len(hook.M.Params) != 0 || isVoid(hook.M.Ret) {
		c.errorf(hook.M.File, hook.M.Node, "marshal_dump takes no arguments and returns what to dump")
	}
	// the free func, not the method: a private hook has no forwarder, and MRI calls it regardless
	x := id("x")
	dump := []ast.Stmt{exprS(goCall("rbMDumpHook", "", id("w"), strLit(tag), x, lineLit("() any", retX(staticCall(hook.M, c.forwardTypeArgs(*hook, cls), x, nil)))))}
	load := []ast.Stmt{define(xs(x), addr(&ast.CompositeLit{Type: id(cls.Name)})), exprS(methodCall(id("r"), "reg", x))}
	ld := cls.lookup("marshal_load")
	if ld == nil {
		g.add("*"+cls.Name, dump, "*"+cls.Name, "u"+tag, append(load, panicX(goCall("NewTypeError", "", goCall("Ref", "", goCall("String", "", strLit("instance of "+tag+" needs to have method 'marshal_load'"))))))...)
		return
	}
	if len(ld.M.Params) != 1 || ld.M.Params[0].Rest || ld.M.Block != nil {
		c.errorf(ld.M.File, ld.M.Node, "marshal_load takes one argument, the data marshal_dump returned")
	}
	env := composeEnv(ld.Env, nil)
	env["Self"] = TClass{C: cls}
	arg := ast.Expr(callOf(&ast.IndexExpr{X: ast.NewIdent("rbMAs"), Index: goExpr(c.goType(subst(ld.M.Params[0].Type, env)))}, callOf(selX(ast.NewIdent("r"), "value"))))
	g.add("*"+cls.Name, dump, "*"+cls.Name, "u"+tag, append(load, exprS(staticCall(ld.M, c.forwardTypeArgs(*ld, cls), x, []ast.Expr{arg})), retX(x, id("true")))...)
}
