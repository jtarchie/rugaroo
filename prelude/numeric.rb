# rbs_inline: enabled

# A module so its values are Go any, as a module type's are; its methods only type calls on a Numeric, each includer defining or undefining every one (decision 142).
module Numeric
  include Comparable

  #: (Numeric) -> Numeric
  def +(other) = raise(NotImplementedError)

  #: (Numeric) -> Numeric
  def -(other) = raise(NotImplementedError)

  #: (Numeric) -> Numeric
  def *(other) = raise(NotImplementedError)

  #: (Numeric) -> Numeric
  def /(other) = raise(NotImplementedError)

  #: (Numeric) -> Numeric
  def %(other) = raise(NotImplementedError)

  #: (Numeric) -> Numeric
  def **(other) = raise(NotImplementedError)

  #: () -> self
  def -@ = raise(NotImplementedError)

  #: () -> bool
  def integer? = raise(NotImplementedError)

  #: () -> bool
  def zero? = raise(NotImplementedError)

  #: () -> self?
  def nonzero? = raise(NotImplementedError)

  #: () -> bool
  def positive? = raise(NotImplementedError)

  #: () -> bool
  def negative? = raise(NotImplementedError)

  #: () -> bool
  def finite? = raise(NotImplementedError)

  #: () -> Integer?
  def infinite? = raise(NotImplementedError)

  #: () -> bool
  def real? = raise(NotImplementedError)

  #: () -> Numeric
  def abs = raise(NotImplementedError)

  #: () -> Numeric
  def magnitude = raise(NotImplementedError)

  #: (Numeric) -> Numeric
  def fdiv(other) = raise(NotImplementedError)

  #: (Numeric) -> Integer
  def div(other) = raise(NotImplementedError)

  #: (Numeric) -> Array[Numeric]
  def divmod(other) = raise(NotImplementedError)

  #: (Numeric) -> Numeric
  def modulo(other) = raise(NotImplementedError)

  #: (Numeric) -> Numeric
  def remainder(other) = raise(NotImplementedError)

  #: (Numeric) -> Numeric
  def quo(other) = raise(NotImplementedError)

  #: (Numeric) -> Array[Numeric]
  def coerce(other) = raise(NotImplementedError)

  #: () -> Complex
  def to_c = raise(NotImplementedError)

  #: () -> Complex
  def i = raise(NotImplementedError)

  #: () -> Integer
  def to_i = raise(NotImplementedError)

  #: () -> Float
  def to_f = raise(NotImplementedError)

  #: () -> Rational
  def to_r = raise(NotImplementedError)

  #: () -> Integer
  def floor = raise(NotImplementedError)

  #: () -> Integer
  def ceil = raise(NotImplementedError)

  #: () -> Integer
  def round = raise(NotImplementedError)

  #: () -> Integer
  def truncate = raise(NotImplementedError)
end

# MRI's Numeric defaults for a user `class X < Numeric` (decision 544); rugaroo's own, so ancestors leaves it out.
# @hidden
module NumericDefaults
  # the includer's own `<=>`, called dynamically: Comparable's takes `(self)`, a Numeric's takes the Integer 0 as well
  # @dynamic
  #: (untyped) -> Integer
  def __cmp(other)
    me = self #: untyped
    me <=> other
  end

  # Comparable over the includer's own `<=>`, but with untyped operands: a Numeric's `<` and `<=>` take the Integer 0
  # (negative?, abs), which Comparable's `(self)` parameters, and the Comparable_Self constraint, would refuse
  # @dynamic
  #: (untyped) -> bool
  def <(other) = !!(__cmp(other) < 0)

  # @dynamic
  #: (untyped) -> bool
  def <=(other) = !!(__cmp(other) <= 0)

  # @dynamic
  #: (untyped) -> bool
  def >(other) = !!(__cmp(other) > 0)

  # @dynamic
  #: (untyped) -> bool
  def >=(other) = !!(__cmp(other) >= 0)

  # @dynamic
  #: (untyped) -> bool
  def ==(other) = !!(__cmp(other) == 0)

  # @dynamic
  #: (untyped, untyped) -> bool
  def between?(lo, hi) = !!(__cmp(lo) >= 0 && __cmp(hi) <= 0)

  # @dynamic
  #: (untyped, untyped) -> untyped
  def clamp(lo, hi)
    return lo if __cmp(lo) < 0
    return hi if __cmp(hi) > 0
    self
  end

  # @dynamic
  #: () -> untyped
  def abs = self < 0 ? -self : self

  # @dynamic
  #: () -> untyped
  def magnitude = abs

  # @dynamic
  #: () -> bool
  def negative? = !!(self < 0)

  # @dynamic
  #: () -> bool
  def positive? = !!(self > 0)

  # @dynamic
  #: () -> bool
  def zero?
    me = self #: untyped
    !!(me == 0) # MRI's num_zero_p: rb_equal(self, 0), so a class's own == wins
  end

  # @dynamic
  #: () -> self?
  def nonzero? = zero? ? nil : self

  # @dynamic
  #: () -> Integer
  def to_int = to_i

  # @dynamic
  #: () -> bool
  def integer? = false

  # @dynamic
  #: () -> bool
  def real? = true

  # @dynamic
  #: () -> Integer
  def floor = to_f.floor

  # @dynamic
  #: () -> Integer
  def ceil = to_f.ceil

  # @dynamic
  #: () -> Integer
  def round = to_f.round

  # @dynamic
  #: () -> Integer
  def truncate = to_f.truncate
end
