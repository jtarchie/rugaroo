# Decision NNN

**Rule:** `xs.product(ys) { |pair| ... }` is `Array#__product_block`: it copies `xs` and `ys` before the first yield, yields each new `[x, y]` Array in order and returns `xs` itself.

**Array#product with a block** (amends 58; see also 389, 364; 2026-12-04).

The block form was a compile error ("product does not take a block", decision 364's rule for prelude methods). `__product_block` is the twin, as 389's `__zip_block`, but it returns `self` rather than void: a void method that only yields becomes an iterator, usable only as a statement, and the value (`equal?(arr)`) is used. The yielded pair is a tuple, so a test cannot check that each pair is a fresh Array (tuples compare by value and have no `[]=`).
