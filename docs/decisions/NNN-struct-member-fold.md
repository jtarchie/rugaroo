# Decision NNN

**Rule:** A Struct.new/Data.define member is any argument that folds to a Symbol at compile time: a Symbol literal, a constant holding one, or a literal Array of side-effect-free elements indexed by an Integer literal; anything else is the compile error "members must be symbols".

**Why** (#203). `Struct.new([:x, 1][0], :y)` is valid Ruby, but `collectValueClassAs` accepted only a Symbol literal. The member names are spliced into the Ruby source generated for the class (accessors, `initialize`, `members`, `to_h`), so they must be known at compile time.

**What folds** (`memberSymbol`, valueclass.go): a Symbol literal; a constant whose value is a Symbol literal (`literalOf`); `[...][i]` or `[...].freeze[i]` where the receiver is an Array literal whose elements are all Symbol, String, Integer, Float, nil, true or false literals, `i` is an Integer literal (negative counts from the end), and the chosen element is a Symbol. Anything else keeps the error: an index out of range or a non-Symbol element (where MRI raises TypeError at run time), and a non-literal element, a variable index or any other expression (which MRI may accept, but whose value is not known at compile time). The `keyword_init:` keyword (decision 189) is recognized before any member is folded.
