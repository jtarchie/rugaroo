//go:build deep

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/rugaroo-ruby/rugaroo" // the test builds rugaroo with a command go test does not see: a changed compiler or prelude must not answer (cached)
)

// TestSeed is the short run of the deep lane (#328): the same programs every time, so what fails here is a silent
// difference or Go that does not build which a change brought in. A new seed's finds come from `difftest` itself.
func TestSeed(t *testing.T) {
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	r := &runner{timeout: 10 * time.Second, cache: filepath.Join(cache, "rugaroo-difftest", "go-build"), limit: 4000 << 20} // the command's own
	err = r.setup(t.Context(), t.TempDir(), "../../.mri-version")
	if err != nil {
		t.Fatal(err)
	}
	list, err := readKnown("../../testdata/difftest/known")
	if err != nil {
		t.Fatal(err)
	}
	o := options{seed: 328, n: 60, jobs: 4, size: 40, shrinking: 2 * time.Minute, print: -1}
	s := &session{runner: r, options: o, known: list, kinds: map[Kind]int{}, reasons: map[string]int{}, groups: map[string][]*group{}}
	bugs, err := s.generate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if bugs > 0 {
		t.Errorf("%d new differences, shown above; `go run ./cmd/difftest -seed %d -n %d` finds them again", bugs, o.seed, o.n)
	}
}
