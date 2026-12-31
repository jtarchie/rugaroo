# Per-assignment local typing with loops (Braun SSA): measured, not built (2026-12-15)

**Question.** zruby (tenderlove/zruby) builds SSA from Prism with Braun et al. 2013 ("Simple and Efficient Construction of SSA Form", CC 2013): one walk, lazy phis, loop headers sealed when the back edge is known, trivial phis removed. rugaroo approximates the same local dataflow three times (`rebind.go` for decision 507's versions, `unset.go`'s `maybeUnset`, the measurement-only `typegraph_flow.go`), and all three give up on a local carried around a loop. Would one Braun pass that types each version, loops included, type enough more to be worth building?

**The code is gone** (2026-12-30): the switch and `internal/compiler/typegraph_flow.go` were deleted once this was answered; `git show e37f1aaa:internal/compiler/typegraph_flow.go` has the file, and `git grep flow e37f1aaa -- internal/compiler/typegraph.go` its hooks.

**Method.** `RUGAROO_FLOW_LOCALS_MEASURE=count|1 RUGAROO_TYPEGRAPH_STOP=1 RUGAROO_NO_OUTPUT_CACHE=1 rugaroo gen -trace` on examples 123 (kramdown) and 124 (liquid), and on rubocop through `overrides/rubocop/setup` (`gen $I -trace main.rb --cache false --no-parallel a.rb`), at c63539da. `count` leaves the solve as it is; `1` lets reads take their version so the gain cascades. The ceiling for loops is the "written in a loop, with a typed write" bucket: what a pass that versions loop-carried locals could type at most.

**Result** (receivers, the call sites that would stop being dynamic):

| program | untyped local receivers | typed by versions today (count / 1) | loop-carried ceiling |
|---|---:|---:|---:|
| rubocop | 21,977 | 32 / 37 | 44 |
| kramdown | 469 | 10 / 8 | 4 |
| liquid | 434 | 1 / 1 | 1 |

Why rubocop's local receivers stay untyped (count mode):

| reason | receivers |
|---|---:|
| no write reaches it (a parameter, a block parameter) | 14,598 |
| an untyped value assigned | 6,820 |
| written in a loop | 339 (44 with a typed write) |
| read in a closure, written after it | 42 |
| written in a closure | 53 |
| merged at a branch join with an untyped side | 43 |
| the join is a union the slot demoted | 38 |
| everything else | 44 |

**Conclusion.** 97% of untyped local receivers come in untyped from outside the method (parameters, and values assigned from untyped calls); flow inside a method, loops included, accounts for under 3%, and versioning loop-carried locals could type at most 0.2% of rubocop's. The Braun pass is not built: its only gain would be replacing three walks with one, which does not pay for a rewrite of decision 507's code generation. The lever is inter-procedural (typed callees, parameter and return types: #159, #160, #163). Re-measure if parameter typing improves enough that "no write reaches it" stops dominating.
