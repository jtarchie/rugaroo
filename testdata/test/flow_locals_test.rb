# rbs_inline: enabled

require "minitest/autorun"

# Per-assignment locals (decision 507): a rebind to another type is a new variable where no read can see the old value.

#: (Integer) -> Integer
def flow_param_rebind(n)
  n = n.to_s
  n.size
end

#: (bool) -> String
def flow_branch_dead(c)
  x = 1
  out = ""
  if c
    x = "branch"
    out = x.upcase
  end
  x = 2
  out + (x + 1).to_s
end

#: (bool) -> Integer
def flow_branch_same(c)
  x = 1
  x = 5 if c
  x + 1
end

#: () -> Enumerable[Integer]
def flow_enum = [3, 4]

module FlowLocalsTests
  class StraightTest < Minitest::Test
    def test_integer_string_array
      x = 1
      a = x + 1
      x = "one"
      b = x.upcase
      x = [a, b.size]
      assert_equal 2, a
      assert_equal "ONE", b
      assert_equal 5, x.sum
    end

    def test_methods_on_each_version
      v = 41
      assert_equal 42, v.succ
      v = "forty"
      assert_equal "FORTY", v.upcase
      v = %w[a b]
      assert_equal "a-b", v.join("-")
      v = { k: 1 }
      assert_equal [:k], v.keys
    end

    def test_class_then_module_type
      x = 1
      assert_equal 2, x + 1
      x = flow_enum
      assert_equal [3, 4], x.to_a
    end

    def test_same_type_rebind
      x = 1
      x = 2
      x = x * 10
      assert_equal 20, x
    end

    def test_nil_then_value
      x = nil
      assert_nil x
      x = 5
      assert_equal 6, x + 1
    end

    def test_value_reads_old_version
      x = 3
      x = x.to_s * 2
      assert_equal "33", x
    end

    def test_param_rebind
      assert_equal 3, flow_param_rebind(123)
    end

    def test_later_closure_sees_version
      x = 1
      x = "late"
      up = -> { x.upcase }
      assert_equal "LATE", up.call
    end

    def test_block_param_shadows
      x = 1
      x = "outer"
      doubled = [1, 2].map { |x| x * 2 }
      assert_equal [2, 4], doubled
      assert_equal "outer", x
    end

    def test_block_local_versions
      sizes = [1, 22].map do |n|
        s = n
        s = s.to_s
        s.size
      end
      assert_equal [1, 2], sizes
    end
  end

  class BranchTest < Minitest::Test
    def test_rebind_in_branch_dead_after
      assert_equal "BRANCH3", flow_branch_dead(true)
      assert_equal "3", flow_branch_dead(false)
    end

    def test_rebind_in_branch_same_type
      assert_equal 6, flow_branch_same(true)
      assert_equal 2, flow_branch_same(false)
    end

    def test_case_arm
      k = 2
      got = ""
      case k
      when 2
        k = "two"
        got = k.upcase
      end
      assert_equal "TWO", got
    end
  end

  class LoopTest < Minitest::Test
    def test_rebind_not_live_across_back_edge
      i = 0
      out = []
      while i < 3
        y = i * 2
        y = y.to_s
        out << y
        i += 1
      end
      assert_equal %w[0 2 4], out
    end

    def test_live_across_back_edge_joins
      x = 1
      i = 0
      while i < 2
        x = "#{x}a"
        i += 1
      end
      assert_equal "1aa", x.to_s
    end
  end

  class FallbackTest < Minitest::Test
    def test_closure_before_write_sees_new_value
      x = 1
      show = -> { x.to_s }
      x = "s"
      assert_equal "s", show.call
    end

    def test_block_param_rebound_in_modifier_if
      words = "a b"
      words = words.split.each_with_object({}) do |word, hash|
        word = word.upcase if word == "a"
        hash[word] = 1
      end
      assert_equal({ "A" => 1, "b" => 1 }, words)
    end

    def test_block_param_rebound_in_if
      out = %w[x yy].map do |w|
        if w.size > 1
          w = w * 2
        end
        w.size
      end
      assert_equal [1, 4], out
    end

    def test_block_write_joins
      x = 0
      [1, 2].each { |n| x += n }
      assert_equal 3, x
    end

    def test_rescue_reads_body_write
      x = 1
      seen = ""
      begin
        x = "body"
        raise ArgumentError, "boom"
      rescue ArgumentError
        seen = x.to_s
      end
      assert_equal "body", seen
    end

    def test_break_skips_the_ending_write
      t = 1
      i = 0
      while true
        i += 1
        if i == 2
          t = "broke"
          break
        end
        t = 3
      end
      assert_equal "broke", t.to_s
    end

    def test_raise_skips_the_ending_write
      x = 1
      got = ""
      begin
        if x == 1
          x = "raised"
          raise ArgumentError, "e"
        end
        x = 2
      rescue ArgumentError
        got = x.to_s
      end
      assert_equal "raised", got
    end

    def test_rebind_inside_begin_body
      r = 0
      begin
        x = 12
        x = x.to_s
        r = x.size
      rescue ArgumentError
        r = -1
      end
      assert_equal 2, r
    end
  end

  class OpWriteTest < Minitest::Test
    def test_op_assign
      x = 1
      x += 1
      x = x.to_s
      x += "!"
      assert_equal "2!", x
    end

    def test_or_assign
      x = nil
      x ||= 4
      assert_equal 4, x
      y = "set"
      y ||= "other"
      assert_equal "set", y
    end

    def test_multiple_assignment_swap
      a = 1
      b = 2
      a, b = b, a
      assert_equal [2, 1], [a, b]
    end
  end
end
