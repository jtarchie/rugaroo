package compiler

import (
	"go/ast"
	"go/token"
	"testing"
)

func TestGox(t *testing.T) {
	t.Parallel()
	x := freeCall("Array_Op_idx", "[Integer]", leaf("xs"), leaves("i"))
	if got := goRender(x); got != "Array_Op_idx[Integer](xs, i)" {
		t.Fatalf("render: %s", got)
	}
	y, ok := renamed(x, "Array_Op_idx", "rbArrAt")
	if got := goRender(y); !ok || got != "rbArrAt[Integer](xs, i)" {
		t.Fatalf("renamed: %v %s", ok, got)
	}
	if _, ok := renamed(freeCall("Array_Op_idx", "", leaf("xs"), nil), "Array_Op_idx", "rbArrAt"); ok {
		t.Fatal("renamed a call without type arguments")
	}
	if id, ok := callee(goCall("rbFlatNil", "", x)); !ok || id.Name != "rbFlatNil" {
		t.Fatal("callee")
	}
	if _, ok := callee(leaf("a.b(c)")); ok {
		t.Fatal("a leaf is no call")
	}
	m := methodCall(&ast.TypeAssertExpr{X: goCall("any", "", leaf("r")), Type: leaf("interface{ New() T }")}, "New", leaf("a"), leaf("b"))
	if got := goRender(m); got != "any(r).(interface{ New() T }).New(a, b)" {
		t.Fatalf("methodCall: %s", got)
	}
	e := withNode(x, nil)
	if !endsCall(e) || e.node() == nil {
		t.Fatal("a call node")
	}
	if p := goExpr("(" + e.src() + ")"); goRender(p) != "("+e.src()+")" {
		t.Fatal("goExpr does not round-trip")
	}
	if withNode(leaf("a.b(c)"), nil).node() != nil || !endsCall(withNode(leaf("a.b(c)"), nil)) {
		t.Fatal("a leaf root answers from its text")
	}
}

func TestGoRenderStmt(t *testing.T) {
	t.Parallel()
	x := goCall("f", "", leaf("a"))
	for want, s := range map[string]ast.Stmt{
		"v := f(a)":        &ast.AssignStmt{Lhs: []ast.Expr{goIdentOr("v")}, Tok: token.DEFINE, Rhs: []ast.Expr{x}},
		"_ = f(a)":         &ast.AssignStmt{Lhs: []ast.Expr{goIdentOr("_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{x}},
		"return f(a)":      &ast.ReturnStmt{Results: []ast.Expr{x}},
		"return":           &ast.ReturnStmt{},
		"f(a)":             &ast.ExprStmt{X: x},
		"var v Int":        &ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ValueSpec{Names: []*ast.Ident{{Name: "v"}}, Type: leaf("Int")}}}},
		"var v Int = f(a)": &ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ValueSpec{Names: []*ast.Ident{{Name: "v"}}, Type: leaf("Int"), Values: []ast.Expr{x}}}}},
	} {
		if got := goRenderStmt(s); got != want {
			t.Errorf("goRenderStmt = %q, want %q", got, want)
		}
	}
}
