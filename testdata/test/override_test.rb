# frozen_string_literal: true

require "erb"
require "minitest/autorun"

# Overrides of a method that answers nothing itself: empty, nil or only a raise, none of them annotated (decision 625)
module OverrideTests
  class Shape
    def area = raise(NotImplementedError)
    def label = nil
    def note; end
    def bad = raise("no #{label}")
    def describe = "#{label.inspect} #{note.inspect}"
    def twice = [area, area]
  end

  class Square < Shape
    def area = 4
    def label = "sq"
    def note = "n"
    def bad = :ok
  end

  class Circle < Shape
    def area = 2.5
    def label = :ci
  end

  class ModBase
    def v = nil
  end

  module Hook
    def hook = nil
    def must = raise(NotImplementedError)
    def run = "<#{hook.inspect}>"
    def pair = [must, must]
  end

  class HookOne
    include Hook

    def hook = "x"
    def must = 1
  end

  class HookTwo
    include Hook

    def must = "s"
  end

  class HookThree < HookOne
    def hook = 3
  end

  # overrides answering a Proc of their own class
  class Maker
    def maker = nil
    def made = maker&.call(1)&.label.inspect
    def label = "base"
  end

  class LeftMaker < Maker
    #: () -> ^(Integer) -> self
    def maker = ->(_n) { self }
    def label = "left"
  end

  class RightMaker < Maker
    #: () -> ^(Integer) -> self
    def maker = ->(_n) { self }
    def label = "right"
  end

  module Extended
    def plug = nil
    def ident = plug || "anon"
  end

  class PlugOne
    extend Extended

    def self.plug = "one"
  end

  class PlugNone
    extend Extended
  end

  module Greets
    def hi; end
    def greet = hi
  end

  module Loud
    include Greets

    def hi = "HI"
  end

  class Greeter
    include Loud
  end

  module Included
    def v = "m"
  end

  class ModSub < ModBase
    include Included
  end

  module Wrap
    def name = "#{super}!"
    def size = 5
  end

  class Wrapped
    prepend Wrap

    def name; end
    def size = nil
  end

  class WrappedSub < Wrapped
    def name = "sub"
  end

  class Grand
    def x = nil
    def y; end
    def z = raise(NotImplementedError)
  end

  class Middle < Grand
    def x = 1
    def z = 1
  end

  class Leaf < Middle
    def x = "leaf"
    def y = 2
    def z = 2
  end

  class Plain < Grand; end

  class Tags
    def tags; end
    def v = nil
  end

  class TagsMore < Tags
    def tags = (super || []) + ["q"]
    def v = super.nil? ? 1 : 2
  end

  class TagsMost < TagsMore
    def tags = super + ["r"]
    def v = super + 10
  end

  class Finder
    def find(_num) = raise(NotImplementedError)
    def get(_num); end
  end

  class SomeFinder < Finder
    def find(num) = num > 1 ? num : nil

    def get(num)
      return if num > 3

      "g#{num}"
    end
  end

  class NoFinder < Finder
    def find(_num) = nil

    def get(num)
      @got = num
      nil
    end
  end

  class Kind
    def self.kind = nil
    def self.build(_num) = raise(NotImplementedError)
    def self.desc = "k:#{kind.inspect}"
    def kind = self.class.kind
  end

  class KindOne < Kind
    def self.kind = :one
    def self.build(num) = num * 2
  end

  class KindTwo < Kind
    class << self
      def kind = "two"
      def build(num) = "b#{num}"
    end
  end

  class Blocks
    def each_of(_num, &blk) = nil
    def all(*nums) = nil
    def keys(a:, b: 2) = nil
    def later(one, two = one) = nil
  end

  class BlocksSub < Blocks
    def each_of(num, &blk) = blk.call(num) * 2
    def all(*nums) = nums.sum
    def keys(a:, b: 2) = a + b
    def later(one, two = one) = [one, two]
  end

  class BlocksLeaf < BlocksSub
    def all(*nums) = "#{super}."
  end

  class Reader
    def name = nil
    def size; end
    def show = "#{name.inspect} #{size.inspect}"
  end

  class ReaderSub < Reader
    attr_reader :name, :size

    def initialize(name, size)
      super()
      @name = name
      @size = size
    end
  end

  class Report
    def title; end
    def body = raise(NotImplementedError)
    def before; end
    def after(_seen); end
    def render = "#{title || 'none'}: #{body}"

    def go
      before
      out = body
      after(1)
      out
    end
  end

  class ReportOne < Report
    def title = "A"
    def body = 1
    def before = @n = 3
    def after(seen) = @log = [seen]
  end

  class ReportTwo < Report
    def body = "bb"
  end

  class Expr
    def value = raise(NotImplementedError)
    def depth = raise(NotImplementedError)
  end

  class Num < Expr
    def initialize(num)
      super()
      @num = num
    end

    def value = @num
    def depth = 1
  end

  class Add < Expr
    def initialize(left, right)
      super()
      @left = left
      @right = right
    end

    def value = @left.value + @right.value
    def depth = [@left.depth, @right.depth].max + 1
  end

  class Logs
    attr_reader :lines

    def initialize = @lines = []

    def log(msg)
      @lines << msg
      nil
    end
  end

  class LogsSize < Logs
    def log(msg)
      super
      msg.size
    end
  end

  class Selves
    def me; end
    def list; end
  end

  class SelvesSub < Selves
    def me = self
    def list = [self]
    def hi = "hi"
  end

  class SelvesLeaf < SelvesSub
    def hi = "leaf"
  end

  class Typed
    def num = nil
  end

  class TypedSub < Typed
    #: () -> Integer
    def num = 1
  end

  class TypedLeaf < Typed
    def num = 2.5
  end

  class Page
    def head; end
    def foot; end
    def show = ERB.new("<%= head %>|<%= foot %>").result(binding)
  end

  class PageOne < Page
    def head = "h"
    def foot = 1
  end

  # nothing reads what setup and tidy answer
  class Hooks
    attr_reader :log

    def initialize = @log = []
    def setup; end
    def tidy; end

    def run
      setup
      tidy
      log
    end
  end

  class HooksSub < Hooks
    def setup
      super
      @log << 1
    end

    def tidy = @log.size > 5 ? "s" : @log.push(2)
  end

  class OverrideTest < Minitest::Test
    def test_empty_nil_and_raising_base
      s = Square.new
      assert_equal 4, s.area
      assert_equal "sq", s.label
      assert_equal "n", s.note
      assert_equal :ok, s.bad
      assert_raises(NotImplementedError) { Shape.new.area }
      assert_nil Shape.new.label
      assert_nil Circle.new.note
    end

    def test_through_the_base
      shapes = [Circle.new, Square.new]
      assert_equal([2.5, 4], shapes.map { |s| s.area })
      assert_equal [:ci, "sq"], shapes.map(&:label)
      assert_equal [nil, nil, "n"], [Shape.new, *shapes].map(&:note)
      assert_in_delta 6.5, shapes.map(&:area).sum
    end

    def test_called_on_self_in_the_base
      assert_equal ["nil nil", ":ci nil", "\"sq\" \"n\""], [Shape.new, Circle.new, Square.new].map(&:describe)
      assert_equal [4, 4], Square.new.twice
      assert_equal ["A: 1", "none: bb"], [ReportOne.new, ReportTwo.new].map(&:render)
      assert_equal [1, "bb"], [ReportOne.new.go, ReportTwo.new.go]
    end

    def test_module_base
      assert_equal ["x", nil, 3], [HookOne.new.hook, HookTwo.new.hook, HookThree.new.hook]
      assert_equal ["<\"x\">", "<nil>", "<3>"], [HookOne.new.run, HookTwo.new.run, HookThree.new.run]
      assert_equal [[1, 1], %w[s s]], [HookOne.new.pair, HookTwo.new.pair]
      assert_equal %w[HI HI], [Greeter.new.hi, Greeter.new.greet]
      assert_equal %w[one one], [PlugOne.plug, PlugOne.ident]
      assert_nil PlugNone.plug
      assert_equal "anon", PlugNone.ident
    end

    def test_module_over_a_class
      assert_equal "m", ModSub.new.v
      assert_equal [nil, "m"], [ModBase.new, ModSub.new].map(&:v)
    end

    def test_prepend
      assert_equal ["!", 5], [Wrapped.new.name, Wrapped.new.size]
      assert_equal ["sub", 5], [WrappedSub.new.name, WrappedSub.new.size]
    end

    def test_grandparent
      all = [Grand.new, Middle.new, Leaf.new, Plain.new]
      assert_equal [nil, 1, "leaf", nil], all.map(&:x)
      assert_equal([nil, nil, 2, nil], all.map { |g| g.y })
      assert_equal [1, 2], [Middle.new.z, Leaf.new.z]
      assert_equal "leaf", Leaf.new.x
    end

    def test_super
      assert_nil Tags.new.tags
      assert_equal [["q"], %w[q r]], [TagsMore.new.tags, TagsMost.new.tags]
      assert_equal [1, 11], [TagsMore.new.v, TagsMost.new.v]
      assert_equal [nil, 2], [Logs.new, LogsSize.new].map { |l| l.log("ab") }
    end

    def test_sometimes_nil
      found = [SomeFinder.new, NoFinder.new].map { |f| [f.find(1), f.find(2), f.get(2), f.get(5)] }
      assert_equal [[nil, 2, "g2", nil], [nil, nil, nil, nil]], found
      assert_equal 5, SomeFinder.new.find(5)
      assert_nil Finder.new.get(1)
    end

    def test_class_methods
      assert_equal [nil, :one, "two"], [Kind.kind, KindOne.kind, KindTwo.kind]
      assert_equal [4, "b3"], [KindOne.build(2), KindTwo.build(3)]
      assert_equal %w[k:nil k::one k:"two"], [Kind.desc, KindOne.desc, KindTwo.desc]
      assert_equal [:one, "two"], [KindOne, KindTwo].map(&:kind)
      assert_equal [nil, :one, "two"], [Kind.new.kind, KindOne.new.kind, KindTwo.new.kind]
    end

    def test_arguments_and_blocks
      b = BlocksSub.new
      assert_equal(6, b.each_of(2) { |x| x + 1 })
      assert_nil(Blocks.new.each_of(2) { |x| x + 1 })
      assert_equal [3, "3."], [b.all(1, 2), BlocksLeaf.new.all(1, 2)]
      assert_equal [3, 10], [b.keys(a: 1), b.keys(a: 1, b: 9)]
      assert_equal [[4, 4], [4, 5]], [b.later(4), b.later(4, 5)]
      assert_equal([nil, 5], [Blocks.new, b].map { |x| x.keys(a: 3) })
    end

    def test_attr_reader
      r = ReaderSub.new("a", 3)
      assert_equal ["a", 3, "\"a\" 3"], [r.name, r.size, r.show]
      assert_equal ["a", nil], [r, Reader.new].map(&:name)
    end

    def test_calls_itself
      e = Add.new(Num.new(1), Add.new(Num.new(3), Num.new(4)))
      assert_equal [8, 3], [e.value, e.depth]
    end

    def test_self
      assert_equal %w[hi leaf], [SelvesSub.new.me.hi, SelvesLeaf.new.me.hi]
      assert_equal 1, SelvesLeaf.new.list.size
      assert_equal([true, false], [Selves.new, SelvesSub.new].map { |s| s.me.nil? })
    end

    def test_annotated_override
      assert_equal [nil, 1, 2.5], [Typed.new, TypedSub.new, TypedLeaf.new].map(&:num)
      assert_equal 2, TypedSub.new.num + 1
    end

    def test_erb_template_reads_it
      assert_equal ["|", "h|1"], [Page.new.show, PageOne.new.show]
    end

    def test_hooks_nobody_reads
      assert_equal [[], [1, 2]], [Hooks.new.run, HooksSub.new.run]
    end

    def test_procs_answering_self
      assert_equal ["nil", '"left"', '"right"'], [Maker.new, LeftMaker.new, RightMaker.new].map(&:made)
      assert_equal "left", LeftMaker.new.maker.call(2).label
    end

    def test_by_name
      name = %w[la bel].join
      assert_equal "sq", Square.new.public_send(name)
      assert_equal "sq", Square.new.method(:label).call
      assert_equal 4, Square.new.send(:area)
    end
  end
end
