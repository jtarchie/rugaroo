package compiler

import (
	"go/ast"
	"testing"
)

func TestStmtListTree(t *testing.T) {
	t.Parallel()
	root := &stmtList{}
	cur := root.pushNode(&ast.IfStmt{Cond: ast.NewIdent("x"), Body: &ast.BlockStmt{}}, 0, "")
	cur = cur.pushNode(&ast.ExprStmt{X: goCall("a", "", strLit("}"))}, 1, "}")
	cur = cur.pushSeg(segElse, nil, 0)
	cur = cur.pushNode(&ast.ForStmt{Body: &ast.BlockStmt{}}, 1, "")
	cur = cur.pushNode(&ast.ExprStmt{X: goCall("b", "", funcLit("()"))}, 2, "")
	cur = cur.pushNode(&ast.ExprStmt{X: goCall("c", "")}, 3, "")
	cur = cur.pushSeg(segClose, nil, 2)
	cur = cur.pushSeg(segClose, nil, 1)
	cur = cur.pushSeg(segClose, nil, 0)
	cur = cur.pushNode(&ast.ExprStmt{X: goCall("d", "")}, 0, "")
	if cur != root {
		t.Fatal("blocks left open")
	}
	want := "if x {\n\ta(\"}\") // }\n} else {\n\tfor {\n\t\tb(func() {\n\t\t\tc()\n\t\t})\n\t}\n}\nd()\n"
	if got := root.String(); got != want {
		t.Fatalf("render:\n%s\nwant:\n%s", got, want)
	}
	if it := root.items[0]; len(root.items) != 2 || it.body.Len() != 1 || len(it.segsOf()) != 2 || it.ext.segs[0].body.Len() != 1 || it.ext.segs[0].body.items[0].body.Len() != 1 || it.ext.segs[1].body != nil {
		t.Fatalf("shape: %+v", root.items)
	}
}
