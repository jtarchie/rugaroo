# rbs_inline: enabled

require "minitest/autorun"

# Enumerable's call forms beyond the plain one (#145), on Array and on a class that includes Enumerable.
module EnumerableTests
  class Bag
    include Enumerable #[Integer]

    #: (*Integer) -> void
    def initialize(*ns)
      @ns = ns
    end

    #: () { (Integer) -> void } -> void
    def each(&block) = @ns.each(&block)
  end

  class FormsTest < Minitest::Test
    def test_member
      assert [1, 2, 3].member?(2)
      refute [1, 2, 3].member?(5)
      assert Bag.new(1, 2, 3).member?(3)
      refute Bag.new(1, 2, 3).member?(0)
    end

    def test_sum_init
      assert_equal 16, [1, 2, 3].sum(10)
      assert_equal 6.0, [1, 2, 3].sum(0.0)
      assert_equal 7.0, [1.5, 2.5].sum(3)
      assert_equal 1.0, ([0.1] * 10).sum(0.0)
      assert_equal 13.0, [1, 2, 3].sum(1.0) { |x| x * 2 }
      assert_equal 22, [1, 2, 3].sum(10) { |x| x * 2 }
      assert_equal 3.5, [1, 2].sum(2) { |x| x * 0.5 }
      assert_equal Rational(7, 2), [1, 2].sum(Rational(1, 2))
      assert_equal 0, [].sum(0)
      assert_equal 16, Bag.new(1, 2, 3).sum(10)
      assert_equal 6.5, Bag.new(1, 2, 3).sum(0.5)
      assert_equal 12.0, Bag.new(1, 2, 3).sum(0.0) { |x| x * 2 }
      assert_equal 16, (1..3).sum(10)
      assert_equal "abc", %w[b c].sum("a")
      assert_equal [1, 2, 3], [[2], [3]].sum([1])
      assert_equal [1, 2], [[1], [2]].sum([])
    end

    def test_inject_symbol
      assert_equal 6, [1, 2, 3].inject(:+)
      assert_equal 6, [1, 2, 3].reduce(:*)
      assert_equal 6, [1, 2, 3].reduce(1, :*)
      assert_equal 16, [1, 2, 3].inject(10, :+)
      assert_nil [].inject(:+)
      assert_equal 3, [5, 3, 9].inject(:gcd).then { |g| g + 2 }
      assert_equal "abc", %w[a b c].inject(:+)
      assert_equal 6.5, [1, 2, 3].inject(0.5, :+)
      assert_equal 6, Bag.new(1, 2, 3).inject(:+)
      assert_equal 60, Bag.new(3, 4, 5).reduce(1, :*)
      assert_equal 10, (1..4).inject(:+)
    end

    def test_min_max_with_block
      assert_equal 3, [1, 2, 3].min { |a, b| b <=> a }
      assert_equal 1, [1, 2, 3].max { |a, b| b <=> a }
      assert_equal "ccc", %w[a ccc bb].max { |a, b| a.size <=> b.size }
      assert_equal [3, 1], [1, 2, 3].minmax { |a, b| b <=> a }
      assert_equal [3, 2], [1, 2, 3].min(2) { |a, b| b <=> a }
      assert_equal [1, 2], [1, 2, 3].max(2) { |a, b| b <=> a }
      assert_nil [].min { |a, b| a <=> b }
      assert_equal [nil, nil], [].minmax { |a, b| a <=> b }
      assert_equal "a", %w[a b c].minmax { |a, b| a.size <=> b.size }.first
      assert_equal 3, Bag.new(1, 2, 3).min { |a, b| b <=> a }
      assert_equal 1, Bag.new(1, 2, 3).max { |a, b| b <=> a }
      assert_equal [3, 1], Bag.new(1, 2, 3).minmax { |a, b| b <=> a }
      assert_equal [1, 2], Bag.new(3, 1, 2).max(2) { |a, b| b <=> a }
      assert_equal 4, (1..4).min { |a, b| b <=> a }
      assert_equal [4, 1], (1..4).minmax { |a, b| b <=> a }
    end

    # The caller's own Hash is counted into, whatever types it has (decision 629).
    def test_tally_into_a_hash_of_other_types
      empty = {}
      [1, 2, 1].tally(empty)
      assert_equal({ 1 => 2, 2 => 1 }, empty)
      words = %w[a b a] #: untyped
      counts = { "a" => 1 }
      assert_same counts, words.tally(counts)
      assert_equal({ "a" => 3, "b" => 1 }, counts)
      zero = Hash.new(0)
      %w[q r q].tally(zero)
      assert_equal({ "q" => 2, "r" => 1 }, zero)
    end

    class TallyCounts
      def initialize(hash) = @hash = hash
      def to_hash = @hash
    end

    class TallyLiteral
      def to_hash = { "a" => 1 }
    end

    # An object with only to_hash is converted, and the counts go into the Hash it gives (#323).
    def test_tally_into_an_object_with_to_hash
      assert_equal({ "a" => 3, "b" => 1 }, %w[a b a].tally(TallyLiteral.new))
      counts = TallyCounts.new({ "z" => 4 })
      %w[a z].tally(counts)
      assert_equal({ "z" => 5, "a" => 1 }, counts.to_hash)
    end

    def test_tally_into_hash
      h = { 1 => 5 }
      assert_equal({ 1 => 6, 2 => 1, 3 => 1 }, [1, 2, 3].tally(h))
      assert_equal({ 1 => 6, 2 => 1, 3 => 1 }, h)
      assert_equal({ 1 => 2, 2 => 1, 3 => 1 }, Bag.new(1, 2, 3).tally({ 1 => 1 }))
      assert_equal({ 1 => 1, 2 => 1 }, [1, 2].tally(Hash.new(100)))
      assert_same h, [4].tally(h)
      frozen = { 1 => 1 }.freeze
      begin
        Bag.new.tally(frozen)
        flunk "tally into a frozen Hash"
      rescue FrozenError => e
        assert_kind_of FrozenError, e
      end
    end
  end

  class OptBag
    include Enumerable #[Integer?]

    #: (*Integer?) -> void
    def initialize(*ns)
      @ns = ns
    end

    #: () { (Integer?) -> void } -> void
    def each(&block) = @ns.each(&block)
  end

  class StrBag
    include Enumerable #[String]

    #: (*String) -> void
    def initialize(*ss)
      @ss = ss
    end

    #: () { (String) -> void } -> void
    def each(&block) = @ss.each(&block)
  end

  # The forms decision 450 adds (#145)
  # blockless keep_if, select!, map!, find, Hash#select ...: an Enumerator whose size, to_a and inspect match MRI's
  class PendingEnumTest < Minitest::Test
    def test_blockless_sizes_and_inspect
      a = [3, 1, 2]
      h = {a: 1, b: 2}
      assert_equal [3, 3, nil, nil, 3], [a.keep_if.size, a.select!.size, a.find.size, a.bsearch.size, a.flat_map.size]
      assert_equal ["#<Enumerator: [3, 1, 2]:map!>", [3, 1, 2]], [a.map!.inspect, a.sort_by!.to_a]
      assert_equal [2, "#<Enumerator: {a: 1, b: 2}:reject!>", [1, 2], 2], [h.select.size, h.reject!.inspect, h.transform_values.to_a, h.transform_keys!.size]
      assert_equal [[3, 1, 2], {a: 1, b: 2}], [a, h]
    end

    # the stand-ins answer as Enumerator (decision 576)
    def test_blockless_forms_are_enumerators
      x = [1].keep_if #: untyped
      assert_equal [true, true, true, true], [[1].select.is_a?(Enumerator), [1].map.instance_of?(Enumerator), [1].keep_if.is_a?(Enumerable), x.instance_of?(Enumerator)]
      assert_equal ["Enumerator", "Enumerator", "Enumerator"], [[1].select.class.to_s, {a: 1}.select.class.to_s, x.class.to_s]
    end
  end

  class MoreFormsTest < Minitest::Test
    def test_to_h_and_uniq_blocks
      assert_equal({ 3 => 6, 1 => 2, 2 => 4 }, Bag.new(3, 1, 2).to_h { |x| [x, x * 2] })
      assert_equal [3, 2], Bag.new(3, 1, 2).uniq { |x| x % 2 }
      assert_equal({ 1 => 1, 2 => 4 }, (1..2).to_h { |x| [x, x * x] })
    end

    def test_find_ifnone_and_compact
      assert_equal 0, Bag.new(3, 1, 2).find(-> { 0 }) { |x| x > 5 }
      assert_equal 3, Bag.new(3, 1, 2).find(-> { 0 }) { |x| x > 2 }
      assert_equal 0, (1..4).find(-> { 0 }) { |x| x > 9 }
      assert_equal [3, 1], OptBag.new(3, nil, 1, nil).compact
    end

    def test_slice_by_pattern
      assert_equal [["a", "b"], ["x", "c"]], StrBag.new("a", "b", "x", "c").slice_before(/x/).to_a
      assert_equal [["a", "b"], ["x", "c"]], StrBag.new("a", "b", "x", "c").slice_after(/b/).to_a
    end

    def test_sum_with_string_or_array_init_and_block
      assert_equal "312", Bag.new(3, 1, 2).sum("") { |x| x.to_s }
      assert_equal [3, 1], Bag.new(3, 1).sum([]) { |x| [x] }
      assert_equal "123", (1..3).sum("") { |x| x.to_s }
      assert_equal "ab", %w[a b].sum("") { |x| x }
    end

    def test_chain
      assert_equal [3, 1, 7, 8], Bag.new(3, 1).chain([7], [8]).to_a
      assert_equal [1, 2, 3], (1..2).chain([3]).to_a
    end

    def test_zip_block
      out = [] #: Array[[Integer, Integer?]]
      Bag.new(3, 1).zip([4]) { |pr| out << pr }
      assert_equal [[3, 4], [1, nil]], out
    end

    def test_blockless_with_index
      assert_equal [2, 1, 3], Bag.new(3, 1, 2).sort_by.with_index { |_x, i| -i }
      assert_equal [2, 1, 3], [3, 1, 2].sort_by.each_with_index { |_x, i| -i }
      assert_equal 2, [3, 1, 2].max_by.with_index { |_x, i| i }
      assert_equal 3, [3, 1, 2].min_by.with_index(1) { |_x, i| i }
      assert_equal({ true => [3, 2], false => [1] }, [3, 1, 2].group_by.with_index(1) { |_x, i| i.odd? })
      assert_equal [[1, 3], [2, 4]], (1..4).partition.with_index { |_x, i| i.even? }
    end
  end

  # Blockless enumerator objects (decision 453, #155)
  class BlocklessEnumTest < Minitest::Test
    def test_blockless_by_methods
      a = [3, 1, 2]
      assert_equal Enumerator, a.min_by.class
      assert_equal Enumerator, a.group_by.class
      assert_equal 3, a.sort_by.size
      assert_equal Enumerator, Bag.new(1, 2).partition.class
    end

    def test_map_with_index_without_block
      assert_equal [[3, 1], [1, 2], [2, 3]], [3, 1, 2].map.with_index(1).to_a
      assert_equal "#<Enumerator: 1..3:map>", (1..3).map.inspect
      assert_equal [0, 2, 6], (1..3).map.with_index { |x, i| x * i }
    end

    def test_hash_select_with_index
      h = { "a" => 1, "b" => 2 }
      assert_equal({ "a" => 1 }, h.select.with_index { |(_k, _v), i| i == 0 })
      assert_equal({ "b" => 2 }, h.reject.with_index { |(_k, _v), i| i == 0 })
    end

    # Decision 556: a def's unannotated `&b` / `*a` forwarded to a core method.
    def enumerable_fwd_sort(t, &b) = t.sort(&b)
    def enumerable_fwd_map(t, &b) = t.map(&b)
    def enumerable_fwd_min(t, *a) = t.min(*a)

    def test_forward_block_and_splat
      assert_equal [1, 2, 3], enumerable_fwd_sort([3, 1, 2])
      assert_equal [3, 2, 1], enumerable_fwd_sort([3, 1, 2]) { |a, b| b <=> a }
      assert_equal [2, 4, 6], enumerable_fwd_map([1, 2, 3]) { _1 * 2 }
      assert_equal 1, enumerable_fwd_min([3, 1, 2])
      assert_equal [1, 2], enumerable_fwd_min([3, 1, 2], 2)
    end

    def test_splat_each_with_object
      b = [[]]
      assert_equal [1, 2], [1, 2].each_with_object(*b) { |v, o| o << v }
    end

    def test_splat_find_detect
      a = [-> { 9 }]
      assert_equal 9, [1, 2].find(*a) { |v| v > 5 }
      assert_equal 9, [1, 2].detect(*a) { |v| v > 5 }
      e = []
      assert_nil [1, 2].find(*e) { |v| v > 5 }
      assert_equal 2, [1, 2].detect(*e) { |v| v > 1 }
      u = [-> { :none }] #: Array[untyped]
      assert_equal :none, [1, 2].find(*u) { |v| v > 5 }
      l = -> { 7 } #: untyped
      assert_equal 7, [1, 2].find(l) { |v| v > 5 }
    end

    def test_cycle_value
      c = [2]
      out = []
      assert_nil([1, 2].cycle(*c) { |v| out << v })
      assert_equal [1, 2, 1, 2], out
    end

    def test_splat_upto_downto_step
      out = []
      d = [3]
      1.upto(*d) { |v| out << v }
      f = [1]
      3.downto(*f) { |v| out << v }
      g = [5, 2]
      1.step(*g) { |v| out << v }
      assert_equal [1, 2, 3, 3, 2, 1, 1, 3, 5], out
    end
  end

  class NilBlockPair
    include Enumerable #[Integer]

    #: () { (Integer) -> void } -> void
    def each
      yield 1
      yield 2
    end
  end

  class NilBlockTest < Minitest::Test
    #: () -> void
    def setup
      @seen = 0
    end

    #: (Integer) -> void
    def note(x)
      @seen += x
      nil
    end

    def test_nil_block_results
      n = 0
      assert_equal [1, 2], NilBlockPair.new.reject { |x| n += x; nil }
      assert_equal 3, n
      assert_equal [], NilBlockPair.new.select { |x| n += x; nil }
      assert_equal false, NilBlockPair.new.any? { |_x| nil }
      assert_equal [1, 2], NilBlockPair.new.reject { |_x| }
      assert_equal [1, 2], NilBlockPair.new.reject { |x| note(x) }
      assert_equal 3, @seen
      assert_equal [1, 2], [1, 2].reject { |_x| nil }
      assert_equal [1, 2], NilBlockPair.new.reject { |x| begin; note(x); rescue StandardError; nil; end }
      assert_equal [1], NilBlockPair.new.reject { |x| begin; x.even?; rescue StandardError; nil; end }
      assert_equal 6, @seen
    end

    def test_elseless_if_block_results
      m = 0
      assert_equal [1, 2], NilBlockPair.new.reject { |x| m += x if x > 5 }
      assert_equal 0, m
      assert_equal [2], NilBlockPair.new.select { |x| x if x > 1 }
      assert_equal [2], NilBlockPair.new.reject { |x| x unless x > 1 }
    end
  end

  class CycleEnumSizeTest < Minitest::Test
    def test_blockless_cycle_size
      a = [1, 2, 3, 4]
      assert_equal 8, a.cycle(2).size
      assert_equal 0, a.cycle(-1).size
      assert_equal 0, [].cycle.size
      assert_equal [1, 2, 3, 4, 1, 2, 3, 4], a.cycle(2).to_a
      assert_equal [1, 2, 3, 4, 1, 2], a.cycle.first(6)
      assert_equal 6, (1..3).cycle(2).size
    end
  end

  # Sorts are stable in rugaroo and unstable in MRI (decision 594), so only what both guarantee is checked.
  class SortPropertiesTest < Minitest::Test
    #: () -> Array[[Integer, Integer]]
    def pairs = (0...200).map { |i| [(i * 7) % 3, i] }

    def test_sort_by_sorted_same_elements
      xs = pairs
      got = xs.sort_by { |x| x[0] }
      assert_equal got.map(&:first), got.map(&:first).sort
      assert_equal xs.sort, got.sort
      bang = xs.dup
      bang.sort_by! { |x| x[0] }
      assert_equal xs.sort, bang.sort
      assert_equal got.map(&:first), bang.map(&:first)
    end

    def test_sort_block_sorted_same_elements
      xs = pairs
      got = xs.sort { |a, b| b.first <=> a.first }
      assert_equal got.map(&:first), got.map(&:first).sort.reverse
      assert_equal xs.sort, got.sort
    end

    def test_min_max_by_n_keys
      xs = pairs
      assert_equal [0] * 10, xs.min_by(10) { |x| x[0] }.map(&:first)
      assert_equal [2] * 10, xs.max_by(10) { |x| x[0] }.map(&:first)
      top = xs.max_by(10) { |x| x[0] }
      assert_equal 10, (top & xs).size
    end
  end
end

module EnumerableTests
  # What each block shape is given by a Hash, ENV, a Struct's pairs, a user's Enumerable of pairs and each_with_index (decision 58).
  class YieldShapeTest < Minitest::Test
    class Pairs
      include Enumerable #[[Symbol, Integer]]

      def each
        yield [:a, 1]
        yield [:b, 2]
        self
      end
    end

    Point = Struct.new(:x, :y)

    def pair_test(x) = x.is_a?(Array)
    def one_arg(*a) = a.size == 1

    def test_hash_predicates_yield_the_pair
      h = { a: 1, b: 2 }
      assert_equal [true, true, false, false, 2],
                   [h.any? { |x| x.is_a?(Array) }, h.all? { |x| x.size == 2 }, h.none? { |x| x.is_a?(Array) }, h.one? { |x| x.is_a?(Array) }, h.count { |x| x.is_a?(Array) }]
      assert_equal [true, true, false, 2], [h.any? { it.is_a?(Array) }, h.all? { _1.is_a?(Array) }, h.none? { _1.is_a?(Array) }, h.count { it.size == 2 }]
      assert_equal [true, false, false, 1], [h.any? { |_k, v| v == 2 }, h.all? { |_k, v| v == 2 }, h.none? { |_k, v| v == 2 }, h.count { _2 == 2 }]
      assert_equal [true, true, 2], [h.any? { |*a| a.size == 1 }, h.all? { |*a| a.size == 1 }, h.count { |*a| a == [[:a, 1]] || a == [[:b, 2]] }]
      assert_equal [false, 1], [h.any?(&:empty?), h.count { |k,| k == :a }]
    end

    def test_hash_filters_yield_key_and_value
      h = { a: 1, b: 2 }
      assert_equal [{ a: 1 }, { b: 2 }, { a: 1 }], [h.select { |x| x == :a }, h.reject { |x| x == :a }, h.filter { |k, v| k == :a && v == 1 }]
      assert_equal [[:a, 1], [[[:a, 1]], [[:b, 2]]], [[[:a, 1]], [[:b, 2]]]],
                   [h.find { |x| x.is_a?(Array) }, h.partition { |x| x.first == :a }, h.map { |*a| a }]
    end

    def test_block_arguments
      h = { a: 1, b: 2 }
      pair = ->(x) { x.is_a?(Array) }
      kv = ->(k, v) { k == :a && v == 1 }
      m = method(:pair_test)
      r = method(:one_arg)
      assert_equal [true, 2, true, true], [h.any?(&pair), h.count(&pair), h.all?(&m), h.all?(&r)]
      assert_equal [{ a: 1 }, { b: 2 }, [true, false]], [h.select(&kv), h.reject(&kv), h.map(&kv)]
      assert_equal [[true, true], [true, true], [:a, :b]], [h.map(&m), h.map(&r), h.map(&:first)]
    end

    def test_other_receivers
      s = Pairs.new
      assert_equal [true, 2, [[:a, 1], [:b, 2]], [1, 2]], [s.any? { |x| x.is_a?(Array) }, s.count { it.size == 2 }, s.map { |x| x }, s.map { |_, v| v }]
      assert_equal [[[:x, 5], [:y, 6]], [5, 6]], [Point.new(5, 6).each_pair.map { |x| x }, Point.new(5, 6).each_pair.map { |_n, v| v }]
      ENV["RUGAROO_SHAPE"] = "1"
      assert_equal [true, true, true, true],
                   [ENV.any? { |x| x == ["RUGAROO_SHAPE", "1"] }, ENV.any? { |k, v| k == "RUGAROO_SHAPE" && v == "1" },
                    ENV.map { |x| x == ["RUGAROO_SHAPE", "1"] }.any?, ENV.select { |x| x == "RUGAROO_SHAPE" } == { "RUGAROO_SHAPE" => "1" }]
      seen = [] # only this test's own entry: a failure prints its operands, and ENV holds secrets
      ENV.each { |x| seen << x if x == ["RUGAROO_SHAPE", "1"] }
      assert_equal [["RUGAROO_SHAPE", "1"]], seen
    ensure
      ENV.delete("RUGAROO_SHAPE")
    end

    # each_with_index yields two values: map and the predicates hand them on, the rest pack them.
    def test_each_with_index_yields_two_values
      xs = %w[a b]
      assert_equal [%w[a b], [["a", 0], ["b", 1]], [["a", 0], ["b", 1]], [0, 1]],
                   [xs.each_with_index.map { |x| x }, xs.each_with_index.map { |x, i| [x, i] }, xs.each_with_index.map { |*a| a }, xs.each_with_index.map { _2 }]
      assert_equal [true, 2, 1, %w[a b]],
                   [xs.each_with_index.all? { |x| x.is_a?(String) }, xs.each_with_index.count { it.is_a?(String) }, xs.each_with_index.find_index { |x| x == "b" }, xs.each.with_index(1).map { |x| x }]
      assert_equal [[["a", 0]], [["b", 1], ["a", 0]]], [xs.each_with_index.select { |x| x.last == 0 }, xs.each_with_index.sort_by { |x| -x.last }]
      assert_equal ["a", "b"], xs.each_with_index.map(&:center)
    end

    def test_each_on_a_blockless_iterator_answers_the_receiver
      xs = [1, 2, 3]
      got = []
      r = xs.each_slice(2).each { |s| got << s }
      assert_equal [[[1, 2], [3]], [1, 2, 3]], [got, r]
    end

    def test_filter_map_drops_false
      assert_equal [[1, 3], [2]], [[1, 2, 3].filter_map { |x| x.odd? && x }, { a: 1, b: 2 }.filter_map { |_k, v| v > 1 && v }]
      assert_equal [3], [1, 2, 3].filter_map.with_index { |x, i| i == 2 && x }
      assert_equal [2], [1, 2, 3].lazy.filter_map { |x| x.even? && x }.to_a
    end
  end

  # An empty each a subclass fills in (decision 149).
  class EmptyBag
    include Enumerable
    def each; end
  end

  class FilledBag < EmptyBag
    def each
      yield 2
      yield 1
    end
  end

  class EmptyEachTest < Minitest::Test
    def test_a_subclass_with_elements
      assert_equal [2, 1], FilledBag.new.to_a
      assert_equal [1, 2], FilledBag.new.sort
      assert_equal [3, 2], FilledBag.new.map { |x| x + 1 }
      assert_equal 2, FilledBag.new.first
      assert_empty EmptyBag.new.to_a
    end
  end

  class TallyIntoTest < Minitest::Test
    def tally_onto(counts) = [:a, :b, :a].tally(counts)

    def test_the_hash_given_and_the_elements_differ_in_type
      assert_equal({ 1 => 4, "a" => 1 }, [1, "a", 1].tally({ 1 => 2 }))
      counts = { "x" => 1 }
      [1, 2, 1].tally(counts)
      assert_equal({ "x" => 1, 1 => 2, 2 => 1 }, counts)
      assert_equal({ 1 => 2 }, [1, 1].tally({}))
      assert_equal({ a: 3, b: 1 }, tally_onto({ a: 1 }))
      assert_equal({ 1 => 3, 2 => 1 }, (1..2).tally({ 1 => 2 }))
    end
  end

  class KeptPairsTest < Minitest::Test
    # An iterator that yields two values gives a one-parameter block the first of them, inline or kept in a local.
    def test_first_value
      xs = %w[a b c]
      e = xs.each_with_index
      assert_equal %w[a b c], e.map { |x| x }
      assert_equal %w[a b c], e.map { it }
      assert_equal([%w[a b c], [0, 1, 2]], [e.map { _1 }, e.map { |_, i| i }])
      assert_equal %w[a b c], e.flat_map { |x| [x] }
      assert_equal [1, 1], [e.count { |x| x == "a" }, e.find_index { |x| x == "b" }]
      seen = [] #: Array[untyped]
      e.each { |x| seen << x }
      assert_equal %w[a b c], seen
    end

    def test_packed
      e = %w[a b].each_with_index
      assert_equal [["a", 0], ["b", 1]], e.to_a
      assert_equal([["a", 0], ["b", 1]], e.select { |x| x })
      assert_equal(["b", 1], e.find { |x| x == ["b", 1] })
      assert_equal([["b", 1], ["a", 0]], e.sort_by { |x| -x[1] })
      assert_equal([[["a", 0]], [["b", 1]]], e.partition { |x| x[1].zero? })
      assert_equal ["a", 0], e.next
      s = [1, 2, 3].each_slice(2)
      assert_equal([[1, 2], [3]], s.map { |x| x })
      c = [1, 2, 3].each_cons(2)
      assert_equal([[1, 2], [2, 3]], c.map { |x| x })
      h = { a: 1, b: 2 }.each_pair
      assert_equal([[:a, 1], [:b, 2]], h.map { |x| x })
      assert_equal([[:a, 1], [:b, 2]], h.with_index.map { |x| x })
    end

    def test_with_index
      w = "ab".each_char.with_index(1)
      assert_equal(%w[a b], w.map { |x| x })
      assert_equal([["a", 1], ["b", 2]], w.map { |x, i| [x, i] })
      m = [5, 6].map.with_index
      assert_equal([5, 6], m.map { |x| x })
    end

    # A block's own `e`, or a local that also holds something else, is left alone.
    def test_other_locals
      e = [1, 2].each_with_index
      assert_equal([[7, 8], 1, 2], [[7, 8]].map { |e| e } + e.map { |x| x })
      f = [[1, 2], [3, 4]].each
      assert_equal([[1, 2], [3, 4]], f.map { |x| x })
    end

    def test_with_object
      memo = [] #: Array[Integer]
      e = [1, 2].each_with_object(memo)
      assert_equal 2, e.size
      assert_equal([1, 2], e.map { |x| x })
      assert_equal([1, 2], e.each { |x, m| m << x })
      assert_equal [1, 2], memo
      assert_equal "#<Enumerator: [1]:each_with_object(0)>", [1].each_with_object(0).inspect
    end
  end
end

module EnumerableTests
  # each answers an Enumerator without a block and self with one.
  class EachSelfTest < Minitest::Test
    class Bag
      include Enumerable
      def initialize(*xs) = @xs = xs

      def each
        return to_enum(:each) unless block_given?

        @xs.each { |x| yield x }
        self
      end

      def each_times(n)
        if block_given?
          @xs.each { |x| yield x * n }
          self
        else
          to_enum(__method__, n)
        end
      end

      def size = @xs.size
    end

    class SubBag < Bag
      def tag = "sub"
    end

    def test_each_self
      b = Bag.new(3, 1, 2)
      seen = []
      r = b.each { |x| seen << x }
      assert_same b, r
      assert_equal [3, [3, 1, 2]], [r.size, seen]
      assert_equal [[1, 2, 3], [3, 1, 2], 3, [6, 2, 4]], [b.sort, b.each.to_a, b.each.next, b.map { |x| x * 2 }]
      assert_equal [[3, 0], [1, 1], [2, 2]], b.each.with_index.to_a
      assert_equal [6, 2, 4], b.each_times(2).to_a
      assert_equal "sub", SubBag.new(1).each { |x| seen << x }.tag
    end
  end

  # An each that yields several values: Enumerable's element is all of them, and `|x|` the first where MRI passes them on.
  class EachValuesTest < Minitest::Test
    class Pairs
      include Enumerable

      def each
        yield 1, "a"
        yield 3, "b"
      end

      def firsts = map { |x| x }
    end

    class Table
      include Enumerable
      def initialize(h) = @h = h

      def each
        return to_enum(:each) unless block_given?

        @h.each { |k, v| yield k, v }
        self
      end
    end

    def test_elements
      q = Pairs.new
      assert_equal [[1, "a"], [3, "b"]], q.to_a
      assert_equal [[1, "a"], [[3, "b"]], { 1 => "a", 3 => "b" }, 2], [q.first, q.select { |a, _| a > 1 }, q.to_h, q.count]
      assert_equal [[3, "b"], [1, "a"]], q.sort_by { |a, _| -a }
      assert_equal [["1a", "3b"], true], [q.map { |a, b| "#{a}#{b}" }, q.include?([3, "b"])]
      assert_equal [[[1, "a"], 0], [[3, "b"], 1]], q.each_with_index.to_a
      assert_equal %w[a b], q.each_with_object([]) { |(_, b), acc| acc << b }
      t = Table.new({ x: 1, y: 2 })
      assert_equal [[[:x, 1], [:y, 2]], [:y, 2], [[:x, 1], [:y, 2]]], [t.each.to_a, t.max_by { |_, v| v }, t.sort_by { |_, v| v }]
    end

    def test_one_parameter
      q = Pairs.new
      seen = []
      q.each { |x| seen << x }
      q.each { seen << it }
      assert_equal [1, 3, 1, 3], seen
      assert_equal [[1, 3], [2, 6], true, 1], [q.firsts, q.map { |x| x * 2 }, q.any? { |x| x == 3 }, q.count { |x| x == 3 }]
      all = []
      q.each { |*x| all << x }
      assert_equal [[1, "a"], [3, "b"]], all
      assert_equal [[3, "b"]], q.select { |x| x[0] == 3 }
    end
  end

  # An each-like call as a method's last value is its receiver, one that may be nil too.
  class EachValueTest < Minitest::Test
    class Bag
      include Enumerable #[Integer]

      #: (*Integer) -> void
      def initialize(*xs)
        @xs = xs
      end

      #: () { (Integer) -> void } -> void
      def each(&block) = @xs.each(&block)
    end

    #: () -> Range[Integer]?
    def maybe_range = (1..4)

    #: () -> Array[Integer]?
    def maybe_array = [1, 2]

    #: () -> Array[Integer]?
    def no_array = nil

    def stepped(r)
      r.step(3) { |x| x }
    end

    def walked(r)
      r.each { |x| x }
    end

    def safely(r)
      r&.each { |x| x }
    end

    def windows(r)
      r.each_cons(1) { |a, b| [a, b] }
    end

    def test_value
      assert_equal [1..4, [1, 2], [1, 2]], [stepped(maybe_range), walked(maybe_array), safely(maybe_array)]
      assert_nil safely(no_array)
      bag = Bag.new
      assert_same bag, windows(bag)
      assert_raises(NoMethodError) { walked(no_array) }
    end
  end

  class ZipPt
    attr_reader :x

    def initialize(x) = @x = x
  end

  # zip's U? is Go's *U in generic code and something else once U is an Integer, a Float or a class (decisions 360, 396).
  class ZipMixedTest < Minitest::Test
    def ints(r) = r.zip([0], [])
    def left(r) = r.zip([1], ["b"])
    def right(r) = r.zip(["b"], [1.5])
    def neither(r) = r.zip([:a], ["b"])
    def points(r) = r.zip([ZipPt.new(4)])
    def point_and_int(r) = r.zip([ZipPt.new(4)], [3])

    def test_last_value
      xs = [1, 2]
      assert_equal "[[1, 0, nil], [2, nil, nil]]", ints(xs).inspect
      assert_equal [[[1, 1, "b"], [2, nil, nil]], [[1, "b", 1.5], [2, nil, nil]]], [left(xs), right(xs)]
      assert_equal [[1, :a, "b"], [2, nil, nil]], neither(xs)
    end

    def test_class_elements
      xs = [1, 2]
      assert_equal [[1, 4], [2, nil]], (points(xs).map { |n, pt| [n, pt&.x] })
      assert_equal [[1, 4, 3], [2, nil, nil]], (point_and_int(xs).map { |n, pt, i| [n, pt&.x, i] })
      seen = []
      xs.zip([ZipPt.new(5)]) { |n, pt| seen << [n, pt&.x] }
      xs.zip([ZipPt.new(6)]).each { |n, pt| seen << [n, pt&.x] }
      assert_equal [[1, 5], [2, nil], [1, 6], [2, nil]], seen
    end
  end

  class ZipManyEach
    include Enumerable #[Integer]

    #: () { (Integer) -> void } -> void
    def each
      yield 1
      yield 2
    end
  end

  class ZipManyListsTest < Minitest::Test
    def test_zip
      c = ZipManyEach.new
      assert_equal [[1, 3, "a"], [2, nil, nil]], c.zip([3], ["a"])
      assert_equal [[1, 3, "a", nil], [2, nil, nil, nil]], c.zip([3], ["a"], [nil])
      assert_equal [[1], [2]], c.zip
      assert_equal [[[:a, 1], 1, 2, 3]], { a: 1 }.zip([1], [2], [3])
      assert_equal [[1, 3, 4], [2, nil, nil]], (1..2).zip([3], [4])
      seen = [] #: Array[untyped]
      c.zip([3], ["a"]) { |x, y, z| seen << [x, y, z] }
      assert_equal [[1, 3, "a"], [2, nil, nil]], seen
    end

    def test_lazy_zip_stays_lazy
      assert_equal Enumerator::Lazy, (1..3).lazy.zip([4], [5]).class
      assert_equal [[1, 4, 5], [2, nil, nil]], (1..Float::INFINITY).lazy.zip([4], [5]).first(2)
      assert_equal [[1, 4, "a", :x], [2, nil, nil, nil]], (1..Float::INFINITY).lazy.zip([4], ["a"], [:x]).first(2)
    end
  end
end

module EnumerableTests
  # A fold that starts from an Integer and is given Floats holds both (decision 652): the whole numbers stay whole.
  class MixedFoldTest < Minitest::Test
    def test_a_list_of_both
      assert_equal "3.5", [1.5, 2].reduce(0) { |a, b| a + b }.inspect
      assert_equal "3.5", [1.5, 2].inject { |a, b| a + b }.inspect
      assert_equal "3.5", [1.5, 2].reduce(:+).inspect
      assert_equal "6.0", [1.5, 2].reduce(2, :*).inspect
      xs = [1, 2.5, 3]
      assert_equal "-6.5", xs.reduce(0) { |a, b| a - b }.inspect
    end

    def test_the_first_steps_stay_whole
      seen = []
      [1, 2, 0.5].each_with_index { |_, _| nil }
      [1, 2, 0.5].reduce(0) do |a, b|
        seen << a.inspect
        a + b
      end
      assert_equal %w[0 1 3], seen
    end

    def test_an_empty_list_answers_the_start
      xs = [1.5]
      xs.clear
      assert_equal "0", xs.reduce(0) { |a, b| a + b }.inspect
      assert_nil(xs.reduce { |a, b| a + b })
    end

    def test_a_block_that_writes_its_accumulator
      total = [1.5, 2.5].reduce(0) do |a, b|
        a += b
        a
      end
      assert_equal "4.0", total.inspect
      whole = [1, 2].reduce(0) do |a, b|
        a += b
        a
      end
      assert_equal "3", whole.inspect
      big = [0.5, 1.5].inject(1) do |a, b|
        a *= b
        a
      end
      assert_equal "0.75", big.inspect
    end
  end

  # sum(nil): nil has no `+`, so only an empty list has an answer.
  class SumNilTest < Minitest::Test
    #: (Array[Integer] | Set[Integer]) -> untyped
    def either(x) = x.sum(nil)

    #: (Array[Integer] | Set[Integer]) -> untyped
    def either_block(x) = x.sum(nil) { |v| v * 2 }

    def test_empty
      assert_nil [].sum(nil)
      assert_nil(either([]))
      assert_nil(either(Set.new))
      assert_nil(either_block([]))
      assert_nil((1...1).sum(nil))
      assert_nil({}.sum(nil))
    end

    def test_not_empty
      err = assert_raises(NoMethodError) { either([1]) }
      assert_equal "undefined method '+' for nil", err.message
      assert_raises(NoMethodError) { either(Set[1]) }
      assert_raises(NoMethodError) { either_block([1]) }
      assert_raises(NoMethodError) { [1.5].sum(nil) }
      assert_raises(NoMethodError) { (1..3).sum(nil) { |v| v } }
      assert_raises(TypeError) { (1..3).sum(nil) }
    end

    def test_the_block_runs_once_before_it_raises
      seen = []
      assert_raises(NoMethodError) do
        [7, 8].sum(nil) do |v|
          seen << v
          v
        end
      end
      assert_equal [7], seen
    end
  end
end
