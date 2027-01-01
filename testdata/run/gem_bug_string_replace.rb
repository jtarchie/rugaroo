# gem: gem_solve
# load_path: gem_solve
# skip: a gem's in-place change to a String in an untyped parameter is lost to the caller, so parser does not dedent `<<~` heredocs (decision 659)
require "solve_dedent"
p SolveDedentNode.new(+"  a\n", SolveDedentNode.new(+"    b\n"), +"  c\\\n  d\n").walk(2)
