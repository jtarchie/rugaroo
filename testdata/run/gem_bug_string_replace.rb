# gem: gem_solve
# load_path: gem_solve
# skip: a gem's in-place change to an untyped String of a list is lost to the list, so parser does not dedent a `<<~` heredoc with a line ending in a backslash (decision 659)
require "solve_dedent"
p SolveDedentNode.new(+"  a\n", SolveDedentNode.new(+"    b\n"), +"  c\\\n  d\n").walk(2)
