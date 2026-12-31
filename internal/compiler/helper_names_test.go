package compiler

import (
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var helperDeclRe = regexp.MustCompile(`(?:\) |\\t|\n\s+)_([A-Z][A-Za-z0-9_]*)\(`)

// helperNamesIn collects the `_X(` helper names declared in dir's non-test Go files.
func helperNamesIn(t *testing.T, dir string, found map[string]bool) {
	t.Helper()
	fsys := os.DirFS(dir)
	files, err := fs.Glob(fsys, "*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "0_stubs.go" { // the stubs TestPreludeGo generates are class types, not helpers
			continue
		}
		src, err := fs.ReadFile(fsys, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range helperDeclRe.FindAllSubmatch(src, -1) {
			found[string(m[1])] = true
		}
	}
}

// TestHelperMethodNames checks helperMethodNames lists every fixed `_X(` helper the compiler and prelude/go declare.
func TestHelperMethodNames(t *testing.T) {
	t.Parallel()
	found := map[string]bool{}
	helperNamesIn(t, ".", found)
	helperNamesIn(t, "../../prelude/go", found)
	var missing []string
	for n := range found {
		if !helperMethodNames[n] {
			missing = append(missing, n)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Errorf("helperMethodNames lacks %v: a program class of that name would collide with the helper", missing)
	}
}
