# frozen-string-literal: true

# Strings evaluated while the gem loads, reading what surrounds the call: Sequel's operators name a sibling class, and a
# plain eval reads the caller's locals (decision 204).
module Evalish
  class Pair
    attr_reader :op, :left, :right

    def initialize(op, left, right)
      @op = op
      @left = left
      @right = right
    end

    def to_s = "(#{left} #{op} #{right})"
  end

  module Compare
    %w[> <=].each do |op|
      module_eval("def #{op}(other) = Pair.new(#{op.inspect}, self, other)", __FILE__, __LINE__)
    end
  end

  class Name
    include Compare

    def initialize(name) = @name = name
    def to_s = @name

    class_eval("def shout = Pair.new('!', self, self)")
    alias_method :yell, :shout # made by the eval above
    alias scream shout
    singleton_class.class_eval("def made = Pair.new('made', 1, 2)", __FILE__, __LINE__)
  end

  base = 40
  raise "eval lost the caller's locals" unless eval("base + 2") == 42 # the recorded load must see them
end
