# Decision NNN

**Rule:** An unannotated override whose body's returns do not fit the inherited return type infers its own return and answers the parent's slot through decision 8's adapter; one whose returns fit keeps the inherited type.

`class Q; def nil? = :no; end` overrides `Object#nil?` (`() -> bool`). Decision 13 gave the
override the parent's whole signature, so the body's `:no` failed with `Symbol where Boolean is
expected` (#***), though Ruby allows any value from a user `nil?`.

An unannotated `def` still inherits the parent's parameters, block and type parameters. Its
return is tentative (`Method.retTentative`): `inferRet` runs the body as for any unannotated def
and joins its returns. If the join fits the inherited return (`fits`), the inherited return is
used, so every program that compiled before generates the same Go. Otherwise the method's return
is the join, and decision 8's override handling gives it its own Go name and an adapter for the
parent's slot that converts through `untyped`; an adapter that cannot bridge stays a compile error
naming both signatures. Gem code, an `untyped` or `void` parent return and a parent whose
return is itself inferred keep the old path.

What compiled before still compiles the same way. An Integer join where the inherited return is
`Float` keeps the inherited return, so a literal still converts. A body that does not infer on its
own, such as a `to_s` that recurses through a helper back into `to_s`, keeps the inherited return
instead of failing as recursive. Until a body is found to leave the inherited return, the type graph
reads that return as declared (`sigRet`), so the parameter types it gives callers do not change.

Not covered: a call through an untyped or union receiver still answers `nil?` inline
(decision 516), ignoring a user `nil?`.

*See also decisions 8, 13, 36.*
