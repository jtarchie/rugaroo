package compiler

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// MRI has one @v: a module reading what the includer's superclass assigns in any write form must read it by name (decision 324).
func TestIncluderClassWritesAnyForm(t *testing.T) {
	t.Parallel()
	for name, write := range map[string]string{
		"plain":  "@v = 5",
		"or":     "@v ||= 5",
		"and":    "@v &&= 5",
		"target": "@v, @w = 5, 6",
	} {
		t.Run(name, func(t *testing.T) {
			gem := "class Seg\n  def init\n    " + write + "\n  end\nend\nmodule Shower\n  def show = @v\nend\nclass Holder < Seg\n  include Shower\nend\n"
			out, err := compileGemApp(t, map[string]string{"thing.rb": gem}, "require \"thing\"\nh = Holder.new\nh.init\nputs h.show\n")
			if err != nil {
				t.Fatal(err)
			}
			_, body, ok := strings.Cut(out, "func Shower_Show")
			if !ok {
				t.Fatal("Shower_Show not emitted")
			}
			body, _, _ = strings.Cut(body, "\n}\n")
			if !strings.Contains(body, `rbIvarGet(self, Symbol("@v"))`) {
				t.Errorf("Shower_Show does not read the includer's @v by name:\n%s", body)
			}
		})
	}
}

// A cache Hash keyed by untyped positions keeps its Integer values typed, so `cache[k] || compute` is an Integer (decision 533).
func TestUntypedKeyHashIvarTyped(t *testing.T) {
	t.Parallel()
	gem := "class Buf\n  def initialize\n    @cache = {}\n  end\n\n  #: (untyped) -> untyped\n  def line(pos)\n    index(pos) + 1\n  end\n\n  def index(pos)\n    @cache[pos] || begin\n      i = pos.to_s.size - 1\n      @cache[pos] = i\n      i\n    end\n  end\nend\n"
	out, err := compileGemApp(t, map[string]string{"buf.rb": gem}, "require \"buf\"\nb = Buf.new\nputs b.line(10)\nputs b.line(\"ab\")\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cache *Hash[any, Integer]", "func Buf_Index(self *Buf, pos any) Integer"} {
		if !strings.Contains(strings.Join(strings.Fields(out), " "), want) {
			t.Errorf("want %q in the generated Go", want)
		}
	}
}

// A gem module's ivar takes the type the solve saw every write give it, a Hash subclass's too; one an includer writes with another type stays untyped (decision 640).
func TestGemModuleIvarTyped(t *testing.T) {
	t.Parallel()
	gem := "class Heads < Hash\nend\n\nclass Log\nend\n\nmodule Res\n  attr_reader :heads, :size, :tag\n\n  def initialize\n    @heads = Heads.new\n    @size = 0\n    @tag = \"t\"\n    @log = Log.new\n    @kind = Log\n  end\n\n  def add(s)\n    @size += 1\n    self\n  end\nend\n\nclass A\n  include Res\nend\n\nclass B\n  include Res\n\n  def retag\n    @tag = 1\n    self\n  end\nend\n"
	out, err := compileGemApp(t, map[string]string{"res.rb": gem}, "require \"res\"\na = A.new.add(\"x\")\np a.heads, a.size, a.tag\np B.new.retag.tag\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"heads **Heads[any]", "size rbOpt[Integer]", "tag any", "log *Log", "kind any"} {
		if !strings.Contains(strings.Join(strings.Fields(out), " "), want) {
			t.Errorf("want %q in the generated Go", want)
		}
	}
}

// Values read back out of storage (kramdown's env save/restore) leave @tree to its typed writes; an untyped return (liquid's Cycle @name) still declares untyped (decision 392).
func TestStoredIvarTyped(t *testing.T) {
	t.Parallel()
	gem := `class Node
  attr_reader :name, :kids
  def initialize(name)
    @name = name
    @kids = []
  end
end

class Parse
  def self.it(s) = s.start_with?("'") ? s[1..] : Node.new(s)
end

class Tree
  def initialize
    reset_env
  end

  def reset_env(opts = {})
    opts = {stack: []}.merge(opts)
    @tree = opts[:tree]
    @stack = opts[:stack]
  end

  def save_env = [@tree, @stack]

  def restore_env(env)
    @tree, @stack = *env
  end

  def open(el)
    @stack.push([@tree, 1])
    @tree = el
  end

  def close
    @tree, _ = *@stack.pop
  end

  def nested(el)
    env = save_env
    reset_env
    open(el)
    out = @tree.name
    restore_env(env)
    out
  end

  def label(s)
    @label = Parse.it(s)
    @label = s.upcase if s.empty?
    @label
  end
end
`
	app := "require \"tree\"\nt = Tree.new\nt.open(Node.new(\"a\"))\nputs t.nested(Node.new(\"b\"))\nt.close\np t.label(\"'x\")\n"
	out, err := compileGemApp(t, map[string]string{"tree.rb": gem}, app)
	if err != nil {
		t.Fatal(err)
	}
	_, decl, ok := strings.Cut(out, "type Tree struct {")
	if !ok {
		t.Fatal("Tree not emitted")
	}
	decl, _, _ = strings.Cut(decl, "\n}\n")
	fields := strings.Join(strings.Fields(decl), " ")
	for _, want := range []string{"tree *Node", "label any"} {
		if !strings.Contains(fields, want) {
			t.Errorf("Tree's fields lack %q:\n%s", want, decl)
		}
	}
}

// Counters `reset` sets and attr writers bump are Integer; a storage value initialize stores stays nilable (decision 394).
func TestWriterIvarTyped(t *testing.T) {
	t.Parallel()
	gem := `class Limits
  attr_accessor :length, :score
  attr_reader :cur

  def initialize(max, opts = {})
    @max = max
    reset(opts)
  end

  def reached? = @length > @max || @score > @max

  def reset(opts)
    @length = @score = 0
    @cur = opts[:cur]
  end

  def enter(s) = @cur = s
end

class Body
  def initialize(nodes)
    @nodes = nodes
  end

  def render(limits, s)
    limits.score += @nodes.length
    limits.length += s.length
    limits.reached?
  end
end
`
	app := "require \"limits\"\nl = Limits.new(9)\nb = Body.new([1, 2])\nb.render(l, \"abc\")\np b.render(l, \"defghij\"), l.length, l.score, l.cur\nl.enter(\"x\")\np l.cur\n"
	out, err := compileGemApp(t, map[string]string{"limits.rb": gem}, app)
	if err != nil {
		t.Fatal(err)
	}
	_, decl, ok := strings.Cut(out, "type Limits struct {")
	if !ok {
		t.Fatal("Limits not emitted")
	}
	decl, _, _ = strings.Cut(decl, "\n}\n")
	fields := strings.Join(strings.Fields(decl), " ")
	for _, want := range []string{"length Integer", "score Integer"} {
		if !strings.Contains(fields, want) {
			t.Errorf("Limits' fields lack %q:\n%s", want, decl)
		}
	}
	if strings.Contains(fields, "cur String") {
		t.Errorf("Limits' @cur lost its nil:\n%s", decl)
	}
}

// An unannotated attr writer nothing calls takes its ivar's type from the ivar's other writes (decision 445, #152);
// one a computed send may reach keeps today's untyped ivar.
func TestUncalledWriterIvarTyped(t *testing.T) {
	t.Parallel()
	src := `class Cell
  attr_accessor :value
  def initialize = @value = nil
  def set(v) = @value = v
  def get = @value
end

def render_one(v)
  v.is_a?(String) ? "s" : "o"
end

c = Cell.new
c.set("hello")
c.set(42)
p render_one(c.get)
`
	errText, ws := compileSrc(t, src)
	if errText != "" {
		t.Fatal(errText)
	}
	for _, w := range ws {
		if strings.Contains(w, "untyped") || strings.Contains(w, "dynamic call") {
			t.Errorf("unexpected warning: %s", w)
		}
	}
	_, ws = compileSrc(t, src+"c.send(ARGV.first || \"value=\", 1)\n")
	if !slices.ContainsFunc(ws, func(w string) bool { return strings.Contains(w, "render_one's parameter v is untyped") }) {
		t.Errorf("a computed send reaches value=, so @value stays untyped; warnings: %q", ws)
	}
}

// The type graph gives `a, b = nil` targets nil, a rest the Array and nested targets their parts, as destructureInto assigns them (decision 244): untyped or nothing left these parameters `any`.
func TestTypeGraphMultiWrite(t *testing.T) {
	t.Parallel()
	gem, err := os.ReadFile("../../testdata/run/gem_lenient/restish.rb")
	if err != nil {
		t.Fatal(err)
	}
	app := "require \"restish\"\np Restish.new(true).pick, Restish.new(true).split(%w[a b c d]), Restish.new(true).nested([:k, [2, 9]])\n"
	out, err := compileGemApp(t, map[string]string{"restish.rb": string(gem)}, app)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"func Restish_Label(self *Restish, text *String) String {", "func Restish_Count(self *Restish, list *Array[String]) Integer {", "func Restish_Span(self *Restish, low Integer, high Integer) Integer {"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
}

// The type graph's work list has one order: src's readers re-queued in a map's order let `both` see one call widened and not the other in one run of five, a pair that untyped show's parameter.
func TestTypeGraphOneOrder(t *testing.T) {
	t.Parallel()
	gem := `class Fmt
  def run = show(both)

  def show(pair) = pair.size

  def both
    a = indent
    b = offs
    src(true)
    [a, b]
  end

  def indent = src(true)

  def offs = src(false)

  def src(flag) = flag ? "  " : late

  def late = late2

  def late2 = late3

  def late3 = nil
end
`
	for i := range 16 {
		out, err := compileGemApp(t, map[string]string{"fmt.rb": gem}, "require \"fmt\"\np Fmt.new.run\n")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "func Fmt_Show(self *Fmt, pair *Array[*String]) Integer {") {
			t.Fatalf("run %d: Fmt#show's parameter is not an Array of String?", i)
		}
	}
}

// Sibling subclasses of a base that never names an ivar own one field each: a shared slot let the untyped one untype the other's calls (decision 511).
func TestTypeGraphIvarOwner(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../testdata/run/gem_lenient/ivarownish.rb")
	if err != nil {
		t.Fatal(err)
	}
	out, err := compileGemApp(t, map[string]string{"ivarownish.rb": string(src)}, "require \"ivarownish\"\np Ivarown.new.run(\"a\"), Ivarother.new.run(:b)\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "func Ivarbld_Wrap(self *Ivarbld, text String) String {") {
		t.Error("Ivarbld#wrap's parameter is not a String")
	}
}

func TestTypeGraphIvarWriteValue(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../testdata/run/gem_lenient/lineish.rb")
	if err != nil {
		t.Fatal(err)
	}
	out, err := compileGemApp(t, map[string]string{"lineish.rb": string(src)}, "require \"lineish\"\np Lineish.demo([+\"ab\\ncd\", 1].first)\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "return Lineish_Buf_Bsearch(self, Lineish_Buf_LineBegins(self), position)") {
		t.Error("Buf#line_for converts the line table where it passes it to bsearch")
	}
	if !strings.Contains(out, "func Lineish_Buf_Bsearch(self *Lineish_Buf, line_begins *Array[Integer], position Integer) Integer {") {
		t.Error("Buf#bsearch's parameters are not typed (Coll's dynamic bsearch reaches the private method)")
	}
}

// A call on an untyped value that code generation answers inline whatever the value holds (to_s, nil?, ==, is_a?, hash) has that type in the graph, and types the parameters it reaches (decision 516).
func TestTypeGraphUniversalRet(t *testing.T) {
	t.Parallel()
	gem := `class Univ
  def initialize(v)
    @v = v
  end

  def run = [label(@v.to_s), flag(@v.nil?), flag(@v == 1), flag(@v.is_a?(Integer)), num(@v.hash)]

  def label(s) = s.upcase

  def flag(b) = b ? 1 : 2

  def num(h) = h.class
end
`
	out, err := compileGemApp(t, map[string]string{"univ.rb": gem}, "require \"univ\"\n#: (untyped) -> untyped\ndef idu(v) = v\np Univ.new(idu(1)).run\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"func Univ_Label(self *Univ, s String) String {", "func Univ_Flag(self *Univ, b Boolean) Integer {", "func Univ_Num(self *Univ, h Integer)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
}

// A pair literal whose element is not known yet is not an Array the pair it becomes joins into untyped (decision 523).
func TestTypeGraphTransientPair(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../testdata/run/gem_lenient/yieldvalish.rb")
	if err != nil {
		t.Fatal(err)
	}
	out, err := compileGemApp(t, map[string]string{"yieldvalish.rb": string(src)}, "require \"yieldvalish\"\n#: (untyped) -> untyped\ndef idu(v) = v\np Yieldvalish.demo(idu(\"a\"))\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"func Yieldvalish_Loop_Describe(self *Yieldvalish_Loop, src *Yieldvalish_Src) any {",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
}

// TestTypeGraphOpenContainer: a Hash ivar iterated by a method the graph walks before the one that fills it yields
// not-known-yet block parameters, not untyped ones; a Hash's sort_by splits its pairs and to_h rebuilds the Hash;
// an is_a? on a union leaves the other members in its false branch (decisions 524, 525).
func TestTypeGraphOpenContainer(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../testdata/run/gem_lenient/badgeish.rb")
	if err != nil {
		t.Fatal(err)
	}
	out, err := compileGemApp(t, map[string]string{"badgeish.rb": string(src)}, "require \"badgeish\"\np Badgeish.demo([\"a\", 1].first)\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"func Badgeish_Reg_Add(self *Badgeish_Reg, name String, item *Badgeish_Item)",
		"func Badgeish_Reg_Label(self *Badgeish_Reg, name String) String {",
		"func Badgeish_Reg_Tag(self *Badgeish_Reg, item *Badgeish_Item) String {",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
}

// TestGemClassVarTyped: a gem's `@@x = {}` has the types its methods store, unless the container gets out (decision 641).
func TestGemClassVarTyped(t *testing.T) {
	t.Parallel()
	gem := `class Entry
  attr_reader :size

  def initialize(size)
    @size = size
  end
end

class Reg
  @@entries = {}
  @@names = []
  @@shared = []

  def self.add(name, size)
    @@names << name
    @@shared << name
    @@entries[name] = Entry.new(size)
  end

  def self.entry(name) = @@entries[name]
  def self.count = @@names.size
  def self.shared = @@shared
end
`
	out, err := compileGemApp(t, map[string]string{"reg.rb": gem}, "require \"reg\"\nReg.add(:a, 1)\np Reg.entry(:a).size, Reg.count, Reg.shared\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Reg_cv_entries *Hash[Symbol, *Entry]", "Reg_cv_names *Array[Symbol]", "Reg_cv_shared *Array[any]"} {
		if !strings.Contains(strings.Join(strings.Fields(out), " "), want) {
			t.Errorf("want %q in the generated Go", want)
		}
	}
}

// TestOpenConstantTyped: an empty constant has the type its uses store, unless one lets it go, and a Hash local's
// empty lists have the type appended through the slot (decision 671).
func TestOpenConstantTyped(t *testing.T) {
	t.Parallel()
	out := strings.Join(strings.Fields(compileOne(t, `class Pet
  def name = "pet"
end
class Cat < Pet
  def name = "cat"
end
NAMES = []
SIZES = {}
LEAKY = []
NAMES << "a"
SIZES[:a] = 1
LEAKY << 1
def leak = LEAKY
by_kind = {}
[Pet.new, Cat.new].each { |x| (by_kind[x.name.size] ||= []) << x }
words = {}
words[:a] = []
words[:a] << "x"
text = {}
text[:a] = +"s"
text[:a] << "t"
p NAMES.first, NAMES.size, SIZES[:a], leak.size, by_kind.size, words, text
`)), " ")
	for _, want := range []string{
		"var NAMES *Array[String]", "var SIZES *Hash[Symbol, Integer]", "var LEAKY *Array[any]",
		"by_kind := NewHash[Integer, *Array[PetI]]()", "words := NewHash[Symbol, *Array[String]]()", "text := NewHash[Symbol, *StrBuf]()",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in the generated Go", want)
		}
	}
}

// TestIncluderIvarTyped: a module's read of its includers' ivar, and a base's of its subclasses', have the type stored (decision 643).
func TestIncluderIvarTyped(t *testing.T) {
	t.Parallel()
	gem := `class Tree
  def label = "tree"
end

module Walk
  def walk = @tree.label
  def both = @both
end

class Base
  def tree_label(tree = @tree) = tree.label
end

class One < Base
  include Walk

  def initialize
    @tree = Tree.new
    @both = 1
  end
end

class Two < Base
  include Walk

  def initialize
    @tree = Tree.new
    @both = "b"
  end
end
`
	out, err := compileGemApp(t, map[string]string{"walk.rb": gem}, "require \"walk\"\np One.new.walk, One.new.both, One.new.tree_label, Two.new.walk, Two.new.both, Two.new.tree_label\n")
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(out, "func Walk_Walk")
	body, _, _ = strings.Cut(body, "\n}\n")
	if !strings.Contains(body, `rbIvarGet(self, Symbol("@tree"))`) || !strings.Contains(body, "Tree_Label(") {
		t.Errorf("Walk_Walk does not call Tree#label directly:\n%s", body)
	}
	if _, sig, ok := strings.Cut(out, "func Base_TreeLabel("); !ok || strings.Contains(strings.SplitN(sig, "\n", 2)[0], "tree any") {
		t.Errorf("Base_TreeLabel's tree is untyped")
	}
}

// TestGemDeadWriterTyped: a gem's attr writer nothing reaches does not untype its ivar; one a dynamic call or a computed
// send may reach does (decision 644).
func TestGemDeadWriterTyped(t *testing.T) {
	t.Parallel()
	gem := "class Req\nend\n\nclass App\n  attr_accessor :request\n\n  def call\n    @request = Req.new\n    self\n  end\nend\n"
	for name, c := range map[string]struct {
		reach string // the gem's code that reaches request=
		app   string
		typed bool
	}{
		"nothing": {"", "p App.new.call.request.nil?\n", true},
		"dynamic": {"def poke(obj, v) = obj.request = v\n", "xs = [App.new, nil] #: Array[untyped]\npoke(xs.first, 1)\np App.new.call.request.nil?\n", false},
		"stored":  {"SETTERS = %w[request].map { |n| \"#{n}=\" }\ndef set(obj, name, v) = obj.send(name, v)\n", "xs = [App.new, nil] #: Array[untyped]\nset(xs.first, SETTERS.sample, 1)\np App.new.call.request.nil?\n", false},
		"forward": {"class Fwd\n  def initialize(to) = @to = to\n  def method_missing(name, *args) = @to.__send__(name, *args)\nend\n", "xs = [App.new, nil] #: Array[untyped]\nFwd.new(xs.first).request = 1\np App.new.call.request.nil?\n", false},
		"other":   {"class Fwd\n  def initialize(to) = @to = to\n  def method_missing(name, *args) = @to.__send__(name, *args)\nend\n", "xs = [App.new, nil] #: Array[untyped]\nFwd.new(xs.first).call(*ARGV)\np App.new.call.request.nil?\n", true},
		"send":    {"def set(obj, name, v) = obj.send(\"#{name}=\", v)\n", "xs = [App.new, nil] #: Array[untyped]\nset(xs.first, ARGV.first || \"request\", 1)\np App.new.call.request.nil?\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := compileGemApp(t, map[string]string{"app.rb": gem + c.reach}, "require \"app\"\n"+c.app)
			if err != nil {
				t.Fatal(err)
			}
			_, body, _ := strings.Cut(out, "type App struct {")
			body, _, _ = strings.Cut(body, "\n}")
			if typed := !strings.Contains(strings.Join(strings.Fields(body), " "), "request any"); typed != c.typed {
				t.Errorf("@request typed: %v, want %v:\n%s", typed, c.typed, body)
			}
		})
	}
}

// A gem's new String stays typed while one local holds it, and is held untyped where something else may hold it too; a value tested for String is read directly (decision 647).
func TestGemOwnStringTyped(t *testing.T) {
	t.Parallel()
	gem := `module Owned
  LOG = []

  def self.alone(words)
    out = +""
    words.each { |w| out << w }
    out.length
  end

  def self.held
    log = +""
    LOG << log
    log << "x"
    log.length
  end

  def self.tested(x) = x.is_a?(String) ? x.length : 0
end
`
	app := "require \"owned\"\np Owned.alone(%w[a b]), Owned.held, Owned.tested(+\"ab\"), Owned.tested(1)\n"
	out, err := compileGemApp(t, map[string]string{"owned.rb": gem}, app)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"words *Array[String]) Integer", "Owned_Meta_Held(self *Owned_Meta) any", "Owned_Meta_Tested(self *Owned_Meta, x any) Integer"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in the generated Go", want)
		}
	}
}
