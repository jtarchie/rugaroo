package compiler

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// compileGemApp compiles app against the gem files (name -> source, under lib/) in a temp dir, as a boot-mode gem program.
func compileGemApp(t *testing.T, gem map[string]string, app string) (string, error) {
	t.Helper()
	_, err := exec.LookPath("ruby")
	if err != nil {
		t.Skip("boot needs ruby")
	}
	dir := t.TempDir()
	lib := filepath.Join(dir, "lib")
	err = os.MkdirAll(lib, 0o750)
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range gem {
		err = os.WriteFile(filepath.Join(lib, name), []byte(src), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	app = "# load_path: lib\n" + app
	appPath := filepath.Join(dir, "app.rb")
	err = os.WriteFile(appPath, []byte(app), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fsys := os.DirFS("../..")
	out, _, err := CompileWithBoot(context.Background(), fsys, fsys, []Source{{Name: "app.rb", Src: []byte(app), Path: appPath}}, []string{lib})
	return string(out), err
}

// `position < b` on an untyped position with an Integer b calls the Integer fast path, which falls back to the dispatcher (decision 535).
func TestUntypedIntOpFastPath(t *testing.T) {
	t.Parallel()
	gem := "class Bs\n  #: (untyped, Array[Integer]) -> untyped\n  def find(position, begins)\n    begins.bsearch_index { |b| position < b }\n  end\nend\n"
	out, err := compileGemApp(t, map[string]string{"bs.rb": gem}, "require \"bs\"\np Bs.new.find(5, [0, 3, 7])\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"rbDynOp_lt_I(position, b)", "func rbDynOp_lt_I(x any, y Integer) any {", "return rbDynOp_lt(rbCall, x, y)"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in the generated Go", want)
		}
	}
}

// A gem's each_char on an untyped receiver walks a String in a typed arm: the block's char is a String, so bytesize and times are static calls (decision 534).
func TestUntypedEachCharStringArm(t *testing.T) {
	t.Parallel()
	gem := "class Oc\n  #: (untyped) -> untyped\n  def build(source)\n    cache = []\n    offset = 0\n    source.each_char do |char|\n      char.bytesize.times { cache << offset }\n      offset += 1\n    end\n    cache\n  end\nend\n"
	out, err := compileGemApp(t, map[string]string{"oc.rb": gem}, "require \"oc\"\np Oc.new.build(\"h\\u00e9\")\n")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(out, "func Oc_Build(")
	if !ok {
		t.Fatal("Oc_Build not emitted")
	}
	body, _, _ = strings.Cut(body, "\n}\n")
	for _, want := range []string{".(String); ok {", "range String.EachChar(", "String.Bytesize(char)"} {
		if !strings.Contains(body, want) {
			t.Errorf("Oc_Build lacks %q:\n%s", want, body)
		}
	}
}
