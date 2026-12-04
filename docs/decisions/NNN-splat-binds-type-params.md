# Decision NNN

**Rule:** A splatted argument binds a generic parameter's type variables from the splat's element type; an aliased core method's numbered versions are aliased too (`__detect_1`); an untyped splat element passed to a proc parameter is checked at run time; and a core `cycle` with a block in value position runs as a statement and is nil.

Issue #257: `[1, 2].each_with_object(*b) { |v, o| o << v }` failed with "cannot infer type parameter A", and
its neighbours (`find`/`detect(*a)`, `p [..].cycle(*c) { }`) each failed differently.

1. Decision 184's splat branch in `genArgs` filled a parameter from the splat without unifying its type with the
   splat's element type, so `A` stayed unbound. It unifies as a plain argument does (an untyped element binds
   nothing). Decision 344's open-literal memo then types the memo.
2. `detect` was an alias of `find` but `__find_1` had no `__detect_1`, so decision 556's `switch len(a)` did not
   apply and the 0-argument `find` raised ArgumentError. `alias __detect_1 __find_1`.
3. In 556's cases an `Array[untyped]` splat's elements reached `find(ifnone)`'s `^() -> E` parameter as Go `any`,
   which did not build. `coerce0` now emits a checked `rbAs` for an untyped value going to a proc parameter (a
   TypeError at run time on a mismatch).
4. `cycle` is a void core iterator, so in value position (`p xs.cycle(2) { }`) it was an error. It runs as a
   statement and is nil, as MRI's `cycle` with a block returns nil (the idea of decisions 233 and 416).

5. `find(*a)` with an `Array[untyped]` splat (`a = [-> { :none }]`) calls `__find_dyn`, whose `ifnone` is untyped, so the lambda may answer any class and the call is untyped, as MRI's. A statically typed `find(ifnone)` stays decision 450's `^() -> E`.
