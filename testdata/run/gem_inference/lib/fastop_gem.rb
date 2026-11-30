# frozen_string_literal: true

# Integer operators on untyped receivers try Integer first, then the dispatcher: an Integer, a Float, a String, a gem class with its own < and + (decision 535).
class FastOpPos
  def initialize(v) = @v = v
  def <(other) = @v < other
  def +(other) = FastOpPos.new(@v + other)
  def -(other) = FastOpPos.new(@v - other)
  def inspect = "pos(#{@v})"
end

class FastOpGem
  #: (untyped, Array[Integer]) -> untyped
  def search(position, begins)
    begins.bsearch_index { |b| position < b }
  end

  #: (untyped, untyped) -> untyped
  def both(a, b)
    [a < b, a <= b, a > b, a >= b, a + b, a - b]
  end

  #: (untyped) -> untyped
  def shift(a)
    [a + 1, a - 300, a + 2**40]
  end
end
