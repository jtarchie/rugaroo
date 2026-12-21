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
	if len(root.items) != 4 || root.items[0].body.Len() != 1 || root.items[1].body.Len() != 2 || root.items[1].body.items[0].body.Len() != 1 {
		t.Fatalf("shape: %+v", root.items)
	}
}
