# Decision NNN

**Rule:** A def's unannotated `&block` forwarded to a method whose block takes other values goes through the forwarded-block adapters in user code as in gem code; a forwarded optional block that is absent takes the callee's blockless form; and a call whose only argument is a typed Array splat picks a numbered `__name_N` version by the splat's length at run time.

Issue #222: `def fwd(t, *a, &b) = t.max(*a, &b)` called with an `Array[Integer] | Range[Integer]` refused to compile
("the forwarded block takes 1 values but 2 are passed"). The union was not the cause; three bugs sat in a row.

1. Decision 183 gives an unannotated `&b` the block `{ (*untyped) -> untyped }` (`BlockSig.Untyped`). The type graph
   never records the counts a forward needs (decision 500's typing runs in inference rounds only), so at the forward
   it stays variadic while `max`'s block takes two values. `forwardClosureCode` bridged that only in gem code
   (decisions 248, 484). It now bridges it for an `Untyped` block in user code too: `restBlockAdapter`,
   `procArityAdapter` and the converting adapter; the result of the block is checked, so a wrong value is a
   TypeError at run time. A block the user annotated with a wrong count is still a compile error.
2. `overload` picks `__max_block` whenever the call has a block in the source, including the method's own optional
   block, which may be absent: the callee got a nil closure. `genFwdSplit` now compiles such a call (the callee has
   no block of its own, so a `__name_block` version was chosen) as `if blk == nil { blockless call } else { call }`,
   the result being the join of both sides (untyped when they differ). This is decision 418's blockless form,
   for user code.
3. `xs.max(*a)` counted the splat as one argument and chose `__max_1`. A call with one argument, a splat of an
   `Array[T]`, on a receiver whose class has `__name_1` is a `switch len(a)` over the argument counts 0..2 that
   compile (decision 363's shape for `[]`); any other length raises ArgumentError with MRI's message. Inside a union
   receiver's type switch the arms apply per member. Together with 2, the length-1 arm with an absent block takes
   `__max_1`, with one `__max_1_block`.

Not covered: typing a forwarded `&b` in the type graph (which would drop the adapter's boxing), and a splat of a
tuple.
