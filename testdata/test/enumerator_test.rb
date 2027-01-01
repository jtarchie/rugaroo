# rbs_inline: enabled

require "minitest/autorun"

def enumerator_each_n(n)
  return to_enum(:enumerator_each_n, n) unless block_given?

  i = 0
  while i < n
    yield i
    i += 1
  end
end

def enumerator_pairs
  return enum_for(:enumerator_pairs) unless block_given?

  yield 1, 2
  yield 3, 4
end

def enumerator_times(n)
  return to_enum(__method__, n) { n } unless block_given?

  n.times { |i| yield i }
end

def enumerator_opts(a, b = 2, k: 3)
  return to_enum(:enumerator_opts, a, b, k: k) unless block_given?

  yield a
  yield b
  yield k
end

def enumerator_rest(*xs)
  return to_enum(:enumerator_rest, *xs) unless block_given?

  xs.each { |x| yield x }
  :done
end

def enumerator_words(s, &blk)
  return to_enum(:enumerator_words, s) unless blk

  s.split.each(&blk)
end

# Enumerator, external iteration, Enumerator::Lazy and ArithmeticSequence (decision 140), against MRI.
module EnumeratorTests
  class Basket
    include Enumerable #[String]

    #: (*String) -> void
    def initialize(*items)
      @items = items
    end

    #: () { (String) -> void } -> void
    def each
      @items.each { |x| yield x }
    end
  end

  class Drained
    include Enumerable #[Integer]

    #: (Array[Integer]) -> void
    def initialize(xs)
      @xs = xs
    end

    #: () { (Integer) -> void } -> void
    def each
      e = @xs.each
      loop { yield e.next }
    end
  end

  # an Enumerable includer of a leaf class, called through its parent (Homebrew's Options of Option): the forwarder opens
  # Enumerable's E? box to the leaf's *C (decision 360)
  class Flag
    attr_reader :name #: String

    #: (String) -> void
    def initialize(name) = @name = name
  end

  class Flags
    include Enumerable #[Flag]

    #: (Array[Flag]) -> void
    def initialize(a) = @a = a

    #: () { (Flag) -> void } -> void
    def each(&) = @a.each(&)
  end

  class MoreFlags < Flags
  end

  # x.to_enum / x.enum_for(:m, args) on a user class (decision 575)
  class ToEnumHost
    #: () { (Integer) -> void } -> void
    def each
      yield 1
      yield 2
    end

    #: (String) { (String, Integer) -> void } -> void
    def pairs(k)
      yield k, 1
      yield k, 2
    end
  end

  class MixedYields
    #: () { (*untyped) -> void } -> void
    def each
      yield
      yield 0
      yield 0, 1
    end
  end

  class UserToEnumTest < Minitest::Test
    def test_user_to_enum
      h = ToEnumHost.new
      e = h.to_enum
      assert_equal [1, 2], e.to_a
      assert_equal 1, e.next
      assert_equal [2, 4], e.lazy.map { |x| x * 2 }.to_a
      assert_equal [["a", 1], ["a", 2]], h.enum_for(:pairs, "a").to_a
      assert_equal [nil, 0, [0, 1]], MixedYields.new.to_enum.to_a
    end
  end

  class LeafIncluderTest < Minitest::Test
    #: (Flags) -> String?
    def first_name(fs) = fs.first&.name

    def test_first_through_parent
      assert_equal ["z", nil], [first_name(MoreFlags.new([Flag.new("z")])), first_name(Flags.new([]))]
    end
  end

  class ExternalTest < Minitest::Test
    def test_next_peek_rewind
      e = [10, 20].each
      assert_equal 10, e.next
      assert_equal 20, e.peek
      assert_equal 20, e.next
      err = assert_raises(StopIteration) { e.next }
      assert_equal [10, 20], err.result
      assert_raises(StopIteration) { e.peek }
      e.rewind
      assert_equal 10, e.next
    end

    def test_blockless_forms
      t = 3.times
      assert_equal [0, 1, 2], [t.next, t.next, t.next]
      assert_equal 3, t.size
      c = "héy".each_char
      assert_equal ["h", "é"], [c.next, c.next]
      assert_equal 3, c.size
      l = "a\nb\n".each_line
      assert_equal "a\n", l.next
      assert_nil l.size
      w = %w[a b].each_with_index
      assert_equal ["a", 0], w.next
      assert_equal ["b", 1], w.next
      s = [1, 2, 3].each_slice(2)
      assert_equal [1, 2], s.next
      assert_equal [[1, 2], [3]], s.to_a
      assert_equal 2, s.size
      k = [1, 2, 3].each_cons(2)
      assert_equal [1, 2], k.next
      assert_equal [2, 3], k.peek
      assert_equal 2, k.size
      m = [4, 5].map
      assert_equal 4, m.next
      assert_equal [8, 10], m.with_index { |x, i| x * 2 + i * 0 }
      u = 1.upto(3)
      assert_equal [1, 2], [u.next, u.next]
      assert_equal 3, u.size
      assert_equal [3, 2, 1], 3.downto(1).to_a
    end

    def test_prelude_iterators_without_a_block
      r = (1..3).each
      assert_equal [1, 2], [r.next, r.next]
      h = { a: 1, b: 2 }.each
      assert_equal [:a, 1], h.next
      assert_equal [[:a, 0]], { a: 1 }.each_with_index.map { |(k, _v), i| [k, i] }
      assert_equal 97, "abc".each_byte.next
      assert_equal [2, 1], [1, 2].reverse_each.to_a
    end

    def test_chains
      assert_equal [[1, 1], [2, 2]], [1, 2].each.with_index(1).to_a
      got = []
      [1, 2].each.with_index(1) { |x, i| got << x * i }
      assert_equal [1, 4], got
      assert_equal %w[a0 b1], %w[a b].each_with_index.map { |x, i| "#{x}#{i}" }
      assert_equal [3, 6], [1, 2].each.with_object([]) { |x, acc| acc << x * 3 }
      assert_equal [3, 3], [1, 2, 3].each_slice(2).map(&:sum)
      assert_equal ["h", "ee"], "he".each_char.with_index.map { |ch, i| ch * (i + 1) }
      assert_equal [[3, 1], ["x"]], [Basket.new("3", "1").each_slice(2).first.map(&:to_i), Basket.new("x").to_a]
      assert_equal [["a", 0], ["b", 1]], Basket.new("a", "b").each_with_index.to_a
    end

    def test_loop_rescues_stop_iteration
      e = [1, 2, 3].each
      seen = []
      result = loop do
        seen << e.next
      end
      assert_equal [1, 2, 3], seen
      assert_equal [1, 2, 3], result
      n = 0
      loop do
        n += 1
        raise StopIteration if n == 3
      end
      assert_equal 3, n
      assert_equal [5, 6], Drained.new([4, 5]).map { |x| x + 1 }
      src = [1, 2, 3].each
      doubled = Enumerator.new do |y|
        loop { y << src.next * 2 }
      end
      assert_equal [2, 4, 6], doubled.to_a
    end

    def test_inspect
      assert_equal "#<Enumerator: [1, 2]:each>", [1, 2].each.inspect
      assert_equal "#<Enumerator: 5:times>", 5.times.inspect
      assert_equal "#<Enumerator: [1, 2, 3]:each_slice(2)>", [1, 2, 3].each_slice(2).inspect
      assert_equal "#<Enumerator: \"ab\":each_char>", "ab".each_char.inspect
      assert_equal "#<Enumerator: 1..3:each>", (1..3).each.inspect
      assert_equal "#<Enumerator: #<Enumerator: [1]:each>:with_index(1)>", [1].each.with_index(1).inspect
    end

    def test_sizes
      assert_nil ("a".."e").each_slice(2).size
      assert_equal 3, (1..5).each_slice(2).size
      assert_equal 1, { a: 1 }.each_with_index.size
      assert_equal 2, ((1..10) % 3).each_slice(2).size
      assert_equal 3, ((1...10) % 3).size
      assert_equal 0, ((10..1) % 3).size
      assert_equal 4, 10.step(1, -3).size
      assert_equal 500_000_000_000, ((1..10**12) % 2).size
    end
  end

  class GeneratorTest < Minitest::Test
    #: () -> Enumerator[Integer]
    def fib
      Enumerator.new do |y|
        a, b = 0, 1
        loop do
          y << a
          a, b = b, a + b
        end
      end
    end

    def test_take_first_next
      f = fib
      assert_equal [0, 1, 1, 2, 3, 5, 8, 13], f.take(8)
      assert_equal 0, f.first
      assert_equal [0, 1, 1], f.first(3)
      assert_equal [0, 1, 1], [f.next, f.next, f.next]
      assert_equal 2, f.peek
      f.rewind
      assert_equal 0, f.next
      assert_nil f.size
      assert_equal [[0, 1], [1, 2]], f.each_slice(2).first(2)
      assert_equal [[0, 1], [1, 2]], f.with_index(1).take(2)
    end

    def test_finite_generator
      squares = Enumerator.new do |y|
        [1, 2, 3].each { |x| y.yield x * x }
      end
      assert_equal [1, 4, 9], squares.to_a
      assert_equal [2, 5, 10], squares.map { |x| x + 1 }
      assert squares.include?(4)
      assert_equal [4], squares.select(&:even?)
      assert_equal 14, squares.sum
      assert_equal [[1, 1], [4, 2], [9, 3]], squares.with_index(1).to_a
      s = squares.each
      assert_equal [1, 4, 9], [s.next, s.next, s.next]
      assert_raises(StopIteration) { s.next }
      w = [7, 8].each.with_index
      2.times { w.next }
      assert_equal [7, 8], assert_raises(StopIteration) { w.next }.result
    end

    def test_yielder_through_a_local
      via_local = Enumerator.new do |y|
        z = y
        z << 1
      end
      assert_equal [1], via_local.to_a
      via_tuple = Enumerator.new do |y|
        z = [y, 1][0]
        z.yield(2)
      end
      assert_equal [2], via_tuple.to_a
      assert_equal [3], Enumerator.new { |y| (nil; y).yield(3) }.to_a
    end

    def test_yielder_forms
      words = Enumerator.new { |y| %w[a b].each(&y) }
      assert_equal %w[a b], words.to_a
      procs = Enumerator.new { |y| y << 0; y.to_proc.call(5) }
      assert_equal [0, 5], procs.to_a
      calls = Enumerator.new { |y| y << "c" << "d" }
      assert_equal %w[c d], calls.to_a
      sized = Enumerator.new(3) { |y| y << "x" }
      assert_equal 3, sized.size
    end

    def test_generator_stops_where_the_consumer_does
      log = []
      gen = Enumerator.new do |y|
        y << 1
        log << :after_one
        y << 2
        log << :after_two
      end
      assert_equal [1], gen.first(1)
      assert_equal [], log
      assert_equal [1, 2], gen.take(2)
      assert_equal [:after_one], log
    end
  end

  class LazyTest < Minitest::Test
    def test_pipelines
      assert_equal [6, 12, 18], (1..).lazy.map { |x| x * 2 }.select { |x| x % 3 == 0 }.first(3)
      assert_equal [2, 4, 6], (1..20).lazy.reject(&:odd?).take(3).to_a
      assert_equal [4, 5], (1..).lazy.drop(3).drop_while { |x| x < 4 }.first(2)
      assert_equal [1, -1, 2, -2], (1..).lazy.flat_map { |x| [x, -x] }.first(4)
      assert_equal [[1, 10], [2, 20], [3, nil]], (1..3).lazy.zip([10, 20]).to_a
      assert_equal [1, 4, 9], (1..).lazy.with_index(1).map { |x, i| x * i }.first(3)
      assert_equal [[1, 0], [2, 1]], (1..).lazy.each_with_index.first(2)
      assert_equal [1, 2, 3], [1, 1, 2, 3, 3].lazy.uniq.force
      assert_equal [1, 2], [1, nil, 2].lazy.compact.to_a
      assert_equal [4, 8], (1..).lazy.filter_map { |x| x * 2 if x.even? }.first(2)
      assert_equal %w[1 2], (1..).lazy.map(&:to_s).take_while { |s| s.size < 2 }.first(2)
      assert_equal [2, 4, 6], (1..3).lazy.map { |x| x * 2 }.eager.to_a
      assert (1..).lazy.map { |x| x * x }.include?(49)
      assert_equal 20, (1..4).lazy.map { |x| x * 2 }.sum
      assert_equal 6, (1..).lazy.select(&:even?).map { |x| x * 3 }.first
    end

    def test_over_a_generator_and_infinity
      evens = Enumerator.new do |y|
        a, b = 0, 1
        loop do
          y << a
          a, b = b, a + b
        end
      end
      assert_equal [0, 2, 8], evens.lazy.select(&:even?).first(3)
      assert_equal [1, 2, 3], (1..Float::INFINITY).first(3)
      assert_equal [2, 4], (1..Float::INFINITY).lazy.map { |x| x * 2 }.first(2)
    end

    def test_with_index_block_and_each
      seen = []
      out = (1..3).lazy.with_index { |x, i| seen << x * 10 + i }.to_a
      assert_equal [1, 2, 3], out
      assert_equal [10, 21, 32], seen
      got = []
      (1..3).lazy.map { |x| x + 1 }.each { |x| got << x }
      assert_equal [2, 3, 4], got
    end

    def test_laziness
      pulled = []
      firsts = (1..).lazy.map { |x| pulled << x; x }.select(&:odd?).first(2)
      assert_equal [1, 3], firsts
      assert_equal [1, 2, 3], pulled
    end

    def test_inspect
      assert_equal "#<Enumerator::Lazy: 1..3>", (1..3).lazy.inspect
      assert_equal "#<Enumerator::Lazy: #<Enumerator::Lazy: 1..3>:map>", (1..3).lazy.map { |x| x }.inspect
      assert_equal "#<Enumerator::Lazy: #<Enumerator::Lazy: 1..>:take(2)>", (1..).lazy.take(2).inspect
      assert_equal "#<Enumerator::Lazy: #<Enumerator::Lazy: 1..Infinity>:select>", (1..Float::INFINITY).lazy.select(&:even?).inspect
    end
  end

  class Ticker
    include Enumerable #[Integer]

    attr_reader :runs #: Integer

    #: (Array[Integer]) -> void
    def initialize(xs)
      @xs = xs
      @runs = 0
    end

    #: () { (Integer) -> void } -> void
    def each
      @runs += 1
      @xs.each { |x| yield x }
    end
  end

  # Equal under <=>, distinct objects: shows which one min/max/minmax keep.
  class Tagged
    include Comparable

    attr_reader :k #: Integer
    attr_reader :tag #: String

    #: (Integer, String) -> void
    def initialize(k, tag)
      @k = k
      @tag = tag
    end

    #: (Tagged) -> Integer
    def <=>(other) = k <=> other.k
  end

  class StreamingTest < Minitest::Test
    def test_each_cons_block_streams
      n = 0
      (1..).each_cons(2) do |_|
        n += 1
        break
      end
      assert_equal 1, n
      seen = []
      (1..).each_cons(3) do |w|
        seen << w
        break if seen.size == 2
      end
      assert_equal [[1, 2, 3], [2, 3, 4]], seen
      gen = Enumerator.new do |y|
        i = 0
        loop { y << (i += 1) }
      end
      hit = nil #: Array[Integer]?
      gen.each_cons(2) do |w|
        hit = w
        break if w[0] == 2
      end
      assert_equal [2, 3], hit
      assert_equal [[1, 2], [2, 3]], gen.each_cons(2).first(2)
    end

    def test_each_slice_block_streams
      got = nil #: Array[Integer]?
      (1..).each_slice(2) do |w|
        got = w
        break
      end
      assert_equal [1, 2], got
    end

    def test_each_cons_blockless_and_edges
      t = Ticker.new([1, 2, 3])
      got = []
      t.each_cons(2) { |w| got << w }
      assert_equal [[1, 2], [2, 3]], got
      got = []
      t.each_cons(5) { |w| got << w }
      assert_equal [], got
      assert_nil t.each_cons(2).size
      assert_equal 2, [1, 2, 3].each_cons(2).size
    end

    def test_each_cons_windows_are_independent
      keep = []
      Ticker.new([1, 2, 3, 4]).each_cons(2) { |w| keep << w }
      assert_equal [[1, 2], [2, 3], [3, 4]], keep
    end

    def test_minmax_one_pass
      t = Ticker.new([3, 1, 4, 1, 5])
      assert_equal [1, 5], t.minmax
      assert_equal 1, t.runs
      assert_equal [nil, nil], Ticker.new([]).minmax
      assert_equal [7, 7], Ticker.new([7]).minmax
      assert_equal [1, 2], Ticker.new([2, 1]).minmax
      assert_equal [1, 3], Ticker.new([1, 2, 3]).minmax
    end

    def test_eager_grep_with_block
      t = Ticker.new([1, 2, 3, 4])
      assert_equal [20, 30], t.grep(2..3) { |x| x * 10 }
      assert_equal [10, 40], t.grep_v(2..3) { |x| x * 10 }
      assert_equal [20, 30], [1, 2, 3, 4].grep(2..3) { |x| x * 10 }
      assert_equal %w[AB], %w[ab cd].grep(/a/) { |s| s.upcase }
    end

    def test_minmax_ties
      a = Tagged.new(1, "a")
      b = Tagged.new(1, "b")
      c = Tagged.new(2, "c")
      d = Tagged.new(2, "d")
      e = Tagged.new(0, "e")
      f = Tagged.new(0, "f")
      mm = ->(xs) { TaggedList.new(xs).minmax.map(&:tag) }
      assert_equal %w[a a], mm.call([a, b])
      assert_equal %w[a c], mm.call([a, b, c, d])
      assert_equal %w[e c], mm.call([a, c, d, e, f])
      assert_equal %w[a c], mm.call([c, a, d, b])
      assert_equal %w[a a], mm.call([a, b, a])
    end

    def test_minmax_incomparable
      r = begin
        Mixed.new.minmax
        nil
      rescue ArgumentError
        :argument_error
      end
      assert_equal :argument_error, r
    end
  end

  class TaggedList
    include Enumerable #[Tagged]

    #: (Array[Tagged]) -> void
    def initialize(xs)
      @xs = xs
    end

    #: () { (Tagged) -> void } -> void
    def each
      @xs.each { |x| yield x }
    end
  end

  class Mixed
    include Enumerable #[untyped]

    #: () { (untyped) -> void } -> void
    def each
      yield 1
      yield "a"
    end
  end

  class LazyMoreTest < Minitest::Test
    def test_grep
      inf = (1..Float::INFINITY).lazy
      assert_equal [2, 3, 4], inf.grep(2..5).first(3)
      assert_equal [1, 6, 7], inf.grep_v(2..5).first(3)
      assert_equal [4, 6, 8], inf.grep(2..5) { |x| x * 2 }.first(3)
      assert_equal [1, 6], inf.grep_v(2..5) { |x| x }.first(2)
      assert_equal %w[ab ac], %w[ab xx ac].lazy.grep(/a/).to_a
      assert_equal [1, 3], [1, "a", 3, :b].lazy.grep(Integer).to_a
      assert_equal ["a", :b], [1, "a", 3, :b].lazy.grep_v(Integer).to_a
    end

    def test_grep_is_lazy_and_returns_lazy
      assert_kind_of Enumerator::Lazy, (1..3).lazy.grep(1)
      assert_kind_of Enumerator::Lazy, (1..3).lazy.grep_v(1)
      assert_kind_of Enumerator::Lazy, (1..3).lazy.find_all { |x| x > 1 }
      assert_kind_of Enumerator::Lazy, (1..3).lazy.collect_concat { |x| [x] }
      assert_kind_of Enumerator::Lazy, (1..3).lazy.collect { |x| x }
      pulled = []
      first = (1..).lazy.map { |x| pulled << x; x }.grep(Integer).first(2)
      assert_equal [1, 2], first
      assert_equal [1, 2], pulled
    end

    def test_find_all_and_collect_concat
      inf = (1..Float::INFINITY).lazy
      assert_equal [2, 4], inf.find_all(&:even?).first(2)
      assert_equal [1, -1, 2], inf.collect_concat { |x| [x, -x] }.first(3)
      assert_equal [1, -1, 2], inf.flat_map { |x| [x, -x] }.first(3)
    end

    def test_inspect_labels
      inf = (1..Float::INFINITY).lazy
      src = "#<Enumerator::Lazy: 1..Infinity>"
      assert_equal "#<Enumerator::Lazy: #{src}:grep(2..5)>", inf.grep(2..5).inspect
      assert_equal "#<Enumerator::Lazy: #{src}:grep_v(2..5)>", inf.grep_v(2..5).inspect
      assert_equal "#<Enumerator::Lazy: #{src}:find_all>", inf.find_all { |x| x > 1 }.inspect
      assert_equal "#<Enumerator::Lazy: #{src}:collect>", inf.collect { |x| x }.inspect
      assert_equal "#<Enumerator::Lazy: #{src}:collect_concat>", inf.collect_concat { |x| [x] }.inspect
      assert_equal "#<Enumerator::Lazy: #{src}:flat_map>", inf.flat_map { |x| [x] }.inspect
      assert_equal "#<Enumerator::Lazy: #{src}:map>", inf.map { |x| x }.inspect
    end

    def test_chunk_while_and_slice_when
      inf = (1..Float::INFINITY).lazy
      assert_equal [[1, 2], [3, 4, 5]], inf.slice_when { |a, b| b % 3 == 0 }.first(2)
      assert_equal [[1, 2, 3], [4, 5, 6]], inf.chunk_while { |a, b| b % 3 != 1 }.first(2)
      assert inf.chunk_while { |a, b| b == a + 1 }.is_a?(Enumerator::Lazy)
      assert_equal [[1, 2, 3], [5]], [1, 2, 3, 5].lazy.chunk_while { |a, b| b == a + 1 }.to_a
      assert_equal [[1, 2, 3], [5]], [1, 2, 3, 5].lazy.slice_when { |a, b| b != a + 1 }.to_a
    end
  end

  class ArithmeticSequenceTest < Minitest::Test
    def test_inspect_and_class
      assert_equal "((1..10).%(3))", ((1..10) % 3).inspect
      assert_equal "(1.step(10, 3))", 1.step(10, 3).inspect
      assert_equal "((1...10).step(3))", (1...10).step(3).inspect
      assert_equal "(1.step(10))", 1.step(10).inspect
      assert_equal "(1.0.step(2.0, 0.5))", 1.0.step(2.0, 0.5).inspect
      assert_equal "((1..).step(2))", (1..).step(2).inspect
      assert_equal "#<Enumerator: \"a\"..\"e\":step(2)>", ("a".."e").step(2).inspect
      assert_equal Enumerator::ArithmeticSequence, ((1..10) % 3).class
    end

    def test_values
      s = 1.step(10, 3)
      assert_equal [1, 10, 3], [s.begin, s.end, s.step]
      refute s.exclude_end?
      assert_equal 1, s.first
      assert_equal [1, 4], s.first(2)
      assert_equal 10, s.last
      assert_equal [7, 10], s.last(2)
      assert_equal 4, s.size
      assert_equal [1, 4, 7, 10], s.to_a
      assert_equal 1.step(10, 3), s
      assert_equal 7, (1...10).step(3).last
      assert_equal [10, 7, 4, 1], 10.step(1, -3).to_a
      assert_equal [2, 8, 14, 20], (1..10).step(3).map { |x| x * 2 }
      assert_equal [1, 3, 5], (1..).step(2).first(3)
      assert_equal [1.0, 1.5, 2.0], 1.0.step(2.0, 0.5).to_a
      assert_equal [10, 40], ((1..10) % 3).lazy.map { |x| x * 10 }.first(2)
      assert_equal [[1, 4], [7, 10]], 1.step(10, 3).each_slice(2).to_a
      assert_equal 22, (1..10).step(3).sum
      assert ((1..10) % 3).include?(4)
      assert_equal %w[a c e], ("a".."e").step(2).to_a
      assert_equal [], (5..1).step(2).to_a
      assert_nil (5..1).step(2).last
      e = (1..3).step(1)
      assert_equal [1, 2], [e.next, e.next]
    end

    def test_errors
      assert_raises(ArgumentError) { (1..10).step(0) }
      err = assert_raises(RangeError) { (1..).step(3).last }
      assert_equal "cannot get the last element of endless arithmetic sequence", err.message
    end
  end

  # #56: min(n)/max(n) on an endless range end, as MRI's do
  class EnumeratorEndlessMinMaxTest < Minitest::Test
    def test_endless_min_max_n
      assert_equal [[1, 2], [], [1, 2], [5, 4]], [(1..).min(2), (1..).min(0), (1..5).min(2), (1..5).max(2)]
      e = assert_raises(RangeError) { (1..).max(2) }
      assert_equal "cannot get the maximum of endless range", e.message
      e = assert_raises(RangeError) { (..1).min(2) }
      assert_equal "cannot get the minimum of beginless range", e.message
      e = assert_raises(ArgumentError) { (1..).min(-1) }
      assert_equal "negative array size (or size too big)", e.message
    end

    # #75: a beginless Integer range counts down from its end
    def test_beginless_max_n
      assert_equal [[5, 4], [4, 3], [], [5, 4, 3]], [(..5).max(2), (...5).max(2), (..5).max(0), (..5).reverse_each.first(3)]
      e = assert_raises(ArgumentError) { (..5).max(-1) }
      assert_equal "negative array size (or size too big)", e.message
      e = assert_raises(TypeError) { (.."c").max(2) }
      assert_equal "can't iterate from NilClass", e.message
    end
  end

  # decision 149: an each that never yields has nil elements, unobservably
  class EnumEmpty
    include Enumerable

    def each
      self
    end
  end

  class EnumeratorNeverYieldsTest < Minitest::Test
    def test_never_yields
      e = EnumEmpty.new
      assert_equal [[], [], 0, nil, false, []], [e.to_a, e.map { |x| x }, e.count, e.first, e.include?(1), e.sort]
    end
  end

  # decision 301: `def each(&block) = @list.each(&block)` under Enumerable (bindata's SanitizedFields)
  class Forwarded
    include Enumerable

    #: (Forwarded?) -> void
    def initialize(base = nil)
      @fields = base ? base.raw_fields : []
    end

    #: (String) -> void
    def add(name) = @fields << name

    #: () -> Array[String]
    def raw_fields = @fields.dup

    def each(&block)
      @fields.each(&block)
    end
  end

  class ForwardedTest < Minitest::Test
    def test_each_forwarding_its_block
      f = Forwarded.new
      f.add("a")
      f.add("b")
      assert_equal %w[a b], Forwarded.new(f).map { |s| s }
      assert_equal %w[b], f.select { |s| s > "a" }
    end
  end
end

module EnumeratorTests
  class EnumUntypedIncluder
    include Enumerable

    def initialize(xs)
      @xs = xs
    end

    def each
      @xs.each { |e| yield e }
    end

    def slices = each_slice(2).to_a
    def backwards = reverse_each.to_a
  end

  class EnumBlocklessTwinTest < Minitest::Test
    def test_blockless_twins_in_an_includer
      it = EnumUntypedIncluder.new([1, 2, 3])
      assert_equal [[1, 2], [3]], it.slices
      assert_equal [3, 2, 1], it.backwards
      out = [] #: Array[untyped]
      it.reverse_each { |x| out << x }
      assert_equal [3, 2, 1], out
    end
  end
end

module EnumeratorTests
  # each_slice, each_cons and zip carve their results from shared slabs (decision 348): each window is still its own
  # Array, so keeping, mutating or growing one leaves the others and the receiver as MRI leaves them.
  class EnumSlabTest < Minitest::Test
    def test_windows_are_independent
      src = (1..7).to_a
      cons = src.each_cons(3).to_a
      cons[0][0] = 99
      cons[1] << 42
      assert_equal [[99, 2, 3], [2, 3, 4, 42], [3, 4, 5], [4, 5, 6], [5, 6, 7]], cons
      assert_equal (1..7).to_a, src
      slices = src.each_slice(3).to_a
      slices[0] << 10
      slices[1][2] = 0
      assert_equal [[1, 2, 3, 10], [4, 5, 0], [7]], slices
      kept = [] #: Array[Array[Integer]]
      src.each_cons(2) { |w| kept << w }
      assert_equal 6, kept.map(&:object_id).uniq.size
      assert_equal [6, 7], kept.last
    end

    def test_large_and_small_sizes
      assert_equal [[1, 2]], [1, 2].each_slice(10**9).to_a
      assert_equal [], [1, 2].each_cons(5).to_a
      assert_equal 4_998, (1..5_000).each_cons(3).count { |w| w.sum.positive? }
      assert_equal 1_667, (1..5_000).each_slice(3).count
    end

    # slabs grow from 8 windows, doubling (decision 521): windows kept across each refill stay their own
    def test_windows_across_slab_refills
      src = (1..60).to_a
      cons = src.each_cons(2).to_a
      cons[7] << 0
      cons[8][0] = -1
      cons[23][1] = -2
      assert_equal [[8, 9, 0], [-1, 10], [24, -2], [25, 26]], [cons[7], cons[8], cons[23], cons[24]]
      assert_equal 59, cons.size
      assert_equal (1..60).to_a, src
      slices = src.each_slice(3).to_a
      slices[7] << 99
      slices[8][0] = 0
      assert_equal [[22, 23, 24, 99], [0, 26, 27], [28, 29, 30]], slices[7, 3]
      assert_equal 20, slices.size
      assert_equal 60, slices.map(&:object_id).uniq.size + 40
      big = (1..3_000).each_cons(2).to_a
      assert_equal [[1, 2], [2_048, 2_049], [2_999, 3_000]], [big[0], big[2_047], big[-1]]
    end

    def test_zip_pairs
      a = [1, 2, 3]
      pairs = a.zip([10, 20])
      assert_equal [[1, 10], [2, 20], [3, nil]], pairs
      assert_equal 50, (1..2_000).to_a.zip((1..1_500).to_a).sum { |x, y| y ? 0 : 1 } - 450
    end
  end

  # A block that cannot keep its window gets one Array refilled per window (decision 386); one that can gets copies.
  class EnumWindowReuseTest < Minitest::Test
    def test_reading_blocks
      src = (1..10).to_a
      assert_equal 1, src.each_cons(3).count { |w| w.sum % 5 == 0 }
      assert_equal 15, src.each_slice(4).sum { |s| s.first.to_i }
      assert_equal [3, 5, 7, 9, 11, 13, 15, 17, 19], src.each_cons(2).map { |w| w.sum }
      assert_equal [10, 26, 19], src.each_slice(4).map { |s| s.sum }
      assert(src.each_cons(4).all? { |w| w.last.to_i - w.first.to_i == 3 })
      total = 0
      src.each_cons(3) { |w| total += w.max.to_i * w.size }
      assert_equal 156, total
      n = 0
      src.each_slice(3) { n += 1 }
      assert_equal 4, n
    end

    def test_destructured_params_are_copies
      kept = [] #: Array[Integer?]
      pairs = {} #: Hash[Integer, Integer?]
      (1..6).to_a.each_cons(2) do |a, b|
        kept << b
        pairs[a.to_i] = b
      end
      assert_equal [2, 3, 4, 5, 6], kept
      assert_equal({ 1 => 2, 2 => 3, 3 => 4, 4 => 5, 5 => 6 }, pairs)
      tails = [] #: Array[Integer?]
      (1..7).to_a.each_slice(3) { |a, b, c| tails << c }
      assert_equal [3, 6, nil], tails
      sums = (1..5).to_a.each_cons(3).map { |a, b, c| a.to_i + b.to_i + c.to_i }
      assert_equal [6, 9, 12], sums
    end

    def test_escaping_blocks_get_separate_windows
      src = (1..5).to_a
      res = [] #: Array[Array[Integer]]
      src.each_cons(2) { |w| res << w }
      assert_equal [[1, 2], [2, 3], [3, 4], [4, 5]], res
      assert_equal 4, res.map(&:object_id).uniq.size
      copies = [] #: Array[Array[Integer]]
      src.each_slice(2) { |s| copies << s.dup }
      assert_equal [[1, 2], [3, 4], [5]], copies
      firsts = [] #: Array[Integer?]
      src.each_cons(2) { |w| firsts << w.first }
      assert_equal [1, 2, 3, 4], firsts
      kept = src.each_slice(2).map { |s| s }
      assert_equal [[1, 2], [3, 4], [5]], kept
      heads = src.each_cons(3).map { |w| w.first }
      assert_equal [1, 2, 3], heads
      procs = [] #: Array[^() -> Integer]
      src.each_cons(2) { |w| procs << -> { w.sum } }
      assert_equal [3, 5, 7, 9], procs.map(&:call)
      grown = [] #: Array[Array[Integer]]
      src.each_cons(2) do |w|
        w << 0
        grown << w
      end
      assert_equal [[1, 2, 0], [2, 3, 0], [3, 4, 0], [4, 5, 0]], grown
    end

    def test_break_and_nesting
      seen = [] #: Array[Integer]
      (1..10).to_a.each_cons(2) do |a, b|
        break if a.to_i > 3

        seen << b.to_i
      end
      assert_equal [2, 3, 4], seen
      inner = 0
      (1..4).to_a.each_cons(2) do |w|
        w.each_slice(1) { |x| inner += x.sum }
      end
      assert_equal 0, inner - 15
    end
  end
end

module EnumeratorTests
  # zip with a block, or chained into one, builds no Array of pairs (decision 389): MRI's values all the same.
  class EnumZipFuseTest < Minitest::Test
    def test_block_form_reads_both_arrays
      a = [1, 2, 3]
      b = [4, 5]
      s = 0
      a.zip(b) { |x, y| s += x * (y || 0) }
      assert_equal 14, s
      seen = [] #: Array[Integer?]
      a.zip(b) do |x, y|
        b[1] = 7 if x == 1
        seen << y
      end
      assert_equal [4, 5, nil], seen
      grown = [] #: Array[Integer]
      c = [1, 2]
      c.zip([9]) do |x, _y|
        c << 3 if x == 1
        grown << x
      end
      assert_equal [1, 2, 3], grown
      shrunk = [] #: Array[Integer?]
      d = [1, 2, 3]
      d.zip([9, 8, 7]) do |x, y|
        d.pop if x == 1
        shrunk << y
      end
      assert_equal [9, 8], shrunk
    end

    def test_kept_pairs_and_values
      a = [1, 2, 3]
      b = [4, 5]
      out = [] #: Array[[Integer, Integer?]]
      a.zip(b) { |pair| out << pair }
      a.zip(b).each { |pair| out << pair }
      ys = [] #: Array[Integer?]
      a.zip(b) { |_x, y| ys << y }
      a.zip(b).each { |_x, y| ys << y }
      b[0] = 99
      assert_equal [[1, 4], [2, 5], [3, nil], [1, 4], [2, 5], [3, nil]], out
      assert_equal [4, 5, nil, 4, 5, nil], ys
      out[0] = [7, 7]
      assert_equal [2, 5], out[1]
    end

    def test_chained_consumers
      a = [1, 2, 3, 4]
      b = [10, 20, 30]
      assert_equal 140, a.zip(b).sum { |x, y| x * (y || 0) }
      assert_equal [11, 22, 33, 4], a.zip(b).map { |x, y| x + (y || 0) }
      assert_equal 1, a.zip(b).count { |_x, y| y.nil? }
      assert_equal [[3, 30], [4, nil]], a.zip(b).select { |x, _y| x > 2 }
      assert_equal [[1, 10]], a.zip(b).reject { |x, _y| x > 1 }
      assert(a.zip(b).any? { |x, y| y.nil? && x == 4 })
      assert(a.zip(b).all? { |x, _y| x.positive? })
      assert(a.zip(b).none? { |x, y| x == y })
      assert_equal [10, 40, 90], a.zip(b).filter_map { |x, y| y && x * y }
      assert_equal [1, 10, 2, 20, 3, 30, 4], a.zip(b).flat_map { |x, y| y ? [x, y] : [x] }
      words = %w[a b]
      assert_equal %w[a1 b2], words.zip([1, 2, 3]).map { |w, n| "#{w}#{n}" }
    end

    def test_chain_reads_arrays_before_the_block
      a = [1, 2, 3]
      b = [4, 5, 6]
      got = a.zip(b).map do |x, y|
        b[2] = 0
        a << 9 if a.size < 5
        x + (y || 0)
      end
      assert_equal [5, 7, 9], got
      assert_equal [4, 5, 0], b
      c = [1, 2, 3]
      d = [4, 5, 6]
      each_seen = [] #: Array[Integer]
      c.zip(d).each do |x, y|
        c[2] = 0
        d[2] = 0
        c << 9 if c.size < 5
        each_seen << x << (y || -1)
      end
      assert_equal [1, 4, 2, 5, 3, 6], each_seen
    end

    def test_break_and_next
      a = [1, 2, 3, 4]
      b = [5, 6, 7, 8]
      t = 0
      a.zip(b) do |x, y|
        next if x == 2
        break if x == 4

        t += x + y
      end
      assert_equal 16, t
      u = 0
      a.zip(b).each do |x, y|
        break if x == 3

        u += y - x
      end
      assert_equal 8, u
    end

    def test_three_arrays
      a = [1, 2, 3]
      b = [4, 5]
      c = [7, 8, 9]
      assert_equal [[1, 4, 7], [2, 5, 8], [3, nil, 9]], a.zip(b, c)
      assert_equal [12, 15, 12], a.zip(b, c).map { |x, y, z| x + (y || 0) + (z || 0) }
    end
  end
end

# Matrix-shaped classes (decision 412): an Enumerable override whose block takes another arity keeps its own block,
# `each(which = :all)` answers Enumerable's each(), `or` right operands hoist their locals, Self in a tuple, Numeric#+@.
module EnumeratorTests
  module Pairing
    def pair_with(n) = [self, n]
  end

  class Grid
    include Enumerable #[Integer]
    include Pairing

    #: (Array[Array[Integer]]) -> void
    def initialize(rows)
      @rows = rows
    end

    #: (?Symbol) { (Integer) -> void } -> self
    def each(which = :all)
      @rows.each_with_index do |row, i|
        row.each_with_index { |e, j| yield e if which == :all || (which == :diagonal && i == j) }
      end
      self
    end

    #: () { (Integer, Integer, Integer) -> void } -> void
    def each_with_index
      @rows.each_with_index do |row, i|
        row.each_with_index { |e, j| yield e, i, j }
      end
    end

    #: (Integer) -> Array[Integer]?
    def row_at(i) = @rows[i]

    #: (Integer) -> String
    def pick(i)
      rows = row_at(i) or found = "none"
      rows ? rows.sum.to_s : found.to_s
    end
  end

  class GridTest < Minitest::Test
    def test_each_default_and_enumerable
      g = Grid.new([[1, 2], [3, 4]])
      assert_equal([1, 2, 3, 4], g.to_a)
      assert_equal(10, g.sum)
      out = [] #: Array[Integer]
      g.each(:diagonal) { |e| out << e }
      assert_equal([1, 4], out)
    end

    def test_three_value_block
      out = [] #: Array[String]
      Grid.new([[5, 6], [7, 8]]).each_with_index { |e, i, j| out << "#{e}@#{i},#{j}" }
      assert_equal(["5@0,0", "6@0,1", "7@1,0", "8@1,1"], out)
    end

    def test_or_assignment_hoists
      g = Grid.new([[1, 2]])
      assert_equal("3", g.pick(0))
      assert_equal("none", g.pick(5))
    end

    def test_self_in_tuple
      g = Grid.new([[1]])
      pr = g.pair_with(2)
      assert(pr[0].equal?(g))
      assert_equal(2, pr[1])
    end

    def test_unary_plus
      assert_equal(3, +3)
      x = -2.5
      assert_in_delta(-2.5, +x)
      assert_equal(Rational(1, 2), +Rational(1, 2))
      assert_equal(Complex(1, 2), +Complex(1, 2))
    end
  end
end

# Matrix's other shapes (decision 414): `x.to_enum(:each, arg)`, a yield whose value Array.new's block takes, transpose of
# untyped rows, initialize_copy's super.
module EnumeratorTests
  class Sheet
    include Enumerable #[Integer]

    #: (Array[Array[Integer]]) -> void
    def initialize(rows)
      @rows = rows
    end

    #: (?Symbol) ?{ (Integer) -> void } -> untyped
    def each(which = :all)
      return to_enum(:each, which) unless block_given?

      @rows.each_with_index do |row, i|
        row.each_with_index { |e, j| yield e if which == :all || i == j }
      end
      self
    end

    #: (Integer) { (Integer, Integer) -> Integer } -> Array[Array[Integer]]
    def self.build(n)
      Array.new(n) { |i| Array.new(n) { |j| yield i, j } }
    end

    #: () -> Array[Array[Integer]]
    def rows = @rows

    private

    #: (Sheet) -> void
    def initialize_copy(other)
      super
      @rows = @rows.map(&:dup)
    end
  end

  class SheetTest < Minitest::Test
    def test_to_enum_on_receiver
      s = Sheet.new([[1, 2], [3, 4]])
      assert_equal([1, 4], s.to_enum(:each, :diagonal).to_a)
      assert_equal([1, 2, 3, 4], s.enum_for(:each).to_a)
    end

    def test_yield_value_in_array_new
      assert_equal([[0, 1], [10, 11]], Sheet.build(2) { |i, j| (i * 10) + j })
    end

    def test_transpose_untyped
      rows = [[1, "a"], [2, "b"]] #: Array[untyped]
      assert_equal([[1, 2], ["a", "b"]], rows.transpose)
    end

    def test_initialize_copy_super
      s = Sheet.new([[1, 2]])
      d = s.dup
      d.rows[0][0] = 9
      assert_equal(1, s.rows[0][0])
      assert_equal(9, d.rows[0][0])
    end
  end
end

# More of matrix's (decision 414): destructuring through to_ary, alias Methods equal, Numeric's long names.
module EnumeratorTests
  class Trio
    #: () -> [Integer, String, Symbol]
    def to_ary = [1, "b", :c]

    #: () -> Integer
    def det = 1
    alias determinant det

    #: (?Symbol) ?{ (Integer) -> Integer } -> Array[Integer]
    def collect(which = :all, &block)
      return [which.size] unless block

      [1, 2].map(&block)
    end
    alias map collect
  end

  class TrioTest < Minitest::Test
    def test_destructure_to_ary
      a, b, c = Trio.new
      assert_equal([1, "b", :c], [a, b, c])
      x, *ys = Trio.new
      assert_equal(1, x)
      assert_equal(["b", :c], ys)
    end

    def test_alias_methods_equal
      t = Trio.new
      assert(t.method(:det) == t.method(:determinant))
      assert(Trio.instance_method(:det) == Trio.instance_method(:determinant))
      refute(t.method(:det) == Trio.new.method(:det))
      assert(Trio.instance_method(:collect) == Trio.instance_method(:map))
    end

    def test_numeric_long_names
      assert_equal([3, 0, 3, [3, 0]], [3.real, 3.imaginary, 3.conjugate, 3.rectangular])
      assert_equal([2.5, 0, 2.5, [2.5, 0]], [2.5.real, 2.5.imaginary, 2.5.conjugate, 2.5.rectangular])
      r = Rational(1, 2)
      assert_equal([r, 0, r, [r, 0]], [r.real, r.imaginary, r.conjugate, r.rectangular])
    end
  end

  # An Enumerable includer whose each forwards its rest and block to a container (regexp_parser's Subexpression):
  # Enumerable's slot passes no arguments, so the adapter drops the rest.
  class RestForwarded
    include Enumerable #[Integer]

    #: (Array[Integer]) -> void
    def initialize(items)
      @items = items
    end

    #: (*untyped) { (Integer) -> void } -> void
    def each(*args, &block)
      @items.each(*args, &block)
    end

    #: () -> Hash[Symbol, Integer]
    def to_h = { size: @items.size }
  end

  class RestForwardedSub < RestForwarded
    #: () -> Array[Integer]
    def first_two = take(2)
  end

  class EachRestForwardTest < Minitest::Test
    def test_enumerable_through_rest_each
      s = RestForwardedSub.new([3, 1, 2])
      assert_equal([6, 2, 4], s.map { |x| x * 2 })
      assert_equal([1, 2, 3], s.sort)
      assert_equal({ size: 3 }, s.to_h)
      assert_equal([3, 1], s.first_two)
      assert_equal([[3, 0], [1, 1], [2, 2]], s.each_with_index.to_a)
      assert_equal([3, 1], s.select(&:odd?))
    end
  end

  class EnumProductTest < Minitest::Test
    def test_product
      enum = Enumerator::Product.new([1, 2], [:a, :b])
      assert_equal [[1, :a], [1, :b], [2, :a], [2, :b]], enum.to_a
      seconds = []
      enum.each { |_x, y| seconds << y }
      assert_equal %i[a b a b], seconds
      assert_equal "#<Enumerator::Product: [[1, 2], [:a, :b]]>", enum.inspect
      assert_equal 4, enum.size
      assert_equal 24, Enumerator::Product.new(1..2, 1..3, 1..4).size
      assert_equal [[]], Enumerator.product.to_a
      assert_equal [], Enumerator::Product.new([1], []).to_a
    end

    def test_product_endless_and_consuming
      e = Enumerator.product(1.., %w[A B])
      assert_equal [[1, "A"], [1, "B"], [2, "A"]], e.first(3)
      assert_equal Float::INFINITY, e.size
      a = [1, 2, 3]
      i = 0
      once = Enumerator.new do |y|
        while i < a.size
          y << a[i]
          i += 1
        end
      end
      assert_equal [["a", 1], ["a", 2], ["a", 3]], Enumerator.product(%w[a b], once).to_a
    end
  end
end

module EnumeratorTests
  class FrozenEnumeratorTest < Minitest::Test
    def frozen_message
      yield
      "nothing raised"
    rescue StandardError => e
      "#{e.class}: #{e.message}"
    end

    def test_a_frozen_one_keeps_its_place
      e = [1, 2].each.freeze
      msg = "FrozenError: can't modify frozen Enumerator: #<Enumerator: [1, 2]:each>"
      assert_equal [msg] * 3, [frozen_message { e.next }, frozen_message { e.peek }, frozen_message { e.rewind }]
      assert_equal [true, false, [1, 2]], [e.frozen?, e.dup.frozen?, e.to_a]
    end

    def test_a_copy_has_its_own_place
      e = [1, 2].each
      f = e.dup
      assert_equal [1, 2, 1], [e.next, e.next, f.next]
      assert_equal "TypeError: can't copy execution context", frozen_message { e.dup }
    end
  end

  # An Enumerator only the run knows: its wrappers are compiled for the program's own element types, and once for the rest
  # (what each_slice of one answers here); decision 302.
  class UntypedEnumeratorTest < Minitest::Test
    #: (untyped) -> untyped
    def untyped(x) = x

    def ask(x, name, *args, &blk) = x.public_send(name, *args, &blk)

    def answers(x, names, *args)
      names.map do |m|
        x.public_send(m, *args)
      rescue StandardError => e
        e.class
      end
    end

    # what each block saw and what the call answered, the receiver as :self
    def seen(x, names, *args)
      names.map do |m|
        got = []
        out = x.public_send(m, *args) { |a| got << a; got.size.even? }
        [m, got, out.equal?(x) ? :self : out]
      end
    end

    WHOLE = %i[to_a entries first count sort min max uniq sum inspect].freeze
    COUNTED = %i[first take drop max min].freeze
    BLOCKS = %i[count detect find drop_while select filter find_all find_index none? one? any? all? reject take_while].freeze

    def test_slices_without_a_block
      [1..5, [1, 2, 3, 4, 5].each].each do |r|
        x = untyped(r)
        slices = x.each_slice(2)
        assert_equal [[1, 2], [3, 4], [5]], slices.to_a
        assert_equal [[1, 2], [2, 3], [3, 4], [4, 5]], x.each_cons(2).to_a
        assert_equal [3, [1, 2], [[3, 4], [5]]], [slices.count, slices.first, slices.drop(1)]
        assert_equal [[1, 0], [2, 1]], x.each_with_index.to_a.first(2)
        assert_equal [1, 2, 3, 4, 5, 1, 2], x.cycle.first(7)
        assert_equal 10, x.cycle(2).count
      end
    end

    def test_whole_answers
      [[3, 1, 2].each, %w[b a c].each, [0.1, 0.2, 0.3].each, [1, nil].each, [[2, 1], [1, 2]].each, %w[x y].each_with_index].each do |e|
        plain = e.to_a
        x = untyped(e)
        assert_equal plain, x.to_a
        assert_equal [plain.first, plain.size, plain], answers(x, %i[first count entries])
        assert_equal [plain.first(1), plain.first(1), plain.drop(1)], answers(x, %i[first take drop], 1)
      end
    end

    def test_slices_answer_as_arrays
      x = untyped([3, 1, 2, 4].each).each_slice(2)
      assert_equal [[[3, 1], [2, 4]], [[3, 1], [2, 4]], [3, 1], 2, [[2, 4], [3, 1]], [2, 4], [3, 1], [[3, 1], [2, 4]], TypeError, "#<Enumerator: #<Enumerator: [3, 1, 2, 4]:each>:each_slice(2)>"], answers(x, WHOLE)
      assert_equal [[[3, 1]], [[3, 1]], [[2, 4]], [[3, 1]], [[2, 4]]], answers(x, COUNTED, 1)
      assert_equal [TypeError] * 5, answers(x, COUNTED, "a")
      y = untyped([1, 2].each).each_with_index.each_slice(1)
      assert_equal [[[1, 0]], [[2, 1]]], y.to_a
    end

    def test_blocks
      a = [1, 2, 3]
      [a.each, a.each_slice(1), (1..3).each_cons(1)].each do |e|
        plain = e.to_a
        assert_equal seen(plain, BLOCKS), seen(untyped(e), BLOCKS)
      end
    end

    def test_a_condition_takes_any_value
      x = untyped([1, 2, 3].each)
      assert_equal [[3, 1, [], 0], [0, nil, [1, 2, 3], nil]], [1, nil].map { |v| %i[count find drop_while find_index].map { |m| ask(x, m) { v } } }
    end
  end

  class ValueTest < Minitest::Test
    #: () { (Integer) -> void } -> void
    def feed
      yield 1
    end

    def test_new_answers_its_block
      e = Enumerator.new { |y| y << 1; :done } # rubocop:disable Style/Semicolon
      got = e.each { |x| x }
      assert_equal :done, got
      assert_equal 1, e.next
      err = assert_raises(StopIteration) { e.next }
      assert_equal :done, err.result
      assert_equal([1], Enumerator.new { |y| feed { |x| y << x } }.to_a) # its last statement has no value here
    end

    def test_blockless_forms
      r = [1, 2, 3].reverse_each
      assert_instance_of Enumerator, r
      assert_equal "#<Enumerator: [1, 2, 3]:reverse_each>", r.inspect
      assert_equal [[3, 2, 1], 3, 3], [r.to_a, r.size, r.next]
      assert_equal "#<Enumerator: 1..3:reverse_each>", (1..3).reverse_each.inspect
      assert_equal ["#<Enumerator: [1]:cycle(2)>", "#<Enumerator: [1]:cycle>"], [[1].cycle(2).inspect, [1].cycle.inspect]
      assert_equal [1, 2, 1, 2], [1, 2].cycle(2).to_a
      assert_equal [1, 2, 1], [1, 2].cycle.first(3)
      assert_match(/\A#<Enumerator:0x[0-9a-f]+>\z/, [1].each.to_s)
      assert_match(/\A#<Enumerator::Lazy:0x[0-9a-f]+>\z/, "#{[1].lazy}")
    end

    def test_sizes
      assert_equal [2, 1], [[1, 2].each_with_index.size, [1].reverse_each.size]
      h = { a: 1 }
      assert_equal [1, 1, 1], [h.each.size, h.each_key.size, h.each_value.size]
      assert_equal [3, 2, 1], [(1..3).each.size, "\u00e9".each_byte.size, "\u00e9".each_codepoint.size]
    end
  end

  # A method that answers an Enumerator of itself without a block: a top-level def, a private and a singleton method.
  class ToEnumSelfTest < Minitest::Test
    class Bag
      def initialize(a) = @a = a

      def all = each_kept.to_a

      def each
        return to_enum(:each) unless block_given?

        @a.each { |x| yield x }
      end

      def self.each_key_of(n)
        return to_enum(:each_key_of, n) unless block_given?

        n.times { |i| yield i.to_s }
      end

      def self.each_form(a, b = 2, *r, k: 3)
        return to_enum(__method__, a, b, *r, k: k) unless block_given?

        yield [a, b, r, k]
      end

      private

      def each_kept
        return to_enum(:each_kept) unless block_given?

        @a.each { |x| yield x if x > 1 }
      end
    end

    def test_top_level
      seen = [] #: Array[Integer]
      enumerator_each_n(3) { |x| seen << x }
      assert_equal [[0, 1, 2], [0, 1, 2]], [seen, enumerator_each_n(3).to_a]
      assert_equal [0, 2, 4], enumerator_each_n(3).map { |x| x * 2 }
      assert_equal [[1, 2], [3, 4]], enumerator_pairs.to_a
      assert_equal [[1, 2, 3], [1, 5, 9]], [enumerator_opts(1).to_a, enumerator_opts(1, 5, k: 9).to_a]
      assert_equal [1, 2], enumerator_rest(1, 2).to_a
      assert_equal %w[A B], enumerator_words("a b").map(&:upcase)
    end

    # Without a block the call is the Enumerator, whatever the rest of the body answers (here n).
    def test_blockless_call
      e = enumerator_times(3)
      assert_equal [0, 1, 3], [e.next, e.next, e.size]
      assert_equal 4, enumerator_times(4) {}
      assert_equal 1, Bag.new([1, 2]).each.next
    end

    def test_methods
      assert_equal [2, 3], Bag.new([1, 2, 3]).all
      assert_equal %w[0 1], Bag.each_key_of(2).to_a
      assert_equal [[1, 2, [], 3]], Bag.each_form(1).to_a
      assert_equal [[1, 5, [6], 7]], Bag.each_form(1, 5, 6, k: 7).to_a
    end
  end
end

module EnumeratorTests
  # `y.yield a, b` feeds one element of both values.
  class YielderValuesTest < Minitest::Test
    def pairs
      Enumerator.new do |y|
        y.yield 1, 2
        y.yield 3, 4
      end
    end

    def test_pairs
      e = Enumerator.new do |y|
        y.yield "a", 1
        y.yield "b", 2
      end
      assert_equal [[["a", 1], ["b", 2]], ["a", 1], ["a1", "b2"]], [e.to_a, e.next, e.map { |a, b| "#{a}#{b}" }]
      seen = []
      e.each { |x| seen << x }
      assert_equal [%w[a b], [["b", 2]]], [seen, e.select { |x| x[1] == 2 }]
      g = pairs
      assert_equal [{ 1 => 2, 3 => 4 }, [2, 12]], [g.to_h, g.lazy.map { |a, b| a * b }.to_a]
    end

    def test_mixed_counts
      e = Enumerator.new do |y|
        y.yield 1
        y.yield 1, "a"
        y.yield
        y << 2
      end
      assert_equal [1, [1, "a"], nil, 2], e.to_a
    end
  end

  # Enumerator.produce, Enumerator::Chain and sizes without an end (decision 637).
  class MadeEnumeratorsTest < Minitest::Test
    Node = Struct.new(:name, :up)

    def test_produce
      assert_equal [1, 2, 4, 8], Enumerator.produce(1) { |x| x * 2 }.take(4)
      assert_equal [0, 1, 1, 2, 3], Enumerator.produce([0, 1]) { |a, b| [b, a + b] }.take(5).map(&:first)
      assert_equal %w[a b c], Enumerator.produce("a", &:succ).take(3)
      assert_equal [3, 3], Enumerator.produce { 3 }.first(2)
      assert_equal 3, Enumerator.produce(1, size: 3) { |x| x + 1 }.size
      leaf = Node.new("leaf", Node.new("mid", Node.new("root", nil)))
      assert_equal %w[leaf mid root], Enumerator.produce(leaf) { |n| n.up || raise(StopIteration) }.map(&:name)
    end

    def test_produce_stops_and_raises
      e = Enumerator.produce(10) { |x| x > 11 ? raise(StopIteration) : x + 1 }
      assert_equal [10, 11, 12], e.to_a
      assert_equal [10, 11], [e.next, e.next]
      assert_raises(ArgumentError) { Enumerator.produce(1) { |_| raise ArgumentError, "no" }.to_a }
    end

    def test_chain
      c = [1, 2].each + [3]
      assert_equal [1, 2, 3], c.to_a
      assert_equal 3, c.size
      assert_equal Enumerator::Chain, c.class
      assert_equal "#<Enumerator::Chain: [#<Enumerator: [1, 2]:each>, [3]]>", c.inspect
      assert_equal [1, 2, 3], ([1].each + [2].each + [3]).to_a
      assert_equal [1, 2, 3, 4, 5], [1, 2].chain([3], [4, 5]).to_a
      assert_equal [1, 2, 3, 4], [1, 2].chain(3..4).to_a
      assert_equal [1, 2, 3, 4], (1..2).chain([3].each).chain([4]).to_a
      assert_equal [1, 2, 3, 4, 5], ([1, 2].each + (3..)).first(5)
    end

    def test_endless_sizes
      assert_equal Float::INFINITY, [1, 2].cycle.size
      assert_equal 6, [1, 2].cycle(3).size
      assert_equal 0, [1].first(0).cycle.size
      c = [1, 2].cycle
      assert_equal Float::INFINITY, c.size
      assert_equal Float::INFINITY, loop.size
      assert_equal Float::INFINITY, 1.step.size
      assert_equal 4, 1.step(10, 3).size
      assert_equal Float::INFINITY, (1..).size
      assert_equal Float::INFINITY, (1..Float::INFINITY).each_slice(2).size
      assert_equal Float::INFINITY, Enumerator.new(Float::INFINITY) { |y| y << 1 }.size
      assert_equal Float::INFINITY, Enumerator.produce(1, &:succ).size
      assert_equal 10, (1..10).size
    end

    def test_combinations_are_enumerators
      e = [1, 2, 3].combination(2)
      assert_equal "#<Enumerator: [1, 2, 3]:combination(2)>", e.inspect
      assert_equal 3, e.size
      assert_equal [[1, 2], [1, 3], [2, 3]], e.to_a
      assert_equal [1, 2], e.next
      assert_equal [3, 4, 5], [1, 2, 3].combination(2).map { |a, b| a + b }
      assert_equal 30, (1..60).to_a.combination(30).first&.size
      assert_equal [6, 6, 0, 1], [[1, 2, 3].permutation.size, [1, 2, 3].permutation(2).size, [1, 2, 3].combination(5).size, [1, 2, 3].combination(0).size]
      assert_equal [8, 4], [[1, 2].repeated_permutation(3).size, [1, 2].repeated_combination(3).size]
      assert_equal [[1, 2, 0], [1, 3, 1], [2, 3, 2]], [1, 2, 3].combination(2).with_index.map { |(a, b), i| [a, b, i] }
    end

    def test_slices_are_enumerators
      seen = []
      e = [1, 2, 4, 5, 7].chunk_while { |a, b| seen << a; b == a + 1 }
      assert_equal Enumerator, e.class
      assert_nil e.size
      assert_equal [], seen
      assert_equal [[1, 2], [4, 5], [7]], e.to_a
      assert_equal [[1, 2], [4], [6], [7]], [1, 2, 4, 6, 7].slice_after(&:even?).to_a
      assert_equal [[1], [2], [4], [6, 7]], [1, 2, 4, 6, 7].slice_before(&:even?).to_a
      assert_equal [[1], [2, 3]], [1, 2, 3].slice_when { |a, _| a == 1 }.to_a
      assert_equal [[false, [1]], [true, [2, 4]]], [1, 2, 4].chunk(&:even?).to_a
      assert_equal [[:a, [:a]], [:b, [:b]], [:_alone, [:_alone]]], [:a, :_separator, :b, :_alone].chunk { |x| x }.to_a
    end
  end

  # Blockless iterators and to_enum on typed and untyped receivers (decision 646).
  class BlocklessTest < Minitest::Test
    Pt = Struct.new(:x, :y)

    class Bag
      include Enumerable #[Integer]

      #: () { (Integer) -> void } -> void
      def each
        yield 1
        yield 2
      end

      #: (Integer) { (Integer) -> void } -> void
      def walk(n)
        n.times { |i| yield i }
      end

      def inspect = "Bag"
    end

    #: (untyped) -> untyped
    def u(x) = x

    def test_typed
      assert_equal [[1], [[1, 2]], [1, 2]], [Set[1].flat_map.to_a, { 1 => 2 }.collect.to_a, Bag.new.collect_concat.to_a]
      assert_equal "#<Enumerator: Bag:flat_map>", Bag.new.flat_map.inspect
      assert_equal [1, nil], [{ 1 => 2 }.collect.size, Bag.new.collect.size]
      assert_equal [[1], [1]], [[1, 2].take_while.to_a, [1, 2].drop_while.to_a]
    end

    def test_untyped
      assert_equal [[1], [[1, 2]], [1, 2], [1, 2]], [u([1]).collect.to_a, u({ 1 => 2 }).flat_map.to_a, u(Pt.new(1, 2)).collect_concat.to_a, u(1..2).flat_map.to_a]
    end

    def test_to_enum_typed
      assert_equal "#<Enumerator: [1]:each>", [1].to_enum.inspect
      assert_equal "#<Enumerator: Bag:walk(2)>", Bag.new.to_enum(:walk, 2).inspect
      assert_equal [[1, 2], [[1, 2]], [0, 1, 2]], [Pt.new(1, 2).to_enum.to_a, { 1 => 2 }.enum_for.to_a, 3.to_enum(:times).to_a]
      assert_equal "#<Enumerator: 1.5:each>", 1.5.to_enum.inspect
      assert_raises(NoMethodError) { "ab".to_enum.to_a }
    end

    def test_to_enum_untyped
      assert_equal [[1, 2], [0, 1, 2], [1, 2]], [u(Bag.new).to_enum.to_a, u(Bag.new).to_enum(:walk, 3).to_a, u([1, 2]).to_enum(:map).to_a]
      assert_equal [["a", "b"], 1, "#<Enumerator: :a:each>"], [u("ab").to_enum(:each_char).to_a, u(Bag.new).to_enum.next, u(:a).to_enum.inspect]
      assert_raises(NoMethodError) { u(5).enum_for.next }
    end
  end

  # A blockless iterator's value is an Enumerator to every test, held untyped too (decision 646).
  class BlocklessClassTest < Minitest::Test
    #: (untyped) -> untyped
    def u(x) = x

    #: (untyped) -> String
    def kind(x)
      case x
      when Hash then "Hash"
      when Enumerable then "Enumerable"
      else "other"
      end
    end

    def test_kinds
      all = [[1].flat_map, [1].map, [1].select, { 1 => 2 }.select, (1..2).flat_map, (1..2).collect, [1].filter_map, [1].each]
      assert_equal ["Enumerable"], all.map { |e| kind(e) }.uniq
      assert_equal [true], all.map { |e| e.is_a?(Enumerator) && Enumerable === e }.uniq
      assert_equal [false, "other"], [u(5).is_a?(Enumerator), kind(5)]
    end

    CountGiven = Struct.new(:x)

    def test_inspect_shows_the_count_given
      assert_equal "#<Enumerator: [1, 2]:each_cons(1.5)>", [1, 2].each_cons(1.5).inspect
      assert_equal "#<Enumerator: 1..3:each_slice(2.5)>", (1..3).each_slice(u(2.5)).inspect
      assert_equal "#<Enumerator: [1, 2]:each_slice(1.5)>", u([1, 2]).each_slice(1.5).inspect
      assert_equal "#<Enumerator: [1, 2]:permutation(1.5)>", [1, 2].permutation(1.5).inspect
      made = u(CountGiven.new(1))
      assert_equal ["each_cons(1.5)", "each_slice(2.5)", "cycle(2.5)", "each_cons(2)"],
                   [made.each_cons(1.5), made.each_slice(u(2.5)), made.cycle(2.5), made.each_cons(2)].map { |e| e.inspect[/\w+\([\d.]+\)>\z/].to_s.chomp(">") }
      assert_equal [[1], [2]], [1, 2].each_cons(1.5).to_a
      assert_raises(ArgumentError) { [1].each_slice(-2.5) }
    end

    def test_core_subclasses
      assert_equal [true, true, true], [u([1].lazy).is_a?(Enumerator), [1].lazy.is_a?(Enumerator), u(1.step(5)).is_a?(Enumerator)]
      assert_equal [true, true, false], [u(SizedQueue.new(1)).is_a?(Queue), u(Queue.new).is_a?(Queue), u(Queue.new).is_a?(SizedQueue)]
    end

    def test_narrowed
      e = u([1, 2].each)
      got = case e
            when Enumerator then e.with_index.to_a
            end
      assert_equal [[1, 0], [2, 1]], got
      assert_equal 1, e.next if e.is_a?(Enumerator)
    end

    def test_select_without_a_block_paired_with_its_index
      assert_equal [["bb", 1], ["a", 0]], %w[a bb].select.each_with_index.sort_by { |_, i| -i }
    end
  end
end
