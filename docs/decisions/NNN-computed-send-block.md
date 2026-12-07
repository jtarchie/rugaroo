# Decision NNN

**Rule:** In user code a computed `send`/`__send__`/`public_send` may pass a block when decision 509's walk bounds its name and every method that name may reach takes the block through a Dyn wrapper or takes none (MRI ignores the block); otherwise it is a compile error naming the method, and a `yield` in a block passed to a program method that forwards its named `&block` to a send or a value-taking core method is a used value.

**A block on a computed send in user code** (2026-12-07; issue #283). *See also decisions 243, 244, 295, 414, 509.*

`def go(o, m, &b) = o.__send__(m, &b)` called with `:select` and a block failed with "a block with a computed send is not supported": only gem code (decision 243) could pass one. MRI runs it, and docs/support.md lists `send` and blocks as supported.

1. `genSend` now accepts the block in user code when `boundedSendNames` bounds the name (not a splat, not Top). For each name and each class the receiver may be (every class when untyped), the method must take no block, or pass `dynBlockable` and not be generic (a generic `map` has no block-taking Dyn wrapper). Those names go to `dynBlockNames`, never `dynBlockAll`, so only they get block wrappers. Gem code is unchanged.
2. Otherwise the error says why: the name is not known at compile time, or the name that cannot take the block.
3. A `yield` inside a block passed to a call of a program def that keeps its block as a named `&param` and passes it (`&b`) to a `send`/`__send__`/`public_send` or to a core method of `blockValueTaken` is a used value (decision 414's rule, extended): `def wrap(o) = go(o) { |x, y| yield x, y }` returns untyped, not void, so it is not a Go iterator and can be used as a value. A def that hands its block only to `each` (`def each(&block) = @items.each(&block)`) does not count, since the match is by name: every `x.each { yield }` in the program would otherwise stop being a Go iterator, and an override like `def each(*args)` beside a block-less parent would no longer compile.
