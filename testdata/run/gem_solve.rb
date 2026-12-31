# gem: gem_solve
# load_path: gem_solve
# A gem with no untyped parameter at all: a module variable's type still comes from the type solve (decision 651).
require "solve"
p Solve::Client.new.nodes.map(&:id)
