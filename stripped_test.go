package rugaroo

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// strippedFile records what does not compile once its annotations are gone: a gap in inference, not a wrong answer. It may only shrink (decision 629).
const strippedFile = "testdata/stripped.tsv"

// strippedSkips lists the programs the lane leaves out and the wrong answers it knows, each with its reason, in laneSkips' format.
const strippedSkips = "testdata/stripped-skip.txt"

const strippedHeader = "program\ttest\terror\n"

// strippedRow is a program that fails to compile, or one test method of a minitest file.
type strippedRow struct{ program, test string }

// TestStripped compiles the examples, testdata/run and testdata/test without their type annotations and holds them to MRI, so what
// an annotation usually hides shows: a wrong answer, Go that does not build and an internal error fail; a compile error must be in strippedFile.
func TestStripped(t *testing.T) {
	requireToolchain(t)
	if os.Getenv("RUGAROO_COMPILER") != "" || !shapeLane() {
		t.Skip("another lane's compile errors are not the recorded ones")
	}
	t.Parallel()
	root, touched := strippedTree(t)
	recorded, err := readStripped()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	updated := maps.Clone(recorded)
	if *updateShapes {
		t.Cleanup(func() { writeStripped(t, updated) })
	}
	for _, kind := range []struct{ name, glob, suite string }{
		{"example", "examples/*/main.rb", "TestExamples/each/"},
		{"run", "testdata/run/*.rb", "TestRun/"},
		{"test", "testdata/test/*_test.rb", "TestMinitest/"},
	} {
		for _, rb := range mustGlob(t, kind.glob) {
			name := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(rb), ".rb"), "_test")
			if kind.name == "example" {
				name = filepath.Base(filepath.Dir(rb))
			}
			t.Run(kind.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				slot(t)
				if !touched.in(t, rb) && os.Getenv("RUGAROO_RUN_SKIPPED") == "" {
					t.Skip("no annotations: " + kind.suite + name + " runs the same source")
				}
				got := testStripped(t, filepath.Join(root, rb), kind.suite+name)
				program := kind.name + "/" + name
				if !*updateShapes {
					checkStripped(t, program, recorded, got)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				maps.DeleteFunc(updated, func(r strippedRow, _ string) bool { return r.program == program })
				for test, msg := range got {
					updated[strippedRow{program, test}] = msg
				}
			})
		}
	}
}

// checkStripped holds one program's compile errors, by test method ("" is the whole program), to the recorded ones. A changed message is only logged: the wording is not the point.
func checkStripped(t *testing.T, program string, recorded map[strippedRow]string, got map[string]string) {
	t.Helper()
	for _, test := range slices.Sorted(maps.Keys(got)) {
		want, ok := recorded[strippedRow{program, test}]
		switch {
		case !ok:
			t.Errorf("compiled without annotations before and no longer does (decision 629): %s %s", test, got[test])
		case want != got[test]:
			t.Logf("another compile error than %s records: %s %s", strippedFile, test, got[test])
		}
	}
	for r := range recorded {
		if _, still := got[r.test]; r.program == program && !still {
			t.Errorf("%s compiles without annotations now; hold it with `go test -run '%s$' . -update`", strings.TrimSpace(program+" "+r.test), t.Name())
		}
	}
}

// testStripped compares the stripped program at path with MRI and returns its compile errors by test method, under "" when nothing of it compiled. suite is the name the program has in its own lane, whose skips hold here.
func testStripped(t *testing.T, path, suite string) map[string]string {
	t.Helper()
	src, err := os.ReadFile(path) //nolint:gosec // our own tree
	if err != nil {
		t.Fatal(err)
	}
	skipIfMarkedAs(t, src, t.Name(), suite)
	dir, file := filepath.Split(path)
	code, compileErr := compileStripped(t, path, src)
	errs := map[string]string{}
	var extra []string
	if strings.HasPrefix(suite, "TestMinitest/") {
		_, out := laneSkipsFor(t, t.Name(), suite)
		if compileErr != nil { // the tests that do compile still say whether they are right
			var skipped []SkippedTest
			code, skipped, compileErr = compileStrippedTests(t, path, src)
			for _, s := range skipped {
				noInternal(t, s.Reason)
				errs[s.Name] = strippedError(s.Reason)
				out = append(out, regexp.QuoteMeta(s.Name))
			}
		}
		extra = []string{"--seed", "1"}
		if len(out) > 0 {
			extra = append(extra, "-e", "/^("+strings.Join(out, "|")+")$/")
		}
	}
	if compileErr != nil {
		return map[string]string{"": strippedError(compileErr.Error())}
	}
	gen := t.TempDir()
	writeModule(t, gen)
	err = os.WriteFile(filepath.Join(gen, "main.go"), code, 0o600) //nolint:gosec // under t.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	stablePreludeLines(t, filepath.Join(gen, "main.go"), true)
	sameAsRubyWith(t, filepath.Clean(dir), file, gen, "-l", extra)
	return errs
}

// compileStripped compiles as TestExamples and TestRun do. An internal error is a compiler bug whatever the source, so it fails the test.
func compileStripped(t *testing.T, path string, src []byte) ([]byte, error) {
	t.Helper()
	compile := gemCompile(filepath.Dir(path), src)
	if len(directives(src, "trace")) > 0 {
		compile = func(ctx context.Context, name string, _ []byte, lp ...string) ([]byte, []string, error) {
			return CompileTrace(ctx, name, [][]string{nil}, nil, lp...)
		}
	}
	start := time.Now()
	code, _, err := compileSafeWith(path, src, compile)
	timed("compile", t.Name(), time.Since(start))
	if err != nil {
		noInternal(t, err.Error())
	}
	return code, err
}

// compileStrippedTests compiles a minitest file whose tests do not all compile: each that does not is left out and named.
func compileStrippedTests(t *testing.T, path string, src []byte) (code []byte, skipped []SkippedTest, err error) {
	t.Helper()
	start := time.Now()
	code, _, err = compileSafeWith(path, src, func(ctx context.Context, name string, src []byte, _ ...string) ([]byte, []string, error) {
		var warnings []string
		var cerr error
		code, warnings, skipped, cerr = CompileTestsSkippingWithGems(ctx, []File{{Name: filepath.Base(name), Src: src}}, nil, filepath.Dir(name))
		return code, warnings, cerr
	})
	timed("compile-skipping", t.Name(), time.Since(start))
	if err != nil {
		noInternal(t, err.Error())
	}
	return code, skipped, err
}

func noInternal(t *testing.T, msg string) {
	t.Helper()
	if strings.Contains(msg, "internal error") || strings.Contains(msg, "compiler panic") {
		t.Fatalf("the compiler failed, not the program: %s", msg)
	}
}

var (
	strippedPos   = regexp.MustCompile(`^(?:rugaroo: )?(?:[^\s:]*\.rb:\d+: )?`)
	strippedLines = regexp.MustCompile(`(\.rb):\d+`)
)

// strippedError is a compile error's first line without its position or the other line numbers it names: they move with every edit.
func strippedError(msg string) string {
	first, rest, _ := strings.Cut(msg, "\n")
	if strings.HasSuffix(first, " errors:") {
		first, _, _ = strings.Cut(rest, "\n")
	}
	msg = first
	msg = strippedLines.ReplaceAllString(strippedPos.ReplaceAllString(msg, ""), "$1")
	return strings.ReplaceAll(msg, "\t", " ")
}

func readStripped() (map[strippedRow]string, error) {
	data, err := os.ReadFile(strippedFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("recorded compile errors: %w", err)
	}
	rows := map[strippedRow]string{}
	for line := range strings.Lines(strings.TrimPrefix(string(data), strippedHeader)) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(f) != 3 {
			return nil, fmt.Errorf("%s: %q is not program, test, error", strippedFile, line)
		}
		rows[strippedRow{f[0], f[1]}] = f[2]
	}
	return rows, nil
}

func writeStripped(t *testing.T, rows map[strippedRow]string) {
	t.Helper()
	var out strings.Builder
	out.WriteString(strippedHeader)
	for _, r := range slices.SortedFunc(maps.Keys(rows), func(a, b strippedRow) int {
		return cmp.Or(cmp.Compare(a.program, b.program), cmp.Compare(a.test, b.test))
	}) {
		fmt.Fprintf(&out, "%s\t%s\t%s\n", r.program, r.test, rows[r])
	}
	err := os.WriteFile(strippedFile, []byte(out.String()), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

// strippedTree mirrors examples/, testdata/run and testdata/test (and testdata/tls, which it reads) into a directory of this checkout's own, each .rb without its annotations and
// no .rbs. It is a fixed place, not t.TempDir: MRI's cache and the pass cache key on the path. It also returns the files that lost something.
func strippedTree(t *testing.T) (string, touchedFiles) {
	t.Helper()
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(wd))
	root := filepath.Join(cacheDir, "rugaroo-test", "stripped", hex.EncodeToString(sum[:8]))
	known, err := strippedKnown()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	var touched touchedFiles
	for _, top := range []string{"examples", "testdata/run", "testdata/test", "testdata/tls"} {
		err = filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if filepath.Ext(path) == ".rbs" {
				touched = append(touched, path)
				return nil
			}
			src, err := os.ReadFile(path) //nolint:gosec // repo path
			if err != nil {
				return err //nolint:wrapcheck // the *PathError names the file
			}
			if filepath.Ext(path) == ".rb" {
				bare, err := stripAnnotations(src, known[strings.TrimSuffix(filepath.Base(path), "_test.rb")])
				if err != nil {
					return fmt.Errorf("%s: %w", path, err)
				}
				if string(bare) != string(src) {
					touched = append(touched, path)
				}
				src = bare
			}
			out := filepath.Join(root, path)
			want[out] = true
			old, rerr := os.ReadFile(out) //nolint:gosec // our own tree
			if rerr == nil && string(old) == string(src) {
				return nil
			}
			return writeCacheFile(out, src)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error { // a file the repo no longer has
		if err != nil || d.IsDir() || want[path] || strings.HasPrefix(d.Name(), ".tmp-") {
			return err
		}
		return os.Remove(path) //nolint:gosec // our own tree
	})
	if err != nil {
		t.Fatal(err)
	}
	return root, touched
}

// touchedFiles are the repo's files the stripped tree has otherwise, or not at all.
type touchedFiles []string

// in reports whether the program rb may see one of them: itself, its example's directory, or one beside it under testdata whose
// name, or whose directory's, the program mentions.
func (fs touchedFiles) in(t *testing.T, rb string) bool {
	t.Helper()
	src, err := os.ReadFile(rb) //nolint:gosec // repo path
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(rb)
	return slices.ContainsFunc(fs, func(p string) bool {
		rel, err := filepath.Rel(dir, p)
		if p == rb || err != nil || strings.HasPrefix(rel, "..") {
			return p == rb
		}
		top, _, _ := strings.Cut(rel, "/")
		top = strings.TrimSuffix(top, filepath.Ext(top))
		return strings.HasPrefix(rb, "examples/") || top == strings.TrimSuffix(filepath.Base(rb), ".rb") || strings.Contains(string(src), top)
	})
}

// stripParser is one Prism for every file: starting it costs more than any parse. It is not safe for concurrent use.
var (
	stripMu     sync.Mutex
	stripParser = sync.OnceValues(func() (*parser.Parser, error) {
		return parser.NewParser(context.Background(), parser.WithVersion(parser.SyntaxVersionLatest))
	})
)

// stripAnnotations takes the type comments out of a Ruby source: `#: T`, `# @rbs ...`, `#[A]`, `#| sig`, and the deeper-indented comment lines
// that continue one. A trailing one goes with the space before it; one alone on its line leaves a bare `#`, so no line moves and a
// method chain it stands in stays one. What sets a mode rather than a type stays: `# @value`, `# int_overflow:`, `# nil_check:`, magic
// comments, the harness's directives. Prism finds the comments, so a `#:` in a string or a heredoc is text. The test methods in
// known lose their bodies, line for line.
func stripAnnotations(src []byte, known map[string]bool) ([]byte, error) {
	stripMu.Lock()
	defer stripMu.Unlock()
	p, err := stripParser()
	if err != nil {
		return nil, fmt.Errorf("prism: %w", err)
	}
	res, err := p.Parse(context.Background(), src)
	if err != nil {
		return nil, fmt.Errorf("prism: %w", err)
	}
	if len(known) > 0 {
		src = slices.Clone(src)
		if n := blankTests(src, res.Value, known); n != len(known) {
			return nil, fmt.Errorf("%s names %d test methods here, %d exist", strippedSkips, len(known), n)
		}
	}
	var out []byte
	at := 0
	open, nextLine := -1, 0 // the indent of the annotation whose continuation the line starting at nextLine may be; -1 is none
	for _, c := range res.Comments {
		start, end := c.Location.StartOffset, c.Location.StartOffset+c.Location.Length
		text := strings.TrimSuffix(string(src[start:end]), "\r")
		end = start + len(text)
		if !strings.HasPrefix(text, "#") { // =begin
			continue
		}
		body := text[1:]
		indent := len(body) - len(strings.TrimLeft(body, " "))
		lineStart := bytes.LastIndexByte(src[:start], '\n') + 1
		alone := strings.TrimSpace(string(src[lineStart:start])) == ""
		sig := strings.HasPrefix(body, ":") || strings.HasPrefix(body, "[") || strings.HasPrefix(body, "|")
		rbs := strings.HasPrefix(strings.TrimSpace(body), "@rbs")
		follows := alone && open >= 0 && lineStart == nextLine && indent > open+1
		if !sig && !rbs && !follows {
			open = -1
			continue
		}
		if !follows {
			open = -1
			if alone {
				open = indent
			}
		}
		nextLine = end + 1
		if alone {
			start++ // the bare `#`
		} else {
			start = len(strings.TrimRight(string(src[:start]), " \t"))
		}
		out = append(out, src[at:start]...)
		at = end
	}
	return append(out, src[at:]...), nil
}

// blankTests writes spaces over the body of each test method in known, so neither MRI nor the compiler sees it, and returns how many it found.
func blankTests(src []byte, n parser.Node, known map[string]bool) int {
	if d, ok := n.(*parser.DefNode); ok && known[d.Name] && d.Body != nil && d.EndKeywordLoc != nil {
		body := src[d.Body.GetLocation().StartOffset:d.EndKeywordLoc.StartOffset]
		for i, b := range body {
			if b != '\n' {
				body[i] = ' '
			}
		}
		return 1
	}
	found := 0
	for _, ch := range n.CompactChildNodes() {
		found += blankTests(src, ch, known)
	}
	return found
}

// strippedKnown is testdata/stripped-skip.txt's test methods, by minitest file.
func strippedKnown() (map[string]map[string]bool, error) {
	data, err := os.ReadFile(strippedSkips)
	if err != nil {
		return nil, fmt.Errorf("the stripped lane's skips: %w", err)
	}
	known := map[string]map[string]bool{}
	for line := range strings.Lines(string(data)) {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if file, ok := strings.CutPrefix(strings.Join(f[:min(len(f), 1)], ""), "TestStripped/test/"); ok && len(f) == 2 {
			if known[file] == nil {
				known[file] = map[string]bool{}
			}
			known[file][f[1]] = true
		}
	}
	return known, nil
}

func TestStripAnnotations(t *testing.T) {
	t.Parallel()
	slot(t)
	in := `# frozen_string_literal: true
# rbs_inline: enabled
# int_overflow: promote

# @value
class P < Data #[Integer]
  # A plain comment.
  # @rbs @x: Integer
  # @rbs (Integer,
  #   String) -> void
  # @rbs return: Integer -- why
  def f(a) = a #: Integer
  #: [T] (T) -> T
  #| (String) -> String
  # plain again
  def g(x)
    s = "#: not a comment" # why
    t = <<~T
      #: text
      # @rbs text
    T
    [s]
      #: Array[String]
      .map { |y| y + t } #: Array[String]
  end

  def test_known
    x = 1 #: Integer
    p x
  end
end
__END__
#: data
`
	want := `# frozen_string_literal: true
# rbs_inline: enabled
# int_overflow: promote

# @value
class P < Data
  # A plain comment.
  #
  #
  #
  #
  def f(a) = a
  #
  #
  # plain again
  def g(x)
    s = "#: not a comment" # why
    t = <<~T
      #: text
      # @rbs text
    T
    [s]
      #
      .map { |y| y + t }
  end

  def test_known
@@
@@
  end
end
__END__
#: data
`
	want = strings.Replace(want, "@@\n@@\n", strings.Repeat(" ", len("    x = 1 #: Integer"))+"\n"+strings.Repeat(" ", len("    p x"))+"\n", 1)
	got, err := stripAnnotations([]byte(in), map[string]bool{"test_known": true})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
