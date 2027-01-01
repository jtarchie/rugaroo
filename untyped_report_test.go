package rugaroo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUntypedReport: RUGAROO_UNTYPED_REPORT counts the dynamic calls the warnings name, groups them by root, and gives an inferred parameter the type graph's reason it is untyped (decision 504).
func TestUntypedReport(t *testing.T) {
	main := filepath.Join("testdata", "run", "gem_inference.rb")
	src, err := os.ReadFile(main) //nolint:gosec // our fixture
	if err != nil {
		t.Fatal(err)
	}
	t.Run("graph", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "report.txt")
		t.Setenv("RUGAROO_UNTYPED_REPORT", path)
		t.Setenv("RUGAROO_GEM_WARNINGS", "1")
		_, warnings, err := gemCompile(filepath.Dir(main), src)(t.Context(), main, src, filepath.Join("testdata", "run", "gem_inference", "lib"))
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		for _, w := range warnings {
			if strings.Contains(w, "dynamic call") {
				calls++
			}
			if strings.Contains(w, "\x00") {
				t.Errorf("a report entry among the warnings: %q", w)
			}
		}
		data, err := os.ReadFile(path) //nolint:gosec // the test's own temp file
		if err != nil {
			t.Fatal(err)
		}
		report := string(data)
		if calls == 0 || !strings.Contains(report, fmt.Sprintf(": %d dynamic call sites, ", calls)) {
			t.Errorf("the report does not count the %d dynamic calls the warnings name:\n%s", calls, report)
		}
		sites := 0
		for line := range strings.Lines(report) {
			var rank, n int
			_, err := fmt.Sscanf(strings.TrimSpace(line), "%d. %d sites:", &rank, &n)
			if err == nil {
				sites += n
			}
		}
		if sites != calls {
			t.Errorf("the roots hold %d sites, the warnings %d", sites, calls)
		}
		if !strings.Contains(report, "param CycStrings#advance(p) at testdata/run/gem_inference/lib/cyc_gem.rb:18\n      why: the type graph left it untyped: ") {
			t.Errorf("no reason for CycStrings#advance(p), which the graph leaves untyped:\n%s", report)
		}
	})
}

// TestSigOracle: RUGAROO_SIG_ORACLE compiles a gem without its signatures and lists what each says beside what inference found.
func TestSigOracle(t *testing.T) {
	main := filepath.Join("testdata", "run", "gem_sigs.rb")
	src, err := os.ReadFile(main) //nolint:gosec // our fixture
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "report.txt")
	t.Setenv("RUGAROO_UNTYPED_REPORT", path)
	t.Setenv("RUGAROO_SIG_ORACLE", "1")
	_, _, err = gemCompile(filepath.Dir(main), src)(t.Context(), main, src, filepath.Join("testdata", "run", "gem_sigs", "lib"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	verdicts := map[string]int{}
	for line := range strings.Lines(string(data)) {
		if f := strings.Split(line, "\t"); f[0] == "oracle" {
			if len(f) != 9 {
				t.Errorf("%d fields, want 9: %q", len(f), line)
			}
			verdicts[f[1]]++
		}
	}
	if verdicts["same"] == 0 || verdicts["miss"] == 0 {
		t.Errorf("no signature both agrees and tells inference something: %v", verdicts)
	}
}
