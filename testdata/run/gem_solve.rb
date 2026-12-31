# gem: gem_solve
# load_path: gem_solve
# A gem with no untyped parameter at all: a module variable's type still comes from the type solve (decision 651).
require "solve"
p Solve::Client.new.nodes.map(&:id)

# What a gem's class starts empty and other classes fill (decision 658).
require "solve_tree"
b = SolveTree::Builder.new
b.add(:p, "one")
b.open(:ul) do |x|
  x.add(:li, "two")
  x.add(:li, "three")
end
pr = SolveTree::Printer.new
puts pr.show(b.root)
p pr.kinds(b.root), pr.last_text(b.root), b.root.children.size

require "solve_share"
p SolveShare::Share.by_param, SolveShare::Keep.new.by_swap, SolveShare::Mapped.new.run, SolveShare::Mapped.new.swap

require "solve_env"
p SolveEnv.new.run

require "solve_named"
p SolveNamed.render(SolveNamed.build, :Plain) { :extra }
