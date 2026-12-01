# Decision 544

**Rule:** An unannotated Array-of-Arrays literal local whose rows are written (`x[i][j] = v`, `x[i][j] op= v`, `x[i] << v`) is `Array[Array[untyped]]` when its typed widening does not compile.

**Rows written through a nested literal** (amends 193; #184). `a = [[1, 2], [3, 4]]; a[1][1] -= a[0][1] * Rational(3, 1)` raised `no implicit conversion of Rational into element (TypeError)`: decision 193's widening only saw writes whose receiver is the local itself, so the rows stayed typed `Array[Integer]` behind an `Array[untyped]` view, and the untyped view's element store raises (decision 420).

`widenSeed` now also looks for writes through a row (`rowWritten`: a mutator or an index op-write whose receiver is `x[i]`). The typed widening (`Array[Array[Integer]]`) is still tried first, so grid programs that compile typed stay typed. Only when it is dropped is the fallback `Array[Array[untyped]]` instead of `Array[untyped]` over typed rows, and pass 2 builds the literal's rows as `Array[any]` directly. Untyped row evidence is still skipped (decision 384). This closes decision 414's known gap for user code.

Remaining: the row alias form (`r = a[1]; r[1] -= q`), deeper nesting (`a[i][j][k]`), and gem code, which keeps decision 420's `untypedRow`. A row of the fallback local passed to a method taking `Array[Integer]` is converted by copy (decisions 21, 385).

**Proof:** `testdata/test/array_test.rb` `test_literal_rows_widened_by_nested_writes`.
