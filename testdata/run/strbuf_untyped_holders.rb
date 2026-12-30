# A String of user code whose holders the typed analysis cannot follow is held untyped: every holder sees each change (decision 619).
class Box
  attr_reader :s
  def initialize(s) = @s = s
end
St = Struct.new(:v)
def same(x) = x
def kw(s:) = s
def rest(*xs) = xs
def edit(s) = s << "e"
#: (untyped) -> untyped
def loose(s) = s << "l"

def local_shovel
  a = +"abc "
  b = a
  a << "x"
  p [a, "c"].min, b, a
end

def local_insert
  a = +"abc "
  b = a
  a.insert(1, "I")
  p [a, "c"].min, b, a
end

def array_concat
  a = +"abc "
  b = [a, a]
  a.concat("x", "y")
  p [a, "c"].min, b[0], a
end

def array_strip
  a = +"abc "
  b = [a, a]
  a.strip!
  p [a, "c"].min, b[0], a
end

def hash_replace
  a = +"abc "
  b = { k: a }
  a.replace("new")
  p [a, "c"].min, b[:k], a
end

def hash_shovel
  a = +"abc "
  b = { k: a }
  a << "x"
  p [a, "c"].min, b[:k], a
end

def ivar_clear
  a = +"abc "
  b = Box.new(a)
  a.clear
  p [a, "c"].min, b.s, a
end

def ivar_upcase
  a = +"abc "
  b = Box.new(a)
  a.upcase!
  p [a, "c"].min, b.s, a
end

def struct_upcase
  a = +"abc "
  b = St.new(a)
  a.upcase!
  p [a, "c"].min, b.v, a
end

def struct_prepend
  a = +"abc "
  b = St.new(a)
  a.prepend("P")
  p [a, "c"].min, b.v, a
end

def ret_sub
  a = +"abc "
  b = same(a)
  a.sub!("b", "Z")
  p [a, "c"].min, b, a
end

def ret_plus
  a = +"abc "
  b = same(a)
  a += "x"
  p [a, "c"].min, b, a
end

def proc_gsub
  a = +"abc "
  b = -> { a }
  a.gsub!(/b/) { "Q" }
  p [a, "c"].min, b.call, a
end

def proc_concat
  a = +"abc "
  b = -> { a }
  a.concat("x", "y")
  p [a, "c"].min, b.call, a
end

def nested_insert
  a = +"abc "
  b = [[a]]
  a.insert(1, "I")
  p [a, "c"].min, b[0][0], a
end

def nested_sub
  a = +"abc "
  b = [[a]]
  a.sub!("b", "Z")
  p [a, "c"].min, b[0][0], a
end

def tern_prepend
  a = +"abc "
  b = 1 > 0 ? a : +""
  a.prepend("P")
  p [a, "c"].min, b, a
end

def tern_slice
  a = +"abc "
  b = 1 > 0 ? a : +""
  a.slice!(0)
  p [a, "c"].min, b, a
end

def multi_slice
  a = +"abc "
  b, c = a, 1
  a.slice!(0)
  p [a, "c"].min, b, a
end

def multi_meth
  a = +"abc "
  b, c = a, 1
  edit(a)
  p [a, "c"].min, b, a
end

def opt_index
  a = +"abc "
  b = nil
  b ||= a
  a[0] = "J"
  p [a, "c"].min, b, a
end

def opt_replace
  a = +"abc "
  b = nil
  b ||= a
  a.replace("new")
  p [a, "c"].min, b, a
end

def each_strip
  a = +"abc "
  b = nil
  [a].each { |x| b = x }
  a.strip!
  p [a, "c"].min, b, a
end

def each_gsub
  a = +"abc "
  b = nil
  [a].each { |x| b = x }
  a.gsub!(/b/) { "Q" }
  p [a, "c"].min, b, a
end

def kw_plus
  a = +"abc "
  b = kw(s: a)
  a += "x"
  p [a, "c"].min, b, a
end

def kw_index
  a = +"abc "
  b = kw(s: a)
  a[0] = "J"
  p [a, "c"].min, b, a
end

def rest_meth
  a = +"abc "
  b = rest(a, a)
  edit(a)
  p [a, "c"].min, b[1], a
end

def rest_untyped
  a = +"abc "
  b = rest(a, a)
  loose(a)
  p [a, "c"].min, b[1], a
end

def push_untyped
  a = +"abc "
  b = []
  b << a
  loose(a)
  p [a, "c"].min, b.last, a
end

def push_clear
  a = +"abc "
  b = []
  b << a
  a.clear
  p [a, "c"].min, b.last, a
end

def dig_shovel
  a = +"abc "
  b = { x: { y: a } }
  a << "x"
  p [a, "c"].min, b.dig(:x, :y), a
end

def dig_insert
  a = +"abc "
  b = { x: { y: a } }
  a.insert(1, "I")
  p [a, "c"].min, b.dig(:x, :y), a
end

def annot_concat
  a = +"abc "
  b = [] #: Array[String]
  b << a
  a.concat("x", "y")
  p [a, "c"].min, b.max, a
end

def annot_strip
  a = +"abc "
  b = [] #: Array[String]
  b << a
  a.strip!
  p [a, "c"].min, b.max, a
end

local_shovel
local_insert
array_concat
array_strip
hash_replace
hash_shovel
ivar_clear
ivar_upcase
struct_upcase
struct_prepend
ret_sub
ret_plus
proc_gsub
proc_concat
nested_insert
nested_sub
tern_prepend
tern_slice
multi_slice
multi_meth
opt_index
opt_replace
each_strip
each_gsub
kw_plus
kw_index
rest_meth
rest_untyped
push_untyped
push_clear
dig_shovel
dig_insert
annot_concat
annot_strip

def check_max
  a = +"a"
  b = a
  b << "x"
  p [a, "c"].max, [a, "b"].sort, [a].to_h { |x| [x, 1] }, [a].each_slice(1).to_a
end
check_max

def check_then
  a = +"a"
  a.then { |x| x << "b" }
  a.tap { |x| x << "c" }
  p a
end
check_then

def check_each
  xs = %w[a b].map(&:dup)
  xs.each { |x| x << "!" }
  xs.first << "?"
  p xs
end
check_each

def check_mixed
  xs = [+"a", 1, nil]
  xs.each { |x| x << "b" if x.is_a?(String) }
  p xs
end
check_mixed

def check_arr
  xs = [] #: Array[String]
  a = +"a"
  xs << a
  p xs.max
  a << "x"
  p xs, xs.join("-"), xs.include?("ax")
end
check_arr

def check_hash
  h = {} #: Hash[Symbol, String]
  a = +"a"
  h[:k] = a
  p [a, "b"].max
  a << "x"
  p h, h[:k]
end
check_hash

def check_reads
  a = +"abc"
  b = a
  b << "d"
  p [a, "z"].max, a.size, a[0], a + "e", "#{a}!", a == "abcd", a.upcase, a.chars, a =~ /c/, a.to_sym, a.hash == "abcd".hash
  case a
  when "abcd" then puts "eq"
  end
  case a
  when String then puts "str"
  end
  p a.class, a.is_a?(String), a.start_with?("a"), a <=> "b", a * 2, a.frozen?, a.split("b")
  puts a, a.length + 1
  printf("%s\n", a)
end
check_reads

def check_setbyte
  s = +"ab"
  t = s
  s << "c"
  p [s, "z"].max
  s.setbyte(0, 65)
  s.setbyte(-1, 90)
  begin
    s.setbyte(9, 1)
  rescue IndexError => e
    p e.message
  end
  p t
end
check_setbyte

def up(s) = s.upcase!
bang_a = +"abc"
up(bang_a)
bang_a.gsub!("B", "-")
bang_a.sub!(/C/) { "d" }
p bang_a

def tag(s) = s << ">"
plus_a = "<" + "b"
tag(plus_a)
plus_c = 12.to_s
tag(plus_c)
p plus_a, plus_c

BUF = +""
def log(x) = BUF << x
log("a")
log("b")
p BUF

#: (String) -> String
def shout(s) = s.upcase
#: () -> String
def make = +"m"
ret_a = make
ret_b = ret_a
ret_b << "x"
p [ret_a, "b"].max
p shout(ret_a), ret_a

$log = +"" #: String
class K
  @@buf = +""
  def self.add(x) = @@buf << x
  def self.buf = @@buf
end
$log << "a"
$log << "b"
K.add("q")
p $log, K.buf
