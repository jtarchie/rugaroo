# Decision 558

**Rule:** `Integer#upto` and `#downto` accept a Float or Rational limit through class twins (`__upto_float`, `__downto_rational`, ...): `upto` stops at the limit rounded down, `downto` at the limit rounded up, and both yield Integers; an Integer limit keeps decision 387's plain `for` loop.

**`5.downto(2.5)` compiled to an error, MRI prints `[5, 4, 3]`** (see also 387, 299; 2026-12-04).

- **Cause.** The prelude declared only `(Integer)` for both, so the argument check refused a Float or Rational limit.
- **Fix.** The argument's static class picks a prelude twin, as decision 299's `Range#step(Float)` does (`__upto_float`/`__downto_float` in `integer.rb`, `__upto_rational`/`__downto_rational` in `rational.rb`). They are not numeric-tower ops: MRI yields Integers, not Floats. A twin is an iterator (its Go body holds `func(yield `), which the class-twin lookup needs. `countedLoopHead` matches only `upto`/`downto`, so an Integer limit still gets decision 387's loop.
- **Limits.** The Float limit is floored (`upto`) or ceiled (`downto`) and clamped to the 64-bit range by `rbFloatLimit`, so `Float::INFINITY` runs to MaxInt as Integer does. NaN runs zero times (MRI loops forever; not reproduced).
- **Not covered.** Without a block, `5.downto(2.5).to_a` is still unsupported (numeric.go's Integer-and-Float message); a limit typed `Float | String` needs narrowing as elsewhere.
- **Proof:** `testdata/test/control_test.rb` `test_float_and_rational_limits`.
