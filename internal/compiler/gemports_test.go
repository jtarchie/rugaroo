package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// TestPortedGemDirs: rugaroo's files come first, an appended one after the installed gem's own text, and a release they were not written for is an error (decision 603).
func TestPortedGemDirs(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the user cache
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	ports := fstest.MapFS{
		"gemports/sidekiq/sidekiq/adapter.rb":        {Data: []byte("ADAPTER = 1\n")},
		"gemports/sidekiq/sidekiq/manager.append.rb": {Data: []byte("LOCKED = 1\n")},
	}
	install := func(gem string) string {
		lib := filepath.Join(t.TempDir(), "gems", gem, "lib")
		err := os.MkdirAll(filepath.Join(lib, "sidekiq"), 0o750)
		if err == nil {
			err = os.WriteFile(filepath.Join(lib, "sidekiq", "manager.rb"), []byte("OWN = 1\n"), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		return lib
	}
	own, other := install("sidekiq-8.1.8"), install("rack-3.2.0")
	dirs, err := portedGemDirs(ports, []string{own, other})
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 3 || dirs[1] != own || dirs[2] != other || !strings.HasSuffix(filepath.ToSlash(dirs[0]), "/gems/sidekiq-8.1.8/lib") {
		t.Fatalf("dirs = %q", dirs)
	}
	for name, want := range map[string]string{"adapter.rb": "ADAPTER = 1\n", "manager.rb": "OWN = 1\n\nLOCKED = 1\n"} {
		got, rerr := os.ReadFile(filepath.Join(dirs[0], "sidekiq", name)) //nolint:gosec // under t.TempDir()
		if rerr != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, rerr, want)
		}
	}
	_, err = portedGemDirs(ports, []string{install("sidekiq-9.0.0")})
	if err == nil || !strings.Contains(err.Error(), "knows version 8.1.x only; 9.0.0 is installed") {
		t.Errorf("another release: %v", err)
	}
}
