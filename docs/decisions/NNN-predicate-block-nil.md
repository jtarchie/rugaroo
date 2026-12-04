# Decision NNN

**Rule:** A predicate block's nil or void result runs and is false, and an `if`/`unless` without `else` as its result is its `T?` truthiness.

Issue #261: `Pair.new.reject { |x| puts x }` failed with `nil where Boolean is expected`, and so did `{ |x| m += x if x > 5 }`.

Where a block's result is a Boolean (`Enumerable#reject`, `select`, `any?`, ...), decision 20's amendment already makes a `T?` its truthiness. This extends that to two shapes it missed:

- A nil or void result (`puts`, `print`, `...; nil`, an empty block, a `#: void` call) runs as a statement and yields `false`, as a nil condition does (decision 334, 364). Gem code already did this (decision 233).
- An `if`/`unless` without `else` as the block result is a `T?`: the branch's value is its truthiness (a non-Boolean, non-nil value is true) and the missing `else` is false.
- Both hold inside a `begin`/`rescue` that is the block's result. They apply to a Ruby block's own result only: a method answering `bool` whose branch ends in `puts` or `x if c` stays a compile error.

A plain value of class `C` as the whole block result (`{ |x| x }` with Integer) stays a compile error (decision 20). A literal nil argument to a `bool` parameter (`true & nil`) stays one too: the rule lives in the block's tail, not in `truthiness`.

See also decisions 20, 233, 334, 364.
