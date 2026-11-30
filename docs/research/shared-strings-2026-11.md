# Shared (by-reference) Strings: cost and options (2026-11-30)

Research spike for spinel's P9: `bm_csv_build` and `bm_template_render` fail in every mode. In rugaroo a String is a Go value, so when two holders share one String, `<<` through one of them cannot reach the other. Branch `spinel/p9-shared-string-spike` off `0e446370`. The patches, rewrites, scripts and raw runs are in [`shared-strings-2026-11/`](shared-strings-2026-11/).

**Bottom line.** I checked three designs:
- **A: every String is a pointer**, as in MRI and as spinel now does. Measured +34% instructions on `benchmarks/strings.rb` and +30% on `benchmarks/format.rb`, both as models of what A would emit. It rewrites the prelude's whole String surface. Reject it.
- **B: a separate mutable `*StrBuf` type**, chosen by the type graph only for Strings appended to through an alias. Both benchmarks match MRI. Versus today's best rewrites, csv is +3-7% (noise at this load) and the template is −14%. Every program that compiles today emits the same Go, and functions do not grow.
  - **The catch:** spinel built this hybrid over 410 commits in 7 months (2026-03-19 to 2026-10-19), then dropped it for A. In B, a flow the analysis misses is a silently lost append, where today's code fails to compile.
- **C: extend decision 405's out-parameters to ivar and element slots.** It compiles them at today's rewrite speed. Each sharing shape is its own proof.

**Recommendation:** keep decision 58's limit for now, and amend 58 to name B, not "rejected", as the design to build when real code needs sharing. Today's demand is 2 of spinel's 74 programs and nothing in `examples/` or `vendored/`. `bm_template_render` also has an independent, non-aliasing blocker (§1). The user decides whether to relax it.

## 1. Today

**Representation.** `prelude/string.rb` is `# @go_type string`: a String is a Go `type String string`, an immutable 16-byte value, and `String?` is a `*String` box (`Ref`). Every binding holds its own copy of the header. Identity and frozenness are side tables keyed by data pointer and length (`rbStrID`, `rbStrFrozen`, `rbFrozenLits` in `prelude/go/runtime.go`).

**Where `<<` compiles** (user code; anything else is a compile error):
- **Decision 382.** On a local proven unaliased, `s << x` becomes `s = rbStrAppend(&rbBuf_s, s, x)` (`internal/compiler/expr_strappend.go`, `prelude/go/string.go`). The buffer belongs to that one local. It writes past the end only when `s` is exactly the buffer: decision 332's append-only invariant, so a String already taken over the buffer never changes.
- **Decision 405.** A method that appends to its String parameter takes `rbStrOut{s *String; b *[]byte}`. The caller passes `&local, &rbBuf_local`, and the callee binds a copy and writes it back through a defer (`internal/compiler/outparam.go`).
- **Decisions 395 and 455.** `setbyte`, `replace` and `clear` work under the same proofs.

**Why decisions 58 and 382 rule out the rest.**
- docs/history.md's "Frozen strings" note, which decision 58 cites: "no `upcase!`/`<<`. That's what lets `String` be a Go `string` value. `equal?` (identity) on a value type compares the backing pointer — a hack that only works because strings are immutable."
- Decision 382: "The reason for immutability is aliasing: if two names hold one String, MRI's mutation through one shows through the other, which a Go string value cannot do."
- Decision 58's #128 amendment makes an append through a block parameter (an Array element) a design limit, defers attributes (option C), and rejects a mutable String type: "spinel built and then deleted that hybrid, and handles everywhere cost +30-50% per fresh String". The repo has no source for the 30-50% (it arrived in f6fb49f6). §3 measures it.

**What spinel did** (its checkout at 14f3ade5d, 2026-11-22):
- It built a per-value mutable-String hybrid, `strbuf`: 410 commits mention `strbuf` or "mutable String" from 2026-03-19 to 2026-10-19, most of them flow-walk fixes (`strbuf_flow_unseen_arms`, `strbuf_value_handleish`, ...).
- 44119ab30 (2026-10-19, "Strings are shared by reference: the one mode") deleted the copying build. Every String slot now holds an `sp_String *` handle (CONTRIBUTING, docs/internals/architecture.md), and bytes or a copy are used "only where the analysis proves the difference cannot be observed".
- 221 more commits since. docs/limitations.md still lists routes that refuse an in-place change (a `Method` bound to `<<`, a lazy stage's block).
- So decision 58 is right that the hybrid was deleted, but the mode spinel kept is A, not value Strings. Its history is also the best estimate of what B's analysis costs to get right.

**What trips each benchmark.** The same error in the default mode, under `-nil-check runtime`, and under `-nil-check runtime -union-check runtime`:

| benchmark | first error | construct | minimal repro |
|---|---|---|---|
| bm_csv_build | `:29` "`r` is a block parameter, so the String it was given (an Array element, say) would not see the append" | `rows.each { \|r\| r << "\n" }`: an Array element appended in place (#128 option B, decision 58's design limit). Lines 5-18 (`add_field(line, ...)`) already compile under decision 405. | `rows = [+"a", +"b"]; rows.each { \|r\| r << "\n" }; p rows` |
| bm_template_render | `:13` "String#<< takes a String here, not untyped" | `buf << item[:title]`: `{ title: "item#{i}", price: i * 3 }` types as `Hash[Symbol, untyped]`. **Not aliasing.** | `x = { title: "item", price: 3 }; s = +""; s << x[:title]` |
| bm_template_render, line 13 patched (`.to_s`) | `:8` "Strings are immutable in rugaroo; ... a String local nothing else holds" | `@out << ...` in `Page#tag`, then `render_list(page.out, items)` and `pg.out << "<footer>"`: an ivar appended through its reader and passed to an out-parameter (#128 option C) | `class Page; attr_reader :out; def initialize = @out = +""; end; def fill(buf) = buf << "x"; pg = Page.new; pg.out << "a"; fill(pg.out); p pg.out` |

No String design makes `bm_template_render` pass by itself. Line 13 needs one of two things, and both relax a user-code compile error, so the user decides:
- `String#<<`/`concat` takes an untyped argument with a run-time String check (MRI's TypeError), gated like `--union-check=runtime`;
- or the mixed-value Hash literal types its values as `String | Integer`, and `<<` takes the union under that flag.

## 2. Designs

Every design covers the **append family** only: `<<`, `concat`, `append_as_bytes`. `s += x` is not in it, because on a shared String it rebinds the one name to a new object (MRI), so the other holders keep the old String. In B and C, `+=` on a shared slot compiles as `String#+`, as decision 382 already does when its proof fails.

The free snapshot below relies on decision 332's rule that bytes are written only past the end. `setbyte`, `replace`, `clear`, `insert`, `[]=` and `prepend` through an alias break that rule. They would need copy-on-write (copying the bytes before an in-place write) or must stay errors.

### A. Every String is a pointer (MRI's and spinel's model)

- **Codegen and prelude.** `String` becomes `*RString{b []byte; frozen bool}` (32 bytes) everywhere:
  - the 97 `%x{}` bodies in `prelude/string.rb` and most of the 1,303 `String` uses in `prelude/go`;
  - every String conversion codegen emits, and `Opt`/`Ref` (a `String?` becomes the nil pointer);
  - Array and Hash instantiations, dyn wrappers and type switches.

  Literals become per-evaluation objects, unless `frozen_string_literal` lets them be shared.
- **Hash keys.** MRI dups and freezes an unfrozen key. The Hash keeps the Go string snapshot as the key and boxes a frozen `RString` when `keys`/`each` hand it out.
- **`==`, `hash`, `eql?`** use the bytes. `equal?` and `object_id` become pointer identity, which is correct and replaces history.md's "hack". `frozen?` becomes a field load (today it is a map lookup).
- **Type graph.** Unchanged. **Gems.** Correct by construction: no more decision 330/405 "append on a copy" leniency, and no NotImplementedError from decision 58's amendment.
- **Cost.** One heap object for every String that escapes. A returned `*RString` stays on the stack only when its producer inlines, and most prelude producers do not. Getting the speed back needs spinel's "bytes where unobservable" analysis, an inference project of its own.

### B. Inferred `*StrBuf` for Strings appended through an alias

- **The type.** `type StrBuf struct{ b []byte; frozen bool }` with `app` (an inlinable frozen check, then `append`) and `str()` (`csvB.patch`).
  - `str()` is `unsafe.String` over `b[:len]`. Decision 332's invariant makes that snapshot free and permanent, so every read-only String method runs on it.
  - The FrozenError path must stay out of line, or `app` stops inlining and the template's gain disappears (measured: 2,554M versus 2,144M instructions).
- **Choosing which values become StrBuf.** In the type graph (decision 504), a String slot gains a new flavor, `String!`.
  - **Seeds.** The receivers of appends that decisions 382 and 405 refuse today: block parameters over elements, attributes and ivars, instance-method parameters.
  - **Propagation.** Backward to every allocation site that reaches a seed (`+""`, `String.new`, `dup`, interpolation), which then allocates `&StrBuf{}`. Forward to every slot those values reach (element type, ivar, parameter, return).
  - **Fail closed.** If a StrBuf would flow into untyped, a dyn call, a gem method that appends, or a slot the walk cannot follow, compile an error, as today. A plain String meeting a `String!` slot is copied into a new StrBuf. That is MRI-correct only because the taint reached every source the slot can hold. A missed source is the silent-loss risk.
- **Boundaries.** A StrBuf passed where a `String` is taken passes `.str()` (free). One passed into `any` boxes the `*StrBuf`, so the String arms of dyn type switches (`dynamic.go`), `rbToS`, inspect, `puts` and `p` gain a `*StrBuf` case. The measured variants do not include that code. Its size is one arm per String switch that a StrBuf can reach, pruned as usual.
- **Hash keys.** The key is `.str()`: MRI's dup+freeze at no cost, and later appends cannot reach it.
- **Frozen literals.** A `frozen_string_literal: true` literal never becomes a StrBuf source, so its append raises FrozenError as in MRI. `freeze` on a StrBuf sets the flag.
- **`==`/`hash`** use the bytes. `equal?` compares pointers.
- **Gems.** A gem parameter that only reads gets the snapshot. One that appends gets `String!` through the same flow, or keeps decision 405's copy path.
- **Cost by construction.** Only programs that fail today change. Every program that compiles now emits byte-identical Go, so `TestCompileCost` and `benchmarks/` stay as they are. In the variants: −7 functions on csv and −16 on the template, because the out-parameter defers go away. `Array[*StrBuf]` shares the pointer GC shape (Go's generics share code across all pointer types), so no new generic code is instantiated.
- **Reverses** decision 58's rejection of a mutable String type. Amending 58 is part of the decision.

### C. Slots by address: decision 405 for ivars and elements, no new type

- **Ivars.** `@out` gets a companion field `rbBuf_out []byte`. `page.out << x` becomes `page.out = rbStrAppend(&page.rbBuf_out, page.out, x)`, and `render_list(page.out, ...)` passes `rbStrOut{&page.out, &page.rbBuf_out}` (`trC.patch`).
  - Needs a whole-program proof that every read through the reader is read-only, an out-argument or an append receiver, and that no method returns or stores the String. `bm_template_render` meets it; #128's census found no other user.
- **Elements.** `rows.each { |r| r << x }` becomes `rows.s[i] = rbStrAppend(nil, rows.s[i], x)`. Needs decision 58's container proof (every element fresh, none handed out before the append) and a summary of which methods return a fresh String. With no per-element buffer, each append copies the element (`csvC.patch`).
- **Hash, `==`, frozen, type graph, gems.** Unchanged.
- **Weakness.** Each new sharing shape (Struct member, Hash value, element of an ivar's Array, one String in two objects) is a new proof. It fails at compile time, so it is safe, but the work is piecemeal.

### D. An opt-in flag

- **A behind `--strings=shared`** keeps two String worlds in the prelude, in codegen and in every test lane (compare decision 372's lanes). It charges the whole program A's cost to fix one site. No.
- **B behind a flag** makes no sense: B changes only programs that fail today.

If B is built, the open question is whether turning these errors into working programs counts as "loosening" (memory: discuss before relaxing user-code errors). A per-site warning is the cheaper answer.

## 3. Numbers

**Method.**
- I hand-edited the Go each design would emit into what rugaroo generates today for the closest program that compiles. `csv_map.rb.txt` uses decision 58's `rows.map! { |r| r + "\n" }`. `tr_rw.rb.txt` builds the page in a local passed to out-parameters, stores it in `@out`, and rebinds `@out` with `+` for the footer. The `.to_s` on line 13 is in every variant.
- Every variant prints MRI's exact output (md5 of spinel's `.expected`, or of `ruby` for `benchmarks/`).
- Apple M4, go1.27.4, Ruby 4.0.9. Built as `rugaroo build` does (`-trimpath -ldflags=-w -gcflags=-dwarf=false`). `GOMAXPROCS=1`, 11 interleaved runs, medians.
- Instructions retired and peak memory come from `/usr/bin/time -l`; mallocs and bytes allocated from `runtime.MemStats` at exit (`meas.go.txt`).
- **Noise.** Load averages were 60-80 on a shared machine (`run5.tsv`; `run2.tsv` is an earlier pass at load 22-31, where B had no frozen flag). Wall time is noise. Instruction medians of the same binary move by up to ±7% between passes (csvB: 2,728M, then 2,783M). Only deltas past about 10% mean anything.

| program | variant | instr (M) | vs today | peak MB | mallocs | alloc MB | `T` symbols |
|---|---|---:|---:|---:|---:|---:|---:|
| bm_csv_build | today: `map!` rewrite (`csv0`) | 2,608 | | 65.0 | 6.00M | 137.8 | 2,587 |
| | B: `*StrBuf` rows (`csvB`) | 2,783 | +7% (run2: +3%), noise | 76.2 (+17%) | 6.40M | 136.0 | 2,580 |
| | C: element slot, copy per append (`csvC`) | 2,632 | +1%, noise | 81.4 | 6.00M | 155.7 | 2,585 |
| | MRI 4.0.9 (1 run) | 17,499 | | | | | |
| bm_template_render | today: local + out-param rewrite (`tr0`) | 2,533 | | 36.3 | 961k | 207.1 | 3,357 |
| | B: `*StrBuf` ivar (`trB`) | 2,183 | **−14%** (run2: −14%) | 36.3 | 1.02M | 209.8 | 3,341 |
| | C: ivar + companion buffer (`trC`) | 2,561 | +1%, noise | 36.8 | 901k | 208.6 | 3,356 |
| | today without the out-param defer (`trD`, run3) | 2,576 vs 2,550 | ≈0 | 36.4 | 961k | 207.1 | |
| | MRI 4.0.9 (1 run) | 14,774 | | | | | |
| benchmarks/strings.rb | today (`str0`) | 112 | | 13.8 | 100k | 11.6 | 2,864 |
| | A model (`strA`) | 149 | **+33%** | 19.3 (+40%) | 300k | 16.1 | 2,871 |
| benchmarks/format.rb | today (`fmt0`) | 1,230 | | 36.3 | 2.08M | 78.1 | 3,572 |
| | A model (`fmtA`) | 1,597 | **+30%** | 35.1 | 4.08M | 136.4 (+75%) | 3,574 |

**Reading.**
- **B.** The template's −14% held across two passes and with the frozen check. On csv B is within noise, but its peak is +17%: 400k StrBuf headers, and `append`'s growth leaves more slack than `rbStrAppend`'s 2x sizing.
  - Why the template is faster is **inferred, not proven**. It is not the out-parameter defer (`trD` ≈ `tr0`), and both append paths inline. What is left is `rbStrAppend`'s per-append identity check and its two stores through pointers, against a bare `append` (~20M appends, ~17 instructions each). A cheaper `rbStrAppend` fast path might recover part of this for today's code, a separate lever.
- **C** runs at the cost of today's rewrites. It buys the compile, not speed.
- **A** is modeled by boxing (`box`, `//go:noinline`, one 32-byte object) every String a user-level call returns, then reading it back.
  - `strings.rb`: the 100k parts, the 100k split words, `joined`.
  - `format.rb`: 2.0M boxes. Interpolations, `format`, `to_s(2)`/`rjust`/`ljust`/`center`/concat, `upcase`/`capitalize`/`reverse`, both `lines`, `%`, `join` and `to_s` all return fresh Strings.
  - It leaves out the temporaries a real A would box inside the prelude, and the dyn and Hash-key reboxing. It would have to include the "bytes where unobservable" analysis to come in under these numbers. That makes it close to a lower bound for an A without that analysis.
  - Decision 58's "+30-50%" holds: +33% and +30% measured.
- **`json.rb`** was not modeled: 1 of the 3 `benchmarks/` programs is unmeasured. Count estimate: 550k parsed Strings (5,000 records × 11 × 10 rounds), of which 400k are Hash keys that can stay snapshots. That gives 150k-550k boxes at ~185 instructions each, +2-6% of 1,584M.
- **Compile cost.** B and C change the function count only by the deltas shown, and B adds no generic shape. A rewrites the prelude's String surface, which risks correctness across every String spec ruby/spec runs.

**Reproduce.**
1. `cp csv_map.rb.txt csv_map.rb` (or `tr_rw.rb.txt`, or `benchmarks/strings.rb`, `benchmarks/format.rb`).
2. `rugaroo build -work -o x csv_map.rb`, then copy the WORK directory to `dir` (its `main.go` is byte-identical to `rugaroo gen`).
3. `(cd dir && patch -p0 < csvB.patch)`.
4. `mk.sh dir $PWD/csvB`, which adds the MemStats hook and builds.
5. `bench.sh 11 ./csv0 ./csvB > run.tsv; python3 -I med.py run.tsv`.

Every patch was dry-run against freshly generated Go and reproduces the measured file byte for byte.

## 4. Recommendation

1. **Keep decision 58's limit now (0 effort).** Today's errors already name the rewrite (`map!`/StringIO). The demand is two synthetic spinel programs. Spinel's 7 months of `strbuf` fixes say B's analysis is where the cost and the bugs are.
2. **Amend decision 58** with these numbers, and name B, failing closed, as the design to build when real code needs sharing. Replace "rejected: spinel deleted that hybrid" with what spinel did: it deleted the hybrid in favor of A, which measures +30-33% here.
3. **If parity matters now, build B (L, 4-6 weeks).** About 2 weeks for the `String!` flavor, its taint and the fail-closed boundary in `typegraph.go`. About 1-2 weeks for codegen: allocation sites, `.str()` at boundaries, appends, dyn arms, `rbToS`/inspect. About 1-2 weeks for `testdata/test` sharing cases against the trace oracle (element, ivar, attribute into an out-parameter, Hash-key snapshot, `equal?`, frozen, `+=` on a shared slot) and errors for every refused flow. Expect follow-up bugs in the walk, as spinel had. B would replace decision 58's element limit and #128's option C with one rule.
4. **Do not build A or a flag.** **Do not build C on its own**: it buys only the template's compile, through one more proof.

**For the user to decide:**
- (a) Is MRI-exact sharing for these shapes worth B's 4-6 weeks plus its silent-loss risk, or does it stay a documented limit, with spinel at 72/74 (`--union-check=runtime`)?
- (b) Amend decision 58 as in step 2 (recommended: yes).
- (c) The independent line-13 blocker: relax `String#<<` for an untyped argument under a run-time check flag, type mixed-value Hash literals as unions, or leave it. Both relax a user-code error. Recommended: the union typing, because it keeps types static.

## 5. Follow-up: mixed-value Hash literals as unions (tried, rejected, 2026-11-30)

§1's line-13 blocker (`buf << item[:title]` with `item` a `Hash[Symbol, untyped]` literal) was attempted on branch `spinel/hash-literal-union` (b7ee51ef, 5902c3c0, 6342d570; not merged):
- **What it did.** A user Hash literal whose values are 2-4 plain classes got their union as its value type (`Hash[Symbol, Integer | String]`), and user `s << x` took `String | Integer | nil` as MRI does. The union Hash and `Hash[K, untyped]` are one Go type, so any escape to a wider view (an untyped parameter, `p h`, `assert_equal`, a sig, `**h`) or an untyped value stored into it had to make the whole program compile again without unions to stay sound.
- **Result.** Nothing newly failed in any mode (gen-compare over examples, testdata and spinel) and the full suite passed, but `bm_template_render` only moved from line 13 to line 8 (`@out <<` through an attribute, decision 58's limit), so spinel stays at 72/74. 15 corpus programs took the recompile and emitted base's Go at about 2x `gen` time (`string_test.rb` 3.6 s -> 6.9 s): one escape anywhere drops every union.
- **Why rejected.** A program-wide retry, an inference-cache version, escape bookkeeping and keyword-Hash/`[]=` exclusions, for no program that newly runs and a slower compile for some that do. What would help is per-key value types (`h[:title]` a String, `h[:price]` an Integer), a record type: a larger design, not started.
