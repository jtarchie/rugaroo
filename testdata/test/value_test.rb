# rbs_inline: enabled

require "minitest/autorun"
require "set"

# Value classes (decision 441); no equal?/object_id/assert_same here: one such call keeps every Data class a pointer.
module ValueTests
  Point = Data.define(
    :x, #: Integer
    :y #: Integer
  ) do
    #: (Point o) -> Point
    def +(o) = with(x: x + o.x, y: y + o.y)

    #: () -> Integer
    def norm1 = x.abs + y.abs
  end

  Named = Data.define(:name, :age) #: [String, Integer]
  Flag = Data.define(:on, :weight) #: [bool, Float]
  ToHPoint = Struct.new(:x, :y)
  ToHTyped = Struct.new(:a, :b) #: [Integer, Integer]
  ToHData = Data.define(:x, :y)

  class Holder
    attr_reader :pt #: Point?

    #: (Point? pt) -> void
    def initialize(pt)
      @pt = pt
    end
  end

  # @value
  class Vec
    include Comparable

    attr_reader :x #: Float
    attr_reader :y #: Float

    #: (Float x, Float y) -> void
    def initialize(x, y)
      @x = x
      @y = y
    end

    #: (Vec other) -> Vec
    def +(other) = Vec.new(@x + other.x, @y + other.y)

    #: (Float k) -> Vec
    def *(k) = Vec.new(@x * k, @y * k)

    #: (Vec other) -> Integer
    def <=>(other) = [x, y] <=> [other.x, other.y]

    # @rbs override
    #: () -> String
    def to_s = "(#{x}, #{y})"

    # @rbs override
    #: () -> String
    def inspect = "#<Vec #{x}, #{y}>" # Kernel#inspect's address: a value has none (decision 441)

    #: () -> Float
    def length = Math.sqrt(@x * @x + @y * @y)
  end

  class Body
    attr_accessor :pos #: Vec
    attr_accessor :last #: Vec?

    #: (Vec pos) -> void
    def initialize(pos)
      @pos = pos
      @last = nil
    end

    #: (Vec step) -> void
    def move(step)
      @last = @pos
      @pos += step
    end
  end

  class DataValueTest < Minitest::Test
    def test_equality_and_hash
      a = Point.new(x: 4, y: 6)
      b = Point.new(1, 2) + Point.new(3, 4)
      assert_equal a, b
      assert a.eql?(b)
      assert a.hash == b.hash
      refute_equal a, Point.new(x: 6, y: 4)
      assert a.frozen?
      assert_equal({ x: 4, y: 6 }, a.to_h)
      assert_equal [:x, :y], Point.members
    end

    def test_struct_to_h_block
      assert_equal({ x: 0, y: 2 }, ToHPoint.new(1, 2).to_h { |k, v| v > 1 ? [k, v] : [k, 0] })
      assert_equal({ "x" => 10, "y" => 20 }, ToHPoint.new(1, 2).to_h { |k, v| [k.to_s, v * 10] })
      assert_equal({ a: 2, b: 3 }, ToHTyped.new(1, 2).to_h { |k, v| [k, v + 1] })
    end

    def test_struct_to_h_block_not_a_pair
      pt = ToHPoint.new(1, 2)
      assert_raises(TypeError) { pt.to_h { |_k, v| v } }
      assert_raises(TypeError) { pt.to_h { nil } }
      assert_raises(ArgumentError) { pt.to_h { |k, _v| [k] } }
    end

    def test_data_to_h_block
      assert_equal({ 1 => :x, 2 => :y }, ToHData.new(x: 1, y: 2).to_h { |k, v| [v, k] })
    end

    def test_with
      a = Point.new(x: 1, y: 2)
      assert_equal Point.new(x: 1, y: 10), a.with(y: 10)
      assert_equal a, a.with
      assert_equal Point.new(x: 1, y: 2), a # with copied, the original is unchanged
      n = Named.new("bob", 3)
      assert_equal "#<data ValueTests::Named name=\"bob\", age=4>", n.with(age: 4).inspect
    end

    def test_inspect
      assert_equal "#<data ValueTests::Point x=1, y=2>", Point.new(x: 1, y: 2).inspect
      assert_equal "#<data ValueTests::Point x=1, y=2>", "#{Point.new(x: 1, y: 2)}"
      assert_equal "[#<data ValueTests::Flag on=true, weight=1.5>]", [Flag.new(on: true, weight: 1.5)].inspect
    end

    def test_arrays
      a = Point.new(x: 1, y: 2)
      arr = [a, Point.new(x: 3, y: 4), Point.new(x: 4, y: 6), Point.new(x: 1, y: 2)]
      assert_equal 3, arr.uniq.size
      assert arr.include?(Point.new(x: 3, y: 4))
      assert_equal 2, arr.index(Point.new(x: 4, y: 6))
      assert_equal [3, 3, 7, 10], arr.sort_by(&:norm1).map(&:norm1)
      assert_equal Point.new(x: 4, y: 6), arr.max_by(&:norm1)
      assert_equal({ Point.new(x: 1, y: 2) => 2, Point.new(x: 3, y: 4) => 1, Point.new(x: 4, y: 6) => 1 }, arr.tally)
      assert_equal [1, 3, 4], arr.group_by(&:x).keys
      sum = Array.new(3) { |i| Point.new(x: i, y: i) }.reduce(Point.new(x: 0, y: 0)) { |acc, pt| acc + pt }
      assert_equal Point.new(x: 3, y: 3), sum
      arr[0] = Point.new(x: 9, y: 9) # the element is replaced, a held copy is not
      assert_equal Point.new(x: 1, y: 2), a
    end

    def test_hash_keys
      h = {} #: Hash[Point, String]
      h[Point.new(x: 1, y: 2)] = "a"
      h[Point.new(x: 3, y: 4)] = "b"
      h[Point.new(x: 1, y: 2)] = "a2"
      assert_equal 2, h.size
      assert_equal "b", h[Point.new(x: 3, y: 4)]
      assert_equal "a2", h.fetch(Point.new(x: 1, y: 2))
      assert h.key?(Point.new(x: 3, y: 4))
      assert_equal 2, Set.new([Point.new(x: 1, y: 2), Point.new(x: 1, y: 2), Point.new(x: 0, y: 0)]).size
    end

    def test_patterns
      c = Point.new(x: 4, y: 6)
      got = case c
            in { x: 4, y: } then y
            else 0
            end
      assert_equal 6, got
      got = case Point.new(x: 3, y: 4)
            in [px, py] then px * py
            else 0
            end
      assert_equal 12, got
      assert_equal [4, 6], c.deconstruct
      assert_equal({ x: 4 }, c.deconstruct_keys([:x]))
      hit = Point.new(x: 1, y: 1) in Point(x: 1)
      assert hit
    end

    def test_optional
      empty = Holder.new(nil)
      assert_nil empty.pt
      assert_nil empty.pt&.norm1
      full = Holder.new(Point.new(x: 4, y: 6))
      assert_equal 10, full.pt&.norm1
      assert_equal 4, (full.pt || Point.new(x: 0, y: 0)).x
      assert_equal 0, (empty.pt || Point.new(x: 0, y: 0)).x
      opts = [Point.new(x: 1, y: 2), nil, Point.new(x: 3, y: 4)] #: Array[Point?]
      assert_equal [Point.new(x: 1, y: 2), Point.new(x: 3, y: 4)], opts.compact
      assert_equal 1, opts.count(&:nil?)
      q = opts[1]
      assert_nil q
      q = opts[2]
      assert_equal 3, q.x if q
    end

    def test_untyped_and_reflection
      a = Point.new(x: 1, y: 2)
      u = a #: untyped
      assert_equal 1, u.x
      assert_equal 3, u.norm1
      assert_equal a, u
      assert a.is_a?(Data)
      assert Point === a # rubocop:disable Style/CaseEquality
      assert_equal Point, a.class
      assert a.respond_to?(:x)
      assert_equal a, a.dup
      assert_equal [{ x: 1, y: 2 }], [a].map(&:to_h)
    end
  end

  # A `# @value` class compared through Comparable: MRI's == and the copies' agree.
  class AnnotatedValueTest < Minitest::Test
    def test_arithmetic
      v = Vec.new(1.0, 2.0) + Vec.new(3.0, 4.0) * 2.0
      assert_equal 7.0, v.x
      assert_equal 10.0, v.y
      assert_equal "(7.0, 10.0)", v.to_s
      assert_equal "(7.0, 10.0)", "#{v}"
      assert_in_delta 12.2066, v.length, 0.0001
      assert_equal Vec.new(7.0, 10.0), v
      assert Vec.new(1.0, 1.0) < v
      refute v.frozen?
    end

    def test_owner_holds_a_copy
      b = Body.new(Vec.new(0.0, 0.0))
      assert_nil b.last
      start = b.pos
      b.move(Vec.new(1.0, 2.0))
      b.move(Vec.new(1.0, 2.0))
      assert_equal Vec.new(2.0, 4.0), b.pos
      assert_equal Vec.new(1.0, 2.0), b.last
      assert_equal Vec.new(0.0, 0.0), start
      assert_equal 1.0, b.last.then { |l| l ? l.x : 0.0 }
      b.pos = Vec.new(9.0, 9.0)
      assert_equal 9.0, b.pos.x
    end

    def test_containers
      vs = [Vec.new(3.0, 1.0), Vec.new(1.0, 2.0), Vec.new(2.0, 0.0)]
      assert_equal [1.0, 2.0, 3.0], vs.sort.map(&:x)
      assert_equal Vec.new(3.0, 1.0), vs.max
      assert_equal Vec.new(6.0, 3.0), vs.reduce(Vec.new(0.0, 0.0)) { |acc, v| acc + v }
      by_name = { "a" => vs[0] } #: Hash[String, Vec]
      assert_equal 3.0, by_name.fetch("a").x
      opt = [vs[1], nil] #: Array[Vec?]
      assert_equal [Vec.new(1.0, 2.0)], opt.compact
      u = vs[2] #: untyped
      assert_equal 2.0, u.x
    end
  end

  # Ivar questions on receivers that cannot be Vec leave it a value (decision 583): each marks only its receiver's classes.
  module Tagged
    #: () -> void
    def tag!
      @tag = "t"
    end
  end

  class Probe
    include Tagged

    #: (Integer n) -> void
    def initialize(n)
      @n = n
    end

    #: () -> void
    def note!
      @note = "seen"
    end

    #: () -> bool
    def noted? = instance_variable_defined?(:@note)
  end

  class SubProbe < Probe
    #: () -> void
    def extra!
      @extra = 1
    end
  end

  class OtherProbe
    #: () -> void
    def initialize
      @z = 0.5
    end
  end

  #: (Tagged t) -> Array[Symbol]
  def self.value_tagged_ivars(t) = t.instance_variables

  class IvarQuestionTest < Minitest::Test
    def test_typed_receivers
      pr = Probe.new(1)
      assert_equal [:@n], pr.instance_variables
      refute pr.noted?
      pr.note!
      assert pr.noted?
      assert_equal %i[@n @note], pr.instance_variables
      sub = SubProbe.new(2)
      sub.extra!
      assert_equal %i[@n @extra], sub.instance_variables
      assert_equal "seen", pr.remove_instance_variable(:@note)
      refute pr.noted?
      v = Vec.new(1.0, 2.0)
      assert_equal 4.0, (v + v).y
    end

    def test_union_and_module_receivers
      pick = [Probe.new(3), OtherProbe.new] #: Array[Probe | OtherProbe]
      assert_equal [[:@n], [:@z]], pick.map { |o| o.instance_variables }
      assert_equal [true, false], pick.map { |o| o.instance_variable_defined?(:@n) }
      pr = Probe.new(4)
      assert_equal [:@n], ValueTests.value_tagged_ivars(pr)
      pr.tag!
      assert_equal %i[@n @tag], ValueTests.value_tagged_ivars(pr)
    end
  end
end

module ValueTests
  # A Data whose own initialize takes keywords: new, `with` and a constant built in its reopened body go through it (decision 624).
  ValuePaint = Data.define(:name, :coats, :tints) do
    def initialize(name:, coats: 2, tints: ValuePaint::BASE)
      raise ArgumentError, "no coats" if coats.to_i.zero?

      tints |= [:gloss] if coats > 2
      super
    end

    def thick? = coats > 2
  end

  class ValuePaint
    BASE = %i[white grey].freeze
    WALL = new(name: "wall")
    DOOR = WALL.with(name: "door", coats: 3)
  end

  class DataKeywordInitializeTest < Minitest::Test
    def test_paint
      assert_equal [false, true], [ValuePaint::WALL.thick?, ValuePaint::DOOR.thick?]
      assert_equal [%i[white grey], %i[white grey gloss]], [ValuePaint::WALL.tints, ValuePaint::DOOR.tints]
      assert_equal ["wall", 2, "door", 3], [ValuePaint::WALL.name, ValuePaint::WALL.coats, ValuePaint::DOOR.name, ValuePaint::DOOR.coats]
      assert_equal "no coats", assert_raises(ArgumentError) { ValuePaint.new(name: "x", coats: 0) }.message
    end
  end
end

module ValueTests
  # A Struct or Data class no constant names prints none; a subclass prints its own.
  class AnonymousValueTest < Minitest::Test
    class Named < Struct.new(:a); end

    def test_inspect
      point = Struct.new(:a, :b)
      assert_equal "#<struct a=1, b=2>", point.new(1, 2).inspect
      assert_equal "#<struct a=1, b=nil>", point.new(1).to_s
      assert_equal "#<struct a=1>", Struct.new(:a, keyword_init: true).new(a: 1).inspect
      assert_equal "#<data q=1>", Data.define(:q).new(1).inspect
      assert_equal "#<struct ValueTests::AnonymousValueTest::Named a=1>", Named.new(1).inspect
      assert_equal "#<Class:", point.to_s[0, 8]
    end
  end
end

module ValueTests
  # A Data's new passes its arguments by position to the class's own keyword initialize by member name; [] is new.
  class DataPositionalInitializeTest < Minitest::Test
    Point = Data.define(:x, :y) do
      def initialize(x:, y: 0) = super(x:, y:)
    end

    class Span < Data.define(:from, :to)
      def initialize(from:, to: from + 1)
        super
      end

      def self.parse(text) = new(*text.split("-").map(&:to_i))
      def size = to - from
    end

    Rest = Data.define(:a, :b) do
      def initialize(**kw) = super(**kw)
    end

    Twice = Data.define(:v) do
      def initialize(v:) = super(v: v * 2)
    end

    Plain = Data.define(:v, :w)
    Pair = Struct.new(:a, :b)

    def test_by_position
      assert_equal "#<data ValueTests::DataPositionalInitializeTest::Point x=3, y=0>", Point.new(3).inspect
      assert_equal [[3, 4], [1, 2], [7, 0], [1, 9]], [Point.new(3, 4), Point.new(x: 1, y: 2), Point[7], Point.new(1).with(y: 9)].map { |pt| [pt.x, pt.y] }
      assert_equal [1, 6, 2], [Span.new(3).size, Span.new(3, 9).size, Span.new(from: 1).to]
      assert_equal [2, 4], [1, 2].map { |v| Twice.new(v).v }
      assert_equal({ a: 1, b: 2 }, Rest.new(1, 2).to_h)
    end

    def test_splat
      assert_equal [4, 1], [Span.parse("3-7").size, Span.parse("3").size]
      args = [1, 2, 3]
      assert_equal "wrong number of arguments (given 3, expected 0..2)", assert_raises(ArgumentError) { Point.new(*args) }.message
      assert_equal "missing keyword: :x", assert_raises(ArgumentError) { Point.new(*args.first(0)) }.message
    end

    def test_index
      list = [5, 6]
      assert_equal [[1, 2], [5, 6], [1, 3]], [Plain[1, 2], Plain[*list], Plain[v: 1, w: 3]].map(&:deconstruct)
      assert_equal [1, nil], Pair[1].to_a
    end
  end

  # A Struct or Data that holds itself, directly or through an Array, a Hash or a plain object (decision 638)
  class RecursiveInspectTest < Minitest::Test
    Loop = Struct.new(:a, :b)
    Frozen = Data.define(:items)
    Kw = Struct.new(:k, keyword_init: true)

    class Holder
      attr_accessor :v
    end

    Shout = Struct.new(:v) do
      def inspect = "O!"
    end

    class Child < Loop
      def inspect = "C(#{b})"
    end

    def test_struct
      s = Loop.new(1, nil)
      s.a = [s, s]
      s.b = Loop.new(s, 2)
      n = "struct ValueTests::RecursiveInspectTest::Loop"
      want = "#<#{n} a=[#<#{n}:...>, #<#{n}:...>], b=#<#{n} a=#<#{n}:...>, b=2>>"
      assert_equal [want, want], [s.inspect, s.to_s]
      a = [1] #: Array[untyped]
      a << Loop.new(a, 3)
      assert_equal "[1, #<#{n} a=[...], b=3>]", a.inspect
      assert_equal "#<#{n} a=1, b=1>", Loop.new(1, 1).inspect
    end

    def test_data_and_keywords
      xs = [] #: Array[untyped]
      d = Frozen.new(items: xs)
      xs << d
      n = "data ValueTests::RecursiveInspectTest::Frozen"
      assert_equal "#<#{n} items=[#<#{n}:...>]>", d.inspect
      k = Kw.new(k: 1)
      k.k = { a: k }
      n = "struct ValueTests::RecursiveInspectTest::Kw"
      assert_equal "#<#{n} k={a: #<#{n}:...>}>", k.inspect
    end

    def test_through_an_object
      h = Holder.new
      s = Loop.new(h, 0)
      h.v = s
      assert_equal 1, s.inspect.scan(/:\.\.\.>/).size
    end

    def test_own_inspect
      o = Shout.new(1)
      o.v = o
      assert_equal ["O!", "[O!]"], [o.inspect, [o].inspect]
      assert_equal "#<struct ValueTests::RecursiveInspectTest::Shout v=O!>", o.to_s
      assert_includes Loop.new([Child.new(1, 2)], Child.new(3, 4)).inspect, "a=[C(2)], b=C(4)"
    end
  end

  class UnnamedClassNameTest < Minitest::Test
    Late = Class.new

    def test_name
      k = Struct.new(:a)
      assert_nil k.name
      assert_nil Data.define(:a).name
      assert_nil Class.new(StandardError).name
      assert_nil Module.new.name
      assert_nil k.new(1).class.name
      assert_equal "#<Class:", k.to_s[0, 8]
      assert_equal "ValueTests::UnnamedClassNameTest::Late", Late.name
    end
  end

  # A Struct with no member types: what each_pair yields, what enumerators answer, and a member set to nil.
  class StructCallsTest < Minitest::Test
    Duo = Struct.new(:x, :y)
    Cell = Struct.new(:x, :y)
    Slot = Struct.new(:x, :y)
    #: () -> Duo?
    def self.maybe = Duo.new(1, 2)

    def test_each_pair_yields_a_pair
      seen = [] #: Array[untyped]
      r = Duo.new(1, 2)
      r.each_pair { |x| seen << x }
      r.each_pair { |*x| seen << x.size }
      r.each_pair { |k, v| seen << [v, k] }
      r.each_pair { seen << it }
      assert_equal [[:x, 1], [:y, 2], 1, 1, [1, :x], [2, :y], [:x, 1], [:y, 2]], seen
      assert_equal [[:x, 1], [:y, 2]], r.each_pair.to_a
    end

    def test_enumerators_know_the_struct
      r = Duo.new(1, 2)
      assert_same r, r.each.with_index { |x, i| [x, i] }
      assert_same r, r.each_pair.with_index { |x, i| [x, i] }
      s = r.inspect
      assert_equal ["#<Enumerator: #{s}:each>", "#<Enumerator: #{s}:each_pair>", "#<Enumerator: #{s}:select>", "#<Enumerator: #{s}:filter_map>"],
                   [r.each.inspect, r.each_pair.inspect, r.select.inspect, r.filter_map.inspect]
    end

    def test_dig_of_no_member_is_nil
      r = Duo.new(1, nil)
      assert_equal [1, nil, nil, nil, nil], [r.dig(:x), r.dig(1, 5), r.dig(5), r.dig(-5), r.dig(:zz)]
    end

    def test_member_set_to_nil
      c = Cell.new(1, 2)
      c.x = nil
      assert_nil c.x
      assert_equal [nil, 2], c.to_a
    end

    def test_index_write_types_the_member
      c = Slot.new(1, 2)
      c[0] = nil
      c["y"] = nil
      assert_equal [nil, nil], c.to_a
      assert_equal 9, (c[-1] = 9)
      c[:x] = 4
      assert_equal [4, 9], c.to_a
      assert_raises(IndexError) { c[5] = 1 }
    end

    def test_to_h_with_a_block_on_a_nilable_struct
      assert_equal({ 1 => "x", 2 => "y" }, StructCallsTest.maybe.to_h { |k, v| [v, k.to_s] })
    end
  end
end
