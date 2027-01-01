# Shapes of hashie, mime-types, money, bindata, builder, tzinfo and concurrent-ruby (decision 664).

# method(:x).arity on an untyped object
class Ta; def to_hash = { a: 1 }; end
class Tb; def to_hash(o = {}) = { b: o }; end
class Tc < Tb; end
class Td; def to_hash(x, y) = 1; end
class Te < Hash; end

module Conv
  def self.go(o)
    o.method(:to_hash).arity.zero? ? o.to_hash : o.to_hash({ k: 1 })
  end

  def self.ar(o) = o.method(:to_hash).arity
end

# a shift of 32 on an untyped Integer
module Sg
  def self.s64(high, low)
    unsigned = (high << 32) | low
    unsigned >= 0x8000000000000000 ? unsigned - 0x10000000000000000 : unsigned
  end

  def self.all(s) = s.unpack("NN")

  def self.go(s)
    h, l = all(s)
    s64(h, l)
  end
end

# a singleton class's define_method cache in method_missing
module Mk
  class Base
    def initialize; @out = []; end
    attr_reader :out

    def method_missing(sym, *args, &block)
      cache(sym)
      tag(sym, *args, &block)
    end

    def respond_to_missing?(*) = true

    def tag(s, *a)
      @out << [s, a]
      yield if block_given?
      self
    end

    def cache(sym)
      class << self; self; end.class_eval do
        unless method_defined?(sym)
          define_method(sym) do |*args, &block|
            tag(sym, *args, &block)
          end
        end
      end
    end
  end
end

# a subclass's method before the superclass's method_missing
module Sb
  class Base
    def tag(n) = [open_it(n), shown(n), self.pub(n), other(n)]
    def method_missing(name, *args) = "missing #{name} #{args.inspect}"
    def respond_to_missing?(*) = true
  end

  class Kid < Base
    def pub(n) = "kid pub #{n}"

    private

    def open_it(n) = "kid #{n}"
    def shown(n) = "kid shown #{n}"
  end

  class Kid2 < Base; end
end

# constants assigned together from one value
module Xc
  TAB = { 128 => 8364, 130 => 8218 }
end
if String.method_defined?(:encode)
  module Xc
    module In
      FROM, TO = Xc::TAB.each
                        .inject([[], []]) { |(domain, range), (key, value)| [domain << key, range << value] }
                        .map { |seq| seq.pack("U*").force_encoding("utf-8") }
      ONE, TWO = [1, 2].map { |x| x + 1 }
      def self.go(s) = s.tr(FROM, TO)
    end
  end
end

# a global nothing assigns, and a private constant
module Rc
  A = if String.method_defined?(:encode)
        "yes"
      elsif $KCODE == "UTF8"
        "k"
      else
        "*"
      end
  B = if String.method_defined?(:encode) then "yes" else "no" end
  C = if $KCODE == "UTF8" then "u" else "n" end
  D = String.method_defined?(:encode)
  SECRET = 1
  private_constant :SECRET
end

# a class held in a parameter makes the Time subclass
module Tz
  class Tw < Time
    attr_reader :tag

    def set(t)
      localtime(3600)
      @tag = t
      self
    end
  end

  def self.make(k = Time) = k.at(5, 1_000)
  def self.go = make(Tw).set(:x)
end

# a block stored in a parameter callers pass objects to
module Ob
  class Counter
    def update(v) = puts("counter #{v}")
  end

  class Set
    def initialize = @obs = {}

    def add(observer = nil, func = :update, &block)
      raise ArgumentError, "none" if observer.nil? && block.nil?

      if block
        observer = block
        func = :call
      end
      @obs[observer] = func
      observer
    end

    def fire(v) = @obs.each { |o, f| o.send(f, v) }
  end

  def self.go(s) = s.add(Counter.new)
end

# a block stored in a parameter callers pass a lambda to
module Cb
  def self.run(cb = nil, &block)
    cb = block if block
    cb.call(2)
  end
end

# `self` or nil from an overridden method
module Fu
  class Iv
    def initialize(&b) = (@b = b; @st = :new)
    def swap(a, b) = @st == a ? (@st = b; true) : false
  end

  class Future < Iv
    def execute
      if swap(:new, :run)
        @b.call
        self
      end
    end

    def set(v)
      @b = proc { v }
      execute
    end

    def self.execute(&b) = Future.new(&b).execute
  end

  class Later < Future
  end
end

module Fu
  class Later
    def execute = (@b.call; nil)
    private def hid = (@st ? self : nil)
    def hid2 = hid
  end
end

# an annotation names a subclass of what the gem's method answers
module Ev
  class Abstract
    def initialize(v) = @v = v
    def same = self
    def wider(o) = @v > 0 ? self : o
  end

  class Event < Abstract; end

  class Future < Abstract
    def value = @v
  end
end

# a class body's lambda run by instance_exec on the object that stores it, and method_missing with a bare super
module Rec
  class Base
    def self.field(name, value: nil) = fields << [name, value]
    def self.fields = @fields ||= []

    def value_of(name)
      _, v = self.class.fields.find { |n, _| n == name }
      v.is_a?(Proc) ? run(v) : v
    end

    def run(val) = instance_exec(&val)
  end

  class Packet < Base
    field :len, value: -> { text.length }
    field :kind, value: 3
    attr_accessor :text

    def method_missing(name, ...) = self.class.fields.any? { |n, _| n == name } ? value_of(name) : super
    def respond_to_missing?(name, *) = self.class.fields.any? { |n, _| n == name }
  end
end

# a block that is given one value here and two there
module Lines
  def self.each(list, pairs)
    list.each_with_index do |x, i|
      if pairs
        yield x, i
      else
        yield x
      end
    end
  end

  def self.both(list)
    each(list, true) { |x, i| puts "#{i} #{x}" }
    each(list, false) { |x| puts x }
  end
end

# an object the gem holds is extended, and the module's `extended` hook runs on it
module Holder
  module Columns
    NAMES = %w[a b].freeze
    def self.extended(o) = o.start
    def start = @names = NAMES.dup
    def names = @names
  end

  class Box
    def size = 1
  end

  class Loader
    attr_reader :container

    def initialize(container = nil) = @container = container || Box.new
    def load = container.extend(Columns)
  end
end

# a writer whose body may give nil
class Slots
  def initialize = @h = {}

  def []=(k, v)
    @h[k] = v unless v.nil?
  end

  def show = @h
end

# allocate in a class method the subclasses inherit
class Stamp
  def self.make(v)
    s = allocate
    s.send(:fill, v)
    s
  end

  def show = "#{self.class} #{@v}"

  private

  def fill(v) = @v = v
end

class StampAt < Stamp; end
