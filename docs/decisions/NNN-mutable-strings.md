# Decision NNN

**Rule:** A String that user code appends to through an alias (`<<`, `concat`, `append_as_bytes`, `replace`, `clear`) where decisions 382 and 405 refuse the append is a `*StrBuf`, chosen by a whole-program alias analysis run only when the program would otherwise fail on that refusal: every place the String can be read or written becomes a `*StrBuf`, a plain String turns into one only where it is newly made, a `*StrBuf` becomes a plain String only where the reader cannot keep it, and any flow the analysis cannot follow is a compile error; each String that became mutable is a warning, and every program that compiles without it emits the same Go.

*Status: design, not built. The Rule states what is true once it is built.*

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

A program that compiles today never reaches step 1, so its Go is byte-identical **by construction**. Its compile cost is also unchanged: TestCompileCost and gen-compare are the measurement (§6). The ponytail is the extra compile for programs that use the feature. If that shows up on a large program, the upgrade is a syntactic pre-scan for append receivers that are not locals.

**Seed collection.** The retry compiles with `f.strSeeds` set. In that mode a refusal records its receiver's place and emits a placeholder, where it would otherwise panic. The compile runs to the end, so one pass finds every refused site, including ones inside probes (§2.2 lists them per receiver kind).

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
- **Snapshot: `String!` into String.** `x.str()`, allowed only where the reader can neither keep, return nor append to the value, nor run an append to the same buffer while it holds the snapshot:
  - **(S1)** the String arguments of prelude methods in the non-keeping set (§3.2);
  - **(S2)** the receiver of a read-only String method (not in the self-return table, §3.3);
  - **(S3)** an interpolation part;
  - **(S4)** a Hash key (MRI dups and freezes it);
  - **(S5)** an operand of `==`, `<=>`, `eql?`, `hash`, `=~`, `match?`, `start_with?`, `include?`;
  - **(S6)** `puts`/`print`/`p`/`pp`/`warn`/`format`/`printf` arguments (`p`'s value: §3.3), and the untyped parameters of Ruby-bodied prelude methods that the walk proves non-keeping (§3.2), such as minitest's `assert_equal`, `assert_includes` and `__mt_trace`. The snapshot is boxed there. Never `assert_same`: two snapshots of two empty buffers share a nil data pointer and length 0, so identity through them is wrong. Tests compare identity with `assert buf.equal?(x)`, which compiles to a pointer compare;
  - **(S7)** `_Ivars` and `inspect` reflection (as trB).

  Any other edge from M to a non-M String place is a compile error.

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

- **Parameters.** Every parameter place in M is `TStrBuf`. For one typed from use, `fillFromGraph`'s `inf.types[k]` is replaced after the solve. For an annotated `#: (String)` one, the method's resolved `Param.Type` is replaced: the annotation still says String, and the flavor is the compiler's choice. An M parameter of a 405 out-parameter method stops being `rbStrOut`: the callee takes `*StrBuf`, with no prologue copy and no deferred write-back (csvB's `rb_AddField`).
- **Wrap views (W2).** A view is a new object. It carries the source's frozen state, `frozen: rbStrFrozen(s, false)`, so `frozen?` and FrozenError answer as for the source.
- **Ivars.** `discoverIvars` declares an M ivar's field `*StrBuf`, and `attr_reader`/`attr_writer` pass the pointer (trB's `Page_Out`).
- **Block parameters.** A block parameter over `Array[String!]` is `*StrBuf` through the generic instantiation `Array_Each[*StrBuf]`. One fed by a user `yield` takes the type of its `y:` place.
- **Elements.** `Array[String!]` is `*Array[*StrBuf]` and a Hash's values `*Hash[K, *StrBuf]`. Keys are always snapshots (S4), so `Hash[String!, V]` never exists. Go compiles one GC-shape instantiation for all pointer type arguments, so no new generic code is instantiated (research: −7 and −16 functions). A generic signature's `E?` with `E = String!` follows decision 360's leaf rule, with `*StrBuf` counted as a leaf: Go's `**StrBuf` result is opened with `rbFlat`, and an argument is boxed with `rbBoxPtr`. csvB's `(*Array_Op_idx[*StrBuf](...)).str()` derefs that box directly. With `rbFlat` the result is the nil-able `*StrBuf` of §2.6's nil rule, and the S-cut handles the nil. Tuples (`[buf, 1]`) and user generic classes holding an M place are errors in v1 (§4 O).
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

**`rbUnbox` gets a `*StrBuf` arm only inside container helpers.** The generic helpers in the container table (`join`, `inspect`, `include?`, `==`, `hash`, `sort`, `uniq`) box `E` into `any` internally and switch on `String`. The compiler-emitted `rbUnbox` (`emit_generics.go` `emitBoxes`) gains `case *StrBuf: return v.str()`, but **only when `c.strMut` is non-empty**, so every other program's `rbUnbox` stays byte-identical. A helper that switches on `any(e)` without `rbUnbox` would miss the arm. It is therefore listed in the container table only after its own test against MRI on `Array[*StrBuf]`.

### 3.2 Prelude methods: who may take a snapshot (S1)

A prelude `%x{}` method with a `String` parameter receives `x.str()`. That is MRI-correct only if the method neither keeps the String past the call nor hands it back.
- **Keepers.** `StringIO.new(s)` (MRI's StringIO writes into s), `Exception#initialize`'s message, `Thread#name=`, `instance_variable_set`, `define_method`, `Struct` members, and `ObjectSpace`. An M value passed to one is an error.
- **Making the list complete mechanically.** A test (`TestStrBufKeepers`) builds the prelude against its stubs (decision 154's path, `go vet -tags rugaroo_prelude ./prelude/go`) with `-gcflags=-m`. Every `String` or `any` parameter reported as `leaking param: x` to the heap (not "to result") must be in `strKeepers` (error) or `strCopiers` (it copies, with a reason). Escape analysis over-reports, so the list errs toward errors: fail closed.
- **Ruby-bodied prelude and gem methods** are walked by the analysis like user code. An M value may enter one only as a parameter it only reads: it is not stored, returned, appended to, or passed on except to another such parameter. That parameter takes a snapshot. A method whose parameter would join M is an error: a prelude ivar or field cannot change its Go type, and a gem's lenient append on a copy (decisions 330, 405) would lose the append silently. **This departs from research §2 B ("or keeps decision 405's copy path")**: that path appends on a copy for any non-local argument, which for a shared String is exactly a lost append. Fail closed instead.

### 3.3 Methods that return their receiver or argument

MRI returns the object itself from:
- `to_s`, `to_str`, `itself`, `freeze`, `+@` (unfrozen), `-@` (frozen, not interned), `force_encoding`, `then`/`yield_self`'s block argument, `tap`;
- the append family (`<<`, `concat`, `append_as_bytes`, `replace`, `clear`);
- `Kernel#p(x)` with one argument;
- `String(x)` and `String.try_convert(x)` of a String.

On an M value, each is the edge `receiver -> result`, so the result is the `*StrBuf`. A snapshot here is silent loss: `t = buf.to_s; buf << "x"; puts t`.
- **Ruby-bodied ones** (`force_encoding` returns `self`) are found by the walk.
- **`%x{}` ones** come from `strSelfReturns`, which `scripts/gen-strbuf-selfreturns` generates. It runs MRI over every public instance method of String, Kernel and Object with sample arguments and records which return the receiver or an argument (`equal?`). It is committed, and a test fails when it is stale (pattern: `scripts/gen-encoding-fixes`).

A method that is neither in the table nor walked yields a plain String: a new object, as MRI's are. Sample arguments may miss a case that only returns self for some inputs (`+@` when unfrozen). The check mode (§5) is the second line.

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
3. **A stale snapshot kept by a reader.** A prelude method keeps the snapshot, or an S-cut value is held across a later append. S1 needs a non-keeping parameter (the `-m` keeper test). S2-S6 produce values MRI also makes new (a String method's result, a dup-frozen key, an interpolation). A self-returner is an edge, never a snapshot (§3.3).
4. **A self-returning method missing from the table.** Generated from MRI and tested for staleness (§3.3), and checked at run time in the check mode (below).
5. **A dynamic call with a plain String into an M parameter.** Code D.
6. **An override with a different flavor.** One place per override family (§2.3).
7. **Gem lenient paths.** The 330 rebinding append and 405's copy append: M may not enter appending gem code (code K).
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

Each slice lands green and is tested on its own. Sizes are working days for one person.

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

The total is about 4-5 weeks. That is in the research's 4-6 week range, and the walk will have follow-up bugs, as spinel's did.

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
