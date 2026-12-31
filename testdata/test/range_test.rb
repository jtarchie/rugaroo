# rbs_inline: enabled

require "minitest/autorun"

module RangeTests
  # include?/member? iterate a String range; cover? and === compare.
  class RangeIncludeTest < Minitest::Test
    def test_string_include_iterates
      az = "a".."z"
      assert_equal [false, true, false, true], [az.include?("bb"), az.cover?("bb"), az.member?("bb"), az === "bb"]
      assert_equal [true, true, true], [az.include?("a"), az.include?("m"), az.include?("z")]
    end

    def test_string_include_multi_char_and_exclusive
      assert_equal [true, false, false], [("a".."zz").include?("bb"), ("aa".."zz").include?("c"), ("a"..."c").include?("c")]
      assert_equal [true, false, true], [("1".."10").include?("5"), ("1".."10").cover?("5"), ("1".."10").include?("10")]
      assert_equal [true, false], [("a".."e").include?("d"), ("a".."e").include?("ab")]
    end

    # cover?(range): all of it inside; an exclusive argument's last Integer stands for its end
    def test_cover_range
      assert_equal [true, false, true, false, true], [(1..10).cover?(2..5), (1..10).cover?(0..5), (1..10).cover?(2...11), (1...10).cover?(2..10), (1..9).cover?(1...10)]
      assert_equal [true, false, true, false, false], [(1..).cover?(3..), (1..10).cover?(3..), (..10).cover?(..3), (1..10).cover?(..3), (1..10).cover?(5..3)]
      assert_equal [false, true, false], [(1.0..2.0).cover?(1.0...2.5), ("a".."z").cover?("b".."d"), (1..5).cover?(3...3)]
    end

    # bsearch's find-any mode: a number from the block says which way to look, 0 is the answer
    def test_bsearch_find_any
      a = [0, 4, 7, 10, 12]
      assert_equal [4, 7, 4, 2, nil], [a.bsearch { |x| x >= 4 }, a.bsearch { |x| 1 - x / 4 }, a.bsearch { |x| 4 <=> x }, a.bsearch_index { |x| 7 <=> x }, a.bsearch { |x| x > 100 }]
      assert_equal [4, 3.5, 1000, -3, nil, 2.5], [(0..4).bsearch { |x| 1 - x / 4 }, (0.0..10.0).bsearch { |x| 3.5 <=> x }, (0..).bsearch { |x| 1000 <=> x }, (-10..10).bsearch { |x| -3 <=> x }, (0..4).bsearch { |x| 2.5 <=> x }, (0.0..4.0).bsearch { |x| Rational(5, 2) <=> x }]
      e = assert_raises(TypeError) { [1, 2].bsearch { |_x| "x" } }
      assert_equal "wrong argument type String (must be numeric, true, false or nil)", e.message
    end

    def test_string_include_endless_raises
      r = ("a"..) #: Range[String]
      cls = begin
        r.include?("b")
        nil
      rescue TypeError
        TypeError
      end
      assert_equal TypeError, cls
      assert_equal true, r.cover?("zzz")
    end

    def test_numeric_include_is_cover
      assert_equal [true, true, false], [(1.0..2.0).include?(1.5), (1..10).include?(5), (1.0..2.0).member?(2.5)]
      assert_equal [true, false], [(1..).include?(5), (1...3).member?(3)]
    end
  end

  class RangeEqTest < Minitest::Test
    def test_eq_compares_ends_with_eq
      one = 1..2
      flt = 1.0..2.0
      assert_equal [true, false, true, false], [one == flt, one.eql?(flt), one.eql?(1..2), one == (1...2)]
    end
  end

  # #102: Float steps, Float bsearch, beginless first, include? over succ
  class RangeFloatStepTest < Minitest::Test
    def test_step_floats
      a = [] #: Array[Float]
      (-5.0..5.0).step(2) { |x| a << x }
      (-1.0...1.0).step(0.5) { |x| a << x }
      (-2..2).step(1.5) { |x| a << x }
      (1.0...55.6).step(18.2) { |x| a << x }
      (-2.0..2.0).step { |x| a << x }
      assert_equal [-5.0, -3.0, -1.0, 1.0, 3.0, 5.0, -1.0, -0.5, 0.0, 0.5, -2.0, -0.5, 1.0, 1.0, 19.2, 37.4, 55.599999999999994, -2.0, -1.0, 0.0, 1.0, 2.0], a
      assert_equal [4, [1.0, 1.5, 2.0], [1.0, 1.5, 2.0]], [(1.0...55.6).step(18.2).size, (1.0..2.0).step(0.5).to_a, (1..2).step(0.5).to_a]
    end

    def test_step_negative_integer
      a = [] #: Array[Integer]
      (1..-1).step(-1) { |x| a << x }
      (-1..1).step(-1) { |x| a << x }
      assert_equal [1, 0, -1], a
    end

    def test_bsearch_floats
      assert_equal [3.5, nil, -1000.5, 3], [(0.0..10.0).bsearch { |x| x >= 3.5 }, (0.0..10.0).bsearch { |x| x >= 11 }, (-Float::INFINITY..0.0).bsearch { |x| x >= -1000.5 }, (..10).bsearch { |x| x >= 3 }]
    end

    def test_first_beginless
      assert_equal RangeError, (begin; (..1).first; rescue RangeError => e; e.class; end)
    end
  end

  class RangeSuccItem
    include Comparable

    attr_reader :n #: Integer

    #: (Integer) -> void
    def initialize(n)
      @n = n
    end

    #: (RangeSuccItem) -> Integer
    def <=>(other) = n <=> other.n

    #: () -> RangeSuccItem
    def succ = RangeSuccItem.new(n * 10)
  end

  class RangeIncludeSuccTest < Minitest::Test
    def test_include_iterates_succ
      r = RangeSuccItem.new(1)..RangeSuccItem.new(99)
      assert_equal [true, true, false, false], [r.include?(RangeSuccItem.new(1)), r.include?(RangeSuccItem.new(10)), r.include?(RangeSuccItem.new(2)), r.include?(RangeSuccItem.new(99))]
      assert_equal TypeError, (begin; (RangeSuccItem.new(0)..).include?(RangeSuccItem.new(5)); rescue TypeError => e; e.class; end)
    end
  end
end

module RangeTests
  class RangeLastNTest < Minitest::Test
    def test_last_n
      assert_equal [[], [1], [], [4, 5], [0, 1, 2, 3, 4], %w[d e]], [(0..2).last(0), (1..1).last(1), (0...0).last(2), (0..5).last(2), (0...5).last(10), ("a".."e").last(2)]
      assert_equal ArgumentError, (begin; (0..2).last(-1); rescue ArgumentError => e; e.class; end)
      assert_equal RangeError, (begin; (0..).last(1); rescue RangeError => e; e.class; end)
    end
  end
end

module RangeTests
  class RangeMinmaxTest < Minitest::Test
    def test_minmax_from_the_ends
      assert_equal [1, 3], (1..3).minmax
      assert_equal [1, 2], (1...3).minmax
      assert_equal [1, Float::INFINITY], (1..Float::INFINITY).minmax
      assert_equal [nil, nil], (3..1).minmax
    end

    def test_mod_with_block
      a = []
      r = (1..7)
      v = r.%(3) { |i| a << i }
      assert_equal [1, 4, 7], a
      assert_equal (1..7), v
      s = []
      ("a".."e").%(2) { |c| s << c }
      assert_equal %w[a c e], s
    end

    def test_step_block_value
      a = []
      assert_equal (1..7), (1..7).step(3) { |i| a << i }
      assert_equal 1, 1.step(7, 3) { |i| a << i }
      assert_equal [1, 4, 7, 1, 4, 7], a
    end
  end
end

module RangeTests
  # a literal nil end is no end (`1..nil` is `1..`); Comparable#clamp takes a Range, either end open
  class RangeNilEndClampTest < Minitest::Test
    def test_nil_ends
      assert_equal [[2, 3], "hel", "ello"], [[1, 2, 3][1..nil], "hello"[nil..2], "hello".byteslice(1..nil)]
    end

    def test_clamp_range
      assert_equal [5, 5, 5, 3, 1, 1, "c", 2.0], [5.clamp(nil..nil), 5.clamp(1..nil), 5.clamp(nil...nil), 5.clamp(1..3), 0.clamp(1..3), 2.clamp(..1), "b".clamp("c".."d"), 1.5.clamp(2.0..)]
      e = assert_raises(ArgumentError) { 5.clamp(1...3) }
      assert_equal "cannot clamp with an exclusive range", e.message
      e = assert_raises(ArgumentError) { 5.clamp(3..1) }
      assert_equal "min argument must be less than or equal to max argument", e.message
    end
  end

  # A Range only the run knows (decision 302).
  class UntypedRangeTest < Minitest::Test
    # Numbered in order.
    class Step
      include Comparable
      attr_reader :n

      def initialize(n)
        @n = n
      end

      def <=>(other) = n <=> other.n
      def succ = Step.new(n + 1)
      def inspect = "<#{n}>"
    end

    # The block's value, untyped to the compiler with no annotation.
    def held
      Thread.current[:range] = yield
      Thread.current[:range]
    end

    def ask(x, name, *args, &blk) = x.public_send(name, *args, &blk)

    def answers(x, names, *args)
      names.map do |m|
        x.public_send(m, *args)
      rescue StandardError => e
        "#{e.class}: #{e.message}"
      end
    end

    def test_whole_answers
      whole = %i[to_a entries first last min max minmax count sort uniq]
      assert_equal [[1, 2, 3], [1, 2, 3], 1, 3, 1, 3, [1, 3], 3, [1, 2, 3], [1, 2, 3]], answers(held { 1..3 }, whole)
      assert_equal [["a", "b"], ["a", "b"], "a", "b", "a", "b", ["a", "b"], 2, ["a", "b"], ["a", "b"]], answers(held { "a".."b" }, whole)
      no = "TypeError: can't iterate from Float"
      assert_equal [no, no, 1.0, 2.5, 1.0, 2.5, [1.0, 2.5], no, no, no], answers(held { 1.0..2.5 }, whole)
      assert_equal "[[<1>, <2>], [<1>, <2>], <1>, <2>, <1>, <2>, [<1>, <2>], 2, [<1>, <2>], [<1>, <2>]]", answers(held { Step.new(1)..Step.new(2) }, whole).inspect
      assert_equal [6, 5050, 0], [held { 1..3 }.sum, held { 1..100 }.sum, held { 3..1 }.sum]
    end

    def test_endless_ranges_stop
      x = held { (1..) }
      assert_equal [[1, 2], [1, 2]], answers(x, %i[first take], 2)
      assert_equal [[1, 2], [3, 4]], x.each_slice(2).first(2)
      assert_equal 5, ask(x, :find) { |v| v > 4 }
      assert_equal ["RangeError: cannot convert endless range to an array", "RangeError: cannot get the last element of endless range"], answers(x, %i[to_a last])
    end

    # A nil bound only the run knows is no bound (decision 496).
    def test_a_nil_bound_only_the_run_knows
      a = held { 1 }
      n = held { nil }
      b = held { 3 }
      s = held { "héllo;x" }
      assert_equal ["éllo;x", "éllo;x", "hé"], [s.byteslice(a...n), s[a..n], s.byteslice(n..2)]
      assert_equal [2, 3], held { [1, 2, 3] }[a..n]
      assert_equal [true, true, false, true, nil], [(a..n).cover?(5), (a..n) === 5, (n..a).include?(2), (n..n).cover?(b), (a..n).end]
      assert_equal ["1..", "..1", [1, 2], [1, 3]], [(a..n).inspect, (n..a).inspect, (a..n).first(2), (a..n).step(2).first(2)]
      assert_equal [true, true, true, true], [(a..n) == (1..), (1..) == (a..n), (a..n).eql?(1..), (a..n).hash == (1..).hash]
      assert_equal [true, true, 1, 1], [(a..b).eql?(1..3), (1..3).eql?(a..b), [1..3, a..b].uniq.size, { (1..3) => 1 }[held { a..b }]]
    end

    # cover? of a Range whose class only the run knows (decision 610).
    def test_cover_of_a_range_only_the_run_knows
      ints = held { 1..5 }
      floats = held { 1.0..5.0 }
      assert_equal [true, true, true, false], [ints.cover?(2.0..3.0), floats.cover?(2..3), floats.cover?(ints), ints.cover?(2.0..5.5)]
      assert_equal [true, true, false], [held { (1..) }.cover?(2..3.5), held { 1..Float::INFINITY }.cover?(2..3), held { 2..3 }.cover?(1..Float::INFINITY)]
      assert_equal [false, false, false, false], [ints.cover?("a".."b"), ints.cover?(5..1), ints.cover?(..3), held { "a".."c" }.cover?(1..2)]
    end

    # A Range only generic code makes.
    # @rbs generic T
    class Span
      #: (T, T) -> void
      def initialize(a, b)
        @a = a #: T
        @b = b #: T
      end

      #: () -> Range[T]
      def range = @a..@b
    end

    def test_a_range_generic_code_makes
      span = Span.new(Step.new(1), Step.new(3)) #: Span[Step]
      assert_equal "[<1>, <2>, <3>]", held { span.range }.to_a.inspect
      assert_equal "[[<1>, <2>], [<3>]]", held { span.range }.each_slice(2).to_a.inspect
    end

    def test_blocks
      x = held { Step.new(1)..Step.new(3) }
      assert_equal "[<2>, <3>]", ask(x, :select) { |s| s.n > 1 ? s : nil }.inspect
      assert_equal "[[<1>, <2>], [<3>]]", x.each_slice(2).to_a.inspect
    end
  end
end

module RangeTests
  # A range from an Integer to a number of another class: the Integers up to it, however the end is written (decision 635).
  class MixedEndRangeTest < Minitest::Test
    ENDS = { whole: 3, float: 3.5, exact: 3.0, rational: Rational(7, 2), low: -2.5, inf: Float::INFINITY, none: nil, text: "x" }.freeze #: Hash[Symbol, untyped]

    def seen(range)
      out = [] #: Array[untyped]
      range.each { |x| out << x }
      out
    end

    def test_each_literal
      sum = 0
      (1..3.5).each { |i| sum += i }
      for i in 1..2.5 do sum += i * 100 end
      assert_equal 306, sum
      assert_equal [1, 2, 3], (1..3.5).to_a
      assert_equal [1, 2], (1...3.0).to_a
      assert_equal [1, 2, 3], (1..Rational(7, 2)).to_a
    end

    def test_each_end_known_at_run_time
      %i[whole float exact rational].each do |k|
        r = 1..ENDS[k]
        x = 1...ENDS[k]
        last = k == :whole || k == :exact ? 2 : 3
        assert_equal [1, 2, 3], seen(r)
        assert_equal (1..last).to_a, seen(x)
        assert_equal [1, 2, 3], r.to_a
        assert_equal [3, 2, 1], r.reverse_each.to_a
        assert_equal [2, 4, 6], r.map { |v| v * 2 }
        assert_equal [2, 3], r.select { |v| v > 1 }
        assert_equal [3, 3, last, last], [r.size, r.count, x.size, x.count]
        assert_equal [6, 6, 12], [r.sum, r.reduce(:+), r.sum { |v| v * 2 }]
        assert_equal [[1, 2], [2, 3], [2, 3]], [r.first(2), r.last(2), r.max(2).reverse]
        assert_equal [[1, 0], [2, 1], [3, 2]], r.each_with_index.to_a
        assert_equal [2, 3], r.lazy.map { |v| v + 1 }.first(2)
      end
      assert_empty seen(1..ENDS[:low])
      assert_equal [0, []], [(1..ENDS[:low]).size, (1..ENDS[:low]).to_a]
    end

    def test_step
      assert_equal [1.0, 3.0], (1..ENDS[:float]).step(2).to_a
      assert_equal [3, 2], [(1..ENDS[:float]).step(2).last, (1..ENDS[:float]).step(2).size]
      assert_equal [3, 5], (1..5.5).step(2).last(2)
      assert_equal 3, (1...5.0).step(2).last
      r = 1..ENDS[:rational]
      assert_equal [[1, 3], 3, 2], [r.step(2).to_a, r.step(2).last, (r % 2).size]
      assert_equal [5, 4, 3, 2], (5..Rational(3, 2)).step(-1).to_a
      assert_equal [5, 4, 3], (5...Rational(2)).step(-1).to_a
      got = [] #: Array[untyped]
      r.step(2) { |v| got << v }
      assert_equal [1, 3], got
    end

    def test_ends_checked_where_made
      assert_equal [1, 2], (1..ENDS[:inf]).first(2)
      assert_equal [1, 2], (1..ENDS[:none]).first(2)
      assert_equal "1..", (1..ENDS[:none]).inspect
      assert_includes ENDS[:none]..3, -9
      assert_equal %w[x y], (ENDS[:text]..).first(2)
      e = assert_raises(ArgumentError) { 1..ENDS[:text] }
      assert_equal "bad value for range", e.message
    end

    def test_cover
      r = 1..ENDS[:float]
      assert_equal [true, true, false, false, false, true], [r === 3, r === 3.4, r === 3.6, r === "a", r === nil, r === Rational(5, 2)]
      assert_equal [true, false, false], [r.cover?(ENDS[:exact]), r.cover?(ENDS[:text]), r.cover?(ENDS[:none])]
      ranges = [1..3, 1..3.5, 1..2.5, 1...3.5, 1...4, "a".."c", 0.5..2.0, 1..Rational(7, 2), 1.., ..2.5] #: Array[untyped]
      got = ranges.map { |a| ranges.map { |b| a.cover?(b) ? 1 : 0 }.join }
      assert_equal %w[1010100000 1111100100 0010000000 1011000000 1111100100 0000010000 0000001000 1111100100 1111100110 0010001001], got
      assert_equal 6, ranges.count { |a| a.overlap?(3..5) }
    end

    def test_index
      a = [10, 11, 12, 13, 14]
      s = "abcde"
      assert_equal [[11, 12, 13], [11, 12]], [a[1..3.5], a[1...3.5]]
      assert_equal %w[bcd bc abc bcde], [s[1.9..3.5], s[1...3.5], s[..2.5], s.slice(1.5..)]
      r = 1..ENDS[:float]
      assert_equal [[11, 12, 13], "bcd", "bcd", "bcd"], [a[r], s[r], s.b[r], s.byteslice(r)]
      assert_equal [11, 12, 13], a[1..ENDS[:rational]]
      assert_equal [11, 12, 13, 14], a[1..ENDS[:none]]
      assert_equal [10, 0, 0, 0, 14], a.dup.fill(0, 1..3.5)
      b = a.dup
      b[1..3.5] = [0]
      assert_equal [10, 0, 14], b
      assert_equal [[11, 12, 13], [10, 14]], [(b = a.dup).slice!(1..3.5), b]
      e = assert_raises(TypeError) { a[ENDS[:text]..ENDS[:text]] }
      assert_equal "no implicit conversion of String into Integer", e.message
    end

    class Feet < Numeric
      attr_reader :size #: Integer

      #: (Integer) -> void
      def initialize(size) = @size = size

      #: (untyped) -> Integer?
      def <=>(other) = size <=> (other.is_a?(Feet) ? other.size : other)

      #: (untyped) -> untyped
      def coerce(other) = [Feet.new(other), self]
    end

    def test_own_numeric
      assert_equal [[1, 2, 3], [1, 2]], [(1..Feet.new(3)).to_a, (1...Feet.new(3)).map { |x| x }]
      assert_empty (1..Feet.new(0)).to_a
    end

    def test_clamp
      assert_equal [1, 3.5, 2, 3.5, 3, 5], [0.clamp(1..3.5), 9.clamp(1..3.5), 2.clamp(1..3.5), 9.clamp(..3.5), 9.5.clamp(1..3), 5.clamp(1..Float::INFINITY)]
      n = [9, "a"][0] #: untyped
      assert_equal [3.5, 3, Rational(7, 2)], [n.clamp(1..ENDS[:float]), n.clamp(1..3), n.clamp(1..ENDS[:rational])]
      e = assert_raises(ArgumentError) { 5.clamp(1...3.5) }
      assert_equal "cannot clamp with an exclusive range", e.message
    end
  end
end
