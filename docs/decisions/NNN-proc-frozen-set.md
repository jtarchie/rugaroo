# Decision NNN

**Rule:** A frozen Proc is recorded in a set keyed by its `*func` pointer, which `Kernel#freeze` writes and `rbIsFrozen` reads; `dup` and `clone` share the pointer.

A Proc is a bare `*func` (decision 47), so it has no field for a frozen flag, and decisions 221 and 96 give flags only to root struct classes, Array and Hash. `Kernel#freeze` stores a Proc's pointer in `rbFrozenProcs` (a `sync.Map`) and `rbIsFrozen` looks it up when `rbIsProc` says the value is a Proc. A Proc has no mutator that checks the state, so the set costs only `freeze` and `frozen?`.

Trade-offs:
- Entries are never removed, so a frozen Proc stays alive for the program's run (decision 96 rejected a global set for mutators; this one is read only by `frozen?`).
- `dup` returns the same pointer, so after `pr.freeze`, `pr.dup.frozen?` is true where MRI says false. A fresh pointer would break MRI's `pr.dup == pr`, which decision 47 makes identity.

See also decisions 47, 96, 221, 554.
