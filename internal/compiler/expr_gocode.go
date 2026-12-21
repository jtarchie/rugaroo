package compiler

import (
	"go/ast"
	"regexp"
	"strings"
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

// valueOf runs a nil-typed call as a statement: `-> nil` methods have no Go result (isVoid).
func (f *fctx) valueOf(e expr) expr {
	if !isNil(e.typ) || e.done {
		return e
	}
	x, c := goX(e), e.src()
	for p, ok := x.(*ast.ParenExpr); ok && strings.HasPrefix(c, "(") && strings.HasSuffix(c, ")"); p, ok = x.(*ast.ParenExpr) {
		x, c = p.X, c[1:len(c)-1]
	}
	if _, ok := x.(*ast.CallExpr); !ok { // nil itself, or a temp holding it
		return e
	}
	f.emit("%s", c)
	return expr{x: ast.NewIdent("nil"), typ: TNil{}}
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
		return callOf(goExpr(f.c.goType(e.typ)), xOf(e))
	}
	return xOf(e)
}

var simpleGo = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z0-9_]*|\(\*[A-Za-z_][A-Za-z0-9_]*\)|[0-9.]+|"(?:[^"\\]|\\.)*")$`)

// isSimpleGo reports whether code can be evaluated twice without effects.
func isSimpleGo(code string) bool { return simpleGo.MatchString(code) }

// pinSimple returns code itself when it can be evaluated twice, else the temp it was just stored in.
func (f *fctx) pinSimple(code string) ast.Expr {
	if !isSimpleGo(code) {
		tmp := f.newTmp()
		f.define(tmp, goIdentOr(code))
		code = tmp
	}
	return goExpr(code)
}

// discard evaluates e for its effects where a fold drops its value. It
// discards simple code too: readLocal already counted a local's read, so
// noteUnused will not, and Go rejects the unused variable.
func (f *fctx) discard(e expr) {
	if e.src() != "" && e.src() != "nil" && !e.lit {
		f.discardStmt(nodeOf(e))
	}
}
