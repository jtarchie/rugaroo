package compiler

import (
	"go/ast"
	"regexp"
)

// pinnable is false for Go code whose value can't change: literals and nil.
func pinnable(code string) bool {
	switch {
	case code == "" || code == "nil" || code == "true" || code == "false":
		return false
	case code[0] == '"' || code[0] == '`' || code[0] >= '0' && code[0] <= '9':
		return false
	case code[0] == '-' && len(code) > 1 && code[1] >= '0' && code[1] <= '9':
		return false
	}
	return true
}

// pinnableX is pinnable(goRender(x)), read off the node where its first characters settle it.
func pinnableX(x ast.Expr) bool {
	var head ast.Expr
	switch v := x.(type) {
	case nil:
		return false
	case *ast.Ident:
		return pinnable(v.Name)
	case *ast.BasicLit:
		return pinnable(v.Value)
	case *ast.ParenExpr, *ast.StarExpr:
		return true
	case *ast.CallExpr:
		head = v.Fun
	case *ast.SelectorExpr:
		head = v.X
	case *ast.IndexExpr:
		head = v.X
	case *ast.TypeAssertExpr:
		head = v.X
	}
	if id, ok := head.(*ast.Ident); ok && len(id.Name) >= 2 { // the rendering goes on past the name, so only its first two bytes count
		return pinnable(id.Name[:2] + ".")
	}
	return pinnable(goRender(x))
}

// sameSrc is goRender(a) == goRender(b), without rendering when the nodes settle it.
func sameSrc(a, b ast.Expr) bool {
	if a == b {
		return true
	}
	if x, ok := a.(*ast.Ident); ok {
		if y, ok := b.(*ast.Ident); ok {
			return x.Name == y.Name
		}
	}
	return goRender(a) == goRender(b)
}

// valueOf runs a nil-typed call as a statement: `-> nil` methods have no Go result (isVoid).
func (f *fctx) valueOf(e expr) expr {
	if !isNil(e.typ) || e.done {
		return e
	}
	x := goX(e)
	for p, ok := x.(*ast.ParenExpr); ok; p, ok = x.(*ast.ParenExpr) {
		x = p.X
	}
	if _, ok := x.(*ast.CallExpr); !ok { // nil itself, or a temp holding it
		return e
	}
	f.exprStmt(x)
	return expr{x: leaf("nil"), typ: TNil{}}
}

// fitsValue is fits plus the one literal conversion Go makes exactly: an
// Integer literal where a Float is expected (Float's operators take
// Integers in Ruby). Any other literal of the wrong class, such as "a" for
// a Symbol, would convert silently too, so it is rejected.
func fitsValue(e expr, to Type) bool {
	return fits(e.typ, to) || e.lit && isClass(e.typ, "Integer") && isClass(stripOpt(to), "Float")
}

// materialize is e's code as a typed Go value: an untyped constant bound
// with := or used as a receiver would otherwise become int/string/bool.
func (f *fctx) materialize(e expr) ast.Expr {
	if e.lit {
		if valOpt(e.typ) && isNilIdent(e.x) { // a struct, which nil does not convert to
			return emptyLit(f.c.goType(e.typ))
		}
		return callOf(f.c.goTypeX(e.typ), xOf(e))
	}
	return xOf(e)
}

var simpleGo = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z0-9_]*|\(\*[A-Za-z_][A-Za-z0-9_]*\)|[0-9.]+|"(?:[^"\\]|\\.)*")$`)

// isSimpleGo reports whether code can be evaluated twice without effects.
func isSimpleGo(code string) bool { return simpleGo.MatchString(code) }

// isSimpleX is isSimpleGo of x's rendering, read off the node.
func isSimpleX(x ast.Expr) bool {
	switch x := x.(type) {
	case *ast.Ident:
		return isSimpleGo(x.Name)
	case *ast.BasicLit:
		return isSimpleGo(x.Value)
	case *ast.ParenExpr:
		if s, ok := x.X.(*ast.StarExpr); ok {
			v, ok := s.X.(*ast.Ident)
			return ok && isSimpleGo("(*"+v.Name+")")
		}
	}
	return false
}

// pinX returns x itself when it can be evaluated twice, else the temp it was just stored in.
func (f *fctx) pinX(x ast.Expr) ast.Expr {
	if isSimpleX(x) {
		return x
	}
	tmp := goExpr(f.newTmp())
	f.define(tmp, x)
	return tmp
}

// discard evaluates e for its effects where a fold drops its value. It
// discards simple code too: readLocal already counted a local's read, so
// noteUnused will not, and Go rejects the unused variable.
func (f *fctx) discard(e expr) {
	if !noGo(e.x) && !isNilIdent(e.x) && !e.lit {
		f.discardStmt(nodeOf(e))
	}
}
