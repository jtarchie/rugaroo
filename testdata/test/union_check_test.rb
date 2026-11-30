# rbs_inline: enabled

# union_check: runtime

require "minitest/autorun"

# Decision 542: a union member a call cannot take raises MRI's own error at run time instead of failing the compile.

module UnionCheckTests
  class Square
    #: (Integer) -> void
    def initialize(side)
      @side = side
    end

    #: () -> Integer
    def area = @side * @side
  end

  class Line
    #: () -> String
    def name = "line"
  end

  class CallTest < Minitest::Test
    #: (Integer) -> (Integer | bool)
    def int_or_bool(i) = i > 0 ? i : true

    #: (Integer) -> (Integer | bool | nil)
    def int_bool_nil(i) = i > 1 ? i : (i == 1 ? false : nil)

    #: (Integer) -> (String | Integer)
    def str_or_int(i) = i > 0 ? "s#{i}" : i

    #: (Integer) -> (Square | Line)
    def shape(i) = i > 0 ? Square.new(i) : Line.new

    #: () { () -> untyped } -> [untyped, String]?
    def error_of
      yield
      nil
    rescue NoMethodError, TypeError, ArgumentError => e
      [e.class, e.message]
    end

    def test_operator_receiver
      assert_equal 3, int_or_bool(2) + 1
      assert_equal [NoMethodError, "undefined method '+' for true"], error_of { int_or_bool(0) + 1 }
      assert_equal [NoMethodError, "undefined method '<' for false"], error_of { int_bool_nil(1) < 2 }
      assert_equal [NoMethodError, "undefined method '-' for nil"], error_of { int_bool_nil(0) - 2 }
    end

    def test_method_receiver
      assert_equal 9, shape(3).area
      assert_equal [NoMethodError, "undefined method 'area' for an instance of UnionCheckTests::Line"], error_of { shape(0).area }
    end

    def test_operator_argument
      assert_equal 5, 3 + int_or_bool(2)
      assert_equal [TypeError, "true can't be coerced into Integer"], error_of { 3 + int_or_bool(0) }
      assert_equal [TypeError, "false can't be coerced into Float"], error_of { 1.5 * int_bool_nil(1) }
      assert_equal [TypeError, "nil can't be coerced into Integer"], error_of { 3 - int_bool_nil(0) }
      assert_equal [ArgumentError, "comparison of Integer with true failed"], error_of { 3 < int_or_bool(0) }
      assert_equal "as1", "a" + str_or_int(1)
      assert_equal [TypeError, "no implicit conversion of Integer into String"], error_of { "a" + str_or_int(0) }
    end

    def test_argument_evaluated_before_raise
      log = [] #: Array[Integer]
      error_of { int_or_bool(0) + (log << 1).size }
      assert_equal [1], log
    end
  end
end
