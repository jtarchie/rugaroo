package compiler

import (
	"context"
	"os"
	"strings"
	"testing"
)

// Which classes are Go value structs (decision 441): the MRI tests prove the behaviour, this pins the representation.
func TestValueClasses(t *testing.T) {
	t.Parallel()
	const data = "P = Data.define(:x, :y) #: [Integer, Float]\na = P.new(x: 1, y: 2.0)\np a.with(x: 3)\n"
	const plain = "# @value\nclass V\n  attr_reader :x #: Integer\n\n  #: (Integer x) -> void\n  def initialize(x)\n    @x = x\n  end\nend\np V.new(1).x\n"
	cases := map[string]struct{ src, want string }{
		"data":         {data, "func NewP(__v0 Integer, __v1 Float) P {"},
		"data_equal":   {data + "p a.equal?(a)\n", "func NewP(__v0 Integer, __v1 Float) *P {"},
		"data_big":     {"P = Data.define(:a, :b, :c) #: [String, String, Integer]\np P.new(\"a\", \"b\", 1)\n", "func NewP(__v0 String, __v1 String, __v2 Integer) *P {"},
		"data_untyped": {"P = Data.define(:a)\np P.new(1)\n", "func NewP(__v0 any) *P {"},
		"annotated":    {plain, "func NewV(x Integer) V {"},
		"unannotated":  {strings.TrimPrefix(plain, "# @value\n"), "func NewV(x Integer) *V {"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			out, _, err := CompileWithWarnings(context.Background(), os.DirFS("../.."), "main.rb", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("want %q in the generated Go", tc.want)
			}
		})
	}
}

// A Struct's setter takes its member's type: what the class's generated []= and keyword initialize store is cast to
// it, so neither makes it untyped (decision 549).
func TestStructSetterType(t *testing.T) {
	t.Parallel()
	const src = "T = Struct.new(:a, :b)\nt = T.new(1, 2)\nt.b = (t.b ^ 3) + 1\np t.b\n"
	out, _, err := CompileWithWarnings(context.Background(), os.DirFS("../.."), "main.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if want := "func T_BSet(self *T, __v Integer) Integer {"; !strings.Contains(string(out), want) {
		t.Fatalf("want %q in the generated Go", want)
	}
}

// A rescue that only reads its exception records no backtrace, where one that hands it on does (decision 343); a catch is
// typed by its block and its tag's throws (decision 666).
func TestRescueAndCatchShapes(t *testing.T) {
	t.Parallel()
	const capture, typed = "r_ = rbCaptureBacktrace(r_)", "n := Integer(0)"
	const count = "n = 0\n3.times { |i| n += catch(:t) { throw :t, i if i > 1; 0 } }\np n\n"
	for name, tc := range map[string]struct {
		src, want string
		has       bool
	}{
		"reads":      {"begin\n  Integer(\"x\")\nrescue ArgumentError => e\n  puts e.message, \"#{e}\"\nend\n", capture, false},
		"hands_on":   {"begin\n  Integer(\"x\")\nrescue ArgumentError => e\n  p e\nend\n", capture, true},
		"read_later": {"begin\n  Integer(\"x\")\nrescue ArgumentError => e\n  puts e.message\nend\np e\n", capture, true},
		"backtrace":  {"begin\n  Integer(\"x\")\nrescue ArgumentError => e\n  puts e.backtrace&.size\nend\n", capture, true},
		"held":       {"x = ArgumentError.new\nbegin\n  raise x\nrescue ArgumentError => e\n  puts e.message\nend\n", capture, true},
		"catch":      {count, typed, true},
		"catch_open": {count + "def toss(tag) = throw(tag)\ntoss(:t) if n > 99\n", typed, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, _, err := CompileWithWarnings(context.Background(), os.DirFS("../.."), "main.rb", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(out), tc.want) != tc.has {
				t.Fatalf("%q in the generated Go: want %v", tc.want, tc.has)
			}
		})
	}
}
