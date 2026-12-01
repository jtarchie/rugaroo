class Money < Numeric
  def initialize(cents) = @cents = cents
  def <=>(other) = @cents <=> other
  def -@ = Money.new(-@cents)
  def <(other) = @cents < other
  def >(other) = @cents > other
  def to_i = @cents
  def inspect = "Money(#{@cents})"
end

m = Money.new(-5)
p m.abs
p m.negative?
p m.to_int
