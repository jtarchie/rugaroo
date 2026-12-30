# frozen_string_literal: true

# Every way a gem shares one String and changes it.
module Sharing
  class Sql
    attr_reader :buf

    def initialize(opts = {})
      @opts = opts
      @buf = String.new
    end

    def origin = String.new

    def param
      sql = @opts[:append] || origin
      one(sql)
      two(sql, [:a, "b", 3])
      sql
    end

    def one(sql) = sql << "SELECT"

    def two(sql, list)
      c = false
      list.each do |x|
        sql << "," if c
        lit(sql, x)
        c ||= true
      end
    end

    def lit(sql, v)
      case v
      when String then sql << "'" << v.gsub("'", "''") << "'"
      when Symbol then sql << v.to_s
      else sql << v.to_s
      end
    end

    def ivar
      add("x")
      other = @buf
      other << "y"
      @buf
    end

    def add(s) = @buf << s
  end

  def self.array
    rows = [String.new, "b".dup]
    rows.each { |r| r << "!" }
    rows.first << "?"
    rows
  end

  def self.hash
    h = Hash.new { |hh, k| hh[k] = String.new }
    h[:a] << "1"
    h[:a] << "2"
    v = h[:b]
    v << "z"
    h
  end

  def self.block
    s = +""
    yield s
    s
  end

  def self.block_in = block { |s| s << "in" }

  def self.bang(s)
    s.gsub!("a", "b")
    s.upcase!
    s.insert(0, ">")
    s
  end

  def self.replace(s) = s.replace("new")

  def self.alias(s)
    t = s
    t << "1"
    [s, t, s.equal?(t)]
  end

  def self.dupd(s)
    t = s.dup
    t << "1"
    [s, t]
  end

  def self.cut(s) = s.slice!(0, 3)

  def self.send_it(s) = s.send(:<<, "sent")
end
