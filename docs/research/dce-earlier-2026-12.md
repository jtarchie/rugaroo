# Dead code elimination earlier in the pipeline, 2026-12-04

The question: can we decide what code is needed before `go build`, ideally from the type graph, instead of
generating and compiling functions the Go linker then drops? This was asked in a brief written without the
code in view. Most of it was already measured on 2026-12-01/02 (`test-time-2026-12-funcs.md`, branch
`dce/linker`). This note answers the brief's questions from that work, checked against current main
(13bb350d), and measures the cases that doc left open.

New measurements: the `dce/linker` tip (079a9a69) in a scratch worktree, with the environment switch on and off
on one binary. Builds use the CLI's default flags (`go build -trimpath -ldflags=-w -gcflags=-dwarf=false`,
inlining on). Each build is a cache miss for `main` only: a unique comment is appended before each build. Two
interleaved runs per side. Load average was 8-11 from another session, so differences under about 10% are noise.

## Answers to the brief's questions

### 1. How big is the opportunity

Share of compiled code (bytes of text symbols in the package archive) that the linker drops: 116_cuba_web 30%,
object_test 31%, string_test 41% (`test-time-2026-12-funcs.md`, "The dead code is ours"). By kind, for cuba:

- methods and free functions we write: 6.8%
- generic copies (instantiations): 11.3%
- wrappers Go generates (promoted methods, interface method wrappers): 11.1%

The brief's caveat about interfaces holds here. The Go linker keeps a method when a reachable interface call
has its name and signature *and* its type is converted to an interface somewhere reachable. Every Ruby class
is converted to `any` somewhere, so the linker's own count overstates what is truly live. Rugaroo cannot use
the linker's answer anyway, since by then the compile cost is paid.

### 2. Dead methods or specializations

Both, in roughly equal parts, and they need different fixes:

- **Dead Ruby methods.** Mostly prelude (core library) methods and the tables built from them. string_test:
  25.1% of all compiled code is dead prelude code (`rbMLoadObjGen`, `rbResponds_byName`, `Encoding::Converter`).
  This is a reachability problem.
- **Copies of live things.** Rugaroo does not specialize a Ruby method per argument-type tuple: one Ruby method
  is one Go function, and a parameter that sees several types is a union or `untyped`. CPA-style blowup does not
  happen at the Ruby level. The copies come from Go:
  - every method of a generic type, compiled for each type argument (`Array[T]` has about 29 methods across 46
    element types in cuba, 23 of which link no method at all);
  - promoted wrappers for embedded parents;
  - interface method wrappers.

  Method-level reachability does not touch these. `dce/linker` works per generic origin, so it keeps a method of
  `Array` live for all element types once one needs it. That is why it removes a median 11% while the linker
  drops 30-41%. The open idea for this half is in `test-time-2026-12-funcs.md`: emit the `_Any` protocol only for
  element types the graph sees boxed. Its measured ceiling is 3-12% of compiled code.

### 3. When the type graph creates method nodes

Up front, for every user and gem `def` (`typegraph.go:175`, `enqueue` for each), plus the few prelude files whose
parameters are typed from use (prism.rb). It never walks other prelude bodies: "call reads prelude signatures but
never prelude bodies: the core library is typed by its RBS" (`typegraph.go:1182`).

So the graph has no edges between prelude methods, and that is where most dead code hangs (answer 2). Reachability
inside the solver would see user→prelude calls only as signatures. It would miss what each prelude method then
pulls in.

Making the graph walk the prelude means solving about 20k lines of core Ruby per program on every compile. That is
the work the RBS signatures exist to avoid, and it lands on every compile, including `puts 1`.

The Ruby-side attempt was made on 2026-12-02 (branch `worktree-agent-a25d1150502d920b2`) and not kept:

- it read reach from the rendered Go, because the graph has no prelude edges;
- it stubbed 19.2% of string_test but only 0.1-2.9% of other large programs;
- it needed 19 special rules;
- it recompiled programs 2-5 times;
- a missed edge was a run-time `rugaroo: pruned`.

Two Ruby-level reachability passes already exist:

- **The emit-time pruner** (decision 49). It runs from `main` in batches during emit: forwarders, dispatchers and
  tables go out only once kept code reaches them. It matches method names without scoping, so it is CHA over names.
  It never drops a needed name, but it keeps every same-named method of every kept type.
- **Gem pruning** (decision 169, `pruneGemMethods`). This is RTA over gem methods (live classes × reached names),
  run before the graph.

The gap between the pruner and the linker is the pruner's lack of scoping. Scoping needs Go types, which is what
`dce/linker` adds after emit.

### 4. Implicit entry points

These are listed in code, not guessed:

- **Ruby-implicit names.** Decision 169's list (`initialize`, `to_s`, `each`, `<=>`, `hash`, `method_missing`, ...)
  is roots for gem pruning.
- **Methods the standard library calls by name.** `stdMethodNames` (`String`, `Error`, ...) roots the pruner.
- **Methods std asserts through unexported interfaces.** `linkDCEStdAsserts` (`Timeout`, `WriteString`, `Fd`, ...)
  covers these in `dce/linker`.
- **Prelude Go helpers.** Go code in `prelude/go` calls Ruby methods by Go name (`.Name(`, `Owner_Name[`). Both
  pruners read that Go, so these are ordinary references.

### 5. What the graph knows about dynamic dispatch

The closed world is closed at compile time. That makes most of the brief's dynamic-feature risk a generation-time
question, not a dead-code question:

- `define_method`, string `eval` and `class_eval` run under MRI at compile time. What they define becomes ordinary
  `def`s (decisions 161, 198, 204, 324).
- `send(:lit)` and `method(:lit)` compile to direct calls (decision 141).
- A computed `send` on known classes is a Go `switch` on the name, with one typed call per target (decision 354).
- On an untyped receiver, a whole-program name walk bounds the names when it can (`rbSendIn_K`, decision 509).
  Otherwise the every-name tables stay (`dynAll`, decision 235). That is the conservative fallback the brief asks
  for, and `RUGAROO_DISPATCH_DEBUG` / `RUGAROO_PRUNE_DEBUG` already print where it fired.
- `method_missing` is the target of an unknown name on a typed receiver (decision 31).

The consequence: every dynamic target is a named Go function reference inside a type switch. There is no `reflect`
and no map of funcs. So any Go-level reachability (the pruner, `dce/linker`, the linker) sees dynamic targets as
static references. The brief's worry, that a dynamic-dispatch mistake "won't be caught at compile time", does not
apply to Go-level elimination.

The one run-time-only hazard is a Go interface assertion. A type keeps a method only to satisfy `x.(FooI)`, so
`dce/linker` keeps the declaration over a `panic("rugaroo: pruned")` body and the method table stays the same.

Verification already exists:

- `scripts/linker-dead --check base.go new.go` fails when a function the linker keeps was removed or stubbed.
- `RUGAROO_DYN_COUNT` / `RUGAROO_DYN_HITS` record each dynamic call site's run-time hits.
- A wrongly stubbed body panics with a fixed message rather than misbehaving.

### 6. A cheaper option that does not touch the graph

It exists: `dce/linker` applies the linker's rule to the pruned Go with `go/types` before `go build`. Its standing
from 2026-12-02:

- `--check` clean on 71 programs;
- median 11% of compiled code cut (max 34.8%);
- no program differed from MRI;
- not enabled, because on the `-short` suite the pass cost more than it saved.

Three things were open, measured below.

## New measurements

### Default (inlined) builds: the pass pays for itself

`go build` with CLI flags, cache miss for `main`, seconds (mean of 2):

| program | wall off | wall on | Δ wall | CPU off | CPU on | Δ CPU | compiled code cut (`--check`) |
|---|---|---|---|---|---|---|---|
| 116_cuba_web | 9.8 | 6.9 | −30% | 25.8 | 20.2 | −22% | 5.9% |
| string_test | 10.9 | 8.4 | −23% | 30.1 | 22.4 | −26% | 20.6% |
| object_test | 21.3 | 17.6 | −17% | 60.6 | 52.5 | −13% | 10.7% |

The pass's cost on cuba is +1.2 s of gen (2.5 → 3.65 s, two runs each). The 2026-12-02 numbers for the others are
+1.2 s (string_test) and +2.6 s (object_test). Net, per edit and rebuild: cuba −1.7 s wall, string_test about
−1.3 s, object_test about −1.1 s.

On the `-short` lane (`-l`, and the build skipped when nothing changed) the same pass lost. On the CLI's default
build it wins.

The cut in compiled code is a poor predictor of build time. cuba loses 5.9% of its code and 30% of its build wall
time. Inlining work and the SSA passes over the removed bodies are what the build spends, and they do not scale
with byte counts.

### Caching on the CLI path

The tests run with the inference and output caches off, so the oracle stays cold (`SetInferCache`: "the CLI does,
tests do not"). In the suite, the pass therefore ran on every compile.

On the CLI, the branch runs the pass inside `finish`, before `saveOutputCache` (`infercache.go`). An output cache
hit returns the already-pruned Go, and the pass costs nothing. `RUGAROO_*` settings are part of the output cache
key (decision 510), so pass on and pass off never share an entry.

Where an unchanged program is rebuilt, Go's build cache hits either way. The pass's cost and its saving both apply
only when the source changed.

### The programs where the build hurts get nothing today, and that is fixable

`linkDCELoudImport` returns early on any module import outside `linkDCEQuietModules` (regexp2, x/text, purego).
`require "yaml"` imports go-yaml and `require "prism"` imports wazero. rubocop needs both, as does brew, as does
any program that reads YAML. These are the 7-14 minute builds, and the pass skips them.

The reason is not that those packages use reflection. Neither calls `MethodByName` or `Method(`, and `prelude/go`
hands them no Ruby values: `yaml.go` walks go-yaml's AST, and `prism.go` passes bytes and `uint64` to wazero. The
real reason is that the pass loads export data for the standard library only (`stdExports` runs `go list` outside
any module). A module import therefore type-checks as invalid, and the pass falls into its every-method rule.

Experiment, in the scratch copy only (`RUGAROO_LINKER_DCE_MODDIR=dir` runs that `go list` in a directory holding
the build's `go.mod`, includes module imports, and skips the early return):

| program | main.go off | on | compiled code cut (`--check`) | test result |
|---|---|---|---|---|
| testdata/test/yaml_test.rb | 1.95 MB | 1.27 MB | 36.4% | 21 runs, 0 failures (both) |
| testdata/test/prism_test.rb | 7.30 MB | 6.70 MB | 9.4% | 9 runs, 0 failures (both) |

`scripts/linker-dead --check` is clean on both: nothing the linker keeps was removed.

rubocop (`overrides/rubocop`, transpile only, both sides; the 14-minute optimized build was not run twice):
| | off | on |
|---|---:|---:|
| transpile | 192 s, 4.7 GB | 223 s |
| main.go | 87.85 MB | 87.84 MB |
| functions | 127,581 | 127,558 |
| stubs | 1,712 | 3,889 |
| `go build` (one run each, noisy) | 304 s wall, 867 s CPU, 10.3 GB | 259 s, 733 s, 12.5 GB |

The pass cut almost nothing because rubocop keeps decision 235's every-name tables (`rbSendByName`,
`rbResponds_byName`): 8,298 `rbDyn*` dispatchers and about 27,600 `Dyn*`/`_Dyn*` wrappers that every computed send
can reach, so Go-level reachability sees them as live. As an upper bound, with the tables cut by hand the pass takes
main.go from 87.8 to 74.2 MB (-15.5%), functions to 106.6k and stubs to 16.1k (pass: 31 s, 4.3 GB).

Bounding the sends that keep those tables is decision 509's name walk. Decision 558 (2026-12-05) bounds more of
its Top cases: aliases, `super`, core results, signature returns, bounded names sent to a class object, and a
`const_set` whose name the walk bounds. rubocop's generated Go is byte-identical before and after (127,595
functions, both tables): every site still traces to regexp_parser's `Syntax.const_missing(const_name)`. Ruby calls
it with any constant name (`implicitNames`), and it `const_set`s that name, so every constant read is Top. Bounding
it needs a gem patch or guard narrowing (its `=~ VERSION_CONST_REGEXP` test) in the walk, and then the next root
shows. Until then the tables, and this 15%, stay.

Probing past it (2026-12-05, a scratch copy of the gems, not committed) shows the roots are a cycle, not a chain.
Removing the `const_set` moved the first reason to rubocop-ast's `instance_method(n).bind_call(self, *args)`
(`node_pattern.rb:105`); replacing that with `send` moved it to `preceding_following_alignment.rb`'s `&predicate`;
replacing that `method(:aligned_token?)` with a lambda changed nothing. Every probe stayed at 127,595 functions,
both tables. The reason printed is only the first one found: about eight computed sends whose arguments reach
every def (`method_definer.rb:46`'s `send method_name, *args`, `commissioner.rb` callbacks, `force.rb`,
`variable_table.rb` hooks, `formatter_set.rb`, regexp_parser `Syntax::Base#method_missing`'s
`self.class.send(name, *args)`) make every parameter Top, which makes each other's names Top. One of them,
`method_missing` forwarding to a class object, is Top by decision 558's soundness rule. Breaking the cycle needs all
of them bounded at once, for at most the 15% above. Not pursued.

## Recommendation

**Keep elimination at the Go level, and do not move it into the type graph.**

The graph cannot see the edges where the dead code is (prelude to prelude). Making it see them means solving the
core library on every compile, and the Ruby-side prototype already showed the rule count and recompile cost.

Go-level reachability is also exact about everything this brief worries about. Dynamic dispatch is already
compiled to direct references, so it shows up as ordinary calls. A miss on a static reference fails `go build`. A
miss through an interface assertion is caught by `linker-dead --check` and fails closed as a `rugaroo: pruned`
panic.

In order:

1. **Land `dce/linker` for `rugaroo build`/`run`, behind `RUGAROO_LINKER_DCE`, and give it module export data.**
   - Rebase onto main (33 commits).
   - Have `stdExports` run in a directory holding the build's `go.mod` (the CLI writes one anyway), and include
     module imports.
   - Drop the quiet-module early return. Keep the `text/template`/`net/rpc` one: those really call methods by
     reflection.
   - Needs a new decision.
   - Whether to turn it on by default for the CLI is the owner's call. The numbers above favor it for programs over
     1 MB.
   - Keep it out of the `-short` lane, where it measured slower.
2. **Price it on rubocop and brew before calling it a build-time fix for them.** It needs one optimized build per
   side, about 14 minutes and 16 GB each, run alone on a quiet machine.
3. **Then do the specialization half separately:** per-element-type `_Any` protocol (ceiling 3-12% of compiled
   code), or the Go 1.28 re-check of the shared prelude package (`test-time-2026-12-funcs.md`, last section).
   Reachability cannot reach these.

Considered and rejected:

- **RTA/XTA/points-to inside the type graph.** It lacks prelude edges; see answer 3.
- **`golang.org/x/tools` RTA (`deadcode`).** It treats exported methods of interface-converted types as roots for
  reflection. That found 0.6% against the linker's 26.4% on string_test.
- **`unused`.** A method that satisfies any interface counts as used.
- **Saturation.** It solves a precision-versus-cost problem in points-to analysis that rugaroo does not have here.
  The bound on dynamic sends is decision 509's name walk, and the conservative fallback is already one visible
  switch (`dynAll`).
- **Unread-field and argument elimination** (useless-variable typing). Fields are not where the cost is: `unused`
  found 111 dead struct fields on string_test, against 2,326 dead functions.
