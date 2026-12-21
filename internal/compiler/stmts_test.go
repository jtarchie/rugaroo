package compiler

import "testing"

func TestStmtListTree(t *testing.T) {
	lines := []string{
		"if x {\n",
		"\ta(\"}\", '{') // }\n",
		"} else {\n",
		"\tfor i := 0; ; i++ {\n\t\tv := i\n",
		"\t\tb(func() {\n\t\t\tc()\n\t\t})\n",
		"\t}\n",
		"}\n",
		"d()\n",
	}
	root := &stmtList{}
	cur, want := root, ""
	for _, l := range lines {
		cur, want = cur.push(l), want+l
	}
	if cur != root {
		t.Fatal("blocks left open")
	}
	if got := root.String(); got != want {
		t.Fatalf("render:\n%s\nwant:\n%s", got, want)
	}
	if it := root.items[0]; len(root.items) != 2 || it.body.Len() != 1 || len(it.segs) != 2 || it.segs[0].body.Len() != 1 || it.segs[0].body.items[0].body.Len() != 1 || it.segs[1].body != nil {
		t.Fatalf("shape: %+v", root.items)
	}
}
