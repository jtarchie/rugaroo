# What the second batch of popular gems needed (decision 663).
require "monitor"
require "set"

# a Hash subclass's [] alias, new on self and on a held class
class Ms < Hash
  def initialize(src = nil, default = nil, &blk)
    super(default)
    src&.each { |k, v| self[k.to_s] = v }
  end
  class << self
    alias [] new
  end
  def self.mk(a) = new(a)
  def self.mk2(*a, &b) = new(*a, &b)
  X = 1 #:nodoc:
  def again(h) = self.class.new(h)
end

class Mt < Hash
  def initialize(src = nil) = (super(); src&.each { |k, v| self[k.to_s] = v })
  def self.mk(*a) = new(*a)
end

class Mu < Mt; end

# a Hash subclass's own merge over dup, and a module's super into Time#strftime
class Dh < Hash
  def merge(other)
    nd = dup
    other.each { |k, v| nd[k] = block_given? ? yield(k, self[k], v) : v }
    nd
  end
end

module Wo
  def strftime(format)
    format = format.gsub("%Z") { "ZZ" }
    super
  end
end

class Tw < Time
  include Wo
end

# inspect(*a) and to_s(*a) over a Set, a Hash and an object
module Sy
  %i[inspect to_s].each { |m| define_method(m) { |*a, &b| super(*a, &b) } }
end

class Cs < ::Set
  def inspect(*a) = super
  def to_s(*a) = super
end

class Ch < ::Hash
  def inspect(*a) = super
  def to_s(*a) = super
end

class Ob
  def to_s(*a) = "ob#{a.size}"
  def inspect(*a) = super
end

# one module's super into a core method and a class's own
module Wz
  def strftime(format)
    super(format.gsub("%Z") { "ZZ" })
  end
end

class Ts
  def strftime(format) = "ts" + format.to_s
end

class Tz < Time
  include Wz
end

class Tx < Ts
  include Wz
end

# alias_method sent in self.included, and Dir.foreach
module Pi
  def self.included(base)
    base.send :alias_method, :hash_inspect, :inspect
    base.send :alias_method, :inspect, :pretty
  end

  def pretty = "#<#{self.class} #{size}>"
end

class Hh < Hash
  include Pi
end

class Pl
  include Pi
  def size = 3
  def inspect = "own"
end

def files(d) = Dir.foreach(d).reject { |x| x.start_with?(".") }.sort

def each_file(d)
  Dir.foreach(d) { |f| yield f }
end

class H2 < Hash
  include Pi
end

class H3 < H2
  def extra = 1
end

# a file that opens with a missing gem under rescue LoadError; Gem::Deprecate
begin
  require "survey2/native"
rescue LoadError
  require "survey2/pure"
end
class Uq
  class << self
    def old = 4
    extend Gem::Deprecate
    deprecate :old, "neu", 2023, 4
  end
end

# map.with_index on an untyped receiver
class Ue
  def a(x) = x.map.with_index { |v, i| i.odd? ? v : v.to_s + "!" }.join
  def b(x) = x.each_with_index.map { |v, i| [i, v] }
  def c(x) = x.map.with_index(1) { |v, i| [v, i] }
  def e(x) = x.flat_map.with_index { |v, i| [v] * i }
  def g(x) = x.map.with_index { |(k, v), i| [k, v, i] }
end

# !~ on a Regexp
class Nm
  def a(v) = (v = "[#{v}]" if /\A\[.*\]\z/ !~ v && /:/ =~ v; v)
  def b(r, v) = r !~ v
  def c(v) = /a/ !~ v
end

# a Module.new marker in an ivar, then a String?
class Qq
  NONE = Module.new.freeze
  attr_reader :query

  def initialize(q)
    self.query = q
  end

  def query=(q)
    @query = q
    @nq = NONE
  end

  def nq(*flags)
    return nil unless self.query
    return @nq if flags.empty? && @nq != NONE

    nq = begin
      pairs = query.split("&", -1)
      pairs.sort! if flags.include?(:sorted)
      c = pairs.map do |pair|
        pair.upcase
      end.join("&")
      c == "" ? nil : c
    end
    force(nq)
    @nq = nq if flags.empty?
    nq
  end

  def force(s)
    s.force_encoding("UTF-8") if s && s.encoding != Encoding::UTF_8
  end
end

# super in an iterator, and through an alias of one
class Back
  def initialize; @h = {}; end

  def []=(k, v)
    @h[k] = v
  end

  def each_pair
    @h.each_pair do |k, v|
      yield k, v
    end
    self
  end
end

class Front < Back
  def each_key
    each_pair { |k, v| yield k }
  end

  def each_value
    each_pair { |k, v| yield v }
  end

  def each_pair
    return enum_for :each_pair unless block_given?

    super
  end
  alias_method :each, :each_pair unless method_defined?(:each)
  def key(value)
    each_pair { |k, v| return k if v == value }
    nil
  end
end

# a signed block passed on with &
class Mem
  def initialize(o = {})
    @r = {}
    @guard = o[:g] || Monitor.new
  end
  attr_reader :guard

  def transaction(&)
    guard.synchronize(&)
  end

  def add(k, v)
    guard.synchronize { @r[k] = v }
  end

  def get(k) = @r[k]
end

class Bk
  def initialize(s) = @store = s
  attr_reader :store

  def go
    store.transaction { store.add(:a, 1) }
  end
end

# a signed -> Money from new in an extended module
class Mon
  module Cons
    def empty(c = default_c) = new(0, c)
    alias zero empty
    def us(cents) = new(cents, "USD")
  end
  extend Cons
  class << self
    attr_accessor :default_c
  end
  self.default_c = "EUR"
  attr_reader :f, :c

  def initialize(f, c = self.class.default_c, **o)
    @f = f
    @c = c
  end

  def dup_with(**o) = self.class.new(o[:f] || f, o[:c] || c)
  def ==(o) = o.is_a?(Mon) && f == o.f
  def show = "#{f} #{c}"
end

# an untyped <=> signature under Comparable
class Cur
  include Comparable
  attr_reader :n

  def initialize(n) = @n = n

  def <=>(o)
    if n.nil? || o.n.nil?
      n.to_s <=> o.n.to_s
    else
      n <=> o.n
    end
  end
end
