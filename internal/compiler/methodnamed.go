package compiler

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// genNamedMethod is a gem's `x.method(name)` with a computed name, a Method for its reflection: thor asks how many
// arguments a command takes, hashie which of an object's methods a key hides (decision 665). Its arity, parameters and
// owner come from a switch over the names and classes of the program's own methods; calling it raises
// NotImplementedError, as a call would need every method compiled for an untyped call.
func (f *fctx) genNamedMethod(n parser.Node, recv expr, name string, arg parser.Node) expr {
	f.c.methodsNamed = true
	r := f.coerce(n, f.methodRecv(recv), TAny{})
	public := ast.NewIdent(strconv.FormatBool(name == "public_method"))
	code := goCall("rbMethodNamed", "", r, f.constName(arg, f.genExpr(arg, nil)), public, id("rbMethodInfoNamed"))
	return expr{x: code, typ: TClass{C: f.c.classes["Method"], Args: []Type{TAny{}}}}
}

// emitMethodInfoNamed emits what genNamedMethod looks a name up in: by name, then by the receiver's class, the method
// info of each method user and gem code defines, or nil. The owner is given by name, so that the switch keeps no class.
func (c *Compiler) emitMethodInfoNamed() {
	if !c.methodsNamed {
		return
	}
	type target struct {
		m    *Method
		name string
	}
	ids := map[target][]ast.Expr{}
	order := map[string][]target{}
	var names []string
	for _, cls := range c.classList {
		if cls.IsModule || cls.universal || cls.metaOf != nil || cls.File != nil && cls.File.isPrelude() {
			continue
		}
		for _, e := range cls.methodSet() {
			if e.M.File == nil || e.M.File.isPrelude() || e.M.Owner == nil {
				continue
			}
			t := target{e.M, e.M.Name}
			if ids[t] == nil {
				if order[t.name] == nil {
					names = append(names, t.name)
				}
				order[t.name] = append(order[t.name], t)
			}
			ids[t] = append(ids[t], intLit(strconv.Itoa(c.classID(cls))))
		}
	}
	slices.Sort(names)
	arms := make([]ast.Stmt, 0, len(names)+1)
	for _, name := range names {
		var on []ast.Stmt
		for _, t := range order[name] {
			on = append(on, caseOf(ids[t], retX(c.namedInfo(t.m))))
		}
		on = append(on, caseOf(nil)) // default: gocritic rejects a one-case switch
		arms = append(arms, caseOf(xs(strLit(name)), &ast.SwitchStmt{Tag: id("class"), Body: &ast.BlockStmt{List: on}}))
	}
	arms = append(arms, caseOf(nil))
	sw := &ast.SwitchStmt{Tag: id("name"), Body: &ast.BlockStmt{List: arms}}
	c.decl(c.funcOf("", "rbMethodInfoNamed", "", "class int, name string", "*rbMethodInfo", sw, retX(id("nil"))), false, "")
}

// namedInfo is methodInfo without the owner's class object, which rbMethodNamed finds by its name.
func (c *Compiler) namedInfo(m *Method) ast.Expr {
	owner := aliasOwner(m, m.Owner)
	params, arity := methodParams(m, len(overloads(m)) > 0)
	ps := make([]ast.Expr, len(params))
	for i, p := range params {
		ps[i] = &ast.CompositeLit{Elts: xs(strLit(p[0]), strLit(p[1]))}
	}
	kv := func(k string, v ast.Expr) ast.Expr { return &ast.KeyValueExpr{Key: ast.NewIdent(k), Value: v} }
	elts := xs(kv("name", strLit(m.Name)), kv("key", strLit(c.methodKey(m, owner))), kv("ownerName", strLit(owner.RubyName)),
		kv("private", ast.NewIdent(strconv.FormatBool(m.Private || m.Protected))),
		kv("params", &ast.CompositeLit{Type: &ast.ArrayType{Elt: ast.NewIdent("rbParamInfo")}, Elts: ps}), kv("arity", intLit(strconv.Itoa(arity))), kv("known", leaf("true")))
	if m.Kind != kindSynth {
		elts = append(elts, kv("loc", strLit(" "+m.File.Name+":"+strconv.Itoa(m.Line))))
	}
	if m.aliasOf != "" {
		elts = append(elts, kv("of", strLit("("+m.aliasOf+")")))
	}
	return &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: ast.NewIdent("rbMethodInfo"), Elts: elts}}
}
