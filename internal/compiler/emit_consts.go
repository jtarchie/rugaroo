package compiler

import (
	"fmt"
	"go/ast"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// constFctx is the codegen context a constant's initializer runs in: the
// class body, whose self is the class object (main at top level).
func (c *Compiler) constFctx(k *Const) *fctx {
	f := c.newFctx(k.File, nil, nil)
	if n := len(k.Scope); n > 0 && k.Scope[n-1].meta != nil {
		cls := k.Scope[n-1]
		f.selfType, f.selfCode, f.selfClassObj = TClass{C: cls.meta}, classVar(cls), true
	}
	f.lex = k.Scope
	f.locals = map[localKey]*localInfo{}
	f.scope = &scope{vars: map[string]*local{}}
	f.pass = 2
	return f
}

// probeTopLocals types, in f, the top-level local assignments of k's file before k (decision 296); one that does not
// compile is left undefined, so k's own probe names it.
func (c *Compiler) probeTopLocals(f *fctx, k *Const) {
	at := k.Value.GetLocation().StartOffset
	for _, n := range k.File.Root.Statements.Body {
		if w, ok := n.(*parser.LocalVariableWriteNode); ok && w.Location.StartOffset < at {
			_ = catchCompileError(func() { f.genStmt(w, tail{}) }) // f is k's own: what it emits is dropped
		}
	}
}

// checkBodyConst asks for a type of a constant whose value needs the locals of the statements around it.
func (c *Compiler) checkBodyConst(k *Const) {
	name := k.RubyName[strings.LastIndex(k.RubyName, ":")+1:]
	switch {
	case k.inArm:
		if anyNode(k.Value, func(n parser.Node) bool { _, ok := n.(*parser.LocalVariableReadNode); return ok }) {
			c.errorf(k.File, k.Value, "constant %s is assigned under a condition from a local: give it a type (`#: T`, or `%s: T` in a .rbs file)", k.RubyName, name)
		}
	case k.inBody:
		c.errorf(k.File, k.Value, "constant %s is assigned inside its class body's statements (a local it reads, a begin or a block): give it a type (`#: T`, or `%s: T` in a .rbs file)", k.RubyName, name)
	}
}

// constType is the type of constant k: its `#: T` annotation, or else the
// type of its initializer.
func (c *Compiler) constType(k *Const) (typ Type) {
	if c.env.KeepGoing && c.anonDepth == 0 {
		defer func() {
			if r := recover(); r != nil {
				ce, ok := r.(compileError)
				if !ok {
					panic(r)
				}
				c.kept = append(c.kept, ce.Error())
				k.Type, k.resolving, typ = TAny{}, false, TAny{}
			}
		}()
	}
	if k.Type != nil {
		return k.Type
	}
	if k.first != nil {
		return c.constType(k.first)
	}
	if _, boot := c.bootConstClasses[k.RubyName]; boot {
		c.constClass(k) // a class picked at load time: its value becomes that class (decision 203)
	}
	if k.ann != "" {
		t, err := rbs.ParseType(k.ann)
		if err != nil {
			c.errorf(k.File, k.Value, "%v", err)
		}
		k.Type = c.resolveType(t, typeScope{lex: k.Scope, srcPos: srcPos{k.File, k.Line}})
		return k.Type
	}
	if t := c.sigConst(k); t != nil { // a `.rbs` constant (decision 160)
		k.Type = c.resolveType(t, typeScope{lex: k.Scope, srcPos: srcPos{k.File, k.Line}})
		return k.Type
	}
	if t := c.classVarType(k); t != nil {
		k.Type = t
		return t
	}
	if k.inBody && c.gemFile(k.File) {
		k.Type = TAny{} // gem code: untyped rather than typed outside its body's unit
		return k.Type
	}
	c.checkBodyConst(k)
	if k.resolving && c.gemFile(k.File) {
		return TAny{} // gem code: a constant whose inferred type loops back to itself is untyped (decision 172)
	}
	if k.resolving {
		c.errorf(k.File, k.Value, "constant %s depends on itself (via %s); annotate it with `#: T`", k.RubyName, strings.Join(c.constChain, " -> "))
	}
	k.resolving = true
	c.constChain = append(c.constChain, k.RubyName)
	f := c.constFctx(k)
	if k.inMain {
		c.probeTopLocals(f, k)
	}
	var e expr
	if c.gemFile(k.File) {
		err := f.probeErr(func() { e = f.genExpr(k.Value, nil) })
		if err != nil {
			c.constChain = c.constChain[:len(c.constChain)-1]
			k.resolving, k.poison, k.Type = false, err.Error(), TAny{}
			if c.env.ConstDebug { // the warning below is dropped when a discarded pass (a probe, a dry run) is the first to type the constant
				fmt.Fprintf(os.Stderr, "rugaroo: constant %s does not compile: %s\n", k.RubyName, err.Error())
			}
			c.warn(k.File, k.Value, "constant %s does not compile, so it is nil: %s (decision 205)", k.RubyName, err.Error())
			return k.Type
		}
	} else {
		f.probe(func() { e = f.genExpr(k.Value, nil) })
	}
	c.constChain = c.constChain[:len(c.constChain)-1]
	k.resolving = false
	if isNil(e.typ) && len(k.rewrites) > 0 { // `N = nil`, then `N ||= 3`: Integer?
		if t := c.joinAgains(k, e.typ); !isNil(t) {
			k.Type = t
			return t
		}
	}
	if (isNil(e.typ) || isVoid(e.typ)) && (c.gemFile(k.File) || k.typeAlias != "") {
		e.typ = TAny{} // a Sorbet type alias's run-time value, or a gem constant only ever nil: untyped
	}
	if isNil(e.typ) || isVoid(e.typ) {
		c.errorf(k.File, k.Value, "cannot infer the type of constant %s; annotate it with `#: T`", k.RubyName)
	}
	k.Type = c.joinAgains(k, e.typ)
	if c.gemFile(k.File) {
		k.Type = c.widenConstElems(k, f, k.Type)
	}
	return k.Type
}

// widenConstElems is a gem's Hash or Array constant t with its element (or key) untyped when a `K[k] = v` (or `K << v`) in
// its file stores one its type cannot hold: net-ftp's `FACT_PARSERS = Hash.new(CASE_DEPENDENT_PARSER)` given a two-param
// TIME_PARSER, Sequel's POOL_CLASS_MAP of Symbols given `K[k.to_s]`, as MRI's Hash holds any value (decision 416).
func (c *Compiler) widenConstElems(k *Const, f *fctx, t Type) Type {
	tc, ok := t.(TClass)
	if !ok || len(tc.Args) == 0 || tc.C.RubyName != "Hash" && tc.C.RubyName != "Array" {
		return t
	}
	short := k.RubyName[strings.LastIndex(k.RubyName, ":")+1:]
	targs := slices.Clone(tc.Args)
	anyNode(k.File.Root, func(n parser.Node) bool {
		call, ok := n.(*parser.CallNode)
		if !ok || call.Name != "[]=" && call.Name != "<<" || !namesConst(call.Receiver, short) {
			return false
		}
		args := callArgs(call)
		if len(args) == 0 {
			return false
		}
		last := len(targs) - 1
		if !c.constElemFits(f, args[len(args)-1], targs[last]) {
			targs[last] = TAny{}
		}
		if last == 1 && len(args) == 2 && !c.constElemFits(f, args[0], targs[0]) {
			targs[0] = TAny{}
		}
		return false
	})
	return TClass{C: tc.C, Args: targs}
}

// constElemFits reports that a container of elem holds n's value, or that its type is not known here (it reads a local).
func (c *Compiler) constElemFits(f *fctx, n parser.Node, elem Type) bool {
	if isAny(elem) {
		return true
	}
	var v expr
	if f.probeErr(func() { v = f.genExpr(n, nil) }) != nil {
		if call, ok := n.(*parser.CallNode); ok && call.Name == "to_s" { // whatever the local is
			v.typ = f.cls("String")
		} else if ok && call.Name == "to_sym" {
			v.typ = f.cls("Symbol")
		} else {
			return true
		}
	}
	_, vf := v.typ.(TFunc)
	_, ef := elem.(TFunc)
	if vf && ef {
		return c.goType(v.typ) == c.goType(elem)
	}
	return vf || isAny(v.typ) || fits(v.typ, elem)
}

// namesConst reports n reading the constant short, bare or as the last segment of a path.
func namesConst(n parser.Node, short string) bool {
	switch r := n.(type) {
	case *parser.ConstantReadNode:
		return r.Name == short
	case *parser.ConstantPathNode:
		return r.Name != nil && *r.Name == short
	}
	return false
}

// joinAgains is a constant's type with what its later assignments give it, as a local joins its writes (decision 363).
func (c *Compiler) joinAgains(k *Const, t Type) Type {
	for _, a := range k.rewrites {
		f := c.constFctx(a)
		var e expr
		f.probe(func() { e = f.genExpr(a.Value, nil) })
		j, ok := join(t, e.typ)
		if !ok {
			c.errorf(a.File, a.Value, "constant %s is assigned %s here and %s before; annotate the first with `#: T`", k.RubyName, e.typ, t)
		}
		t = j
	}
	return t
}

// emitConst declares a constant's package variable. Its value is assigned
// in main, in source order, where MRI would evaluate it (see constInit).
func (c *Compiler) emitConst(k *Const) {
	if k.first != nil {
		return
	}
	c.lineDirective(k.File, k.Line)
	c.checkReopens(k)
	c.decl(varDeclOf(k.GoName, typeX(c.goType(c.constType(k))), nil), true, "")
	if k.guarded {
		c.decl(varDeclOf("rbSet_"+k.GoName, id("bool"), nil), true, "")
	}
}

// checkReopens requires the constant an empty `class K; end` named only by inference to be a class (a module, for
// `module K`), as MRI raises TypeError otherwise (decision 552).
func (c *Compiler) checkReopens(k *Const) {
	if len(k.reopens) == 0 {
		return
	}
	kt := c.constType(k)
	t, _ := kt.(TClass)
	// untyped, Class or Module: some class object, which one only the run knows
	dynamic := isAny(kt) || t.C != nil && (t.C == c.classes["Class"] || t.C == c.classes["Module"])
	for _, r := range k.reopens {
		kind := "class"
		if r.isModule {
			kind = "module"
		}
		switch {
		case dynamic:
			c.errorAt(r.srcPos, "%s %s reopens a %s known only at run time; reopen it by name or assign a class constant", kind, k.RubyName, kind)
		case t.C == nil || t.C.metaOf == nil:
			c.errorAt(r.srcPos, "%s is not a %s", k.RubyName, kind)
		case t.C.metaOf.IsModule != r.isModule:
			c.errorAt(r.srcPos, "%s is already defined as a %s", k.RubyName, map[bool]string{true: "module", false: "class"}[t.C.metaOf.IsModule])
		}
	}
}

// constSet names the flag main sets once a guarded constant is assigned.
func constSet(k *Const) ast.Expr { return ast.NewIdent("rbSet_" + k.GoName) }

// constEntries lists the constants a class object answers to: its own in
// definition order, then those of its ancestors (Object's are the top-level
// ones).
func (c *Compiler) constEntries(cls *Class) []string {
	if cls.RubyName == "Object" {
		return c.topConstNames
	}
	seen := map[string]bool{}
	var out []string
	for _, k := range cls.ancestors() {
		for _, n := range k.constNames {
			if !seen[n] {
				seen[n] = true
				out = append(out, k.RubyName+"::"+n)
			}
		}
	}
	return out
}

// constValue is the Go expression for a constant's current value, boxed.
func (c *Compiler) constValue(full string) (ast.Expr, bool) {
	if cls := c.classes[full]; cls != nil {
		if cls.meta == nil {
			return nil, false
		}
		return goExpr(classVar(cls)), true
	}
	k := c.consts[full]
	if isOpt(c.constType(k)) {
		return c.optAny(goExpr(k.GoName), c.constType(k)), true
	}
	return goExpr(k.GoName), true
}

// emitConstTable gives a class object its constant table. Values are read
// when the table is asked for, so constants assigned later are seen.
func (c *Compiler) emitConstTable(cls *Class) {
	desc := cls.metaOf
	kind := "class"
	if desc != nil && desc.IsModule {
		kind = "module"
	}
	// One static descriptor behind one method, where each piece was a method of its own on every class object
	// (decision 506). descID is the class it describes (decision 82), -1 for Module's and Class's own instances;
	// Module#=== reads it through the ancestry table (decision 76), and descAll answers for a universal class.
	fields := []ast.Expr{&ast.KeyValueExpr{Key: id("descKind"), Value: strLit(kind)}, &ast.KeyValueExpr{Key: id("descID"), Value: intLit(strconv.Itoa(c.classID(desc)))}}
	if desc != nil {
		if desc.universal {
			fields = append(fields, &ast.KeyValueExpr{Key: id("descAll"), Value: id("true")})
		}
		fields = append(fields, c.descLists(desc)...)
	}
	fields = append(fields, c.descMethodTables(cls, desc)...)
	c.decl(varDeclOf(cls.Name+"_desc", nil, linesLit(id("rbClassDesc"), nonNil(fields))), false, "")
	recv := "(self *" + cls.Name + ")"
	c.decl(c.funcOf(recv, "_Desc", "", "", "*rbClassDesc", retX(addr(id(cls.Name+"_desc")))), true, "")
	noConsts := c.funcOf(recv, "_Consts", "", "string", "[]rbConst", retX(id("nil")))
	if desc == nil {
		c.decl(noConsts, true, "")
		return
	}
	if flag := c.evalDefFlag(desc); flag != "" {
		c.decl(varDeclOf(flag, id("bool"), nil), true, "")
	}
	// One name's entries come from a switch, so const_get does not build the whole table per lookup (decision 332);
	// "" is the whole table, for constants and the like.
	var all []ast.Expr
	byName := map[string][]ast.Expr{}
	var names []string
	for _, full := range c.constEntries(desc) {
		if _, ok := c.constValue(full); ok {
			short := full[strings.LastIndex(full, ":")+1:]
			inherited := strings.Contains(full, "::") && strings.TrimSuffix(full, "::"+short) != desc.RubyName
			flag := ""
			if k := c.classes[full]; k != nil && c.evalDefFlag(k) != "" { // defined when its eval runs (decision 324)
				flag = c.evalDefFlag(k)
			} else if k := c.consts[full]; k != nil && k.guarded { // listed once main assigns it: `V2 = all(:V2)` must not find V2 itself (regexp_parser's UnicodeProperty)
				flag = "rbSet_" + k.GoName
			}
			entry := func() ast.Expr { // one tree per use: the placer positions each
				v, _ := c.constValue(full)
				if flag != "" {
					v = &ast.CompositeLit{Type: id("rbEvalConst"), Elts: xs(addr(id(flag)), v)}
				}
				return &ast.CompositeLit{Elts: xs(strLit(short), v, id(strconv.FormatBool(inherited)))}
			}
			if !c.privateConsts[full] { // `constants` leaves a private one out; const_get finds it
				all = append(all, entry())
			}
			if _, seen := byName[short]; !seen {
				names = append(names, short)
			}
			byName[short] = append(byName[short], entry())
		}
	}
	if len(names) == 0 {
		c.decl(noConsts, true, "")
		return
	}
	arms := []ast.Stmt{caseOf(xs(strLit("")), retX(linesLit(typeX("[]rbConst"), all)))}
	for _, n := range names {
		arms = append(arms, caseOf(xs(strLit(n)), retX(&ast.CompositeLit{Type: typeX("[]rbConst"), Elts: byName[n]})))
	}
	c.decl(c.funcOf(recv, "_Consts", "", "name string", "[]rbConst", &ast.SwitchStmt{Tag: id("name"), Body: &ast.BlockStmt{List: arms}}, retX(id("nil"))), false, "")
}
