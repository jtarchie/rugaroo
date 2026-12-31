package rugaroo

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rugaroo-ruby/rugaroo/internal/compiler"
)

// compiled is what a compile gave: an error's text stands for the Go.
type compiled struct {
	code     []byte
	warnings []string
}

func (a compiled) same(b compiled) bool {
	return bytes.Equal(a.code, b.code) && slices.Equal(a.warnings, b.warnings)
}

// compileCached compiles the program at path as the tests that build it do, with the CLI's caches on or off.
func compileCached(ctx context.Context, path string) compiled {
	src, err := os.ReadFile(path) //nolint:gosec // a repo or a temp path
	if err != nil {
		return compiled{code: []byte(err.Error())}
	}
	compile := gemCompile(filepath.Dir(path), src)
	if len(directives(src, "trace")) > 0 {
		compile = func(ctx context.Context, name string, _ []byte, lp ...string) ([]byte, []string, error) {
			return CompileTrace(ctx, name, [][]string{nil}, nil, lp...)
		}
	}
	code, warnings, err := compile(ctx, path, src, loadPath(filepath.Dir(path), src)...)
	if err != nil {
		return compiled{code: []byte("error: " + err.Error())}
	}
	return compiled{code, warnings}
}

// TestWarmCache: a program compiles to the same Go and warnings with no cache, as it writes its cache entry, and from the
// entry, twice (decision 634). A few programs that each take another way through the compile; RUGAROO_WARM_ALL=1 takes every
// example and testdata/run file. Not parallel: the caches are switched on for the process.
func TestWarmCache(t *testing.T) {
	requireToolchain(t)
	files := []string{
		"testdata/run/p_value_output.rb", // Strings held untyped (decision 619)
		"testdata/run/gem_callbacks.rb",  // a traced gem program
		"testdata/run/gem_strings.rb",    // a gem that shares the program's Strings
		"examples/064_observable/main.rb",
	}
	if os.Getenv("RUGAROO_WARM_ALL") != "" {
		files = nil
		for _, glob := range []string{"testdata/run/*.rb", "examples/*/main.rb"} {
			found, err := filepath.Glob(glob)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, found...)
		}
	}
	t.Setenv("HOME", t.TempDir()) // os.UserCacheDir: not the developer's
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("RUGAROO_NO_OUTPUT_CACHE", "1")
	want := make([]compiled, len(files))
	defer compiler.SetInferCache(false)
	for _, pass := range []string{"no cache", "cold", "warm", "warm again", "output cache cold", "output cache warm"} {
		compiler.SetInferCache(pass != "no cache")
		if strings.HasPrefix(pass, "output") {
			t.Setenv("RUGAROO_NO_OUTPUT_CACHE", "")
		}
		t.Run(pass, func(t *testing.T) {
			for i, f := range files {
				t.Run(f, func(t *testing.T) {
					t.Parallel()
					slot(t)
					got := compileCached(t.Context(), f)
					if pass == "no cache" {
						want[i] = got
					} else if !got.same(want[i]) {
						t.Errorf("not what a compile with no cache gives: %d bytes of Go and %d warnings, want %d and %d", len(got.code), len(got.warnings), len(want[i].code), len(want[i].warnings))
					}
				})
			}
		})
	}
}

// TestWarmCacheEdits: over the cache that earlier versions of a program left, each version compiles to what it does with
// none, and so does a program of the same text in another directory (decision 634).
func TestWarmCacheEdits(t *testing.T) {
	requireToolchain(t)
	const app = "require_relative \"lib\"\n\nclass Box\n  def initialize(v)\n    @v = v\n  end\n\n  def show(n) = \"#{@v}#{n}\"\nend\n\ndef never(y) = y.to_s\n\nputs Box.new(1).show(2)\nputs word(3)\n"
	const lib = "def word(n) = n + 1\n"
	type edit struct{ file, text string }
	edits := []edit{
		{"main.rb", strings.Replace(app, "show(2)", "show(7)", 1)},
		{"main.rb", strings.Replace(app, "show(2)", "show(\"s\")", 1)},
		{"main.rb", strings.Replace(app, "new(1)", "new(nil)", 1)},
		{"main.rb", app + "puts never(1.5)\n"},
		{"main.rb", app + "\ndef more(a, b) = a * b\nputs more(2, 3)\n"},
		{"main.rb", app + "\nt = +\"a\"\nu = t\nu << \"b\"\nputs t\n"},
		{"main.rb", app},
		{"lib.rb", "def word(n) = n + 1.5\n"},
		{"lib.rb", "def word(n) = [n, never(n)].inspect\n"},
		{"sig/box.rbs", "class Box\n  def show: (Integer | String n) -> String\nend\n"},
		{"sig/box.rbs", "class Box\n  def show: (Integer n) -> String\nend\n"},
		{"main.rbs", "class Box\n  def show: (untyped n) -> String\nend\n"},
		{"lib.rb", lib},
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	defer compiler.SetInferCache(false)
	for _, off := range []string{"1", ""} {
		t.Setenv("RUGAROO_NO_OUTPUT_CACHE", off)
		top := t.TempDir()
		main := filepath.Join(top, "a", "main.rb")
		write := func(path, text string) {
			t.Helper()
			err := os.MkdirAll(filepath.Dir(path), 0o750)
			if err != nil {
				t.Fatal(err)
			}
			err = os.WriteFile(path, []byte(text), 0o600)
			if err != nil {
				t.Fatal(err)
			}
		}
		check := func(what, path string) compiled {
			t.Helper()
			compiler.SetInferCache(false)
			want := compileCached(t.Context(), path)
			compiler.SetInferCache(true)
			for _, pass := range []string{"first", "second"} {
				if got := compileCached(t.Context(), path); !got.same(want) {
					t.Errorf("output cache off %q, %s: the %s compile is not what one with no cache gives", off, what, pass)
				}
			}
			return want
		}
		write(main, app)
		write(filepath.Join(top, "a", "lib.rb"), lib)
		a := check("as written", main)
		for i, e := range edits {
			write(filepath.Join(top, "a", e.file), e.text)
			check("edit "+string(rune('a'+i))+" of "+e.file, main)
		}
		other := filepath.Join(top, "b", "main.rb")
		write(other, app)
		write(filepath.Join(top, "b", "lib.rb"), "def word(n) = \"other\" * n\n")
		if b := check("the same text elsewhere", other); b.same(a) {
			t.Error("the two programs should differ")
		}
	}
}
