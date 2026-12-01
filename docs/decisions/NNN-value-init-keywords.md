# Decision NNN

**Rule:** `super` or `new` with keywords into a Struct's or Data's generated `initialize` maps them to members: a literal list at compile time, a `**splat` at run time through a generated keyword twin with MRI's messages.

The generated `initialize` takes positional arguments (decision 30), so keywords
reach it in two ways:

- A literal `k: v` list is mapped to members in order at compile time, as `new`
  does (decision 188), now also for `super(x: x, y: 1)`. A literal unknown or
  missing keyword stays a compile error (decision 421).
- A `**splat` (`super(**kw)`, `X.new(**h)`) cannot be mapped at compile time. Each
  generated class also has `__kw_check`, `__kw_initialize(**__kw)` and
  `self.__kw_new(**__kw)`; the call goes to the twin, which checks at run time and
  stores or constructs. Before this, a splat into a `keyword_init: true` Struct
  put the whole Hash in the first member.

Messages are MRI's. Data: missing members are reported before unknown keys
(`missing keyword: :y`, `unknown keywords: :z, :w`). Struct: only unknown keys,
always plural and without colons (`unknown keywords: z`); a missing member is nil.

See also decisions 30, 188, 189.

**Proof:** `object_test.rb` `test_value_class_keyword_super`,
`objects.txtar` `data_super_literal_unknown_keyword`, example 140.
