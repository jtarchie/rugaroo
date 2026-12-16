# Typed callees for mutable Strings: plan (2026-12-15)

The work decision 543 §7 leaves open, which decision 582's items 2-4 and #163 depend on. Read-only planning pass; line numbers are as of c63539da and must be re-checked.

## Where the joins are

- **The walk runs before any type information.** `strFlowRun` (compiler.go:1053) runs before `link`; the type graph is solved only in a round compile (`roundPass` → `fillFromGraph`), after link and `discoverIvars`; `solve` panics on the first refusal (strflow.go:1685), so a refused compile never reaches a solve. Fully annotated programs never solve the graph at all (`needInfer` fires only for parameters typed from use, infer.go:268). Typed callees therefore start with a pipeline change.
- **Joins by name:** `c.user = s.defs[n.Name]` (strflow.go:1100-1102); `callees` (:1332-1346) keeps every def of the name when `recvClasses` (:1361-1390) gives up (a parameter, a call's value, an opaque origin); `selfCallees` (:1349), `ctorCallees` (:1306), `callValue` (:1069), `bindPending`/`userOnly` (:1146-1200), `blockFeed` (:1502).
- **Joins by last name segment:** `sfConstName` (:251), `declareIn` (:298-305), `ivarPlace` (:632, so `A::Page#@out` and `B::Page#@out` are one node), `programClass`, `inAncestry`, `owners`, `sharedIncluder`, `joinFamilies`, result keys `ivElem`/`ivars`, and codegen's `strIvarOf` (strbuf.go:753) and strcheck.go:128.
- **What the graph has:** `c.callRecv` per call (typegraph.go:1287), carried as `inf.callRecv` / `inf.recvAt`; the accessor `sendNames.recv` (sendnames.go:2395) already handles all three cases (decision 509). Calls with no entry (top-level defs, `&.`, own-block calls, the walk's own copies) count as untyped. `tgRecord.callee` is CODEGEN_CHECK-only and keeps one callee; not usable.

## Phases

| Phase | What | Risk |
|---|---|---|
| 0a | `RUGAROO_STRBUF_CHECK` reports refusals by code (O/T/D/T-ivar/D-ivar), seed and class size even when the solve refuses; the metric for every later phase | none |
| 0b | Name only real seeds as "the String appended to": `closure` re-roots `why` at any `<<` receiver today, so an `Array[String]` push (union_test.rb:537) is named as a String append | none (naming only) |
| 1 | Classes keyed by resolved full name (`cls.RubyName`), not the last segment; move the walk into `link` after supers/includes | low; splitting false merges is fail-closed through `strIvarStore` |
| 2 (done: decision 586) | Typed callees: in the final pass, `callees`/`userOnly` use the receiver type from one accessor lifted out of `sendNames.recv` (`recvTypeAt`); a `TClass` set binds those classes' ancestry, subclass overrides and includers; untyped keeps the join by name. Rounds run the walk with `strMut = nil`; a seeded pre-inference compile forces one solve | pipeline order (rounds / pre-inference / final); soundness kept because the typed set is a subset of the name set and a dropped edge errors at `coerce` |
| 3 | Bounded D and T for ivars, checked late (near `strRaiseIvarErr`) from per-def call and ivar records. D: a computed send refuses only its receiver's class family's ivars, bounded by decision 509's names; untyped or class-object receivers and `Marshal.load` stay program-wide. T: the closure of calls from the thread block; program-wide on computed send, `method`, stored procs/`&blk`, `define_method`, `instance_exec`, `method_missing` | T's implicit library callbacks (`to_s`, `inspect`, `==`, `eql?`, `hash`, `<=>`, `each`, `to_str`, `to_ary`, `coerce`, `===`, `initialize_copy`, `respond_to_missing?`, `marshal_dump`, ...) are a hand-written list: each needs a refusal probe |

Each narrowing relaxes a user-code compile error, so phases 2 and 3 need the owner's sign-off (decision 582 §2). Gates for every phase: the gem programs and rubocop generate identical Go (the walk skips gem files, strflow.go:153), `RUGAROO_STRBUF_CHECK` 0 DISAGREE, the `RUGAROO_STRBUF_ALL` stress lane has 0 programs that compile and differ from MRI.

## Not shared with general typing

Typed callees consume receiver types and produce none, so they do not move rubocop's dynamic-call count (docs/research/flow-locals-braun-2026-12.md: the untyped values come from parameters and call results). Shareable: the `recvTypeAt` accessor and a "receiver type → candidate user defs" helper, which decision 153's narrowing (decision 583) can also use.

## To verify before phase 2

That nothing reads `strMut` between the walk's old and new positions; that `strMut = nil` in rounds leaves `RUGAROO_TYPEGRAPH_DUMP` unchanged; that a forced `needInfer` works with no parameters typed from use; lexical full names match `RubyName` for reopened and nested `A::B` classes; how `g.self` treats a module receiver; a possible existing gap: a captured Array local whose elements are mutable (`Thread.new { rows[0] << "y" }`) may not be refused; `RUGAROO_NO_FILE_REUSE` lookups by node pointer fall back to name joins (fail-closed, but different Go).

Left out: yield of a `*StrBuf` (code X), `String!?` with nil callers, `<<=`, class-object ivars, the untyped `.new` refusal of every mutable `initialize`, flavors in the graph's lattice (§9.8 forbids them).

## Phase 2 as built (decision 586)

Deviations from the plan:
- **The walk did not move.** Rounds skip it, the pre-inference compile runs it by name, and the final pass runs it typed. The plan forced a solve for every seeded program. Instead, the pre-inference walk raises `needInfer` only when it refuses through a join by name, so a seeded program whose walk passes keeps its old path. The plan's check "nothing reads `strMut` between positions" is moot. "`strMut = nil` in rounds leaves the DUMP unchanged" is verified on four strbuf files, Go included.
- **No new accessor.** `typedRecv` reuses decision 583's `settledRecv` and `ivarAskClasses`, plus a `placed` guard: a def is dropped by a type only when the compiler collected it under the owner the walk names.
- **Module-typed receivers** narrow in the walk, but code generation calls them through a dispatcher, which refuses a mutable String (code D). So they gain nothing yet.

The "to verify" list:
- A forced `needInfer` with no parameters typed from use works: decision 583's path, and `strbuf_test.rb` takes it.
- Lexical full names match `RubyName`, except a def in a `Class.new`/`Struct.new` block or an unresolved body. `placed` keeps those on the join by name.
- `g.self` for a module: module-typed receivers go through `ivarAskClasses`' includers.
- The captured-Array thread gap was not examined.
- `RUGAROO_NO_FILE_REUSE` gives the same Go on `strbuf_test.rb` and `strbuf_ivar_output.rb`: the callKey fallback answers.

Metric: the suite's class shrank (32,649 to 20,472 places, 8,119 to 4,019 refusals), but it is still one class, through about 1,300 untyped receivers, and it still stops at T-ivar (phase 3).
