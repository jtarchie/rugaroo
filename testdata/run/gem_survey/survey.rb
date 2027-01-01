# Code popular gems write that did not compile, or answered wrongly, when 24 of them were built (decision 662).
module Survey
  # i18n: a class variable only a method assigns; domain_name: `and raise` as a statement.
  class Cfg
    def set(v)
      @@av = v
    end

    def init? = (!!defined?(@@av) && !!@@av)
    def d = defined?(@@av)
  end

  class Dec
    def go(string)
      if j = string.rindex("-")
        b = string[0...j]
        b.match(/z/) and
          raise ArgumentError, "bad: #{string.inspect}"
        out = b.unpack("U*")
        u = string[(j + 1)..-1]
      else
        out = []
        u = string
      end
      [out, u]
    end
  end

  # zeitwerk, mime-types, hashie: a `#|` comment, `undef` of a class method, an aliased `[]=`.
  class Und
    class << self
      def tmp = 1
      def keep = tmp + 1
      undef tmp
    end
  end

  class Cb
    #: Hash[String, Array[{ (top, String) -> void }]]
    #| Hash[Symbol, Array[{ (String, top, String) -> void }]]
    attr_reader :cbs

    def initialize = @cbs = { "a" => [1] }
  end

  class Hs < Hash
    def reg(k, v) = regular(k, v)
    alias regular []=
    def custom(k, v) = regular(k.to_s, v)
    alias []= custom
  end

  # unicode_utils, ruby-progressbar, slop, diff-lcs: a read buffer, a String subclass edited in place, `to_s(**opts)`, `x.class.new`.
  class Rd
    def one(path)
      h = {}
      File.open(path, "r:US-ASCII:-") do |io|
        buf = "x" * 2
        while io.read(2, buf)
          h[buf.to_i(16)] = io.read(2, buf).to_i(16)
        end
      end
      h
    end
  end

  class Fs < ::String
    def go(a)
      gsub!(/%#{a}/, "<#{a}>")
      self
    end

    def dd = dup.go("b")
  end

  class Shown
    def initialize = @o = [1]
    def to_s(**opts) = "res#{opts.size}"
  end

  class Maker
    def same(x) = x.class.new
  end

  # i18n's map! to other classes; chronic's base method that only raises, whose overrides answer.
  class Nk
    def self.cache = Hash.new { |h, k| h[k] = {} }
    @@c = Survey::Nk.cache
    def norm(key, sep)
      @@c[sep][key] ||=
        case key
        when Array
          key.flat_map { |k| norm(k, sep) }
        else
          keys = key.to_s.split(sep)
          keys.delete("")
          keys.map! do |k|
            case k
            when /\A[-+]?([1-9]\d*|0)\z/ then k.to_i
            when "true" then true
            else k.to_sym
            end
          end
          keys
        end
    end
  end

  class Tk
    def find(now, xs)
      catch :done do
        [now + 1, now + 5].each do |t|
          (@ct = t; throw :done) if t >= xs
        end
      end
      @ct || raise("no")
    end
  end

  class Base
    def nxt(p) = raise("x")

    def this(p)
      raise("Start") unless @now
    end
    attr_accessor :now
  end

  class Sub1 < Base
    def this(ctx = :future)
      super
      ctx = :future if ctx == :none
      [ctx, 1]
    end
  end

  class Sub2 < Base
    def this(ctx = :future)
      super
      case ctx
      when :none then [ctx, 2]
      end
    end
  end

  class Run
    def go(tags)
      h = tags.shift
      h.now = 1
      r = h.this(:none)
      r.first
    end
  end

  # public_suffix's range of a MatchData; slop's keyword to_s.
  class Ps
    def dec(x)
      m = x.to_s.match(/^(.*)\.(com|org)$/)
      m ? m[1..2] : [nil, nil]
    end

    def dec2(x)
      left, right = dec(x)
      [left, right]
    end
  end

  class Base2
    def dec(*) = raise(NotImplementedError)
    def go(x) = dec(x).last
  end

  class Nn < Base2
    def dec(x)
      suffix = parts.join('\.')
      m = x.to_s.match(/^(.*)\.(#{suffix})$/)
      m ? m[1..2] : [nil, nil]
    end

    def parts = ["com"]
  end

  class Os
    attr_reader :b, :os

    def initialize
      @b = "u"
      @os = %w[a bb]
    end

    def to_s(prefix: " " * 4)
      str = b.dup
      len = longest
      os.select(&:size).each_with_index.sort_by { |o, i| [o.size, i] }.each do |opt, _|
        str << prefix + opt.ljust(len) + "\n"
      end
      str
    end

    def longest = os.map(&:size).max || 0
  end

  # jwt: a call on a constant that is not there.
  class Ec
    def a(c, x)
      Zlib::Nope::Point.new(Zlib::Nope::Group.new(c), Zlib::Nn.new([4, x].pack("Ca*"), 2))
    rescue Zlib::Nope::Error
      raise ArgumentError, "bad #{c}"
    end

    def ok = 1
  end

  # A new Array a gem then widens.
  class Wl
    def app(s)
      keys = s.split(".")
      keys << 1
      keys
    end

    def mp(s)
      keys = s.split(".")
      keys.map! { |k| k == "true" ? true : k.to_sym }
      keys
    end

    def mp2(s)
      keys = s.split(".")
      keys.map!(&:to_sym)
      keys
    end
  end

  # i18n's lookup down a tree of Hashes.
  class Cm < ::Hash
  end

  class Lk
    def initialize = @t = Cm.new
    def add(k, v) = (@t[k] ||= Cm.new)[v] = { one: "x" }

    def look(keys)
      keys.inject(@t) do |res, key|
        return nil unless res.is_a?(Hash)

        res = res[key]
        res
      end
    end

    def look2(keys) = keys.inject(@t) { |res, key| res[key] }
  end

  # parser: a String literal stored in an Array of Strings widens nothing.
  class Bf
    def initialize(s) = @s = s

    def ls
      @l ||= begin
        lines = @s.lines.to_a
        lines << ''.dup if @s.end_with?("\n")
        lines.each do |line|
          line.chomp!("\n")
          line.freeze
        end
        lines.freeze
      end
    end

    def sizes = ls.map { |l| l.length }
  end
end

module SurveyDiff
end

module SurveyDiff::Lcs
  def lcs(o, &b) = SurveyDiff::Lcs.lcs(self, o, &b)
end
class << SurveyDiff::Lcs
  def lcs(a, b, &blk)
    r = a & b
    r.each { |x| blk.call(x) } if blk
    r
  end

  def size2(a) = helper(a) * 2

  private

  def helper(a) = a.size
end

SurveyDiff::Pair = Struct.new(:left, :right)
class << SurveyDiff::Pair
  def load(left = nil) = new(left || "l", "r")
  def two = load(2)
end
