# Shape-specific logic in the compiler, 2026-12-07

The question: does the transpile logic depend on knowing too much about the exact shape of Ruby code and of
individual methods, and could it be simpler without losing test or ruby/spec coverage? It was prompted by PR 280
(the type graph learning a tuple's `[i]`, `first` and `last`, which code generation already knew).

Short answer: yes. The compiler's unit of work is the individual Ruby shape, and nothing below that layer
generalises. Part of that is duplication that should be removable with no behaviour change. The rest follows
from three standing rules and can only shrink if one of them changes.

Nothing was built or run for this note. The counts are greps over `internal/compiler` (non-test Go) and
`docs/decisions` at ef7af3ea, so read them as sizes. The PR buckets come from each PR's title, description and
file list, not its diff, and the bucketing is a judgment. Outside the PR sample, the evidence for "the whole
compiler" is the grep counts and a sample of 47 decision Rule lines. Those are proxies: any compiler that walks a
syntax tree has many node assertions, and a count of name compares does not say how many are avoidable.

## The compiler as a whole

| Signal | Count |
|---|---|
| Compiler size, 2026-10-01 to 2026-12-01 | 14.8k to 79.4k lines, 19 to 173 files |
| Name string compares (`Name == "x"`; includes the class checks two rows down) | about 900 |
| Name tables (`var x = map[string]bool{...}`) | about 100 |
| Core class checked by name (`RubyName == "Array"` and others) | about 90; Array alone 32 |
| Syntax-node type assertions (`.(*parser.X)`) | about 1,100 |
| Compile-error sites (`errorf`, `unsupported`) | 539 |
| `lenient()` forks (gem code against user code) | 239 |
| Decision numbers cited in code comments | 2,338 |
| Decisions that amend or point at another decision | 439 of 578 |

Caveats on the table:

- The name tables are not all method names. Some hold imports, encodings or CSV options. The method ones
  include `eachReturnsSelf`, `coreReturnsSelf`, `stringMutators`, `tupleMutators`, `blockValueTaken`,
  `storeNames`, `elemWriters` and `universalNames`.
- Decisions per month are not a trend: one commit on 2026-10-23 (808e518b) moved 351 existing decisions into
  one file each.
- Compiler size grew by about 41.7k lines in October and 22.9k in November. Two points do not show whether it is
  flattening.
- A sample of 47 Rule lines (every 12th), bucketed by reading: about 22 are a rule for one construct or an
  exception to an earlier rule, about 15 are a general mechanism (a representation, a pipeline step), and about
  10 are a library fact. So roughly half the decisions are per-shape rules.

## The spinel PRs as a sample

57 pull requests with "spinel" in the title (54 merged, 3 open), numbers 170 to 286.

| Root cause | PRs | Examples |
|---|---|---|
| Missing library surface, fixed in the prelude alone | 13 | `Hash#transform_keys!`, `Array#product` with a block, `Dir.tmpdir` |
| Library gap that also needed a compiler hook | about 7 | `Integer#step(by:)`, `Float#truncate(n)`, defaults for a `Numeric` subclass |
| The typed path cannot express the call; a one-off run-time fallback was added | about 15 | `coerce` (170), `**h` into a method without keywords (177), an override returning another type (253), a predicate block answering nil (262) |
| A recogniser accepts only the literal form | about 12 | a `Struct.new` member must be a Symbol literal (212), `Data.define` on a bare constant only (220), `proc(&l)` (179), `class_eval` with a literal block (256) |
| Two passes disagree | about 5 | type graph against code generation (280), first pass against second (200), the `defined?` walk against lowering (239, 270, 274) |
| A plain run-time or emitted-Go bug | about 5 | 173, 215, 219 |

Other facts from the same set:

- 47 of the 57 change a file under `docs/decisions`. By their descriptions, 29 add a decision and 14 amend one
  (1 does both).
- The median compiler PR adds 93 lines across 2 files. `expr_call.go` (8 PRs) and `expr_args.go` (7) are touched
  most.
- 223, 260, 281 and 286 each give user code a rule that gem code already had.
- 201, 212, 213, 220 and 274 each teach one more construct to see a class or Symbol through a constant or a
  literal Array index.
- About 11 hinge on spinel's `[x, 1][0]` or `(nil; y)` idiom, which exists to hide a value from static analysis.
  Those measure how the compiler treats an opaque value, not what programs usually write.
- 10 spinel issues were still open on 2026-12-07.

## What the numbers describe

1. **The compiler holds facts about the library.** Whether a method returns its receiver, mutates a String or
   takes a block's value is a property of a prelude method, but it is recorded in a Go table. A library change
   can need a compiler change, and each table is a list someone has to remember.
2. **Behaviour is keyed on syntax.** With about 1,100 node assertions, the same meaning written another way (a
   constant behind a local, a block passed as `&b`) misses the recogniser. The question "is this value known at
   compile time?" is answered separately at each call site.
3. **Each construct has two behaviours.** The 239 `lenient()` forks choose between the gem rule and the user
   rule. Both have to be kept correct, and fixes keep carrying one side's rule to the other.
4. **Every refusal is a boundary a program can reach.** There are 539 error sites. A fix moves one fence outward
   for one more shape; it does not remove the fence.
5. **Several evaluators must agree.** The type graph, the probe pass, the final pass, the `defined?` walk and
   the String flow analysis each work out facts about the same code. PR 280 is one disagreement among them.
6. **The rules do not compose well.** Three quarters of the decisions point at another decision, and about half
   of a sample are rules for one construct. Much new work is an exception to an earlier rule.

## What is inherent and what is chosen

Inherent:

- Ruby's core library is large and irregular. The missing-method tail (20 of the 57 PRs) is unbounded but cheap,
  and ruby/spec already tracks it.
- A typed target with no run-time reflection has to settle a lot at compile time.

Chosen: three standing rules, each sound for speed or safety.

- Keep `untyped` to a minimum.
- Never loosen a user-code compile error silently.
- No new untyped run-time machinery, and dispatch is compiled (type switches and direct calls, no method
  tables).

A general fallback does exist: the `Dyn` dispatchers for calls on `untyped` values, and the lenient rules gem
code compiles under. The first two rules keep user code away from it. So for user code, precision is the only
way to accept a program, and precision is what keeps being added.

## Options

Ordered by how much they change behaviour.

| # | Option | Changes behaviour? | What it removes | How to check it |
|---|---|---|---|---|
| 1 | Agreement check: on the final pass, compare each call's type in the type graph with code generation's (extends `RUGAROO_CODEGEN_CHECK`) | No | Nothing by itself; it lists every disagreement in one run | Run over testdata, examples and the corpus |
| 2 | Library facts move from Go tables to marks on the prelude signatures | Should not | The method-name tables | `scripts/gen-compare`: identical Go |
| 3 | One typing function per rule family, called by both the type graph and code generation | Should not | The mirrored rules (tuple, universal calls, intrinsics) | `scripts/gen-compare`: identical Go |
| 4 | One resolver for "the class or Symbol this expression is known to be at compile time", used by every recogniser that needs one | Yes: programs that are compile errors today compile, and `testdata/errors` cases that pin those errors change | The per-site literal checks (bucket 4, in part) | Needs a decision first (no silent loosening) |
| 5 | User code takes the gem-lenient path, with a warning, where the typed path refuses | Yes: compile errors become run-time checks and more `untyped` | Most of the 239 forks and bucket 3 | Needs a policy decision first |

Options 2 and 3 are untested. Identical Go is the target, not a result. For 2, the prelude has no such marks
today beyond `@go_type`, so the mark syntax would be new. For 3, only `tupleCall` and the graph's `intrinsic`
were read; whether each family's type can be separated from the Go it emits has to be checked per family.

Rejected:

- **Back to one engine through the probe pass.** That was the inference rounds: 5 minutes on rubocop
  (decision 504).
- **A rewrite around a general dynamic runtime.** It gives up the speed the project exists for.

## Recommendation

Do options 1 to 3 as separate, small pieces of work. Start with 1, since it sizes 3. Options 2 and 3 are held
to identical Go, so they can land one table or one family at a time and be dropped if a family does not separate.

Options 4 and 5 loosen what user code is refused, so they are policy decisions, not refactors. Do not decide
them yet. Measure first: count how many of the roughly 27 non-library spinel PRs, and how many of the 10 open
issues, compile unchanged when user code is given the lenient path. That number says whether the strict lane is
buying safety or only buying work.

What this will not fix: the 539 error sites and the per-shape decisions stay as long as the three rules do.
Options 1 to 3 remove duplication, not the policy.

## Option 1, built and run (2026-12-07)

`RUGAROO_CODEGEN_CHECK=1` now also prints an `agree call` line for each user or gem call whose type code
generation and the settled type graph give differently (`noteCallAgree` in `internal/compiler/codegencheck.go`).
A line says `own` when both sides typed the receiver the same, so the call's rule is on one side only, and `recv`
when the receiver already differed, so the call inherits a difference from upstream. `T??` against `T?` and
`String!` against `String` count as the same.

Run: `rugaroo gen` over 284 programs (`examples/*/main.rb`, `testdata/run/*.rb`, `testdata/test/*_test.rb`). 57
of them solve a type graph and print a summary; the other 227 print none (the check has no graph record for
them; not looked into further). 44 of the 57 have at least one line.

| | Count |
|---|---|
| Calls typed the same (per visit) | 69,416 |
| Calls the graph has no value for (per visit; synthesized nodes and flows it did not follow, not told apart) | 26,741 |
| Distinct disagreeing call sites | 4,451 |
| of those, `own` | 2,704, in 434 distinct (kind, method, receiver class) shapes |
| of those, `recv` | 1,747 |

`own` sites by kind: both typed but different 1,462; code generation more typed 744; graph more typed 273;
nilability only 225.

The earlier estimate in this note's first draft, "about 9 mirrored rules", was wrong by a wide margin. The gap is
a long tail: the 32 largest `own` shapes cover 70% of the sites and the other 400 cover the rest. What the
largest ones show:

| Family | Examples (code generation / graph) | Sites |
|---|---|---|
| A type parameter bound from an argument or block | `assert_raises(ArgumentError)`: `ArgumentError` / `Exception`; `map { }`: `Array[String]` / `Array[untyped]`; `Hash.new`, `Queue.new`, `Enumerator.new` | about 550 |
| Which overload twin answers (block or no block, argument count) | `to_enum`: `Enumerator[untyped]` / untyped; `zip`, `step`, `=~`, `Dir.mktmpdir`, `URI.open` | about 400 |
| Nil stripped or added by the method | `compact`: `Array[T]` / `Array[T?]`; `Hash#[]`, `lazy` | about 470 |
| A call on an untyped receiver that code generation still types | `respond_to?`, `class`, `+` | about 80 |
| Graph more typed than code generation | `Symbol#===`, `Integer#===`: untyped / `Boolean`; `zip` in gem code | about 140 |
| Method objects, procs and lambdas | `method(:x)`: `Method[...]` / untyped; a `proc`'s parameter list | about 110 |
| Tuples (PR 280's case) | `[a, b][0]`: `String?` / `untyped?` | 41 |

The site counts per family are sums over the listed shapes only, so they undercount each family.

What this changes:

- The two evaluators differ on about 4% of the calls both type (2,704 distinct `own` sites against 69,416
  visits typed the same; the units differ, so the ratio is rough). No test fails on these: code generation
  repairs what the graph got wrong, at the cost of a conversion or an untyped parameter.
- Option 3 (one typing function per rule family) is larger than "tuple, universal calls, intrinsics". The
  families that matter are overload selection, type-parameter binding and nil handling. Those are the core of
  how code generation types a call, not side tables.
- The list is now reproducible, so each family can be sized before anyone commits to sharing its rule.

## Option 3, first pass (2026-12-07, decision 579)

Goal set for the pass: halve the `own` sites by sharing one rule between the graph and code generation, or by fixing
the graph's representation, never by copying a code generation rule into `typegraph.go`.

The counts above came from an ad-hoc loop that passed no per-input flags, so the gem programs failed and were left
out. `scripts/agree-check` passes them (`# load_path:`, `# gem:`, `# trace:`): 284 inputs, 66 solve a graph, and the
baseline is **4,193** `own` sites, not 2,704. Every count below is the script's, with 0 inputs failing, except the
four marked rows, where `infer_test.rb` failed to compile during the measurement (PR 280's test was applied before
its fix), so those read slightly low.

| Step | Kind | Own sites |
|---|---|---|
| Baseline | | 4,193 |
| `flatOptType` | shared | 3,449 |
| `raisesType` | shared | 3,091 |
| `selfTwin` | shared | 2,759 |
| `universalType` | shared | 2,560 (low) |
| `selfEnumType` | shared | 2,241 (low) |
| `&:name` as a block | graph representation | 2,122 (low) |
| `=~`, `__dir__` | graph correction | 2,028 (low) |
| `tupleField` (PR 280's case) | shared | 1,911 |
| `blockOverload`/`blocklessOverload` in `twinFor` | shared | 1,903 |
| `__name_0` rule dropped | graph correction | 1,877 |
| `===` without a definition is `==`; `class` on untyped; lambda compared by published parameter types | code generation fix; shared; check fix | 1,633 |
| `matchSetType`; `unless (x = e).nil?` narrows; `tupleTypes`; `_1`/`it` parameters | shared; code generation fix; shared; graph representation | 1,513 |
| statement `p` of a mutable String; `untyped?` flattened once solved; `classOfType` | code generation fix; graph correction; shared | 1,432 |
| a class-body constant evaluated in its class | graph correction | 1,408 |
| Range literal endpoints; an annotated local's constructor | graph corrections | 1,351 |
| `next v`; `lastMatchRewrite` | graph correction; shared | 1,349 |
| `Method[F]` values: `methodSig`, `methodDyn`, `methodFnOf`, `methodValueType` | shared | 1,241 |
| `iterEnumType`: a blockless iterator call is an Enumerator | shared | 1,220 |
| `literalTwin`: the overload a literal argument picks | shared | 1,208 |

So 4,193 to 1,208 (71% fewer). The table's first count of 1,513 was the first pass's end; the rows after it are a
second pass over what that pass listed as left.

At 1,513 (64% fewer). The goal's literal number was "under 1,350", written against the ad-hoc 2,704; half
of the real baseline is 2,096, which the pass passed at `tupleField`.

One of the steps is a change to the check, not to either evaluator: 98 sites compared the graph's lambda handle,
printed `^() -> untyped`, with code generation's full type. With the old comparison the end count would be about
1,600.

Guards: method names compared or listed in `internal/compiler` 3,064 to 3,059 (three greps); rubocop's
`RUGAROO_TYPEGRAPH_CHECK` 0 before and after; lint clean. Two steps are changes to the comparison, not to an
evaluator: the lambda one (98 sites) and the annotated local's constructor (39). Without them the count was about
1,490 at 1,349, and is 1,343 at the end (1,208 with them), measured with both switched off.

What the pass found beyond the count:

- **Sharing is cheap where the type is separable.** Each shared function is 10 to 40 lines lifted out of the code
  that emits Go. None changed generated Go by design.
- **The check finds real bugs on both sides.** The graph ignored `_1`/`it` blocks and `&:name`. Code generation
  compiled `:a === x` as a dynamic call in a gem (a compile error in user code) and did not narrow
  `unless (x = e).nil?`.
- **A shared rule can expose a mirrored one.** `tupleField` made the graph read a field of `[Sub.new, Base.new]`,
  which the graph's copy of the literal rule called a tuple and code generation calls an `Array[Base]`. That was a
  compile error in `TestBootAutoload` for one commit (83c08499, fixed in 607e1528 by `tupleTypes`). The short test
  lane caught it; `./internal/...` alone did not.
- **Tests used the mixed-literal read as "an untyped value".** Typing it changed what two graph tests exercised;
  they now pass a value through an `(untyped) -> untyped` def.

What was left at 1,513, by cause (the second pass took the `p` and class-body constant rows, and the annotated-local
part of the `.new` row; 1,349 remain). Each of the others needs a decision, not a lift:

| Family | Sites | What blocks sharing |
|---|---|---|
| `method(:x)`, `instance_method` | about 83 | The graph has no `Method[F]` value. Typing it means the graph also flows `.call` arguments through method objects (`methodValueCall`). |
| Type arguments of `.new` (`Hash.new`, `Queue.new`, `Enumerator.new`, a user generic) | about 90 | Code generation binds them from the type expected where the value lands. The graph only joins forward from writes. |
| `p` of a mutable String | 44 | Decision 543 makes `p(buf)`'s value the String. The graph has no mutable-String type. |
| `zip` views (decision 389), lenient `Hash#[]` (decision 444) in gem code | about 85 | Code generation rewrites the call and answers untyped; the graph follows the signature and is more typed. Agreeing means either typing the rewrite or telling the graph about it. |
| A constant assigned in a class body | about 50 | The graph evaluates its value in main's scope. Giving it the class's scope (tried) moved sites from `recv` to `own` and raised the count on three gems, 160 to 174, so what it uncovers has to be worked first. |
| Calls the graph has no value for | 78 | Not diagnosed. |
| The rest | about 1,080 in about 500 shapes | One to eight sites each. |

The last row is the answer to the original question in numbers: after the rules that generalise are shared, two
thirds of what remains is single shapes.
