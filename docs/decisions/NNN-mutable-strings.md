# Decision NNN

**Rule:** A String that user code appends to through an alias (`<<`, `concat`, `append_as_bytes`, `replace`, `clear`) where decisions 382 and 405 refuse the append is a `*StrBuf`, chosen by a whole-program alias analysis run only when the program would otherwise fail on that refusal: every place the String can be read or written becomes a `*StrBuf`, a plain String turns into one only where it is newly made, a `*StrBuf` becomes a plain String only where the reader cannot keep it, and any flow the analysis cannot follow is a compile error; each String that became mutable is a warning, and every program that compiles without it emits the same Go.

*Status: design, not built. The Rule states what is true once it is built. Spiked 2026-11-30 on branch `strings/strbuf-spike` (S1, most of S2 and S3): **viable with changes**. §9 has the findings; lines marked **Spike:** below say where the text above them did not hold. The prelude and gem boundary (S6) was spiked the same day on branch `strings/strbuf-s6`: **viable with changes**, §10. The rule that a gem takes a mutable String only as a snapshot was measured against treating gem methods as user methods, on branch `strings/strbuf-gemseam`: **keep it**, §11.*

**Mutable Strings shared by reference** (amends 58, 382, 405; 2026-11-30; spinel P9, #128). *See also decisions 150, 332, 395, 455, 504, 526, 542.* Design only: this file fixes the design before any code. The research is docs/research/shared-strings-2026-11.md (option B). `trB.patch` and `csvB.patch` there are the Go this design must emit, and they were measured at csv +3-7% (noise) and template −14% against today's rewrites.

Today a String is `type String string`. `<<` compiles on a local proven unaliased (382) and through an out parameter (405). Everything else is a compile error:
- an element through a block parameter (`rows.each { |r| r << "\n" }`);
- an ivar (`@out << x`) or an attribute (`pg.out << x`);
- an instance method's parameter;
- a local that something else holds (`t = s; s << "b"`).

The user's direction:
- the compiler picks the representation;
- Go is byte-identical wherever nothing appends through an alias;
- unknown flow fails closed;
- the feature is on by default, with no flag;
- each String that becomes mutable gets a warning.

## 1. The type

`prelude/go/strbuf.go`, a new file. The pruner drops it unless a program names `StrBuf`, as `unioncheck.go` (decision 542) is dropped.

```go
// StrBuf is a Ruby String appended to through an alias: shared by pointer, as MRI shares its String.
type StrBuf struct {
	b      []byte
	frozen bool
}
```

| method | body | notes |
|---|---|---|
| `str() String` | `String(unsafe.String(unsafe.SliceData(x.b), len(x.b)))` | Free. Bytes are only ever written past `len` (decision 332), so a snapshot never changes. `//nolint:gosec` with the reason. |
| `app(t String) *StrBuf` | `if x.frozen { strBufFrozen(x) }; x.b = append(x.b, t...); return x` | Returns x so a chain `buf.app(a).app(b)` is MRI's `buf << a << b`. It **must inline**: research measured 2,554M against 2,144M instructions when it did not. |
| `appInt(i Integer) *StrBuf` | MRI's codepoint append (`s << 65`), with RangeError | Out of line. |
| `appBytes(a any) *StrBuf` | `append_as_bytes` through `rbBytesArg` | Out of line. |
| `replace(t String) *StrBuf` | frozen check, then `x.b = t[:len:len]` as a zero-copy slice of t's bytes | Never writes into the old array (§1.1). |
| `clear() *StrBuf` | frozen check, then `x.b = nil` | Never truncates in place (§1.1). |
| `freeze() *StrBuf` | sets `frozen` | |

- `strBufFrozen(x *StrBuf)` is `//go:noinline` and calls `rbFrozenErr(x.str())`. It is the out-of-line FrozenError path that lets `app` inline. Before writing any helper on the hot path, check with `go build -gcflags=-m` that `app` and `str` inline.
- Constructors:
  - `rbStrBuf(s String) *StrBuf` copies s, for a new String: a literal, `+""`, `String.new`, `dup`.
  - `rbStrBufOwn(b []byte) *StrBuf` takes over a buffer codegen has just built (an interpolation's `[]byte`, as `t6_` in trB) and copies nothing.
  - `rbStrBufView(s String) *StrBuf` is `&StrBuf{b: unsafe.Slice(...)[:len:len]}`. It is used only into a place no append reaches (§2.4). Its cap is its len, so a later `append` reallocates and never writes over s's bytes. It is memory-safe even if the analysis is wrong.
- A frozen literal (`frozen_string_literal: true`) that reaches a `*StrBuf` place is one package variable per site: `var rbLitBuf_N = &StrBuf{b: ..., frozen: true}`. As in MRI, every run of that line gives the same object, and appending to it raises FrozenError.
- `bytesize`/`size` of an ASCII-only buffer may read `len(x.b)` directly, as trB does. Everything else goes through `str()`.

### 1.1 Do `replace` and `clear` fit the snapshot rule?

Yes, in this form. Decision 332's invariant is that no byte below the length of any String already handed out is ever written:
- `clear` as `x.b = x.b[:0]` would let the next append overwrite bytes that live snapshots cover.
- `x.b = nil` keeps the old array for those snapshots, and the next append starts a new one.
- `replace(t)` installs t's bytes with cap = len, so the next append copies first.

Both are in v1. `setbyte`, `[]=`, `insert`, `prepend` and the bang methods write below the length. They stay compile errors on a `*StrBuf` (decisions 136 and 395 as today). Making them work needs copy-on-write, which is out of scope.

## 2. Which Strings become `*StrBuf`

### 2.1 Trigger: only a program that fails today

The analysis runs only when a compile ends in an **append refusal**. That is one of:
- a `proofErrorf` error (`expr_strappend.go`, decisions 382, 395, 405);
- `whyUndefined`'s "Strings are immutable" for an append-family name (`expr_call.go`);
- 405's "takes a local String variable".

These are hard errors: `proofErrorf` already marks them, so no retry turns them into a compile with a warning. Gem code never produces them. Its appends are the lenient rebinding of decisions 330/405 and its NotImplementedError arm, which are not changed here.

On such a failure the compiler:
1. collects the seeds;
2. runs the analysis (§2.3);
3. compiles once more with the result, which is a set of places, a set of allocation sites and the boundary cuts.

**Spike: the trigger as written misses most element appends.** `whyUndefined`'s "Strings are immutable" is a plain error today, not a `proofErrorf`, so the untyped-locals retry (`searchLocals`) hides it: `rows = [+"a"]; rows[0] << "x"`, `x = rows[0]; x << "1"` and `rows.map { |r| r }[0] << "1"` all **compile on main** and raise NoMethodError when the line runs. They never fail, so they never trigger. The spike marks that refusal as a proof error when the receiver is an element read or a nil-able local: 11 of the 176 attack programs then went from "compiles, raises NoMethodError" to equal to MRI, and 2 to a compile error. That changes the Go of programs that compile today, so the invariant below needs the words "without a refused append hidden by the untyped retry" (§9.4 has the measured count). A refusal that main reports as `undefined local x` (`u = +"q"; v = u; u.replace(s)`) and a dynamic `<<` inside a method whose parameter is untyped are still out of the trigger's reach.

A program that compiles today never reaches step 1, so its Go is byte-identical **by construction**. Its compile cost is also unchanged: TestCompileCost and gen-compare are the measurement (§6). The ponytail is the extra compile for programs that use the feature. If that shows up on a large program, the upgrade is a syntactic pre-scan for append receivers that are not locals.

**Seed collection.** The retry compiles with `f.strSeeds` set. In that mode a refusal records its receiver's place and emits a placeholder, where it would otherwise panic. The compile runs to the end, so one pass finds every refused site, including ones inside probes (§2.2 lists them per receiver kind).

**Spike: one pass does not find every site.** A local refusal can record and go on, but an element refusal (`whyUndefined`) has no value to put in its place and ends the pass, and so does any plain error the placeholder causes later. The spike's loop (compile, add the seed, compile again recording what it can) took **12 compiles** for one file with 101 independent cases (2.04 s against 0.34 s for a single compile of a program that size) and 2 for `bm_csv_build`. Decision 382's proof is syntactic, so the fix is the pre-scan this section called an upgrade: before any code is generated, run `appendProof` for every append-family call on a local and take every non-local receiver as it is. That gives all seeds with no collecting compile, 2 compiles in total, and makes the pre-scan part of S1.

### 2.2 Verdict for each receiver kind (v1)

A **place** is a graph slot key (decision 504): `l:` local (and every parameter, which the graph flows into its local slot), `iv:` ivar (one per class hierarchy, decision 511), `r:` return, `y:` yield position, or a container's **element path** `K/e` (Array element, Hash value) for a place K holding the container.

| refused receiver today | v1 |
|---|---|
| local, 382 "stored or passed before its last append", "assigned a String that something else may hold" with a followable source, "the value of `s <<` is stored", "freeze may keep" | seed |
| local, "appended to inside a block that may run after its call returns" (lambda, proc, `define_method`) | seed. A Go closure captures the variable, so the pointer is shared and MRI's semantics hold. |
| local captured by `Thread.new`/`Ractor.new`/`Fiber.new`... (382's `runsLater` thread names) | still an error (§4 T). Concurrent `append` on one slice loses bytes. |
| block parameter over an element (`each`, `each_with_index`, `each_with_object`'s memo, ...) | seed: the place is the element path of the receiver |
| ivar `@x <<` in any method, attribute `obj.x <<` through an `attr_reader`/`attr_accessor` | seed: the ivar's place (the reader's return is an edge from it) |
| parameter of an instance method, a block, or a class method with a non-local argument (`V.into(+"a")`); 405's "stored or passed" in the callee | seed: the parameter's local place |
| element read as a receiver (`rows[0] << x`, `rows.last << x`, `h[:k] << x`) | seed: the element path |
| call result as a receiver (`make.out << x` where `make` is a user method) | seed: the callee's return place |
| constant (`BUF << x`), global (`$out << x`), class variable | still an error in v1 (§4 O). Constants and globals are read from code the analysis does not walk as flow (`const_get`, other files' `$x`). |
| `String?` receiver (`@out << x` with `@out` nilable) | seed: the place becomes `String!?` (§2.6) |
| union or untyped receiver | unchanged (decisions 150, 542, dyn) |
| Struct member, `instance_variable_get`, `send(:<<)`, `method(:<<)` | still an error (§4 O) |

### 2.3 The analysis: one flavor per alias class

`String!` is an inference-only flavor of String: RBS cannot spell it, `rbs validate` never sees it, and `#: String` annotations stay valid. It is **not** a new member of the graph's lattice. The graph only grows slots forward (`flow`), while this needs backward reach, and keeping it out guarantees no other slot's type moves. It is a separate pass, `internal/compiler/strflow.go`, over the settled graph:

1. **Record.** Re-solve the graph with `tgRecord` on, as `RUGAROO_CODEGEN_CHECK` does: each node's value type and each call's resolved callee.
2. **Edges.** Walk every method body (user, prelude Ruby bodies, gem bodies) once. For every String-typed value moved into a place, add the edge `origin(value) -> place`. A move is an assignment, an argument into a parameter, a value into a return, `yield` into a block parameter, a store into a container, or a self-returning call.

   A value in a dropped position is not moved anywhere and adds no edge: a statement's value, or the value of a block whose iterator ignores it (382's list: `each`, `each_with_index`, `times`, ...). csv:17 and template:19 are this case: `add_field`/`render_item` return the buffer into an `each_with_index` block.

   `origin(e)` is one of:
   - a place: a local, parameter or ivar read; an attribute reader, which is its ivar's place; a user method's return place; an element read, which is the container's `K/e`;
   - a fresh site (§2.5);
   - the union of the arms of `if`/`case`/`||`/`&&`;
   - opaque.

   An element path follows the container, not the String. When a container moves from place A to place B, `A/e` and `B/e` are **unified** with union-find, because both names hold one Array. Nesting is followed to depth 2 (`K/e/e`). Deeper is opaque.
3. **Close.**
   - Start with S = the seeds.
   - **Back** = every place that can reach S along edges (backward closure).
   - **M** = every place reachable from Back (forward closure). M is every place that holds a `*StrBuf`.
   - Add to S every append receiver in M, including 382 locals and 405 parameters that M now reaches, and repeat until nothing changes.

   At the end, every place in M that receives an append is in Back.
4. **Check the cuts** (§2.4) and the opaque flows (§4). Any violation is the compile error of §4. The first one in source order is reported.

Codegen then reads `c.strMut` (the places in M), `c.strFresh` (the allocation sites to build as `*StrBuf`), `c.strView` (wrap edges) and `c.strSnap` (snapshot cuts).

**Methods the runtime calls with a fixed Go signature.** A user method that overrides a prelude-rooted method is called by the runtime through a Go interface: `to_s` via `rbToS`'s `I_ToS` (`ToS() String`), and likewise `inspect`, `message`, `to_str`, `hash`, `<=>`, `==` and `each`. Its return or parameter place cannot be `*StrBuf`. If M reaches one (`def to_s = @out`), that is error P (§4). A snapshot there would be silent loss: `t = obj.to_s; obj.add("x"); t`.

**Override families and dynamic reach.**
- One Go signature per method. A parameter or return place in M makes the same position of every override and super method in its family M too (one place per family).
- A method with an M parameter whose name is called dynamically anywhere is an error: a dynamic call with a plain String would bind a view, and the callee's appends would never reach the caller. Dynamic calls are an untyped receiver, `send`/`public_send` with a computed name, or `method(:name)`. The graph's `d:` slots and `callWhy` already know these calls.

### 2.4 The two cuts: where a flavor may change

Every edge joins two places of one flavor. Only two kinds of edge may change it.

- **Wrap: String into `String!`.** Allowed in two cases:
  - **(W1)** at a fresh site (§2.5), which allocates a `*StrBuf`;
  - **(W2)** into a place from which no append receiver is reachable, that is a place in M but not in Back. The place gets `rbStrBufView(s)`. Nothing appends through it, so the original's other holders lose nothing.

  Anything else that brings a plain String into Back is a missed source: a compile error, never a copy.

  **Spike: W2 is wrong as written; drop it from v1.** A view is a second object over the same bytes, so everything but the bytes differs from MRI. All three are silent, and all three compile in the spike:
  - `def same(x, y) = x.equal?(y)`, called with a mutable String elsewhere and here as `same(a, a)` with `a` plain: MRI true, two views false.
  - `def fr(x) = x.freeze` on a view freezes the view; `a.frozen?` stays false.
  - `def oid(x) = x.object_id`: `oid(a) == oid(a)` is false.

  `freeze`, `equal?` and `object_id` are not appends, so "no append receiver is reachable" does not cover them. v1 should have one class, not Back and M: every origin of every place in M is a fresh site (W1) or the error O, and `coerce(String -> TStrBuf)` is never legal. The cost is an error where an opaque String (`ARGV[0]`, `gets`) reaches a parameter that a mutable String also reaches; the message's `.dup` fixes it. Views can come back later with identity and freeze delegated to the source String.
- **Snapshot: `String!` into String.** `x.str()`, allowed only where the reader can neither keep, return nor append to the value, nor run an append to the same buffer while it holds the snapshot:
  - **(S1)** the String arguments of prelude methods in the non-keeping set (§3.2);
  - **(S2)** the receiver of a read-only String method (not in the self-return table, §3.3);
  - **(S3)** an interpolation part;
  - **(S4)** a Hash key (MRI dups and freezes it);
  - **(S5)** an operand of `==`, `<=>`, `eql?`, `hash`, `=~`, `match?`, `start_with?`, `include?`;
  - **(S6)** `puts`/`print`/`p`/`pp`/`warn`/`format`/`printf` arguments (`p`'s value: §3.3), and the untyped parameters of Ruby-bodied prelude methods that the walk proves non-keeping (§3.2), such as minitest's `assert_equal`, `assert_includes` and `__mt_trace`. The snapshot is boxed there. Never `assert_same`: two snapshots of two empty buffers share a nil data pointer and length 0, so identity through them is wrong. Tests compare identity with `assert buf.equal?(x)`, which compiles to a pointer compare;
  - **(S7)** `_Ivars` and `inspect` reflection (as trB).

  Any other edge from M to a non-M String place is a compile error.

  **Spike: an S cut is a late read, and the text above does not say when the snapshot is taken.** MRI passes the object and reads its bytes when the reader runs, after every operand is evaluated. Taking `x.str()` where the operand is evaluated loses an append made by a later operand. All of these printed something other than MRI before the spike fixed them:
  - `puts t, s << "x"` and `format("%s %s", t, s << "y")` (an earlier argument, a later one appends);
  - `t.include?(s << "b")`, `t == (s << "c")`, `t + (s << "d")` (the receiver, an argument appends);
  - `"#{t}#{s << "y"}#{t}"` (MRI's first part shows the append: decision 489 pins earlier parts by value, which is the wrong way round here).

  The rule: at an S cut the operand is held as its pointer, every other operand of the same call or interpolation is evaluated in order, and only then is the snapshot taken. Go evaluates `f(a.str(), g())` left to right, so every operand that runs a call goes to a temporary first, the ones before the mutable String too: the spike's first version pinned only the later ones, and `puts note(a, "1"), b, note(a, "2")` ran the second `note` first.

  One form is still wrong in the spike: a Hash literal's key. `{ t => (s << "x").size }.keys` is `["ax"]` in MRI, which copies the key when the pair is stored, after its value ran. The spike snapshots the key where it is evaluated and prints `["a"]`. Decision 98's pinning of earlier pairs stands in the way as decision 489's did for interpolation.

  At an S-cut, a `String!?` (a nil-able `*StrBuf`) is nil or `x.str()`: `rbStrBufOpt(x) *String` where the reader takes `String?`, and a boxed nil or a boxed snapshot where it takes untyped. `print rows[12345]` in bm_csv_build is this case.

These are compile-time assertions at codegen's one conversion point, `f.coerce`. `TStrBuf` is a new sealed `Type` (decision 119): `TStrBuf{}`, Ruby class String, Go type `*StrBuf`, `goType` `*StrBuf`. So `coerce(TStrBuf -> String)` exists only for a site tagged S1-S7, and `coerce(String -> TStrBuf)` only for W1/W2. Every other path fails to coerce, an internal error naming decision NNN. Because the type is new, no existing `typeEq(x.typ, f.cls("String"))` path takes a `*StrBuf` by accident, and a missed case is an error, never a silent copy.

### 2.5 Allocation sites (W1)

A fresh site in Back or M is built as a `*StrBuf`. These are 382's `fresh` list:
- a String literal: `rbStrBuf` (copy), as MRI copies a literal per evaluation;
- `+"lit"` and `+""`: `&StrBuf{}` for the empty one;
- `String.new` (with or without `capacity:`), `String.new(s)`;
- an interpolation: `rbStrBufOwn` over the `[]byte` codegen already builds;
- `format`/`sprintf`, and calls that always return a new String: `dup`, `+`, `*`, `%`, `join`, `gsub`, `upcase`, `center`, ... (382's list): `rbStrBuf(result)`. For a String result that is already a fresh Go string, `rbStrBufView` is enough, since nothing else holds it.
- `s += x` on an M place: `s = rbStrBuf(s.str() + x)`. That is a new object, and MRI's `+=` rebinds, so aliases keep the old one (research §2).

A frozen literal under `frozen_string_literal: true` is a fresh site with `frozen: true`, one per site (§1).

`+s` where s is not fresh is **not** a fresh site:
- if s is in M, it is s itself when unfrozen and `rbStrBuf(s.str())` when frozen;
- if s is a plain String, it is opaque into Back (382 already refuses `+y`).

### 2.6 Forward types: elements, ivars, parameters, returns, nil, unions, generics

Codegen mostly types forward on its own once the sources are `TStrBuf`. Locals are typed by assignment, returns by `probe`, and open containers by their stores. The analysis sets only what codegen does not infer:

- **Parameters.** Every parameter place in M is `TStrBuf`. **Spike:** the same holds for a parameter whose *element path* is in M (`def decorate(rows) = rows.each { |r| r << ";" }`): its `Array[String]`, inferred or annotated, becomes `Array[String!]`. Without it the retry ends in the same refusal. Annotated locals (`rows = [] #: Array[String]`), globals, annotated returns and `yield` positions (`BlockSig`) need the same rewrite and do not have it in the spike: they fail closed. The types must be applied where the graph cannot read them (the spike does it in `link` on non-round compiles only): a round that saw `TStrBuf` in `Param.Type` left the method's other parameters untyped. For one typed from use, `fillFromGraph`'s `inf.types[k]` is replaced after the solve. For an annotated `#: (String)` one, the method's resolved `Param.Type` is replaced: the annotation still says String, and the flavor is the compiler's choice. An M parameter of a 405 out-parameter method stops being `rbStrOut`: the callee takes `*StrBuf`, with no prologue copy and no deferred write-back (csvB's `rb_AddField`).
- **Wrap views (W2).** A view is a new object. It carries the source's frozen state, `frozen: rbStrFrozen(s, false)`, so `frozen?` and FrozenError answer as for the source.
- **Ivars.** `discoverIvars` declares an M ivar's field `*StrBuf`, and `attr_reader`/`attr_writer` pass the pointer (trB's `Page_Out`).
- **Block parameters.** A block parameter over `Array[String!]` is `*StrBuf` through the generic instantiation `Array_Each[*StrBuf]`. One fed by a user `yield` takes the type of its `y:` place.
- **Elements.** `Array[String!]` is `*Array[*StrBuf]` and a Hash's values `*Hash[K, *StrBuf]`. Keys are always snapshots (S4), so `Hash[String!, V]` never exists. Go compiles one GC-shape instantiation for all pointer type arguments, so no new generic code is instantiated (research: −7 and −16 functions). A generic signature's `E?` with `E = String!` follows decision 360's leaf rule, with `*StrBuf` counted as a leaf: Go's `**StrBuf` result is opened with `rbFlat`, and an argument is boxed with `rbBoxPtr`. csvB's `(*Array_Op_idx[*StrBuf](...)).str()` derefs that box directly. With `rbFlat` the result is the nil-able `*StrBuf` of §2.6's nil rule, and the S-cut handles the nil. Tuples (`[buf, 1]`) and user generic classes holding an M place are errors in v1 (§4 O). **Spike:** "`Hash[String!, V]` never exists" is not self-enforcing. `h = {}; h[buf] = 1` typed the open literal `Hash[String!, Integer]` from its store evidence (`noteElems`), which would hash by pointer; so would a Set, a Range, and any method's own type parameter (`Kernel#Array`, `[a, b].max`). The spike's guard is one check where a class type is rendered (`goType`): a type argument holding `String!` must be Array's E or Hash's V, else a compile error. S4 then needs the snapshot at every place a key is taken: K-typed arguments, Hash literals, and the open-literal evidence. The leaf rule for `E?` was not built: the leaf paths (`nilObj`, `boxedLeafOpt`, `optAny`, `leafOptType`) take a `*Class`, and the spike used the ordinary `**StrBuf` box that `csvB.patch` shows.
- **nil.** `String!?` is `*StrBuf` with nil as nil, like a leaf class's `C?` (decisions 359-360). There is no `Ref` box, and `&.` and nil checks compare the pointer. Under `--nil-check=runtime`, an append to a nil `*StrBuf` raises MRI's NoMethodError for nil.
- **Unions.** In v1 a place in M may only be String or `String?`. A union holding `String!` with any other non-nil member is an error (§4 U). If plain String and `String!` meet in one place, the place is `String!` (W1/W2 decide whether that is legal). They never coexist as two union members of one Ruby class.
- **382 and 405 outside M are unchanged.** A local or out parameter that M does not reach keeps `rbStrAppend`, `rbBuf_` and `rbStrOut` exactly as today. Inside M, M wins: its `rbBuf_` is not declared and its appends are `.app`. One method's parameters have one flavor (§2.3), so no call passes `rbStrOut` to a `*StrBuf` parameter or the reverse.

## 3. Boundaries

### 3.1 Inside the program

| where a `*StrBuf` goes | code |
|---|---|
| a user place | it is itself in M, so the pointer passes |
| `puts`/`p`/`print`/interpolation/`format` (S3, S6) | `x.str()` |
| a String method call on it (S2) | `String.M(x.str(), ...)`; the result is a new String in MRI too |
| `==`, `eql?`, `hash`, `<=>` (S5) | on `x.str()`; with another M value, `y.str()` |
| `equal?` | both in M: `x == y` (pointer). One in M and one not: `false`, since a plain String is never the same object as a `*StrBuf`. Never on a snapshot, whose identity side table (`rbStrID`) means something else. |
| `object_id` | from the pointer, as other objects. Never from a snapshot. |
| `frozen?` / `freeze` | the flag. Never `rbStrFrozen` on a snapshot, whose (pointer, length) key would answer for a different String. |
| Hash key (S4) | `x.str()` when not frozen: MRI's dup+freeze, and later appends cannot reach the key. When frozen, MRI keeps the object itself and rugaroo keeps a snapshot: `h.keys[0].equal?(buf)` differs, accepted. |
| `dup` / `clone` | in M: `rbStrBuf(x.str())`, keeping `frozen` for `clone`. Not in M: today's `String#dup` on the snapshot, which copies when the result would share the receiver's pointer and length (`rbNewStr`). So `equal?` and `freeze` never see two Strings with one identity. |
| `-x` (dedup) | a frozen plain String copy, never appended |
| a container method on `Array[String!]`/`Hash[_, String!]` | only the methods in the container table (§3.4). Any other is an error. |
| `untyped`, `any`, a dynamic call's argument, a dyn wrapper's parameter | **error** (§4 D), the user's rule. `*StrBuf` is never boxed into a Ruby-level `any`. |

**Spike: a raw `*StrBuf` in an `any` prints `#<String>`, silently.** `names = [+"a"]; rows = []; rows << names[0]; rows.each { |r| r << "!" }; puts rows.join(",")` printed `#<String>` because the element type was `String!?`, whose box `rbUnbox` opened to the bare pointer (fixed: a box of a `*StrBuf` opens recursively). The runtime's `any` readers (`rbToS`, `rbInspect`, `rbEq`, `rbHash`) have no arm for it and none fails loudly. Give `*StrBuf` the runtime's own interfaces (`ToS`, `Inspect`) so that a pointer that does reach `any` reads its current bytes, which is what MRI does with the object. **Spike (S6, §10.5): the interfaces add nothing, and a leak is not a read.** With the pointer let into `any` on purpose, 14 of 33 reads equal MRI, with or without `ToS` and `Inspect` on `*StrBuf` (`rbUnbox`'s arm already opens it for `rbToS`, `rbInspect`, `rbEq`), and 9 are silently wrong (`"abc" == x`, an untyped Hash key, `case x when String`, `is_a?`, `eql?`, `hash`, `uniq`, `respond_to?`, `equal?`): they are type switches with a `case String:` arm, which no interface on `*StrBuf` reaches. Error D is the defense; there is no second line.

**`rbUnbox` gets a `*StrBuf` arm only inside container helpers.** The generic helpers in the container table (`join`, `inspect`, `include?`, `==`, `hash`, `sort`, `uniq`) box `E` into `any` internally and switch on `String`. The compiler-emitted `rbUnbox` (`emit_generics.go` `emitBoxes`) gains `case *StrBuf: return v.str()`, but **only when `c.strMut` is non-empty**, so every other program's `rbUnbox` stays byte-identical. A helper that switches on `any(e)` without `rbUnbox` would miss the arm. It is therefore listed in the container table only after its own test against MRI on `Array[*StrBuf]`.

### 3.2 Prelude methods: who may take a snapshot (S1)

A prelude `%x{}` method with a `String` parameter receives `x.str()`. That is MRI-correct only if the method neither keeps the String past the call nor hands it back.
- **Keepers.** `StringIO.new(s)` (MRI's StringIO writes into s), `Exception#initialize`'s message, `Thread#name=`, `instance_variable_set`, `define_method`, `Struct` members, and `ObjectSpace`. An M value passed to one is an error.
- **Making the list complete mechanically.** A test (`TestStrBufKeepers`) builds the prelude against its stubs (decision 154's path, `go vet -tags rugaroo_prelude ./prelude/go`) with `-gcflags=-m`. Every `String` or `any` parameter reported as `leaking param: x` to the heap (not "to result") must be in `strKeepers` (error) or `strCopiers` (it copies, with a reason). Escape analysis over-reports, so the list errs toward errors: fail closed.
- **Ruby-bodied prelude and gem methods** are walked by the analysis like user code. An M value may enter one only as a parameter it only reads: it is not stored, returned, appended to, or passed on except to another such parameter. That parameter takes a snapshot. A method whose parameter would join M is an error: a prelude ivar or field cannot change its Go type, and a gem's lenient append on a copy (decisions 330, 405) would lose the append silently. **This departs from research §2 B ("or keeps decision 405's copy path")**: that path appends on a copy for any non-local argument, which for a shared String is exactly a lost append. Fail closed instead. **Spike (§11): measured with this rule lifted for kramdown and liquid; it stands.** No program gained, one was lost, and 15 of 26 errors moved into the gem.

**Spike (S6, §10.2): `TestStrBufKeepers` does not work; drop it.** Go's escape analysis answers "may the bytes outlive the call", and the question is "does MRI keep the object". The two differ both ways. `StringIO.new(s)`, the first keeper this section names, is reported as not leaking, because the Go body copies the bytes; `String#size`, `upcase` and `to_i` are reported as leaking to the heap. Of 1,637 String parameters of prelude methods, 1,248 (76%) are flagged. The path named above cannot work at all: the stubs have `panic(0)` bodies, and `%x{}` bodies are not in `prelude/go`. Keepers come from MRI instead (§3.3's generator, extended to arguments), and a Go-bodied method outside the allow list stays refused. `Thread#name=` is not a keeper: MRI stores a frozen copy.

**Spike (S6, §10.1): the walk is built, and it answers for rugaroo's body, not for MRI.** That is the right question for a gem (MRI runs the same Ruby) and the wrong one for the prelude, whose Ruby is rugaroo's own: `String#chomp` in the prelude returns `self` when `$/` is nil and MRI returns a new String, so the walk calls it a keeper; a prelude method that copies where MRI keeps would be called a reader. For the prelude the walk may only *refuse*; what may take a snapshot there is MRI's table plus the allow list. "A parameter it only reads" also needs more words than the paragraph above has. Each of these compiled and lost an append, or would have, until it was closed:
- a rest parameter (`*xs`) is an Array of the arguments, so `xs[0]`, `xs.each { |x| ... }` hand out the argument itself (`Hash.[]` stored it);
- the rule reads the parameter as a String. A *container* of mutable Strings passed to the same parameter (`assert_equal(rows, ...)`) is not covered by it: `p.each { |x| keep(x) }` is a read of a String and a keep of an element;
- **overrides**: `def via(s) = width(s)` is a reader only if every `width` that can run there is. A subclass's `width` that stores its argument printed stale text. The answer for a call on self is the worst over the callee and every override of it;
- `p(s)` and `pp(s)` are the argument itself when their value is used;
- a block: `map { s.size }` is a read only if `map` runs the block before it returns. On self or an untyped receiver it may be a method that stores the block (`Rack::Builder#map` does). The walk trusts a block only on the parameter itself or a literal;
- a computed receiver: `(t || s) << x` appends to the parameter.

### 3.3 Methods that return their receiver or argument

MRI returns the object itself from:
- `to_s`, `to_str`, `itself`, `freeze`, `+@` (unfrozen), `-@` (frozen, not interned), `force_encoding`, `then`/`yield_self`'s block argument, `tap`;
- the append family (`<<`, `concat`, `append_as_bytes`, `replace`, `clear`);
- `Kernel#p(x)` with one argument;
- `String(x)` and `String.try_convert(x)` of a String.

On an M value, each is the edge `receiver -> result`, so the result is the `*StrBuf`. A snapshot here is silent loss: `t = buf.to_s; buf << "x"; puts t`.
- **Ruby-bodied ones** (`force_encoding` returns `self`) are found by the walk.
- **`%x{}` ones** come from `strSelfReturns`, which `scripts/gen-strbuf-selfreturns` generates. It runs MRI over every public instance method of String, Kernel and Object with sample arguments and records which return the receiver or an argument (`equal?`). It is committed, and a test fails when it is stale (pattern: `scripts/gen-encoding-fixes`).

**Spike: a reader can hand back its argument, too.** `"a,b".partition(sep)[1]` is `sep` itself in MRI (and `rpartition`'s). The spike's S1 rule passed `sep.str()`, so `sep << "!"` did not show through `parts[1]`: a lost append, in a method on a plain receiver that no receiver table looks at. A hand list closes these two. §3.2's keeper test skips a parameter that leaks "to result", so the generated table is the only defence here: it must record returned *arguments* for every prelude method a snapshot may enter, and its sample arguments must make the method return them (a separator that occurs in the receiver).

A method that is neither in the table nor walked yields a plain String: a new object, as MRI's are. Sample arguments may miss a case that only returns self for some inputs (`+@` when unfrozen). The check mode (§5) is the second line.

**Spike (S6, §10.3): built, and it found what the hand list missed.** `scripts/gen-strbuf-selfreturns` probes 582 public methods of String, Symbol, Integer, Float, Regexp and MatchData under MRI 4.0.9 (about 4 s of CPU) and writes `internal/compiler/strbuf_selfreturns.go`; `TestStrBufSelfReturns` fails when it is stale. Changes to the text above:
- **Arguments, not only receivers.** `"a,b".partition(sep)[1]` is `sep`, `"a".clamp(lo, hi)` is `lo` or `hi`, a blockless `"a".upto(last)` keeps `last` in its Enumerator. The table has two halves: `strRecvKept` (88 entries) and `strArgKept` (18).
- **Keeping, not only returning.** The probe also asks `ObjectSpace.reachable_objects_from(result)`, which finds the Enumerators (`each_char`, `gsub(pat)`, `upto`) and `lines(nil)`, whose Array holds the receiver.
- **Keyed by name and argument count, blockless, unfrozen receiver.** `gsub/1` keeps (an Enumerator), `gsub/2` does not. A block on a mutable String is already error I. A frozen receiver cannot lose an append, so a hit seen only there (`match` on a frozen String keeps it in the MatchData) is left out: identity alone differs, as for a frozen Hash key (§8, 7).
- **Inherited methods.** `clamp` belongs to Comparable; "String, Kernel and Object" must read "every public method the class answers".
- **Every path that calls a String method must ask the table.** `rows.map(&:capitalize)` goes through `genMethodCall0`, not `strBufCall`, with its own hand list: it was silent until the table was asked there too.
- **`"".capitalize` is the receiver itself** in MRI 4.0.9 (only for the empty String). The table refuses `capitalize` on a mutable String for that one input. A sampled probe finds such cases only if a sample hits them; the check mode (§5) stays the second line.

### 3.4 The container table (v1)

These are the methods on `Array[String!]` or `Hash[K, String!]` that the analysis follows and the generated code supports. Each moves elements or values along edges (`<<`/`push`/`[]=`/`unshift`/`insert`/literal → `K/e`; `[]`/`first`/`last`/`fetch`/`pop`/`shift`/`dig` ← `K/e`) or only reads them:
- `Array`: `<<`, `push`, `unshift`, `insert`, `[]`, `[]=`, `first`, `last`, `fetch`, `pop`, `shift`, `each`, `each_with_index`, `each_with_object`, `map` and `map!` (the block's value is a new element path), `select`/`reject`/`filter` (results share `K/e`), `size`/`length`/`empty?`, `sum { }`, `count`, `join` (S1), `inspect`/`to_s`/`p` (S7), `include?`/`index`/`==` (S5), `dup` (copies the Array, shares elements: `K/e` unified), `concat`, `+` (unified).
- `Hash` values: `[]`, `[]=`, `fetch`, `each`, `each_value`, `values`, `store`, `key?`, `size`, `dig`.

Anything else on such a container is an error (§4 C) until it is added with its own test. Every addition is one table row and one test. Notable exclusions: `zip`, `sort`/`sort_by`, `uniq`, `group_by`, `partition`, `each_slice`, `flat_map`, and Set.

## 4. Fail closed: what stays a compile error

Every error starts as today's append error does, then names the String, why it became mutable, the flow and a rewrite:

```
undefined method << for String: `@out` is appended to through an alias on line 34, so rugaroo shares it as a mutable String (decision NNN), but <flow>; <rewrite>
```

| code | the flow | `<flow>` text | `<rewrite>` text |
|---|---|---|---|
| D | an M value into untyped, a dynamic call, a dyn wrapper, `send`, `method(:x)`, or an M parameter of a method called dynamically | "it reaches `x` on line L, which is untyped" / "it is passed to `obj.name` on line L, a call on an untyped receiver" / "`name` has a mutable String parameter and is called dynamically on line L" | "annotate it `#: String`, or type the receiver" |
| O | a source in Back the analysis cannot follow: a parameter of an opaque caller, an element of a container it cannot follow, a constant, global or class variable, a Struct member, a non-fresh prelude or gem return, an opaque `||` arm | "it may hold the String from `<expr>` on line L, which something else may still hold" | "start it fresh (`+\"\"`, `String.new`, or `<expr>.dup`) and append to that" |
| K | an M value into a prelude keeper or a gem or prelude method that would keep, return or append to it | "it is passed to StringIO.new on line L, which keeps it" / "Gem#m may keep or change it" | "use the StringIO as the buffer" / "pass `buf.dup` and append its result" |
| C | a container of M values to a method outside §3.4, or nested deeper than 2 | "its container `rows` is passed to Array#zip on line L, which mutable Strings do not support yet" | "iterate with `each`/`map`" |
| U | `String!` in a union with a non-nil member, or a tuple or user generic holding it | "it is in `String \| Integer` on line L" | "keep the String in its own variable" |
| P | an M value into the return or a parameter of a user method overriding a prelude-rooted method the runtime calls with a fixed Go signature (`to_s`, `inspect`, `message`, `to_str`, `hash`, `<=>`, `==`, `each`) | "`Page#to_s` returns it on line L, and the runtime calls `to_s` expecting a plain String" | "return `@out.dup`" |
| T | an M place used by a block that may run on another thread (`Thread.new`, `Ractor.new`, `Thread::Queue#push`, `Timeout.timeout`, a WEBrick handler) | "it is shared with a block that may run on another thread (line L)" | "build a String per thread and join them" |
| I | an M value as the receiver of a String method with a block (`each_char`, `each_line`, `gsub { }`, `scan { }`, ...) whose block appends to the same alias class, or of a blockless enumerator (`each_char` without a block), which keeps the receiver | "it is changed while `each_char` reads it on line L" | "iterate over `buf.dup`" |
| X | any other edge that changes flavor without a W or S tag | (internal) "mutable String flow not followed: <from> -> <to> (decision NNN)" | file a bug |

`setbyte`, `[]=`, `insert`, `prepend` and the bang methods on an M value keep their errors from decisions 136 and 395.

Each String that becomes mutable is one warning per allocation site, deduplicated:

```
warning: bm_template_render.rb:7: `+""` is a mutable String (*StrBuf): appended to through `buf` (line 12) and `pg.out` (line 34) (decision NNN)
```

Up to three appending places are named, then "and N more".

**What today's `testdata/errors/strings.txtar` cases become:**
- `shovel`, `shovel_param`, `out_param_returned_kept`, `shovel_passed`, `shovel_loop_store`, `shovel_value`, `shovel_element`, `string_shovel`, `out_param_not_a_local`, `out_param_stored` and `shovel_retry` compile and match MRI. They move to `testdata/test/strbuf_test.rb`, each with a `# warning:` twin left in the txtar.
- `shovel_lambda` compiles: the closure captures the pointer.
- `shovel_freeze` compiles and raises FrozenError as MRI does. It moves to a `testdata/run` file, since it exits 1.
- `shovel_thread` stays an error, with code T's text.
- `shovel_not_fresh` (`ARGV.first || +"x"`) stays an error, with code O's text.
- All `setbyte_*` cases are unchanged.

## 5. Silent loss: how each way is ruled out

A lost append is a program that compiles and prints something other than MRI. The ways it could happen, and what rules each out:

1. **A missed source.** A plain String held elsewhere enters a place that is appended to. Ruled out by W at `coerce`: String to `TStrBuf` only at a fresh site or into a place no append receiver reaches. Always on.
2. **A missed sink.** A `*StrBuf` reaches a user place typed String, so a stale copy is read after a later append. Ruled out by S at `coerce`: `TStrBuf` to String only at S1-S7. A user place is always in M by forward closure, and otherwise there is no coercion (code X).
3. **A stale snapshot kept by a reader.** A prelude method keeps the snapshot, or an S-cut value is held across a later append. S1 needs a non-keeping parameter: ~~the `-m` keeper test~~ MRI's kept-argument table for the probed classes, the allow list for other Go bodies, and the walk for gem bodies (S6 spike, §10: escape analysis cannot tell). S2-S6 produce values MRI also makes new (a String method's result, a dup-frozen key, an interpolation). A self-returner is an edge, never a snapshot (§3.3).
4. **A self-returning method missing from the table.** Generated from MRI and tested for staleness (§3.3), and checked at run time in the check mode (below). The same table must list methods that return or keep an *argument* (S6 spike: `partition`, `clamp`, `upto` were silent in the first spike).
5. **A dynamic call with a plain String into an M parameter.** Code D.
6. **An override with a different flavor.** One place per override family (§2.3).
7. **Gem lenient paths.** The 330 rebinding append and 405's copy append: M may not enter appending gem code (code K). Measured (§10.4): a gem parameter that is stored, returned or appended to is a compile error; one the walk cannot follow is too.
14. **(S6 spike.) A container of mutable Strings into a reader proven for a String.** The walk's proof is about a String parameter; a container argument is refused unless the callee is on the allow list (printing, comparing).
15. **(S6 spike.) A rest parameter's elements.** `*xs` holds the argument; the walk follows only what asks the Array about itself (`size`, `empty?`, `join`).
8. **Container conversions.** `rbAs`, decision 526's copies, and `Array[String]` from `Array[String!]` would copy snapshots. `TStrBuf` has no such conversion, so they are code X. Container methods are only those in §3.4.
9. **Threads.** Racing `append`s on one slice. Code T.
10. **Iterating while appending.** Code I.
11. **A stale 382 verdict.** Pass 1 and pass 2 disagree, and an M local gets `rbStrAppend` on a copy. M overrides 382, and the check mode asserts that no M local declares `rbBuf_`.
12. **The graph moving after the analysis.** Decision 504's repair loop (untyping a gem's parameters, demoting a union) re-solves. The analysis runs on the final solve, and the check mode compares every M place's declared Go type with `*StrBuf`.
13. **Reflection.** `instance_variable_get`/`set`, `Marshal`, `ObjectSpace` and `define_method` are opaque (O, K).

**Check mode: `RUGAROO_STRBUF_CHECK=1`.** The assertions in 1, 2 and 8 are always on, since they are compile errors. The check mode adds to them:
- **(a) Report.** One line per place in M: place, why it is in M (seed, back from, forward from), and its Go type in the final code (`agree`/`DISAGREE`). One line per W/S cut, by kind, with counts, as `RUGAROO_CODEGEN_CHECK` reports conversions.
- **(b) Compile-time checks.** No M local declares `rbBuf_`. No M parameter is `rbStrOut`. Every user append site compiles to exactly one of `rbStrAppend` (382), an out parameter (405), or `.app`/`.replace`/`.clear`. Any violation exits non-zero.
- **(c) Run-time checks.** The binary is built with the `rugaroo_strbuf_check` tag, and each S2 String-method call on a `*StrBuf` receiver asserts that the result is not the snapshot itself (same data pointer and same length). A failure means a self-returner is missing from the table. It is never set in a normal build.

**Stress lane: `RUGAROO_STRBUF_ALL=1`.** Every user String place that reaches or is reached by any append becomes a seed, so the boundary code runs across the whole suite. `TestMinitest` under it must equal MRI. A program that hits a fail-closed error under it is counted, not failed. Run it per batch like the int-overflow lanes (decision 372), not in default `go test`.

## 6. Tests and acceptance

**`testdata/test/strbuf_test.rb`** (`module StrbufTests`, helpers prefixed `strbuf_`), checked against MRI by the trace oracle. Each test below also needs a `# warning:` expectation in the txtar. Tests:
- `test_element`: `rows.each { |r| r << "\n" }`, then `rows.join`, `rows[1]`, `rows.size`.
- `test_element_index`: `rows[0] << "x"`, `rows.last << "y"`.
- `test_ivar`: `@out << x` in two methods, read through the reader.
- `test_attr_into_out_param`: `fill(pg.out)` where `fill` appends; the caller then reads `pg.out` (bm_template_render's shape).
- `test_attr_writer`: `pg.out = s; s << "x"; pg.out`.
- `test_two_objects_share`: `a.out = b.out = +""; a.out << "1"; b.out`.
- `test_param_append_seen`: an instance method appends to its parameter, and the caller sees it.
- `test_returned_then_appended`: `t = build; t << "x"` where `build` returns its ivar, then the ivar is read.
- `test_alias_local`: `t = s; s << "b"; t` (today's `shovel`).
- `test_append_value_kept`: `t = (s << "b"); s << "c"; t`.
- `test_hash_key_snapshot`: `h[buf] = 1; buf << "x"; h.keys`, `h[buf]`, `h.key?(...)`.
- `test_hash_value_shared`: `h[:a] = buf; h[:a] << "x"; buf`.
- `test_frozen_literal`: `# frozen_string_literal: true` in its own file `strbuf_frozen_test.rb`, then `rescue FrozenError` with a class check.
- `test_freeze`: `buf.freeze`, `frozen?`, append in `begin/rescue FrozenError`.
- `test_dup_is_new`: `d = buf.dup; buf << "x"; d`, and `d.equal?(buf)`.
- `test_identity`: `t = s; t.equal?(s)`, `s.to_s.equal?(s)`, `s.itself`, `(+s).equal?(s)`.
- `test_plus_equal_rebinds`: `t = s; s += "x"; t` (unchanged) and `s.equal?(t)` (false).
- `test_replace_clear_shared`: `t = s; s.replace("z"); t`, then `s.clear; t`, with snapshots taken before each still holding their bytes.
- `test_nil_ivar`: `@out = nil` then `@out = +""`, then `@out&.<<("x")`.
- `test_lambda_capture`: `add = -> { s << "b" }` (today's `shovel_lambda`).
- `test_concat_self`: `s.concat(s, s)` and `s << s` on M.
- `test_codepoint`: `buf << 65`.
- `test_interpolation_snapshot`: `t = "#{buf}"; buf << "x"; t`.

`testdata/test` loads as one program (decision 84). So one fail-closed flow anywhere in this file, or in any other file a mutable String reaches, fails the whole suite program. That includes an assertion helper outside S6. Keep each case's buffer local to its test.

**`testdata/errors/strbuf.txtar`.** One case per code in §4:
- `strbuf_untyped`, `strbuf_dyn_call`, `strbuf_dyn_reached_param`;
- `strbuf_opaque_source` (`ARGV.first`), `strbuf_constant`, `strbuf_global`, `strbuf_struct_member`;
- `strbuf_stringio_keeps`, `strbuf_gem_appends`;
- `strbuf_container_zip`, `strbuf_union`, `strbuf_tuple`;
- `strbuf_thread`, `strbuf_each_char_appends`, `strbuf_blockless_enum`;
- `strbuf_to_s_override` (code P);
- `strbuf_setbyte` (decision 395's error kept);
- `strbuf_warns`: only `# warning:` lines, checking the warning's text.

**Unit tests.**
- `TestStrBufKeepers` (§3.2).
- `TestStrBufSelfReturns` (§3.3: the table is current).
- `TestStrFlow` on small programs, asserting the place sets M and Back and the cut kinds, as `TestTypeGraph*` do.

**Acceptance.**
1. Spinel's `bm_csv_build` and `bm_template_render`, under `/Users/jtarchie/workspace/transpiler-compare/spinel-src/spinel/benchmark` (read-only: never edit files there), compile in the default mode and under `--nil-check=runtime`, and their output equals `.expected`.
   - `bm_csv_build` today stops at `:29` (the element block parameter), and nothing else stops it. The research's `csv_map.rb.txt` is the same program with only line 29 rewritten to `map!`, and it compiles in the default mode today, with nil warnings only.
   - `bm_template_render` today stops at `:13` in every mode, **including `--union-check=runtime`**. Decision 542 changes only union type switches, and `item[:title]` is untyped, not a union. The refusal is `userAppend`'s own check (`expr_strappend.go`: "String#<< takes a String here, not untyped"), while `"a" + item[:title]` and `include?(item[:title])` already compile through `rbAs[String]`. With line 13 patched to `.to_s`, it stops at `:8` (`@out <<`, the generic immutable error), which this design covers. Making line 13 compile is open question 1. Hash-literal unions are not the route (research §5, rejected).
   - Expected speed: near the research's `csvB`/`trB`. Template at least −10% instructions against today's rewrite (`tr0`), and csv within ±10% of `csv0`, GOMAXPROCS=1, 11 runs, as in research §3.
2. `scripts/gen-compare OLD NEW` over everything (examples, testdata, benchmarks, and spinel under `--nil-check=runtime`) shows **0 different** for every program that compiles under OLD. Only newly compiling ones change.
3. `RUGAROO_COST=1 go test -run TestCompileCost` is unchanged.
4. The full suite, the `RUGAROO_STRBUF_ALL` lane counted as in §5, and `RUGAROO_STRBUF_CHECK=1` over `testdata/test` and the two spinel programs report no `DISAGREE` and no violations.
5. Docs: the String row in docs/support.md and the README's limits line change from "immutable except ..." to this rule (update every sibling mention). Decision 58's Rule line is rewritten at merge, and 382 and 405 get see-also lines.

## 7. Work plan

Each slice lands green and is tested on its own. ~~Sizes are working days for one person.~~ The day and week figures below were guesses with no measured basis and are superseded by §10.7, which sizes the remaining slices in counted units.

1. **S1, the smallest end-to-end slice: locals in one method (3-4 d).** This is the recommended first slice.
   - The `StrBuf` file and `TStrBuf`.
   - The retry trigger and seed collection.
   - `strflow.go` with local places only. Every non-local edge is opaque (O/D), so the analysis is fail-closed from day one.
   - The W/S cuts at `coerce` for fresh sites, `puts`/`p`/interpolation/String methods, `==`, `equal?`, `freeze`.
   - The warning.

   Proves: `t = s; s << "b"; p t`, `shovel_value`, `shovel_lambda`, `shovel_freeze`. Gate: `gen-compare` 0 different, `TestCompileCost` unchanged. These invariants are checked first, while the change is small.
2. **S2: parameters and returns, user methods of every kind (3-4 d).** Override families, dynamic-reach error D, and the 405 interplay (M parameters drop `rbStrOut`). Proves: `test_param_append_seen`, `test_returned_then_appended`, `out_param_*`, `shovel_param`.
3. **S3: Array elements and block parameters (4-5 d).** Element paths with union-find, the Array half of the container table, the conditional `rbUnbox` arm, and code C. Proves: `test_element*`, `string_shovel`, `shovel_loop_store`, and **`bm_csv_build`**.
4. **S4: ivars and attributes (3 d).** `discoverIvars`, reader and writer, `_Ivars`, and `String!?`. Proves: `test_ivar`, `test_attr_*`, `test_two_objects_share`, `test_nil_ivar`, and `bm_template_render` with line 13 patched.
5. **S5: Hash values and keys, `replace`/`clear`, `dup`/`+@`/`-@`, frozen literals (2-3 d).**
6. **S6: the prelude and gem boundary (3-4 d).** The walk of Ruby-bodied prelude and gem methods, `TestStrBufKeepers`, `scripts/gen-strbuf-selfreturns` and its table, and codes K and I.
7. **S7: the check mode and stress lane, the rest of the error txtar, docs, and the numbers (3 d).** gen-compare over everything, both benchmarks timed, TestCompileCost.
8. **Separately, if the user agrees (open question 1, 0.5 d):** `<<`/`concat` take an untyped argument as `+` already does. This unblocks `bm_template_render` as written.

~~The total is about 4-5 weeks. That is in the research's 4-6 week range~~ (a guess; see §10.7), and the walk will have follow-up bugs, as spinel's did.

## 8. Open questions for the user

1. **Line 13: an untyped argument to `<<`/`concat`.** Recommended: yes, on by default. Compile it as `+` already does, with one run-time conversion `rbAppendArg(any)`: a String appends, a `*StrBuf` appends its snapshot, an Integer appends its codepoint (MRI's, which `rbAs[String]` would get wrong), and anything else raises MRI's TypeError "no implicit conversion of X into String". `+`, `include?` and the other String methods already accept untyped arguments this way, so this removes an inconsistency rather than loosening typing. It still turns a user-code compile error into a run-time check, so it is your call (memory: no silent user-code loosening). The alternative is to gate it under `--union-check=runtime`.
2. **Should a read-only parameter take a snapshot instead of joining M?** Example: `def show(s) = puts s`, called with a `*StrBuf` and with literals. Recommended: not in v1. It is safe only if nothing the callee runs appends to the same alias class during the call, which is another proof. The cost of not doing it is a 32-byte view per plain caller into such a parameter.
3. **Threads (code T).** Recommended: keep the error in v1. A mutex per `StrBuf` would follow the no-global-locks rule, but it adds a lock to every append for a shape no corpus program has.
4. **A frozen literal reaching an appended place.** Recommended: compile it and raise FrozenError at run time as MRI does, with the warning saying so. A compile error would be safer but is not MRI.
5. **How fine-grained the warning is.** Recommended: one warning per allocation site, naming up to three appending places, as in §4. One per place would be noisier for one String.
6. **The extra compile on the trigger path (§2.1).** Recommended: accept it. Only programs that fail today pay. Add the syntactic pre-scan only if a large program shows it.
7. **Frozen Hash keys.** MRI keeps a frozen key's object, and rugaroo keeps a snapshot, so `h.keys[0].equal?(buf)` differs. Recommended: accept and document it.
8. **Should every refusal of decision 382 become a seed?** That covers an aliased local (`t = s; s << x`), a lambda capture, `freeze` before an append, the append's value kept, and a store in a loop. It goes beyond the receivers you listed (elements, ivars and attributes, parameters), so about a dozen `strings.txtar` errors start compiling, each with a warning (§4). Recommended: yes. Each is "appended to through an alias", MRI's output is the check, and keeping them as errors needs a second rule for which aliases count. The alternative is to seed only non-local receivers, block parameters and parameters, and keep 382's local refusals as errors.
9. **Unions, tuples and user generic classes holding `String!`.** Recommended: errors in v1 (code U), and add them when a program needs one.
10. **(From the spike.) May a refusal that the untyped retry hides today become a hard error?** `rows[0] << "x"` on an `Array[String]` compiles on main and raises NoMethodError when it runs. For the trigger to see it, it must fail to compile first, and then it either works as a mutable String or is a compile error with this design's text. Recommended: yes. Decision 382 already made that choice for a block parameter ("no untyped retry may hide it"), no corpus program changes (§9.4), and the alternative leaves every element append out of the feature. It is still a user-code outcome changing, so it is your call.

## 9. Spike findings (2026-11-30, branch `strings/strbuf-spike`)

**Verdict: viable with changes.** The central claim held under attack: no flow the analysis missed lost an append; each became a compile error. Every silent mismatch came from a cut instead: when a snapshot is taken (7 forms, 1 still open), what a view is (3, open, by design), and a reader that hands its argument back (1). So the text around the cuts (§2.4, §3.3), the trigger (§2.1) and three "by construction" claims do not hold as written. Each has a known fix (§9.3). The parts that were not built are not covered by this verdict (§9.6).

The branch answers two questions "yes" that the user has not answered: §8's question 8 (every refusal of decision 382 is a seed) and the new question 10 (a refusal the untyped retry hides becomes a hard error). Both change what user code compiles.

### 9.1 What was built

About 1,600 lines in three new files plus 350 in existing ones, on top of a75e474f:
- `prelude/go/strbuf.go`: the type of §1, plus `uplus`, `cloneStr`, `rbStrBufNN` (a nil-able receiver) and `rbStrBufID`.
- `TStrBuf`, a sealed `Type` member. `gochecksumtype` listed **70** type switches. Each got an arm that is an internal error; 20 then got a real arm as the corpus reached them, and 50 are still internal errors. Two of 176 attack programs reach one (`case buf in String`, a union with a view).
- The retry in `compileFresh`: a proof error carries its receiver, the compile runs again with it as a seed.
- `internal/compiler/strflow.go`: the alias analysis, **syntactic** (no recorded graph): places are locals, parameters, returns, yields and element paths with union-find; callees are resolved by name; anything else is opaque. It covers locals, positional and keyword parameters, defaults, returns, Array elements, Hash values, block parameters of `each`-like calls, multiple assignment, and container-typed parameters.
- `internal/compiler/strbuf.go`: codegen. Fresh sites (W1), views (W2), calls on a mutable String, the S cuts with late snapshots, the container table, the type-argument guard, and `strCoerce`, the one place a flavor changes (called from `coerce0`).
- Tests: `testdata/run/strbuf_output.rb` (105 attack cases in one program, equal to MRI), `testdata/run/strbuf_frozen_output.rb`, `testdata/test/strbuf_test.rb` (20 tests, trace oracle), `testdata/errors/strbuf.txtar` (24 flows that fail closed). In `testdata/errors/strings.txtar`, 8 cases now compile (kept as `# warning:` twins) and 6 have a new error text; one of the 6, `out_param_stored`, now pins an internal error (an ivar typed `String!` reaches `emitIvarList`).

`bm_csv_build` compiles in the default mode and under `--nil-check=runtime` and prints its `.expected`. Its Go is `csvB.patch`'s: `rb_AddField(line *StrBuf, ...)`, `Array_Each[*StrBuf]`, `r.app("\n")`.

### 9.2 The attack

176 small programs, each run under MRI 4.0.9, main (a75e474f) and the spike. They cover assignment aliases, multiple assignment, swap, Array and Hash storage, `dup`/`clone`/`+@`/`-@`, `freeze` and frozen literals, Hash keys, methods that read, append, keep and return, closures, procs, method objects, `send`, untyped values, interpolation, `equal?`/`object_id`, `==`/`hash`, iteration while appending, nested containers, `map`/`select`, `each_with_object`, `inject`, splats, default and keyword arguments, `ensure`/`rescue`, early return, and the rugaroo seams (382 and 405 beside M, per-version locals, snapshots sharing bytes, generic helpers).

| class | spike | of which |
|---|---:|---|
| (a) equal to MRI | 107 | 96 did not compile on main; 11 compiled on main and raised NoMethodError |
| (b) compile error | 56 | 54 fail on main too; 2 compiled on main and raised NoMethodError |
| (b) internal error | 2 | an unhandled `TStrBuf` switch arm: fail closed, but a bug |
| (b) generated Go does not build | 1 | `u = nil; x = u \|\| t`: "declared and not used". Main does the same without any mutable String |
| (c) compiles, differs from MRI | 10 | 4 new (3 are W2, 1 is the Hash literal key, both §2.4); 6 the same on main |
| (d) crash | 0 | |

**The 4 new (c)** (repros in §2.4): three are the W2 view cut as designed (`equal?` between two views of one String, `freeze` through a view, `object_id` of a view), and one is the Hash literal key read early.

**The 6 (c) that main has too** (none involves a mutable String; each is worth its own issue):
- **A lost append on main today (decision 382).** `fresh` judges a call by its name, so a user method named like a String method is taken for a new String:
  ```ruby
  class Keep
    def initialize = @s = "a".dup
    def strip = @s
    def shown = @s
  end
  k = Keep.new
  x = k.strip
  x << "b"
  p k.shown   # MRI "ab", rugaroo "a"
  ```
  This design's W1 list is "382's `fresh` list", so it must take the callee from the resolved call, not the name.
- `c = s.clone` of a frozen String, then `c << "y"`: 382 appends where MRI raises FrozenError.
- `"lit".frozen?` is true; MRI 4.0 says false.
- Three programs append through an untyped parameter (`method(:add)`, `send(:add, s)`, `two(*args)`): a dynamic `<<` that raises NoMethodError. Loud, and out of the trigger's reach.

**Silent mismatches found and closed during the spike.** An implementation that follows the text of §§1-5 literally has the first five; the sixth was the spike's own:
1. The S cuts taken early (§2.4): 6 forms, from `puts t, s << "x"` to `"#{t}#{s << "y"}"`.
2. A bare `*StrBuf` inside generic code printed `#<String>` (§3.1).
3. `Hash[String!, Integer]` from an open literal's store, hashed by pointer; caught by the type-argument guard before it ran (§2.6).
4. `t = p(s)` took the snapshot as `p`'s value (§3.3 names it; nothing forced it).
5. `"a,b".partition(sep)[1]` took the snapshot of `sep` where MRI returns `sep` (§3.3): a lost append.
6. Pinning only the operands after a mutable String swapped the order of two calls (§2.4).

### 9.3 What the design must change

1. **Trigger (§2.1).** Mark `whyUndefined`'s append-family refusal as a proof error, and say so in the invariant. Without it §6's `test_element_index` cannot pass. This turns "compiles and raises NoMethodError" into "works" or "compile error" for programs that compile today: the user's call (§8, new question 10).
2. **Seeds (§2.1).** Replace record-and-continue with a syntactic pre-scan (decision 382's proof is syntactic already). Two compiles, whatever the number of seeds.
3. **S cuts are late reads (§2.4).** Pointer first, snapshot when the reader runs. Decision 489's pinning must know.
4. **No W2 in v1 (§2.4).** One class: every origin of an M place is fresh or an error.
5. **Where `String!` may be a type argument (§2.6).** Array's E and Hash's V only, checked in one place. S4 lists every key position.
6. **`*StrBuf` reads correctly from `any` (§3.1)**, by the runtime's own interfaces, so a leak is a read, not `#<String>`. *S6 spike: dropped. The interfaces change none of 33 leaked reads; see §10.5.*
7. **W1 from resolved callees**, not names (the 382 hole above).
8. **Flavor errors only in the emitting pass.** Locals are typed by an analysis pass that starts from untyped containers; an error there stops the pass before `rows` is found to be `Array[String!]`.
9. **§2.6 is incomplete**: container-typed parameters (built), annotated locals, globals and returns, and `yield` positions (not built; they fail closed).
10. **The analysis can be much smaller than §2.3.** Codegen types forward on its own, and `coerce` rejects what does not fit, so the analysis only has to pick the fresh sites and the parameter types. A syntactic walk did that for every case above. Recording the graph buys precise callees (fewer programs failing closed, and item 7), not soundness.

### 9.4 The invariants, measured

**Byte-identical Go.** `scripts/gen-compare OLD NEW --spinel ... -j 2` with OLD at a75e474f and NEW at the spike's last code commit, over examples, `testdata/run`, `testdata/test`, benchmarks and spinel's 74 programs under `--nil-check=runtime`: **355 inputs, 351 the same (2 fail on both), 0 different, 0 newly failing, 4 newly compiling** (`bm_csv_build` and the spike's three new test files). `bm_template_render` is one of the 2 that fail on both, at line 13, as §6 says. The same run at ae46ca55 gave the same counts. So no program in the corpus sits in §2.1's "compiles today behind a hidden refusal" class; the attack corpus has 13 that do (11 now equal MRI, 2 are now compile errors), all written for the purpose.

**Compile cost.** `RUGAROO_COST=1 go test -run TestCompileCost`, before and after: functions, instantiations and archive size are identical for all three programs (005_word_count 2,108 compiled / 984 instantiated / 4 MB; 064_observable 7,805 / 2,543 / 17 MB; 116_cuba_web 29,970 / 9,828 / 68 MB). Wall and CPU moved within noise (cuba 6.99 s -> 7.07 s wall, 20.58 s -> 20.64 s CPU, measured at ae46ca55 at load 4; the rerun at the last code commit had the same counts, at load 40). `prelude/go/strbuf.go` is pruned from every program that names no `StrBuf`.

**Full suite.** `go test ./...` once, at ae46ca55 (760 s): it fails only `TestVendoredMirror` and `TestVendoredGemsMRI` (this worktree has no `gems/` submodule) and `TestDesignIndex` (this file's name). The last code commit came after it (the operand order of late reads, `partition`): it changes only code a mutable-String compile runs, and was checked by the narrow tests (`TestRun/^strbuf`, `TestMinitest/^(strbuf|string)$`, `TestErrors/(strings|strbuf)`), the gen-compare above and TestCompileCost. The branch is not lint-clean: cyclop and gocognit findings in `genCall0`, `coerce0`, `link`, `typeEq`, `genArgs`, `destructureInto` and the two new files.

### 9.5 Timings

Apple M4, go1.27.4, Ruby 4.0.9, load 4-6 on a shared machine, medians of 5, `GOMAXPROCS` unset.

| `bm_csv_build` | wall |
|---|---:|
| rugaroo, mutable Strings (spike) | 0.205 s |
| rugaroo, today's `map!` rewrite (`csv_map.rb.txt`, main) | 0.201 s |
| spinel (14f3ade5d) | 0.338 s |
| MRI 4.0.9 | 1.670 s |

The research's "within noise of the rewrite" holds.

| `rugaroo gen`, caches off | compiles | wall |
|---|---:|---:|
| `csv_map.rb` (compiles in one go), main and spike | 1 | 0.34 s |
| `bm_csv_build.rb`, main (fails) | 1 | 0.23 s |
| `bm_csv_build.rb`, spike | 2 | 0.51 s |
| 5 unrelated alias classes in one file | 4 | 0.76 s |
| the first 101 attack cases in one file | 12 | 2.04 s |

Each compile here is rounds plus a final pass, and the retry throws the first compile's inference away (the spike resets `opts.infer`). A warm run answers from the output cache (0.06 s). `go build` of the result is seconds, so the extra compile is not what a user waits for; the pre-scan of §9.3 item 2 caps it at 2.

### 9.6 Not built, so not covered by the verdict

- Ivars and attributes (S4), so `bm_template_render` was not tried.
- *(Since spiked: §10.)* The prelude boundary (S6). The spike's S1 rule is an allow list by owner class (String, Symbol, Integer, Float, Regexp, MatchData, Comparable, a few Kernel and Object readers, minitest assertions). `TestStrBufKeepers`, the walk of Ruby-bodied prelude and gem methods, and the generated self-return table are untested ideas. The deny list of self-returners is by hand; `clamp` is one a hand list misses.
- The check mode and the stress lane (S7).
- Nil-able locals (`s = nil; s ||= +""`), unions, tuples, `E?` as a leaf, `yield` positions, annotated places other than parameters: all fail closed.
- *(Since spiked: §10.4.)* Gems. No gem program was compiled with a mutable String in it.

### 9.7 Slices and estimates, revised

*Superseded by §10.7.* The day figures that stood here, and the "4-6 weeks" total, were guesses: nothing measured stood behind them. §10.7 sizes each remaining slice in units that were counted (switch arms, methods to classify, node kinds, tests), and says which numbers are extrapolated.

### 9.8 Assumptions

| assumption | result |
|---|---|
| A missed flow is a compile error, never a lost append | **Held**: in 176 programs no mismatch came from a flow the analysis missed, with an analysis far cruder than §2.3's. The mismatches all came from the cuts |
| A new sealed type keeps every `typeEq(String)` path from taking it by accident | **Held** for `typeEq`. **Broke** for type variables (K, a method's own T) and for generic runtime code, which take any type |
| `coerce` is the one conversion point | **Held**: every rewrite that boxes an argument itself (`format`'s lowering) failed there, not silently. It does not see *when* a snapshot is taken |
| Programs that compile today emit the same Go, by construction | **Broke** in the letter (§2.1): the trigger must turn a hidden refusal into a hard error |
| One collecting compile finds every seed | **Broke** |
| W2 loses nothing | **Broke**: identity and `freeze` |
| `*StrBuf` shares the pointer GC shape, no new generic code | Not measured beyond `bm_csv_build` building and running at the rewrite's speed |
| `String!` stays out of the graph | **Held**, and it must: a round that read the flavor mistyped the method |

## 10. Slice 6 spike findings (2026-11-30, branch `strings/strbuf-s6`)

**Verdict for S6: viable with changes.** The boundary can be made fail closed, and a mutable String passed to gem code that only reads it now compiles and equals MRI. Two of the design's three mechanical ideas did not survive: escape analysis cannot find keepers (§10.2), and the runtime's interfaces do not make a leaked pointer safe (§10.5). The third, asking MRI, works better than designed and found four silent mismatches in the first spike (§10.3). The walk works on gems and is the wrong tool for the prelude (§10.1).

Built on top of 88228853 (858 lines of compiler and script; 97 of tests):
- `scripts/gen-strbuf-selfreturns` and its table `internal/compiler/strbuf_selfreturns.go`, checked by `TestStrBufSelfReturns`.
- `internal/compiler/strwalk.go`: the walk of §3.2, one memoized answer per (method, parameter): read, keeps, unknown, or Go body.
- `strArgRule`: MRI's table refuses first; then a gem method is decided by the walk, and a prelude method by the first spike's allow list, where the walk can only refuse.
- `RUGAROO_STRBUF_REPORT=file`: every String or untyped parameter of the library methods compiled in, with the walk's answer, and every library callee a mutable String reached.
- `RUGAROO_STRBUF_LEAK=1`, a measuring switch that lets a `*StrBuf` box into untyped (§10.5).
- Tests: `testdata/run/strbuf_gem_output.rb` with its gem `testdata/run/strbuf_gem/`, four cases in `testdata/errors/strbuf.txtar`.

### 10.1 Decision 1, the walk of Ruby bodies: held for gems, changed for the prelude

The walk ran over the whole prelude (every library required, 1,248 methods with a String or untyped parameter, 1,696 such parameters) in one `gen`, with no failure:

| answer | parameters | |
|---|---:|---|
| Go body (`%x{}`), the walk sees nothing | 807 | 48% |
| read only | 105 | 6% |
| keeps (stored, returned, appended to, passed to a keeper) | 237 | 14% |
| unknown | 547 | 32% |

Of the 547 unknown, 320 are "passed to a method on a receiver the walk does not type": the walk is syntactic and resolves only calls on self. 94 are a rest parameter's elements, 78 a parameter captured by a lambda (minitest's lazy failure message, `-> { diff(exp, act) }`), 28 a read inside a block the callee may keep, 8 an override with other parameters, 3 a method that yields, 16 other.

**What a realistic program's mutable String reaches.** In `testdata/run/strbuf_output.rb` (105 cases) it reaches 51 distinct library (method, parameter) pairs:
- 39 as the receiver of a String method: 32 Go bodies, 6 Ruby bodies the walk calls readers, 1 it calls a keeper (`chomp`, below);
- 12 as an argument: 9 Go bodies on the allow list, and 3 (`puts`, `print`, `p`) where the allow list overrides the walk, which refuses their rest parameter;
- none where the walk alone decided.

Six more are container methods' type-variable parameters (`Array#<<`, `push`, `Hash#[]=`, ...), which the container table decides, not this rule.

In `testdata/test/strbuf_test.rb` the one Ruby-bodied callee is a minitest assertion, also refused by the walk (the lambda) and passed by the allow list. So for the prelude the walk decides nothing a program needs today: three quarters of what is reached is Go, and the Ruby-bodied readers that matter are the ones a syntactic walk cannot prove.

**The walk answers for the body it reads.** `String#chomp` in the prelude is `return self if rs.nil?`; MRI's returns a new String. The walk says keeper; MRI says reader. For a receiver that is harmless (a prelude body returning `self` returns the snapshot, a new String, as MRI's is), so the receiver side is decided by MRI's table and the walk's answer there is only reported. The opposite error is possible by construction: a prelude body that copies where MRI keeps reads as a reader. None was found in 34 read verdicts checked by hand (25 drawn at random, 9 constructors and setters), but the prelude is not written to mirror MRI's identity, so the walk may refuse there and never permit.

**The allow list against the walk.** Of the 244 prelude parameters the allow list lets a snapshot into, 130 are Go bodies, 14 the walk also calls readers, 96 it cannot follow, and 4 it calls keepers (`Kernel#printf`'s arguments, the capture name of `str[re, name]` three times). None of the 4 is a keeper in MRI; the walk reads `case n` and a splat as passing on.

**Six holes in "a parameter it only reads"**, closed (§3.2). Two were found by reading the read verdicts: a rest parameter's elements (`Hash.[]` was called a reader), and a container of mutable Strings passed where the proof is about a String. Four were found by review after the first version passed its tests, three of them silent when run: an override of a callee, `p`'s value, a block on a receiver that keeps it, and a computed receiver. The walk is 500 lines and had six soundness holes in a day; that is its real cost, and why it only refuses in the prelude.

**Changed:** in the prelude, a snapshot is allowed by the allow list where MRI's table does not refuse; the walk is reported, and it permits nothing. In gems the walk decides (§10.4).

### 10.2 Decision 2, keepers from Go escape analysis: broke

Tried as designed and in the one form that can work. As designed (`go vet -tags rugaroo_prelude ./prelude/go` with `-gcflags=-m`) it cannot: the stubs' bodies are `panic(0)`, so a helper that passes its parameter to a generated method shows no leak, and `%x{}` bodies, where the prelude's methods are, are not in `prelude/go`. So the measurement used a whole program generated with `RUGAROO_NO_PRUNE=1` and every library required (280,975 lines of Go), built with `-gcflags=-m`, and joined each `leaking param` line to the function's parameters by `//line` position.

| String parameters of prelude methods (1,637) | | |
|---|---:|---|
| leaks to the heap ("keeper") | 1,248 | 76% |
| no leak ("read only") | 347 | 21% |
| leaks to the result only | 42 | 3% |

- **False keepers.** `String#size`, `length`, `upcase`, `to_i`, `=~`, `frozen?` leak: 218 of String's own 432. In a random sample of 22 flagged parameters, 11 are not keepers in MRI (`File.size?(path)`, `DateTime.httpdate(s)`, `REXML::Text.new`, which dups). The 11 true ones are all exception messages and one attribute writer.
- **False read-only.** `StringIO.new(s)` is reported as not leaking: the Go body copies the bytes, and MRI's StringIO writes into `s`. `StringIO#string=` leaks only "to the result". A random sample of 22 unflagged parameters had no other, but the first keeper §3.2 names fails the test, in the direction that is silent.
- **Why.** Escape analysis follows Go's bytes. A snapshot's bytes never change, so keeping them is harmless; what matters is whether MRI keeps the *object*, which the Go body does not say.
- Of the keepers §3.2 lists, `Thread#name=` is not one: MRI stores a frozen copy (`t.name = s; s << "b"; t.name` is the old text).

**Replaced by:** MRI's table for the classes probed (§10.3), and the allow list for every other Go body: 807 parameters in 640 methods of 100 classes are Go-bodied, 130 of them on the allow list, and the rest are refused until someone adds the method with its test. That is fail closed and is sized in §10.7.

### 10.3 Decision 3, the self-return table from MRI: held, and widened

The generator is 142 lines of Ruby and runs in about 4 s of CPU. It calls each of 582 public methods (String 171, Integer 126, Float 101, Symbol 70, MatchData 62, Regexp 52) on fresh receivers with 0 to 3 fresh arguments, with and without a block, and records whether the value *is* the receiver or an argument (`equal?`) or *holds* one (`ObjectSpace.reachable_objects_from`).

Against the first spike's hand lists (`strSelfReturns`, `strBufDeny`, the `strBufCall` switch), for a mutable String as the receiver: MRI names 59 methods; the hand lists had 38, the "any bang method" rule 17 more, and **4 were missed**: `capitalize` (the empty String only), `gsub` with one argument, `lines(nil)`, `singleton_method`. The hand deny list has 11 names MRI does not flag, 5 of them not methods at all (`freeze!`, `itself!`, `unpack1!`, `object_id=`, `presence`).

For a mutable String as an **argument** the design had no table. MRI names 12 methods: `partition`, `rpartition`, `clamp`, `upto`, `downto`, `step`, `each_line`, `gsub`, `gsub!`, `[]=`, `enum_for`, `to_enum`.

**Silent mismatches this found in the first spike** (each compiled at 57249914 and printed something else than MRI; each is a compile error now):

| program | MRI | first spike |
|---|---|---|
| `r = "abc".partition(buf); al << "!"; p r` (and `rpartition`) | `["a", "b!", "c"]` | `["a", "b", "c"]` |
| `buf = +""; t = buf.capitalize; al << "x"; p t` | `"x"` | `""` |
| `e = "a".upto(buf); al.replace("e"); p e.to_a` | `["a", ..., "e"]` | `["a", "b", "c"]` |

`partition` was found by hand in the same hours on the other branch; the other two were not. `"a".clamp(buf, "z")` was already refused by an unrelated check.

A fourth, `rows.map(&:capitalize)`, took another path to the same method and stayed silent until the table was asked there (§3.3).

**What the probe cannot do.** It samples: a method that returns its receiver only for an input no sample has is missed (`capitalize` was caught only because the empty String is a sample). It covers six classes; `Kernel#String(x)`, `Array(x)` and the keeper classes (StringIO, Exception) are not probed. Six calls loop forever and are cut by a 0.5 s timeout; with 5 s the table is the same.

### 10.4 Decision 4, gems: held

A fixture gem (`testdata/run/strbuf_gem/sb_gem.rb`, compiled with `-gem`) with eight methods, each called with a mutable String that is appended to afterwards:

| gem method | body | result |
|---|---|---|
| `width(s)` | `s.size + 1` | snapshot, equals MRI |
| `shout(s)` | `"#{s.upcase}!"` | snapshot, equals MRI |
| `same?(s, t)` | `s == t` | snapshot, equals MRI |
| `via(s)` | `width(s)` (the walk follows the self call) | snapshot, equals MRI |
| `keep(s)` | `@kept = s` | compile error |
| `record(s)` | `@log << s` | compile error |
| `echo(s)` | `s` | compile error |
| `add_tail(s)` | `s << "-tail"` | compile error (decision 405's own check) |

Before this slice all eight were errors (checked with a compiler built at 88228853). The four read-only ones are the committed test; the four errors were run by hand (TestErrors compiles one file, with no gem). So were four attacks on the walk, all compile errors now: a subclass overriding `width` to store its argument and called through `via` (**silent before the fix**: MRI `"ab?"`, rugaroo `"ab"`), `def dbg(s) = p(s)` (silent before), a block given to a `map` that stores it (silent before), and `(t || s) << "x"`.

**Real gems.** The walk over each gem's methods as the examples compile them:

| gem (example) | String or untyped parameters | read | keeps | unknown |
|---|---:|---:|---:|---:|
| kramdown (123) | 160 | 46 | 36 | 78 |
| liquid (124) | 372 | 83 | 101 | 188 |
| cuba and rack (116) | 117 | 20 | 33 | 62 (and 2 Go bodies) |
| pairing_heap (120) | 28 | 1 | 24 | 3 |
| total | 677 | 150 (22%) | 194 (29%) | 331 (49%) |

Nearly four in five gem parameters refuse a mutable String, and the entry points are among them:
- `Kramdown::Document.new(buf)` is a compile error (the source is passed to a parser the walk does not type); `Kramdown::Document.new(buf.dup)` compiles and prints MRI's HTML.
- `Liquid::Template.parse(buf)` is a compile error; `parse(buf.dup)` equals MRI.
- `template.render({ "name" => buf })` is a compile error: a Hash holding a mutable String into an untyped parameter.
- liquid's filters read `input.to_s.upcase`. Until the walk learned that `p.to_s` of a String is `p`, nearly all 48 `input` parameters were refused; 18 are readers now, 5 keep, 25 are unknown (passed to `Utils.to_number`, a call on a constant).

So for plausible user code, a mutable String handed to kramdown or liquid means writing `.dup` at the call. That is correct and loud, and it is what §3.2 chose over decision 405's copy path. Two things to fix before it ships: the message is the generic "mutable String flow not followed ... annotate it to take both", not code K's text naming the gem method; and a typed walk (callees from the recorded graph, §2.3 step 1) would turn most of the 331 unknown into an answer.

### 10.5 Decision 5, the runtime's `any` readers: broke

With `RUGAROO_STRBUF_LEAK=1` letting `x = buf #: untyped` box the bare pointer, 33 reads of `x`, run twice: with `ToS` and `Inspect` added to `*StrBuf`, and without. The two runs are identical:

- **14 equal MRI:** `puts`, `p`, `inspect`, interpolation, `format`, `to_s`, `x == "abc"`, `nil?`, `[x].include?`, `"abcd".start_with?(x)`, `sort`, `join`, `[x, x].uniq`, and `p x` after a later append (the pointer reads the current bytes, as MRI does).
- **9 silently wrong:** `"abc" == x` (false), an untyped Hash key (`h[x] = 1; h["abc"]` is nil), `case x when String` (falls to `else`), `x.is_a?(String)` (false), `x.eql?("abc")`, `x.hash`, `["abc", x].uniq.size` (2), `x.respond_to?(:upcase)` (false), `x.equal?(buf)` (false).
- **10 raise NoMethodError:** every dynamic call (`x.size`, `x.upcase`, `x + "z"`, `x.class`, `x.dup`, ...). Loud.

The 14 work because `rbToS`, `rbInspect`, `rbEq` and `rbCmp` open their operand with `rbUnbox` first, which has the `*StrBuf` arm. Everything else is a type switch with a `case String:` arm: 35 in `prelude/go` and 220 in an unpruned generated program, plus every dynamic dispatcher. No method on `*StrBuf` reaches those. So the interfaces change nothing, and a leak is not "a read": it is wrong answers. Error D at `coerce` is the only defense. The two methods were removed again.

### 10.6 Decision 6, the 50 `TStrBuf` arms that raise an internal error

Classified by reading each function, with 20 probe programs to check reach (4 hit an internal error, 9 a user error, 7 equal MRI).

| class | arms | which | basis |
|---|---:|---|---|
| can stay an internal error | 19 | the type graph's 7 (`send`, `complete`, `holdsVoid`, `holdsUntyped`, `untypeVarsTo`, `holdsFunc`, `closeTemplate`), `encodeType`, `resolveUnion`, `dispatch`, `methodExprType`, `staticStruct`, `hasForwarder`, `boundInfo`, `genRespondTo`, `sendOnClasses`, `recvClasses`, `genClassOf`, `genDataWith` | `String!` is kept out of the graph and the inference cache, RBS cannot spell it, and `strBufCall` takes every call on a mutable receiver first. Probes: `buf.class`, `respond_to?`, `method`, `send` never reached them. Read, not proven |
| needs a one-line leaf arm | 13 | `mentionsValueCandidate`, `growsTypeParams`, `selfInContainer`, `growsOwnClass`, `mentionsSelf`, `structValued`, `sameButUntyped`, `optShape`, `typeDepth`, `mayHoldStr`, `rehome`, `checkBounds`, `numericAtRunTime` | predicates over a type tree, where `String!` is a leaf like `nil` |
| needs the user's error (codes U, D) where an internal one is raised | 11 | `emitUnions`, `coerceToUnion`, `coerceFromUnion`, `narrowUnion`, `unionShapeMember`, `unionOf`, `holdsUnion`, `dynArg`, `coerceToAny`, `coerce0`, `goTypeGuard` | unions and untyped are errors by design; the text is missing |
| needs real behaviour | 7 | `isA`, `patNarrow`, `patDeconstruct`, `patShape` (pattern matching), `destructureInto` (`a, b = buf`), `bindSplatParams` (`yield buf` into `\|a, *b\|`), `emitIvarList` (S4) | probes hit `isA` (`case buf in String`), `patShape` twice, `destructureInto` |

**31 of the 50 need work, 7 of them more than a line.**

### 10.7 What is left, in counted units

What S1-S3 cost, counted from the diff a75e474f..88228853: 1,972 lines of compiler and runtime in 40 files, 1,744 lines of tests (105 run cases, 20 minitests, 24 error cases), 20 of 70 switch arms made real. That is the only measured rate there is: three slices, about 650 lines of code and 580 of tests each. Where a number below says *extrapolated* it uses that rate; every other number was counted in this spike.

| slice | counted | not built |
|---|---|---|
| **S1-S3 leftovers** | 4 open silent mismatches (3 from W2 views, 1 Hash-literal key read early); 14 lint findings in the first spike's code (complexity limits in `genArgs`, `strBufCall`, `genCall0` and `strflow.go`) | drop W2 (delete, not add); the seed pre-scan (§9.3, 2) |
| **S4 ivars, attributes** | 7 of 7 ivar and attribute programs are compile errors today (none wrong); 1 nil-able local raises NoMethodError at run time; 7 of §6's 23 listed tests are missing and 6 of them are S4's | an ivar place in `strflow.go` (it has none): 5 Prism node kinds (`@x` read, write, `\|\|=`, `&&=`, op-assign) and 3 macros (`attr_reader`, `attr_writer`, `attr_accessor`); `discoverIvars` typing; 1 switch arm (`emitIvarList`); the nil-able `String!?` leaf rule, 4 functions (§2.6); `bm_template_render`. *Extrapolated:* one new place kind, about one slice at the rate above |
| **S5 Hash, replace/clear, dup, frozen** | built in the first spike: 5 of its 6 listed tests exist and pass | 1 open mismatch (the Hash-literal key); 1 test file (`strbuf_frozen_test.rb` as a minitest) |
| **S6 prelude and gems** | built here: 858 lines, the table (106 entries from 582 methods), the walk, 5 tests | code K's two message texts; a gem error case in TestErrors (it has no `# gem:` support); the probe for Kernel functions and keeper classes; Go-bodied methods outside the allow list, **demand driven**: 807 Go-bodied parameters in 640 methods of 100 classes exist, 130 are allowed, each further method is one table row and one test; the typed walk for gems (331 unknown parameters in 4 gems) |
| **S7 check mode, stress lane, errors, docs** | 31 switch arms (13 one-line, 11 error texts, 7 real, §10.6); 11 of §6's 18 listed error cases have no case under any name (constant, global, Struct member, gem append, union, tuple, blockless enumerator, `to_s` override, `setbyte`, warnings-only, dynamically reached parameter) | check mode: 3 parts (report, compile-time checks, run-time checks), 0 built; stress lane, 0 built; docs: 5 files (support.md, README, decisions 58, 382, 405) |

No calendar estimate is given: the one rate measured is lines per slice of a spike that skipped lint, error texts and the check mode, and it does not transfer to the parts that are mostly lists and tests.

### 10.8 Invariants, measured again

**Compile cost.** `RUGAROO_COST=1 go test -run TestCompileCost`: functions, instantiations and archive size are the same as §9.4's (005_word_count 2,108 / 984 / 4 MB; 064_observable 7,805 / 2,543 / 17 MB; 116_cuba_web 29,970 / 9,828 / 68 MB).

**Byte-identical Go.** `scripts/gen-compare OLD NEW --spinel ... -j 2`, OLD at a75e474f and NEW at 7abbea7e: **356 inputs, 351 the same (2 fail on both), 0 different, 0 newly failing, 5 newly compiling** (`bm_csv_build` and the four mutable-String test files, one of them this slice's gem test), in 254 s. The compile-cost run above was at 17e656a8; the Go it measures is the same at 7abbea7e, by this comparison.

**Tests.** `go test ./internal/...`, `TestErrors`, `TestRun` for `strbuf_`, `string_` and `gem_`, `TestMinitest/strbuf`, `TestPreludeGo` and `TestStrBufSelfReturns` pass (`go test ./internal/...` and the whole of `TestErrors` at 17e656a8, the rest at 7abbea7e). The full suite was not run.

## 11. Gem seam spike (2026-11-30, branch `strings/strbuf-gemseam`)

**Verdict: keep the seam.** With it lifted for kramdown and liquid, no program compiles that fails today, one that compiles today stops compiling, and of today's 26 compile errors 15 move from the user's line to a line inside the gem and one becomes an internal error. The reason is the one §3.2 gave, in a stronger form than it was stated: a parameter has one flavor for all its callers, and in these gems the callers that matter are ones the compiler cannot list one by one (a dynamic dispatcher, a class object's `new` over a hierarchy, an untyped value). The gem's own callers with a String that is not fresh exist too, at 4 sites, but a dynamic caller is in the way in 15 of the 17 programs that fail inside the gem. For kramdown's source the spike stopped at the first of them and did not go on (§11.3), so its depth is a floor. In a small, fully typed gem the seam does cost programs (§11.5: 15 of 30 compile with it lifted against 3), so lifting it is worth another look once a gem is found where that matters; the conditions are in §11.7.

The question was whether "a mutable String may enter gem code only as a read-only parameter, which takes a snapshot" (§3.2) earns its keep, or whether gem methods can be treated as user methods are: their parameters join M, and what cannot be followed is a compile error.

### 11.1 What was built

`RUGAROO_STRBUF_GEM_SEAM=off` (a measuring switch, never set in a build; 230 lines in `internal/compiler/strgemseam.go` and about 60 changed in eight other files), for gem files under an installed `kramdown-*` or `liquid-*` directory (`RUGAROO_STRBUF_GEM_MATCH` names others):
- **The analysis walks those files** as it walks user files: `strflow.go` gives their parameters, locals and fresh sites places. Their calls are **not** resolved by name, as user calls are. kramdown and liquid define `parse`, `render`, `each`, `[]`, `<<` and `to_s`; a name table over them would join every user `rows[0]` and `buf << x` to gem parameters. Instead codegen, which has each call's resolved callee, reports a flavor mismatch at an argument: a mutable String into a gem parameter that is not, or a plain String into one that is. The place on the other side becomes a seed and the program is compiled again. One compile finds every such argument, so the number of compiles is the depth of the call chain plus two, not the number of parameters.
- **A seeded place is in Back**, so its other origins must be fresh or are errors. That is §9.3's "no W2" for every gem parameter the String reaches. A gem place that is in M and not seeded can still get the first spike's view, as user code does: one site in the corpus (`standardfilters.rb:423`, `default`'s `default_value` into its return) and one in §11.5 (`[s, s.size]`), neither in a program that compiled.
- **The same refusals as user code**: `strOn` is true in those files, so `coerce` is the one conversion point there too, a gem's `s << x` on a mutable parameter is `.app` and not decision 405's copy, and the walk's snapshot (§10.4) is not taken.
- **A refusal in gem code is a compile error.** That took three additions, each a hole found by running (§11.6).
- **Ivars**, which slice 4 has not built: an open gem's ivar may hold the pointer, typed forward by `discoverIvars`, with `coerce` refusing a plain String stored into it. The analysis has no ivar place, so nothing flows backward through one: a second store of a String that is not fresh is an error where S4 might have made it mutable. This is a limit of the measurement.
- Eleven of §10.6's thirteen one-line leaf arms, which the gem compiles reached (`selfInContainer` first).
- `RUGAROO_STRBUF_GEM_SEAM=walk`: the seam lifted only where the walk does not prove a reader, so a proven reader keeps its snapshot.
- `RUGAROO_STRBUF_GEM_REPORT=file`: every seed with the call that asked for it, every gem parameter in M per compile, every refusal.

### 11.2 The programs

31 programs, each run by MRI 4.0.9 unchanged, each with a String that is in M (appended to through a second name, an Array element, or a method parameter) and each compiled from a traced run as examples 123 and 124 are. 14 use kramdown and 17 liquid. They pass the String as `Kramdown::Document.new`'s source (8), as an option value (2), as `Liquid::Template.parse`'s source (4), in `render`'s assigns or `template.assigns` (8), to a gem method called directly (`Kramdown::Utils.camelize`, `Kramdown::Element.new`, `Liquid::StandardFilters` included in a class, `Liquid::Lexer.new`, `Liquid::Tokenizer.new`: 5); two only append the gem's results to a shared buffer, and two pass `.dup`. In 8 of them MRI's output depends on the gem holding the object and not a copy (an option value or an assign edited before it is read, a filter that appends in place, `truncate` and `default` returning their input, an Element's text). Four were changed after a first run for limits that have nothing to do with gems (`out << untyped` needs `.to_s`, twice; a helper named `to_html`; a block on an untyped receiver).

| | seam (today) | seam off | off, readers keep their snapshot (`walk`) |
|---|---:|---:|---:|
| (a) equals MRI | 5 | 4 | 5 |
| (b) compile error | 26 | 27 | 26 |
| ... reported at the user's line | 26 | 10 | 10 |
| ... reported at a line of the gem | 0 | 16 | 15 |
| ... an internal error (an unbuilt `coerce0` arm) | 0 | 1 | 1 |
| (c) compiles, differs from MRI | 0 | 0 | 0 |
| (d) crash | 0 | 0 | 0 |

- The five that equal MRI today are the two `.dup` programs, the two that only take results from the gem, and `Kramdown::Utils.camelize(name)`, which the walk proves a reader. With the seam off `camelize`'s parameter joins M and fails (below), so that program is lost; `walk` keeps it.
- The ten errors at the user's line in every mode carry the String inside a Hash (`render("name" => buf)`, `footnote_backlink: buf`, `t.assigns["title"] = buf`): a container of mutable Strings into an untyped parameter is code D at the call whoever the callee is. The seam never comes into it.
- (c) is 0 because nothing that would show it compiles. None of the 8 programs whose output depends on sharing got past a refusal, so this count says nothing about silent loss in real gems; §11.5 is the evidence there is.

### 11.3 Where the 17 errors inside the gems land

Refusals of the last compile, all of them (a gem method that does not compile is stubbed, so the compile goes on past each):

| programs | M reached | refusals |
|---|---|---|
| 8, `Kramdown::Document.new(buf)` | `Document#initialize(source)`, `Parser::Base.parse(source)`: depth 2, **where the spike stopped** | `parser/base.rb:74` `new(source, options)` in a class method: `new` on a class object that may be any subclass, compiled as a switch over the subclasses' constructors with untyped arguments (D as built); `Kramdown::Document`'s class object answers `new` to a dynamic call (D) |
| 4, `Liquid::Template.parse(buf)` | `Template.parse`, `Template#parse`, `Template#tokenize`, `Tokenizer#initialize`, then the ivar `Tokenizer@source`: depth 4 | `tags/include.rb:98`: `Template.parse(source, ...)` with a partial read from the file system, untyped (**a gem caller with a String that is not fresh**); 5 dynamic dispatchers that reach those methods (D); `Tokenizer`'s class object (D) |
| 1, `StandardFilters` included | `upcase`, `truncate`, `append` (both parameters), `default`: depth 1 | 18 dynamic dispatchers: filters are called by `send` (D); `default` returns its input into an untyped return (D) |
| 1, `Liquid::Lexer.new(buf)` | `Lexer#initialize(input)` | `StringScanner.new(input)`, a keeper (K); `parser.rb:4` `Lexer.new(input)` with an untyped String (**gem caller**); the class object (D) |
| 1, `Liquid::Tokenizer.new(buf)` | `Tokenizer#initialize(source)` | `template.rb:224` `Tokenizer.new(source, ...)` with an untyped String (**gem caller**); the class object (D) |
| 1, `Kramdown::Utils.camelize(buf)` | `camelize(name)` | the parameter is `String?`, because `document.rb:114` calls it with `$1` (**gem caller**: its argument's type is the parameter's) |
| 1, `Kramdown::Element.new(:text, buf)` | `Element#initialize(value)` | internal error: `coerce0` has no user error for a mutable String into the untyped `@value` (D by design) |

- **Hypothesis ("a gem-internal String that is not fresh reaches the parameter, deep in the gem")**: 4 sites, in 7 of the 17 programs. None is on the path the user's String took, and the user can change none of them.
- **Counter-hypothesis ("rare, and they stay at entry points")**: half right. They are few and one call from an entry point. But they are not what decides: 15 of the 17 programs also hit a dynamic caller (30 distinct refusals: 23 dispatchers, 3 class objects, 4 untyped receivers or returns), which is the same rule, one flavor per method, against callers that are not even listed.
- Forward flow was not the obstacle where it could be seen: with ivars let through, liquid's source ends in `@source.split`, a read.
- **kramdown's depth 2 is the spike's limit, not the gem's.** §2.3's override-family rule would make `source` mutable in every parser's `initialize` and go on; the spike has no family for a class object's `new` and refuses there. Tried: seeding `initialize` through the generated `new` changes nothing, because this call does not go through it. Read, not run: past it `Base#initialize` stores `@source`, and `Parser::Kramdown#adapt_source` does `source.gsub!` and `source.chomp!` on it, which a mutable String refuses (§4), still inside the gem. So the 8 kramdown-source programs show where the error lands and that a dynamic `new` is on the chain; they do not show how far M would spread.
- Slice 4 would not change a row. The one ivar a chain reached (`Tokenizer@source`) was let through; `Element@value` is untyped whatever S4 does.

### 11.4 Propagation and cost

- **Gem parameters in M**: 14 distinct over the corpus (kramdown 4, a floor; liquid 10), at most 5 in one program; 1 gem ivar. Depth from the user's call: 1 for 10 of them, 2 for 2, 3 and 4 for one each (`Template#tokenize`, `Tokenizer#initialize`).
- **Compiles per program**: 3 to 7 with the seam off where the String reaches a gem parameter (4 for kramdown's source, 6 for liquid's, 7 for the filters); a failing program today takes 2.
- **Wall time to the error**: kramdown source programs 8 s with the seam, 42 to 60 s without; liquid 2 to 4 s against 5 to 14 s. A mutable-String compile keeps no inference between attempts (§9.5), so each attempt pays the gem's rounds again.

### 11.5 A gem written for the purpose

30 one-method gems (`-gem`, lifted by `RUGAROO_STRBUF_GEM_MATCH`), each called with a mutable String that is appended to after the call, so each output depends on what the gem did with the object:

| | seam | seam off |
|---|---:|---:|
| equals MRI | 3 | 15 |
| compile error | 27 | 15 |
| differs from MRI | 0 | 0 |
| crash | 0 | 0 (3 before §11.6's second fix) |

The 12 gained: a method that returns its parameter, appends to it, appends through a local alias of it, returns it or a literal, appends to a default literal, freezes it, rebinds it with `+=`, returns `s.to_s`, compares it by identity, appends in a branch beside one that does not compile, or passes it to `send(:name, s)`; and one whose other caller in the gem passes a fresh literal. The 15 still refused are an ivar, Array or Hash the String is stored in (typed untyped or String), a `case`, a computed `send`, a Struct member, a keyword or rest parameter, `method_missing`, an attribute, a bang method, `each_char`, a tuple returned to untyped, a method that yields it, and a gem caller that passes `words.first`, which makes the parameter `String?`.

So where every caller is typed and in view, treating gem methods as user methods works, loses no append in 30 programs, and compiles 12 more than the seam does. That is the seam's cost. It was not found in kramdown or liquid.

### 11.6 Fail closed in gem code is not free

Gem code is compiled leniently: what does not compile is stubbed, not refused (decisions 205, 244, 251). With the seam off that met the mutable-String rules in three ways, each found by running:
- **The first kramdown program generated Go that does not build.** A class object's `new` is emitted from `initialize`'s parameters as they were before the analysis typed them, with no `coerce`: `NewKramdown_Document(source)` was handed a `String` for a `*StrBuf`. Only Go's type checker stood there. The spike refuses it as code D.
- **A refusal inside a gem method became a body that raises NotImplementedError** (decision 205) and a warning nobody sees without `RUGAROO_GEM_WARNINGS`. Three of §11.5's 30 programs compiled and raised at run time (a bang method, `each_char`, a Struct member) until the refusal was recorded where the method is stubbed, in whatever pass raises it. Loud, but at run time, and only when the method runs.
- **A dynamic dispatcher's argument for a mutable parameter** was an internal error (`dynArg`), as §10.6 lists.

With the seam, no mutable-String rule runs in gem code, so none of the three exists.

### 11.7 Verdict, and what lifting the seam would need

Keep §3.2 as it is: a gem method takes a mutable String only through a parameter the walk proves it only reads, as a snapshot; anything else is a compile error at the user's call, fixed there with `.dup`.

- **It costs nothing measured on real gems**: 0 of 31 programs gained with it off, 1 lost. For the 8 kramdown-source programs that is measured only to depth 2; what lies past it was read, not run (§11.3).
- **It keeps errors where the user can act.** All 26 are at the user's line today. With it off 16 errors name a line of an unmodified gem (15 of those 26, and the program that was lost), and the fix is still `.dup` at the user's call, which the message no longer points to.
- **It keeps three failure classes out** (§11.6) and the compile at 2 attempts.
- **The mechanism the seam was built against is real but is not the main one.** A typed gem caller with a String that is not fresh: 4 sites. A caller that cannot be listed: 30 refusals. Both follow from one flavor per method.

What would change the answer is a gem like §11.5's: typed, no dynamic dispatch on the methods a String passes through. If one turns up (pairing_heap, cuba and rack were not tried), lift the seam for it under these conditions, all of which the spike built or found missing:
1. a refusal anywhere in gem code is a compile error, before decision 205's stub can take it;
2. the error is reported at the user's call that sent the String in (the report already has that edge), with the gem line as the reason;
3. dispatchers and class objects refuse a mutable parameter by code D;
4. a proven reader keeps its snapshot (`walk`), so nothing that compiles today is lost;
5. on any refusal in the gem, fall back to today's error. That makes lifting the seam only ever add programs.

### 11.8 Invariants and limits

**Byte-identical Go.** `scripts/gen-compare OLD NEW --spinel ... -j 2` with OLD at a75e474f, NEW at 73f20dbc's code before its lint rewrites and `RUGAROO_STRBUF_GEM_SEAM=off` exported: **358 inputs, 351 the same (2 fail on both), 0 different among programs that compile at a75e474f, 0 newly failing, 6 newly compiling**, in 288 s. The one input reported as a difference is this branch's new kramdown test, which fails on both: at a75e474f for having a refused append, with the seam off for `camelize` (§11.2); it compiles with the seam. The switch is read only by a compile that has mutable Strings, so examples 123 and 124 are among the 351. At the branch's last code, the same comparison over examples 116, 120, 123, 124 and every `strbuf` input: 10 inputs, 4 the same, 0 different among programs that compile at a75e474f, 5 newly compiling, and the same kramdown test.

**Tests.** `testdata/run/strbuf_gem_kramdown_output.rb` and `strbuf_gem_liquid_output.rb` keep what compiles with the seam (the `.dup` forms, results appended to a shared buffer, a proven reader); `TestRun` now honors `# trace:` as `TestExamples` does. The refusals are not in `TestErrors`, which compiles one file with no gem (§10.7). `go test ./internal/...`, `TestRun/^strbuf`, `TestMinitest/^strbuf$`, `TestErrors/(strings|strbuf)`, `TestStrBufSelfReturns`, `TestPreludeGo` and `TestGofmt` pass; the full suite was not run. The new code is lint-clean; the branch under it is not (§9.4).

**Limits.**
- Two gems. cuba, rack and pairing_heap were not run.
- A class object's `new` over a hierarchy is refused, not followed as an override family: kramdown's source chain stops at depth 2 (§11.3).
- No ivar place in the analysis (S4); see §11.1.
- A Hash that carries the String (10 of 31 programs) never reaches the question.
- Silent loss in real gems was not observable: nothing that depends on sharing compiled.
- Calls inside an open gem are followed one compile per level; the design's recorded graph (§2.3 step 1) would do it in one.
