package rugaroo

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestPackages: a program laid out as packages prints what MRI prints, its backtrace included, and its namespaces, gems and
// files are where decision 597 puts them.
func TestPackages(t *testing.T) {
	skipSlow(t)
	requireToolchain(t)
	t.Parallel()
	slot(t)
	for name, files := range map[string][]string{
		"015_namespaces": {"main.go"},
		"078_backtrace":  {"main.go"},
		"116_cuba_web":   {"rack/builder.go", "cuba/cuba.go", "rackup/server.go", "rackup/0_hooks.go", "main.go"},
		"147_roda_web":   {"rack/request.go", "roda/request.go", "apppkg/main.go", "0_hooks.go", "main.go"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join("examples", name)
			file := filepath.Join(dir, "main.rb")
			src, err := os.ReadFile(file) //nolint:gosec // repo path
			if err != nil {
				t.Fatal(err)
			}
			code, _, err := CompileWithGems(t.Context(), file, src)
			if err != nil {
				t.Fatal(err)
			}
			gen := t.TempDir()
			why, err := WritePackages(gen, "gen", code)
			if err != nil || why != "" {
				t.Fatal(why, err)
			}
			for _, f := range append(files, "internal/rt/string.go") {
				_, err = os.Stat(filepath.Join(gen, f))
				if err != nil {
					t.Error(err)
				}
			}
			want, _, wantCode, err := runIO(t, dir, progIO{}, "ruby", "main.rb")
			if err != nil {
				t.Fatal(err)
			}
			got, stderr, code2, err := runIO(t, dir, progIO{}, goBuild(t, gen, ""))
			if err != nil || got != want || code2 != wantCode {
				t.Errorf("exit %d, want %d; %v\n%s\n--- got\n%s--- want\n%s", code2, wantCode, err, stderr, got, want)
			}
		})
	}
}

// TestLibrary: a Go module imports a Ruby library: plain values, blocks, iterators, exceptions as errors, a subclass behind its
// parent's type, value classes, and fifty goroutines under the race detector.
func TestLibrary(t *testing.T) {
	skipSlow(t)
	t.Setenv("RUGAROO_LIBRARY", "1")
	src, err := os.ReadFile("testdata/library/shop.rb")
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := Compile(t.Context(), "testdata/library/shop.rb", src)
	if err != nil {
		t.Fatal(err)
	}
	gen := t.TempDir()
	err = WriteLibrary(gen, "example.com/shop", code)
	if err != nil {
		t.Fatal(err)
	}
	caller, err := os.ReadFile("testdata/library/main.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	// beside the library, not in it: Go keeps internal/ from any other module
	use := t.TempDir()
	mod := strings.Replace(GoMod, "module gen\n", "module caller\n\nreplace example.com/shop => "+gen+"\n\nrequire example.com/shop v0.0.0\n", 1)
	for name, text := range map[string]string{"go.mod": mod, "go.sum": GoSum(), "main.go": string(caller)} {
		err = os.WriteFile(filepath.Join(use, name), []byte(text), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/library/want.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, stderr, exit, err := runIO(t, use, progIO{}, "go", "run", "-race", ".")
	if err != nil || exit != 0 || got != string(want) {
		t.Errorf("exit %d; %v\n%s\n--- got\n%s--- want\n%s", exit, err, stderr, got, want)
	}

	// the same classes as pointers: no # @value, and an equal? that keeps every Data class one (decision 441)
	src = append([]byte(strings.Replace(string(src), "# @value\n", "\n", 1)), "ORIGIN.equal?(ORIGIN)\n"...)
	code, _, err = Compile(t.Context(), "testdata/library/shop.rb", src)
	if err != nil {
		t.Fatal(err)
	}
	pointers := t.TempDir()
	err = WriteLibrary(pointers, "example.com/shop", code)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"shop.go", "geometry/geometry.go"} {
		byValue, byPointer := goSignatures(t, filepath.Join(gen, f)), goSignatures(t, filepath.Join(pointers, f))
		if len(byValue) == 0 || !slices.Equal(byValue, byPointer) {
			t.Errorf("%s: the Go API depends on whether a class is a value\n--- value\n%s\n--- pointer\n%s", f, strings.Join(byValue, "\n"), strings.Join(byPointer, "\n"))
		}
	}
}

var signatureRE = regexp.MustCompile(`(?m)^(func .*? \{|type .*|var [^=]*|// .* has no Go wrapper.*)`)

// goSignatures is what a library's file declares, without the bodies.
func goSignatures(t *testing.T, file string) []string {
	t.Helper()
	src, err := os.ReadFile(file) //nolint:gosec // a file the test wrote
	if err != nil {
		t.Fatal(err)
	}
	return signatureRE.FindAllString(string(src), -1)
}

// TestPackagesCoreFiles: a core class's type and what the compiler writes for it are in the file named for its prelude file,
// and a prelude/go file's Go file holds only its own helpers (#301).
func TestPackagesCoreFiles(t *testing.T) {
	t.Parallel()
	slot(t)
	want := map[string]string{
		"type String string": "string.go", "type Integer int": "integer.go", "type Array[": "array.go", "type Hash[": "hash.go",
		"type Object struct": "object.go", "type Exception struct": "exception.go", "type KeyError struct": "exception.go",
		"func NewKeyError(": "exception.go", "func (*Array[E]) RbFrom(": "go_array.go",
	}
	for name, c := range map[string]struct {
		src  string
		yaml bool
	}{
		"core": {"h = {\"a\" => [1, 2]}\nputs h[\"a\"]&.size\nputs h.fetch(\"b\")\n", false},
		"yaml": {"require \"yaml\"\nh = {\"a\" => [1, 2]}\nputs h.to_yaml\nputs h.fetch(\"b\")\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			code, _, err := Compile(t.Context(), "main.rb", []byte(c.src))
			if err != nil {
				t.Fatal(err)
			}
			files, err := Packages(code, "gen")
			if err != nil {
				t.Fatal(err)
			}
			for decl, file := range want {
				for f, text := range files {
					if in := strings.Contains(string(text), "\n"+decl); in != (f == "internal/rt/"+file) {
						t.Errorf("%q in %s: %v; it belongs in %s alone", decl, f, in, file)
					}
				}
			}
			if _, ok := files["internal/rt/go_yaml.go"]; ok != c.yaml {
				t.Errorf("go_yaml.go written: %v, want %v", ok, c.yaml)
			}
		})
	}
}

// layGems writes a gem per entry of files under dir and compiles main.rb with them, laid out as packages.
func layGems(t *testing.T, dir, src string, files map[string]string) map[string][]byte {
	t.Helper()
	gems := make([]string, 0, len(files))
	for name, text := range files {
		lib := filepath.Join(dir, "gems", name+"-1.0.0", "lib")
		err := os.MkdirAll(lib, 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(filepath.Join(lib, name+".rb"), []byte(text), 0o600)
		if err != nil {
			t.Fatal(err)
		}
		gems = append(gems, lib)
	}
	slices.Sort(gems)
	main := filepath.Join(dir, "main.rb")
	err := os.WriteFile(main, []byte(src), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := CompileWithGemDirs(t.Context(), main, []byte(src), gems)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Packages(code, "gen")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// runLaid builds a laid out program and compares what it prints with MRI's run of dir/main.rb.
func runLaid(t *testing.T, dir string, files map[string][]byte, gems ...string) string {
	t.Helper()
	gen := t.TempDir()
	for name, text := range files {
		err := os.MkdirAll(filepath.Dir(filepath.Join(gen, name)), 0o750)
		if err != nil {
			t.Fatal(err)
		}
		err = os.WriteFile(filepath.Join(gen, name), text, 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	err := WriteModule(gen)
	if err != nil {
		t.Fatal(err)
	}
	args := append(make([]string, 0, 2+2*len(gems)), "--disable=gems")
	for _, g := range gems {
		args = append(args, "-I", filepath.Join(dir, "gems", g+"-1.0.0", "lib"))
	}
	want, stderr, code, err := runIO(t, dir, progIO{}, "ruby", append(args, "main.rb")...)
	if err != nil || code != 0 {
		t.Fatalf("ruby: exit %d; %v\n%s", code, err, stderr)
	}
	out, stderr, code, err := runIO(t, gen, progIO{}, "go", "build", "-trimpath", "-gcflags=-l -dwarf=false", "-o", "prog", ".")
	if err != nil || code != 0 {
		t.Fatalf("go build: %v\n%s%s", err, out, stderr)
	}
	got, stderr, code, err := runIO(t, dir, progIO{}, filepath.Join(gen, "prog"))
	if err != nil || code != 0 || got != want {
		t.Errorf("exit %d; %v\n%s\n--- got\n%s--- want\n%s", code, err, stderr, got, want)
	}
	return got
}

// shapesGem has what tied a gem's package to the user's: a class the user subclasses, methods the user overrides, and a
// setter only the user's class is passed to.
const shapesGem = `# frozen_string_literal: true

module Shapes
  @routes = {} #: Hash[String, untyped]

  def self.on(path, &block)
    @routes[path] = block
  end

  def self.call(path, arg)
    @routes.fetch(path, nil)&.call(arg) || "no #{path}"
  end

  module Owned
    attr_accessor :owner
  end

  class Shape
    extend Owned
    @owner = ::Shapes

    def initialize(name)
      @name = name
    end

    def area = 0

    def title = "a shape"

    def to_s = "#{title} #{@name} of #{area}"

    def trace = frames

    def frames = ["none"]

    def self.kinds = subclasses.map(&:name)

    def self.stamp = "gem stamp".frozen?
  end

  class Square < Shape
    def initialize(side)
      super("square")
      @side = side
    end

    def area = @side * @side
  end
end
`

// TestPackagesEdit: editing one string or one method body of the user's changes the user's packages alone, and the edited
// program prints what MRI prints (#304).
func TestPackagesEdit(t *testing.T) {
	requireToolchain(t)
	t.Parallel()
	slot(t)
	const src = `# frozen_string_literal: true

require "shapes"

module Drawing
  class Circle < Shapes::Shape
    def initialize(radius)
      super("circle")
      @radius = radius
    end

    def area = @radius * 3

    def title = "a round shape"

    def frames = caller(0).first(3)
  end

  class Pen
    def ink = "blue ink"
  end
end

class Dot < Shapes::Shape
end

Shapes::Shape.owner = Dot
puts Shapes::Square.new(3), Drawing::Circle.new(2), Dot.new("dot")
things = [Drawing::Circle.new(4), "word", nil] #: Array[untyped]
puts things.map { |t| t.nil? ? "nothing" : t.to_s }
Shapes.on("pen") { |arg| "pen #{arg}" }
puts Shapes.call("pen", "one"), Shapes.call("ink", "two")

# what the edits below would be first to use is here, since the runtime has only what the program uses
Size = Struct.new(:width, :height)
puts Size.new(1, 2).width
class Blot < StandardError
  def color = "blue"
end
begin
  raise Blot, "spilled"
rescue Blot => blot
  puts blot.color, blot.message
end
puts Drawing::Pen.new.ink, Drawing::Pen.new.ink.frozen?
p Shapes::Shape.kinds, Shapes::Shape.subclasses, Shapes::Shape.owner, Shapes::Shape.stamp
puts Drawing::Circle.new(1).trace
p "main literal".frozen?, "main literal".dup.frozen?, "main #{Dot}".frozen?
`
	dir := t.TempDir()
	gems := map[string]string{"shapes": shapesGem}
	base := layGems(t, dir, src, gems)
	if base["shapes/shapes.go"] == nil || base["drawing/main.go"] == nil {
		t.Fatalf("the gem and the user's namespace are not packages of their own: %v", slices.Sorted(maps.Keys(base)))
	}
	runLaid(t, dir, base, "shapes")
	for name, c := range map[string]struct{ old, new, dir string }{
		"literal":      {"blue ink", "a much redder ink", "drawing"},
		"gem's string": {"blue ink", "gem stamp", "drawing"},
		"body":         {"@radius * 3", "@radius * 3 + 1", "drawing"},
		"main literal": {"main literal", "another literal", "."},
		"new method":   {"    def ink =", "    def shade(by) = \"shade #{by}\"\n\n    def ink =", "."},
		"new class":    {"class Dot < Shapes::Shape\nend\n", "class Dot < Shapes::Shape\nend\n\nclass Line < Shapes::Shape\n  def area = 1\nend\nputs Line.new(\"line\")\n", "."},
		"new error":    {"Shapes::Shape.owner = Dot\n", "class Smudge < StandardError\n  def hint = \"wipe\"\nend\nbegin\n  raise Smudge, \"x\"\nrescue Smudge => smudge\n  puts smudge.hint, smudge.message\nend\nShapes::Shape.owner = Dot\n", "."},
		"new struct":   {"Shapes::Shape.owner = Dot\n", "Pair = Struct.new(:left, :right)\nputs Pair.new(1, 2).left\nShapes::Shape.owner = Dot\n", "."},
		"untyped call": {"nil? ? \"nothing\" : t.to_s }", "nil? ? \"none\" : \"a thing\" }\nputs things.map { |t| t.to_s }", "."},
		"route":        {"\"pen #{arg}\" }", "\"pen #{arg}\" }\nShapes.on(\"ink\") { |arg| \"#{arg} ink\" }", "."},
	} {
		t.Run(name, func(t *testing.T) {
			edited := layGems(t, dir, strings.ReplaceAll(src, c.old, c.new), gems)
			changed := changedFiles(base, edited)
			user := func(f string) bool { return filepath.Dir(f) == c.dir }
			if c.dir == "." { // a new name or class may also reach the user's other packages
				user = func(f string) bool { return !strings.HasPrefix(f, "internal/") && !strings.HasPrefix(f, "shapes/") }
			}
			if len(changed) == 0 || slices.ContainsFunc(changed, func(f string) bool { return !user(f) }) {
				t.Errorf("changed %v, want files of %s alone", changed, c.dir)
			}
			runLaid(t, dir, edited, "shapes")
		})
	}
}

// changedFiles are the files that differ between two layouts.
func changedFiles(a, b map[string][]byte) []string {
	all := maps.Clone(a)
	maps.Copy(all, b)
	return slices.DeleteFunc(slices.Sorted(maps.Keys(all)), func(f string) bool { return bytes.Equal(a[f], b[f]) })
}

// TestPackagesEditGems: with real gems too, an edit of the app of each kind changes package main alone.
func TestPackagesEditGems(t *testing.T) {
	skipSlow(t)
	requireToolchain(t)
	file := filepath.Join("examples", "116_cuba_web", "main.rb")
	src, err := os.ReadFile(file) //nolint:gosec // repo path
	if err != nil {
		t.Fatal(err)
	}
	lay := func(t *testing.T, src string) map[string][]byte {
		t.Helper()
		code, _, err := CompileWithGems(t.Context(), file, []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		files, err := Packages(code, "gen")
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	base := lay(t, string(src))
	if base["rack/builder.go"] == nil {
		t.Fatalf("no package for rack in %v", slices.Sorted(maps.Keys(base)))
	}
	const start = "ready = Queue.new"
	for name, c := range map[string][2]string{
		"literal":      {"<h1>home", "<h1>hame"},
		"new method":   {start, "#: (String) -> String\ndef wave(name) = \"wave #{name}\"\nputs wave(\"x\")\n\n" + start},
		"new class":    {start, "class Extra\n  def hi(n) = n + 1\nend\nputs Extra.new.hi(2)\n\n" + start},
		"new error":    {start, "class Odd < StandardError\n  def hint = \"odd\"\nend\nbegin\n  raise Odd, \"x\"\nrescue Odd => e\n  puts e.hint\nend\n\n" + start},
		"new struct":   {start, "Pair = Struct.new(:left, :right)\nputs Pair.new(1, 2).left\n\n" + start},
		"untyped call": {"res.html \"<p>", "res.text q.size.to_s\n    res.html \"<p>"},
		"route":        {"  on post, \"items\"", "  on get, \"about\", :id do |id|\n    res.text \"about #{id}\"\n  end\n\n  on post, \"items\""},
	} {
		t.Run(name, func(t *testing.T) {
			edited := strings.Replace(string(src), c[0], c[1], 1)
			if edited == string(src) {
				t.Fatalf("no %q in the example", c[0])
			}
			changed := changedFiles(base, lay(t, edited))
			if len(changed) == 0 || slices.ContainsFunc(changed, func(f string) bool { return filepath.Dir(f) != "." }) {
				t.Errorf("changed %v, want files of package main alone", changed)
			}
		})
	}
}

// TestPackagesTestSuite: in what `rugaroo test` builds, a gem that is handed the program's own class (Rack::MockRequest.new(Shop), in a file
// the gem autoloads) still names nothing of the program's, so an edit of a test or of the app leaves the gems' packages alone (decision 638).
func TestPackagesTestSuite(t *testing.T) {
	requireToolchain(t)
	t.Setenv("RUGAROO_STABLE_GEMS", "1")
	dir := t.TempDir()
	const src = `require "minitest/autorun"
require "cuba"
require "rack/mock"

class Shop < Cuba
end
Shop.define do
  on(get, root) { res.write "home" }
end

class ShopTest < Minitest::Test
  def test_home = assert_equal("home", Rack::MockRequest.new(Shop).get("/").body)
  def test_lint = assert_equal("home", Rack::MockRequest.new(Rack::Lint.new(Shop)).get("/").body)
end
`
	file := filepath.Join(dir, "shop_test.rb")
	lay := func(src string) map[string][]byte {
		t.Helper()
		err := os.WriteFile(file, []byte(src), 0o600)
		if err != nil {
			t.Fatal(err)
		}
		code, _, err := CompileTests(t.Context(), []File{{Name: file, Src: []byte(src)}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		files, err := Packages(code, "gen")
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	base := lay(src)
	if n := len(base["rack/mock_request.go"]); n == 0 {
		t.Fatalf("Rack::MockRequest is not in rack's package: %v", slices.Sorted(maps.Keys(base)))
	}
	for name, c := range map[string][2]string{
		"test":      {"  def test_home", "  def test_more = refute_nil(Shop)\n  def test_home"},
		"assertion": {`assert_equal("home", Rack::MockRequest.new(Shop)`, `assert_equal("house", Rack::MockRequest.new(Shop)`},
		"route":     {`res.write "home"`, `res.write "the shop"`},
	} {
		changed := changedFiles(base, lay(strings.Replace(src, c[0], c[1], 1)))
		if len(changed) == 0 || slices.ContainsFunc(changed, func(f string) bool { return filepath.Dir(f) != "." }) {
			t.Errorf("%s: changed %v, want files of package main alone", name, changed)
		}
	}
}

// TestPackagesSubclasses: Class#subclasses keeps the order the classes were defined in when they are in several packages.
func TestPackagesSubclasses(t *testing.T) {
	requireToolchain(t)
	t.Parallel()
	slot(t)
	const src = `require "shapes"

module Early
  class First < Shapes::Shape
  end

  class Second < Shapes::Shape
  end
end

class Between < Shapes::Shape
end

require "solids"

module Late
  class Last < Shapes::Shape
  end

  class Deep < Solids::Cube
  end
end

class Final < Solids::Cube
end

p Shapes::Shape.subclasses, Solids::Cube.subclasses, Shapes::Square.subclasses, Early::First.subclasses
p Final.superclass, Final.ancestors.first(3)
`
	const solids = "require \"shapes\"\n\nmodule Solids\n  class Cube < Shapes::Shape\n  end\n\n  class Ball < Shapes::Shape\n  end\nend\n"
	dir := t.TempDir()
	files := layGems(t, dir, src, map[string]string{"shapes": shapesGem, "solids": solids})
	for _, f := range []string{"shapes/shapes.go", "solids/solids.go", "early/main.go", "late/main.go"} {
		if files[f] == nil {
			t.Fatalf("no %s in %v", f, slices.Sorted(maps.Keys(files)))
		}
	}
	got := runLaid(t, dir, files, "shapes", "solids")
	if want := "[Late::Last, Solids::Ball, Solids::Cube, Between, Early::Second, Early::First, Shapes::Square]\n"; !strings.HasPrefix(got, want) {
		t.Errorf("got %s, want it to start with %s", got, want)
	}
}
