# In a program whose mutable Strings are held untyped (decision 619), an operand is read at its turn, a method that
# answers its receiver answers that String, and every edit and test of a String knows one (#305).
require "stringio"

# what the typed analysis cannot follow: it turns the whole program over to untyped mutable Strings
def trigger
  a = +"abc "
  b = a
  a << "x"
  p [a, "c"].min, b, a
end

def order
  s = +"a"
  p s.size + (s << "e").size, s.size + s.upcase!.size
  p "#{s} #{s << "f"} #{s}", [s.size, (s << "g").size, s.size]
  t = +"q"
  h = { t => (t << "r"; 1), size: t.size }
  p h, t == (t << "s"), t.dup.concat(t, t)
end

class Out
  attr_reader :out

  def initialize = @out = +"ab"

  def to_s = @out

  def twice = @out.concat(@out, @out)

  def self_insert = @out.insert(1, @out)

  def add(x) = @out << x
end

def answers_itself
  o = Out.new
  kept = o.to_s
  frozen_later = o.out.itself
  also = o.out.to_s.to_str
  o.add("c")
  p kept, frozen_later, also, kept.equal?(o.out), also.equal?(o.out)
  p o.out.force_encoding("UTF-8").equal?(o.out), o.out.then { |x| x }.equal?(o.out)
  xs = [o.out, "z"].map(&:to_s)
  o.add("d")
  p xs, "#{o}", o.to_s.size
  o.out.freeze
  p kept.frozen?, kept.clone(freeze: false).frozen?, kept.dup.frozen?
  begin
    kept << "e"
  rescue FrozenError => e
    puts e.class
  end
end

def own_argument
  o = Out.new
  o.twice
  p o.out
  o.self_insert
  p o.out
  s = +"xy"
  s.replace(s)
  s.prepend(s, "-")
  p s, s.sub!("x", s), s.tr!("x", "X"), s.squeeze!, s.slice!(0, 2), s
  s[0] = s
  s[/X/] = "[#{s}]"
  p s
end

def compared
  a = +"a"
  b = +"b"
  p a <=> b, b <=> a, a <=> "a", "b" <=> a, a <=> 1, [b, a].sort, [b, a].max, a.between?("a", b)
  p a.eql?("a"), a.hash == "a".hash, "a" == a, a === "a", a.casecmp("A"), a.casecmp?("A")
end

class Holder
  def initialize(s) = @s = s
end
Pair = Struct.new(:l, :r)

def shown
  s = +"in\"side"
  puts Holder.new(s).inspect.sub(/0x\h+/, "0x")
  q = Pair.new(s, [s])
  s << "!"
  p q, { s: s }, q.to_a, s.inspect
  puts Holder.new(s).inspect.sub(/0x\h+/, "0x"), q.to_s
end

def ranges
  a = +"b"
  r = ("a"..a)
  a.replace("c")
  p r.to_a, r.include?("b"), r.map(&:upcase), r.first(2), r.end.equal?(a), r
end

class Kept < StandardError
  def initialize(m) = @m = m

  def message = @m
end

class Loud
  def initialize
    @sound = "..." #: String
  end

  def speak = "says #{@sound}"
end

def raised
  s = +"why"
  begin
    raise Kept.new(s)
  rescue Kept => e
    s << "?"
    puts e.message, e.message.equal?(s)
  end
  puts Loud.new.speak
end

#: (Array[String]) -> void
def keep_name(xs) = xs << "added"

class Log
  attr_reader :lines #: Array[String]

  #: () -> void
  def initialize = @lines = []

  def note(x) = @lines << x
end

# a container's type stays one with the annotated slots it passes through, so a write reaches it
def containers
  names = ["x"]
  keep_name(names)
  parts = "a b".split
  keep_name(parts)
  h = { "k" => ["v"] }
  h.each_value { |v| keep_name(v) }
  log = Log.new
  log.note("in")
  log.lines << 5.to_s
  p names, parts, h, log.lines
  shared = Hash.new(+"")
  shared[:a] << "x"
  shared[:b] << "y"
  p shared[:c], shared.size
  o = Out.new
  o.instance_eval { @out << "!" }
  p o.out
end

#: (Exception) -> Array[String]
def frames(e) = e.backtrace || []

def searched
  a = +"b"
  h = [a, "a"].max
  a << "z"
  p ["z", "bz"].include?(a), [a].include?("bz"), ["bz", :q].include?(a), ["bz"].index(a), ["bz"] - [a], ["bz"].count(a)
  p({ "bz" => 1 }.key?(a), { x: "bz" }.key(a), ["bz"].eql?([a]), h, frames(IOError.new("x")))
  sep = +","
  sep << " "
  p %w[a b].join(sep)
  p "xbzy".sub(a, a << "y"), "a-b".tr(sep, (sep << "-"; "+")), "abc".tr(a[0], (a = "z"; sep << "k"; a))
end

def tested
  s = +"t"
  p s.is_a?(String), String === s, s.respond_to?(:<<), s.respond_to?(:upcase), s.instance_of?(String)
  case s
  when String then s << "u"
  end
  p s
  s << "v" if s in String
  p s, s.send(:<<, "w"), s
  io = StringIO.new
  io << s
  io.puts s
  p io.string
end

trigger
order
answers_itself
own_argument
compared
shown
ranges
raised
containers
searched
tested
