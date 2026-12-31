package rugaroo

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestNumberSweep: no core method given a number whose class only the run knows answers differently from MRI (decision 610).
func TestNumberSweep(t *testing.T) {
	t.Parallel()
	slot(t)
	bin := filepath.Join(t.TempDir(), "rugaroo")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./cmd/rugaroo").CombinedOutput() //nolint:gosec // bin is our TempDir
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err = exec.CommandContext(t.Context(), "ruby", "scripts/number-sweep", bin).CombinedOutput() //nolint:gosec // bin is ours
	if err != nil {
		t.Fatalf("scripts/number-sweep: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
