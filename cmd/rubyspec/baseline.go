package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// example is one example's outcome: pass, fail, error, skip, crash (it ended or hung the run) or fatal (a spec file or directory that produced nothing).
type example struct {
	key, outcome string
}

// recorded is a directory's part of the baseline: how many examples it had, and those that did not pass.
type recorded struct {
	total int
	known []example
}

// baseline is what a run is compared with, by directory. Only what does not pass is listed: a new name there is a regression, and total catches examples that no longer run at all.
type baseline map[string]*recorded

// flaky is an outcome only a person writes: the example is left out of the comparison, and -record keeps the line.
const flaky = "flaky"

const baselineHead = "# ruby/spec under rugaroo: what does not pass, by directory (decision 631). Written by `go run ./cmd/rubyspec -record language core library` in the morning job's container; `flaky` is written by hand and kept.\n# specs "

// baselinePath is this platform's recording: platform guards decide which examples exist, so another platform's says nothing here.
func baselinePath() string {
	return filepath.Join("testdata", "rubyspec", runtime.GOOS+"-"+runtime.GOARCH+".txt")
}

// readBaseline answers an empty baseline for a missing file.
func readBaseline(path string) (baseline, error) {
	f, err := os.Open(path) //nolint:gosec // a developer-chosen path
	if errors.Is(err, fs.ErrNotExist) {
		return baseline{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("baseline: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, commit, err := parseBaseline(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if commit != specCommit {
		return nil, fmt.Errorf("%s was recorded on ruby/spec %s, not the pinned %s: delete it and run with -record", path, commit, specCommit)
	}
	return b, nil
}

func parseBaseline(in io.Reader) (baseline, string, error) {
	b, commit := baseline{}, ""
	var dir *recorded
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if c, ok := strings.CutPrefix(line, "# specs "); ok {
			commit = c
		}
		if line == "" || line[0] == '#' {
			continue
		}
		if name, ok := strings.CutPrefix(line, "== "); ok {
			dir = &recorded{}
			var at string
			_, err := fmt.Sscanf(name, "%s %d", &at, &dir.total)
			if err != nil {
				return nil, "", fmt.Errorf("line %d: %w", n, err)
			}
			b[at] = dir
			continue
		}
		outcome, key, ok := strings.Cut(line, "\t")
		if !ok || dir == nil {
			return nil, "", fmt.Errorf("line %d: not `outcome<TAB>example`: %q", n, line)
		}
		dir.known = append(dir.known, example{key, outcome})
	}
	return b, commit, sc.Err() //nolint:wrapcheck // the caller names the file
}

func (b baseline) write(out io.Writer) error {
	var s strings.Builder
	s.WriteString(baselineHead + specCommit + "\n")
	for _, name := range slices.Sorted(maps.Keys(b)) {
		fmt.Fprintf(&s, "\n== %s %d\n", name, b[name].total)
		lines := make([]string, len(b[name].known))
		for i, e := range b[name].known {
			lines[i] = e.outcome + "\t" + e.key + "\n"
		}
		slices.SortFunc(lines, func(x, y string) int { // by example, so an outcome that changes keeps its place
			_, xk, _ := strings.Cut(x, "\t")
			_, yk, _ := strings.Cut(y, "\t")
			return strings.Compare(xk+x, yk+y)
		})
		s.WriteString(strings.Join(lines, ""))
	}
	_, err := io.WriteString(out, s.String())
	return err //nolint:wrapcheck // the caller names the file
}

// saveBaseline writes b through a sibling file, so an interrupted write never leaves half a recording.
func saveBaseline(path string, b baseline) error {
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		return fmt.Errorf("baseline: %w", err)
	}
	var s strings.Builder
	err = b.write(&s)
	if err == nil {
		err = os.WriteFile(path+".tmp", []byte(s.String()), 0o600)
	}
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		return fmt.Errorf("baseline: %w", err)
	}
	return nil
}

// record replaces the directories that ran, and keeps the others and every flaky line.
func (b baseline) record(results []*result) {
	for _, r := range results {
		now := r.recorded()
		if old := b[r.name]; old != nil {
			for _, e := range old.known {
				if e.outcome == flaky {
					now.known = slices.DeleteFunc(now.known, func(n example) bool { return n.key == e.key })
					now.known = append(now.known, e)
				}
			}
		}
		b[r.name] = now
	}
}

// recorded is the run in the baseline's terms.
func (r *result) recorded() *recorded {
	out := &recorded{total: len(r.examples)}
	for _, e := range r.examples {
		if e.outcome != "pass" {
			out.known = append(out.known, e)
		}
	}
	if r.fatal != "" {
		out.known = append(out.known, example{r.name, "fatal"})
	}
	for _, f := range r.failedFiles {
		file, _, _ := strings.Cut(f, ": ")
		out.known = append(out.known, example{file, "fatal"})
	}
	return out
}

// compare answers what does not pass now and did, and what passes now and did not. Two examples can share a name, so names are counted. A file that did not compile when recorded and does now adds examples no recording names: while the directory grew by at least as many as are unlisted, those are its, not regressions.
func compare(was, now *recorded) (regressed, passing []example) {
	left := map[string]int{}
	ignore := map[string]bool{}
	for _, e := range was.known {
		left[e.key]++
		ignore[e.key] = ignore[e.key] || e.outcome == flaky
	}
	for _, e := range now.known {
		left[e.key]--
		if left[e.key] < 0 && !ignore[e.key] {
			regressed = append(regressed, e)
		}
	}
	if gone := was.total - now.total; gone > 0 {
		regressed = append(regressed, example{fmt.Sprintf("%d of %d examples no longer run", gone, was.total), "gone"})
	}
	for _, e := range was.known {
		if left[e.key] > 0 && !ignore[e.key] {
			left[e.key]--
			passing = append(passing, e)
		}
	}
	fatal := func(e example) bool { return e.outcome == "fatal" }
	if slices.ContainsFunc(passing, fatal) && !slices.ContainsFunc(regressed, fatal) && len(regressed) <= now.total-was.total {
		regressed = nil
	}
	return regressed, passing
}

// check compares each result with the baseline and prints the differences. A directory with regressions runs once more by itself, and only what fails both times counts: a loaded machine makes a slow example look hung. It answers whether the run is bad.
func (b baseline) check(results []*result, again func(*result) *result, out io.Writer) bool {
	bad, better := 0, 0
	var s strings.Builder
	for _, r := range results {
		was := b[r.name]
		if was == nil { // no baseline: only a program without results is bad, as before there was one
			if exitCode([]*result{r}) != 0 {
				bad++
			}
			continue
		}
		regressed, passing := compare(was, r.recorded())
		if len(regressed) > 0 {
			second, _ := compare(was, again(r).recorded())
			regressed = slices.DeleteFunc(regressed, func(e example) bool {
				return !slices.ContainsFunc(second, func(s example) bool { return s.key == e.key || s.outcome == "gone" && e.outcome == "gone" })
			})
		}
		for _, e := range regressed {
			fmt.Fprintf(&s, "REGRESSED %s: %s\t%s\n", r.name, e.outcome, e.key)
		}
		for _, e := range passing {
			fmt.Fprintf(&s, "newly passing %s: %s\t%s\n", r.name, e.outcome, e.key)
		}
		bad, better = bad+len(regressed), better+len(passing)
	}
	fmt.Fprintf(&s, "\nbaseline: %d regressed, %d newly passing", bad, better)
	if better > 0 {
		s.WriteString(" (hold them with -record)")
	}
	s.WriteString("\n")
	_, _ = io.WriteString(out, s.String())
	return bad > 0
}

// testNumber is minitest's number in a test's name, which moves when an example above it does.
var testNumber = regexp.MustCompile(`#test_\d{4}_`)

func exampleKey(test string) string { return testNumber.ReplaceAllString(test, "#") }

var outcomes = map[string]string{".": "pass", "F": "fail", "E": "error", "S": "skip"}

// examplesOf reads minitest -v's report. A result alone on its line belongs to the test last started: a thread's exception report landed between them.
func examplesOf(output string) []example {
	var out []example
	started := ""
	for _, line := range strings.Split(output, "\n") {
		if m := startedTest.FindStringSubmatch(line); m != nil {
			started = m[1]
		}
		if m := testLine.FindStringSubmatch(line); m != nil {
			out = append(out, example{exampleKey(started), outcomes[m[1]]})
		}
	}
	return out
}
