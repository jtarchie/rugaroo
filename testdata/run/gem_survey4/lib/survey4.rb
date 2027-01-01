# instance variables of blocks stored in the class body and run by instance_eval
module Lx
  class Base
    def self.starts = @starts ||= []
    def self.start(&b) = starts << b
    def self.states = @states ||= {}
    def self.state(n, &b) = states[n] = b

    def self.prepend(n, &b)
      old = states[n]
      states[n] = proc { b.call; old.call }
    end

    def run = self.class.starts.each { |b| instance_eval(&b) }
    def at(n) = instance_exec(3, &self.class.states[n])
    def note(x) = puts("note #{x}")
  end

  class Html < Base
    start do
      @js = "js"
      @count = 0
    end
    state :root do |k|
      @count += k
      note @js
      note @count
      @last ||= "l"
      note @last
    end
    def count = @count
  end
end

# to_s of an exception that holds its object
module Cl
  class Closed < StandardError
    attr_reader :state

    def initialize(state)
      @state = state
    end

    def to_s
      "State #{@state.name} closed"
    end
  end

  class St
    attr_reader :name

    def initialize(name)
      @name = name
      @closed = false
    end

    def close = @closed = true

    def rule(re)
      raise Closed.new(self) if @closed

      re
    end
  end
end

# a Hash subclass's own each and keys
module Ih
  class IHash < Hash
    def initialize(parent = nil)
      @parent = parent
    end

    def [](k)
      value = super
      return value if own_keys.include?(k)

      value || parent[k]
    end

    def parent = @parent ||= {}

    def each(&b)
      keys.each { |k| yield(k, self[k]) }
    end
    alias own_keys keys
    def keys
      keys = own_keys.concat(parent.keys)
      keys.uniq!
      keys
    end
  end
end

# enum_for of a method that yields, with arguments
module Th
  class Style < Hash
    def initialize(theme, hsh = {})
      super()
      @theme = theme
      merge!(hsh)
    end
    [:fg, :bg].each do |mode|
      define_method mode do
        return self[mode] unless @theme

        @theme.palette(self[mode]) if self[mode]
      end
    end
    def render(selector, &b)
      return enum_for(:render, selector).to_a.join("\n") unless b
      return if empty?

      yield "#{selector} {"
      rendered_rules.each do |rule|
        yield "  #{rule};"
      end
      yield "}"
    end

    def rendered_rules(&b)
      return enum_for(:rendered_rules) unless b

      yield "color: #{fg}" if fg
      yield "font-weight: bold" if self[:bold]
      (self[:rules] || []).each(&b)
    end
  end

  class Theme
    def palette(x) = "##{x}"
  end
end

# a container subclass's own each answers Enumerable's methods
module Ow
  class H < Hash
    def each
      yield [:extra, 0]
      yield [:b, 5]
    end
  end

  class A < Array
    def each
      yield 7
      self
    end
  end

  def self.keys(x) = x.map { |k, v| k }
  def self.all(x) = x.each { |k, v| p [k, v] }
  def self.some(x) = [x.count, x.first, x.to_a, x.select { |k, v| true }]
  def self.sums(x) = x.each_with_index.to_a
end

# a module's initialize calls super through to the next module's
module Tm
  module Inv
    def initialize(args = [], options = {}, config = {}, &block)
      @init = [args, options, config]
      super
    end

    def init = @init
  end

  module Base
    def initialize(args = [], local = {}, config = {})
      @args = args
    end

    def args = @args

    def self.included(base)
      base.include Inv
    end
  end

  class T
    include Base
  end

  class G
    include Base
  end
end

# an abstract each that takes an argument
module Jq
  class Abs
    def initialize(options = nil)
      @options = options || {}
    end

    def each(uri = nil, &block)
      block_given? or return enum_for(:each, uri)
      self
    end

    def self.make(options = nil) = new(options)
  end

  class HashS < Abs
    def initialize(options = nil)
      super
      @jar = { "a" => 1, "b" => 2 }
    end

    def each(uri = nil)
      if uri
        @jar.each { |k, v| yield v if k == uri }
      else
        @jar.each { |k, v| yield v }
      end
      self
    end
  end

  class Moz < Abs
    def each(uri = nil, &block)
      return enum_for(:each, uri) unless block

      yield 9
      self
    end
  end
end

# method(name) with a computed name
module Nm
  module Helper
    def help(a, b = 1, *c) = a
  end

  class Base
    def run(x) = x
    def over = 1
  end

  class Kid < Base
    include Helper
    def over(a, b) = a
    alias again over
    attr_accessor :size
    private def hidden(k:) = k
  end

  def self.arity(o, name) = o.method(name).arity

  def self.about(o, name)
    m = o.method(name)
    [m.name, m.owner, m.parameters, m.arity]
  end

  def self.pub(o, name)
    o.public_method(name).arity
  rescue NameError => e
    e.class
  end
end

# elements that are Arrays, in sort! and each of a nilable list
module Sc
  class Cmd
    attr_reader :name, :d

    def initialize(name, d) = (@name, @d = name, d)
  end
  class << self
    def pick(x) = x
    def all = pick(1) == 2 ? 3 : { "b" => Cmd.new("b", "x  y"), "a" => Cmd.new("a", nil) }

    def printable
      all.map do |_, c|
        next if c.name == "zz"

        item = []
        item << "ban #{c.name}"
        item << (c.d ? "# #{c.d.gsub(/\s+/m, ' ')}" : "")
        item
      end.compact
    end

    def go
      list = printable
      [Sc].each { |k| list += k.printable }
      sort!(list)
      list.each { |l| puts l.join(" | ") }
    end

    def sort!(list)
      list.sort! { |a, b| a[0] <=> b[0] }
    end
  end
end

# an override answers a Hash subclass
module Hs
  class Ind < ::Hash
    def initialize(h = {})
      super()
      h.each { |k, v| self[k.to_s] = v }
    end

    def [](k) = super(k.to_s)
  end

  class Args
    def initialize(d = {})
      @assigns = {}
      d.each { |k, v| @assigns[k] = v }
    end

    def parse(a)
      a.each { |x| @assigns[x] = true }
      @assigns
    end
  end

  class Opts < Args
    def parse(a)
      super
      r = Ind.new(@assigns)
      r.freeze
      r
    end
  end

  def self.pick(f) = f ? Ind.new("a" => 1) : { "a" => 2 }
  def self.only = Ind.new("a" => 1).freeze
end

# to_hash of a Hash subclass answers a plain Hash
module Tw
  class Ind < ::Hash
    def initialize(h = {})
      super()
      h.each { |k, v| self[k.to_s] = v }
    end

    def [](k) = super(k.to_s)

    def merge!(o)
      o.each { |k, v| self[k.to_s] = v }
      self
    end

    def to_hash
      Hash.new(default).merge!(self)
    end

    def to_h2 = to_hash
  end

  class Opt
    attr_reader :group, :name

    def initialize(g, n) = (@group, @name = g, n)
  end

  class Grp
    def opts = { a: Opt.new("x", "a"), b: Opt.new(nil, "b"), c: Opt.new(:y, "c") }

    def go(group_options = {})
      get(group_options) do |klass|
        opts.each do |_, o|
          next unless klass == 1

          group_options[o.group] ||= []
          group_options[o.group] = group_options[o.group] + [o.name]
        end
      end
      group_options
    end

    def get(go)
      yield 1
      yield 2
    end
  end
end

# a nil Hash key
module Gh
  class V
    attr_reader :group, :name

    def initialize(g, n) = (@group, @name = g, n)
  end

  class Grp
    class << self
      def pick(n) = n == :nope ? 1 : (n ? V.new("x", "a") : V.new(nil, "b"))
      def opts = { a: pick(1), b: pick(nil) }

      def base(shell, groups = {})
        opts.each do |_, v|
          groups[v.group] ||= []
          groups[v.group] << v
        end
        g = groups.delete(nil) || []
        shell << g.size
        groups.each { |n, o| shell << [n, o.size] }
      end

      def help(shell, groups = {})
        from(groups)
        base(shell, groups)
      end

      def from(go)
        [:q].each do |name|
          human = name.to_s
          go[human] ||= []
          go[human] += opts.values
        end
      end
    end
  end
end

# delete(nil), then a String key
module Nk
  def self.a(h = {})
    h.delete(nil)
    b(h)
  end

  def self.b(h)
    k = "x".to_s
    h[k] ||= []
    h[k] += [1]
    h
  end
end

# instance_eval of another object's variables
module Ie
  class Jar
    def initialize(s = nil) = @store = s || [1]

    def initialize_copy(other)
      @store = other.instance_eval { @store.dup }
    end

    def add(x) = (@store << x; self)
    def store = @store
  end

  def self.peek(o) = o.instance_eval { @store.size }
end

# each with an optional argument, and Enumerable
module Jr
  class Abs
    def initialize(options = nil)
      @options = options || {}
    end

    def each(uri = nil, &block)
    end
    include Enumerable
    def empty?
      each { return false }
      true
    end

    def self.make(options = nil) = new(options)
  end

  class HashS < Abs
    def initialize(options = nil)
      super
      @jar = { "a" => 1, "b" => 2 }
    end

    def each(uri = nil)
      if uri
        @jar.each { |k, v| yield v if k == uri }
      else
        @jar.each { |k, v| yield v }
      end
      self
    end
  end

  class Moz < Abs
    def each(uri = nil, &block)
      if uri
        yield 8
      else
        yield 9
      end
      self
    end
  end

  def self.get(s, o)
    case s
    when :hash then HashS.new(o)
    else Moz.new(o)
    end
  end
end

# a = b = nil gives each its own nil
module Sd
  def self.parse(s)
    time = day = month = year = nil
    s.split("-").each { |t|
      case
      when time.nil? && t.match(/\A(\d+):(\d+)/)
        time = [$1.to_i, $2.to_i, 0]
      when day.nil? && t.match(/\A(\d{1,2})(?=\D|\z)/)
        day = $1.to_i
      when month.nil? && t.match(/\A(jan|feb)/i)
        month = $1.capitalize
      when year.nil? && t.match(/\A(\d{2,4})/)
        year = $1.to_i
      end
    }
    return nil if day.nil? || month.nil? || year.nil? || time.nil?

    case day
    when 1..31
    else return nil
    end
    case year
    when 70..99 then year += 1900
    when 0..69 then year += 2000
    end
    hh, mm, = time
    return nil if hh > 23 || mm > 59

    [day, month, year, time]
  end
end

# a Set subclass's own each
module Oe
  class A < ::Set
    def each
      return enum_for(:each) unless block_given?

      yield 7
      self
    end
  end

  class B < A
    def each
      yield 8
      self
    end
  end

  class E < A; end
  class F < A; end
  class C < ::Set; end
  class D < C; end
  def self.f(x) = [x.first, x.map { |v| v }, x.sort, x.min, x.each_with_index.to_a]
end

# an Array literal picked by a condition takes other classes' objects
module Tt
  class Sep
    def initialize(k) = @k = k
    def render = "-#{@k}"
  end

  class Row
    def initialize(k) = @k = k
    def render = "r#{@k}"
  end

  class T
    attr_accessor :border

    def initialize(b) = (@border, @rows = b, [])
    def add(x) = (@rows << (x == :s ? Sep.new(0) : Row.new(x)); self)

    def elab
      buffer = border ? [Sep.new(:top)] : []
      buffer << Row.new("title")
      buffer += @rows
      buffer << Sep.new(:bot) if border
      buffer.each_with_index { |r, i| r.render if r.is_a?(Sep) && i > 0 ? buffer[i - 1] : nil }
      @rows = buffer
    end

    def to_s = elab.map { |r| r.render }.join(",")
  end
end

# wrappers of core methods, Kernel's module functions, a missing superclass, prepend(self), to_json without json
class Object
  %w[methods].each do |name|
    original_method = instance_method(name)
    define_method name do |*args|
      original_method.bind(self).call(*args)
    end
  end
end

module Ms
  def self.sub = Class.new(Nope::Formatter) { def x(o) = o.to_s }.new
  def self.ok = 1
end

module Kernel
  def kap(o) = puts("kap #{o}")
  module_function :kap
end

class Tgt
  def hi = "hi"
end

module Pre
  def hi = super + "!"
  Tgt.prepend(self)
end

module Js
  def self.j(x) = x.to_json
  def self.r(x) = x.respond_to?(:to_json)
end

# map! gives an untyped Hash's keys another type
module Mb
  class B
    def initialize(h) = @h = h
    attr_reader :hash

    def one
      o = true
      yield
    ensure
      o = false
    end
  end

  class F < B
    attr_reader :hash, :o

    def initialize(h, o)
      super(h)
      @hash = h
      @o = o
    end

    def keys
      keys = hash.keys
      keys.sort! { |a, b| a.to_s <=> b.to_s } if o[:sort]
      keys.map! do |k|
        one do
          [k, hash[k]]
        end
      end
    end

    def out
      d = keys
      d.map! { |k, v| "#{k}=#{v}" }
      d.join(",")
    end
  end
end

module Mb
  def self.ks(h)
    ks = h.keys
    ks.map! { |k| [k, h[k]] }
    ks
  end

  class Held
    attr_reader :keys

    def initialize = @keys = [1, 2]
  end
end

# @@a = @@b = nil
module Cv
  class I
    def go
      load_it
      [@@seen, @@file]
    end

    def load_it
      return if @@file

      f = "x"
      ok?(f)
    end

    def ok?(f)
      @@seen = (@@file = f).size if @@seen.nil? || @@file != f
      @@seen
    end
    @@seen = @@file = nil
  end
end

# a macro that renames the def it is given
module In
  def internal(method_name)
    private method_name

    mangled = "__#{method_name}"
    alias_method mangled, method_name
    public mangled
  end
end

module Cb
  extend In
  internal def loaded(f)
    "got #{f}"
  end
end

class L
  include Cb
  extend In
  internal def other = loaded("o")
end

class A3
  #: Integer
  attr_reader :mod

  def initialize(m) = @mod = m
end

# a String appended in tap
module Tp
  def self.pre(i) = "#{i}:"

  def self.all(xs)
    xs.map.with_index do |x, i|
      pre(i).tap do |t|
        ind { t << x.to_s }
      end
    end
  end

  def self.ind = yield
  def self.arr(n) = Array.new(n).tap { |a| a << 1 }
  #: (String) { (String) -> void } -> void
  def self.ls(d, c: true, &b) = b.call(c ? d : "no")
end

# each(&:upcase!)
def go66
  p "a_b".split("_").each(&:capitalize!).join
  p "a_b".split("_").each { |s| s.capitalize! }.join
  x = ["a", "b"]
  x.each(&:upcase!)
  p x
end
