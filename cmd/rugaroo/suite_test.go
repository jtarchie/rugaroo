package main

import (
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/rugaroo-ruby/rugaroo"
)

// suite is a project directory whose `rugaroo test` must equal Ruby's `minitest` after every edit: stdout but for timings, exit status and
// each assertion's operands (decision 105's trace). The compiler's caches are on, as they are for a user, so an answer kept past an edit shows.
type suite struct {
	dir, mtTrace, minitest string
	runs                   int
}

var suiteTiming = regexp.MustCompile(`(?m)^Finished in .*$| = \d+\.\d\d s = `)

func newSuite(t *testing.T, files map[string]string) *suite {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUNDLE_GEMFILE", filepath.Join(root, "Gemfile"))
	bin, err := exec.CommandContext(t.Context(), "ruby", "-rbundler/setup", "-e", `print Gem.bin_path("minitest", "minitest")`).Output()
	if err != nil {
		t.Fatal(err)
	}
	s := &suite{dir: t.TempDir(), mtTrace: filepath.Join(root, "testdata", "mt_trace.rb"), minitest: string(bin)}
	for name, text := range files {
		s.write(t, name, text)
	}
	t.Chdir(s.dir)
	rugaroo.SetInferCache(true)
	t.Cleanup(func() { rugaroo.SetInferCache(false) })
	return s
}

func (s *suite) write(t *testing.T, name, text string) {
	t.Helper()
	p := filepath.Join(s.dir, name)
	err := os.MkdirAll(filepath.Dir(p), 0o750)
	if err == nil {
		err = os.WriteFile(p, []byte(text), 0o600) //nolint:gosec // the test's own directory
	}
	if err != nil {
		t.Fatal(err)
	}
}

// edit replaces old, which must be there, in a file.
func (s *suite) edit(t *testing.T, name, old, text string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.dir, name)) //nolint:gosec // the test's own directory
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s has no %q", name, old)
	}
	s.write(t, name, strings.Replace(string(b), old, text, 1))
}

// check runs the suite under both and wants the same answer, whose summary line holds want.
func (s *suite) check(t *testing.T, step, want string, args ...string) {
	t.Helper()
	s.runs++
	args = append(args, "--seed", "7", "-v")
	trace := func() string {
		p := os.Getenv("RUGAROO_MT_TRACE")
		b, err := os.ReadFile(p) //nolint:gosec // under the test's directory
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		_ = os.Remove(p) //nolint:gosec // under the test's directory
		return string(b)
	}
	t.Setenv("RUGAROO_MT_TRACE", filepath.Join(s.dir, "trace.txt"))
	cmd := exec.CommandContext(t.Context(), "ruby", append([]string{"-rbundler/setup", "-r", s.mtTrace, s.minitest}, args...)...) //nolint:gosec // the test's own
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	rubyTrace := trace()
	ruby := suiteTiming.ReplaceAllString(string(out), "T")
	if !strings.Contains(ruby, want) {
		t.Fatalf("%s: ruby's report lacks %q, so the step does not test what it says:\n%s", step, want, ruby)
	}
	got, code := captureStdout(t, func() int { return testCmd(t.Context(), args) })
	got = suiteTiming.ReplaceAllString(got, "T")
	if code != cmd.ProcessState.ExitCode() || got != ruby {
		t.Errorf("%s: ruby (exit %d):\n%s\n--- rugaroo (exit %d):\n%s", step, cmd.ProcessState.ExitCode(), ruby, code, got)
	}
	if goTrace := trace(); goTrace != rubyTrace {
		t.Errorf("%s: assertion operands: ruby:\n%s\n--- rugaroo:\n%s", step, rubyTrace, goTrace)
	}
}

// TestSuiteEdits: a project's tests, helper, classes and fixture change one after another, and each answer is MRI's.
func TestSuiteEdits(t *testing.T) {
	s := newSuite(t, map[string]string{
		"test/data/prices.txt": "tea 3\nmilk 2\n",
		"lib/tax.rb":           "module Tax\n  RATE = 10\n\n  #: (Integer) -> Integer\n  def self.on(cents) = cents * RATE / 100\nend\n",
		"lib/cart.rb": `require "tax"

class Cart
  #: (Hash[String, Integer]) -> void
  def initialize(prices)
    @prices = prices
    @items = [] #: Array[String]
  end

  #: (String) -> void
  def add(name)
    raise ArgumentError, "no #{name}" unless @prices.key?(name)
    @items << name
  end

  #: () -> Integer
  def total = @items.sum { |i| @prices.fetch(i) }

  #: () -> Integer
  def tax = Tax.on(total * 100)
end
`,
		"test/test_helper.rb": `require "minitest/autorun"
require "cart"

module PriceFile
  #: () -> Hash[String, Integer]
  def prices
    File.readlines("test/data/prices.txt", chomp: true).to_h { |l| [l.split.first.to_s, l.split.last.to_i] }
  end
end
`,
		"test/cart_test.rb": `require "test_helper"

class CartTest < Minitest::Test
  include PriceFile

  def setup
    @cart = Cart.new(prices)
  end

  def test_total
    @cart.add("tea")
    @cart.add("milk")
    assert_equal 5, @cart.total
  end

  def test_tax
    @cart.add("tea")
    assert_equal 30, @cart.tax
  end

  def test_unknown
    e = assert_raises(ArgumentError) { @cart.add("jam") }
    assert_equal "no jam", e.message
  end
end
`,
		"test/other_test.rb": "require \"test_helper\"\n\nclass OtherTest < Minitest::Test\n  def test_empty = assert_equal(0, Cart.new({}).total)\nend\n",
	})
	const cartTest, passing = "test/cart_test.rb", "4 runs, 5 assertions, 0 failures, 0 errors, 0 skips" //nolint:gosec // counts, not a credential
	s.check(t, "first", passing)
	s.check(t, "nothing changed", passing)
	s.edit(t, cartTest, "assert_equal 5,", "assert_equal 6,")
	s.check(t, "a wrong assertion", "4 runs, 5 assertions, 1 failures, 0 errors, 0 skips")
	s.edit(t, cartTest, "assert_equal 6,", "assert_equal 5,")
	s.check(t, "the first text again", passing)
	s.edit(t, "test/data/prices.txt", "milk 2", "milk 4")
	s.check(t, "a fixture read by the run", "4 runs, 5 assertions, 1 failures")
	s.edit(t, "test/data/prices.txt", "milk 4", "milk 2")
	s.edit(t, "lib/tax.rb", "RATE = 10", "RATE = 20")
	s.check(t, "a file the class requires", "Expected: 30\n  Actual: 60")
	s.edit(t, "lib/tax.rb", "RATE = 20", "RATE = 10")
	s.edit(t, "lib/cart.rb", "\"no #{name}\"", "\"no such #{name}\"")
	s.check(t, "the class under test", "Expected: \"no jam\"\n  Actual: \"no such jam\"")
	s.edit(t, "lib/cart.rb", "\"no such #{name}\"", "\"no #{name}\"")
	s.edit(t, "test/test_helper.rb", "l.split.last.to_i]", "l.split.last.to_i + 1]")
	s.check(t, "a helper method", "4 runs, 5 assertions, 2 failures")
	s.edit(t, "test/test_helper.rb", "l.split.last.to_i + 1]", "l.split.last.to_i]")
	s.edit(t, cartTest, "  def test_tax\n", "  def test_added = skip(\"later\")\n\n  def test_tax_renamed\n")
	s.check(t, "a test added, a skip, and one renamed", "5 runs, 5 assertions, 0 failures, 0 errors, 1 skips")
	s.edit(t, cartTest, "  def test_added = skip(\"later\")\n", "")
	s.check(t, "a test deleted", passing)
	s.edit(t, cartTest, "    @cart.add(\"milk\")\n", "    @cart.add(\"bread\")\n")
	s.check(t, "an error raised", "4 runs, 4 assertions, 0 failures, 1 errors")
	s.check(t, "one test by name", "1 runs, 1 assertions, 0 failures", "-n", "/tax/")
	s.edit(t, cartTest, "    @cart = Cart.new(prices)\n  end\n", "    @cart = Cart.new(prices)\n    flunk \"no setup\" if name == \"test_unknown\"\n  end\n\n  def teardown\n    raise \"bad teardown\" if name == \"test_tax_renamed\"\n  end\n")
	s.check(t, "a failure in setup and an error in teardown", "4 runs, 3 assertions, 1 failures, 2 errors")
	err := os.Remove(filepath.Join(s.dir, "test", "other_test.rb"))
	if err != nil {
		t.Fatal(err)
	}
	s.check(t, "a file deleted", "3 runs, 2 assertions, 1 failures, 2 errors")
	s.edit(t, cartTest, "    assert_equal 30, @cart.tax\n", "    exit 3\n")
	s.check(t, "a test that exits", "CartTest#test_tax_renamed")
	if s.runs < 15 {
		t.Errorf("%d comparisons", s.runs)
	}
}

// TestSuiteGem: a suite of a web app, its gems found through the Gemfile. The tests run when the program does and not while it compiles, where a failing one would
// stop the build, and an edit of an option, a route or a test is in the next answer.
func TestSuiteGem(t *testing.T) {
	s := newSuite(t, map[string]string{
		"lib/shop.rb": `require "cuba"

Cuba.settings[:greeting] = "hello"

Cuba.define do
  on(get, root) { res.write "#{Cuba.settings[:greeting]} shop" }
  on(get, "users/:id") { |id| res.write "user #{id.to_i}" }
end
`,
		"test/shop_test.rb": `require "minitest/autorun"
require "rack/mock"
require "shop"

class ShopTest < Minitest::Test
  def get(path) = Rack::MockRequest.new(Cuba).get(path)

  def test_home
    File.open("ran.txt", "a") { |f| f << "x" }
    assert_equal [200, "hello shop"], [get("/").status, get("/").body]
  end

  def test_user = assert_equal(["user 7"], [get("/users/7").body])
  def test_missing = assert_equal(404, get("/nope").status)
end
`,
	})
	ran := func(want string) {
		t.Helper()
		b, _ := os.ReadFile(filepath.Join(s.dir, "ran.txt"))
		if string(b) != want {
			t.Errorf("test_home ran %d times, want %d", len(b), len(want))
		}
	}
	s.check(t, "first", "3 runs, 3 assertions, 0 failures")
	ran("xx") // once by ruby, once by the program
	s.edit(t, "lib/shop.rb", `= "hello"`, `= "bye"`)
	s.check(t, "a gem's option", "3 runs, 3 assertions, 1 failures")
	ran("xxxx")
	s.edit(t, "lib/shop.rb", `"user #{id.to_i}"`, `"person #{id.to_i}"`)
	s.check(t, "a route", "3 runs, 3 assertions, 2 failures")
	s.edit(t, "test/shop_test.rb", `"user 7"`, `"person 7"`)
	s.edit(t, "test/shop_test.rb", `"hello shop"`, `"bye shop"`)
	s.check(t, "the tests", "3 runs, 3 assertions, 0 failures")
}

// TestFlagsNotMinitests: `rugaroo test` takes its own flags out of the command line by name, so none may be one of minitest's.
func TestFlagsNotMinitests(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "ruby", "-e", `$stdout.sync = true; require "minitest"; Minitest.process_args(["--help"])`).Output()
	if err != nil {
		t.Fatal(err)
	}
	listed := regexp.MustCompile(`(?m)(?:^ +|, )--?(\w[\w-]*)`).FindAllStringSubmatch(string(out), -1)
	theirs := append(make([]string, 0, len(listed)+2), "n", "name") // --include's older names
	for _, m := range listed {
		theirs = append(theirs, m[1])
	}
	if !slices.Contains(theirs, "seed") || !slices.Contains(theirs, "v") {
		t.Fatalf("minitest's help lists %q", theirs)
	}
	testFlagSet(&buildOpts{}).VisitAll(func(f *flag.Flag) {
		if slices.Contains(theirs, f.Name) {
			t.Errorf("-%s is minitest's too", f.Name)
		}
	})
}

// TestTestFlagForms: every form the flag package reads, wherever it stands, and what is minitest's left alone.
func TestTestFlagForms(t *testing.T) {
	t.Setenv("RUGAROO_INT_OVERFLOW", "")
	opts, rest, err := testBuildFlags([]string{"--race", "x_test.rb", "-int-overflow", "promote", "--seed", "3", "-n", "/a/", "--gem=vendor", "-packages=false"})
	if err != nil || !opts.race || opts.packages || !slices.Equal(opts.gemDirs, []string{"vendor"}) || os.Getenv("RUGAROO_INT_OVERFLOW") != "promote" ||
		!slices.Equal(rest, []string{"x_test.rb", "--seed", "3", "-n", "/a/"}) {
		t.Errorf("opts %+v, rest %q, err %v", opts, rest, err)
	}
	for _, argv := range [][]string{{"x_test.rb", "-gem"}, {"-race=maybe"}} {
		_, _, err = testBuildFlags(argv)
		if err == nil {
			t.Errorf("%q: no error", argv)
		}
	}
}
