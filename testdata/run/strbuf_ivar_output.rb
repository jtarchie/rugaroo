# Mutable Strings held in instance variables and attributes (decision 543, phase B): each case prints what MRI prints.
# Method names that would join unrelated cases (`add`) carry the case number: callees by name are phase C.

# a01_share
class Pg01
  attr_accessor :out
  def initialize = @out = +"x"
end
def iv01_run
  a = Pg01.new
  b = Pg01.new
  a.out = b.out
  a.out << "1"
  b.out << "2"
  p a.out, b.out, a.out.equal?(b.out)
end

# a02_dup
class Pg02
  attr_reader :out
  def initialize = @out = +"x"
  def add02(s) = @out << s
end
def iv02_run
  a = Pg02.new
  b = a.dup
  c = a.clone
  b.add02("1")
  c.add02("2")
  p a.out, b.out, c.out, a.out.equal?(b.out)
end

# a03_freeze
class Pg03
  attr_reader :out
  def initialize = @out = +"x"
  def add03(s) = @out << s
end
def iv03_run
  a = Pg03.new
  a.freeze
  a.add03("1")
  p a.out, a.frozen?, a.out.frozen?
  a.out.freeze
  begin
    a.add03("2")
  rescue FrozenError => e
    p e.class
  end
  p a.out
end

# a04_sameexpr
class Pg04
  def initialize = @out = +"a"
  def go
    x = [@out.dup, (@out << "b"), @out]
    p x
    puts @out, (@out << "c")
    s = "#{@out}#{@out << "d"}#{@out}"
    p s
    p(@out.size + (@out << "e").size)
  end
end
def iv04_run
  Pg04.new.go
end

# a05_reassign
class Pg05
  attr_reader :out
  def initialize = @out = +"a"
  def add05(s) = @out << s
  def reset = @out = "plain"
end
def iv05_run
  a = Pg05.new
  k = a.out
  a.add05("1")
  a.reset
  a.add05("2")
  p a.out, k
end

# a07_nil
class Pg06
  attr_reader :out
  def initialize = @out = nil
  def start = @out = +""
  def add06(s) = @out << s
end
def iv06_run
  a = Pg06.new
  p a.out
  begin
    a.add06("x")
  rescue NoMethodError => e
    puts e.message
  end
  a.start
  k = a.out
  a.add06("y")
  p a.out, k
end

# a08_lazy
class Pg07
  def buf = @out ||= +""
  def add07(s) = buf << s
  def out = @out
end
def iv07_run
  a = Pg07.new
  p a.out
  a.add07("x")
  k = a.buf
  a.add07("y")
  p a.out, k
end

# a09_returned
class Pg08
  def initialize = @out = +"a"
  def buf = @out
  def show = @out
end
def iv08_run
  o = Pg08.new
  b = o.buf
  b << "x"
  o.buf << "y"
  p o.show, b
end

# a10_inherit
class Base09
  def initialize = @out = +"a"
  def out = @out
end
class Sub09 < Base09
  def add09(s) = @out << s
end
def iv09_run
  o = Sub09.new
  k = o.out
  o.add09("b")
  p o.out, k
end

# a14_multi
class Pg10
  def go
    s = +"a"
    @a, @b = s, s
    @a << "1"
    p @a, @b, s
  end
end
def iv10_run
  Pg10.new.go
end

# a22_writer
class Pg11
  attr_accessor :out
end
def iv11_run
  o = Pg11.new
  o.out = "lit"
  k = o.out
  o.out << "x"
  p o.out, k
end

# a23_opattr
class Pg12
  attr_accessor :out
  def initialize = @out = +"a"
end
def iv12_run
  o = Pg12.new
  k = o.out
  o.out << "b"
  o.out += "c"
  o.out << "d"
  p o.out, k
end

# a25_block
class Pg13
  def initialize = @out = +""
  def go(items)
    items.each { |i| @out << i << "," }
    @out
  end
end
def iv13_run
  o = Pg13.new
  r = o.go(%w[a b])
  o.go(%w[c])
  p r
end

# a26_twoclasses
class A14
  def initialize = @out = +"a"
  def add14(s) = @out << s
  def out = @out
end
class B14
  def initialize = @out = "b"
  def out = @out
end
def iv14_run
  x = A14.new
  y = B14.new
  k = x.out
  x.add14("1")
  p x.out, y.out, k
end

# a27_ctorarg
class W15
  attr_reader :buf
  def initialize(buf) = @buf = buf
  def w(s) = @buf << s
end
def iv15_run
  out = +""
  a = W15.new(out)
  b = W15.new(out)
  a.w("1")
  b.w("2")
  p out, a.buf.equal?(b.buf)
end

# a29_compare
class Pg16
  attr_reader :out
  def initialize = @out = +"a"
  def add16(s) = @out << s
end
def iv16_run
  o = Pg16.new
  o.add16("b")
  p o.out == "ab", o.out.size, o.out.upcase, o.out.include?("b"), o.out.object_id == o.out.object_id
end

# b02_send
class Pg17
  attr_accessor :out
  def initialize = @out = +"a"
end
def iv17_run
  o = Pg17.new
  o.out << "b"
  x = o.send(:out)
  x << "c"
  p o.out
  p [o].map(&:out)
end

# c01_annattr
class Pg18
  attr_accessor :out #: String
  def initialize = @out = +"a"
end
def iv18_run
  o = Pg18.new
  k = o.out
  o.out << "b"
  o.out = +"n"
  o.out << "c"
  p o.out, k
end

# c02_rbsivar
class Pg19
  # @rbs @out: String
  def initialize = @out = +"a"
  def add19(s) = @out << s
  def out = @out
end
def iv19_run
  o = Pg19.new
  k = o.out
  o.add19("b")
  p o.out, k
end

# c03_trailing
class Pg20
  def initialize
    @out = +"a" #: String
  end
  def add20(s) = @out << s
  def out = @out
end
def iv20_run
  o = Pg20.new
  k = o.out
  o.add20("b")
  p o.out, k
end

# c04_annattr_opt
class Pg21
  attr_accessor :out #: String?
end
def iv21_run
  o = Pg21.new
  p o.out
  o.out = +"a"
  k = o.out
  o.out << "b"
  o.out = nil
  p o.out, k
end

# c05_modann
module Adds22
  # @rbs @out: String
  def add22(s) = @out << s
end
class Pg22
  include Adds22
  def initialize = @out = +"a"
  def out = @out
end
def iv22_run
  o = Pg22.new
  k = o.out
  o.add22("b")
  p o.out, k
end

# d01_rowsann
class Pg23
  attr_reader :rows
  def initialize
    @rows = [] #: Array[String]
  end
  def row
    r = +"r"
    @rows << r
    r
  end
  def close = @rows.each { |r| r << ";" }
end
def iv23_run
  o = Pg23.new
  a = o.row
  o.row
  o.close
  p o.rows, a
end

# d02_hashivar
class Pg24
  def initialize = @parts = { head: +"<h>", body: +"<b>" }
  def add24(k, s) = @parts[k] << s
  def parts = @parts
end
def iv24_run
  o = Pg24.new
  h = o.parts[:head]
  o.add24(:head, "1")
  o.add24(:body, "2")
  p o.parts, h
end

# d03_crossclass
class A25
  attr_accessor :out
  def initialize = @out = +"a"
end
class B25
  attr_accessor :buf
  def initialize = @buf = +"b"
  def add25(s) = @buf << s
end
def iv25_run
  a = A25.new
  b = B25.new
  b.buf = a.out
  b.add25("1")
  p a.out, b.buf
end

# d04_ivar_into_param
def iv26_fill(buf, n)
  n.times { |i| buf << i.to_s }
  buf
end
class Pg26
  def initialize = @out = +""
  def go = iv26_fill(@out, 3)
  def out = @out
end
def iv26_run
  o = Pg26.new
  r = o.go
  r << "!"
  p o.out
end

# d05_subclass_init
class Base27
  attr_reader :out
  def initialize = @out = +"base"
end
class Sub27 < Base27
  def initialize
    super
    @out << "+sub"
  end
end
def iv27_run
  s = Sub27.new
  p s.out, Base27.new.out
end

# d06_ivar_other_method_init
class Pg28
  def reset = @out = +""
  def add28(s) = (@out << s; self)
  def out = @out
end
def iv28_run
  o = Pg28.new
  o.reset
  o.add28("a").add28("b")
  p o.out
end

# d07_return_append
class Pg29
  def initialize = @out = +""
  def get = @out
end
def iv29_run
  o = Pg29.new
  o.get << "x"
  y = o.get
  y << "y"
  p o.get
end

# d08_eq_hash
class Pg30
  attr_reader :out
  def initialize = @out = +"k"
  def add30(s) = @out << s
end
def iv30_run
  a = Pg30.new
  b = Pg30.new
  p a.out == b.out, a.out.eql?(b.out), a.out.hash == b.out.hash
  a.add30("1")
  p a.out == b.out, a.out <=> b.out
  h = {}
  h[a.out] = 1
  a.add30("2")
  p h, h.key?("k1"), h.key?(a.out)
end

# d09_freeze_ivar
class Pg31
  attr_reader :out
  def initialize = @out = +"k"
  def add31(s) = @out << s
  def lock = @out.freeze
end
def iv31_run
  a = Pg31.new
  a.lock
  begin
    a.add31("x")
  rescue => e
    p e.class
  end
  p a.out, a.out.frozen?
end

# d10_plain_later
class Pg32
  attr_reader :out
  def initialize = @out = +"k"
  def add32(s) = @out << s
  def set(v) = @out = v
end
def iv32_run
  a = Pg32.new
  a.set("lit".upcase)
  a.add32("x")
  p a.out
end

# e01_tos
class Pg33
  def initialize = @out = +"a"
  def go
    x = @out.to_s
    y = @out.itself
    z = @out.dup
    @out << "b"
    p x, y, z
  end
end
def iv33_run
  Pg33.new.go
end

# e02_container
class Pg34
  def initialize
    @out = +"a"
    @list = [@out]
    @h = { k: @out }
  end
  def add34(s) = @out << s
  def show = p(@list, @h)
end
def iv34_run
  o = Pg34.new
  o.add34("b")
  o.show
end

# e04_case
class Pg35
  def initialize = @out = +"a"
  def add35(s) = @out << s
  def kind
    case @out
    when "ab" then :ab
    when /a/ then :a
    else :none
    end
  end
end
def iv35_run
  o = Pg35.new
  p o.kind
  o.add35("b")
  p o.kind
end

# e11_dupivar_ref
class Pg36
  attr_reader :out, :log
  def initialize
    @out = +"a"
    @log = @out
  end
  def add36(s) = @out << s
  def reset = @out = +""
end
def iv36_run
  o = Pg36.new
  o.add36("b")
  o.reset
  o.add36("c")
  p o.out, o.log
end

# e12_ivar_to_param_kept
class Keep37
  def initialize = @all = []
  def keep(s) = @all << s
  def all = @all
end
class Pg37
  def initialize = @out = +"a"
  def add37(s) = @out << s
  def give(k) = k.keep(@out)
end
def iv37_run
  k = Keep37.new
  o = Pg37.new
  o.give(k)
  o.add37("b")
  p k.all
end

# e14_union2
class Pg38
  attr_reader :out
  def initialize = @out = +"a"
  def add38(s) = @out << s
end
class Other38
  def out = "other"
end
def iv38_run
  o = Pg38.new
  x = ARGV.empty? ? o : Other38.new
  v = x.out
  o.add38("b")
  p v
end

# e15_hash_of_objs
class Pg39
  attr_reader :out
  def initialize = @out = +"a"
  def add39(s) = @out << s
end
def iv39_run
  h = { a: Pg39.new, b: Pg39.new }
  h.each_value { |pg| pg.add39("x") }
  h[:a].add39("y")
  p h.transform_values(&:out)
end

# e16_inspect_late
class Pg40
  def initialize = @out = +"a"
  def add40(s) = (@out << s; 1)
end
def iv40_run
  o = Pg40.new
  p(o.inspect.size > 0, o.add40("b"))
  puts o.inspect.include?("ab")
end

# f04_selfcat
class Pg41
  attr_reader :out
  def initialize = @out = +"ab"
  def dbl = @out << @out
  def cat2 = @out.concat(@out, @out)
  def rep = @out.replace("r")
  def clr = @out.clear
end
def iv41_run
  o = Pg41.new
  k = o.out
  o.dbl
  p k
  o.cat2
  p k
  o.rep
  p k
  o.clr
  p k, k.equal?(o.out)
end

# f05_selfwriter
class Pg42
  attr_accessor :out
  def initialize(o) = self.out = o
  def add42(s) = out << s
end
def iv42_run
  s = +"a"
  o = Pg42.new(s)
  o.add42("b")
  p s
end

# f06_override
class Base43
  def initialize = @out = +"a"
  def out = @out
  def add43(s) = out << s
end
class Sub43 < Base43
  def out = "fixed"
end
def iv43_run
  b = Base43.new
  b.add43("1")
  x = Sub43.new
  x.add43("2")
  p b.out, x.out
end

# f07_alias
class Pg44
  attr_reader :out
  alias_method :o2, :out
  def initialize = @out = +"a"
end
def iv44_run
  o = Pg44.new
  o.out << "b"
  p o.o2
end

# a20_send
class Pg45
  attr_accessor :out
  def initialize = @out = +"a"
end
def iv45_run
  o = Pg45.new
  o.out << "b"
  x = o.send(:out)
  p x
  p [o].map(&:out)
  o.public_send(:out=, "z")
  p o.out
end

# h01_ivplus
class Pg46
  def initialize = @out = +"a"
  def add46(s) = @out << s
  def go
    t = @out
    @out += "c"
    @out << "d"
    p t, @out
  end
  def andw
    t = @out
    @out &&= +"n"
    @out << "e"
    p t, @out
  end
end
def iv46_run
  o = Pg46.new
  o.add46("b")
  o.go
  o.andw
end

# h05_status
class Status47
  attr_reader :out
  def initialize = @out = +"a"
  def add47(s) = @out << s
end
def iv47_run
  s = Status47.new
  k = s.out
  s.add47("b")
  p k
end

# h07_compact
def iv48_run
  a = +"a"
  b = +"b"
  rows = [a, nil, b]
  c = rows.compact
  c[0] << "1"
  full = [a, b]
  d = full.compact
  d[1] << "2"
  p a, b, c, d, rows, c[0].equal?(a)
end

# g01_nilelem
def iv49_run
  a = +"a"
  rows = [a, nil]
  rows[0] << "x" if rows[0]
  t = a
  puts rows.join(",")
  p rows
  p rows.include?(nil), rows.compact.size
  h = { k: a, n: nil }
  p h
  puts "#{rows}"
  p t
end

# strbuf_method_keep_ivar
class Box50
  attr_reader :v
  def initialize(v)
    @v = v
  end
end
def iv50_run
  s = +"a"
  t = s
  b = Box50.new(s)
  s << "b"
  p b.v, t
end

# strbuf_attr_named_like_fresh
class O51
  def initialize = @b = +"b"
  attr_reader :b
end
def iv51_run
  o = O51.new
  x = o.b
  y = x
  x << "1"
  p o.b, y
end

# strbuf_user_strip_keeps
class Keep52
  def initialize = @s = "a".dup
  def strip = @s
  def shown = @s
end
def iv52_run
  k = Keep52.new
  x = k.strip
  x << "b"
  p k.shown
end

# strbuf_attribute_receiver
class O53
  def initialize = @name = +"n"
  attr_reader :name
end
def iv53_run
  o = O53.new
  o.name << "x"
  p o.name
end

# strbuf_callee_after_caller: an ivar passed to a method whose def comes later in the file
class Pg54
  def initialize = @out = +""
  def list = render54(@out)
  def via_attr = render54(out)
  attr_reader :out
end
def render54(buf)
  buf << "<ul>"
end
class Pg55
  def initialize = @out = +"x"
  def list = fill(@out, tail: "y")
  def fill(buf, tail:)
    buf << tail
  end
  def show = @out
end
def iv54_run
  pg = Pg54.new
  pg.list
  pg.via_attr
  p pg.out
  q = Pg55.new
  q.list
  p q.show
end

# a55_same_name: two classes of one last name in different modules are two classes
module Iv55A
  class Page
    def initialize = @out = +"x"
    def add55(s) = @out << s
    def out = @out
  end
end
module Iv55B
  TITLE = "fixed"
  class Page
    def initialize = @out = TITLE
    def out = @out
  end
end
def iv55_run
  a = Iv55A::Page.new
  t = a.out
  a.add55("1")
  b = Iv55B::Page.new
  p t, a.out, b.out, t.equal?(a.out)
end

# a56_prelude_last_name: a program class named like a library one (Enumerator::Lazy) is the program's
module Iv56
  class Lazy
    def initialize = @buf = +""
    def add56(s) = @buf << s
    def buf = @buf
  end
end
def iv56_run
  l = Iv56::Lazy.new
  b = l.buf
  l.add56("z")
  p b, l.buf
end


iv01_run
iv02_run
iv03_run
iv04_run
iv05_run
iv06_run
iv07_run
iv08_run
iv09_run
iv10_run
iv11_run
iv12_run
iv13_run
iv14_run
iv15_run
iv16_run
iv17_run
iv18_run
iv19_run
iv20_run
iv21_run
iv22_run
iv23_run
iv24_run
iv25_run
iv26_run
iv27_run
iv28_run
iv29_run
iv30_run
iv31_run
iv32_run
iv33_run
iv34_run
iv35_run
iv36_run
iv37_run
iv38_run
iv39_run
iv40_run
iv41_run
iv42_run
iv43_run
iv44_run
iv45_run
iv46_run
iv47_run
iv48_run
iv49_run
iv50_run
iv51_run
iv52_run
iv53_run
iv54_run
iv55_run
iv56_run
