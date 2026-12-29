package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

func TestRewrite(t *testing.T) {
	root := t.TempDir()
	write := func(name, src string) {
		t.Helper()
		p := filepath.Join(root, name)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err == nil {
			err = os.WriteFile(p, []byte(src), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	write("spec_helper.rb", "raise 'never loaded'\n")
	write("core/x/shared/abs.rb", `describe :x_abs, shared: true do
  before :each do
    @z = 1
  end
  it "is positive" do
    -1.send(@method).should == 1
  end
end
`)
	spec := `require_relative '../../spec_helper'
require_relative 'shared/abs'

describe "X#abs" do
  context "old" do
    ruby_version_is ""..."3.0" do
      it "is gone" do
        nope
      end
    end
  end
  ruby_version_is "3.4" do
    it "stays" do
      -> { 1 }.should_not.raise(TypeError)
    end
  end
  before :each do
    @a = 1
  end
  it_behaves_like :x_abs, :abs
  it_behaves_like :x_abs, -> { 1 }
end
`
	write("core/x/abs_spec.rb", spec)
	ctx := context.Background()
	p, err := parser.NewParser(ctx, parser.WithVersion(parser.SyntaxVersionLatest))
	if err != nil {
		t.Fatal(err)
	}
	prog, err := load(ctx, p, root, []string{"core/x/abs_spec.rb"}, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(prog.files) != 3 || prog.files[1].name != "core/x/shared/abs.rb" {
		t.Fatalf("want mspec.rb, the shared file, the spec; got %d files", len(prog.files))
	}
	got := prog.files[2].text
	for _, want := range []string{
		`describe "old" do`, // context
		"ProcExpectation.new(-> { 1 }, false).raise(TypeError)",
		"before  do", // before's :each removed
		"describe \"x_abs\" do\n",
		"def __rbspec_before_2;",                     // the ivar hook chains with the shared spec's own before
		"@method = :abs end; def __rbspec_before_2;", // helpers read the ivar at run time
		"-1.send(:abs).should == 1",                  // @method substituted
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rewritten spec lacks %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"is gone", "ruby_version_is", "require_relative", "context", "@method = ->"} {
		if strings.Contains(got, gone) {
			t.Errorf("rewritten spec still has %q:\n%s", gone, got)
		}
	}
	// up to the inlined shared spec, every line stays where it was, so errors' line numbers find the example
	before, _, _ := strings.Cut(got, "describe \"x_abs\"")
	origBefore, _, _ := strings.Cut(spec, "it_behaves_like")
	if strings.Count(before, "\n") != strings.Count(origBefore, "\n") {
		t.Errorf("rewrite moved lines:\n%s", got)
	}
}

// TestRewriteLibraryHelpers: a library's own spec_helper loads (net-ftp's requires net/ftp), ruby/spec's does not; a
// shared spec's `__dir__` names its own directory once inlined; guard_not keeps CRuby's make-test-spec check's block
// (decision 416).
func TestRewriteLibraryHelpers(t *testing.T) {
	root := t.TempDir()
	write := func(name, src string) {
		t.Helper()
		p := filepath.Join(root, name)
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err == nil {
			err = os.WriteFile(p, []byte(src), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	write("spec_helper.rb", "raise 'never loaded'\n")
	write("library/x/spec_helper.rb", "X_HELPER = 1\n")
	write("library/x/shared/s.rb", "describe :x_s, shared: true do\n  it \"reads\" do\n    File.exist?(__dir__ + \"/../fixtures/f\").should == true\n  end\nend\n")
	write("library/x/a_spec.rb", `require_relative '../../spec_helper'
guard_not -> { MSpecScript.instance_variable_defined?(:@testing_ruby) } do
  require_relative 'spec_helper'
  require_relative 'shared/s'
  describe "X" do
    it_behaves_like :x_s, :s
  end
end
`)
	ctx := context.Background()
	p, err := parser.NewParser(ctx, parser.WithVersion(parser.SyntaxVersionLatest))
	if err != nil {
		t.Fatal(err)
	}
	prog, err := load(ctx, p, root, []string{"library/x/a_spec.rb"}, root)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(prog.files))
	for _, f := range prog.files {
		names = append(names, f.name)
	}
	if !slices.Contains(names, "library/x/spec_helper.rb") || slices.Contains(names, "spec_helper.rb") {
		t.Errorf("want the library's spec_helper loaded and ruby/spec's not: %v", names)
	}
	got := prog.files[len(prog.files)-1].text
	for _, want := range []string{`describe "X" do`, `(__dir__ + "/shared") + "/../fixtures/f"`} {
		if !strings.Contains(got, want) {
			t.Errorf("rewritten spec lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "guard_not") {
		t.Errorf("guard_not kept as a call:\n%s", got)
	}
}

// TestRewriteHelperMatcher: `x.should helper(args)` with a spec helper's matcher object asks its matches? (decision 421);
// SpecExpectation's own matchers stay method calls.
func TestRewriteHelperMatcher(t *testing.T) {
	root := t.TempDir()
	src := "describe \"M\" do\n  it \"m\" do\n    1.0.should be_close_to_matrix([[1]])\n    1.0.should be_close(1.0, 0.1)\n  end\nend\n"
	err := os.WriteFile(filepath.Join(root, "m_spec.rb"), []byte(src), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p, err := parser.NewParser(ctx, parser.WithVersion(parser.SyntaxVersionLatest))
	if err != nil {
		t.Fatal(err)
	}
	prog, err := load(ctx, p, root, []string{"m_spec.rb"}, root)
	if err != nil {
		t.Fatal(err)
	}
	got := prog.files[len(prog.files)-1].text
	for _, want := range []string{"1.0.should.__matcher(be_close_to_matrix([[1]]))", "1.0.should.be_close(1.0, 0.1)"} {
		if !strings.Contains(got, want) {
			t.Errorf("rewritten spec lacks %q:\n%s", want, got)
		}
	}
}

func TestVersionGuards(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"4.0.0", "4.0", 0}, {"4.0.0", "3.4", 1}, {"4.0.0", "4.1", -1}, {"4.0.1", "4.0", 1}} {
		if got := compareVersion(c.a, c.b); (got > 0) != (c.want > 0) || (got < 0) != (c.want < 0) {
			t.Errorf("compareVersion(%q, %q) = %d, want sign of %d", c.a, c.b, got, c.want)
		}
	}
}

// mspec runs every before/after of a describe; rugaroo's, like minitest's, would keep only the last.
func TestRewriteChainsHooks(t *testing.T) {
	ctx := context.Background()
	p, err := parser.NewParser(ctx, parser.WithVersion(parser.SyntaxVersionLatest))
	if err != nil {
		t.Fatal(err)
	}
	prog := &program{p: p}
	src := `describe "x" do
  before :each do
    @b = 1
  end
  before(:all) { @a = 1 }
  after :all do
    @c = 1
  end
  after :each do
    @d = 1
  end
end
`
	got, err := prog.rewrite(ctx, "x_spec.rb", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"def __rbspec_before_1;",
		"def __rbspec_before_2; @a = 1 end; before { __rbspec_before_2; __rbspec_before_1 }", // :all first
		"end; after { __rbspec_after_4; __rbspec_after_3 }",                                  // :each first
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rewritten spec lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "\n") != strings.Count(src, "\n") {
		t.Errorf("rewrite moved lines:\n%s", got)
	}
}

func TestCrashFrames(t *testing.T) {
	spec := "goroutine 1:\n\tgen/core/k/fixtures/a.rb:3 +0x1c\n\tgen/core/k/a_spec.rb:9 +0x2c\n"
	if m := specFrame.FindStringSubmatch(spec); m == nil || m[1] != "core/k/a_spec.rb" || m[2] != "9" {
		t.Errorf("specFrame: %q", m)
	}
	load := "gen/core/k/fixtures/a.rb:8:in '<main>': undefined method 'prepend' for class Module (NoMethodError)\n\tfrom mspec.rb:2:in '<main>'\n"
	if m := loadFrame.FindStringSubmatch(load); m == nil || m[1] != "core/k/fixtures/a.rb" || m[2] != "8" {
		t.Errorf("loadFrame: %q", m)
	}
	if m := loadFrame.FindStringSubmatch("x\n\tfrom mspec.rb:2:in '<main>'\n"); m != nil {
		t.Errorf("loadFrame matched mspec.rb: %q", m)
	}
}

func TestApplyEdits(t *testing.T) {
	// equal starts apply in the order given (an insertion before the replacement it abuts); an unstable sort reorders many
	got, err := applyEdits("abcdef", []edit{{2, 2, "<"}, {2, 4, "X"}})
	if err != nil || got != "ab<Xef" {
		t.Errorf("equal-start edits = %q, %v; want ab<Xef", got, err)
	}
	many := make([]edit, 0, 37)
	many = append(many, edit{5, 5, "!"}, edit{4, 4, "?"}) // out of order, so the sort has work to do
	for _, s := range "123456789abcdefghijklmnopqrstuvwxyz" {
		many = append(many, edit{2, 2, string(s)})
	}
	got, err = applyEdits("abcdef", many)
	if err != nil || got != "ab123456789abcdefghijklmnopqrstuvwxyzcd?e!f" {
		t.Errorf("many equal starts = %q, %v", got, err)
	}
	// an edit wholly inside a replaced region is dropped on purpose
	got, err = applyEdits("abcdef", []edit{{1, 5, "-"}, {2, 3, "Y"}})
	if err != nil || got != "a-f" {
		t.Errorf("nested edit = %q, %v; want a-f", got, err)
	}
	// one that starts inside and ends outside would be silently lost
	_, err = applyEdits("abcdef", []edit{{1, 4, "-"}, {3, 5, "Y"}})
	if err == nil {
		t.Error("partially overlapping edits must be an error, not dropped")
	}
}

// TestDropStatement: a dropped modifier-unless goes whole, and a dropped heredoc assignment takes its body with it, so
// the rest of the file still parses (library/etc, library/erb/defmethod were FATAL).
func TestDropStatement(t *testing.T) {
	ctx := context.Background()
	p, err := parser.NewParser(ctx, parser.WithVersion(parser.SyntaxVersionLatest))
	if err != nil {
		t.Fatal(err)
	}
	heredoc := "describe \"x\" do\n  next unless ok?\n  input = <<'END'\n<% x %>\nEND\n  it \"a\" do\n  end\nend\n"
	block := "describe \"x\" do\n  evaluate <<-ruby do\n    a\n  ruby\n    b\n  end\n  evaluate <<-ruby do\n    c\n  ruby\n  end\nend\n" // the block spans its heredoc
	for _, c := range []struct {
		src  string
		line int
	}{{heredoc, 2}, {heredoc, 3}, {block, 2}} {
		src, line := c.src, c.line
		res, err := p.Parse(ctx, []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		st := innermostStatement(res.Value.Statements, newLineIndex(src), line, true)
		got := apply(src, []edit{blankLoc(src, st.GetLocation())})
		after, err := p.Parse(ctx, []byte(got))
		if err != nil || len(after.Errors) > 0 {
			t.Errorf("line %d: dropping leaves %q", line, got)
		}
	}
}

// TestMockSetter: a stubbed setter (`stub!(:read_timeout=).and_return(3)`, net-ftp's close_spec) is a def ... end taking
// its value: an endless `def read_timeout=() = 3` is a syntax error that dropped the whole mock class (decision 421).
func TestMockSetter(t *testing.T) {
	m := &mockClass{name: "RbSpecMock1", methods: map[string]string{}, args: map[string]bool{}}
	m.add("read_timeout=", "3", false)
	m.add("closed?", "false", false)
	got := m.source()
	for _, want := range []string{"  def read_timeout=(_value)\n    3\n  end\n", "  def closed? = false\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("mock source lacks %q:\n%s", want, got)
		}
	}
}
