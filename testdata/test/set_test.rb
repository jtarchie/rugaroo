# rbs_inline: enabled

require "minitest/autorun"

# Set is core in Ruby 4; results are compared as arrays because Set's order is insertion order and MRI's set algebra fixes which side's order wins.
module SetTests
  class SetAlgebraTest < Minitest::Test
    def test_union_keeps_self_then_new_elements
      a = Set[1, 2, 3, 4]
      b = Set[4, 3, 9]
      assert_equal [1, 2, 3, 4, 9], (a | b).to_a
      assert_equal [4, 3, 9, 1, 2], (b | a).to_a
      assert_equal [1, 2, 3, 5], (Set[1, 2, 3] | [5, 1]).to_a
      assert_equal [1, 2, 3, 7], (Set[1, 2, 3] + Set[7]).to_a
      assert_equal [1, 2, 3, 0], Set[1, 2, 3].union([0]).to_a
    end

    # a Set argument at most as big as self sets the order; a bigger one leaves it to self; an Array is walked as given
    def test_intersection_follows_the_smaller_side
      a = Set[1, 2, 3, 4]
      b = Set[4, 3, 9]
      assert_equal [4, 3], (a & b).to_a
      assert_equal [4, 3], (b & a).to_a
      assert_equal [3, 2, 1], (Set[1, 2, 3] & Set[3, 2, 1]).to_a
      assert_equal [1, 2, 3], (Set[1, 2, 3] & Set[3, 2, 1, 0]).to_a
      assert_equal [3, 2, 1], (Set[1, 2, 3, 0] & Set[3, 2, 1]).to_a
      assert_equal [3, 1, 2], (Set[3, 1, 2] & Set[2, 3, 1, 7, 8]).to_a
      assert_equal [5, 2], (Set[1, 2, 3, 4, 5] & Set[5, 2]).to_a
      assert_equal [5, 2], (Set[5, 2] & Set[1, 2, 3, 4, 5]).to_a
      assert_equal [2, 1], (Set[1, 2] & [2, 1]).to_a
      assert_equal [3, 2, 1], (Set[1, 2, 3] & [3, 2, 1, 3, 3, 0]).to_a
      assert_equal [4, 3], (Set[1, 2, 3, 4] & [9, 4, 3, 3]).to_a
      assert_equal [3, 1], Set[1, 2, 3].intersection([3, 1]).to_a
    end

    def test_difference_keeps_self_order
      assert_equal [1, 2], (Set[1, 2, 3, 4] - Set[4, 3, 9]).to_a
      assert_equal [9], (Set[4, 3, 9] - Set[1, 2, 3, 4]).to_a
      assert_equal [1, 3], Set[1, 2, 3].difference([2]).to_a
    end

    # self-only elements in self's order, then the argument's own
    def test_symmetric_difference
      a = Set[1, 2, 3, 4]
      b = Set[4, 3, 9]
      assert_equal [1, 2, 9], (a ^ b).to_a
      assert_equal [9, 1, 2], (b ^ a).to_a
      assert_equal [2, 3, 9, 8], (Set[1, 2, 3, 4] ^ Set[4, 9, 8, 1]).to_a
      assert_equal [2, 3], (Set[1] ^ Set[2, 1, 3]).to_a
      assert_equal [2, 9], (Set[1, 2, 3] ^ [3, 9, 1]).to_a
      assert_equal [1, 9], (Set[1] ^ [9, 9]).to_a
      assert_equal [2, 3], (Set[1, 2] ^ [3, 1, 3]).to_a
    end

    def test_subset_superset_and_comparison
      assert_equal [true, false, true, false], [Set[1, 2] <= Set[1, 2, 3], Set[1, 2] < Set[1, 2], Set[1, 2, 3] >= Set[1], Set[1, 2, 3] > Set[1, 2, 3]]
      assert_equal [true, true, true, true], [Set[1, 2].subset?(Set[1, 2, 3]), Set[1, 2, 3].superset?(Set[1]), Set[1, 2].disjoint?([3]), Set[1, 2].intersect?([2])]
      assert_equal [true, true], [Set[1, 2, 3].intersect?(Set[5, 3]), Set[1, 2, 3].disjoint?([5])]
    end

    def test_equality_ignores_order
      assert_equal [true, true, true], [Set[1, 2] == Set[2, 1], Set[1, 2].eql?(Set[2, 1]), Set[1, 2].hash == Set[2, 1].hash]
    end
  end

  class SetIterationTest < Minitest::Test
    def test_each_map_and_to_a_follow_insertion_order
      s = Set[3, 1, 2]
      seen = [] #: Array[Integer]
      s.each { |x| seen << x }
      assert_equal [3, 1, 2], seen
      assert_equal [3, 1, 2], s.to_a
      assert_equal([6, 2, 4], s.map { |x| x * 2 })
      assert_equal [1, 2, 3], s.sort
      assert_equal [3, 1], [s.first, s.min]
      assert_equal [[3, 1], [2]], s.partition(&:odd?)
      assert_equal [[3, 1], [2]], [s.select(&:odd?).to_a, s.reject(&:odd?).to_a]
    end

    def test_add_delete_and_duplicates
      s = Set[3, 1, 2]
      s.add(1)
      s << 9
      assert_equal [3, 1, 2, 9], s.to_a
      assert_nil s.add?(9)
      assert_equal [3, 1, 2, 9, 10], s.add?(10)&.to_a
      s.delete(3)
      assert_nil s.delete?(77)
      assert_equal [1, 2, 9, 10], s.to_a
      assert_equal 4, s.length
      s.delete(1)
      s << 1
      assert_equal [2, 9, 10, 1], s.to_a
    end

    def test_merge_subtract_replace_and_filters
      s = Set[1, 2, 3]
      s.merge([5, 1])
      s.merge([7])
      assert_equal [1, 2, 3, 5, 7], s.to_a
      s.subtract([1, 5])
      assert_equal [2, 3, 7], s.to_a
      s.replace([9, 8])
      assert_equal [9, 8], s.to_a
      assert_equal [true, true], [s.clear.empty?, s.empty?]
      assert_equal [2], Set[1, 2, 3].delete_if(&:odd?).to_a
      assert_equal [1, 3], Set[1, 2, 3].keep_if(&:odd?).to_a
      assert_equal [[1, 3], nil], [Set[1, 2, 3].select!(&:odd?)&.to_a, Set[1, 3].select!(&:odd?)&.to_a]
      assert_equal [[1, 3], nil], [Set[1, 2, 3].reject!(&:even?)&.to_a, Set[1].reject!(&:even?)&.to_a]
    end

    def test_merge_takes_many_enumerables_and_returns_self
      s = Set[1]
      assert_same s, s.merge([2, 3], Set[3, 4], 5..6)
      assert_equal [1, 2, 3, 4, 5, 6], s.to_a
      assert_same s, s.merge
      assert_same s, s.merge(7..8)
      assert_equal [1, 2, 3, 4, 5, 6, 7, 8], s.to_a
    end

    def test_spaceship_orders_by_inclusion
      assert_equal 0, Set[1, 2] <=> Set[2, 1]
      assert_equal(-1, Set[1] <=> Set[1, 2])
      assert_equal 1, Set[1, 2] <=> Set[1]
      assert_nil Set[1, 2] <=> Set[2, 3]
      assert_nil Set[1] <=> [1]
      assert_nil Set[1] <=> 1
    end

    def test_inspect_classify_and_divide
      assert_equal ["Set[1, 2, 3]", "Set[]", "Set[1]"], [Set[1, 2, 3].inspect, Set[].inspect, Set[1].to_s]
      assert_equal([[true, [1, 3]], [false, [2]]], Set[1, 2, 3].classify(&:odd?).map { |k, v| [k, v.to_a] })
      assert_equal [[1, 3], [2]], Set[1, 2, 3].divide(&:odd?).map(&:to_a)
      assert_equal [[1, 2], [3]], Set[1, 2, 3].each_slice(2).to_a
    end
  end
end

def set_raised
  yield
  "nothing raised"
rescue StandardError => e
  "#{e.class}: #{e.message}"
end

def set_any(x) = [x, "", nil].first

module SetTests
  # Decision 221: a frozen Set refuses each change, also one that would change nothing.
  class FrozenSetTest < Minitest::Test
    FROZEN = "FrozenError: can't modify frozen Set: Set[1, 2]"

    def test_every_mutator_raises
      s = Set[1, 2].freeze
      got = [
        set_raised { s << 3 }, set_raised { s.add(1) }, set_raised { s.add?(1) }, set_raised { s.delete(9) }, set_raised { s.delete?(9) },
        set_raised { s.clear }, set_raised { s.merge([]) }, set_raised { s.merge([3]) }, set_raised { s.subtract([]) },
        set_raised { s.replace([1]) }, set_raised { s.map! { |x| x } }, set_raised { s.select! { true } }, set_raised { s.reject! { false } },
        set_raised { s.delete_if { false } }, set_raised { s.keep_if { true } }, set_raised { s.compare_by_identity }
      ]
      assert_equal [FROZEN], got.uniq
      assert_equal [1, 2], s.to_a
    end

    def test_an_untyped_set
      s = set_any(Set[1, 2])
      s.freeze
      got = [set_raised { s << 3 }, set_raised { s.delete(1) }, set_raised { s.clear }, set_raised { s.merge([3]) }]
      assert_equal [FROZEN], got.uniq
      assert s.frozen?
    end

    def test_copies
      s = Set[1, 2].freeze
      assert_equal [true, false, true, false], [s.frozen?, s.dup.frozen?, s.clone.frozen?, s.clone(freeze: false).frozen?]
      assert_equal FROZEN, set_raised { s.clone << 3 }
      assert_equal [1, 2, 3], (s.dup << 3).to_a
      t = Set[1]
      u = t.clone
      u << 2
      assert_equal [[1], [1, 2]], [t.to_a, u.to_a]
      refute s.map { |x| x }.to_set.frozen?
      refute (s | [3]).frozen?
    end

    def test_the_receiver
      s = Set[1].freeze
      e = assert_raises(FrozenError) { s << 2 }
      assert_same s, e.receiver
    end
  end

  class ChangeDuringEachTest < Minitest::Test
    def test_what_mri_refuses
      s = Set[1, 2]
      assert_equal "RuntimeError", set_raised { s.each { s << 9 } }[/\A\w+/]
      assert_equal "RuntimeError: cannot add to set during iteration", set_raised { s.each { s.merge([1]) } }
      assert_equal "RuntimeError: cannot replace set during iteration", set_raised { s.each { s.replace([1]) } }
      assert_equal "RuntimeError: compare_by_identity during iteration", set_raised { s.each { s.compare_by_identity } }
      assert_equal "RuntimeError", set_raised { s.select! { |x| s << (x + 10); true } }[/\A\w+/]
      assert_equal [1, 2], s.to_a
    end

    def test_deleting_and_adding_what_is_there
      s = Set[1, 2, 3]
      s.each { |x| s << x }
      s.each { |x| s.delete(x) if x.odd? }
      assert_equal [2], s.to_a
    end
  end

  class ResetTest < Minitest::Test
    def test_a_changed_element
      a = [1]
      s = Set[a]
      a << 2
      assert_same s, s.reset
      assert_includes s, [1, 2]
      assert_equal "RuntimeError: reset during iteration", set_raised { s.each { s.reset } }
      assert_raises(FrozenError) { s.freeze.reset }
    end

    def test_flatten
      inner = Set.new #: Set[untyped]
      inner << Set[2] << 3
      s = Set.new #: Set[untyped]
      s << Set[1] << inner << 4
      assert_same s, s.flatten!
      assert_equal [1, 2, 3, 4], s.to_a
      assert_nil s.flatten!
      assert_nil Set[1].flatten!
    end
  end

  class SetLiteralTest < Minitest::Test
    def test_mixed_members_keep_their_class
      assert_equal "Set[1.5, 2]", Set[1.5, 2].inspect
      assert_equal "Set[nil, 0]", Set[nil, 0].inspect
      assert_equal "Set[1, \"a\"]", Set[1, "a"].inspect
      assert Set[1].freeze.clone.frozen?
    end
  end

  class SetAgainstArrayTest < Minitest::Test
    class Card
      include Comparable
      attr_reader :n #: Integer

      #: (Integer) -> void
      def initialize(n)
        @n = n
      end

      def <=>(other) = other.is_a?(Card) ? n <=> other.n : nil
    end

    # A Set asks eql? and hash of an Array's elements too, never ==.
    def test_an_equal_object_is_another_member
      s = Set[Card.new(0)]
      o = [Card.new(0)]
      assert_equal [1, 1, 0, 2], [s.difference(o).size, (s - o).size, (s & o).size, (s ^ o).size]
      assert_equal [false, true], [s.intersect?(o), s.disjoint?(o)]
      assert_equal [[1], [], true], [(Set[1, 2] - [2, 3]).to_a, (Set["a"] - ["a"]).to_a, Set[1].intersect?([1])]
    end

    #: () -> Set[untyped]
    def loose = Set[[:a, -1]]

    #: () -> Hash[untyped, untyped]
    def loose_hash = { [:a, -1] => 1 }

    # A pair a typed literal holds as a Go tuple is an Array once the Set or Hash is untyped.
    def test_a_pair_is_found_again
      s = loose
      s.merge([[:a, -1]])
      assert_equal [1, true, 1], [s.size, s.include?([:a, -1]), loose_hash[[:a, -1]]]
    end

    def test_a_set_of_nil
      s = Set[nil]
      assert_equal [[nil], [nil, 0]], [(s - Set[0]).to_a, (s | Set[0]).to_a]
      refute s.subset?(Set[0])
    end
  end

  # an Array of two is a Go struct where its type is known, and an Array where it is untyped: one key either way
  class PairKeyTest < Minitest::Test
    #: () -> (Set[Array[untyped]] | Array[Integer])
    def pair_union = Set[[:a, 10], [:d, 5]]

    #: () -> Set[Array[untyped]]
    def pair_set = Set[[:a, 10], [:d, 5]]

    #: () -> Hash[Array[untyped], Integer]
    def pair_hash = { [:a, 10] => 1 }

    def test_a_set_of_pairs_is_equal
      same = Set[[:a, 10], [:d, 5]]
      assert_equal [true, true, false], [pair_union == same, same == pair_union, pair_union != same]
      assert_equal [true, true, true], [pair_set == same, same == pair_set, pair_set.eql?(same)]
      assert_equal [true, 1], [pair_set.hash == same.hash, { pair_set => 1 }[same]]
      assert_equal 1, [pair_set, same].uniq.size
    end

    def test_a_hash_keyed_by_pairs_is_equal
      same = { [:a, 10] => 1 }
      assert_equal [true, true, true], [pair_hash == same, same == pair_hash, pair_hash.eql?(same)]
      assert_equal 3, { [[1], 2] => 3 }[[[1], 2]]
    end
  end

  # A block of arity 2 is asked about pairs, in both orders.
  class DividePairsTest < Minitest::Test
    def test_two_parameters
      s = Set[1, 5, 2, 6]
      asked = [] #: Array[[Integer, Integer]]
      got = s.divide do |a, b|
        asked << [a, b]
        (a - b).abs == 1
      end
      assert_equal "Set[Set[1, 2], Set[5, 6]]", got.inspect
      assert_equal [[1, 5], [1, 2], [2, 1], [1, 6], [5, 2], [5, 6], [6, 5], [2, 6]], asked
      assert_equal "Set[Set[1], Set[5], Set[2], Set[6]]", s.divide { |a, b| a < b }.inspect
      assert_equal "Set[Set[1, 2], Set[5, 6]]", s.divide { _1 == _2 - 1 || _2 == _1 - 1 }.inspect
      assert_equal "Set[Set[1, 2, 3, 4]]", Set[1, 2, 3, 4].divide { |a, b| (a - b).abs == 1 }.inspect
      assert_equal "Set[Set[1, 5], Set[2, 6]]", s.divide { |a| a.odd? }.inspect
    end

    def test_mixed_elements
      assert_equal "Set[Set[[1], :a]]", Set[[1], :a].divide { |a, b| [a, b] }.inspect
      assert_equal "Set[Set[[1, 2], [2, 3]], Set[[5, 6]]]", Set[[1, 2], [2, 3], [5, 6]].divide { |a, b| a[1] == b[0] || a[0] == b[1] }.inspect
    end
  end

  # The operators given a container of another element type compare with eql? (decision 646).
  class SetOtherElementsTest < Minitest::Test
    #: (untyped) -> untyped
    def u(x) = x

    def test_typed_argument
      s = Set[1, 2]
      assert_equal "[Set[1], Set[2], Set[2], Set[1, 2]]", [s - [0, :a, 2, nil], s & [0, :a, 2], s & Set[2, true], s - Set["a"]].inspect
      assert_equal [true, false, true], [s.subset?(Set[1, 2, true]), s.proper_subset?(Set[0, true]), s.disjoint?(["a", 1.0])]
      assert_equal [false, true], [s.superset?(Set[1, "a"]), s < Set[1, 2, "a"]]
      assert_equal "Set[1, 2]", (s - []).inspect
      assert_equal "Set[2]", s.dup.subtract(["a", 1]).inspect
    end

    def test_untyped_argument
      s = Set[1, 2, 3]
      assert_equal "Set[1, 3]", (s - u(Set["a", 2])).inspect
      assert_equal "Set[3]", (s & u([2.0, 3])).inspect
      assert_equal [false, true, false], [s.subset?(u(Set["a", 2])), s.superset?(u(Set[2])), s.superset?(u(Set[2.0]))]
      assert_equal "Set[1, 2, 3, 4]", s.dup.merge(u([4])).inspect
      assert_equal [false, true], [s == u(Set["a"]), s != u(Set[1.0, 2, 3])]
    end

    def test_what_is_no_container
      s = Set[1, 2, 3]
      assert_raises(ArgumentError) { s - u(1) }
      assert_raises(ArgumentError) { s.subset?(u([1])) }
    end
  end

  class FloatSet
    def initialize = @s = Set[1.5]
    def go = @s.add(1)
  end

  # An Integer stored among Floats stays an Integer (decision 650).
  class SetIntegerAmongFloatsTest < Minitest::Test
    def add_one(s) = s.add(1)

    def test_locals
      a = Set[1.5]
      a.add(3)
      a << 4
      a.add(-1)
      i = 5
      a.add(i)
      assert_equal "Set[1.5, 3, 4, -1, 5]", a.inspect
      b = Set.new([1.5])
      b.replace([0])
      assert_equal "Set[0]", b.inspect
      c = Set[1.5]
      c.merge([1])
      assert_equal "Set[1.5, 1]", c.inspect
      d = Set[1.5]
      assert_equal "[Set[1.5, 1], Set[1.5, 1]]", [d.add?(1), d].inspect
      e = Set[1.5]
      e.map! { 1 }
      assert_equal "Set[1]", e.inspect
    end

    def test_algebra
      s = Set[1.5]
      assert_equal "[Set[1.5, 6], Set[1.5, 1], Set[1.5, 2], Set[1.5], Set[]]", [s | [6], s + [1], s ^ [2], s - [1], s & [1]].inspect
      assert_equal "Set[1.5]", s.inspect
    end

    def test_ivar_and_parameter
      assert_equal "Set[1.5, 1]", FloatSet.new.go.inspect
      assert_equal "Set[1.5, 1]", add_one(Set[1.5]).inspect
    end

    # 1 and 1.0 are two members
    def test_lookups
      s = Set[1.0]
      i = 1
      assert_equal [false, false, false, false], [s.include?(1), s.member?(i), s === 1, s == Set[1]]
      assert_equal "[nil, Set[1.0]]", [s.delete?(1), s.delete(1)].inspect
      assert_equal true, s.include?(1.0)
    end
  end

  class Word < String; end

  # A String subclass's object is eql? to a String of the same text (decision 646).
  class SetWordTest < Minitest::Test
    #: (untyped) -> untyped
    def words(x) = x

    #: (untyped) -> untyped
    def strings(x) = x

    def test_word_and_string
      r = Set[Word.new("ab")]
      assert_equal "[Set[], Set[], Set[]]", [r.difference(Set["ab"]), r - Set["ab"], Set["ab"] - r].inspect
      assert_equal [1, true, false], [(r & Set["ab"]).size, r.intersect?(Set["ab"]), r.disjoint?(Set["ab"])]
      assert_equal [true, true, false], [r.include?("ab"), r == Set["ab"], r.include?("b")]
      assert_equal [true, true, true], [r.subset?(Set["ab"]), Set["ab"].superset?(r), Set["ab"].include?(Word.new("ab"))]
      assert_equal "[Set[], Set[]]", [words(r) - Set["ab"], strings(Set["ab"]) - r].inspect
      q = r.dup
      q.delete("ab")
      assert_empty q
      assert_empty r.dup.subtract(["ab"])
    end

    def test_hash_key
      h = { Word.new("k") => 1 }
      assert_equal [1, true, nil], [h["k"], h.key?("k"), h["j"]]
      assert_equal 2, { "k" => 2 }[Word.new("k")]
      h.delete("k")
      assert_empty h
    end
  end
end
