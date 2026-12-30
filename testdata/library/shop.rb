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
Cell = Data.define(
  :row, #: Integer
  :col  #: Integer
) do
  #: (Cell) -> Cell
  def +(other) = with(row: row + other.row, col: col + other.col)
  #: () -> Array[Cell]
  def neighbors = [Cell.new(0, 1), Cell.new(1, 0)].map { |d| self + d }
  #: (Array[Cell]) -> Cell
  def sum(cells) = cells.reduce(self) { |a, b| a + b }
  #: () -> Hash[Cell, Integer]
  def costs = neighbors.to_h { |c| [c, c.row * 10 + c.col] }
  #: (Hash[Cell, Integer]) -> Array[Cell]
  def by_cost(costs) = costs.map { |c, n| Cell.new(c.row, n) }
  #: (Hash[Cell, Integer]) -> Integer?
  def cost_in(costs) = costs[self]
  #: (Hash[String, Cell]) -> Hash[String, Cell]
  def shift_all(cells) = cells.transform_values { |c| c + self }
  #: (Cell?) -> Cell?
  def next_after(other) = other && (self + other)
  #: (Array[Cell?]) -> Array[Cell?]
  def reversed(cells) = cells.reverse
  #: () { (Cell) -> Cell } -> Cell
  def change(&blk) = yield(self)
  #: () { (Cell) -> void } -> void
  def each_neighbor(&blk) = neighbors.each { |c| yield c }
  #: (Cell) -> Integer
  def ignore(other) = 1
end
ORIGIN = Cell.new(0, 0) #: Cell
module Geometry
  # @value
  class Vec
    attr_reader :x #: Float
    #: (Float) -> void
    def initialize(x)
      raise ArgumentError, "not a number" if x.nan?
      @x = x
    end
    #: (Vec) -> Vec
    def +(other) = Vec.new(@x + other.x)
    #: (Integer) -> Array[Vec]
    def steps(n) = Array.new(n) { |i| Vec.new(@x * (i + 1)) }
    #: (Array[Vec]) -> Vec?
    def self.longest(vecs) = vecs.max_by { |v| v.x }
    #: (Hash[Vec, String]) -> Array[String]
    def self.names(h) = h.map { |v, n| "#{n}=#{v.x}" }
    #: (Vec?) -> Float
    def self.length(vec) = vec ? vec.x : -1.0
    def to_s = "Vec(#{@x})"
  end
  class Body
    attr_accessor :pos #: Vec
    attr_accessor :goal #: Vec?
    #: (Vec) -> void
    def initialize(pos)
      @pos = pos
      @goal = nil
    end
    #: (Hash[Body, Integer]) -> Integer?
    def rank(ranks) = ranks[self]
    #: () -> Vec
    def move = @pos += Vec.new(1.0)
  end
end
