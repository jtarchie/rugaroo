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

  # RUGAROO_TEST_UNSET is a variable no run sets
  class Chosen
    case ENV["RUGAROO_TEST_UNSET"]
    when "a" then ONE = 1
    when nil then ONE = "unset"
    else ONE = 3
    end

    case ENV["RUGAROO_TEST_UNSET"]
    when "a"
      HOST = "h"
      PORT = 1
    else
      HOST = "other"
      PORT = 2.5
      EXTRA = [1].freeze
    end

    if ENV["RUGAROO_TEST_UNSET"]
      NEVER = 1
    end

    if ENV["RUGAROO_TEST_UNSET"]
      LAST = 1
    elsif ENV["RUGAROO_TEST_UNSET2"]
      LAST = 2
    else
      LAST = nil
    end

    def self.never = NEVER
    def self.never? = const_defined?(:NEVER)
  end

  unless ENV["RUGAROO_TEST_UNSET"]
    picked = 3
    PICKED = picked + 1 #: Integer
  end

  OUTER = 1

  class Base
    INHERITED = 7
  end

  class OrWrite < Base
    A ||= 5
    A ||= 6
    OUTER ||= 2
    INHERITED ||= 8
    EMPTY = nil
    EMPTY ||= 3
    String ||= 4
    if ENV["RUGAROO_TEST_UNSET"]
      MAYBE = 1
    end
    MAYBE ||= 2
    def self.seen = [A, OUTER, INHERITED, EMPTY, MAYBE, String]
  end

  class LoadStatementsTest < Minitest::Test
    def test_constants_under_a_condition
      assert_equal "unset", Chosen::ONE
      assert_equal ["other", 2.5, [1]], [Chosen::HOST, Chosen::PORT, Chosen::EXTRA]
      assert_nil Chosen::LAST
      assert_equal 4, PICKED
      refute Chosen.never?
      e = assert_raises(NameError) { Chosen.never }
      assert_equal "uninitialized constant LoadStatementsTests::Chosen::NEVER", e.message
    end

    def test_constant_or_write
      assert_equal [5, 1, 7, 3, 2, ::String], OrWrite.seen
      refute OrWrite.const_defined?(:INHERITED, false)
    end

    def fetch_early
      ENV.fetch("RUGAROO_TEST_UNSET") { return "early" }
      "late"
    end

    def test_env_fetch_with_a_block
      assert_equal "none", ENV.fetch("RUGAROO_TEST_UNSET") { "none" }
      assert_equal "RUGAROO_TEST_UNSET!", ENV.fetch("RUGAROO_TEST_UNSET") { |k| "#{k}!" }
      assert_nil(ENV.fetch("RUGAROO_TEST_UNSET") { nil })
      assert_equal(18, ENV.fetch("RUGAROO_TEST_UNSET") { |k| next 0 if k == "x"; k.size })
      assert_kind_of String, ENV.fetch("PATH") { 3 }.class.name
      assert_equal "early", fetch_early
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
