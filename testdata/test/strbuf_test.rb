# rbs_inline: enabled

require "minitest/autorun"

# Mutable Strings shared by reference (decision NNN, spike): a String appended to through an alias is one object, as in MRI.

def strbuf_add_field(line, value, first)
  line << "," unless first
  line << value
  line
end

def strbuf_build_row(fields)
  line = +""
  fields.each_with_index { |f, i| strbuf_add_field(line, f, i == 0) }
  line
end

def strbuf_grow(s)
  s << "!"
end

def strbuf_decorate(rows)
  rows.each { |r| r << ";" }
end

module StrbufTests
  class StrbufTest < Minitest::Test
    def test_alias_local
      s = +"a"
      t = s
      s << "b"
      assert_equal "ab", t
      assert t.equal?(s)
    end

    def test_append_value_kept
      s = +"a"
      t = (s << "b")
      s << "c"
      assert_equal "abc", t
    end

    def test_element
      rows = [+"a", +"b"]
      rows.each { |r| r << "\n" }
      assert_equal "a\nb\n", rows.join
      assert_equal "b\n", rows[1]
      assert_equal 2, rows.size
    end

    def test_element_index
      rows = [+"a", +"b"]
      rows[0] << "x"
      rows.last << "y"
      assert_equal "ax", rows[0]
      assert_equal "by", rows[1]
    end

    def test_element_local
      rows = [+"a", +"b"]
      x = rows[0]
      x << "1"
      assert_equal "a1", rows[0]
    end

    def test_built_rows
      rows = []
      rows << strbuf_build_row(%w[a b])
      rows << strbuf_build_row(%w[c])
      rows.each { |r| r << "\n" }
      assert_equal "a,b\nc\n", rows.join
    end

    def test_param_append_seen
      s = +"a"
      t = s
      strbuf_grow(s)
      strbuf_grow(t)
      assert_equal "a!!", s
    end

    def test_container_param
      rows = [+"a", +"b"]
      first = rows[0]
      strbuf_decorate(rows)
      assert_equal "a;b;", rows.join
      assert_equal "a;", first
    end

    def test_hash_key_snapshot
      buf = +"a"
      t = buf
      h = {}
      h[buf] = 1
      buf << "x"
      assert_nil h[buf]
      assert_equal 1, h["a"]
      assert_equal "ax", t
    end

    def test_hash_value_shared
      buf = +"a"
      h = { k: buf }
      h[:k] << "x"
      assert_equal "ax", buf
    end

    def test_freeze
      s = +"a"
      t = s
      t.freeze
      assert s.frozen?
      raised = false
      begin
        s << "x"
      rescue FrozenError
        raised = true
      end
      assert raised
      assert_equal "a", s
    end

    def test_dup_is_new
      s = +"a"
      t = s
      d = s.dup
      s << "b"
      assert_equal "a", d
      assert_equal "ab", t
      refute d.equal?(s)
    end

    def test_identity
      s = +"a"
      t = s
      s << "b"
      assert t.equal?(s)
      assert s.to_s.equal?(s)
      assert s.itself.equal?(t)
      assert((+s).equal?(s))
      assert s.object_id == t.object_id
    end

    def test_plus_equal_rebinds
      s = +"a"
      t = s
      s += "x"
      assert_equal "a", t
      assert_equal "ax", s
    end

    def test_replace_clear_shared
      s = +"abc"
      t = s
      snap = s.dup
      s.replace("z")
      assert_equal "z", t
      assert_equal "abc", snap
      s.clear
      assert_equal "", t
      s << "new"
      assert_equal "new", t
    end

    def test_lambda_capture
      s = +"a"
      add = -> { s << "b" }
      add.call
      add.call
      assert_equal "abb", s
    end

    def test_concat_self
      s = +"ab"
      t = s
      s.concat(s, s)
      assert_equal "ababab", t
      s << s
      assert_equal "abababababab", t
    end

    def test_codepoint
      s = +"a"
      t = s
      s << 66
      assert_equal "aB", t
    end

    def test_interpolation_snapshot
      s = +"a"
      t = s
      i = "#{s}"
      s << "b"
      assert_equal "a", i
      assert_equal "ab-ab", "#{t}-#{s}"
    end

    def test_later_argument_appends
      s = +"a"
      t = s
      assert_equal "ax ax", format("%s %s", t, s << "x")
      assert t.include?(s << "b")
      assert_equal "axby-axby", "#{t}-#{s << "y"}"
    end
  end
end
