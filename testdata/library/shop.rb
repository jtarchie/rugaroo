# A small library.
module Billing
  class Invoice
    attr_reader :total #: Integer
    attr_accessor :note #: String?
    #: (Integer) -> void
    def initialize(total)
      raise ArgumentError, "negative total" if total < 0
      @total = total
      @note = nil
    end
    #: () -> bool
    def overdue? = @total > 100
    #: (Integer) -> Array[Integer]
    def split(n) = Array.new(n) { |i| @total / n + (i < @total % n ? 1 : 0) }
    #: () { (Integer) -> void } -> void
    def each_cent(&blk) = split(3).each { |c| yield c }
    #: (Integer) { (Integer) -> Integer } -> Integer
    def fold(n, &blk) = split(n).sum { |x| yield(x) }
    #: () -> Hash[Symbol, Integer]
    def to_h = { total: @total }
    #: (Hash[String, Integer]) -> Integer
    def add_all(h) = h.values.sum + @total
    #: (Invoice) -> Invoice
    def merge(other) = Invoice.new(@total + other.total)
    def to_s = "Invoice(#{@total})"
    #: (Integer) -> Invoice
    def self.of(x) = new(x)
    #: (*Integer) -> Integer
    def many(*xs) = xs.sum
  end
end
module Store
  KINDS = %w[dog animal].freeze #: Array[String]
  class Animal
    #: () -> String
    def speak = "..."
    #: () -> String
    def shout = speak.upcase
  end
  class Dog < Animal
    #: () -> String
    def speak = "woof"
    #: () -> Animal
    def as_animal = self
  end
  #: (String) -> Animal?
  def self.find(kind)
    case kind
    when "dog" then Dog.new
    when "animal" then Animal.new
    end
  end
end
class Counter
  attr_reader :n #: Integer
  def initialize = @n = 0
  #: (?Integer) -> Integer
  def bump(by = 1) = @n += by
end
#: (String) -> String
def shop_greeting(name) = "hi #{name}"
