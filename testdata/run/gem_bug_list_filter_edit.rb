# gem: gem_solve
# load_path: gem_solve
# skip: a String a gem edits through a second list that `select` (or `reject`, `sort_by`, ...) made is not edited in the first (decision 661)
require "solve_filter"
p SolveFilter.new("a,b").run
