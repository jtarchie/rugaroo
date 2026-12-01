# Decision NNN

**Rule:** A String that user code appends to through an alias (`<<`, `concat`, `append_as_bytes`, `replace`, `clear`) where decisions 382 and 405 refuse the append is a `*StrBuf`, chosen by an alias analysis run only when the program would otherwise fail on that refusal: the String's whole alias class (every place that may hold it, and every place it may come from) is a `*StrBuf`, a plain String turns into one only where it is newly made, a `*StrBuf` is read as a plain String only where the reader cannot keep it, and any flow the analysis cannot follow is a compile error; each String that became mutable is a warning, `<<`/`concat` take an untyped argument converted when it runs, and a program that compiles without the analysis emits the same Go, except where an append decision 382 wrongly proved or the untyped retry hid now works or is a compile error.

*Status: phases A, B and C built on branch `strings/strbuf`. A: locals, parameters, returns, Array elements and Hash values, block parameters, `replace`/`clear`, frozen literals, the prelude and gem boundary. B: instance variables of objects and their attributes (`attr_reader`/`attr_writer`/`attr_accessor`, annotated or not), `String!?` as a nil pointer. C: decision 382's last name-judged fresh call, the type switch arms, the check mode, the stress lane, gem cases in `TestErrors`, docs and example 139. Typed callees from the type graph are left (§7). The spikes that led here are the evidence appendix, §9 to §11; §12 to §14 are each phase's measurements.*

**Mutable Strings shared by reference** (amends 58, 382, 405; 2026-11-30; spinel P9, #128). *See also decisions 150, 205, 332, 395, 455, 504, 526, 542.* The research is docs/research/shared-strings-2026-11.md (option B). `trB.patch` and `csvB.patch` there are the Go this design emits, measured at csv +3-7% (noise) and template −14% against today's rewrites.

Before this decision a String is `type String string`. `<<` compiles on a local proven unaliased (382) and through an out parameter (405). Everything else is a compile error:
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

`prelude/go/strbuf.go`. The pruner drops it from every program that names no `StrBuf`, as `unioncheck.go` (decision 542) is dropped.

```go
// StrBuf is a Ruby String appended to through an alias: shared by pointer, as MRI shares its String.
type StrBuf struct {
	b      []byte
	frozen bool
}
```

| method | body | notes |
|---|---|---|
| `str() String` | `String(unsafe.String(unsafe.SliceData(x.b), len(x.b)))` | Free. Bytes are only ever written past `len` (decision 332), so a snapshot never changes. |
| `app(t String) *StrBuf` | `if x.frozen { strBufFrozen(x) }; x.b = append(x.b, t...); return x` | Returns x, so `buf << a << b` chains. It must inline: research measured 2,554M against 2,144M instructions when it did not. |
| `appInt(i Integer) *StrBuf` | `rbUTF8Chr(i)` appended | MRI's codepoint append with its RangeErrors (`-1 out of char range`, `invalid codepoint 0xD800 in UTF-8`). |
| `replace(t String) *StrBuf` | frozen check, then `x.b = t[:len:len]` as a zero-copy slice of t's bytes | Never writes into the old array (§1.1). |
| `clear() *StrBuf` | frozen check, then `x.b = nil` | Never truncates in place (§1.1). |
| `freeze() *StrBuf` | sets `frozen` | |
| `uplus() *StrBuf` | x, or an unfrozen copy of a frozen x | `+s`. |
| `cloneStr() String` | a plain copy, frozen when x is | `s.clone`. |

- `strBufFrozen(x *StrBuf)` is `//go:noinline` and calls `rbFrozenErr(x.str())`: the out-of-line FrozenError path that lets `app` inline.
- Constructors: `rbStrBuf(s String)` copies s, for a new String (a literal, `+""`, `String.new`, `dup`, an interpolation); `&StrBuf{}` is `+""`.
- `rbStrBufView(s String)` is `&StrBuf{b: s's bytes[:len:len]}`. It is used for one thing only: the compared operand of a container reader (`rows.include?("a")`, `index`, `count`, `member?`, `find_index`, `rindex`), which reads it and drops it. No place ever holds a view (§2.4).
- A frozen literal (`frozen_string_literal: true`) that reaches a `*StrBuf` place is one package variable per site, `var rbLitBuf_N = &StrBuf{b: ..., frozen: true}`. As in MRI, every run of that line gives the same object, and appending to it raises FrozenError.
- Helpers: `rbStrBufOpt(*StrBuf) *String` (a nil-able one's snapshot or nil), `rbStrBufNN` (a nil-able receiver: MRI's NoMethodError on nil), `rbStrBufAny` (an ivar as `Kernel#inspect` reads it: the snapshot, or nil), `rbStrBufID` (`object_id` from the pointer), `rbNever` (`equal?` against anything that is not a mutable String).
- `rbAppendArg(a any) String` is the untyped argument of `<<` or `concat` (§8, question 1): a String, an Integer's codepoint (`rbUTF8Chr`), an object's `to_str`, a mutable String's bytes (a single-type `case`, dropped from programs without `StrBuf`), else `rbAs[String]`'s "no implicit conversion of X into String". It is used for user code's appends on any String, not only a mutable one; gem code keeps its lenient path (decisions 330, 405).

### 1.1 Do `replace` and `clear` fit the snapshot rule?

Yes, in this form. Decision 332's invariant is that no byte below the length of any String already handed out is ever written:
- `clear` as `x.b = x.b[:0]` would let the next append overwrite bytes that live snapshots cover; `x.b = nil` keeps the old array for those snapshots, and the next append starts a new one.
- `replace(t)` installs t's bytes with cap = len, so the next append copies first.

`setbyte`, `[]=`, `insert`, `prepend` and the bang methods write below the length. They stay compile errors on a `*StrBuf` (decisions 136 and 395). Making them work needs copy-on-write, which is out of scope.

## 2. Which Strings become `*StrBuf`

### 2.1 Trigger: only a program that fails today

The analysis runs only when a compile ends in an **append refusal**, a compile error marked as a proof error (no untyped retry may hide it) that names its receiver:
- decision 382's refusal of a local (`expr_strappend.go`);
- decision 405's refusal of a local passed to an out parameter;
- decision 405's refusal of an argument to an out parameter that is not a local (`render_list(page.out, items)`, `fill(@out)`): its argument is the seed (`outArgRefused`);
- the immutable-String error for an append-family call on any other receiver (`strAppendRefused`): an ivar (`@out << x`), an element (`rows[0] << x`), a call's value (`make.out << x`, `(c ? a : b) << x`), a nil-able local. Before this decision that error was not a proof error, so the untyped-locals retry (`searchLocals`) could hide it: `rows = [+"a"]; rows[0] << "x"` compiled and raised NoMethodError when the line ran. It is now a proof error, so such a program either works or is a compile error (§8, question 10). A class variable, a global, a constant or `self` as the receiver keeps today's error unmarked.

A program that compiles today never refuses an append, so it never reaches the analysis and its Go is byte-identical by construction. The two exceptions are deliberate: the hidden refusal above, and decision 382's proof of a "fresh" call, which judged a call by its name. `def strip = @s; x = k.strip; x << "b"` appended to a copy and lost the append; `x = h.delete(:k)` (Hash#delete returns the stored value) and `t = s.capitalize` (MRI's `"".capitalize` is the receiver itself) did the same. A call on a typed receiver counts as a new String now only if it resolves to the prelude's String method (or Array's `join`, `*`, `inspect`, or another prelude class's `inspect`) whose name and argument count are not in MRI's kept-receiver table (§3.3), or to a user method every return value of which is a String literal or interpolation (`def inspect = "foo"`) (`freshCallee`). Those programs now refuse the append, and so reach the analysis. A call on an untyped or union receiver, whose dispatch may reach any class's method of the name, is a new String only if no user or gem method of that name returns anything but a String literal or interpolation, no class in the program has a `method_missing` (OpenStruct's returns what it stores), and the name is not `delete` (`anyCalleeFresh`). The rule is program-wide by name, so the 382 proof does not move between passes as a receiver's type does. gen-compare found no program in the corpus whose Go changed (§12, §14).

**The retry.** Decision 382's proof needs types (it runs only on a String-typed local, and asks whether a callee's parameter is an out parameter), so the seeds cannot all be found from syntax before a compile: a syntactic scan cannot tell `rows << x` on an Array from an append, and seeding a local 382 would have proven spreads the class into returns and arguments that then fail closed (a `to_s` that returns it is code P). Instead:
1. The first compile runs as before and notes the receiver of every append it refuses, in any pass.
2. If it fails on a refused append, a second compile runs with those receivers as seeds. It is a **collecting** compile: a refused append on a receiver that is not a seed is noted and the compile goes on, with the receiver standing in for the call, so one compile finds every other refusal. If it noted none, its output is the result.
3. If it noted any, a third, plain compile runs with every seed: a collecting compile never decides the result, since a refusal it noted in a typing attempt that a plain compile would discard must not fail the program. A refusal in the third is the program's compile error.

So a program pays at most three compiles: two when the first found every alias class (`bm_csv_build`), three when the first stopped before reaching the others (`testdata/run/strbuf_output.rb`, `testdata/test/strbuf_test.rb`). A mutable-String compile keeps no inference cache; the output cache still answers it.

### 2.2 Verdict for each receiver kind

A **place** is a node of the analysis: a local (every parameter is its local), a method's return, a method's yield position, or a container's **element path** `K/e` (an Array's element, a Hash's value) for a place K holding the container.

| refused receiver | now |
|---|---|
| local, 382's "stored or passed before its last append", "assigned a String that something else may hold" with a followable source, "the value of `s <<` is stored", "freeze may keep" | seed |
| local appended to inside a block that may run after its call returns (lambda, proc, `define_method`) | seed: a Go closure captures the variable, so the pointer is shared |
| local captured by `Thread.new`, `Ractor.new`, `Fiber.new`, ... | error (§4 T) |
| block parameter over an element (`each`, `each_with_index`, `each_with_object`'s memo, `map`, ...) | seed: the receiver's element path |
| parameter of an instance method, a block, a class method, `initialize` (bound from `X.new(...)`); 405's "stored or passed" in the callee | seed: the parameter's place |
| element read (`rows[0] << x`, `rows.last << x`, `h[:k] << x`, `rows.delete_at(0)`) | seed: the element path |
| computed receiver (`(c ? a : b) << x`) | seed: each arm's places |
| a user method's value (`build << x`) | seed: the method's return place |
| an ivar of an object (`@x << x`), in an instance method of a class or a module | seed: the ivar's place (§2.3) |
| an attribute (`obj.name << x`) of `attr_reader`/`attr_accessor`, or a user reader | seed: the call's value, bound to the reader, whose return is the ivar |
| an ivar of a class object, of main, or of a block whose self the walk does not know (`instance_eval`, `define_method`, `Class.new`) | error O (the ivar is not followed) |
| a Struct member | error O: the analysis does not follow where the String comes from |
| constant, global, class variable | today's error |
| a union or untyped receiver | unchanged (decisions 150, 542, dyn) |

### 2.3 The analysis: one alias class

`String!` names the flavor in messages and in this text. It is not a member of the type graph's lattice (decision 504): keeping it out guarantees no other slot's type moves, and the spike found that a round which saw it mistyped the method's other parameters (§9.8). The analysis is `internal/compiler/strflow.go`, a walk of the syntax of every user file run before `link`:

1. **Edges.** Every value moved into a place adds the edge `origin -> place`: an assignment, an argument into the parameter of every user method of the call's name (a class object's `new` binds `initialize`'s), a value into a return, `yield` into the yield position a block given to the method reads, a store into a container (`<<`, `push`, `[]=`, a literal), a read from one (`[]`, `first`, `fetch`, `delete_at`, ...), a self-returning call (§3.3). A container moved from place A to place B unifies `A/e` and `B/e` (union-find): both names hold one Array. Anything else is an **opaque** origin: a constant, a global, an ivar, an attribute, a library call's value that is not a new String.
2. **Fresh sites** are the allocation sites decision 382 calls fresh (§2.5).
3. **Close.** The class is the seeds' connected component over the edges, both directions: every place a seed's String may reach, and every place it may have come from, and theirs, until nothing changes. A class this closed has no wrap cut: every origin of every place in it is a fresh site or a compile error.
4. **Check.** In the class, an opaque origin is error O, a local used inside a thread block is error T, and a parameter of a method that `send`/`method(:name)` names is error D.

Codegen then reads the fresh sites (built as `*StrBuf`, W1), the parameters to type `*StrBuf`, and the container parameters whose element type becomes `Array[String!]`. Everything else is typed forward by codegen as usual: a local by its assignment, a return by `probe`, an open container by its stores. **`coerce` is the one point where a flavor may change**, and it refuses every change that is not an S cut (§2.4): a plain String into a `*StrBuf` place, a `*StrBuf` into a plain String, untyped, a union or a tuple place. Only the analysis's fresh sites and parameters introduce a `*StrBuf`; so a flow the walk missed, or a join it narrowed away wrongly, leaves a plain String meeting a `*StrBuf` at `coerce`, or an append on a plain String that decision 382 refuses: a compile error, never a copy. The analysis's precision decides which programs compile; `coerce` decides that none that compiles loses an append.

**Callees are joined by name, narrowed by what the syntax says of the receiver.** A call the walk meets before the body of a def it binds to (`def list = render(@out)` above `def render(buf)`) is bound again once the walk has that def's parameters, keywords and yields (`bindEarly`). A receiverless call or one on `self` joins every user method of its name (a top-level def answers no other receiver: it is private). A call on any other receiver is bound after the walk, when its receiver's origins are known: a literal is of its class, `C.new` of C, a constant of its class object; the locals, parameters and elements they flow through carry the classes along. The call then joins the user methods those classes reach (by the superclasses and `include`d modules the syntax names), and every user method of the name when any origin is something else. A call bound this way is bound again when a later binding widens its receiver's classes. Its library value (a container's element, an opaque value) joins the call's value unless every class it may be is a program class whose ancestry defines the method. `C.new` binds C's nearest `initialize`. An override and the method it overrides share one flavor per parameter and return (one Go signature).

**Instance variables (phase B).** An ivar is a place per class or module and name (`Owner#@x`, Owner the last segment of the class whose body holds the def), so one class's `@out` is not another's. `joinIvars` joins the places of one name across a class, its superclasses and the modules they include (any class whose syntactic ancestry holds both): a subclass reading its parent's ivar, or a module's method appending to its includer's, reads one field. Every Prism ivar node is followed: a read (also the seed of an append on it), a write, `||=` and `&&=` (an edge from the value), `+=` and the other operators (a fresh String, as a local's), `<<=` (the String it holds), and a target of a multiple assignment. An ivar the walk cannot tie to an instance of a class (in a class body, `def self.x`, `class << self`, a top-level def, or a block whose self is unknown: `instance_eval`/`instance_exec`/`class_eval`/`module_eval` and their `_exec`s, `define_method`, `define_singleton_method`, `Class.new`/`Module.new`/`Struct.new`/`Data.new` with a block) is its own place with no owner, and refused if the class reaches it.

**Attributes.** `attr_reader`, `attr_writer`, `attr_accessor` and `attr` declare the defs the compiler synthesizes for them (`addModuleAttr`): a reader returning the ivar and a writer `x=(x)` storing its parameter, keyed like the compiler's (a def's key carries its name, since one `attr_accessor :a, :b`'s defs share a location). Calls to them bind as to any user method. `o.x = v`'s value is v. `o.x += v` (and every operator but `<<`) is a call of the reader, then of the writer with a fresh String made at the operator (codegen's `genOpAssignAttr` wraps it there); `o.x ||= v` and `o.x &&= v` pass v to the writer. `o.send(:x, ...)`, `public_send` and `__send__` with a literal name on a receiver other than self are the call `o.x(...)`, which is how codegen compiles them.

**Calls on self.** A receiverless call or one on `self` inside an instance method of K joins the user methods of its name that an object of K or of a subclass may run: K's ancestry, a subclass's override, a module a subclass includes, and the top-level defs. Inside a class method, a class body or top-level code it still joins every method of the name. A self call bound to user methods has no library value.

**Methods the runtime calls with a fixed Go signature.** A user `to_s`, `inspect`, `message`, `to_str`, `hash`, `<=>`, `==` or `each` is called by the runtime through a Go interface whose signature has a plain String. A `*StrBuf` into its return or parameter is error P: a snapshot there would be silent loss (`t = obj.to_s; obj.add("x"); t`).

**Dynamic reach.** A method with a mutable parameter that a dynamic call can reach would get a plain String there. Three paths refuse it as code D: `send`/`public_send`/`method` on self naming it (the walk; on another receiver the call is compiled as a typed call, whose argument `coerce` checks, or through a dispatcher), an untyped receiver's dispatcher (`dynArg`, raised at the method's definition), and a class object's `new` over an `initialize` with a mutable parameter (its parameters are typed `*StrBuf` too, so a dispatcher reaching it refuses). The last is coarse: an untyped `.new` anywhere in the program refuses every `initialize` with a mutable parameter, since the dispatcher covers every class.

### 2.4 The cuts: where a flavor may change

- **W1, wrap: String into `String!`**, only at a fresh site, which allocates a `*StrBuf` (§2.5). There is no other wrap. A view (a second object over a String's bytes) differs from MRI in everything but the bytes: `equal?`, `freeze` and `object_id` through it were wrong in the spike (§9.2). The one `rbStrBufView` left is a container reader's compare operand (§1), which no place holds.
- **S, snapshot: `String!` into String**, `x.str()`, only where the reader can neither keep, return nor append to the value:
  - **(S1)** the String arguments of a prelude method MRI's table does not list as keeping them, on the allow list, or of a gem method the walk proves only reads them (§3.2);
  - **(S2)** the receiver of a String method that does not return or keep it (§3.3);
  - **(S3)** an interpolation part;
  - **(S4)** a Hash key (MRI dups and freezes it);
  - **(S5)** an operand of `==`, `<=>`, `eql?`, `hash`, `=~`, `match?`, `start_with?`, `include?`;
  - **(S6)** `puts`/`print`/`p`/`pp`/`warn`/`format`/`printf` arguments, and minitest's assertions (never `assert_same`: two snapshots of two empty buffers share a nil data pointer; tests compare identity with `assert buf.equal?(x)`, a pointer compare);
  - **(S7)** `inspect` reflection.

**An S cut is a late read.** MRI passes the object and reads its bytes when the reader runs, after every operand is evaluated. So at an S cut the operand is held as its pointer, every other operand of the same call, interpolation or Hash literal is evaluated in order into a temporary (the ones before the mutable String too, so no call runs out of order), and only then is the snapshot taken. These printed something other than MRI before the rule: `puts t, s << "x"`, `format("%s %s", t, s << "y")`, `t.include?(s << "b")`, `t == (s << "c")`, `"#{t}#{s << "y"}#{t}"`, `{ t => (s << "x").size }.keys` (MRI copies a key when the Hash is built, after the literal's last pair ran).

At an S cut a `String!?` (a nil-able `*StrBuf`) is nil or its snapshot: `rbStrBufOpt` where the reader takes `String?`.

`TStrBuf` is a sealed `Type` member (decision 119): Go type `*StrBuf`, Ruby class String. No `typeEq(x.typ, String)` path takes it by accident. Every type switch has an arm for it: a String for `is_a?`, `case/when` (compared by `isA`, not a Go type switch that would box it), `case/in` and its binding, `a, b = buf` (the first target) and `|a, *rest|` (no splat); a leaf in the predicates over a type tree; a member `unionOf` keeps, so that with nil it is `String!?` and with anything else a union that `coerce` refuses as code U; codes U, D and X in the conversions. 19 arms stay an internal error, a `strBufInternal` panic no recover swallows (the type graph's lookups rethrow it): the type graph's 7, `encodeType` and `resolveUnion` (the graph, the inference cache and RBS never see the flavor), `methodExprType`, `staticStruct`, `hasForwarder`, `boundInfo`, `genRespondTo`, `sendOnClasses`, `recvClasses`, `genClassOf`, `genDataWith` (`strBufCall` takes every call on a mutable receiver first, so a method lookup on one never runs) and `patDeconstruct` (`patShape` refuses first). None was reached by the probes, the suite or the stress lane (§14).

### 2.5 Allocation sites (W1)

A fresh site in the class is built as a `*StrBuf`:
- a String literal: `rbStrBuf` (a copy, as MRI makes a new String per evaluation); a frozen literal under `frozen_string_literal: true` is one frozen package variable per site;
- `+"lit"` and `+""`: `&StrBuf{}` for the empty one;
- `String.new` (with or without `capacity:`), `String.new(s)`;
- an interpolation;
- `format`/`sprintf`, and the calls that always return a new String (decision 382's list: `dup`, `+`, `*`, `%`, `join`, `gsub`, `upcase`, `center`, ...), checked by the resolved callee (`freshCallee`, §2.1): a call named like one that resolves to a user or gem method, Hash#delete, or `capitalize` is not a fresh site, and codegen refuses it with error O;
- `s += x` on a place in the class: `rbStrBuf(s.str() + x)`, a new object, as MRI's `+=` rebinds and aliases keep the old one.

`+s` of a String already in the class is s itself when unfrozen and a copy when frozen (`uplus`).

### 2.6 Forward types

- **Parameters.** Every parameter place in the class is `*StrBuf`, set after `link` resolves signatures (never in an inference round). A parameter whose element path is in the class (`def decorate(rows) = rows.each { |r| r << ";" }`) has its `Array[String]` (inferred or annotated) become `Array[String!]`. An annotated `#: (String)` parameter still says String; the flavor is the compiler's choice. A 405 out-parameter method's parameter in the class stops being `rbStrOut`: the callee takes `*StrBuf`, with no prologue copy and no deferred write-back (csvB's `rb_AddField`).
- **Elements.** `Array[String!]` is `*Array[*StrBuf]` and a Hash's values `*Hash[K, *StrBuf]`; a block parameter over one is `*StrBuf` through `Array_Each[*StrBuf]`. Go compiles one GC-shape instantiation for all pointer type arguments, so no new generic code is instantiated. A mutable String may be a type argument only as an Array's E or a Hash's V, checked where a class type is rendered (`goType`): `Hash[String!, V]` from an open literal's store, a Set, a Range or a method's own type parameter would hash or keep the pointer, and are a compile error. S4 snapshots every key: K-typed arguments, Hash literals, and the open-literal evidence.
- **nil.** `String!?` is `*StrBuf` itself with nil its nil, as decision 360's leaf `C?` is `*C`: no box on a store, nothing to open on a read. A generic `V?` bound to `*StrBuf` (`h[k]`, `first`, `find`) is Go's `**StrBuf`, opened with `rbFlatNil` (`genericOpt`, `boxedLeafOpt`). A call on a `String!?` opens it with MRI's NoMethodError for nil (`rbStrBufNN`). nil fits `String!?` and never a bare `String!` (`fits`): nil into a bare `*StrBuf` place is refused.
- **Unions, tuples.** A place in the class may only be String or `String?`. A union holding `String!` with another non-nil member, or a tuple holding it, is error U.
- **Ivars.** An ivar is typed forward by `discoverIvars` from its writes, as a local is: a fresh site the analysis chose is a `*StrBuf`, so the field is `*StrBuf` (`String!?` when nil is written too, or the ivar is declared nil-able). An annotated ivar or attribute the analysis put in the class (`# @rbs @x: String`, `@x = v #: String`, `attr_accessor :x #: String`) takes the flavor (`strIvarType`, `strAttrTypes` after `link`), and so does `Array[String]`'s element or `Hash[K, String]`'s value of one whose container's elements are in the class: `#: String` says String, the representation is the compiler's, as for a parameter. The type graph never sees the flavor: it reads an ivar's declared type through `strPlain` (§2.3). `Kernel#inspect` reads the field's snapshot when it runs (`rbStrBufAny` in `_Ivars`, S7); `instance_variable_set` and Marshal's load convert to the field's Go type, so a plain String raises TypeError there; the walk refuses both before that (code D). `@s += x` on a mutable ivar is a fresh site at the operator, as a local's is; `@s <<= x` keeps today's error. A `String!?` where a `String!` is taken (an attribute's `||=` hands its writer the reader's value) is decision 20's possibly-nil error, and under `--nil-check=runtime` the run-time check, as for a plain `String?`. A `*StrBuf` stored in an ivar the analysis did not put in the class is still the phase A error (`strIvarStore`): an internal inconsistency, not a supported flow. An ivar never written before it is read has the zero value, a nil pointer, as an object or Array ivar has on main: MRI's nil is a NoMethodError where the program uses it (main reads `""` for a plain String ivar; neither is silent loss of an append).
- **Annotated locals.** `rows = [] #: Array[String]` whose elements are in the class is `Array[String!]`, and `x = v #: String` whose local is is `String!` (`strLocalType`), as for an ivar. `s += x` on a local in the class is a fresh site wrapped where the operator runs, not decision 382's append, so a later alias of the new String shares it.
- **382 and 405 outside the class are unchanged.** A local or out parameter the class does not reach keeps `rbStrAppend`, `rbBuf_` and `rbStrOut` exactly as before.

## 3. Boundaries

### 3.1 Inside the program

| where a `*StrBuf` goes | code |
|---|---|
| a user place | it is in the class, so the pointer passes |
| `puts`/`p`/`print`/interpolation/`format` (S3, S6) | `x.str()`, late |
| a String method call on it (S2) | `String.M(x.str(), ...)`, late; refused if MRI's table says the method returns or keeps the receiver |
| `==`, `eql?`, `hash`, `<=>` (S5) | on `x.str()` |
| `equal?` | both mutable: `x == y` (pointer). One mutable and one not: `false`. |
| `object_id` | from the pointer |
| `frozen?` / `freeze` | the flag |
| Hash key (S4) | `x.str()` when the Hash is built: MRI's dup+freeze. A frozen key keeps a snapshot where MRI keeps the object, so `h.keys[0].equal?(buf)` differs (accepted, §8 question 7). |
| `dup` / `clone` | a plain copy (`clone` keeps `frozen`); a fresh site when the copy is appended to |
| a container method on `Array[String!]`/`Hash[_, String!]` | only the methods in the container table (§3.4), else error C |
| `untyped`, a union, a dynamic call's argument, a dyn wrapper's parameter | error D. A `*StrBuf` is never boxed into a Ruby-level `any`: with the pointer let in on purpose, 9 of 33 reads were silently wrong (type switches with a `case String:` arm, §10.5), and no interface on `*StrBuf` reaches them. |
| gem code | only as an argument the gem method provably only reads (§3.2); a call on a mutable String inside gem code, or a gem passing a plain String into a mutable parameter, is a compile error |

The compiler-emitted `rbUnbox` gets a `case *StrBuf: return v.str()` arm only in a program with mutable Strings, so that container helpers which box `E` into `any` (`join`, `inspect`, `include?`, `==`) read the bytes; every other program's `rbUnbox` is byte-identical.

### 3.2 Library methods: who may take a snapshot (S1)

A prelude or gem method's String parameter receives `x.str()` only if the method neither keeps the String past the call nor hands it back:
1. **MRI's table refuses first.** `scripts/gen-strbuf-selfreturns` (§3.3) also records which methods keep or return an *argument* (`partition`, `rpartition`, `clamp`, `upto`, `each_line`, `gsub`, ...): those refuse.
2. **A prelude method** takes a snapshot only on the allow list (String, Symbol, Integer, Float, Regexp, MatchData and Comparable methods other than `initialize`/`new`; Kernel's printing and converting functions; minitest's assertions but `assert_same`). The prelude's Ruby bodies are rugaroo's, not MRI's, so the walk below may refuse there and never permit. Go escape analysis does not decide this: it answers whether the bytes outlive the call, and the question is whether MRI keeps the object (§10.2).
3. **A gem method** takes a snapshot where `internal/compiler/strwalk.go` proves the parameter only read: not stored, returned, appended to, passed on except to another such parameter, read in a block only on the parameter itself or a literal, and the same for every override of a self call. A rest parameter's elements and a container argument are not covered by a String parameter's proof and refuse.
4. Anything else into a library method is a compile error at the user's call (code K or the flow-not-followed text); the rewrite is `.dup`.

**The gem seam stays** (§11): gem methods are not treated as user methods. Lifting it for kramdown and liquid gained no program, lost one, and moved 15 of 26 errors from the user's line into the gem. With mutable Strings in the program, a gem method that does not compile for one is a compile error, never decision 205's stub that raises NotImplementedError when it runs.

### 3.3 Methods that return their receiver or argument

MRI returns the object itself from `to_s`, `to_str`, `itself`, `freeze`, `+@` (unfrozen), `-@`, `force_encoding`, `then`/`yield_self`'s block argument, `tap`, the append family, `Kernel#p(x)` with one argument, and `String(x)` of a String. On a mutable String each is the edge `receiver -> value`, so the value is the `*StrBuf`; a snapshot there would be silent loss (`t = buf.to_s; buf << "x"; puts t`). `p(buf)`'s value is the pointer.

`scripts/gen-strbuf-selfreturns` runs MRI over 582 public methods of String, Symbol, Integer, Float, Regexp and MatchData with sample arguments, blockless and on an unfrozen receiver, and writes `internal/compiler/strbuf_selfreturns.go`: `strRecvKept` (the value is or holds the receiver: 88 entries, keyed by name and argument count) and `strArgKept` (the value is or holds an argument: 18). `TestStrBufSelfReturns` fails when it is stale. Every path that compiles a String method on a mutable receiver asks it (`strBufCall`, `genMethodCall0` for `map(&:capitalize)`), and so does decision 382's fresh check. The probe samples, so a method that returns its receiver only for an input no sample has is missed; the stress lane (§5), which compares whole programs with MRI, is the second line (the run-time assertion designed for the check mode was not built: §5).

### 3.4 The container table

The methods on `Array[String!]` or `Hash[K, String!]` that the analysis follows and the generated code supports: `<<`, `push`, `unshift`, `insert`, `[]`, `[]=`, `first`, `last`, `fetch`, `pop`, `shift`, `at`, `dig`, `delete`, `delete_at`, `slice`, `take`, `drop`, `reverse`, `compact` (an `Array[String!?]`'s is `rbCompactNil`, the same pointers), `each`, `each_with_index`, `each_index`, `reverse_each`, `each_with_object`, `map`, `select`, `filter`, `reject`, `find`, `detect`, `any?`, `all?`, `none?`, `size`, `length`, `empty?`, `count`, `sum`, `dup`, `concat`, `+`, `clear`, `join`, `inspect`, `to_s`, `include?`, `index`, `==`, `freeze`, `frozen?`, `equal?`, `nil?`, and for a Hash `store`, `each_value`, `values`, `key?`, `keys`, `each_key`, `each_pair`. Anything else on such a container is error C until it is added with its own test (`zip`, `sort`, `sort_by`, `uniq`, `group_by`, `partition`, `each_slice`, `flat_map`, Set).

## 4. Fail closed: what stays a compile error

Every error says what was appended to through an alias, the flow that stops it, and a rewrite.

| code | the flow | text (abridged) |
|---|---|---|
| D | a mutable String into untyped or a union; a method with a mutable parameter that `send`/`method(:x)` names, that an untyped receiver's dispatcher reaches, or whose class object's `new` a dispatcher reaches | "a mutable String ... reaches an untyped value here, which rugaroo does not follow; pass a copy (`.dup`) or annotate the value" / "`add` has a mutable String parameter and is called dynamically on line L" / "`A#add` has a mutable String parameter ..., and it is called on an untyped receiver, where a plain String would arrive" |
| O | an origin of the class the analysis cannot follow: a constant, a global, an ivar, an attribute, a Struct member, a library call's value that is not a new String (a user method `strip`, `o.b`), the receiver itself | "`t` is appended to through an alias on line L, so rugaroo shares it as a mutable String (decision NNN), but it may hold the String from `BUF` on line L, which something else may still hold; start it fresh (`+\"\"`, `String.new`, or `BUF.dup`)" / "rugaroo does not follow where the String `o.name` comes from" |
| K | a mutable String into a library method that keeps, returns or may change it | "a String appended to through an alias (decision NNN) reaches `SbGem::Box#keep`'s parameter `s`, which may keep, return or change it (line 25: `s` is stored, returned or passed on); pass a copy (`.dup`)"; a call on it inside gem code: "reaches a call of upcase in gem code (Sbg.call_name), which takes a mutable String only as an argument it reads" |
| C | a container of mutable Strings to a method outside §3.4 | "undefined method zip for Array: its Strings are appended to through an alias (decision NNN), and mutable Strings do not support zip on their container yet" |
| U | `String!` in a union with a non-nil member, a tuple, a Set, a Hash key, a generic type parameter | "is held in [String!, Integer] here, which mutable Strings do not support yet; keep the String in its own variable" / "branches have incompatible types String! and Integer" |
| P | a mutable String into the value of a user `to_s`, `inspect`, `message`, `to_str`, `hash`, `<=>`, `==` or `each` | "reaches the value of `Pg#to_s` here, and the runtime calls `to_s` expecting a plain String; return a copy (`.dup`)" |
| T | a place in the class used by a block that may run on another thread | "it is shared with a block that may run on another thread (line L); build a String per thread and join them" |
| I | a mutable String as the receiver of a String method with a block, of one MRI says keeps or returns it (`each_char` without a block, `"".capitalize`), or of `setbyte`, `[]=`, `insert`, `prepend` and the bang methods | "undefined method each_char for String: the String is appended to through an alias (decision NNN), and each_char keeps or changes the String itself, which mutable Strings do not support yet; call it on a copy (`.dup`)" |
| X | any other flavor change `coerce` meets | "mutable String flow not followed: <from> -> <to> (decision NNN)" |
| O (ivar) | an ivar of a class object, of main, or of a block whose self the walk does not know, in the class | "`@log` is an instance variable of a class object, of main or of a block's self (instance_eval, define_method, Class.new), which rugaroo does not follow; keep the String in an instance variable of an object, or in a local" |
| D (ivar) | an ivar in the class that `instance_variable_get`, `instance_variable_set` or `remove_instance_variable` names, directly or through `send`/`public_send`/`__send__`, or any such call whose ivar name is not a literal; any `send`, `public_send`, `__send__`, `method` or `public_method` whose method name is not a literal, and `Marshal.load`/`restore` (each may set or read every ivar); a reader of a mutable ivar that an untyped receiver's dispatcher reaches | "it is held in `@out`, which instance_variable_get reads or writes by name here, where rugaroo does not follow it; call the attribute instead" / "`Pg#out` answers a mutable String ..., and it is called on an untyped receiver" |
| T (ivar) | an ivar in the class in a program with any block that may run on another thread: a block given to `new`, `start`, `fork`, `timeout`, `push` or `async` on `Thread`, `Ractor`, `Fiber`, `Timeout`, `Enumerator`, or on any `A::B` constant path (`sfThreadConst`), anywhere in the program | "it is held in `@out`, which a block that may run on another thread (line L) can reach" |

Each String that becomes mutable is one warning per allocation site:

```
warning: bm_csv_build.rb:16: `+""` is a mutable String (*StrBuf): appended to through `r` (decision NNN)
```

## 5. Silent loss: how each way is ruled out

A lost append is a program that compiles and prints something other than MRI. The ways it could happen, and what rules each out:

1. **A missed source** (a plain String held elsewhere enters the class). `coerce` turns a plain String into a `*StrBuf` only at a fresh site; the closed class puts every origin in the class, so an opaque one is error O.
2. **A missed sink** (a `*StrBuf` reaches a plain String place, read stale after a later append). `coerce` turns one into a plain String only at an S cut.
3. **A stale snapshot kept by a reader.** S1 needs MRI's table, the allow list, or the walk of a gem body. S2 to S6 produce values MRI also makes new. A self-returner is an edge, never a snapshot.
4. **A snapshot taken early.** Every S cut is a late read (§2.4).
5. **A self-returning method missing from the table.** Generated from MRI and tested for staleness; the stress lane runs every appended String through these calls against MRI.
6. **A dynamic call with a plain String into a mutable parameter.** Code D, by name for `send`/`method`, and at every dispatcher and class-object `new`.
7. **An override with a different flavor.** An override and its parent share each parameter's and the return's place, so they are mutable together. A call bound to fewer methods than it may run (§2.3) leaves a plain String meeting a `*StrBuf` at `coerce`: an error, not a loss.
8. **Gem lenient paths.** A mutable String enters gem code only as a proven-read argument; a refusal inside gem code is a compile error, not decision 205's stub.
9. **A container of mutable Strings into a reader proven for a String**, or a rest parameter's elements: refused unless on the allow list.
10. **Container conversions** (`rbAs`, decision 526's copies, `Array[String]` from `Array[String!]`). `TStrBuf` has none, so they are code X.
11. **Threads.** Code T.
12. **Iterating while appending.** Code I.
13. **A stale 382 verdict.** Inside the class, the class wins: no `rbBuf_` is declared and appends are `.app`.
14. **The graph moving after the analysis.** The analysis is syntactic and runs before `link`; `coerce` checks the final types.
15. **Reflection** (`instance_variable_get`/`set`, `Marshal`, `ObjectSpace`, `define_method`): opaque or refused. An ivar in the class that `instance_variable_get/set` may name is code D; `instance_variable_set`, `remove_instance_variable` and Marshal's load reach the field through `_IvarSet`, which raises TypeError for a plain String. `Kernel#inspect` reads the snapshot when it runs.
16. **A fresh call that is not one.** Decided by the resolved callee and MRI's table (§2.5), in decision 382's proof and at W1.
17. **An ivar reached from another thread.** A thread block can reach an object's ivar through any call, which the syntax does not bound: an ivar in the class in a program with any thread block is code T.
18. **An ivar written on an object the walk does not know.** Ivars of class objects, main, and blocks whose self is unknown have no owner: refused (O).

**Debugging.** `RUGAROO_STRBUF_WHY=1` prints, with an O or D error, the alias path from the refused place back to the append that seeded it. `RUGAROO_STRBUF_REPORT=file` writes the walk's answer for every String or untyped parameter of the library methods compiled in, and each library callee a mutable String reached (§10).

**Check mode: `RUGAROO_STRBUF_CHECK=1`** (or `=path`; `internal/compiler/strcheck.go`). A diagnostic setting, so the output cache is bypassed. For the compile whose Go is the result it writes: one line per place in the class with its kind, the append that brought it in, and whether the emitted Go agrees (`agree`/`DISAGREE`): a fresh site must have been built as a `*StrBuf` (or already be one, a container's element the walk could not type), a parameter typed `*StrBuf`, a return and an ivar holding one; a local or an element is typed forward, so it is checked by its appends instead: an append on any node the walk keyed to a place in the class that compiled to decision 382's `rbStrAppend` or 405's `rbStrOut` is a `DISAGREE` line. Then the snapshots taken, counted by the function that took them (the cut kinds), and a total. **Designed and not built:** the run-time assertion under a `rugaroo_strbuf_check` build tag that an S2 call's value is not its receiver's snapshot. A Go String method may hand back bytes that share the snapshot's (`strip` with nothing to strip returns its input), which is a new String in MRI's terms, so a pointer compare cannot tell "returned the receiver" from "returned equal bytes"; and one generated file has no second file a build tag could select. MRI's table (§3.3) decides it at compile time, and the stress lane below compares whole programs with MRI.

**Stress lane: `RUGAROO_STRBUF_ALL=1`.** Every receiver user code appends to as a plain String (decision 382's proven local, 405's out parameter and the callee's own appends) is noted as a seed, and a compile that succeeds with new notes runs again with them (`strNoteAll`, `compileFresh`), so every appended String is a `*StrBuf` and the boundary code runs wherever the suite appends. It is part of both cache keys. A program under it must print what MRI prints or fail to compile; a compile error is counted, not failed. §14 has the counts.

## 6. Tests

- `testdata/test/strbuf_test.rb` (`module StrbufTests`, helpers prefixed `strbuf_`) against MRI by the trace oracle: aliases, the append's value kept, elements (block parameter, index, local), rows built, a parameter appended to and seen, a container parameter, a returned parameter appended to, Hash keys and values, `freeze`, `dup`, identity, `+=`, `replace`/`clear`, a lambda, `concat` of itself, a codepoint, interpolation, later arguments that append, untyped append arguments (codepoint, RangeError, TypeError), a Hash literal's key copied when built, an element deleted and appended to, a computed receiver, `new` binding `initialize`.
- `testdata/test/strbuf_frozen_test.rb`: a frozen literal appended to through an alias raises FrozenError.
- `testdata/test/strbuf_test.rb` also has phase B's `test_ivar`, `test_attr_into_out_param`, `test_attr_writer` (with `+=` on the attribute), `test_two_objects_share` (with `dup` of the holder), `test_nil_ivar`, `test_returned_then_appended_ivar`.
- `testdata/run/strbuf_ivar_output.rb`: 49 ivar and attribute cases, each a program of its own wrapped in a method (sharing, `dup`/`clone`/`freeze` of the holder, late reads in one expression, reassignment to a plain String, Hash keys, nil, lazy `||=`, inheritance, modules, multiple assignment, writers, `+=` on an attribute, blocks, constructors, frozen literals, `==`/`hash`, annotated attributes and ivars, Array and Hash ivars, `send`, union receivers, overrides, `alias_method`, self-concat, `inspect`), and phase A's four ivar refusals that now compile.
- `testdata/run/strbuf_output.rb`: 110 cases from the spikes' attack corpus and phase A, each printing what MRI prints, plus `strbuf_frozen_output.rb` (exits 1 on FrozenError), `strbuf_gem_output.rb` (a fixture gem's proven readers), `strbuf_gem_kramdown_output.rb` and `strbuf_gem_liquid_output.rb` (the `.dup` forms the seam asks for; `# trace:`).
- `testdata/errors/strbuf.txtar`: a case per fail-closed code (D: untyped value, dynamic call, `send`-named parameter, dispatcher, `instance_variable_get` and a computed `instance_variable_set` naming a mutable ivar, a dispatcher reaching a mutable reader; O: constant, global, Struct member, an ivar of a class object, a singleton attribute, an ivar from a constant; K: StringIO, exception message, annotated signature; C: `sort`, `zip`; U: tuple, union, Set member, a Method object; P: `to_s`; T: thread, a thread reaching an ivar; I: `each_char` with and without a block, `gsub` with a block, `tap`, `clamp`, `capitalize`, `setbyte`; `instance_eval`, a class variable and `o.x <<= v` keep today's errors) and a warnings-only case. `testdata/errors/strings.txtar` keeps decision 382's cases that compile now as `# warning:` twins.
- `TestStrBufSelfReturns`: MRI's table is current.
- Phase C: `testdata/errors/strings.txtar`'s `shovel_fresh_name_*` (an untyped or union receiver's `strip` reaching a user method that keeps its String, `method_missing`, an alias), `strbuf.txtar`'s `strbuf_fresh_name_dispatch` (OpenStruct through an out parameter) and seven gem cases under `# gem:` (`TestErrors` now takes `# gem:` and `# load_path:` relative to the archive: `keep`, `record`, `echo`, `add_tail` of `testdata/run/strbuf_gem`, and `testdata/errors/strbuf_gem/sbg.rb`'s block value, a String method in gem code, and a plain String into a mutable parameter through an untyped receiver); `strbuf_test.rb`'s `test_class_checks_and_patterns`, `test_destructure_and_splat`, `test_plus_equal_then_aliased`, `test_annotated_local_rows`; `strbuf_ivar_output.rb`'s callee defined after its caller; example 139.

**Acceptance** (§12 has phase A's numbers):
1. Spinel's `bm_csv_build` and `bm_template_render` (read-only: never edit files under the spinel checkout) compile in the default mode and under `--nil-check=runtime`, and print their `.expected`. `bm_csv_build` does since phase A, `bm_template_render` since phase B (§13).
2. `scripts/gen-compare OLD NEW` over examples, testdata, benchmarks and spinel under `--nil-check=runtime` shows 0 different among programs that compile under OLD.
3. `RUGAROO_COST=1 go test -run TestCompileCost` is unchanged.
4. The full suite; in phase C, the stress lane and the check mode report no `DISAGREE`.
5. Docs (phase C, done): docs/support.md's experimental row, String row and narrowed not-supported row, the README's limits line, getting-started's error rows, docs/cli.md's `RUGAROO_STRBUF_*` rows; decisions 58 and 382's Rule lines rewritten, see-also lines in 58, 382, 395, 405 and 455.

## 7. Phases

- **A (built).** The type, the trigger and retry, the analysis for locals, parameters, returns, yields, elements and Hash values, the cuts with late reads, the container table, the prelude and gem boundary with MRI's tables and the walk, `rbAppendArg`, codes D, O, K, C, U, P, T, I and the ivar refusal, the warning.
- **B (built): ivars and attributes.** Ivar places (§2.3), the attribute macros and `o.x op= v`, `o.send(:x)` as a call, self calls narrowed to the class's family, annotated ivars and attributes taking the flavor, the 405 refusal of a non-local argument as a seed, `String!?` as a nil pointer (decision 360's leaf rule), the type graph reading ivars without the flavor, `emitIvarList`'s arm, codes O/D/T for ivars, and `bm_template_render`. §13 is what it measured.
- **C (built, §14), except typed callees.** Built: decision 382's fresh call on an untyped or union receiver (§2.1), the type switch arms (§2.4), the check mode and the stress lane (§5), gem cases in `TestErrors`, code K's text naming the library method, docs, example 139, and three precision gaps found on the way (a call bound before its callee's body, `s += x` on a mutable local, annotated locals). Left, as phase C listed them: callees from the type graph (§2.3 step 1 of the original design: `tgRecord`'s resolved calls) instead of names narrowed by syntax: a parameter or a call's value as a receiver still joins every user method of the name, so in a program of many files (the 54-file minitest suite loaded as one program) an alias class reaches opaque origins through unrelated classes and fails closed; an untyped `.new` anywhere refusing every mutable `initialize`; a `yield` of a mutable String into a block parameter (the analysis follows it, codegen types the block's parameter from the method's block signature and refuses: X). Left by phase B, each failing closed today: a call's value as a receiver (`o.add("a").add("b")` where `add` returns self) and a parameter as a receiver (`def <=>(o) = out <=> o.out`) join every method of the name, as do receivers from Marshal or a union; a class named like a prelude class's last segment (`Lazy`, `Enumerator::Lazy`) is not known to be the program's, since the walk names classes by last segment; `o.x <<= v` and a local's `s <<= v` keep today's error; the thread rule is the whole program (any thread block refuses every mutable ivar), where typed callees could bound it to the methods a thread block reaches; ivars of class objects and of `class << self` attributes are not followed.

## 8. Questions, answered

1. **An untyped argument to `<<`/`concat`: yes, on by default** (`rbAppendArg`, §1). `+`, `include?` and the other String methods already take an untyped argument this way.
2. **A read-only parameter takes a snapshot instead of joining the class: no.** It is safe only if nothing the callee runs appends to the same class during the call, which is another proof; the cost is a `*StrBuf` per plain caller into such a parameter.
3. **Threads: an error** (code T).
4. **A frozen literal reaching an appended place: compiles, and raises FrozenError when it runs**, as MRI does.
5. **One warning per allocation site.**
6. **The extra compiles: accepted**, at most two more (§2.1).
7. **Frozen Hash keys: accepted** (§3.1).
8. **Every refusal of decision 382 is a seed: yes.**
9. **Unions, tuples and user generic classes holding `String!`: errors** (code U).
10. **A refusal the untyped retry hid becomes work or a compile error: yes** (§2.1).

# Evidence appendix

Sections 9 to 11 are the three spikes' findings as they were written, kept as the evidence for §1 to §8. Where they say "the text above" or name a § rule, they mean the design text the spike tested, which §1 to §8 now replace; §12 is phase A.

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

### 9.7 Slices, revised

*Superseded by §10.7*, which sizes the remaining slices in counted units.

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

## 12. Phase A, measured (2026-11-30, branch `strings/strbuf`)

**Byte-identical Go.** `scripts/gen-compare OLD NEW --spinel .../spinel/benchmark -j 2`, OLD built at a75e474f, NEW at the branch's last code commit: **359 inputs, 350 the same (1 fails on both), 0 different among programs that compile under OLD, 0 newly failing, 8 newly compiling** (`bm_csv_build` and the seven mutable-String test files), in 324 s. The one input listed as different is `bm_template_render`, which fails on both: its error moved from line 13 (an untyped argument to `<<`, which `rbAppendArg` now takes) to line 8 (`@out <<`, phase B). The same comparison ran after the 382 fresh fix and after `rbAppendArg` separately, with the same counts.

**Compile cost.** `RUGAROO_COST=1 go test -run TestCompileCost` at a75e474f and at the branch: functions, instantiations and archive size identical (005_word_count 2,108 / 984 / 4 MB; 064_observable 7,805 / 2,543 / 17 MB; 116_cuba_web 29,970 / 9,828 / 68 MB).

**Compiles per program.** `bm_csv_build`: 2 in both modes, and its output equals `.expected` in the default mode and under `--nil-check=runtime`. `testdata/run/strbuf_output.rb` and `testdata/test/strbuf_test.rb`: 3.

**The minitest suite as one program** (`rugaroo test testdata/test`) fails on main at `value_test.rb` (decision 441), unrelated. Without that file it fails closed on this branch: through parameters and call values whose class the syntax cannot tell, a seed's class reaches an opaque origin in another test's code (phase C: typed callees). Each test file compiles and equals MRI on its own (`TestMinitest`).

**Gem boundary, checked by hand** (TestErrors has no gem support yet): a user block whose value is a mutable String given to a gem method is code D at the user's line; a gem method calling a String method on a user method's mutable return is a compile error at the gem's line ("in gem code (Sbg.call_name), which takes a mutable String only as an argument it reads"); a gem passing a plain String to a user method with a mutable parameter through an untyped receiver is code D at the user method. None of them compiles to decision 205's NotImplementedError stub.

## 13. Phase B, measured (2026-11-30, branch `strings/strbuf`)

**Byte-identical Go.** `scripts/gen-compare OLD NEW --spinel .../spinel/benchmark -j 2`, NEW at the branch's last code commit:
- OLD at a75e474f (main), rerun at the last code commit: **360 inputs, 350 the same (1 fails on both: `bm_tree_walker_frames`, a union `+` unrelated to Strings), 0 different, 0 newly failing, 10 newly compiling**: `bm_csv_build`, `bm_template_render`, and the eight mutable-String test files.
- OLD at 5ded2281 (phase A): 355 the same, 2 different, 3 newly compiling (`bm_template_render`, `strbuf_ivar_output.rb`, `strbuf_test.rb`, which phase A refused at its ivar cases). The 2 different are `bm_csv_build` and `strbuf_output.rb`, and every changed line is `String!?` as a nil pointer: `rbStrBufOpt`/`rbStrBufNN` taking `*StrBuf`, a generic `V?` read opened with `rbFlatNil`, an `Array[String!?]` that was `Array[**StrBuf]` now `Array[*StrBuf]`, no `Ref[*StrBuf]` on a store.

**Compile cost.** `RUGAROO_COST=1 go test -run TestCompileCost` at a75e474f and at the branch: functions, instantiations and archive size identical (005_word_count 2,108 / 984 / 4 MB; 064_observable 7,805 / 2,543 / 17 MB; 116_cuba_web 29,970 / 9,828 / 68 MB).

**`bm_template_render`** compiles in two compiles (the first refuses `@out <<` on line 8, the second seeds `@out` and finds every other place), in the default mode and under `--nil-check=runtime`, and prints its `.expected`. `Page#out` is a `*StrBuf` field, `Page_Tag` appends in place, `render_list` and `render_item` take `*StrBuf`, and `kept.each_with_index { |pg, i| pg.out << ... }` appends through the reader. `testdata/run/strbuf_ivar_output.rb` takes three compiles (39, then 60 refused appends), 1.0 s with the caches off.

**Timings.** Apple M4, go1.27.4, Ruby 4.0.9, spinel 14f3ade5d, wall time, median of 5, load 3.4-4.0 on a shared machine; a rerun at the last code commit under load 10-15 was within 2 ms of every number.

| | rugaroo | rugaroo `--nil-check=runtime` | spinel | MRI 4.0.9 |
|---|---:|---:|---:|---:|
| `bm_template_render` | 0.163 s | 0.165 s | 0.290 s | 1.251 s |
| `bm_csv_build` | 0.196 s | 0.200 s | 0.340 s | 1.672 s |

**Silent mismatches found and closed during phase B.** One: `def snap = send(:instance_variable_get, :@out)` compiled, and `x = o.snap; o.add("b"); p x` printed `"a"` where MRI prints `"ab"` (`_Ivars` hands reflection a snapshot). The walk now reads `send`/`public_send`/`__send__` naming `instance_variable_get`/`set` as the call itself, and a computed send name, `method` with a computed name and `Marshal.load` as reflection on every ivar: code D. Programs that compiled and differed, all of which main does the same way with a plain String: `"x".dup` as a Hash key reports `frozen?` false (MRI true); an ivar first written outside `initialize` reads as its zero value (`""` for a plain String, a nil pointer that raises NoMethodError for a mutable one, as an Array ivar does on main) where MRI reads nil; an unannotated `@rows = []` whose elements a block appends to is `Array[untyped]`, whose dynamic `<<` raises NoMethodError when it runs (an untyped receiver never reaches the trigger, §2.2). Refusals that were wider than needed and were narrowed during phase B, each then checked against MRI: `self.out = o` in `initialize` (a self call bound a library value, and a setter call's value was the writer's return, not its argument); `x = o.send(:out); x << "c"` in a larger program (the walk read `send` as opaque; it is now the call `o.out`); a receiverless call inside a class joining same-named methods of unrelated classes (now its class's family); a nested class named like a prelude class's last segment (`StrbufTests::Lazy` beside `Enumerator::Lazy`: still refused, the test class renamed); the type graph reading a discovered `*StrBuf` ivar, which raised an internal error inside an inference round and left an unrelated parameter untyped (`strPlain`).

**Full suite.** `go test ./...` once at the last code commit, under the suite lock: every package passes but the root's `TestDesignIndex`, which fails on this file's name, as expected. `golangci-lint run ./...` is clean with no new nolint.

## 14. Phase C, measured (2026-11-30, branch `strings/strbuf`)

**Decision 382's last name-judged fresh call.** On main and at phase B, a call on an untyped or union receiver counted as a new String by its name, so a dispatch could reach a user method returning a String it keeps and the append was lost:

| program | MRI | main (a75e474f) and phase B (d9645843) | now |
|---|---|---|---|
| `k = Keep.new #: untyped; x = k.strip #: String; x << "b"; p k.shown` | `"ab"` | `"a"` | compile error |
| the same with `k` from a `Keep \| String` method | `"ab"` | `"a"` | compile error |
| `alias strip shown`, `alias_method`, `define_method(:strip)`, `Struct.new(:strip)`, Forwardable's `def_delegator :@s, :itself, :strip`, a user `method_missing`, OpenStruct (`k.strip` on an untyped receiver) | `"ab"` | `"a"` | compile error |
| OpenStruct's value through an out parameter, `add(x)` | `"ab" "ab"` | `"ab" "a"` | compile error |

`def self.strip` on a class object, `Data.define(:strip)` and a `-gem` method `strip` returning an ivar were already compile errors and still are. The mutable-String side (W1) asks the same function; the union-receiver variants were already refused there by the walk (it binds `strip` by name to every user method). gen-compare found no program in the corpus that changed.

**Silent mismatches found and closed in phase C:** the table above. Fail-closed refusals found wider than needed and narrowed, each checked against MRI: a call the walk met before its callee's body (`def list = render(@out)` above `def render(buf)`: every such call bound no argument, found by example 139); `s += x` on a local in the class compiled as decision 382's append to a plain String, so a later alias of it was refused (`s += "x"; u = s; f(u)`); an annotated local (`rows = [] #: Array[String]`) kept the plain flavor.

**Type switch arms.** 16 of the 35 that raised an internal error are behaviour, user errors or leaves now; 19 stay internal errors as a `strBufInternal` panic that the type graph's six catch-all recovers rethrow. Probes (25 programs, then 12 more for the module and pattern branches of `isA` that run before its arm, which would have boxed the pointer: `when Comparable`/`Kernel`/`Object`/`BasicObject`/`Enumerable`/`Numeric`, `in Comparable => s`, a Range, a Regexp, a splat; the module ones were compile errors and are answered statically now, a Range's `===` is code K, none differed from MRI; `is_a?`, `case/when` with and without `nil`, `case/in` with a class, a binding, an array, a hash and a find pattern, `a, b = buf`, `|a, *rest|`, `yield` into a splat, unions with Integer and nil, `respond_to?`, `method`, `send`, `Data#with`, a generic bound, an optional parameter): 12 equal MRI, 13 are user-facing compile errors, 0 internal errors. None of the 19 was reached by the probes, the narrow tests, the full suite or the stress lane.

**Check mode** over every program with mutable Strings (the 5 strbuf test files, example 139, `bm_csv_build`, `bm_template_render`, and the stress lane's 4 changed programs): 0 `DISAGREE` after the two fixes it found (`s += x` above, and a walk's fresh site that is a container's element, a false report).

**Stress lane** (`RUGAROO_STRBUF_ALL=1`), gen-compare of the default against the lane over the same 361 inputs. Positive control first: the default Go of 41 inputs calls `rbStrAppend` or `rbStrOut` from a user file; the first lane noted only `<<`/`concat` and out-parameter appends and changed 12 of them, so `s += x` and `replace`/`clear` that decision 382 proves were added as note sites. Then: 336 the same (no user append to a plain String in them), **13 different, 12 fail closed, 0 compile and differ from MRI**. The 13 different all equal MRI: `bm_fasta`, `bm_handle_read_loop`, `bm_huffman`, `bm_str_concat`, `bm_template` print their `.expected` under `--nil-check=runtime`, and `bm_pidigits` prints what the default build prints (a RangeError without `int_overflow: promote`); `benchmarks/bignum.rb` equals MRI; examples 025, 032 and 126 pass `TestExamples` (with vet and lint); `flow_locals_test.rb`, `nil_check_test.rb` and `strbuf_test.rb` pass `TestMinitest`. The 12 compile errors, none internal: thread blocks (`bm_threaded_render`, `control_test.rb`, T); a user `inspect` returning a mutable String (`strbuf_output.rb`, P); a library or gem method that changes its argument (`gem_lenient.rb`'s `Strapish#into`, `encoding_test.rb`'s `primitive_convert`, K); an origin the walk cannot follow (`examples/135` at `k.index("[")`, `examples/119`, `bm_sinatra_mini`, `string_test.rb` at `Page.list(...)`, O); a flavor change at a Hash's values or a parameter (`bm_jekyll_lite`, `examples/130`, X); two returns that disagree (`bm_json_parse`'s `peek`). The programs failing closed are exercised only as far as their first refusal: 4 of the 12 are whole minitest or run files whose other cases the lane never ran.

**Byte-identical Go.** `scripts/gen-compare OLD NEW --spinel .../spinel/benchmark -j 2`, OLD at a75e474f, NEW at c411c994 (the last code commit): **361 inputs, 350 the same (1 fails on both), 0 different, 0 newly failing, 11 newly compiling** (`bm_csv_build`, `bm_template_render`, example 139 and the eight strbuf test files), in 283 s. No program that compiled on main changed: item 1's deliberate change reaches none in the corpus.

**Compile cost.** `RUGAROO_COST=1 go test -run TestCompileCost` at a75e474f and at 5ce7bd88 (the Go it measures is the same at c411c994, by the comparison above): functions, instantiations and archive size identical (005_word_count 2,108 / 984 / 4 MB; 064_observable 7,805 / 2,543 / 17 MB; 116_cuba_web 29,970 / 9,828 / 68 MB).

**Spinel acceptance.** `bm_csv_build` and `bm_template_render` print their `.expected` in the default mode and under `--nil-check=runtime`.

**Full suite.** `lockf -k ... go test -timeout 60m ./...` at c411c994: every package passes but the root's `TestDesignIndex`, which fails on this file's name, as expected. The strbuf run, minitest and error tests pass under `RUGAROO_NIL_CHECK=runtime` too, apart from `strbuf_ivar_nil_into_writer`, a decision 20 error case that compiles in that lane by design (as `strings/plus_possibly_nil` does on main). `golangci-lint run ./...` is clean, with no new nolint for complexity.
