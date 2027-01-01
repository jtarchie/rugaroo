# frozen_string_literal: true

require "minitest/autorun"
require "set"
require "stringio"
require "time"

# Decision 632: a program's subclass of a core class is a core value to every type test, and keeps its class.
module CoreSubclassTests
  class OwnSet < Set
    def each
      yield 7
      self
    end
  end

  class OwnSetKid < OwnSet; end
  class PlainSet < Set; end
  class PlainSetKid < PlainSet; end

  class Str < String
    def own = "own #{size}"
  end

  class Shouting < String
    def shout
      upcase!
      self << "!"
    end
  end

  class KwShown
    def to_s(**opts) = "k#{opts.size}"
  end

  class KeyShown
    def to_s(depth: 1) = "d#{depth}"
  end

  class RestShown
    def to_s(*rest) = "r#{rest.size}"
  end

  class Loud < String
    def +(other) = "loud"
    def size = 99
  end

  class Ary < Array
    def own = size
  end

  class Hsh < Hash; end
  class St < Set; end

  class Io < StringIO
    attr_reader :closes

    def close
      @closes = (@closes || 0) + 1
      super
    end
  end

  class Tm < Time
    def own = year
  end

  class Rx < Regexp; end
  class Err < ArgumentError; end
  Pt = Struct.new(:x)
  class Pt3 < Pt; end

  class Money < Numeric
    def initialize(cents)
      @cents = cents
    end

    def cents = @cents
  end

  class Up < String
    def shout = upcase + tail
    def tail = "!"
  end

  class Upper < Up
    def tail = "?"
  end

  def self.value(i)
    [Str.new("ab"), Ary.new, Hsh.new, St.new, Io.new(+"io"), Tm.at(0), Rx.new("a"), Err.new("e"), Pt3.new(1), Money.new(5),
     "ab", [1], 7, :sym, nil][i]
  end

  def self.kind(x)
    case x
    when String then "string #{x.size}"
    when Array then "array #{x.size}"
    when Hash then "hash #{x.size}"
    when Set then "set #{x.size}"
    when StringIO then "io #{x.string}"
    when Time then "time #{x.to_i}"
    when Regexp then "regexp #{x.source}"
    when Exception then "error #{x.message}"
    when Struct then "struct"
    when Numeric then "number"
    else "other"
    end
  end

  def self.pattern(x)
    case x
    in String => s then "string #{s.size}"
    in Array => a then "array #{a.size}"
    in Hash then "hash"
    in StringIO | Time then "io or time"
    in Numeric then "number"
    else "other"
    end
  end

  # initialize fills the container, then calls super
  class FillHash < Hash
    def initialize(src = nil, default = nil, &blk)
      src&.each { |k, v| self[k.to_s] = v }
      default ? super(default) : super(&blk)
    end
  end

  class FillArray < Array
    def initialize(n)
      self << 1
      super(n, 0)
    end
  end

  class Walk
    #: () { (Integer) -> void } -> void
    def each
      yield 1
      yield 2
    end
  end

  class LoudWalk < Walk
    attr_reader :calls

    def initialize = @calls = 0

    #: () { (Integer) -> void } -> void
    def each
      @calls += 1
      super
    end
  end

  class LongWalk < LoudWalk
    #: () { (Integer) -> void } -> void
    def each
      super
      yield 3
    end
  end

  class Slot
    #: (bool) -> void
    def initialize(on)
      @on = on
      @v = Pt3.new(1)
    end

    #: () -> void
    def swap
      v = @on ? RestShown.new : nil
      @v = v
    end

    #: () -> String
    def kind = @v.class.name.to_s
  end

  class CoreSubclassTest < Minitest::Test
    CORES = [String, Array, Hash, Set, StringIO, Time, Regexp, Exception, Struct, Numeric].freeze

    def test_case_when_core_class
      got = (0..14).map { |i| CoreSubclassTests.kind(CoreSubclassTests.value(i)) }
      assert_equal ["string 2", "array 0", "hash 0", "set 0", "io io", "time 0", "regexp a", "error e", "struct", "number",
                    "string 2", "array 1", "number", "other", "other"], got
    end

    def test_pattern_core_class
      got = [0, 1, 2, 4, 5, 9, 10, 11, 12, 13].map { |i| CoreSubclassTests.pattern(CoreSubclassTests.value(i)) }
      assert_equal ["string 2", "array 0", "hash", "io or time", "io or time", "number", "string 2", "array 1", "number", "other"], got
    end

    def test_is_a_and_eqq
      10.times do |i|
        x = CoreSubclassTests.value(i)
        core = CORES.fetch(i)
        assert_equal [core], CORES.select { |k| x.is_a?(k) }
        assert_equal [core], CORES.select { |k| k === x }
        refute x.instance_of?(core)
      end
      x = CoreSubclassTests.value(0)
      assert x.is_a?(String) && x.kind_of?(String) && !x.instance_of?(String) && x.instance_of?(Str)
      x = CoreSubclassTests.value(4)
      assert x.is_a?(StringIO) && !x.instance_of?(StringIO)
      x = CoreSubclassTests.value(9)
      assert x.is_a?(Numeric) && !x.is_a?(Integer)
      assert_includes Money.ancestors, Numeric
    end

    def test_known_type
      x = Str.new("a")
      assert(case x when String then true else false end)
      assert x.is_a?(String)
      u = [x, 1].first
      assert_equal "own 1", (u.is_a?(String) ? u.own : "no") if u.is_a?(Str)
      assert_equal 5, Money.new(5).then { |m| m.is_a?(Numeric) ? m.cents : 0 }
    end

    def test_enumerable_tests
      xs = [CoreSubclassTests.value(0), "s", 1, CoreSubclassTests.value(1)]
      assert_equal [Str, String], xs.grep(String).map(&:class)
      assert_equal 1, xs.grep(Array).size
      assert [Str.new("a"), "b"].all?(String)
      refute xs.all?(String)
      assert xs.any?(Array)
      assert_equal 2, xs.count { |v| v.is_a?(String) }
      strings, rest = xs.partition { |v| v.is_a?(String) }
      assert_equal [2, 2], [strings.size, rest.size]
    end

    def test_narrowed_value_is_the_object
      x = CoreSubclassTests.value(1)
      if x.is_a?(Array)
        x << 1
        x.push(2)
      end
      assert_equal [1, 2], x.to_a
      assert_equal Ary, x.class
      h = CoreSubclassTests.value(2)
      h[:a] = 1 if h.is_a?(Hash)
      assert_equal [Hsh, 1], [h.class, h.size]
      io = CoreSubclassTests.value(4)
      case io
      when StringIO
        same = io
        io.write("XY")
      end
      assert_same io, same
      assert_equal "XY", io.string
    end

    def test_core_methods_take_one
      m = Str.new("b")
      assert_equal "ab", "a" + m
      assert_equal "b!", m + "!"
      assert_equal "a/b", File.join("a", m)
      assert_equal ["a", "c"], "abc".split(m)
      assert_equal 12, Integer(Str.new("12"))
      assert_equal "b-1", "%s-%d" % [m, 1]
      assert m < "c"
      assert m.between?("a", "c")
      assert_match(/b/, m)
      assert(/b/ === m)
      assert_equal 0, (/b/ =~ m)
      assert_equal 5.0, Time.at(5) - Tm.at(0)
      assert Rx.new("a") == /a/ && /a/ == Rx.new("a")
      assert_equal "x", "a".sub(Rx.new("a"), "x")
    end

    def test_equality_and_keys
      m = Str.new("q")
      assert m == "q" && "q" == m && m.eql?("q") && "q".eql?(m)
      h = { "q" => 1 }
      h[m] = 2
      assert_equal 1, h.size
      ys = [Str.new("q"), "r"]
      assert ys.include?("q") && ys.include?(Str.new("r"))
      assert_equal 2, (ys + ["q"]).uniq.size
    end

    def test_mixed_list_keeps_each_class
      xs = [Loud.new("a"), "a"]
      assert_equal [99, 1], xs.map(&:size)
      assert_equal ["loud", "a!"], xs.map { |x| x + "!" }
      assert_equal [Loud, String], xs.map(&:class)
      a, b = StringIO.new, Io.new
      [a, b].map(&:close)
      assert_equal 1, b.closes
      assert a.closed? && b.closed?
      [b].each(&:close)
      assert_equal 2, b.closes
    end

    def test_makers_answer_the_subclass
      assert_equal [Tm, Tm, Tm, Tm], [Tm.at(0), Tm.now, Tm.utc(2020), Tm.parse("2020-01-02")].map(&:class)
      assert_equal 2020, Tm.utc(2020).own
      assert_equal [Ary, 2], [Ary[1, 2].class, Ary[1, 2].own]
      assert_equal St, St[1].class
      assert_equal Io, Io.open("a").class
      assert_equal Rx, Rx.compile("a").class
      assert_equal [Str, Str, Tm], [Str.new("a").dup, Str.new("a").clone, Tm.at(0).dup].map(&:class)
    end

    def test_an_array_subclass_beside_typed_arrays
      a = Ary.new
      a << 1 << 2
      assert_equal [[1, 2, 3], [0, 1, 2], [5], [1, 5, 2]], [a + [3], [0] + a, [1, 5] - a, [1, 5] | a]
      assert_equal [[1, 1], [2, 2]], a.zip([1, 2])
      assert_equal [0, 1, 2], [0].concat(a)
      s = Ary.new
      s << "a" << "b"
      assert_equal [%w[z a b], %w[a b c], "ab"], [["z"] + s, s + ["c"], s.join]
    end

    def test_an_array_subclass_of_rows
      a = Ary.new
      a << [1, 2] << [3, 4]
      assert_equal [[[1, 3], [2, 4]], { 1 => 2, 3 => 4 }, [1, 2]], [a.transpose, a.to_h, a.assoc(1)]
      b = Ary.new
      b << 5 << 6
      assert_equal [[5, 5], [6, 6]], [b, b].transpose
    end

    def test_a_hash_subclass_beside_typed_hashes
      h = Hsh.new
      h[:a] = 1
      assert_equal [{ b: 2, a: 1 }, { a: 1, b: 2 }, { a: 1, z: 1 }], [{ b: 2 }.merge(h), h.merge({ b: 2 }), { **h, z: 1 }]
      assert_operator({ a: 1 }, :<=, h)
    end

    def test_try_convert_answers_the_object
      a = Ary.new
      h = Hsh.new
      l = [1]
      assert_same a, Array.try_convert(a)
      assert_same h, Hash.try_convert(h)
      assert_same l, Array.try_convert(l)
    end

    class ToStr
      def initialize(v)
        @v = v
      end

      def to_str = @v
    end

    def test_string_try_convert
      s = Up.new("a")
      got = String.try_convert(s)
      assert_same s, got
      assert_equal [Up, "A!"], [got.class, got.shout]
      assert_equal ["b", "c", nil, nil], [String.try_convert("b"), String.try_convert(ToStr.new("c")), String.try_convert(3), String.try_convert(ToStr.new(nil))]
      e = assert_raises(TypeError) { String.try_convert(ToStr.new(1)) }
      assert_equal "can't convert CoreSubclassTests::CoreSubclassTest::ToStr to String (CoreSubclassTests::CoreSubclassTest::ToStr#to_str gives Integer)", e.message
    end

    def test_nested_subclass_overrides
      assert_equal ["A!", "A?"], [Up.new("a"), Upper.new("a")].map(&:shout)
      assert Upper.new("a").is_a?(String)
    end

    def test_rescue_by_core_class
      raise Err, "m"
    rescue ArgumentError => e
      assert_equal [Err, "m"], [e.class, e.message]
      assert e.is_a?(StandardError)
    end
  end

  class HashSplatTest < Minitest::Test
    class Opts < Hash; end

    #: (a: untyped, ?b: untyped, **untyped) -> Array[untyped]
    def named(a:, b: 2, **rest) = [a, b, rest]

    #: (a: untyped) -> untyped
    def one(a:) = a

    def test_into_named_keywords
      opts = Opts.new
      opts[:a] = 1
      assert_equal 1, one(**opts)
      assert_equal [1, 2, {}], named(**opts)
      opts[:z] = 3
      assert_equal [1, 2, { z: 3 }], named(**opts)
      assert_equal "unknown keyword: :z", assert_raises(ArgumentError) { one(**opts) }.message
    end
  end

  # Hash[] on a subclass, and what copies one, answer the subclass
  class KeptHashTest < Minitest::Test
    class Opts < Hash
      def hi = "hi #{size}"
    end

    class Tagged < Hash
      attr_accessor :tag

      def merge(other) = super
    end

    class Resolving < Hash
      def merge(other, &blk) = super(other, &blk)
    end

    class Par < Hash
      def [](k) = super(k.to_s)
    end

    class Chi < Par
      def z = 1
    end

    # `super(*args)` into Hash.new's optional default
    class Splatted < Hash
      def initialize(*args)
        self[:foo] = :bar
        super(*args)
      end
    end

    class SplattedStrings < Hash
      def initialize(*args) = super(*args)
    end

    # nothing makes one, so its args have no type
    class SplattedUnused < Hash
      def initialize(*args) = super(*args)
    end

    class OwnToHash < Hash
      def to_hash = { "own" => "to_hash" }
    end

    def test_an_own_to_hash_of_another_type
      assert_equal [{ 1 => 2, 3 => 4 }, { 5 => 6 }], [{ 1 => 2 }.merge(OwnToHash[3, 4]), { 1 => 2 }.replace(OwnToHash[5, 6])]
      assert_equal({ "own" => "to_hash" }, OwnToHash.new.to_hash)
    end

    def test_super_of_a_splat_is_the_default
      assert_equal [:bar, 3], [Splatted.new(3)[:foo], Splatted.new(3)[9]]
      assert_nil Splatted.new[9]
      assert_equal "s", SplattedStrings.new("s")[1]
      assert_nil SplattedStrings.new[1]
    end

    def test_brackets
      o = Opts["a" => 1]
      assert_equal [Opts, "hi 1", 1], [o.class, o.hi, o["a"]]
      assert_equal [Opts, Opts], [Opts["k", 2].class, Opts[[["x", 1]]].class]
      assert_equal Hash, Hash["a" => 1].class
      assert_equal [Chi, 1], [Chi["a" => 1].class, Chi["a" => 1].z]
    end

    def test_merge
      o = Opts["a" => 1]
      m = o.merge({ "b" => 2 })
      assert_equal [Opts, "hi 2", "hi 1"], [m.class, m.hi, o.hi]
      assert_equal [Opts, Opts], [o.merge.class, o.compact.class]
      r = o.merge({ "a" => 5 }) { |_, a, b| a + b }
      assert_equal [Opts, 6], [r.class, r["a"]]
      assert_equal [Hash, Hash], [o.select { true }.class, o.to_h.class]
      c = Chi["a" => 1].merge({ "b" => 2 })
      assert_equal [Chi, 2], [c.class, c[:b]]
    end

    def test_merge_through_super
      t = Tagged.new
      t[1] = 2
      t.tag = "t"
      m = t.freeze.merge({ 3 => 4 })
      assert_equal [Tagged, "t", 2, false], [m.class, m.tag, m.size, m.frozen?]
      r = Resolving.new
      r[1] = 1
      m = r.merge({ 1 => 5 }) { |_, a, b| a + b }
      assert_equal [Resolving, 6], [m.class, m[1]]
    end

    def test_new_with_a_default
      o = Opts.new { |h, k| h[k] = k * 2 }
      assert_equal "bb", o["b"]
      assert_equal "qq", o.merge({ "z" => "y" })["q"]
      assert_equal [5, Opts], [Opts.new(5)[1], Opts.new(5).class]
    end
  end

  # `super(*keys, &block)`: the block goes ahead of the rest in the Go call (decision 638)
  class FetchValuesSuperTest < Minitest::Test
    class Low < Hash
      def fetch_values(*keys, &block)
        super(*keys.map { |k| k.to_s.downcase }, &block)
      end
    end

    def test_it
      h = Low.new
      h["a"] = 1
      assert_equal [1], h.fetch_values("A")
      assert_equal [1, 10], h.fetch_values("A", "B") { |k| k.size * 10 }
      assert_raises(KeyError) { h.fetch_values("B") }
    end
  end

  # a subclass's own lookup answers an untyped key, not the core class's form for one
  class OwnLookupTest < Minitest::Test
    class Loose < Hash
      def [](key) = super(key.to_s)
      def key?(key) = super(key.to_s)
    end

    class Fixed < Array
      def index(_x) = 42
    end

    #: (untyped) -> untyped
    def u(x) = x

    #: (untyped) -> untyped
    def held(x) = x

    def test_own_lookup
      h = Loose.new
      h["a"] = 1
      assert_equal [1, true, 1, true], [h[u(:a)], h.key?(u(:a)), held(h)[:a], held(h).key?(:a)]
      assert_equal 42, Fixed.new(2, 1).index(u(7))
    end
  end

  # A Set subclass names itself, and what makes a new Set from it makes one of its class.
  class SetSubclassTest < Minitest::Test
    class Tags < Set; end
    class Shouted < Tags; end

    class Marked < Set
      def inspect = "m#{super}"
    end

    def test_inspect_names_the_class
      assert_equal "#<CoreSubclassTests::SetSubclassTest::Tags: {1}>", Tags.new([1]).inspect
      assert_equal "#<CoreSubclassTests::SetSubclassTest::Tags: {}>", Tags[].to_s
      assert_equal "#<CoreSubclassTests::SetSubclassTest::Shouted: {:a}>", Shouted.new([:a]).inspect
      assert_equal "m#<CoreSubclassTests::SetSubclassTest::Marked: {1}>", Marked.new([1]).inspect
      assert_equal "#<CoreSubclassTests::SetSubclassTest::Marked: {1}>", Marked.new([1]).to_s
    end

    def test_operators_keep_the_class
      a = Tags.new([1, 2])
      assert_equal [Tags] * 8, [a | [3], a + [3], a.union([3]), a & [1], a.intersection([1]), a - [1], a.difference([1]), a ^ [2, 3]].map(&:class)
      assert_equal [[1, 2, 3], [1], [2]], [(a | [3]).to_a, (a & [1]).to_a, (a - [1]).to_a]
      assert_equal [3, 1], (a ^ [2, 3]).to_a
      assert_equal [1, 3], (Set[1, 2] ^ [2, 3]).to_a
    end
  end

  # A mutator that answers the receiver, or nil, answers the object itself.
  class BangSelfTest < Minitest::Test
    class Tags < Set; end
    class Counts < Hash; end
    class List < Array; end

    def test_self_or_nil
      s = Tags.new([1, 2, 3])
      assert_same s, s.filter! { |x| x > 1 }
      assert_same s, s.reject! { |x| x > 2 }
      assert_same s, s.add?(9)
      assert_same s, s.delete?(9)
      assert_equal [nil, nil], [s.add?(2), s.select! { |_x| true }]
      h = Counts.new
      h[:a] = 1
      assert_nil(h.reject! { |_k, _v| false })
      assert_same h, h.select! { |_k, _v| false }
      a = List.new
      a << 1 << 1
      assert_same a, a.uniq!
      assert_nil a.uniq!
    end
  end

  # `super(...)` in initialize of a Set, Hash or Range subclass gives the core class its contents.
  class ContainerSuperTest < Minitest::Test
    class Given < Set
      def initialize(items) = super
    end

    class Splat < Set
      def initialize(*args) = super
    end

    class Mapped < Set
      def initialize(items)
        super(items) { |x| x + 1 }
      end
    end

    class Filled < Set
      def initialize(items)
        super()
        items.each { |x| add(x) }
      end
    end

    class Base < Set
      def initialize(items)
        super(items)
      end
    end

    class Both < Base
      def initialize(a, b)
        super(a + b)
      end
    end

    class Counts < Hash
      def initialize(start)
        super(start)
        self[:x] += 1
      end
    end

    class Lists < Hash
      def initialize
        super { |h, k| h[k] = [] }
      end
    end

    class Span < Range
      def initialize(a, b) = super
    end

    class Plain < Hash; end
    class Plainer < Plain; end

    def test_new_of_a_class_two_levels_down
      assert_equal [3, 4, 0], [Plainer.new(3)[1], Plain.new { |_h, _k| 4 }[1], Plainer.new.size]
    end

    def test_set
      assert_equal [[1, 2], [3], [2], [4], [5, 6]], [Given.new([1, 2]).to_a, Splat.new([3]).to_a, Mapped.new([1]).to_a, Filled.new([4]).to_a, Both.new([5], [6]).to_a]
    end

    def test_hash
      c = Counts.new(5)
      assert_equal [6, 5], [c[:x], c[:y]]
      l = Lists.new
      l[:a] << 1
      assert_equal [[1], [:a]], [l[:a], l.keys]
    end

    def test_range
      assert_equal [5, 6, 7], Span.new(5, 7).to_a
    end
  end

  # An untyped receiver, or one of its own class, answers what the typed call does.
  class UntypedSubclassTest < Minitest::Test
    class St < Set; end
    class St2 < St; end

    class Loud < Set
      def |(_other) = Loud[9]
    end

    class Str < String; end

    class Rows < Array
      def zip(_other) = 8
    end

    #: (untyped) -> untyped
    def loose(x) = x

    def test_an_overridden_row_method
      assert_equal [8, [[1, 2]]], [loose(Rows.new).zip([1]), loose([1]).zip([2])]
    end

    def test_set_operators_keep_the_subclass
      r = loose(St[1, 2])
      assert_equal "#<#{St}: {2}>", (r - Set[1]).inspect
      got = [r.difference([1]), r | [3], r + [3], r.union([3]), r & [1], r.intersection(Set[1]), r ^ [1, 9]]
      assert_equal [[2], [1, 2, 3], [1, 2, 3], [1, 2, 3], [1], [1], [9, 2]], got.map(&:to_a)
      assert_equal [St], got.map(&:class).uniq
      assert_equal [St2, Set], [loose(St2[1]) - [1], loose(Set[1]) - [1]].map(&:class)
      assert_equal [9], (loose(Loud[1]) | [2]).to_a
    end

    def test_clamp_answers_the_object_or_a_bound
      s = Str.new("c")
      assert_equal %w[b c d], [s.clamp("a", "b"), s.clamp("a", "d"), s.clamp("d", "e")].map(&:to_s)
      assert_equal [String, Str, String], [s.clamp(loose("a"), loose("b")), s.clamp("a", "d"), s.clamp("d".."e")].map(&:class)
      assert_equal "d", s.clamp(Str.new("d"), Str.new("e")).to_s
      u = loose(s)
      assert_equal [String, Str, Str], [u.clamp("a", "b"), u.clamp("a", "d"), u.clamp(Str.new("d"), "e")].map(&:class)
      assert_raises(ArgumentError) { s.clamp("z", "a") }
    end

    def test_untyped_strings_of_a_subclass_compare
      assert_equal %w[a aa b], [loose(Str.new("b")), loose(Str.new("a")), loose("aa")].sort.map(&:to_s)
      assert_equal 1, loose(Str.new("b")) <=> loose(Str.new("a"))
      assert loose(Str.new("b")) < loose(Str.new("c"))
    end

    # Decision 662: an edit changes the object, for every name it has.
    def test_a_string_subclass_edited_in_place
      s = Str.new("a-b")
      same = s
      assert_same s, s.upcase!
      assert_nil s.upcase!
      assert_same s, s << "c" << "d"
      assert_equal "A-Bcd", same.to_s
      s.sub!("-", "+")
      s.insert(1, "_")
      assert_equal "A_+", s.slice!(0, 3)
      s[0] = "x"
      assert_equal "xcd", same.to_s
      s.replace("new")
      s.prepend("a ")
      assert_equal "a new", same.to_s
      s.clear
      assert_equal 0, same.size
      assert_raises(FrozenError) { s.freeze << "q" }
    end

    # The compile doubled its work per link, and did not finish.
    def test_a_long_chain_of_appends
      s = Str.new("a")
      s << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b"
      t = +"a"
      t << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b" << "b"
      assert_equal ["a#{"b" * 30}"] * 2, [s.to_s, t]
    end

    def test_self_edited_in_a_string_subclass
      s = Shouting.new("hey")
      assert_same s, s.shout
      assert_equal "HEY!", s.to_s
    end

    def test_new_on_a_core_class_found_at_run_time
      assert_equal [[], "", {}], [[1], "s", { a: 1 }].map { |v| v.class.new }
      kinds = [Array, Hash] #: Array[untyped]
      assert_equal [0, 0], kinds[0].new(2, 0)
      assert_equal [1], kinds[0].new([1])
      assert_equal 5, kinds[1].new(5)[:none]
      assert_raises(ArgumentError) { kinds[0].new(-1) }
    end

    def test_to_s_with_only_optional_arguments
      assert_equal "k0 d1 r0", [KwShown.new, KeyShown.new, RestShown.new].join(" ")
    end

    def test_entries_stored_before_super_stay
      assert_equal({ "a" => 1 }, FillHash.new({ a: 1 }).to_h)
      assert_equal [7, "qq", 0], [FillHash.new({ a: 1 }, 7)["z"], FillHash.new { |_h, k| k * 2 }["q"], FillHash.new.size]
      assert_equal [0, 0], FillArray.new(2).to_a
    end

    def test_super_passes_the_block_of_a_yielding_method
      seen = [] #: Array[Integer]
      w = LongWalk.new
      w.each { |x| seen << x }
      w.each do |x|
        break if x == 2

        seen << x
      end
      assert_equal [[1, 2, 3, 1], 2], [seen, w.calls]
    end

    def test_an_ivar_takes_another_class_or_nil
      a = Slot.new(true)
      b = Slot.new(false)
      first = a.kind
      a.swap
      b.swap
      assert_equal ["CoreSubclassTests::Pt3", "CoreSubclassTests::RestShown", "NilClass"], [first, a.kind, b.kind]
    end
  end

  class Squares < Array
    def total = sum
  end

  class Stamped < Time
    attr_reader :tag

    def mark(tag)
      localtime(3600)
      @tag = tag
      self
    end
  end

  class HeldClassTest < Minitest::Test
    def one(k) = k.at(5)

    def zoned(k) = k.at(1.5, in: "+05:00").hour

    def test_an_array_subclass_takes_a_size_and_a_block
      l = Squares.new(3) { |i| i * i }
      assert_equal [[0, 1, 4], 5, Squares], [l.to_a, l.total, l.class]
      assert_equal %w[A A], Squares.new(2) { "a" }.map(&:upcase)
      assert_empty Squares.new(0) { |i| i }
    end

    def test_a_held_class_makes_its_own_time
      assert_equal [Time, Stamped], [one(Time).class, one(Stamped).class]
      assert_equal [5, 5], [zoned(Time), zoned(Stamped)]
    end

    def test_utc_and_localtime_answer_the_object
      t = Stamped.at(0)
      assert_equal [Stamped, Stamped, Stamped], [t.utc.class, t.localtime.class, t.gmtime.class]
      assert_same t, t.utc
      assert_equal [:x, 3600], [t.mark(:x).tag, t.utc_offset]
    end

    def test_a_set_subclass_of_a_subclass
      assert_equal [[7], [7], [1], [3]], [OwnSet.new([1]).map { |x| x }, OwnSetKid.new([1]).sort, OwnSetKid.new([1]).to_a, PlainSetKid.new([3]).to_a]
    end
  end

  class EditedText < String
    attr_accessor :tag #: Integer?
  end

  class EditedKid < EditedText
    def swap! = gsub!("a", "b")
  end

  class LoudText < String
    def sub!(*args)
      r = super
      r && self << "!"
    end
  end

  class StringBangTest < Minitest::Test
    #: (untyped) -> untyped
    def u(v) = v

    def test_edits_answer_the_object
      s = EditedText.new("aabbcc")
      assert_same s, s.sub!("a", "x")
      assert_same s, s.gsub!(/b/, "y")
      assert_same s, s.tr!("c", "z")
      assert_same s, s.squeeze!
      assert_equal ["xayz", EditedText], [s.to_s, s.class]
      assert_equal [nil, nil, nil, nil], [s.sub!("q", "x"), s.gsub!("q", "x"), s.tr!("q", "x"), s.squeeze!]
    end

    def test_a_change_to_the_same_text_is_a_change
      s = EditedText.new("ab")
      assert_same s, s.sub!("a", "a")
      assert_same s, s.tr!("a", "a")
      t = u(EditedText.new("ab"))
      assert_same t, t.sub!("a", "a")
      assert_same t, t.tr!("a", "a")
    end

    def test_untyped
      s = u(EditedText.new("aabbcc"))
      assert_same s, s.sub!("a", "x")
      assert_same s, s.gsub!(/b/, "y")
      assert_same s, s.tr!("c", "z")
      assert_same s, s.squeeze!
      assert_equal ["xayz", EditedText], [s.to_s, s.class]
      assert_nil s.sub!("q", "x")
      s.freeze
      assert_raises(FrozenError) { s.sub!("x", "q") }
      assert_equal "xayz", s.to_s
    end

    def test_held_in_a_hash
      h = { k: EditedText.new("ab") }
      h[:k]&.sub!("a", "z")
      assert_equal ["zb"], h.values.map(&:to_s)
    end

    def test_a_subclass_of_a_subclass
      s = EditedKid.new("aab")
      s.tag = 1
      assert_same s, s.swap!
      assert_same s, s.squeeze!
      assert_equal ["b", EditedKid, 1], [s.to_s, s.class, s.tag]
      assert_nil s.swap!
      d = s.dup
      assert_equal [EditedKid, 1], [d.class, d.tag]
      d << "a"
      d.swap!
      assert_equal %w[b bb], [s.to_s, d.to_s]
      s.freeze
      assert_equal [true, false, true], [s.frozen?, s.dup.frozen?, s.clone.frozen?]
      assert_equal EditedKid, s.dup.class
      assert_raises(FrozenError) { s.gsub!("b", "a") }
    end

    def test_super_in_an_override
      s = LoudText.new("ab")
      assert_same s, s.sub!("a", "b")
      assert_equal "bb!", s.to_s
      assert_nil s.sub!("q", "b")
    end
  end
end
