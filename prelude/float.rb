# prelude/float.rb
# rbs_inline: enabled

#
# Float as a named Go float64.

# @go_type float64
class Float < Object
  include Numeric

  #: (Float) -> Integer?
  def <=>(other) = %x{
    switch {
    case self < other:
      return rbSome(Integer(-1))
    case self > other:
      return rbSome(Integer(1))
    case self == other:
      return rbSome(Integer(0))
    }
    return rbOpt[Integer]{} // NaN, as MRI; Comparable and sort call the generated Op_cmp, which raises (decision 3)
  }

  #: (Float) -> bool
  def <(other) = %x{ Boolean(self < other) }

  #: (Float) -> bool
  def <=(other) = %x{ Boolean(self <= other) }

  #: (Float) -> bool
  def >(other) = %x{ Boolean(self > other) }

  #: (Float) -> bool
  def >=(other) = %x{ Boolean(self >= other) }

  # == on two Floats (decision 12's class overload): a plain Go compare,
  # inlined, with no boxing of the argument into untyped.
  #: (Float) -> bool
  def __eq_float(other) = %x{ Boolean(self == other) }

  #: (untyped) -> bool
  def ==(other) = %x{
    switch o := other.(type) {
    case Float:
      return Boolean(self == o)
    case Integer:
      return Boolean(self == Float(o))
    case *Integer: // a T? box that reached untyped unconverted; nil must not reach rbEq
      return self.Op_eq(Opt(o))
    case *Float:
      return self.Op_eq(Opt(o))
    case rbOpt[Integer]:
      return self.Op_eq(o.rbAny())
    case rbOpt[Float]:
      return self.Op_eq(o.rbAny())
    }
    return rbEq[any](other, self) // MRI asks other == self
  }

  #: (Float) -> Float
  def +(other) = %x{ self + other }

  #: (Float) -> Float
  def -(other) = %x{ self - other }

  # The conversion stops Go fusing a*b+c into one FMA rounding; MRI rounds each op.
  #: (Float) -> Float
  def *(other) = %x{ Float(float64(self * other)) }

  #: (Float) -> Float
  def /(other) = %x{ self / other }

  # A negative base with a fractional exponent is a Complex in MRI, which a Float cannot hold: a RangeError, not NaN.
  #: (Float) -> Float
  def **(other) = %x{
    if self < 0 && float64(other) != math.Trunc(float64(other)) { // a NaN exponent too
      panic(NewRangeError(Ref(rbInspect(self) + " ** " + rbInspect(other) + " is a Complex (Float#** cannot return one)")))
    }
    return Float(rbFloatPow(float64(self), float64(other)))
  }

  # MRI's Numeric#+@: the number itself (matrix's `+a`)
  #: () -> Float
  def +@ = self

  #: () -> Float
  def -@ = %x{ -self }

  #: () -> Float
  def abs = %x{ Float(math.Abs(float64(self))) }

  #: () -> Integer
  def to_i = %x{ rbFloatToI(float64(self)) }

  #: () -> Integer
  def floor = %x{ rbFloatToI(math.Floor(float64(self))) }

  #: () -> Integer
  def ceil = %x{ rbFloatToI(math.Ceil(float64(self))) }

  #: () -> Integer
  def round = %x{ rbFloatToI(math.Round(float64(self))) }

  # A literal digits <= 0 (`x.round(-2)`) comes here, as MRI's Integer answer (decision 299): the Float to an
  # Integer, then Integer#round to the digits.
  #: (Integer) -> Integer
  def __round_int(digits) = %x{
    x := float64(self)
    if digits == 0 {
      return rbFloatToI(math.Round(x))
    }
    return rbIntRoundTo(rbFloatToI(x), digits, 3)
  }

  # round(half:) (decision 581): literalTwin picks __round_kw without digits, __round_int_kw for a literal digits <= 0
  # (an Integer, as __round_int) and __round_1_kw otherwise (a Float). The mode is read first, as MRI's flo_round.
  #: (?half: Symbol?) -> Integer
  def __round_kw(half: nil) = __round_int_by(0, half ? half.__round_mode : 3)

  #: (Integer, ?half: Symbol?) -> Integer
  def __round_int_kw(digits, half: nil) = __round_int_by(digits, half ? half.__round_mode : 3)

  #: (Integer, ?half: Symbol?) -> Float
  def __round_1_kw(digits, half: nil) = __round_1_by(digits, half ? half.__round_mode : 3)

  #: (Integer, Integer) -> Integer
  def __round_int_by(digits, mode) = %x{
    x := float64(self)
    if digits == 0 {
      return rbFloatToI(rbRoundHalf(x, 1, int(mode)))
    }
    return rbIntRoundTo(rbFloatToI(x), digits, int(mode))
  }

  #: (Integer, Integer) -> Float
  def __round_1_by(digits, mode) = %x{
    rbIntDigitsArg(digits)
    if digits <= 0 {
      panic(NewArgumentError(Ref(String("rugaroo: Float#round(digits) needs digits > 0"))))
    }
    return Float(rbFloatDigits(float64(self), int(digits), int(mode)))
  }

  #: (Integer) -> Integer
  def __floor_int(digits) = %x{ return rbIntRoundTo(rbFloatToI(math.Floor(float64(self))), digits, 0) }

  #: (Integer) -> Integer
  def __ceil_int(digits) = %x{ return rbIntRoundTo(rbFloatToI(math.Ceil(float64(self))), digits, 1) }

  # MRI's round_half_up; digits <= 0 would be an Integer in MRI, so a non-literal one raises.
  #: (Integer) -> Float
  def __round_1(digits) = %x{
    rbIntDigitsArg(digits)
    if digits <= 0 {
      panic(NewArgumentError(Ref(String("rugaroo: Float#round(digits) needs digits > 0"))))
    }
    return Float(rbFloatDigits(float64(self), int(digits), 3))
  }

  # MRI's rb_float_floor/ceil: scale, floor, then step back if the scaled
  # result overshot. digits <= 0 would be an Integer in MRI, so they raise.
  #: (Integer) -> Float
  def __floor_1(digits) = %x{
    rbIntDigitsArg(digits)
    if digits <= 0 {
      panic(NewArgumentError(Ref(String("rugaroo: Float#floor(digits) needs digits > 0"))))
    }
    return Float(rbFloatDigits(float64(self), int(digits), 0))
  }

  #: (Integer) -> Float
  def __ceil_1(digits) = %x{
    rbIntDigitsArg(digits)
    if digits <= 0 {
      panic(NewArgumentError(Ref(String("rugaroo: Float#ceil(digits) needs digits > 0"))))
    }
    return Float(rbFloatDigits(float64(self), int(digits), 1))
  }

  # MRI's flo_truncate: the ceil path for a set sign bit (so -0.0), else floor.
  #: (Integer) -> Float
  def __truncate_1(digits) = %x{
    rbIntDigitsArg(digits)
    if digits <= 0 {
      panic(NewArgumentError(Ref(String("rugaroo: Float#truncate(digits) needs digits > 0"))))
    }
    mode := 0
    if math.Signbit(float64(self)) {
      mode = 1
    }
    return Float(rbFloatDigits(float64(self), int(digits), mode))
  }

  #: (Integer) -> Integer
  def __truncate_int(digits) = %x{ return rbIntRoundTo(rbFloatToI(float64(self)), digits, 2) }

  #: () -> Integer
  def truncate = to_i

  # The result takes the divisor's sign, as MRI's flo_mod.
  #: (Float) -> Float
  def %(other) = %x{
    _, m := rbFloDivmod(float64(self), float64(other), false)
    return Float(m)
  }

  #: (Float) -> Float
  def modulo(other) = self % other

  # MRI's flodivmod: the quotient is (x - x%y)/y rounded, not floor(x/y) (1.0.divmod(0.1) is [9, ...]; div stays 10).
  #: (Float) -> [Integer, Float]
  def divmod(other) = %x{
    d, m := rbFloDivmod(float64(self), float64(other), true)
    return Tuple2[Integer, Float]{rbFloatToI(d), Float(m)}
  }

  #: (Float) -> Float
  def fdiv(other) = self / other

  #: () -> bool
  def finite? = %x{ Boolean(!math.IsInf(float64(self), 0) && !math.IsNaN(float64(self))) }

  #: () -> Integer?
  def infinite? = %x{
    switch {
    case math.IsInf(float64(self), 1):
      return rbSome(Integer(1))
    case math.IsInf(float64(self), -1):
      return rbSome(Integer(-1))
    }
    return rbOpt[Integer]{}
  }

  #: () -> bool
  def integer? = false

  #: () -> Float
  def to_f = self

  #: () -> bool
  def zero? = %x{ self == 0 }

  #: () -> bool
  def nan? = %x{ Boolean(math.IsNaN(float64(self))) }

  #: () -> String
  def to_s = %x{ rbFloatToS(float64(self)) }

  #: () -> String
  def inspect = to_s

  # Immediates are always frozen.
  #: () -> bool
  def frozen? = true
end

class Float
  #: () -> Float
  def next_float = %x{ Float(math.Nextafter(float64(self), math.Inf(1))) }

  #: () -> Float
  def prev_float = %x{ Float(math.Nextafter(float64(self), math.Inf(-1))) }

  #: () -> bool
  def positive? = self > 0

  #: () -> bool
  def negative? = self < 0

  #: () -> Float
  def magnitude = abs

  #: () -> Integer
  def to_int = to_i

  #: (untyped) -> bool
  def eql?(other) = %x{
    o, ok := rbUnbox(other).(Float)
    return Boolean(ok && o == self)
  }

  #: () -> Float?
  def nonzero? = zero? ? nil : self

  #: () -> Float
  def abs2 = self * self

  #: () -> Float
  def conj = self

  #: () -> Integer
  def imag = 0

  #: () -> bool
  def real? = true

  # MRI's Numeric#real and the long names of imag/conj/rect (matrix's `e.real`)
  #: () -> Float
  def real = self

  #: () -> [Float, Integer]
  def rect = [self, 0]
  alias imaginary imag
  alias conjugate conj
  alias rectangular rect

  #: () -> [Float, untyped]
  def polar = negative? ? [abs, Math::PI] : [self, 0]

  # Integer 0, π for a set sign bit (-0.0 too), NaN for NaN, as MRI's.
  #: () -> untyped
  def arg = %x{
    switch {
    case math.IsNaN(float64(self)):
      return self
    case math.Signbit(float64(self)):
      return Float(math.Pi)
    }
    return Integer(0)
  }

  #: () -> untyped
  def angle = arg

  #: () -> untyped
  def phase = arg

  # MRI's ruby_float_step: a counted loop, so 1.0.step(2.0, 0.1) ends at 2.0 exactly.
  #: (Float, ?Float) { (Float) -> void } -> void
  def step(limit, by = 1.0) = %x{
    return func(yield func(Float) bool) { rbFloatStep(float64(self), float64(limit), float64(by), yield) }
  }

  #: (Float, ?Float) -> Enumerator::ArithmeticSequence[Float]
  def __step_enum(limit, by = 1.0) = %x{ return rbArithNum(self, limit, by, by != 1) }

  # `n.step(by: 3, to: 10)`: the keyword form; no bound loops until the block breaks.
  #: (?Float?, ?by: Float, ?to: Float?) { (Float) -> void } -> void
  def __step_kw(limit = nil, by: 1.0, to: nil) = %x{
    if by == 0 {
      panic(NewArgumentError(Ref(String("step can't be 0"))))
    }
    if limit.ok && to.ok {
      panic(NewArgumentError(Ref(String("to is given twice"))))
    }
    bound := limit
    if !bound.ok {
      bound = to
    }
    lim := math.Inf(1)
    if by < 0 {
      lim = math.Inf(-1)
    }
    if bound.ok {
      lim = float64(bound.v)
    }
    return func(yield func(Float) bool) { rbFloatStep(float64(self), lim, float64(by), yield) }
  }

  # A given `by:` shows in inspect even when it is 1.0, as MRI's `(1.0.step(by: 1.0))`.
  #: (?Float?, ?by: Float?, ?to: Float?) -> Enumerator::ArithmeticSequence[Float]
  def __step_enum_kw(limit = nil, by: nil, to: nil) = %x{
    step := Float(1)
    if by.ok {
      step = by.v
    }
    return rbArithNumKw(self, limit, to, step, by.ok)
  }

  #: (Float) -> Integer
  def div(other)
    raise ZeroDivisionError, "divided by 0" if other == 0

    (self / other).floor
  end

  # MRI's num_remainder: x % y, less y where their signs differ; math.Mod rounds otherwise (0.1.remainder(-0.5)).
  #: (Float) -> Float
  def remainder(other) = %x{
    if other == 0 {
      panic(NewZeroDivisionError(Ref[String]("divided by 0")))
    }
    z := self.Op_mod(other)
    switch {
    case z == 0 || !(self < 0 && other > 0) && !(self > 0 && other < 0):
      return z
    case math.IsInf(float64(other), 0):
      return self
    }
    return z - other
  }

  #: (Float) -> Float
  def quo(other) = self / other

  #: (Float) -> [Float, Float]
  def coerce(other) = [other, self]

  #: (Rational) -> [Float, Float]
  def __coerce_rational(other) = [other.to_f, self]
end

# Kernel#Float: strict conversion, overloaded like Kernel#Integer.
module Kernel
  private

  # One yield's values as an Enumerator over a block of any arity feeds them (`x.to_enum`, decision 575): nil for
  # none, the value for one, an Array for several.
  #: (Array[untyped]) -> untyped
  def __pack_yield(v) = v.size > 1 ? v : v[0]

  #: (untyped) -> Float
  def Float(x) = %x{
    switch v := rbUnbox(x).(type) {
    case Integer:
      return Float(v)
    case Float:
      return v
    case String:
      return rbStrictFloat(v)
    }
    return rbFloatOf(x)
  }

  # exception: false answers nil where Float would raise
  #: (untyped, ?exception: untyped) -> Float?
  def __Float_kw(x, exception: true)
    raise ArgumentError, "expected true or false as exception: #{exception.inspect}" unless exception == true || exception == false
    return Float(x) if exception

    begin
      Float(x)
    rescue ArgumentError, TypeError, RangeError
      nil
    end
  end

  #: (Integer) -> Float
  def __Float_integer(x) = x.to_f

  #: (Float) -> Float
  def __Float_float(x) = x

  #: (String) -> Float
  def __Float_string(x) = %x{ rbStrictFloat(x) }
end
