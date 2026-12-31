# rbs_inline: enabled

require "minitest/autorun"

# Mutable Strings shared by reference (decision 543): a String appended to through an alias is one object, as in MRI.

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

def strbuf_same(s) = s

def strbuf_append_rescued(s, x)
  s << x
  ""
rescue TypeError, RangeError => e
  e.class.name
end

class StrbufWriter
  attr_reader :size

  def initialize(buf)
    buf << "init"
    @size = buf.size
  end
end

def strbuf_render_list(buf, items)
  items.each { |it| buf << "<li>" << it << "</li>" }
  buf
end

#: (bool) -> StrbufTests::StrbufSink
def strbuf_pick_sink(loud)
  loud ? StrbufTests::StrbufLoudSink.new : StrbufTests::StrbufSink.new
end

module StrbufTests
  # an object holding its page buffer in an ivar
  class Page
    attr_reader :out

    def initialize = @out = +""
    def tag(name, text) = (@out << "<" << name << ">" << text << "</" << name << ">")
  end

  # an attr_accessor whose String two objects may share
  class Slot
    attr_accessor :buf

    def initialize = @buf = +"s"
    def add(x) = @buf << x
  end

  # a buffer started later than initialize, nil until then
  class LazyLog
    attr_reader :log

    def initialize = @log = nil
    def start = @log = +""
    def add(x) = @log << x
  end

  # a reader that hands out the ivar itself
  class Holder
    def initialize = @s = +"h"
    def get = @s
    def shown = @s
  end

  # decision 586, typed callees: StrbufOther's methods share their names with the classes below and keep a constant
  # String; a join by name would reach it (error O), the type graph's receiver type binds only what the receiver runs.
  class StrbufOther
    KEPT = "kept"

    attr_reader :out

    def initialize = @out = KEPT

    def mark(s)
      @out = s
      self
    end

    def put(s) = @out = s
  end

  # mark returns self: `m.mark(buf).mark(buf)`'s second receiver is a call's value
  class StrbufMarker
    def mark(s)
      s << "*"
      self
    end
  end

  # `out <=> other.out` on a parameter, beside StrbufOther's unrelated out
  class StrbufDoc
    attr_reader :out

    def initialize(s) = @out = s
    def <=>(other) = out <=> other.out
  end

  # a subclass's override, reached through a receiver typed as its superclass
  class StrbufSink
    def put(s) = s << "b"
  end

  class StrbufLoudSink < StrbufSink
    def put(s) = s << "!"
  end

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

    # decision 573: a bang edit replaces the contents every alias sees; nil when nothing changed
    def test_send_literal_on_shared
      a = +"yellow  moon"
      b = a
      b << "!"
      assert_nil a.send(:squeeze!, "z")
      assert_equal 13, a.send(:size)
      a.send(:squeeze!)
      a.public_send(:upcase!)
      assert_equal "YELOW MON!", a
    end

    def test_bang_methods_shared
      s = +"Hello"
      t = s
      assert_same s, s.upcase!
      assert_nil s.upcase!
      assert_equal "HELLO", t
      assert_equal ["HEL", nil], [s.chomp!("LO"), s.chomp!]
      assert_equal "HEL", t
      assert_same s, s.reverse!
      assert_equal "LEH", t
      s.succ!
      assert_equal "LEI", t
      w = +"hello world"
      v = w
      assert_equal ["hell0 w0rld", nil], [w.gsub!("o", "0"), w.sub!("z", "y")]
      assert_equal "hell0 w0rld", v
      f = "ABC".freeze
      assert_raises(FrozenError) { f.upcase! }
    end

    def test_index_set_and_slice_bang_shared
      s = +"hello world"
      t = s
      assert_equal "J", (s[0] = "J")
      s[1, 4] = "ELLO"
      assert_equal "JELLO world", t
      assert_equal ["JELLO ", "world"], [s.slice!(0, 6), t.dup]
      assert_equal ["or", "wld"], [s.slice!(1..2), t.dup]
      s[/l/] = "L"
      s["w"] = "W"
      assert_equal "WLd", t
      assert_equal ["L", nil, "d", "W", nil], [s.slice!(/L/), s.slice!(/z/), s.slice!("d"), s.slice!(0), s.slice!(5)]
      assert_equal "", t
      assert_raises(IndexError) { s[/z/] = "x" }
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

    def test_returned_then_appended
      s = +"a"
      t = strbuf_same(s)
      t << "x"
      assert_equal "ax", s
      assert s.equal?(t)
    end

    def test_untyped_append_argument
      h = { title: "t1", n: 66, none: nil, low: -1, surrogate: 0xD800 }
      s = +"<"
      t = s
      s << h[:title] << "-" << h[:n]
      s.concat(h[:title], h[:n])
      assert_equal "<t1-Bt1B", t
      assert_equal "TypeError", strbuf_append_rescued(s, h[:none])
      assert_equal "RangeError", strbuf_append_rescued(s, h[:low])
      assert_equal "RangeError", strbuf_append_rescued(s, h[:surrogate])
      assert_equal "<t1-Bt1B", t
      plain = +"p"
      plain << h[:title] << h[:n]
      assert_equal "pt1B", plain
    end

    def test_hash_literal_key_copied_when_built
      t = +"a"
      s = t
      h = { t => (s << "x").size }
      assert_equal ["ax"], h.keys
      u = +"q"
      h2 = { u => 1, "z" => (u << "!").size, u => 2 }
      assert_equal ["q!", "z"], h2.keys
      assert_equal 2, h2["q!"]
    end

    def test_element_deleted
      a = +"a"
      rows = [a, +"b"]
      x = rows.delete_at(0)
      x << "1"
      h = { k: +"v" }
      v = h[:k]
      y = h.delete(:k)
      y << "2" if y
      assert_equal "a1", a
      assert_equal "v2", v
    end

    def test_computed_receiver
      a = +"a"
      b = +"b"
      (a.size > 0 ? a : b) << "x"
      assert_equal "ax", a
      assert_equal "b", b
    end

    def test_new_binds_initialize
      s = +"a"
      t = s
      w = StrbufWriter.new(s)
      assert_equal "ainit", t
      assert_equal 5, w.size
    end

    def test_ivar
      pg = Page.new
      before = pg.out
      pg.tag("h1", "t")
      assert_equal "<h1>t</h1>", pg.out
      assert_equal "<h1>t</h1>", before
      assert pg.out.equal?(before)
    end

    def test_attr_into_out_param
      pg = Page.new
      strbuf_render_list(pg.out, %w[a b])
      pg.out << "<footer>"
      assert_equal "<li>a</li><li>b</li><footer>", pg.out
    end

    def test_attr_writer
      a = Slot.new
      a.buf = "lit"
      kept = a.buf
      a.add("!")
      assert_equal "lit!", kept
      a.buf += "?"
      a.add(".")
      assert_equal "lit!", kept
      assert_equal "lit!?.", a.buf
    end

    def test_two_objects_share
      a = Slot.new
      b = Slot.new
      a.buf = b.buf
      a.add("1")
      b.add("2")
      assert_equal "s12", a.buf
      assert a.buf.equal?(b.buf)
      c = a.dup
      c.add("3")
      assert_equal "s123", b.buf
    end

    def test_nil_ivar
      l = LazyLog.new
      assert_nil l.log
      begin
        l.add("x")
        flunk "no NoMethodError"
      rescue NoMethodError => e
        assert_kind_of NoMethodError, e
      end
      l.start
      kept = l.log
      l.add("y")
      assert_equal "y", kept
    end

    def test_returned_then_appended_ivar
      h = Holder.new
      g = h.get
      g << "1"
      h.get << "2"
      assert_equal "h12", h.shown
      assert_equal "h12", g
    end

    def test_class_checks_and_patterns
      buf = +"a"
      t = buf
      buf << "b"
      assert buf.is_a?(String)
      hit = case buf
            when Integer then 1
            when String, Symbol
              buf << "c"
              2
            else 3
            end
      assert_equal 2, hit
      assert_equal "abc", t
      assert buf.is_a?(Comparable)
      refute buf.is_a?(Numeric)
      mod = case buf
            when Numeric, Enumerable then 1
            when Comparable then 2
            end
      assert_equal 2, mod
      matched = case buf
                in String => s then s
                end
      assert matched.equal?(t)
      o = t.empty? ? nil : buf
      seen = case o
             when nil then "nil"
             when String then o
             end
      assert_equal "abc", seen
    end

    def test_destructure_and_splat
      buf = +"a"
      t = buf
      buf << "b"
      a, b = buf
      assert_equal "ab", a
      assert_nil b
      rows = [+"x", +"y"]
      rows.each { |r| r << "!" }
      firsts = []
      rows.each { |f, *rest| firsts << f + rest.size.to_s }
      assert_equal ["x!0", "y!0"], firsts
      assert_equal "ab", t
    end

    def test_plus_equal_then_aliased
      s = +"a"
      t = s
      t << "0"
      s += "x"
      u = s
      s << "y"
      strbuf_grow(u)
      assert_equal "a0", t
      assert_equal "a0xy!", s
      assert s.equal?(u)
    end

    def test_annotated_local_rows
      rows = [] #: Array[String]
      3.times { |i| rows << "r#{i}" }
      rows.each_with_index { |row, i| row << "," << i.to_s }
      assert_equal "r0,0r1,1r2,2", rows.join
    end

    def test_bytesplice
      s = +"hello"
      s.bytesplice(0, 1, "xxx")
      assert_equal "xxxello", s
      t = +"hello"
      t.bytesplice(1..2, "HELLO", 0..1)
      assert_equal "hHElo", t
      u = +"こんにちは"
      u.bytesplice(3, 3, "はは")
      assert_equal "こははにちは", u
      begin
        u.bytesplice(1, 0, "x")
        flunk
      rescue IndexError => e
        assert_equal "offset 1 does not land on character boundary", e.message
      end
      assert_raises(TypeError) { (+"abc").bytesplice(0, "x") }
    end

    def test_typed_callee_call_value
      buf = +"a"
      t = buf
      StrbufMarker.new.mark(buf).mark(buf)
      assert_equal "a**", t
      assert_equal "x", StrbufOther.new.mark("x").out
    end

    def test_typed_callee_parameter
      a = StrbufDoc.new(+"a")
      b = StrbufDoc.new(+"az")
      kept = a.out
      a.out << "z"
      assert_equal 0, a <=> b
      assert_equal "az", kept
      assert_equal "kept", StrbufOther.new.out
    end

    def test_typed_callee_subclass_override
      buf = +"a"
      t = buf
      strbuf_pick_sink(true).put(buf)
      strbuf_pick_sink(false).put(buf)
      assert_equal "a!b", t
      StrbufOther.new.put("y")
    end

    def test_later_argument_appends
      s = +"a"
      t = s
      assert_equal "ax ax", format("%s %s", t, s << "x")
      assert t.include?(s << "b")
      assert_equal "axby-axby", "#{t}-#{s << "y"}"
    end
  end

  # decision 581: delete! and squeeze! with several sets, their intersection
  class StrbufCharSetsTest < Minitest::Test
    def test_delete_and_squeeze_bang_with_several_sets
      s = +"hello"
      assert_equal ["heo", "heo"], [s.delete!("l", "lo"), s]
      t = +"abc"
      assert_nil t.delete!("x", "a-z")
      u = +"aaabbb"
      assert_equal ["aaab", "aaab"], [u.squeeze!("a-z", "b"), u]
      assert_nil u.squeeze!("a-z", "b")
      v = +"aabbcc"
      assert_equal "abbc", v.squeeze!("a-z", "^b", "^d")
    end
  end

  # `||=` through an attribute writer whose variable starts nil keeps the object it was given.
  class SbNilWriter
    attr_accessor :out

    def initialize = @out = nil
  end

  class NilWriterTest < Minitest::Test
    def test_or_assign_keeps_the_object
      o = SbNilWriter.new
      o.out ||= +"a"
      k = o.out
      o.out << "b"
      o.out ||= +"z"
      assert_equal %w[ab ab], [o.out, k]
    end
  end

  class ShiftWriter
    attr_accessor :s

    def initialize = @s = +"x"

    def go(v)
      self.s <<= v
      @s <<= "!"
      self
    end
  end

  # `x <<= v` is `x = x << v`: the String every name holds is appended to (#163).
  class ShiftWriteTest < Minitest::Test
    def test_local_and_its_alias
      s = +"a"
      u = s
      u <<= "b"
      assert_equal %w[ab ab], [s, u]
      t = +"m"
      [1, 2].each { |i| t <<= i.to_s }
      assert_equal "m12", t
    end

    def test_ivar_and_attribute
      w = ShiftWriter.new
      held = w.s
      w.go("y")
      w.s <<= "z"
      assert_equal ["xy!z", "xy!z"], [held, w.s]
    end

    def test_element
      h = { a: +"p" }
      z = h[:a]
      h[:a] <<= "r"
      list = [+"a", +"b"]
      first = list[0]
      list[0] <<= "z"
      assert_equal "pr", z
      assert_equal "pr", h[:a]
      assert_equal %w[az b], list
      assert_equal "az", first
      bits = { n: 1 }
      by = 3
      bits[:n] <<= by
      assert_equal({ n: 8 }, bits)
    end

    def test_other_receivers
      a = [1]
      b = a
      a <<= 2
      n = 1
      n <<= 3
      k = 2
      n <<= k
      assert_equal [[1, 2], 32], [b, n]
    end
  end

  # clone keeps a String frozen; dup and clone(freeze: false) do not.
  class CloneFrozenTest < Minitest::Test
    class Holder
      def initialize(s) = @s = s
      def copy = @s.clone
    end

    def test_clone_of_a_frozen_string
      s = [1].join.freeze
      r = s.clone
      assert_predicate r, :frozen?
      assert_raises(FrozenError) { r << "x" }
      assert_raises(FrozenError) { r.chomp! }
      assert_equal ["1", "1"], [s, r]
      c = Holder.new([2].join.freeze).copy
      assert_raises(FrozenError) { c << "x" }
    end

    def test_unfrozen_copies
      s = [1].join.freeze
      a = s.dup
      b = s.clone(freeze: false)
      a << "x"
      b << "y"
      assert_equal ["1", "1x", "1y"], [s, a, b]
      u = [1].join.clone
      u << "z"
      assert_equal "1z", u
      f = [1].join.clone(freeze: true)
      assert_raises(FrozenError) { f << "z" }
    end

    def test_replace_alone_builds
      r = [1].join
      r.replace("c")
      assert_equal "c", r
    end
  end
end
