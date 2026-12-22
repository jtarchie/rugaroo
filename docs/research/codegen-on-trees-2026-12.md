# What the generated Go would gain from more tree passes (measurement, 2026-12-22)

*rugaroo at fba5d0b8, Go 1.27.5, darwin/arm64. Nothing here is built. The counting tool and the hand-edited programs were throwaway (session scratchpad); the method is in each section so a number can be re-made.*

The question after decision 587: codegen now holds Go as nodes, so is there a better code generator to be had from passes over those nodes? Six ideas were listed before measuring. Five do not pay. One does, in a smaller form than proposed.

One correction to the premise first. Passes over the generated Go's tree are not new: `formatGo` has run `specializeSelf`, `inlineBlockLoops`, `inlineIdxSet` and `inlinePush` on the parsed output since decisions 377, 387, 391 and 402. Decision 587 removed the reparse in front of them and gave codegen nodes to build with; it did not make tree rewrites possible for the first time.

## Summary

| idea | measured | verdict |
|---|---|---|
| index loop in the Array copies of Enumerable helpers | inject −43%, select −17% on micro-programs; benchmarks 0 to −7% | **do it**: a few lines in `specializeSelf` |
| paste block bodies at the call site | adds 2-4% over the row above for inject, 19% for select; 0% for `map` and `each` | not worth a general inliner (decision 348 stands) |
| dedupe identical functions | 0.0-0.5% of functions are free-function duplicates | dead |
| peephole cleanup | ~1,500 sites per 100k lines, all of them shapes Go's compiler already erases | no runtime value |
| `go/types` over the output in-process | +10-15% compile time, plus 0.5-1.8 s to load std from source | debug lane at most |
| drop linker-dead functions after generation | not re-measured | already answered in `dce-earlier-2026-12.md` |
| reuse the inference probe's tree | infer + emit is ~2.1 s of object_test's compile | small; see below |
| lazy parse of prelude Go | at most 25 ms per compile (−6.5% on a small program, −0.2% on a large one) | not worth its machinery |

## Programs

Generated with `RUGAROO_NO_INFER_CACHE=1 rugaroo gen`: `examples/005_word_count` (6k lines of Go), `benchmarks/blocks.rb` (7k), `benchmarks/collections.rb` (10k), `examples/116_cuba_web` (103k), `testdata/test/stdlib_test.rb` (119k), `testdata/test/object_test.rb` (227k). `benchmarks/kramdown.rb` and `liquid.rb` need `-trace` and were left out; rubocop was not regenerated.

The counter parses each `main.go` with `go/parser` (no comments) and walks it once.

## Duplicate functions

Key: the printed signature and body, name left out.

| program | functions | free-function duplicates | same-body methods on other receivers | their lines |
|---|---:|---:|---:|---:|
| 005_word_count | 520 | 0 | 93 (17.9%) | 2.3% |
| blocks | 663 | 1 (0.2%) | 99 (14.9%) | 2.0% |
| collections | 1,063 | 3 (0.3%) | 173 (16.3%) | 2.7% |
| 116_cuba_web | 10,887 | 23 (0.2%) | 2,861 (26.3%) | 9.0% |
| stdlib_test | 13,192 | 27 (0.2%) | 3,417 (25.9%) | 8.7% |
| object_test | 25,251 | 123 (0.5%) | 7,085 (28.1%) | 14.9% |

- The free duplicates are Ruby aliases (`Array_Size`/`Array__Len`, `Date_Succ`/`Date_Next`). Nothing to collapse.
- The same-body methods are `Op_eq`, `_Consts`, `_Dup`, `ToS`, `Inspect`, `Message`, `_Copy`, `IncludeQ`: one per class because a Go method set needs them. A tree hash finds them but cannot remove them. `test-time-2026-12-funcs.md` already priced the two ways out: an embedded base costs what the methods did (the promoted wrappers), and only fewer Go types cuts compile time.

## Peephole shapes

| program | `T(x)` where x is already T | `any(x).(T)` where x is T | immediately-called closures | `_ = name` | temps read once, next statement |
|---|---:|---:|---:|---:|---:|
| 005_word_count | 6 | 0 | 7 | 6 | 7 |
| 116_cuba_web | 230 | 2 | 141 | 325 | 390 |
| stdlib_test | 297 | 2 | 88 | 102 | 561 |
| object_test | 787 | 4 | 241 | 230 | 857 |

- The first two columns come from `go/types` over the file; the rest are syntactic.
- `any(x).(T)` appears 600-800 times per large program, but in all but 2-4 of them x is an interface or a type parameter: they are real assertions.
- A same-type conversion, a temp read once and `_ = name` compile to nothing. Removing them shortens `main.go` by under 1% and changes no instruction.
- No immediately-called closure is a single `return`. They are prelude Go's own package initialisers and `begin`/`rescue` bodies (`rbBegin`, `rbBeginV`), which need the closure for `defer`.
- Explicit boxing of a non-pointer value into an interface: 29-44 sites per large program. The boxing that costs run time is implicit (an argument to an `any` parameter) and comes from `untyped`, which is a typing problem, not a peephole one (`runtime-speed-2026-11.md`).

## Type-checking the output in-process

`types.Config.Check` on the generated file, std imported by `importer.ForCompiler(fset, "source", nil)`, other modules faked as empty packages (so each use of regexp2, x/text or purego is an error: 17-80 per large program, 0 on small ones).

| program | check | compile today | std import, once per process |
|---|---:|---:|---:|
| 005_word_count | 49 ms | 414 ms | 0.5 s |
| 116_cuba_web | 494 ms | 3.39 s | 1.8 s |
| object_test | 1,015 ms | 10.26 s | 0.7 s |

10-15% on every compile, before the std import, and a real importer for the three outside modules would need the module cache. `go build` reports the same errors a second later. Only worth having as a debug switch that maps a Go type error to its Ruby line; not on by default.

## Blocks: where a closure is still called per element

Call sites that pass a closure literal: 184 (cuba), 522 (stdlib_test), 482 (object_test). Most are not iteration: `rbBegin`/`rbBeginV` (56, 49, 79), `assert_raises` (0, 68, 36), `Ref`, `Thread.new`, `File.open`, `Dir.mktmpdir`. Iteration with a value block: `Array_Map` 8 / 44 / 87, then `Enumerable_*_onArray` (select, reject, inject, any?, find) at 2-7 each. `for x := range recv.Each()` and `range Array_Each(...)`: 55 / 128 / 146.

### Hand experiment

Six programs, each a block over a 300,000-element `Array[Integer]` run 60 times. "small" is a one-expression block; "big" is five statements, past Go's inline budget of 80. Built with the CLI's flags; `GOMAXPROCS=1`, instructions retired (`/usr/bin/time -l`), best of 3, every variant printing what MRI prints.

- **generated**: what the compiler writes today.
- **helper loop**: only the helper edited: `for x := range self.Each()` becomes `for i := 0; i < len(self.s); i++ { x := self.s[i]`. The block stays a closure.
- **pasted**: the block's body moved into an index loop at the call site, as decision 402 does for `count` and `sum`.

| program | generated | helper loop | pasted |
|---|---:|---:|---:|
| `inject`, small | 928M | 532M (−43%) | 514M (−45%) |
| `inject`, big | 2,461M | 2,273M (−8%) | 2,257M (−8%) |
| `select`, small | 949M | 788M (−17%) | 605M (−36%) |
| `map`, small | 566M | n/a | 529M (−7%) |
| `map`, big | 1,963M | n/a | 1,962M (0%) |
| `each`, big | 2,319M | n/a | 2,246M (−3%) |

Reading:

- `Array#map` is already an index loop in the prelude and `each` is a range over `Array_Each`, which Go inlines. Pasting the body gains 0-7%. This is decision 348's finding again, now also for a body past the budget.
- The cost is in the Enumerable helpers. `specializeSelf` (decision 377) copies `Enumerable#inject` as `Enumerable_Inject_onArray`, but the copy still ranges over `self.Each()`: an iterator closure, a yield closure, and the block. That is ~22 instructions per element for `inject` and ~9 for `select`.
- Rewriting that one loop inside the copy takes 96% of what pasting takes for `inject`. `select` keeps a second half (the block and `Array_Op_shl` are still calls).

### The helper loop on the benchmarks

Every `for x := range self.Each()` in every `_onArray` function rewritten by a regexp over `main.go`; same flags and measure. Repeat runs of one binary differ by up to 2% (the collector), so only array and blocks are outside the noise.

| benchmark | `_onArray` functions rewritten | generated | rewritten |
|---|---:|---:|---:|
| array | 2 | 148M | 137M (−7.4%) |
| blocks | 5 | 374M | 357M (−4.5%) |
| collections | 16 | 931M | 925M (−0.6%) |
| objects | 3 | 202M | 201M (−0.5%) |
| strings | 2 | 109M | 109M |
| hash | 1 | 84M | 84M |
| json | 2 | 1,438M | 1,426-1,498M (noise) |

A real but small gain, for a small change.

## Where compile time is

`RUGAROO_TIMING=1` on object_test prints its phases twice (two passes): emit 0.83 + 0.75 s, infer 0.30 + 0.22 s, ivars 0.29 + 0.23 s, format 2.0 + 3.7 s. Reusing a probe's tree for the final emit can save part of the infer and emit rows.

The format row is not printing or parsing. A CPU profile of the same compile (`RUGAROO_CPUPROFILE`, 10.4 s): `formatGo` 4.68 s, of which `emitNext` 3.04 s (the dispatchers and Dyn wrappers written as the pruner reaches them: `dynWrappers` 2.0 s), `goOut.file` 0.48 s and `printChunks` 0.46 s. `Class.lookup` is 0.73 s across phases.

### Lazy parse of prelude Go: measured, not built

The lever `go-ast-codegen-2026-12.md` left open was to parse a `prelude/go` declaration only when the pruner keeps it. Measured before building:

- All 89 files (1.15 MB, 1,852 declarations) parse in 23 ms: 343k allocations, 11 MB. Tokenizing them alone, which any splitter needs some of, is 11 ms.
- Kept by bytes: 005_word_count 7%, 116_cuba_web 39%, object_test 30%.
- **The real ceiling.** A throwaway switch that left out every file the finished program kept nothing from (a list made from the output, so a perfect oracle at file granularity; it over-skipped one file, so the true figure is a little lower): 005_word_count 410 to 383 ms (−6.5%), hello world 392 to 367 ms, object_test 10.20 to 10.17 s (−0.2%). Medians of 15 (3 for object_test).

So at most 25 ms per compile, whatever the program's size. Building it means an index of each file's names made without parsing, the pruner asking for a file when it reaches one of them (methods, receiver types, `var _` initialisers and `init` included), and either a changed declaration order in the output or new placement code to keep it. That is not worth 25 ms. Not built.

### The fixed cost of a small program

`puts "hi"` takes 388 ms through the CLI with the caches off (80 ms when the output cache hits, 45 ms for the process to start and print usage), against 405 ms for 005_word_count: a small compile is almost all fixed cost.

**Profiling on macOS misleads here.** A Go CPU profile put 33-50% of the samples in `runtime.madvise`, while `/usr/bin/time` gave 0.5 s of system time for a run whose profile showed 3.8 s there. The numbers below are from Linux (`GOOS=linux`, an `alpine` container): one process compiling the program 35 times, the last 30 profiled, 348 ms each.

| share of the compile | what |
|---:|---|
| 43% | `emitProgram`: 35% is `emitMethod`, every prelude method's body, each generated twice (decision 13's analysis run, then the emitting run: 13% and 11%) |
| 42% | `formatGo`: parsing the text units 15% (the prelude's Go is 23 ms of it), placing node units 12%, the pruner's sweep 6%, resolving names 6%, printing 3%, `emitNext` 2% |
| 7% | `link` |
| 6% | `discoverIvars` |
| 2% | `loadPrelude` (the parsed prelude is cached in the process) |

So the fixed cost is generating the whole core library and then pruning most of it: 005_word_count's output keeps 521 functions.

**The ceiling of not generating what is pruned.** A throwaway switch made `emitMethod` skip each prelude method whose Go name the finished program does not declare (the list read from a first compile's output, so an oracle; a name matching as a suffix was kept too). In-process medians of 30:

| program | all prelude methods | only the kept ones |
|---|---:|---:|
| `puts "hi"` | 325 ms | 203 ms (−38%) |
| 005_word_count | 335 ms | 224 ms (−33%) |

The output differed in 22 and 130 lines (a few helpers and one class that only a skipped method had kept alive), so the figure is a ceiling, not a result. In absolute terms it is about 120 ms per compile whatever the program's size: a third of a small compile, about 1% of object_test's.

**By kind** (same oracle, restricted): skipping only the unkept `%x` primitives gives 317 to 308 ms on `puts "hi"` and 329 to 326 ms on 005_word_count; only the unkept Ruby-bodied defs, 230 and 250 ms; both, 202 and 222 ms. The gain is in the Ruby bodies, which are the ones whose generation has side effects.

**Design read (not built).** A read-only pass over the emitter and pruner found a workable shape: emit each prelude method's head eagerly with a sentinel body, have the pruner ask for the body where it enters a function (`prune.go` `keep` and the stub upgrade), fill it from `emitNext`, and graft it over the head so declaration order holds. What stands against it:

- Generating a body records state later emitters read once. Most is guarded by `tableInputs` (a late change is `errPruneIncomplete` and an eager recompile), but `dynAll`/`dynAllStrict`, `usesLineNo` and several maps are not, and `widenPending`, `aliasErrs`, `optStorePending` and the mutable-String refusals are read before `formatGo` runs. A miss there is silent at run time (`send` losing names), so every one needs a guard first.
- How often a late body would force the eager recompile is unknown; each one costs a wasted compile. More `emitNext` rounds also add `_DynGenN` methods (decision 431 measured +135 functions in cuba), and a slower `go build` outweighs the saving.
- The saving is about 100 ms of a `rugaroo run` that then spends a second or more in `go build` and link, and nothing when the output cache hits (80 ms).

Verdict: not worth building for the CLI. It would be worth revisiting only if in-process compile time of many small programs became the bottleneck somewhere.

Emitting a prelude method only when the pruner reaches its name is the lever. The pieces exist: `formatGo` already asks `next(reached, selected, kept)` for forwarders, dispatchers and tables in batches until nothing new is reached (decisions 49, 431, 432). What it would have to settle: everything generating a body records for later emitters (instances asked for, dispatchers used, constant tables), the order of declarations in the output, and `errPruneIncomplete`'s rule that tables go out after the last dispatcher. Not designed here.

## Recommendation

*Item 1 is built: decision 588.*

1. **Index loop in the Array copies.** In `specializeSelf`, when the copy is for `Array` and the program has not defined its own `Array#each`, emit `for i := 0; i < len(self.s); i++` for a range over `self.Each()`. The guard matters: MRI's `Enumerable#inject` on an Array does call a redefined `each` (unlike `count` and `sum`, which are C on Array; decision 402). It re-reads the length each step, as `Array_Each` does, so a block that changes the receiver sees what it sees today. It needs a new decision and a test with an overridden `Array#each`. Expected: 0 to −7% on the benchmarks, up to −43% on an `inject`-heavy loop.
2. ~~Lazy prelude Go parse.~~ Measured after this list was written: 25 ms per compile at most (section above). Dropped.
3. ~~Emit a prelude method only when it is reached.~~ Up to a third of a small compile, but designed and judged not worth its risk (section above).
4. **Nothing else from this list.** Dedupe, peephole, in-process type-check and a general block inliner each measured at or near zero.

What trees do buy, and what this pass did not measure, is cheaper *new* lowerings: each further case of decisions 387/389/402 is a rewrite of nodes that are already there, with no parse in front of it. Whether a given one is worth adding is still decided by a hand experiment like the one above.
