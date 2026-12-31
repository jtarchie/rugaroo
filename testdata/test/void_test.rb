# frozen_string_literal: true

require "logger"
require "stringio"
require "minitest/autorun"
require "date"
require "pathname"

# Methods annotated to answer nothing, whose bodies or overrides answer a value the program reads (decision 630)
module VoidTests
  class Base
    #: () -> void
    def name; end
    #: () -> nil
    def tag = nil
    #: (Integer, ?String, *Integer, k: Integer) -> void
    def args(num, str = "d", *rest, k:); end
    #: () { (Integer) -> void } -> void
    def blk; end
    def hook = name
    def nil_hook = tag
    #: () -> void
    def void_hook = name
    #: () -> void
    def own = 5
    #: () -> void
    def self.kind; end
    def self.show = "<#{kind.inspect}>"
  end

  class Child < Base
    def name = "b"
    def tag = :t
    def args(num, str = "d", *rest, k:) = [num, str, rest, k]
    def blk = [yield(1), 2]
    def own = "five"
    def self.kind = "child"
  end

  class Grand < Child
    def name = [super, 1]
    def tag = super.to_s
  end

  class Plain < Base; end

  class Reader < Base
    attr_reader :name #: String

    def initialize
      super
      @name = "attr"
    end
  end

  class Made < Base
    define_method(:name) { "made" }
    def other = "alias"
    alias tag other
  end

  class Typed < Base
    #: () -> String
    def name = "typed"
    #: () -> void
    def tag = 2
  end

  module Mixin
    #: () -> void
    def mix; end
    def run = mix
  end

  class MixOne
    include Mixin

    def mix = 1
  end

  class MixNone
    include Mixin
  end

  module Front
    def pre = 9
  end

  class Fronted
    prepend Front

    #: () -> void
    def pre; end
  end

  class Bodies
    #: (Integer) -> void
    def early(num)
      return "neg" if num.negative?

      @num = num
    end

    #: (Integer) -> void
    def fact(num) = num < 2 ? 1 : num * fact(num - 1)

    #: (bool) -> nil
    def mixed(flag) = flag ? "s" : [1]

    #: () { () -> void } -> void
    def wrap = yield

    #: () -> void
    def nothing
      @num = 1
      nil
    end
  end

  class Each
    include Enumerable

    def initialize = @items = [1, 2]
    #: () { (Integer) -> void } -> void
    def each(&) = @items.each(&)
    def walk = each { |x| @last = x }
  end

  class Log < Logger
    def close
      super
      :closed
    end
  end

  class Text < StringIO
    def close = "closed"
  end

  class TextMore < Text
    def close = 3
  end

  # nothing reads what these answer
  class Quiet
    #: (Array[Integer]) -> void
    def fill(out) = out << 1
    #: (Array[Integer]) -> void
    def go(out) = fill(out)
  end

  class QuietChild < Quiet
    def fill(out) = out.push(2).size
  end

  #: () -> void
  def self.top = :sym

  class VoidTest < Minitest::Test
    #: () -> void
    def setup = @ready = 1

    #: () -> void
    def teardown; end

    #: (Base) -> untyped
    def name_of(base) = base.name

    #: (untyped) -> untyped
    def dyn_name(base) = base.name

    def all = [Base.new, Child.new, Grand.new, Plain.new, Reader.new, Made.new, Typed.new]

    def test_direct
      assert_equal ["b", :t], [Child.new.name, Child.new.tag]
      assert_equal [["b", 1], "t"], [Grand.new.name, Grand.new.tag]
      assert_equal ["attr", "made", "alias", "typed", 2], [Reader.new.name, Made.new.name, Made.new.tag, Typed.new.name, Typed.new.tag]
      assert_nil Base.new.name
      assert_nil Base.new.tag
    end

    def test_through_the_base
      names = [nil, "b", ["b", 1], nil, "attr", "made", "typed"]
      assert_equal(names, all.map { |b| b.name })
      assert_equal names, all.map(&:name)
      assert_equal(names, all.map { |b| name_of(b) })
      assert_equal(names, all.map { |b| dyn_name(b) })
      assert_equal [nil, :t, "t", nil, nil, "alias", 2], all.map(&:tag)
      assert_equal [5, "five"], [Base.new, Child.new].map(&:own)
    end

    def test_last_expression
      assert_equal([nil, "b"], [Base.new, Child.new].map { |b| b.hook })
      assert_equal([nil, :t], [Base.new, Child.new].map { |b| b.nil_hook })
      assert_equal([nil, "b"], [Base.new, Child.new].map { |b| b.void_hook })
    end

    def test_places_a_value_goes
      base = [Child.new, Base.new].first || Base.new
      val = base.name
      assert_equal "b", val
      assert_equal "<b>", "<#{base.name}>"
      assert_equal :yes, base.name ? :yes : :no
      assert_equal "b", base.name || 1
      assert_equal "b", (base.name if base)
      assert_equal({ a: :t }, { a: base.tag })
      assert_equal 1, base.name.to_s.size
    end

    def test_by_name
      kid = Child.new
      assert_equal ["b", "b", "b"], [kid.send(:name), kid.public_send(:name), kid.method(:name).call]
      assert_equal([nil, "b"], [Base.new, kid].map { |b| b.method(:name).call })
      assert_equal(["b", :t], %w[name tag].map { |m| kid.public_send(m) })
    end

    def test_class_and_module_methods
      assert_equal ["child", nil], [Child.kind, Base.kind]
      assert_equal %w[<nil> <"child">], [Base, Child].map(&:show)
      assert_equal [1, nil, 9, :sym], [MixOne.new.run, MixNone.new.run, Fronted.new.pre, VoidTests.top]
    end

    def test_arguments_and_blocks
      assert_equal([nil, [1, "z", [4], 2]], [Base.new, Child.new].map { |b| b.args(1, "z", 4, k: 2) })
      assert_equal([nil, [2, 2]], [Base.new, Child.new].map { |b| b.blk { |i| i + 1 } })
      assert_equal(7, Bodies.new.wrap { 7 })
    end

    def test_own_body
      b = Bodies.new
      assert_equal [3, "neg", 120], [b.early(3), b.early(-1), b.fact(5)]
      assert_equal ["s", [1]], [b.mixed(true), b.mixed(false)]
      val = b.nothing
      assert_nil val
    end

    def test_each
      e = Each.new
      assert_equal [1, 2], e.walk
      assert_equal([1, 2], e.each { |x| x })
      assert_equal([2, 3], e.map { |x| x + 1 })
    end

    def test_core_overrides
      assert_equal ["closed", 3], [Text.new.close, TextMore.new.close]
      logs = [Logger.new(nil), Log.new(nil)]
      assert_equal([nil, :closed], logs.map { |l| l.close })
    end

    def test_nobody_reads
      out = [] #: Array[Integer]
      [Quiet.new, QuietChild.new].each { |q| q.go(out) }
      assert_equal [[1, 2], 1], [out, @ready]
    end
  end
end

module VoidTests
  # What core methods declared void or nil answer when a program reads it (decisions 365, 630).
  class CoreValueTest < Minitest::Test
    def register = at_exit {}

    def test_at_exit_answers_its_proc
      ran = 0
      r = at_exit { ran += 1 }
      r.call
      assert_equal [Proc, 0, 1], [r.class, r.arity, ran]
      assert register.is_a?(Proc)
    end

    def test_iterators_answer_their_receiver
      xs = [1, 2, 3]
      assert_equal [xs, xs, xs, 1, 3, "a"],
                   [xs.each_slice(2) { |x| x }, xs.each_cons(2) { |x| x }, xs.each_entry { |x| x }, 1.upto(3) { |i| i }, 3.downto(1) { |i| i }, "a".upto("c") { |s| s }]
      assert_equal ["ab", "ab"], ["ab".each_codepoint { |c| c }, "ab".each_grapheme_cluster { |c| c }]
      d = Date.new(2020, 1, 1)
      assert_equal d, d.upto(d + 1) { |x| x }
    end

    def test_an_enumerator_answers_its_source
      xs = [1, 2]
      e = xs.each
      assert_equal [xs, xs, xs, xs], [e.each { |x| x }, e.with_index { |x, _i| x }, e.each_with_index { |x, _i| x }, xs.each_slice(2).each { |x| x }]
      assert_equal [xs, nil], [xs.lazy.each { |x| x }, xs.lazy.map { |x| x + 1 }.each { |x| x }]
    end

    def test_nil_answers
      assert_nil GC.start
      assert_nil Pathname.new("/a/b").ascend { |x| x }
      assert_nil Pathname.new(__FILE__).each_line { |x| x }
      assert_nil Dir.each_child(__dir__) { |x| x }
    end
  end

  # A parameter that takes an each's value holds the receiver, whatever else it is given.
  class EachAsArgumentTest < Minitest::Test
    def void_kind(x) = x.class.name
    def void_walk(xs) = xs.each { |x| x }

    def test_the_receiver_beside_a_string
      assert_equal "String", void_kind("a")
      assert_equal "Dir", void_kind(Dir.new(".").each { |x| x })
      assert_equal "Array", void_kind([1].each { |x| x })
      assert_equal "Integer", void_kind(1.upto(2) { |x| x })
      assert_equal "Hash", void_kind({ a: 1 }.each_pair { |k, v| [k, v] })
      assert_equal [1, 2], void_walk([1, 2])
    end
  end
end
