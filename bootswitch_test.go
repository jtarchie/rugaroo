package rugaroo

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rugaroo-ruby/rugaroo/internal/compiler"
)

// TestBootEnvSwitch: a variable a gem only asks about (`return "" unless ENV.fetch("RUBOCOP_DEBUG", false)`) picks the code
// it evaluates, which is compiled as the build machine picked it, with a warning; one whose value is read is still no
// part of the program, whatever else asks about it (decision 628).
func TestBootEnvSwitch(t *testing.T) {
	requireToolchain(t)
	dir := filepath.Join("testdata", "bootswitch")
	path := filepath.Join(dir, "app.rb")
	src, err := os.ReadFile(path) //nolint:gosec // testdata path
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUGAROO_NO_MRI_CACHE", "1") // its key has no environment
	const secret, asked = "build-time-fake", "build-time-asked"
	const rest = "-- not computed at start\n"
	for _, debug := range []string{"", "true", asked} {
		t.Setenv("FAKE_DEBUG", debug)
		if debug == "" {
			_ = os.Unsetenv("FAKE_DEBUG")
		}
		t.Setenv("FAKE_KEY", secret)
		t.Setenv("FAKE_MODE", "production")
		code, warnings, err := compiler.CompileWithBoot(t.Context(), Prelude, GemSigs, []compiler.Source{{Name: "app.rb", Src: src, Path: path}}, loadPath(dir, src))
		if err != nil {
			t.Fatalf("FAKE_DEBUG=%q: %v", debug, err)
		}
		said := strings.Join(warnings, "\n")
		if bytes.Contains(code, []byte("build-time-")) || strings.Contains(said, "build-time-") {
			t.Errorf("FAKE_DEBUG=%q: the Go or a warning holds a variable's value", debug)
		}
		if want := "the environment variable FAKE_DEBUG decides what code the gems evaluate as they load: compiled as on the build machine (decision 628)"; !strings.Contains(said, want) {
			t.Errorf("FAKE_DEBUG=%q: no warning says %q:\n%s", debug, want, said)
		}
		gen := t.TempDir()
		writeModule(t, gen)
		err = os.WriteFile(filepath.Join(gen, "main.go"), code, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		ruby, _ := rubyOutput(t, dir, "app.rb", src, progIO{}, nil)
		want, _, _ := strings.Cut(ruby.Stdout, rest)
		r := binOutput(t, dir, progIO{}, goBuild(t, gen, "-l"), nil)
		got, kept, _ := strings.Cut(r.Stdout, rest)
		if want == "" || got != want {
			t.Errorf("FAKE_DEBUG=%q: got\n%swant\n%s%s", debug, got, want, r.Stderr)
		}
		if kept != "NotImplementedError\nNotImplementedError\n" {
			t.Errorf("FAKE_DEBUG=%q: a value read as the gem loaded: %s", debug, kept)
		}
	}
}
