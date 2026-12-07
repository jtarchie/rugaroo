# Decision NNN

**Rule:** A computed `send`/`public_send` passes a block in user code as in gem code (decision 243), refused only when a receiver of known class reaches a block method no dynamic call can pass it to; a tuple indexed by anything but an in-range integer literal answers on the Array of its fields.

**Before.** `def method_missing(symbol, *args, &block) = @i.public_send(symbol, *args, &block)` failed with "a block with a computed send is not supported": decisions 243, 244 and 295 made that a gem leniency. A mixed literal indexed by a variable (`[{ a: 1 }, Picky.new][ARGV.size]`) failed with "tuple index must be a literal in range".

**The rule.** `genSend` no longer asks for `lenient()`; a block `dynBlockValue` cannot adapt is still refused, and `dynBlockAll` turns on as in gem code. In user code, when the receiver's classes are known (decision 316's `sendOnClasses`), `checkSendBlock` refuses the call if any name they answer takes a block but has no Dyn wrapper (`dynEntry`; a generic method whose type parameters grow, like `Array#map`). Without the guard that call compiled and raised NoMethodError at run time where MRI answers. An untyped receiver is not checked: a method with no wrapper raises NoMethodError there, as a computed send without a block already does. Kernel's block methods are skipped, as `dynBlockable` does.

`tupleCall`'s `[]` keeps the in-range integer literal as a field read; any other index answers on the Array of the fields (decision 241), which gives MRI's result for a variable, negative or out-of-range index.

Proved by `testdata/run/dynamic_send_block_forward.rb`; `testdata/errors/dynamic.txtar` pins the refusal.
