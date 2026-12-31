# frozen_string_literal: true

require "minitest/autorun"

%w[set date].each { |f| require f }

# Statements a file or class body runs once as it loads, written in a roundabout way (decision 613)
module LoadStatementsTests
  class Err < StandardError; end

  (Bad = Class.new(Err)).name
  (
    # Sequel comments its errors this way
    Worse = Class.new(Bad)
  ).name

  class Mixed
    LOG = [] #: Array[String]

    m = Module.new do
      def hi(x) = "hi #{x}"
    end
    include m

    include(Module.new do
      LOG << "module body"
      def yo = hi("yo")
    end)

    n = Module.new { def made = "class method" }
    extend n
  end

  # Constants that read what a multiple assignment's splat and nested targets set.
  class SplitLocals
    _, *rest = 1, 2, 3
    REST = rest #: Array[Integer]
    (one, two), _ = [4, 5], 6
    SUM = (one || 0) + (two || 0) #: Integer
  end

  class LoadStatementsTest < Minitest::Test
    def test_constants_from_a_split
      assert_equal [[2, 3], 9], [SplitLocals::REST, SplitLocals::SUM]
    end

    def test_requires_from_a_literal_list
      assert_equal 2020, Date.new(2020, 1, 1).year
      assert_equal 1, Set.new([1, 1]).size
    end

    def test_constant_assigned_in_parentheses
      assert_equal "LoadStatementsTests::Bad", Bad.name
      assert_equal Bad, Worse.superclass
      e = assert_raises(Worse) { raise Worse, "x" }
      assert_kind_of Err, e
    end

    def test_unnamed_modules
      assert_equal "hi a", Mixed.new.hi("a")
      assert_equal "hi yo", Mixed.new.yo
      assert_equal "class method", Mixed.made
      assert_equal ["module body"], Mixed::LOG
    end
  end
end
