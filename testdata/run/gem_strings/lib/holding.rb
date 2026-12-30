# frozen_string_literal: true

# Strings that reach a gem inside a Hash, an Array, a keyword or a rest argument.
module Holding
  class Sql
    def initialize(opts = {}) = @opts = opts
    def run = @opts[:append] << "SELECT"
    def self.kw(out:, **rest) = out << "kw" << rest.size.to_s
    def self.rest(*xs) = xs.each { |x| x << "!" }
    def self.list(xs) = xs.first << "?"
    def self.deep(h) = h[:a][:b] << "deep"
  end

  def self.list(xs)
    a = xs.first
    a << "?"
    b = xs[0]
    b << "1"
    c = xs.last
    c << "2"
    xs.each { |x| x << "3" }
    xs.fetch(0) << "4"
  end

  def self.deep(h)
    x = h[:a]
    x[:b] << "deep"
    h.each_value { |v| v.each_value { |s| s << "." } }
    h.fetch(:a).values.first << "!"
  end
end
