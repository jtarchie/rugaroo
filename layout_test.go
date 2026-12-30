package rugaroo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPackages: a program laid out as packages prints what MRI prints, its backtrace included, and its namespaces, gems and
// files are where decision 597 puts them.
func TestPackages(t *testing.T) {
	skipSlow(t)
	requireToolchain(t)
	for name, files := range map[string][]string{
		"015_namespaces": {"main.go"},
		"078_backtrace":  {"main.go"},
		"116_cuba_web":   {"rack/builder.go", "cuba/cuba.go", "rackup/server.go", "0_hooks.go", "main.go"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join("examples", name)
			file := filepath.Join(dir, "main.rb")
			src, err := os.ReadFile(file) //nolint:gosec // repo path
			if err != nil {
				t.Fatal(err)
			}
			code, _, err := CompileWithGems(t.Context(), file, src)
			if err != nil {
				t.Fatal(err)
			}
			gen := t.TempDir()
			why, err := WritePackages(gen, "gen", code)
			if err != nil || why != "" {
				t.Fatal(why, err)
			}
			for _, f := range append(files, "internal/rt/string.go") {
				_, err = os.Stat(filepath.Join(gen, f))
				if err != nil {
					t.Error(err)
				}
			}
			want, _, wantCode, err := runIO(t, dir, progIO{}, "ruby", "main.rb")
			if err != nil {
				t.Fatal(err)
			}
			got, stderr, code2, err := runIO(t, dir, progIO{}, goBuild(t, gen, ""))
			if err != nil || got != want || code2 != wantCode {
				t.Errorf("exit %d, want %d; %v\n%s\n--- got\n%s--- want\n%s", code2, wantCode, err, stderr, got, want)
			}
		})
	}
}

// TestLibrary: a Go module imports a Ruby library: plain values, blocks, iterators, exceptions as errors, a subclass behind its
// parent's type, and fifty goroutines under the race detector.
func TestLibrary(t *testing.T) {
	skipSlow(t)
	t.Setenv("RUGAROO_LIBRARY", "1")
	src, err := os.ReadFile("testdata/library/shop.rb")
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := Compile(t.Context(), "testdata/library/shop.rb", src)
	if err != nil {
		t.Fatal(err)
	}
	gen := t.TempDir()
	err = WriteLibrary(gen, "example.com/shop", code)
	if err != nil {
		t.Fatal(err)
	}
	caller, err := os.ReadFile("testdata/library/main.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	// beside the library, not in it: Go keeps internal/ from any other module
	use := t.TempDir()
	mod := strings.Replace(GoMod, "module gen\n", "module caller\n\nreplace example.com/shop => "+gen+"\n\nrequire example.com/shop v0.0.0\n", 1)
	for name, text := range map[string]string{"go.mod": mod, "go.sum": GoSum(), "main.go": string(caller)} {
		err = os.WriteFile(filepath.Join(use, name), []byte(text), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/library/want.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, stderr, exit, err := runIO(t, use, progIO{}, "go", "run", "-race", ".")
	if err != nil || exit != 0 || got != string(want) {
		t.Errorf("exit %d; %v\n%s\n--- got\n%s--- want\n%s", exit, err, stderr, got, want)
	}
}

// TestPackagesCoreFiles: a core class's type and what the compiler writes for it are in the file named for its prelude file,
// and a prelude/go file's Go file holds only its own helpers (#301).
func TestPackagesCoreFiles(t *testing.T) {
	want := map[string]string{
		"type String string": "string.go", "type Integer int": "integer.go", "type Array[": "array.go", "type Hash[": "hash.go",
		"type Object struct": "object.go", "type Exception struct": "exception.go", "type KeyError struct": "exception.go",
		"func NewErrno_ENOENT(": "exception.go", "func (*Array[E]) rbFrom(": "go_array.go",
	}
	for name, c := range map[string]struct {
		src  string
		yaml bool
	}{
		"core": {"h = {\"a\" => [1, 2]}\nputs h[\"a\"]&.size\nputs h.fetch(\"b\")\n", false},
		"yaml": {"require \"yaml\"\nh = {\"a\" => [1, 2]}\nputs h.to_yaml\nputs h.fetch(\"b\")\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			code, _, err := Compile(t.Context(), "main.rb", []byte(c.src))
			if err != nil {
				t.Fatal(err)
			}
			files, err := Packages(code, "gen")
			if err != nil {
				t.Fatal(err)
			}
			for decl, file := range want {
				for f, text := range files {
					if in := strings.Contains(string(text), "\n"+decl); in != (f == "internal/rt/"+file) {
						t.Errorf("%q in %s: %v; it belongs in %s alone", decl, f, in, file)
					}
				}
			}
			if _, ok := files["internal/rt/go_yaml.go"]; ok != c.yaml {
				t.Errorf("go_yaml.go written: %v, want %v", ok, c.yaml)
			}
		})
	}
}
