# frozen_string_literal: true
# rbs_inline: enabled

require "minitest/autorun"

# A frozen literal appended to through an alias is one frozen mutable String: the append raises FrozenError, as in MRI (decision 543).

module StrbufFrozenTests
  class StrbufFrozenTest < Minitest::Test
    def test_frozen_literal
      s = "lit"
      t = s
      raised = begin
        s << "x"
        nil
      rescue FrozenError => e
        e.class.name
      end
      assert_equal "FrozenError", raised
      assert_equal "lit", t
      assert t.frozen?
    end

    def test_unfrozen_copy_appends
      s = +"lit"
      t = s
      s << "x"
      assert_equal "litx", t
      refute t.frozen?
    end
  end
end
