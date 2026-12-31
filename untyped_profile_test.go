package rugaroo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestDynTypes: a RUGAROO_DYN_COUNT=types build writes, after each dynamic call site's count, how many receivers of each Go type it saw (scripts/untyped-profile).
func TestDynTypes(t *testing.T) {
	src := []byte(`# frozen_string_literal: true

class Cat
  def noise #: () -> String
    "meow"
  end
end

class Dog
  def noise #: () -> String
    "woof"
  end
end

# @rbs (untyped) -> untyped
def noise_of(x)
  x&.noise
end

p noise_of(Cat.new), noise_of(Dog.new), noise_of(Cat.new), noise_of(nil)
`)
	t.Setenv("RUGAROO_DYN_COUNT", "types")
	dir := transpile(t, "dyn_types.rb", src)
	hits := filepath.Join(dir, "hits.txt")
	cmd := exec.CommandContext(t.Context(), goBuild(t, dir, "-l")) //nolint:gosec // the binary this test built
	cmd.Env = append(os.Environ(), "RUGAROO_DYN_HITS="+hits)
	out, err := cmd.Output()
	if err != nil || string(out) != "\"meow\"\n\"woof\"\n\"meow\"\nnil\n" {
		t.Fatalf("output %q, %v", out, err)
	}
	data, err := os.ReadFile(hits) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{" noise on untyped argc=0\t", "\t*main.Cat=2", "\t*main.Dog=1"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("no %q in the hits:\n%s", want, data)
		}
	}
}
