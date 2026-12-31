# frozen_string_literal: true

require "minitest/autorun"

# compare_by_identity, whose keys match by object: its own file, as a program that calls it gets another Hash#dup,
# select, ... (decision 444)
module IdentityTests
  class IdentitySendTest < Minitest::Test
    def test_a_sent_name_compares_by_identity
      h = {}
      h.send(:compare_by_identity)
      a = Object.new
      h[a] = 1
      assert_equal 1, h[a]
      apart = begin # two equal Strings are two keys, or are refused
        h[[+"k", 1][0]] = 2
        h[[+"k", 1][0]] = 3
        h.size == 3
      rescue NotImplementedError
        true
      end
      assert_equal true, apart
    end
  end

  class Node; end

  class Name < String; end

  class Seen
    def initialize
      @seen = {}.compare_by_identity
    end

    def add(x)
      return false if @seen.key?(x)

      @seen[x] = true
    end

    def size = @seen.size
  end

  class IdentityTest < Minitest::Test
    def test_equal_arrays_are_two_keys
      a = [1]
      b = [1]
      h = {}.compare_by_identity
      h[a] = 1
      h[b] = 2
      h[a] = 3
      assert_equal [3, 2, nil, 2], [h[a], h[b], h[[1]], h.size]
      assert h.key?(b)
      refute h.key?([1])
      assert_equal 2, h.delete(b)
      assert_equal 1, h.size
    end

    def test_immediates_match_by_value
      h = {}.compare_by_identity
      node = Node.new
      [1.5, 0.0, :a, nil, true, 7, Node, node].each do |k|
        h[k] = 1
        h[k] = 2
      end
      assert_equal 8, h.size
      assert_equal [2, 2, 2, nil], [h[1.5], h[node], h[7], h[Node.new]]
    end

    def test_more_keys_than_a_small_hash
      keys = (0...40).map { |i| [i % 2] }
      h = {}.compare_by_identity
      keys.each_with_index { |k, i| h[k] = i }
      assert_equal 40, h.size
      assert_equal (0...40).to_a, keys.map { |k| h[k] }
    end

    def test_copies_compare_as_the_original
      a = [1]
      b = [1]
      h = {}.compare_by_identity
      h[a] = 1
      copies = [h.dup, h.clone, h.compact, h.to_h, h.merge({ b => 1 }), h.select { true }, h.filter { true }, h.reject { false },
                h.slice(a), h.except(b), h.transform_values { |v| v }]
      assert(copies.all?(&:compare_by_identity?))
      assert_equal [1, 1, 1, 1, 2, 1, 1, 1, 1, 1, 1], copies.map(&:size)
      refute h.dup.key?(b)
      assert h.dup.key?(a)
      refute h.invert.compare_by_identity?
      refute h.transform_keys { |k| k }.compare_by_identity?
    end

    def test_a_filled_hash
      a = [1]
      h = { a => 1 }
      h.compare_by_identity
      assert_nil h[[1]]
      assert_equal 1, h[a]
    end

    def test_set
      a = [1]
      b = [1]
      s = Set.new.compare_by_identity
      s << a << b << a
      assert_equal 2, s.size
      refute_includes s, [1]
      assert_includes s, b
      assert_equal [1, 2, 1], [(s - [b]).size, (s | [b]).size, (s & [a]).size]
      assert([s.dup, s | [b], s & [a], s - [b]].all?(&:compare_by_identity?))
    end

    def test_a_frozen_one_already_by_identity_may_ask
      h = { a: 1 }.compare_by_identity.freeze
      s = Set[:a].compare_by_identity.freeze
      assert_same h, h.compare_by_identity
      assert_same s, s.compare_by_identity
    end

    def test_groups_keep_it_and_except_drops_the_default
      s = Set[:a, :b].compare_by_identity
      assert_equal [true, true], s.classify { |x| x == :a }.values.map(&:compare_by_identity?)
      assert_equal [true, true], s.divide { |x| x == :a }.map(&:compare_by_identity?)
      h = Hash.new(1) #: Hash[Symbol, Integer]
      h.compare_by_identity
      h[:a] = 2
      assert_nil h.except(:a).default
      assert_predicate h.except(:a), :compare_by_identity?
    end

    def test_the_smaller_side_orders_an_intersection
      assert_equal [4, 3], (Set[1, 2, 3, 4] & Set[4, 3, 9]).to_a
      assert_equal [4, 3], (Set[4, 3, 9] & Set[1, 2, 3, 4]).to_a
      i = Set[3, 1].compare_by_identity
      assert_equal [3, 1], (i & Set[1, 2, 3].compare_by_identity).to_a
    end

    def test_seen
      s = Seen.new
      a = [1]
      assert_equal [true, false, true], [s.add(a), s.add(a), s.add([1])]
      assert_equal 2, s.size
    end

    def test_string_subclass_has_an_identity
      a = Name.new("a")
      h = {}.compare_by_identity
      h[a] = 1
      h[Name.new("a")] = 2
      assert_equal [2, 1], [h.size, h[a]]
    end
  end
end
