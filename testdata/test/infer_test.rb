# rbs_inline: enabled

require "minitest/autorun"

# Parameter types from use (#56, decision 146): no annotation on these
# defs, lambdas or blocks; each takes its types from the calls the
# program makes.

def infer_twice(x) = x * 2
def infer_bigger(e) = e.select { |x| x > 1 }

def infer_kwrest_size(**opts) = opts.size

# an Array of Hash literals whose values mix classes: the parameter is Array[Hash[Symbol, untyped]], so its block compiles (decision 447)
def infer_mixed_rows(items)
  out = []
  items.each_with_index { |x, i| out << "#{i}:#{x[:title]}:#{x[:price] * 2}" }
  out
end

def infer_mixed_opts(o)
  o.map { |k, v| "#{k}=#{v}" }
end

# a parameter fed only by to_s, nil?, ==, is_a? or hash of an untyped value takes String, Boolean or Integer (decision 516)
#: (untyped) -> untyped
def infer_opaque(o) = o

# A pair whose first element a def below types: the destructured source reaches infer_pair_text typed (decision 523).
def infer_pair_loop(text)
  seen = []
  seen << infer_opaque(text)
  [infer_pair_make(text), seen.flatten]
end

# A Hash read by a def before the one that fills it, its pairs sorted, and an is_a? that splits a union (decisions 524, 525).
def infer_book_line(name, size) = "#{name.upcase}=#{size + 1}"
def infer_split(flag)
  v = flag ? 1 : "s"
  v.is_a?(String) ? infer_book_shout(v) : infer_book_half(v)
end

def infer_book_shout(text) = text.upcase
def infer_book_half(n) = n / 2

def infer_pair_text(src) = src.upcase
def infer_pair_make(text) = "#{text}!"
def infer_shout(s) = s.upcase + "!"
def infer_yes(b) = b ? "yes" : "no"
def infer_bucket(h) = h.is_a?(Integer)

#: (Integer, ?Integer, ?Integer) -> Array[Integer]
def infer_three(a, b = 10, c = 20) = [a, b, c]

module InferTests
  # a Hash read before it is filled (decision 524)
  class Book
    def initialize = @by_name = {}

    def copy_into(other)
      @by_name.each { |name, size| other.add(name, size) }
      other
    end

    def sorted! = (@by_name = @by_name.sort_by { |name, _size| name }.to_h) && self
    def add(name, size) = @by_name[name] = size
    def lines = @by_name.map { |name, size| infer_book_line(name, size) }
  end

  class FallbackBlock
    def run(&blk) = blk.call(1, 2)
    def maybe(&blk) = blk ? blk.call(5) : :none
  end

  class FallbackBase
    include Enumerable
  end

  class FallbackKid < FallbackBase
    def each
      yield 1
      yield 2
    end
  end

  class FallbackFeed
    def each
      out = [] #: Array[untyped]
      out << yield
      out << yield
      out
    end
  end

  class FallbackPairs
    include Enumerable

    def each
      yield [:a, 1]
      yield [:b, 2]
    end
  end

  class FallbackCmp
    attr_reader :n

    def initialize(n) = @n = n
    def <=>(other) = n <=> other.n
  end
end

def infer_chain(y) = infer_twice(y) + 1
def infer_label(v, prefix = "n=") = "#{prefix}#{v}"
def infer_maybe(z) = z.nil? ? "none" : z.to_s
def infer_kw(a:, b: 10) = a + b

module InferTests
  class Numerous
    include Enumerable

    def initialize(*list)
      @list = list.empty? ? [2, 5, 3, 6, 1, 4] : list
    end

    def each
      @list.each { |i| yield i }
    end
  end

  class Pairs
    def initialize(names)
      @names = names
    end

    def each_pair
      @names.each_with_index { |n, i| yield i, n }
    end

    def first_or(fallback)
      return fallback unless block_given?

      yield @names.first
      fallback
    end
  end

  class Shape
    def initialize(sides) = (@sides = sides)
    def sides = @sides
  end

  class Square < Shape
    def initialize = super(4)
  end

  class Walker
    #: () { (Integer) -> void } -> void
    def walk
      yield 1
    end
  end

  class BlockWalker < Walker
    def walk(&blk) # an unannotated override with a &block takes Walker#walk's signature
      blk.call(2)
    end
  end

  class InferTest < Minitest::Test
    def test_method_params
      assert_equal [41, "n=3", "x:4", "none", "5"], [infer_chain(20), infer_label(3), infer_label(4, "x:"), infer_maybe(nil), infer_maybe(5)]
      assert_equal [11, 3], [infer_kw(a: 1), infer_kw(a: 1, b: 2)]
      assert_equal [3, 4], [Shape.new(3).sides, Square.new.sides]
      walked = [] #: Array[Integer]
      BlockWalker.new.walk { |i| walked << i }
      assert_equal [2], walked
    end

    def test_enumerable_from_each
      assert_equal [[1, 2, 3, 4, 5, 6], [30, 10], 1, 21], [Numerous.new.sort, Numerous.new(3, 1).map { |x| x * 10 }, Numerous.new.min, Numerous.new.sum]
    end

    def test_block_from_yield
      out = [] #: Array[String]
      Pairs.new(%w[a b]).each_pair { |i, n| out << "#{i}#{n}" }
      assert_equal %w[0a 1b], out
      seen = [] #: Array[String?]
      assert_equal [7, 8], [Pairs.new(["z"]).first_or(7), Pairs.new(["q"]).first_or(8) { |s| seen << s }]
      assert_equal ["q"], seen
    end

    def test_lambda_params
      add = ->(a, b) { a + b }
      shout = lambda { |s| s.upcase }
      double = proc { |x| x * 2 }
      assert_equal [3, 7, 11, "HI", [2, 4]], [add.call(1, 2), add.(3, 4), add[5, 6], shout.call("hi"), [1, 2].map(&double)]
    end

    # A *rest lambda is a Go variadic func: each call passes any count past
    # the leading params, and the rest's element joins them (decision 152).
    def test_variadic_lambda
      fmt = ->f, *args { f % args }
      assert_equal ["1", "1 2", "1.5 x"], [fmt.call("%d", 1), fmt.("%d %d", 1, 2), fmt["%.1f %s", 1.5, "x"]]
      assert_equal "3-a", ->f, *args { f % args }.call("%d-%s", 3, "a")
      total = ->(*xs) { xs.sum }
      assert_equal [6, 0, -1, -2], [total.call(1, 2, 3), total.call, total.arity, fmt.arity]
      first = ->(a, *) { a }
      assert_equal 1, first.call(1, 2, 3)
    end

    def test_block_on_a_parameter_its_call_types
      take = ->e { e.reject { |x| x > 1 } }
      assert_equal [[2, 3], [1]], [infer_bigger([1, 2, 3]), take.call([1, 2, 3])]
    end

    def test_untyped_fallbacks
      r = InferTests::FallbackBlock.new
      sorted = [3, 1, 2].map { |i| InferTests::FallbackCmp.send(:new, i) }.sort.map(&:n)
      assert_equal ["a", "a"], InferTests::FallbackFeed.new.each { "a" }
      assert_equal [3, 10, :none, [2, 4], [1, 2, 3]], [r.run { |a, b| a + b }, r.maybe { |x| x * 2 }, r.maybe, InferTests::FallbackKid.new.map { |x| x * 2 }, sorted]
    end

    def test_enumerable_to_h_and_unannotated_kwrest
      assert_equal [{ a: 1, b: 2 }, 2, 0], [InferTests::FallbackPairs.new.to_h, infer_kwrest_size(x: 1, y: 2), infer_kwrest_size]
    end

    def test_splat_into_positional_parameters
      xs = [1, 2]
      e = assert_raises(ArgumentError) { infer_three(*[]) }
      assert_equal [[1, 2, 20], [0, 5, 20], [7, 10, 20], "wrong number of arguments (given 0, expected 1..3)"],
                   [infer_three(*xs), infer_three(0, *[5]), infer_three(*[7]), e.message]
    end
  end

  # An unannotated initialize inherits its parent's signature only when its super passes its own parameters through
  # (decision 286): Imm's `name` is a String, not the parent's Ev.
  class InitEv
    #: (String) -> void
    def initialize(name)
      @name = name
    end

    def label = "ev #{@name}"
  end

  class InitBase
    #: (InitEv) -> void
    def initialize(ev)
      @ev = ev
    end

    def label = @ev.label
  end

  class InitImm < InitBase
    def initialize(name)
      super(InitEv.new(name))
    end
  end

  class InitPass < InitBase
    def initialize(ev)
      super(ev)
    end
  end

  class OwnRetNilQ
    def nil? = :no
  end

  class OwnRetToS
    def to_s = :sym
  end

  class OwnRetFits # body fits the inherited bool: keeps the inherited slot
    def frozen? = true
  end

  class OwnRetTree # to_s recurses through a helper: keeps the inherited String
    def initialize(v, kids) #: (Integer, Array[OwnRetTree]) -> void
      @v = v
      @kids = kids
    end

    def to_s = own_ret_render

    def own_ret_render = "#{@v}[#{@kids.map { |k| k.to_s }.join(",")}]"
  end

  class OverrideOwnRetTest < Minitest::Test
    def test_unrelated_override_does_not_break_nil_p
      x = [1, nil][1]
      assert_equal true, x.nil?
      assert_equal [false, true], [1, nil].map(&:nil?)
      assert_equal 1, [3, 1, 2].min_by { |v| v }
    end

    def test_override_returns_its_own_value
      assert_equal :no, OwnRetNilQ.new.nil?
      assert_equal :sym, OwnRetToS.new.to_s
      assert_equal true, OwnRetFits.new.frozen?
    end

    def test_recursive_override_keeps_inherited_return
      assert_equal "1[2[]]", OwnRetTree.new(1, [OwnRetTree.new(2, [])]).to_s
    end
  end

  class InitInheritTest < Minitest::Test
    def test_initialize_inherits_only_through_a_passing_super
      assert_equal ["ev x", "ev y"], [InitImm.new("x").label, InitPass.new(InitEv.new("y")).label]
    end
  end

  # Decision 307: nil-initialized links, a stored &block and an includer-only self call all type statically.
  module LinkMerge
    def link_merge_all(first)
      acc = first
      cur = first&.sibling
      while cur
        nxt = cur.sibling
        acc = meld(acc, cur)
        cur = nxt
      end
      acc
    end
  end

  class LinkNode
    attr_accessor :val, :child, :sibling

    def initialize(val)
      @val = val
      @child = nil
      @sibling = nil
    end
  end

  class LinkName
    attr_accessor :name, :child, :sibling

    def initialize(name)
      @name = name
      @child = nil
      @sibling = nil
    end
  end

  class LinkHeap
    include LinkMerge

    def initialize(&block)
      @root = nil
      @nodes = {}
      @order = block || :<=.to_proc
    end

    def push(v)
      n = LinkNode.new(v)
      @nodes[v] = n
      @root = @root ? meld(@root, n) : n
      self
    end

    def meld(a, b)
      if @order[a.val, b.val]
        b.sibling = a.child
        a.child = b
        a
      else
        a.sibling = b.child
        b.child = a
        b
      end
    end

    def node(v) = @nodes[v]

    def pop
      r = @root
      return nil unless r

      @nodes.delete(r.val)
      @root = link_merge_all(r.child)
      r.val
    end
  end

  class LinkNames
    include LinkMerge

    def initialize
      @root = nil
    end

    def push(s)
      n = LinkName.new(s)
      @root = @root ? meld(@root, n) : n
      self
    end

    def meld(a, b)
      if a.name.length <= b.name.length
        b.sibling = a.child
        a.child = b
        a
      else
        a.sibling = b.child
        b.child = a
        b
      end
    end

    def pop
      r = @root
      return nil unless r

      @root = link_merge_all(r.child)
      r.name
    end
  end

  class LinkTest < Minitest::Test
    def test_nil_links_typed_by_their_nodes
      h = LinkHeap.new
      [5, 3, 8, 1, 9, 2].each { |x| h.push(x) }
      assert_equal 8, h.node(8)&.val
      out = [] #: Array[Integer]
      while (x = h.pop)
        out << x
      end
      assert_equal [1, 2, 3, 5, 8, 9], out
      assert_nil h.node(8)
      d = LinkHeap.new { |a, b| a >= b }
      [5, 3, 8].each { |x| d.push(x) }
      assert_equal [8, 5], [d.pop, d.pop]
      n = LinkNames.new
      %w[ccc a bb].each { |w| n.push(w) }
      assert_equal ["a", "bb", "ccc", nil], [n.pop, n.pop, n.pop, n.pop]
    end
  end

  # Decisions 355-357: recursion, a nil-initialized tree typed in a branch, and call-survivor narrowing, all against MRI.
  class RecNode
    attr_accessor :key, :left, :right

    def initialize(key, left, right)
      @key = key
      @left = left
      @right = right
    end
  end

  class RecTree
    def initialize
      @root = nil
      @size = 0
    end

    def empty_p = @root.nil?

    def add(key)
      if empty_p
        @root = RecNode.new(key, nil, nil)
      else
        t = @root
        while true
          if key < t.key
            l = t.left
            if l.nil?
              t.left = RecNode.new(key, nil, nil)
              break
            end
            t = l
          else
            r = t.right
            if r.nil?
              t.right = RecNode.new(key, nil, nil)
              break
            end
            t = r
          end
        end
      end
      @size += 1
    end

    def leftmost
      t = @root
      return nil if t.nil?

      while true
        l = t.left
        break if l.nil?

        if l.key.even?
          t = l
          l = t.left
          break if l.nil?
        end
        t = l
      end
      t.key
    end

    def root_key = @root&.key
    def size = @size
  end

  class RecTest < Minitest::Test
    def test_recursive_returns
      assert_equal 120, infer_fact(5)
      assert_equal [true, false], [infer_even(10), infer_even(7)]
      assert_equal 2, infer_first_over([1, 2, 5, 3], 4)
      assert_equal 0, infer_first_over([1, 2], 4)
      assert_nil infer_first_over([], 4)
      t = infer_make_tree(3)
      assert_equal 15, infer_count_tree(t)
      assert_nil infer_make_tree(0).left
      assert_equal [nil, 5, nil, nil, 5], [infer_tri_a(0), infer_tri_a(1), infer_tri_a(2), infer_tri_a(3), infer_tri_a(4)]
    end

    def test_nil_initialized_tree_links
      t = RecTree.new
      assert_nil t.root_key
      [50, 30, 70, 20, 40, 10].each { |k| t.add(k) }
      assert_equal [50, 6], [t.root_key, t.size]
      assert_equal 10, t.leftmost
      a = RecLeaf.new(1)
      a.nxt = RecLeaf.new(2)
      a.nxt&.nxt = RecLeaf.new(3)
      assert_equal 6, a.sum
    end
  end

  class RecLeaf
    attr_accessor :val, :nxt

    def initialize(val)
      @val = val
      @nxt = nil
    end

    def sum
      s = @val
      t = @nxt
      while t
        s += t.val
        t = t.nxt
      end
      s
    end
  end
end

def infer_fact(n) = n <= 1 ? 1 : n * infer_fact(n - 1)

def infer_even(n)
  return true if n == 0

  infer_odd(n - 1)
end

def infer_odd(n)
  return false if n == 0

  infer_even(n - 1)
end

def infer_first_over(xs, i)
  return nil if xs.empty?
  return xs.size - 1 if xs.last > i

  infer_first_over(xs[0...-1], i) || 0
end

def infer_make_tree(depth)
  return InferTests::RecNode.new(depth, nil, nil) if depth == 0

  InferTests::RecNode.new(depth, infer_make_tree(depth - 1), infer_make_tree(depth - 1))
end

def infer_count_tree(node)
  return 1 if node.left.nil?

  1 + infer_count_tree(node.left) + infer_count_tree(node.right)
end

def infer_tri_a(n) = n <= 0 ? nil : infer_tri_b(n - 1)
def infer_tri_b(n) = n <= 0 ? 5 : infer_tri_c(n - 1)
def infer_tri_c(n) = n <= 0 ? nil : infer_tri_a(n - 1)

module InferTests
  class CycleBox
    def bump(x)
      (x ^ 1) + 1
    end
  end

  CyclePair = Struct.new(:a, :b)

  class CycleTest < Minitest::Test
    def test_param_typed_through_its_own_result
      box = CycleBox.new
      t = 0
      i = 0
      while i < 4
        t = box.bump(t + i)
        i += 1
      end
      assert_equal 10, t
      3.times { |k| t = box.bump(t + k) }
      assert_equal 15, t
    end

    def test_struct_members_from_new
      pr = CyclePair.new(1, "x")
      pr.a = pr.a + 2
      pr.b += "y"
      assert_equal [3, "xy"], [pr.a, pr.b]
      assert_equal "#<struct InferTests::CyclePair a=3, b=\"xy\">", pr.inspect
      assert_equal CyclePair.new(3, "xy"), pr
    end
  end

  # Decision 383: an ivar typed through a call whose parameter it types (`@root = meld(@root, n)`), and a class body's
  # unannotated `@levar = 1`.
  class IvCycNode
    attr_accessor :val, :child

    def initialize(val)
      @val = val
      @child = nil
    end
  end

  class IvCycHeap
    def initialize
      @root = nil
    end

    def push(v)
      @root = meld(@root, IvCycNode.new(v))
    end

    def meld(a, b)
      return b if a.nil?

      if b.val < a.val
        b.child = a
        b
      else
        a.child = b
        a
      end
    end

    def peek = @root&.val
  end

  class IvCycAcc
    def initialize
      @total = nil
    end

    def add(x) = @total = combine(@total, x)
    def combine(t, x) = t.nil? ? x : t + x
    def total = @total
  end

  class IvCycPing
    def initialize
      @a = nil
      @b = nil
    end

    def step(x)
      @a = left(@b, x)
      @b = right(@a)
    end

    def left(b, x) = b.nil? ? x : b + x
    def right(a) = a * 2
    def show = [@a, @b]
  end

  module IvCycLevar
    @levar = 3

    def self.get = @levar + 1
  end

  # liquid's ResourceLimits: counters `reset` sets from initialize, bumped through their attr writers (decision 394)
  class IvCycLimits
    attr_accessor :length, :score

    def initialize(max)
      @max = max
      reset
    end

    def reached? = @length > @max || @score > @max

    def reset
      @length = @score = 0
    end
  end

  class IvCycBody
    def initialize(nodes)
      @nodes = nodes
    end

    def render(limits, s)
      limits.score += @nodes.length
      limits.length += s.length
      limits.reached?
    end
  end

  class IvarCycleTest < Minitest::Test
    def test_ivar_typed_through_its_own_call
      h = IvCycHeap.new
      assert_nil h.peek
      [5, 3, 8].each { |x| h.push(x) }
      assert_equal 3, h.peek
      acc = IvCycAcc.new
      assert_nil acc.total
      [1, 2, 3].each { |x| acc.add(x) }
      assert_equal 6, acc.total
      pg = IvCycPing.new
      3.times { |i| pg.step(i) }
      assert_equal [4, 8], pg.show
    end

    def test_class_body_literal_ivar
      assert_equal 4, IvCycLevar.get
    end

    def test_ivar_typed_through_its_writer
      l = IvCycLimits.new(9)
      b = IvCycBody.new([1, 2])
      refute b.render(l, "abc")
      assert b.render(l, "defghij")
      assert_equal [10, 4], [l.length, l.score]
    end
  end
end

# An inferred `[]`/`{}` whose only veto is a possibly-nil read keeps its element type; the read is checked at run time
# (decision 440).
#: (Array[String], String) -> Integer
def infer_freq_plus(words, probe)
  freq = {}
  i = 0
  while i < words.length
    freq[words[i]] = i
    i += 1
  end
  100 + freq[probe]
end

module InferTests
  class NilReadBox
    def initialize
      @xs = []
      @xs << 1.5 << 2.5
    end

    #: (Float, Integer) -> bool
    def above?(x, i) = x > @xs[i]

    #: (Float, Integer) -> Float
    def plus(x, i) = x + @xs[i]

    #: (Integer) -> Float
    def bumped(i) = @xs[i] + 1.0
  end

  class NilReadTest < Minitest::Test
    def test_typed_ivar_reads
      b = NilReadBox.new
      assert b.above?(2.0, 0)
      refute b.above?(2.0, 1)
      assert_equal 4.0, b.plus(1.5, 1)
      assert_equal 2.5, b.bumped(0)
    end

    def test_typed_ivar_nil_read_raises
      b = NilReadBox.new
      begin
        b.above?(2.0, 7)
        flunk "no raise"
      rescue ArgumentError => e
        assert_equal ArgumentError, e.class
      end
      begin
        b.plus(2.0, 7)
        flunk "no raise"
      rescue TypeError => e
        assert_equal TypeError, e.class
      end
      begin
        b.bumped(7)
        flunk "no raise"
      rescue NoMethodError => e
        assert_equal NoMethodError, e.class
      end
    end

    def test_typed_local_nil_read
      assert_equal 101, infer_freq_plus(%w[a b c], "b")
      begin
        infer_freq_plus(%w[a b c], "z")
        flunk "no raise"
      rescue TypeError => e
        assert_equal TypeError, e.class
      end
    end
  end

  class ShadowSpan
    attr_reader :from, :to

    def initialize(from, to)
      @from = from
      @to = to
    end
  end

  class ShadowHolder
    attr_reader :range

    def initialize(range)
      @range = range
    end
  end

  # a class's own `Range = ShadowSpan` shadows core Range, as rubocop-ast's PrismCompiler does (decision 515)
  class ShadowBuilder
    Range = ShadowSpan

    def build(a, b) = ShadowHolder.new(Range.new(a, b))
  end

  class ShadowConstTest < Minitest::Test
    def test_constant_shadowing_a_core_class
      h = ShadowBuilder.new.build(1, 3)
      assert_equal [ShadowSpan, 1, 3], [h.range.class, h.range.from, h.range.to]
    end
  end

  class UniversalCallTest < Minitest::Test
    def test_universal_results_type_parameters
      v = infer_opaque("s")
      assert_equal ["S!", "no", "yes", "no", "yes", true], [infer_shout(v.to_s), infer_yes(v.nil?), infer_yes(v == "s"), infer_yes(v.is_a?(Integer)), infer_yes(v.kind_of?(String)), infer_bucket(v.hash)]
      assert_equal "yes", infer_yes(!infer_opaque(nil))
    end
  end

  class PairLiteralTest < Minitest::Test
    def test_pair_destructured_after_its_element_is_typed
      src, seen = infer_pair_loop("a")
      assert_equal ["A!", ["a"]], [infer_pair_text(src), seen]
    end
  end

  class OpenContainerTest < Minitest::Test
    def test_hash_read_before_it_is_filled
      book = Book.new
      book.add("b", 2)
      book.add("a", 1)
      assert_equal ["A=2", "B=3"], book.sorted!.copy_into(Book.new).lines
      assert_equal ["S", 0], [infer_split(false), infer_split(true)]
    end
  end

  class MixedLiteralTest < Minitest::Test
    def test_array_of_mixed_hashes
      assert_equal ["0:a:2", "1:b:4"], infer_mixed_rows([{ title: "a", price: 1 }, { title: "b", price: 2 }])
      assert_equal ["a=1", "b=s"], infer_mixed_opts({ a: 1, b: "s" })
    end
  end
end

# A container holding untyped reaches its callee as itself, not as a converted copy or a union missing a member (decision 526).
def infer_alias_store(h, k, v)
  h[k] = v
end

def infer_alias_push(xs, v)
  xs << v
end

def infer_alias_texts(xs)
  xs.map { |x| x.to_s }
end

module InferTests
  class AliasMark
  end

  class AliasBox
    attr_reader :items

    def initialize
      @items = []
      @items << 1
      @items << "s"
    end
  end

  class AliasArgTest < Minitest::Test
    def test_hash_written_through_a_parameter
      h = {}
      h["x"] = "str"
      h["y"] = AliasMark
      infer_alias_store(h, "z", AliasMark)
      infer_alias_store(h, "w", "late")
      assert_equal [4, "late"], [h.size, h["w"]]
      o = {}
      o[:a] = 1
      o[:b] = "s"
      infer_alias_store(o, :k, 1)
      infer_alias_store({ z: 2 }, :k, 3)
      assert_equal({ a: 1, b: "s", k: 1 }, o)
    end

    def test_ivar_array_written_through_a_parameter
      b = AliasBox.new
      infer_alias_push(b.items, 3)
      infer_alias_push([1, 2], 4)
      assert_equal [1, "s", 3], b.items
    end

    def test_untyped_element_reaches_a_union_parameter
      ys = []
      ys << 1
      ys << "two"
      ys << AliasMark
      assert_equal ["1", "s", "a", "2.5", ""], infer_alias_texts([1, "s", :a, 2.5, nil])
      assert_equal ["1", "two", "InferTests::AliasMark"], infer_alias_texts(ys)
    end
  end
end

# A rest param super(*list) leaves untyped keeps its untyped elements beside a literal's Integer (was a TypeError on :go; decision 536).
module InferTests
  class UntypedTwoVars
    def initialize(*list)
      ints = [1, 2].map { |i| i * 2 }
      @list = list.empty? ? ints : list
    end

    def to_a = @list
  end

  class UntypedTwoVarsKid < UntypedTwoVars
    def initialize(*list) = super(*list)
  end

  class UntypedNumerous
    include Enumerable

    def initialize(*list)
      @list = list.empty? ? [2, 5, 3, 6, 1, 4] : list
    end

    def each
      @list.each { |i| yield i }
    end
  end

  class UntypedCounter < UntypedNumerous
    def initialize(*list)
      super(*list)
      @calls = 0
    end
  end

  class UntypedIfWrite
    def initialize(*list)
      if list.empty?
        @list = [2, 5]
      else
        @list = list
      end
    end

    def to_a = @list
  end

  class UntypedLocal
    def initialize(*list)
      x = [1]
      x = list unless list.empty?
      @list = x
    end

    def to_a = @list
  end

  class UntypedOpts
    def initialize(**opts)
      @h = opts.empty? ? { a: 1 } : opts
    end

    def to_h = @h
  end

  class UntypedIfWriteKid < UntypedIfWrite
    def initialize(*list) = super(*list)
  end

  class UntypedLocalKid < UntypedLocal
    def initialize(*list) = super(*list)
  end

  class UntypedOptsKid < UntypedOpts
    def initialize(**opts) = super(**opts)
  end

  class UntypedRestTest < Minitest::Test
    def test_literal_branch_takes_the_untyped_rest
      assert_equal [3, 2, 1, :go], UntypedNumerous.new(3, 2, 1, :go).to_a
      assert_equal [1, 2, 3, 4, 5, 6], UntypedNumerous.new.sort
      assert_equal [1, :go], UntypedNumerous.new(3, 2, 1, :go).drop_while { |x| x != 1 }
      assert_equal [4, 5], UntypedCounter.new(4, 5).to_a
      assert_equal [[1, :d], [2, 4], [6]], [UntypedTwoVars.new(1, :d).to_a, UntypedTwoVars.new.to_a, UntypedTwoVarsKid.new(6).to_a]
    end

    def test_ivar_and_local_writes_take_the_untyped_rest
      assert_equal [[1, :a], [2, 5], [3]], [UntypedIfWrite.new(1, :a).to_a, UntypedIfWrite.new.to_a, UntypedIfWriteKid.new(3).to_a]
      assert_equal [[1, :c], [1], [5]], [UntypedLocal.new(1, :c).to_a, UntypedLocal.new.to_a, UntypedLocalKid.new(5).to_a]
      assert_equal [{ x: :y }, { a: 1 }, { z: 1 }], [UntypedOpts.new(x: :y).to_h, UntypedOpts.new.to_h, UntypedOptsKid.new(z: 1).to_h]
    end
  end
end

# Decision 355 (amended): a recursive method's iteration records each return without converting it to the candidate, so a
# mutual call's wider value (parse_list's Pair?) widens parse's join instead of failing against its first candidate.
module InferTests
  class MutNum
    attr_reader :n

    def initialize(n) = @n = n
  end

  class MutSym
    attr_reader :s

    def initialize(s) = @s = s
  end

  class MutPair
    attr_reader :head, :tail

    def initialize(h, t)
      @head = h
      @tail = t
    end
  end

  class MutReader
    def initialize(toks)
      @toks = toks
      @tp = 0
    end

    def parse
      t = @toks[@tp]
      @tp += 1
      return parse_list if t == "("
      return MutNum.new(t.to_i) if t =~ /\A\d/

      MutSym.new(t)
    end

    def parse_list
      if @toks[@tp] == ")"
        @tp += 1
        return nil
      end
      h = parse
      t = parse_list
      MutPair.new(h, t)
    end
  end

  class MutTypedPair
    attr_reader :head #: MutNum | MutTypedPair | nil
    attr_reader :tail #: MutTypedPair?

    #: (MutNum | MutTypedPair | nil, MutTypedPair?) -> void
    def initialize(h, t)
      @head = h
      @tail = t
    end
  end

  class MutTypedReader
    #: (Array[String]) -> void
    def initialize(toks)
      @toks = toks
      @tp = 0
    end

    def parse
      t = @toks[@tp]
      @tp += 1
      return parse_list if t == "("

      MutNum.new(t.to_i)
    end

    def parse_list
      if @toks[@tp] == ")"
        @tp += 1
        return nil
      end
      h = parse
      t = parse_list
      MutTypedPair.new(h, t)
    end
  end

  class MutTest < Minitest::Test
    def test_mutual_recursion_widens
      assert_equal "(a . (1 . ((b . ()) . (() . ()))))", infer_mut_show(MutReader.new(%w[( a 1 ( b ) ( ) )]).parse)
      assert_equal "7", infer_mut_show(MutReader.new(%w[7]).parse)
      v = MutTypedReader.new(%w[( 1 ( 2 ) )]).parse
      got = v.is_a?(MutTypedPair) ? [v.head.class, v.tail&.head.class, v.tail&.tail.nil?] : [v.class]
      assert_equal [MutNum, MutTypedPair, true], got
      assert_equal [MutNum, MutSym, MutNum], [infer_cyc_a(0).class, infer_cyc_a(2).class, infer_cyc_a(3).class]
    end
  end
end

def infer_mut_show(v)
  case v
  when InferTests::MutNum then v.n.to_s
  when InferTests::MutSym then v.s.to_s
  when InferTests::MutPair then "(" + infer_mut_show(v.head) + " . " + infer_mut_show(v.tail) + ")"
  else "()"
  end
end

def infer_cyc_a(n)
  return InferTests::MutNum.new(n) if n <= 0

  return infer_cyc_b(n - 1)
end

def infer_cyc_b(n)
  return infer_cyc_c(n)
end

def infer_cyc_c(n)
  return InferTests::MutSym.new("c") if n == 1

  return infer_cyc_a(n - 1)
end

# Array literals passed straight to one parameter give it their elements' class union, not Array[untyped] (decision 538).
module InferTests
  class LitNum
    attr_reader :v

    def initialize(v) = @v = v
  end

  class LitVar
    attr_reader :name

    def initialize(n) = @name = n
  end

  class LitSub
    attr_reader :l, :r

    def initialize(l, r)
      @l = l
      @r = r
    end
  end

  class LitCall
    attr_reader :name, :args

    def initialize(n, a)
      @name = n
      @args = a
    end
  end

  class LitFn
    attr_reader :params, :body

    def initialize(p, b)
      @params = p
      @body = b
    end
  end

  class LitInterp
    def initialize
      @fns = {} #: Hash[String, LitFn]
    end

    def define(name, fn) = @fns[name] = fn

    def visit(node, env)
      if node.is_a?(LitNum)
        node.v
      elsif node.is_a?(LitVar)
        env.fetch(node.name)
      elsif node.is_a?(LitSub)
        visit(node.l, env) - visit(node.r, env)
      elsif node.is_a?(LitCall)
        fn = @fns[node.name]
        frame = {}
        i = 0
        fn.params.each do |x|
          frame[x] = visit(node.args[i], env)
          i += 1
        end
        visit(fn.body, frame)
      else
        0
      end
    end
  end

  # one caller passes a local, not a literal: the parameter keeps the join it has today
  class LitBox
    attr_reader :xs

    def initialize(xs) = @xs = xs
  end

  class LitCell
    attr_reader :name, :args

    def initialize(n, a)
      @name = n
      @args = a
    end
  end

  class LitRunner
    attr_reader :seen

    def initialize = @seen = []

    def run(node)
      if node.is_a?(LitCell)
        @seen << node.name
        run(node.args[0])
      end
      0
    end
  end

  class FreshLiteralUnionTest < Minitest::Test
    def test_literals_of_two_classes_reach_one_parameter
      ip = LitInterp.new
      ip.define("dec", LitFn.new(["n"], LitSub.new(LitVar.new("n"), LitNum.new(1))))
      assert_equal 6, ip.visit(LitCall.new("dec", [LitSub.new(LitNum.new(9), LitNum.new(2))]), {})
      assert_equal 23, ip.visit(LitCall.new("dec", [LitNum.new(24)]), {})
      assert_equal(-1, ip.visit(LitCall.new("dec", [LitCall.new("dec", [LitNum.new(1)])]), {}))
    end

    def test_a_local_caller_keeps_the_join
      ys = [LitNum.new(1)]
      a = LitBox.new(ys)
      b = LitBox.new([LitVar.new("v")])
      assert_equal [1, "v"], [a.xs[0].v, b.xs[0].name]
    end

    def test_an_element_of_the_union_reaches_a_parameter_typed_by_another_caller
      r = LitRunner.new
      assert_equal 0, r.run(LitCell.new("outer", [LitCell.new("inner", [7])]))
      assert_equal %w[outer inner], r.seen
    end
  end
end

module InferTests
  class TuplePut
    def put(v) = (a = [1.0]; a[0] = v; a)
  end

  class TupleElemArgTest < Minitest::Test
    def test_tuple_element_receiver_types_the_parameter
      assert_equal [3.0], TuplePut.new.put(3.0)
      assert_equal ["s"], [TuplePut.new, 1][0].put("s")
      assert_equal ["f"], [TuplePut.new, 1].first.put("f")
      assert_equal ["l"], [1, TuplePut.new].last.put("l")
    end
  end
end

# What running the suite without its annotations found (decision 629).
module InferTests
  class HashCells
    def cell(h) = h[:a].to_s
    def cells(rows) = rows.map { |h| cell(h) }.join("|")
  end

  class StrippedTest < Minitest::Test
    # A union of Hashes of two value types where one of them is wanted: converted, not asserted.
    def test_hashes_of_two_value_types
      assert_equal "1|two", HashCells.new.cells([{ a: 1, b: "x" }, { a: "two" }])
    end

    # A mixed Array literal asked whether it is frozen keeps the flag.
    def test_a_mixed_array_literal_freezes
      a = [1, "x"]
      refute_predicate [1, "x"], :frozen?
      a.freeze
      assert a.frozen?
      assert_raises(FrozenError) { a << 2 }
      b = [1, { k: "v" }]
      assert_equal b, Ractor.make_shareable(b)
      assert b.frozen?
    end

    # MRI's ArgumentError, not a conversion's TypeError, for an untyped value a core `<` cannot order.
    def test_an_untyped_value_out_of_order
      odd = [nil, "x", 3] #: Array[untyped]
      ["comparison of Float with nil failed", "comparison of Float with String failed"].zip(odd) do |message, v|
        e = assert_raises(ArgumentError) { 2.5 > v }
        assert_equal message, e.message
        e = assert_raises(ArgumentError) { 2 <= v }
        assert_equal message.sub("Float", "Integer"), e.message
      end
      e = assert_raises(ArgumentError) { "a" < odd[2] }
      assert_equal "comparison of String with 3 failed", e.message
      assert_equal true, 2.5 < odd[2]
      assert_equal "comparison of String with 3 failed", assert_raises(ArgumentError) { "a".between?(odd[2], "b") }.message
      assert_equal "comparison of Integer with String failed", assert_raises(ArgumentError) { 1.clamp(odd[1], odd[1]) }.message
      assert_equal "comparison of Integer with String failed", assert_raises(ArgumentError) { odd[2].between?("a", "b") }.message
      assert_equal "comparison of String with 1 failed", assert_raises(ArgumentError) { odd[1].clamp(1, 2) }.message
      assert_equal [true, 3], ["a".between?("a", odd[1]), 5.clamp(1, odd[2])]
    end

    # What zip pairs is a nilable untyped value: a Float in one is not cut to an Integer.
    def test_a_nilable_untyped_operand
      floats = [3.5, 0.5] #: Array[untyped]
      got = [3, 1].zip(floats).map { |n, v| [n >= v, n + v, n * v] }
      assert_equal [[false, 6.5, 10.5], [true, 1.5, 0.5]], got
    end
  end
end

# A local only ever nil is nil wherever it is read, and nothing `&.` calls on it runs (#309).
module InferTests
  class NilOnlyLocalTest < Minitest::Test
    def infer_nil = nil

    def infer_nil_local
      v = nil
      v
    end

    def infer_nil_early(flag)
      v = nil
      return v if flag

      v || "late"
    end

    def infer_nil_keyword(name: "d", size: 1) = [name, size]

    def infer_nil_show(x) = x.inspect

    def test_logic
      name = nil
      assert_equal "anon", name || "anon"
      assert_equal "anon", (name or "anon")
      assert_nil(name && 1)
      assert_nil(name || nil)
      assert_equal true, !name
    end

    def test_conditions
      name = nil
      assert_equal 2, name ? 1 : 2
      seen = []
      seen << "if" if name
      seen << "unless" unless name
      seen << (name.nil? ? "nil" : "set")
      seen << "while" while name
      case name
      when nil then seen << "case"
      else seen << "other"
      end
      case name
      in nil then seen << "in"
      end
      assert_equal %w[unless nil case in], seen
    end

    def test_interpolation_and_arguments
      name = nil
      assert_equal "a  b", "a #{name} b"
      assert_equal "nil", infer_nil_show(name)
      assert_equal [nil, 1], infer_nil_keyword(name: name)
      assert_equal [nil, 1], [name, 1]
      assert_equal [1], [name, 1].compact
      assert_equal({ a: nil }, { a: name })
    end

    def test_returns
      assert_nil infer_nil_local
      assert_nil infer_nil_early(true)
      assert_equal "late", infer_nil_early(false)
    end

    def test_blocks
      name = nil
      assert_equal [nil, nil], [1, 2].map { name }
      assert_equal [1, 2], [1, 2].map { |i| name || i }
      assert_equal 7, -> { name || 7 }.call
      2.times { name = nil }
      assert_equal "still", name || "still"
    end

    def test_assigned_later
      x = nil
      x ||= 5
      assert_equal 5, x
      y = nil
      y &&= 5
      assert_nil y
      z = nil
      z = 3 if z.nil?
      assert_equal 3, z
    end

    def test_multiple_assignment
      a, b = nil, nil
      assert_equal [1, 2], [a || 1, b || 2]
      c, d = nil, 3
      assert_equal 3, c || d
      e, (f, g) = 1, [nil, 2]
      assert_equal [1, nil, 2], [e, f, g]
      h, i = infer_nil, 4
      assert_equal 4, h || i
      j = k = nil
      assert_equal 6, j || k || 6
    end

    def test_declared_in_a_branch
      if infer_nil.nil?
        m = nil
      end
      assert_equal "x", m || "x"
    end

    def test_defined
      name = nil
      assert_equal "local-variable", defined?(name)
    end
  end

  class NilOnlyIvarTest < Minitest::Test
    class Box
      attr_reader :v

      def initialize
        @v = nil
      end

      def or_else = @v || "iv"
      def test = @v ? 1 : 2
      def show = "<#{@v}>"
      def size = @v&.length
    end

    def test_ivar
      b = Box.new
      assert_equal ["iv", 2, "<>"], [b.or_else, b.test, b.show]
      assert_nil b.size
      assert_nil b.v&.length
    end
  end

  class SafeNavigationOnNilTest < Minitest::Test
    def infer_count(n)
      @count = @count.to_i + 1
      n
    end

    def infer_nil_call
      @called = true
      nil
    end

    def test_calls
      x = nil
      assert_nil x&.length
      assert_nil x&.length&.succ
      assert_nil x&.no_such_method
      assert_nil(nil&.length)
      assert_equal true, x&.length.nil?
      assert_equal 3, x&.length || 3
      assert_equal "len ", "len #{x&.length}"
    end

    def test_arguments_do_not_run
      x = nil
      @count = 0
      assert_nil x&.push(infer_count(1))
      assert_nil x&.a(infer_count(1))&.b(infer_count(2)) { 1 }
      assert_nil x&.a(*[infer_count(1)], **{ b: infer_count(1) })
      assert_nil x&.[](infer_count(1))
      x&.size = infer_count(1)
      assert_equal 0, @count
    end

    def test_blocks_do_not_run
      x = nil
      ran = 0
      assert_nil(x&.map { |y| ran += y })
      assert_nil x&.map(&:succ)
      assert_equal 0, ran
    end

    def test_receiver_runs_once
      @called = false
      assert_nil infer_nil_call&.length
      assert_equal true, @called
    end
  end

  # One call passes a container of one element type, another a mixed one: the parameter holds both (#309).
  class MixedContainerArgTest < Minitest::Test
    class Box
      def initialize(opts) = @opts = opts
      def get(key) = @opts[key]
      def set(key, value) = @opts[key] = value
    end

    class SubBox < Box
      def initialize(opts) = super(opts)
    end

    def hash_pairs(h) = h.map { |k, v| "#{k}=#{v}" }.join(",")
    def hash_a(h) = h[:a]
    def hash_size(h) = h ? h.size : 0
    def hash_nested(h) = h[:a][:b]
    def hash_rows(rows) = rows.map { |r| "#{r[:n]}#{r.size}" }
    def hash_opts(first, *rest, o: {}) = [first[:a], rest.size, o[:k]]
    def hash_outer(h) = hash_a(h)
    def hash_merged(params = {}) = { ca: "x" }.merge(params)

    def hash_kind(x)
      case x
      when Integer then "int"
      when Hash then hash_pairs(x)
      else "other"
      end
    end

    def test_hash
      assert_equal "a=x", hash_pairs({ a: "x" })
      assert_equal "a=x,b=1", hash_pairs({ a: "x", b: 1 })
      assert_equal "a=1,k=v", hash_pairs({ a: 1, "k" => "v" })
    end

    def test_element
      assert_equal 1, hash_a({ a: 1 })
      assert_equal "s", hash_a({ a: "s", b: nil })
      assert_equal 2, hash_outer({ a: 2 })
      assert_equal "t", hash_outer({ a: "t", b: 1 })
    end

    def test_optional
      assert_equal 0, hash_size(nil)
      assert_equal 1, hash_size({ a: 1 })
      assert_equal 2, hash_size({ a: 1, b: "x" })
    end

    def test_union
      assert_equal "int", hash_kind(1)
      assert_equal "a=1", hash_kind({ a: 1 })
      assert_equal "a=x,b=2", hash_kind({ a: "x", b: 2 })
      assert_equal "other", hash_kind(nil)
    end

    def test_nested
      assert_equal 1, hash_nested({ a: { b: 1 } })
      assert_equal "s", hash_nested({ a: { b: "s", c: 1 } })
      assert_equal ["11"], hash_rows([{ n: 1 }])
      assert_equal %w[q2 21], hash_rows([{ n: "q", m: 1 }, { n: 2 }])
    end

    def test_keyword_and_rest
      assert_equal [1, 0, 1], hash_opts({ a: 1 }, o: { k: 1 })
      assert_equal ["x", 0, "a"], hash_opts({ a: "x", b: 1 }, o: { k: "a", j: 2 })
      assert_equal ["x", 2, nil], hash_opts({ a: "x", b: 1 }, { z: 1 }, { z: 1, y: "s" })
    end

    def test_merged
      assert_equal({ ca: "x" }, hash_merged)
      assert_equal({ ca: "x", v: false }, hash_merged({ v: false }))
      assert_equal({ ca: "x", v: 1, w: "s" }, hash_merged({ v: 1, w: "s" }))
    end

    def test_kept
      a = Box.new({ x: 1 })
      b = SubBox.new({ x: 1, y: "s" })
      b.set(:z, :q)
      assert_equal [1, "s", :q], [a.get(:x), b.get(:y), b.get(:z)]
    end
  end
end

# A local that takes another's value before that one is given its own (#309): typed by what the other holds later.
module InferTests
  class NilThenGivenTest < Minitest::Test
    #: (Array[Integer]) -> Array[Integer?]
    def infer_last_two(xs)
      prev = nil
      cur = nil
      xs.each do |i|
        prev = cur
        cur = i
      end
      [prev, cur]
    end

    def infer_steps(xs)
      prev = nil
      cur = nil
      out = [] #: Array[Integer]
      xs.each do |i|
        out << (prev + 1) if prev
        prev = cur
        cur = i
      end
      out
    end

    def infer_three(xs)
      a = nil
      b = nil
      c = nil
      i = 0
      while i < xs.size
        a = b
        b = c
        c = xs[i]
        i += 1
      end
      "#{a}-#{b}-#{c}"
    end

    def infer_pick(flag)
      x = nil
      y = nil
      2.times do |i|
        x = flag ? y : nil
        y = i
      end
      x
    end

    def test_loops
      assert_equal [2, 3], infer_last_two([1, 2, 3])
      assert_equal [2, 3], infer_steps([1, 2, 3, 4])
      assert_equal "x-y-z", infer_three(%w[x y z])
      assert_equal 0, infer_pick(true)
      assert_nil infer_pick(false)
    end

    def test_chained
      a = nil
      b = nil
      a = b = 5
      assert_equal [5, 5, 6], [a, b, a + 1]
    end

    def test_swapped
      h, k = nil, nil
      2.times { |i| h, k = k, i }
      assert_equal [0, 1], [h, k]
      d = nil
      e = nil
      2.times do |i|
        d = (e)
        e = i.to_s
      end
      assert_equal "0", d&.upcase
    end
  end

  # A `**h` of Strings is not what `children:`, whose default is an Array, holds.
  class InferSplatKeywordsTest < Minitest::Test
    class Act
      attr_reader :range, :children

      def initialize(range, before: "", children: [])
        @range, @before, @children = range, before, children.freeze
      end

      def label = "#{@before}#{@range}"
      def add(act) = Act.new(@range, children: @children.to_a + [act])
    end

    def made(range, attributes) = Act.new(range, **attributes)

    def test_other_keywords_keep_their_type
      a = made(1, before: "a")
      root = Act.new(0).add(a).add(made(2, before: "b"))
      assert_equal [0, 2], [a.children.size, root.children.size]
      assert_equal %w[a1 0], [a.label, root.label]
    end
  end

  # What the suite found once its annotations were taken out (decision 629).
  class InferStrippedTest < Minitest::Test
    class Memo
      def initialize = @cache = {}

      def fib(n)
        c = @cache[n]
        return c if c
        r = n < 2 ? n : fib(n - 1) + fib(n - 2)
        @cache[n] = r
      end

      def size = @cache.size
    end

    def climb(n)
      raise ArgumentError, "at #{n}" if n == 2
      climb(n + 1)
    end

    def even_down(n)
      raise ArgumentError, "done" if n == 0
      odd_down(n - 1)
    end

    def odd_down(n)
      raise ArgumentError, "done" if n == 0
      even_down(n - 1)
    end

    def test_recursion_with_no_typed_path
      m = Memo.new
      assert_equal [6765, 21], [m.fib(20), m.size]
      assert_equal "at 2", assert_raises(ArgumentError) { climb(0) }.message
      assert_equal "done", assert_raises(ArgumentError) { even_down(5) }.message
    end

    def location(id)
      return {} unless id
      { "Location" => "/a/#{id}" }
    end

    def upto(n) = n.zero? ? [] : upto(n - 1) + [n]
    def bumped(xs) = xs.map { |x| x + 1 }.sort

    def test_empty_literal_takes_the_other_type
      h = location(3)
      h["x"] = "y"
      assert_equal({ "Location" => "/a/3", "x" => "y" }, h)
      assert_empty location(nil)
      assert_equal 6, upto(3).sum
      last = []
      kept = last
      3.times { last = bumped([3, 1]) }
      kept << 9
      assert_equal [[2, 4], [9]], [last, kept]
    end

    def each_name = yield("a")

    def test_nil_local_given_a_value_in_a_block
      path = nil
      each_name { |x| path = x.upcase }
      assert_equal true, path ? !File.exist?(path) : false
    end

    class Model
      attr_accessor :id
      def label = "#{@name}:#{@size.inspect}"
    end

    class Post < Model
      def initialize(id, name)
        @id = id
        @name = name
      end

      def key = @id
    end

    class Page < Model
      def initialize(size)
        @name = "page"
        @size = size
      end
    end

    class Note < Model
      def initialize = @name = "note"
    end

    # One field per object, whichever subclass writes it and whichever class reads it (decision 574).
    def test_parent_reads_what_each_subclass_writes
      a = Post.new(3, "post")
      assert_equal [3, 3], [a.id, a.key]
      a.id = 4
      assert_equal [4, 4], [a.id, a.key]
      assert_equal ["post:nil", "page:2", "note:nil", ":nil"], [a, Page.new(2), Note.new, Model.new].map(&:label)
      assert_nil Page.new(2).id
    end

    def cell(pos)
      r, c = pos
      r * 10 + c
    end

    def stars(points)
      px = " " * 8
      points.each { |(x, y)| px.setbyte(y * 4 + x, 42) }
      px
    end

    def answer
      yield
      ["none", ""]
    rescue ArgumentError => e
      [e.class.name.to_s, e.message]
    end

    def test_rows_of_one_type
      cells = [[1, 2], [0, 3]]
      assert_equal [12, 3], cells.map { |x| cell(x) }
      assert_equal 2, cells.size
      assert_equal " *    * ", stars([[1, 0], [2, 1]])
      xs = (0...4).map { |i| [i % 2, i] }
      assert_equal [1, 1, 0, 0], xs.sort { |a, b| b.first <=> a.first }.map(&:first)
      name, text = answer { raise ArgumentError, "bad" }
      assert_equal "ArgumentError.BAD", [name, text.upcase].join(".")
    end

    module Tagged
      def tag(h) = h.merge(by: self)
    end

    class Held
      include Tagged
      def own(h) = h.merge({ by: self })
    end

    def test_self_merged_into_a_typed_hash
      h = { a: 1 }
      x = Held.new
      assert_same x, x.tag(h)[:by]
      assert_same x, x.own(h)[:by]
      assert_equal({ a: 1 }, h)
    end

    class Count
      attr_reader :amount

      def initialize(v) = (@amount = v)
      def +(other) = Count.new(amount + other.amount)
      def least(other) = Count.new(amount < other.amount ? amount : other.amount)

      def reset!
        @amount = 0
        self
      end
    end

    # an empty constant is typed by what its uses store; one that is handed on stays untyped (decision 671)
    OPEN_NAMES = []
    OPEN_SIZES = {}
    OPEN_LEAKY = []
    OPEN_KINDS = []

    def self.open_note(name, size)
      OPEN_NAMES << name
      OPEN_SIZES[name] = size
      nil
    end

    def self.open_leaky = OPEN_LEAKY

    def test_empty_constant_typed_by_its_stores
      self.class.open_note("a", 1)
      self.class.open_note("bb", 2)
      assert_equal ["A", "BB"], OPEN_NAMES.map { |n| n.upcase }
      assert_equal 3, OPEN_SIZES["a"] + OPEN_SIZES.fetch("bb")
      assert_nil OPEN_SIZES["c"]
      OPEN_LEAKY << 1
      self.class.open_leaky << "two"
      assert_equal [1, "two"], OPEN_LEAKY.map { |x| x }
      OPEN_KINDS << Count
      OPEN_KINDS << Book
      assert_equal [Count, Book], OPEN_KINDS.map { |k| k }
    end

    # a list stored empty in a Hash local is typed by what is appended through the slot (decision 671)
    def test_hash_of_lists_filled_through_the_slot
      by_size = {}
      %w[a bb cc ddd].each { |w| (by_size[w.size] ||= []) << w }
      assert_equal({ 1 => ["a"], 2 => ["bb", "cc"], 3 => ["ddd"] }, by_size)
      assert_equal ["BB", "CC"], by_size.fetch(2).map { |w| w.upcase }
      counts = {}
      counts[:x] = []
      counts[:x] << 1
      counts[:x].push(2, 3)
      assert_equal 6, counts.fetch(:x).sum
      mixed = {}
      (mixed[:a] ||= []) << 1
      (mixed[:a] ||= []) << "one"
      assert_equal [1, "one"], mixed[:a]
    end

    def test_ivar_that_initialize_always_sets
      a = Count.new(2)
      assert_equal [5, 2], [(a + Count.new(3)).amount, a.least(Count.new(3)).amount]
      assert_equal 0, a.reset!.amount
    end
  end
end
