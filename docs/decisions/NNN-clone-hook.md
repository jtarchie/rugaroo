# Decision NNN

**Rule:** `clone` copies through a class's own `initialize_clone` (else its `initialize_copy`), never `initialize_dup`, passing `freeze:` only when given, and applies the frozen state after it.

**clone had no hook of its own** (amends 232; #208). `Kernel#clone` was `dup` plus `freeze`, so it ran the class's `_Dup`, which calls `initialize_dup` (else `initialize_copy`) and never `initialize_clone`: `Doc.new.clone.log` stayed nil, a class defining both `initialize_dup` and `initialize_copy` got the dup hook from `clone`, and a hook with a `freeze:` keyword failed `go build`.

`Kernel#clone` now copies through `rbClone`, which calls the class's generated `_Clone(freeze *Boolean)` when it has one, else `rbDup`. `emitClone` writes `_Clone` only for a non-value class with a user `initialize_clone` or `initialize_dup` (elsewhere `_Dup` is already right): a shallow copy, then the user's `initialize_clone`, else `initialize_copy`. The hook's `freeze:` keyword gets the clone's `freeze:` when given, else its own default; other optional parameters get their literal default, and a non-literal default is a compile error. `emitDup` builds its hook call the same way (`emitHookCall`), so `initialize_dup(o, freeze: nil)` builds. A hook with no parameter keeps decision 416's ArgumentError. The frozen state is applied after the hook, as in MRI. Value classes (441) refuse these hooks and need no `_Clone`.

A `freeze:` parameter typed other than `bool?` or untyped (an unannotated `freeze: :dflt` infers `Symbol`) is a compile error naming the annotation `#: (untyped, ?freeze: untyped) -> void`, since `clone(freeze:)` passes a Boolean.

ponytail: a hook without a `freeze` keyword does not raise ArgumentError on `clone(freeze: true)` as MRI does.
