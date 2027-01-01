package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func solveGem(t *testing.T, file, app string) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "testdata", "run", "gem_solve", file+".rb")) //nolint:gosec // our fixture
	if err != nil {
		t.Fatal(err)
	}
	out, err := compileGemApp(t, map[string]string{file + ".rb": string(src)}, "require \""+file+"\"\n"+app)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(out), " ")
}

// A list a gem's class starts empty and other classes fill through its reader has the type of what they store, also
// where the filler is held in an options Hash, a saved state, a local's `send` or a looked-up class (decision 658).
func TestOpenIvarTyped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		file, app string
		want      []string
	}{
		{"solve_tree", "b = SolveTree::Builder.new\nb.add(:p, \"one\")\np SolveTree::Printer.new.kinds(b.root)\n", []string{"children *Array[*SolveTree_Node]"}},
		{"solve_env", "p SolveEnv.new.run\n", []string{"kids *Array[*SolveEnv_Node]"}},
		{"solve_named", "p SolveNamed.render(SolveNamed.build, :Plain) { 1 }\n", []string{"kids *Array[*SolveNamed_Node]", "func SolveNamed_Fixer_FixList(self *SolveNamed_Fixer, node *SolveNamed_Node)"}},
		{"solve_setter", "p SolveSetter::Work.new([\"a\"]).wrap, SolveSetter::Work.new([\"a\"]).rows, SolveSetter::Work.new([\"a\"]).either\n", []string{"kids *Array[*SolveSetter_Node]"}},
		{"solve_setter", "p SolveSetter::Work.new([\"a\"]).copy(SolveSetter::Node.new(\"b\")), SolveSetter::Work.new([\"a\"]).split\n", []string{"kids *Array[*SolveSetter_Node]"}},
		{"solve_setter", "p SolveSetter::Show.new.call(:loud, SolveSetter::Node.new(\"b\"))\n", []string{"SolveSetter_Show_ShowLoud(self *SolveSetter_Show, node *SolveSetter_Node)"}},
		// a store of something else, wherever it is made, leaves the list untyped
		{"solve_share", "p SolveShare::Share.by_param, SolveShare::Mapped.new.swap\n", []string{"kids *Array[any]"}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()
			out := solveGem(t, tc.file, tc.app)
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("want %q in the generated Go", want)
				}
			}
		})
	}
}
