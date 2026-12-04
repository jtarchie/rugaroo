# Decision NNN

**Rule:** `Hash#transform_keys!` (block or mapping Hash) transforms keys in place with MRI's order and collision behaviour; the new keys keep the Hash's K.

`prelude/hash.rb` had `transform_keys` but no bang form, so `h.transform_keys!(...)` was a compile error on a typed Hash (#226).

- Overloads (decision 219's blockless/arity names): `transform_keys!` (block), `__transform_keys_bang_1(map)`. Each returns `self` (decision 165).
- MRI's algorithm (`rb_hash_transform_keys_bang`): over a snapshot of the pairs, compute the new key (yield or lookup), delete the old key unless an earlier step produced it, then store the new key. So `{a: 1, b: 2}.transform_keys!({a: :b, b: :a})` is `{b: 1, a: 2}`.
- As with `transform_values!` (decision 294), the Hash's type parameter is fixed: the block or mapping must return K. Changing the key class in place stays a compile error.
- `transform_keys(map)` (non-bang, mapping Hash) is added too, returning `Hash[K, V]`; an unmapped key keeps itself.
- Not done: a mapping Hash together with a block (a call with both resolves to the block form, which takes no argument); an untyped receiver's dynamic view (`rbHashViewBlockCall`) has no `transform_keys!` case.
