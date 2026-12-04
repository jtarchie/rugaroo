# Decision NNN

**Rule:** `super` whose argument count its target cannot take goes to the `__<name>_<count>` overload beside that target, as a call does (amends decision 12).

A reopened `Array#first` calling a bare `super` found Enumerable's `first(n)` through `superEntry` and raised an arity error: only ordinary calls consulted `fctx.overload`, so the no-argument twin `__first_0` (decision 12's convention for RBS's optional `n`) was never reached. `genSuper` now asks `superCountOverload` first. It applies only when the count does not fit the target and no splat is among the arguments (the count is then unknown at compile time); prepend copies (decision 199) and `@go_type` container bases (decision 202) keep their targets. The twin is looked up from the receiver class, as a call's is, but taken only when it has the target's owner: a receiver class's own twin (Range's `__first_0`) is the method the reopening replaced, and MRI's super skips it. With no matching overload, decision 421's arity error stands.

Two things the repro also needed:
- **A reopened core container's mixed return is untyped.** `r.nil? ? :none : r` in a reopened `Array` method returns both the element type variable `E` and `Symbol`; a type variable has no union slot, so `inferRet` joins them to `untyped` instead of asking for an annotation. Only an owner with a `@go_type` (the prelude's Array, Hash, ...) takes this; a user class keeps the "returns both ...; annotate its return type" error.
- **Enumerable's `min(n)`/`max(n)`/`min_by(n)`/`max_by(n)` use `take(n)`**, not `first(n)`: MRI's do not dispatch through `first`, so a reopened `first` with no parameter no longer breaks them.

Proof: `testdata/run/super_reopened_core.rb`.
