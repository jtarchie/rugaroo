# Decision NNN

**Rule:** `Struct.new`, `Data.define`, `Class.new` and `Module.new` are declared at compile time when their receiver names the class without running code (the constant, a parenthesised one, or a literal Array's element at a literal index whose elements are all constants or literals); any other receiver is a compile error naming this decision.

Decisions 145 and 179 declare these calls as classes at collect time,
before any type exists, so the class must be known from the syntax.
Until now only a bare constant receiver was recognised, so
`[Data, 1][0].define(:a)` fell through to a method call on
`singleton(Data)` and failed with "undefined method define".
`classLiteralRecv` (`internal/compiler/valueclass.go`) now peels a
parenthesised constant and `[C, 1][0]` (negative index counts from the
end) to the constant; `valueClass`, `anonClassCall` and `genCall` use it.
The Array's elements must be constants or literals, so not evaluating
the receiver drops no side effect.

A local (`y = Data; y.define(:a)`) or a method result stays out: which
class it holds is only known at run time. Those calls are a compile
error saying so, instead of "undefined method". Every other class method
on a class value from an Array (`Math.sqrt`, `const_get`, `class_eval`,
`singleton_methods`) already worked.

Also adds `Process::WNOHANG` (1) and `Process::WUNTRACED` (2), see
decision 107.

(`testdata/run/class_value_array_element.rb`, `ArrayElementClassTest` in
`testdata/test/object_test.rb`, `class_maker_local` in
`testdata/errors/objects.txtar`.)
