package rugaroo

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rugaroo-ruby/rugaroo/internal/compiler"
)

// TestBootRandom: a value Ruby makes anew each run is never compiled in, wherever the load phase kept it: two runs of one
// binary must differ (decision 626). A failure names the line, never the value.
func TestBootRandom(t *testing.T) {
	requireToolchain(t)
	t.Parallel()
	slot(t)
	dir := filepath.Join("testdata", "random")
	src, err := os.ReadFile(filepath.Join(dir, "app.rb")) //nolint:gosec // testdata path
	if err != nil {
		t.Fatal(err)
	}
	compile := func(name string) ([]byte, []string, error) {
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path) //nolint:gosec // testdata path
		if err != nil {
			t.Fatal(err)
		}
		return compiler.CompileWithBoot(t.Context(), Prelude, GemSigs, []compiler.Source{{Name: name, Src: data, Path: path}}, loadPath(dir, data))
	}
	code, warnings, err := compile("app.rb")
	if err != nil {
		t.Fatalf("rugaroo: %v", err)
	}
	for _, want := range []string{"RandomKid#passed_key", "RandomKid#evaluated"} { // what will raise is said at compile time
		if !strings.Contains(strings.Join(warnings, "\n"), want+" reads a value Ruby makes anew each run") {
			t.Errorf("no warning names %s", want)
		}
	}
	again, _, err := compile("app.rb")
	if err != nil {
		t.Fatalf("rugaroo: %v", err)
	}
	if !bytes.Equal(code, again) {
		t.Error("two compiles of one program differ: a value of the boot run is in the Go")
	}
	gen := t.TempDir()
	writeModule(t, gen)
	err = os.WriteFile(filepath.Join(gen, "main.go"), code, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	bin := goBuild(t, gen, "-l")
	runs := make([][]string, 2)
	for i, pio := range []progIO{{}, {env: []string{"RUGAROO_BOOT_CHECK=1"}}} { // the second takes a load-time branch boot did not
		r := binOutput(t, dir, pio, bin, nil)
		if r.Code != 0 {
			t.Fatalf("run %d: exit %d: %s", i, r.Code, r.Stderr)
		}
		runs[i] = strings.Split(strings.TrimSpace(r.Stdout), "\n")
	}
	want := strings.Count(string(src), "\nputs ")
	if len(runs[0]) != want || len(runs[1]) != want {
		t.Fatalf("%d and %d lines, want %d", len(runs[0]), len(runs[1]), want)
	}
	fixed := map[string]bool{"same year true true": true, "same inherited setting true": true, "same branch true": true, "same each its own false false": true, "same fixed fixed fixed fixed": true}
	for i, line := range runs[0] {
		kind, rest, _ := strings.Cut(line, " ")
		name := rest[:strings.LastIndex(rest, " ")]
		switch kind {
		case "new":
			if line == runs[1][i] {
				t.Errorf("%s: both runs of one binary have the same value", name)
			}
		case "same":
			if !fixed[line] || line != runs[1][i] {
				t.Errorf("%s: got %q and %q", name, line, runs[1][i])
			}
		case "unset":
			if !strings.HasSuffix(line, " raised") {
				t.Errorf("%s: a value boot captured was read", name)
			}
		}
	}

	_, _, err = compile("const.rb")
	if err == nil || !strings.Contains(err.Error(), "random_const.rb:5: const_set of RandomConst::ONE") {
		t.Errorf("a constant holding a random value of the boot run: err = %v", err)
	}
}

// TestSinatraCompilesTheSame: Sinatra's default session_secret is random, and nothing of it reaches the Go (#303).
// TestBootRandom has the same shape (RandomSettings) in seconds.
func TestSinatraCompilesTheSame(t *testing.T) {
	skipSlow(t)
	requireToolchain(t)
	t.Parallel()
	slot(t)
	dir := filepath.Join("examples", "145_sinatra_web")
	src, err := os.ReadFile(filepath.Join(dir, "main.rb")) //nolint:gosec // an example
	if err != nil {
		t.Fatal(err)
	}
	var first []byte
	for i := range 2 {
		code, _, err := gemCompile(dir, src)(t.Context(), filepath.Join(dir, "main.rb"), src)
		if err != nil {
			t.Fatalf("rugaroo: %v", err)
		}
		if i == 1 && !bytes.Equal(first, code) {
			t.Error("two compiles of one program differ")
		}
		first = code
	}
}
