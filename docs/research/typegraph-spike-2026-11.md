# A Crystal-style type graph beside the compiler (spike, 2026-11-27)

The user's question, after decision 502 built Crystal's propagation at method granularity: from scratch, should rugaroo
type programs with a graph, as Crystal does, instead of running code generation over rounds? This spike measures it.
Nothing here changes what the compiler outputs.

## What was built

`RUGAROO_TYPEGRAPH=1` (`internal/compiler/typegraph.go`) runs after the compiler's own inference, in the final compile,
and prints how the two agree.

- **Slots** are what Crystal's nodes are at the level that matters here: each parameter typed from use, each method's
  return, each local of each method, each ivar of each class, each yield position, each value constant.
- **One evaluator** walks a method's body over Prism's tree and gives each expression a type from its parts:
  literals, locals, ivars, `if`/`case`/`&&`/`||`, `rescue => e`, multiple assignment, calls. A call on a program method
  flows its arguments (positional, keyword, defaults) into that method's parameter slots and answers its return slot;
  a call on a prelude method answers the method's RBS return under the receiver's type arguments, with block
  parameters bound from the block's signature. Intrinsics with no method entry (`raise`, `is_a?`, `class`, `==`) are
  listed by name.
- **Propagation** is Crystal's: reading a slot registers the method as an observer, a slot that changes re-queues its
  observers, and the work list runs until nothing changes. A slot changed more than 40 times widens to untyped, which
  keeps the lattice finite.
- **No code is generated** and no Go type is chosen. The compiler's own classes, signatures and method table are the
  graph's inputs; the program's top-level bodies are evaluated as methods with no owner.

## Results

Agreement counts only slots the compiler typed (not untyped); "never reached" is a slot no evaluation flowed into.

| program | params same | returns same | graph | compiler's inference (link, ivars, refine, rets, uses, infer) |
|---|---:|---:|---:|---:|
| `124_liquid` | 30 of 46 (65%), 11 never reached | 132 of 225 (59%), 43 never reached | 3 ms | 3.6 s |
| `123_kramdown` | 31 of 106 (29%), 48 never reached | 70 of 116 (60%), 6 never reached | 8 ms | 13.6 s |
| `116_cuba_web` | 13 of 23 (57%), 3 never reached | 18 of 33 (55%), 2 never reached | 2 ms | 1.1 s |
| rubocop (18,085 methods) | 673 of 1,356 (50%), 492 never reached | 3,496 of 5,302 (66%), 560 never reached | 285 ms | 312 s |

The examples and benchmarks that are not gem programs have nothing to compare: their methods are annotated, so the
compiler infers no parameter of theirs. `TestTypeGraphAgrees` holds a small unannotated program at 3 of 3 and 3 of 3.

**How agreement moved with the rules added**, liquid's parameters: 16 same with the first version (calls, literals,
locals); 64 of 401 overall once the top-level bodies were evaluated; 30 of 46 typed ones (65%) once defaults, keyword
arguments and `rescue => e` flowed. Each batch was an hour or less.

**What the graph does not know yet**, rubocop's largest gaps (counts are expressions the graph left untyped):

| gap | count | what it is |
|---|---:|---|
| a call on an untyped receiver | 52,100 | the cascade: everything below a gap is untyped too |
| `children` and other node matchers | 2,876 + | methods rubocop-ast defines by `def_node_matcher` and `method_missing`, which the compiler knows from its boot record (decisions 330, 444) |
| a call on nil | 1,931 | a value the compiler narrows (`x && x.y`, `if x`), which the graph does not |
| splats, `super`, `super(...)` forwarding | 1,415 + 802 + 293 | argument forms the evaluator skips |
| the compiler's own rewritten nodes (`exprNode`) | 1,390 | a pass that rewrites the tree before the final compile |
| constants by path | 861 | constants the lexical lookup did not resolve |

## What it says

- **Speed is the case for the graph, and it is large.** On rubocop the graph's whole solve is 285 ms against 312 s of
  the compiler's inference: three orders of magnitude, because it evaluates each method a couple of times (30,702
  evaluations for 18,085 methods) where the rounds generate code for every method in each of 21 rounds. Even if the
  missing language made the graph ten times slower, inference would drop from minutes to seconds.
- **Agreement after a day is 50-66%, and it rises with each rule.** The gaps are listed above, and none is a wall:
  narrowing, splats, `super` and the boot record's methods are each a known piece of the compiler that the graph
  would have to have. The long tail is the compiler's ~500 decisions; most of them are about what Go can represent
  (unions, tuples, nil boxing), which a graph that only types does not have to model, and the rest is gem leniency.
- **The risk is not two engines disagreeing forever** if the graph becomes the only source of types and code
  generation follows it, as in Crystal. It is that code generation must then express every type the graph picks.
  Today inference and code generation cannot disagree, because they are one walk.

## Recommendation

Do not replace the rounds in one step. The cheapest experiment that uses the graph's speed and keeps today's
correctness is **graph-seeded rounds**: run the graph first and give the rounds its types as their starting state,
only for slots the graph reached with no gap on the way (no untyped input), so that the rounds start near their fixed
point and code generation still decides every type. Measure on rubocop: rounds (21 today), transpile time, and
gen-compare against unseeded rounds; a seed that is wrong is joined by the rounds' own uses, and under the
not-known-yet rounds the state only goes up, so a seed may only be a type the rounds would reach anyway, which the
gen-compare checks. If that halves the rounds, migrating construct by construct (narrowing, splats, `super`, the boot
record) raises the share of seeded slots each time, and the rounds become the checker rather than the solver.

## Graph-seeded rounds: measured and rejected (2026-11-27)

Built on a branch (`RUGAROO_GRAPH_SEED=1`, not merged): one compile before the rounds links the program, solves the
graph, and writes its parameter types into the rounds' state as if a round had found them. Seeds were limited to what
the compiler represents as the graph does: no parameter a splat reaches (the graph does not spread `*args`), no union,
no mixed container (the compiler makes a 2-3 element mixed literal a tuple, decision 22), no type missing an argument
(`Hash.new` first seeded a bare `Hash`, which crashed the compiler's key lookup).

| program | parameters seeded | rounds, off -> on | transpile, off -> on | generated Go |
|---|---:|---:|---:|---|
| `gem_inference` | 33 | 10 -> 9 | 2.7 -> 2.2 s | 297 lines differ |
| `gem_lenient` | 190 | 10 -> 10 | 5.2 -> 5.3 s | 82 lines differ |
| `124_liquid` | 47 | 14 -> 15 | 7.3 -> 7.7 s | identical |
| `123_kramdown` | 47 | 10 -> 9 | 19.3 -> 18.7 s | 27 lines differ |
| `116_cuba_web` | 12 | 6 -> 6 | 5.6 -> 5.7 s | 6 lines differ |

**Why it does not help:** the round count is not set by how far a type has to travel through calls, which is what a
seed shortcuts. It is set by the rounds' structure: three phases (decision 499), each run until a round changes
nothing, so at least two rounds a phase, and by types that arrive late (ivars after discovery, dynamic calls' uses
in the settling phase), which restart a phase. A seeded parameter is one the first phase types in its first round or
two anyway. And because the graph's answer is not the compiler's in every case, a seed changes the generated Go,
which then has to be checked against MRI program by program.

**What this leaves for the graph:** it pays only as the inference engine itself, the rounds gone, with code generation
following its types; the rounds cannot be made cheap by feeding them. That is the migration the spike sized: the
gaps in the table above, plus every typing rule that decides a representation (tuples, unions, nil boxing), which the
graph would then have to own.

## Toward an engine, stage 1 (2026-11-27, branch `typegraph`)

The user's call after the seeding result: build the graph out as a second engine so the two can be compared on equal
terms. Two tools were added first, then rules in the order the tools ranked them.

- `RUGAROO_TYPEGRAPH=diffs` sorts every slot the compiler typed and the graph typed otherwise by kind (never reached,
  untyped, nilability, another class, ...) and names why an untyped slot is untyped, one step back to its root.
- `RUGAROO_TYPEGRAPH=only` is the real test: no round runs, each parameter typed from use takes the graph's type, and
  the program is built and run against MRI.

Rules added: nil narrowing (`if x`, `x.nil?`, `is_a?`, `case/when`, `return unless x`, `x ||= v`); a dynamic call's
typed arguments as uses of every gem method of that name; `super`; rest parameters and splats; a subclass's override
joined into a call on its base; a class body's self and constant scope; compound writes (`a.b ||= v`, `h[k] += v`);
an empty `[]`, `{}` or `Hash.new` typed by what is stored into it later, with a second phase where what nothing filled
is untyped; an ivar nil unless `initialize` assigns it; the prelude's arity and no-block twins (`first` with no
argument).

| program | params same, spike -> now | returns same, spike -> now | graph time |
|---|---:|---:|---:|
| `124_liquid` | 65% -> 76% | 59% -> 65% | 5 ms |
| `123_kramdown` | 29% -> 48% | 60% -> 69% | 8 ms |
| `116_cuba_web` | 57% -> 65% | 55% -> 73% | 3 ms |
| `gem_lenient` (fixture) | 81% -> 87% | 59% -> 68% | 7 ms |
| rubocop | 50% -> 59% | 66% -> 66% | 285 -> 848 ms |

Rubocop's count of calls on an untyped receiver fell from 52,100 to a few thousand; what is left there is mostly calls
on a value the graph holds as nil (about 6,000), then `send`, `__dir__` and constants by path.

**Compiled from the graph alone** (`=only`), against MRI:

| program | transpile, rounds -> graph | dynamic calls, rounds -> graph | output |
|---|---:|---:|---|
| `gem_inference` | 2.2 -> 1.5 s | 14 -> 46 | first 6 of 19 lines, then a `TypeError` |
| `gem_lenient` | 5.0 -> 2.8 s | 309 -> 302 | first 105 of 297 lines, then a method that does not compile |

**What stage 1 found**

1. **Why the graph is fast is also why it is a second implementation.** It is fast because it only computes types.
   The rounds are slow because inference *is* code generation in probe mode: it builds Go text and tries
   alternatives (`try`, `attempt`, `genStmtPastFailure` are on half the profile's stacks). So the graph cannot call
   the compiler's typer; each typing rule has to exist a second time. Counted in the compiler: 21 sites that record
   a use, four kinds of key beside a parameter's (rest positions, block parameters, stored blocks, Self), overload
   arms matched by argument class and literal value, name-mangled twins, open containers, tuples and unions.
2. **Inference here takes feedback from code generation, which a types-only graph does not have.**
   `gem_lenient`'s `rows.each { |r| r << "!" }` types `rows` as `Array[String]` in the graph, and the method then
   does not compile, because a String is a value in rugaroo's Go (decision 405). The rounds see that failure and
   leave the parameter untyped. Crystal has no such loop because its code generation can express every type its
   inference produces. A graph engine here needs either that property, or a repair loop (compile, untype the
   parameters of what failed, solve again), each turn of which costs a final compile.
3. **The slope:** a day of rules moved agreement by 5 to 20 points a program, and the first program compiled without
   rounds. It did not get any program to MRI's output.

**Still open, in the order the tools rank them:** calls on a value the graph holds as nil; parameters never reached
(uncalled attr writers taking their ivar's type, block and `Proc#call` arguments, `send`); overload arms by argument
class; lambdas and stored blocks; the repair loop of finding 2.

## The graph as the engine (2026-11-27, branch `typegraph`)

`RUGAROO_TYPEGRAPH=only`: no inference round runs; the graph types every parameter typed from use (and block,
lambda and stored-block parameters, and a stored block's self) and code generation follows. Code generation stays the
judge of what Go can express: a gem method that does not compile under the graph's types has its parameters untyped
and the graph is solved again (the repair loop), and a user method whose union parameter breaks its body is demoted
as the rounds do (decision 150). How each rule was found is in `typegraph-methodology.md`.

**Rubocop, built from the graph alone:**

| | rounds | graph only |
|---|---:|---:|
| output == MRI on the 11 check inputs | 11/11 | 11/11 |
| cop errors / autocorrected files == MRI | 0 / identical | 0 / identical |
| dynamic call sites | 29,835 | 29,590 |
| transpile, back to back | 394 s | 163-201 s |
| of which inference | ~310 s of rounds | under 4 s of graph solve |

**The other gem programs, no rounds:** all == MRI. Dynamic call sites, graph / rounds: kramdown 708 / 760, liquid
429 / 476, cuba 108 / 100, `gem_lenient` 341 / 309, `gem_inference` 47 / 14. The graph types fewer in the two
fixtures, which exist to pin the rounds' gem rules one case each.

**The whole test suite:** green in the default lane. With the graph as the engine, 3 failures, all wording: two
programs both lanes reject at the same line, the graph's message naming another expected type, and one test that
checks the rounds' own report text.

**Where the graph lane's time goes now:** the solve is seconds; code generation runs five times on rubocop (the
repair loop once, the compiler's own widening pass of decision 444 three times), about 70 s. One combined repair pass
is the next speed lever.

**The corpus** (`scripts/gen-compare`, 348 inputs: examples, testdata, benchmarks, spinel's benchmarks): 319 generate
the same Go under both engines, 29 differ, none newly compiles, none newly fails (3 did: mixed Integer/Float
arithmetic and `Array.new(n) { }`, both fixed).

**Runtime benchmarks** (26 workloads, programs built by each engine): flat except two. The kramdown workload's
output differed from MRI under the graph (a constructor reached only through `klass.new` on an untyped class was
typed from its parameter's default: fixed, fixture `gem_lenient/dnewish.rb`). `pairing_heap` runs 2.5x slower:
the gem's classes are generic (`Node[E, P]`), the compiler compiles one class per instantiation (decision 308), and
the graph does not model instantiation, so those methods' parameters stay untyped (50 dynamic calls; output still
correct). That is the one known gap in kind.

**ruby/spec, both lanes on this branch:**

| | rounds | graph only |
|---|---:|---:|
| core | 9,555 | 9,527 |
| library | 1,951 | 1,951 |
| language | 1,194 | 1,217 |
| total | 12,700 | 12,695 |
| spec programs that fail outright | 0 | 3 |

Most of core's difference is `core/enumerable` (-61), where the two engines type the specs' mixed-value helpers
differently and each lane rejects a different set of examples; `core/file/stat` (+24), `core/kernel` (+7) and
language (+23) go the other way. The three programs: two delegate specs, where an override of a method
`DelegateClass(...)` synthesizes is typed apart from the method it overrides (untyping both in a repair pass did not
reconcile them: tried and reverted), and `language/order_spec.rb`, whose generated Go does not build (the repair loop
covers compiler errors, not Go build errors).

## What flipping the default would mean

Measured: same correctness on everything that runs against MRI (rubocop, the gem programs, the suite, the corpus),
fewer dynamic calls on the large programs, about 2x faster inference-bound transpiles, and ruby/spec within 5
examples. Known gaps: generic class instantiations (`pairing_heap` 2.5x slower at run time), the three spec programs
above, and two error messages worded differently. Not run in the graph lane: the int-overflow, eager-regexp and cgo
suite lanes.

