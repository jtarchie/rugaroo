package rugaroo

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rugaroo-ruby/rugaroo/internal/compiler"
)

// TestBootEnv: what a gem makes of the environment as it loads is made again when the program starts, and nothing of the
// build machine's is in the Go (decision 628). Each binary runs under environments it was not built under, against MRI.
func TestBootEnv(t *testing.T) {
	requireToolchain(t)
	dir := filepath.Join("testdata", "bootenv")
	path := filepath.Join(dir, "app.rb")
	src, err := os.ReadFile(path) //nolint:gosec // testdata path
	if err != nil {
		t.Fatal(err)
	}
	const secret = "build-time-fake"
	unset := []string{}
	run := []string{"FAKE_KEY=run-time-fake", "FAKE_COUNT=9", "FAKE_MODE=production", "FAKE_SWITCH=on"}
	built := [][]string{{"FAKE_KEY=" + secret, "FAKE_COUNT=7", "FAKE_SWITCH=on"}, {"FAKE_KEY=" + secret, "FAKE_COUNT=8"}, unset}
	codes := make([][]byte, len(built))
	for i, env := range built {
		for _, kv := range []string{"FAKE_KEY", "FAKE_COUNT", "FAKE_MODE", "FAKE_SWITCH"} {
			t.Setenv(kv, "") // so the test's end puts back what was there
			_ = os.Unsetenv(kv)
		}
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			t.Setenv(k, v)
		}
		code, warnings, err := compiler.CompileWithBoot(t.Context(), Prelude, GemSigs, []compiler.Source{{Name: "app.rb", Src: src, Path: path}}, loadPath(dir, src))
		if err != nil {
			t.Fatalf("rugaroo: %v", err)
		}
		codes[i] = code
		said := strings.Join(warnings, "\n")
		if bytes.Contains(code, []byte(secret)) || strings.Contains(said, secret) {
			t.Errorf("build %d: the Go or a warning holds the build's value", i)
		}
		for _, want := range []string{
			"EnvBase#passed_key reads a value made from the environment variable FAKE_KEY, read at ",
			"EnvBase#evaluated reads a value made from the environment variable FAKE_KEY, read at ",
			"EnvBase#passed_mode may be made from the environment variable FAKE_MODE, read at ",
			"compiled as on the build machine (decision 628)",
		} {
			if !strings.Contains(said, want) {
				t.Errorf("build %d: no warning says %q", i, want)
			}
		}
	}
	if !bytes.Equal(codes[0], codes[1]) || !bytes.Equal(codes[0], codes[2]) {
		t.Error("the Go depends on the environment of the build")
	}
	for _, kv := range []string{"FAKE_KEY", "FAKE_COUNT", "FAKE_MODE", "FAKE_SWITCH"} {
		_ = os.Unsetenv(kv)
	}
	gen := t.TempDir()
	writeModule(t, gen)
	err = os.WriteFile(filepath.Join(gen, "main.go"), codes[0], 0o600)
	if err != nil {
		t.Fatal(err)
	}
	bin := goBuild(t, gen, "-l")
	t.Setenv("RUGAROO_NO_MRI_CACHE", "1") // its key has no environment
	const rest = "-- not computed at start\n"
	for _, env := range [][]string{unset, run, {"FAKE_KEY=", "FAKE_COUNT=3", "FAKE_MODE=test"}} {
		pio := progIO{env: env}
		mri, _ := rubyOutput(t, dir, "app.rb", src, pio, nil)
		want, _, _ := strings.Cut(mri.Stdout, rest)
		r := binOutput(t, dir, pio, bin, nil)
		got, kept, _ := strings.Cut(r.Stdout, rest)
		if want == "" || got != want {
			t.Errorf("%q: got\n%swant\n%s%s", env, got, want, r.Stderr)
		}
		if kept != "passed block raised\nclass_eval raised\npassed comparison false\ndeclared other\n" {
			t.Errorf("%q: what no call can compute:\n%s", env, kept)
		}
	}
}
