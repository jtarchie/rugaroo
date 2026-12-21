package compiler

import (
	"go/ast"
	"testing"
)

func TestGox(t *testing.T) {
	x := freeCall("Array_Op_idx", "[Integer]", "xs", "i")
	if got := goRender(x); got != "Array_Op_idx[Integer](xs, i)" {
		t.Fatalf("render: %s", got)
	}
	y, ok := renamed(x, "Array_Op_idx", "rbArrAt")
	if got := goRender(y); !ok || got != "rbArrAt[Integer](xs, i)" {
		t.Fatalf("renamed: %v %s", ok, got)
	}
	if _, ok := renamed(freeCall("Array_Op_idx", "", "xs", ""), "Array_Op_idx", "rbArrAt"); ok {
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
	if e.code = "(" + e.code + ")"; e.node() != nil {
		t.Fatal("a node outlived its rewritten code")
	}
	if withNode(leaf("a.b(c)"), nil).node() != nil || !endsCall(withNode(leaf("a.b(c)"), nil)) {
		t.Fatal("a leaf root answers from its text")
	}
}
