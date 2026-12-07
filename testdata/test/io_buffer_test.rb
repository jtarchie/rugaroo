# frozen_string_literal: true

require "minitest/autorun"

module IoBufferTests
  class BufferTest < Minitest::Test
    def test_new_flags_and_state
      b = IO::Buffer.new(4)
      assert_equal 4, b.size
      assert b.internal?
      refute b.null?
      assert IO::Buffer.new(0).null?
      assert IO::Buffer.new(IO::Buffer::PAGE_SIZE).mapped?
      assert_equal IO::Buffer::DEFAULT_SIZE, IO::Buffer.new.size
    end

    def test_slice_shares_bytes_and_invalidates
      b = IO::Buffer.new(4)
      b.set_string("test")
      s = b.slice(1, 2)
      assert_equal "es", s.get_string
      s.set_string("xy")
      assert_equal "txyt", b.get_string
      b.resize(2)
      refute s.valid?
      b.free
      assert b.null?
      assert b.valid?
    end

    def test_transfer_and_locked
      b = IO::Buffer.new(2)
      t = b.transfer
      assert b.null?
      assert_equal 2, t.size
      t.locked do
        assert t.locked?
        assert_raises(IO::Buffer::LockedError) { t.free }
      end
      refute t.locked?
    end

    def test_for_string_and_masks
      assert_equal [0x30, 2, 0x30, 4, 0x30], (IO::Buffer.for("12345") & IO::Buffer.for("\xF8\x8F".b)).get_string.bytes
      assert_equal [0xCE, 0xCD], (~IO::Buffer.for("12")).get_string.bytes
      assert IO::Buffer.for("ab").readonly?
      assert_equal [104, 105, 0], IO::Buffer.string(3) { |q| q.set_string("hi") }.bytes
      err = assert_raises(IO::Buffer::AccessError) { IO::Buffer.for("ab").set_string("z") }
      assert_equal "Buffer is not writable!", err.message
    end
  end
end
