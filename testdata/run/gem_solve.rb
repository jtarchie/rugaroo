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

# What the parser gem does (decision 659): a racc action assigns its own parameter, `dup` is redefined after an alias
# kept it, and a slice is taken of a source kept in UTF-32.
require "solve_reduce"
p SolveReduce.new.run([1, "a", ["x"]])

require "solve_dup"
sd_a = SolveDup.new(:a)
sd_b = sd_a.updated(:b)
p sd_a.type, sd_b.type, sd_a.dup.equal?(sd_a), sd_a.clone.equal?(sd_a), sd_b.frozen?
sd_c = SolveDupLoud.new(:c)
sd_d = sd_c.updated(:d)
p sd_d.class, sd_d.loud, sd_c.loud

require "solve_enc"
se = SolveEnc.new("a = \"é\"; bcd\n")
p se.slice(0, 3), se.slice(5, 1), se.slice(8, 4), se.slice(8..10), se.slice(2)
require "solve_setter"
p SolveSetter::Work.new(%w[a b c]).wrap, SolveSetter::Work.new(%w[a]).rows, SolveSetter::Work.new(%w[a b]).either
p SolveSetter::Work.new(%w[a b]).copy(SolveSetter::Node.new("other")), SolveSetter::Work.new(%w[a b a]).split
show = SolveSetter::Show.new
p show.call(:plain, SolveSetter::Node.new("n")), show.call(:loud, SolveSetter::Node.new("m"))

# Arguments handed on by position, a call nothing makes, and String#[] at a key only the run knows (decision 660).
require "solve_forward"
sf = SolveForward.new(SolveForward::Buffer.new("abc"))
p sf.scan, sf.parse(SolveForward::Buffer.new("hello")).upcase
sf_keys = [1, "ell", /l+/, 1..2, 9, "z"]
p sf_keys.map { |k| SolveForward::Buffer.new("hello").at(k) }
p sf.notify(%w[on word].join("_").to_sym, 3), sf.own? # a default is not what a callback passes on
sf_matcher = SolveForward::Matcher.new
p sf_matcher.notify(%w[on mark].join("_").to_sym, 3), sf_matcher.mine?

# A base class calling what only its subclasses define (decision 660).
require "solve_below"
[SolveBelow33, SolveBelow20].each do |k|
  below = k.new
  p below.engine.new?, below.label, below.enc
end

# Strings of a list, and copies, edited in place by the gem (decision 661).
require "solve_edits"
se = SolveEdits.new("a\n, b\n,c")
p se.ivar, se.with_index, se.typed_early, se.rebound
p se.early([+"ab", +"keep", +"stop", +"z"]), se.early("ab keep stop z".split)
p se.twice([+" a ", "b".dup]), se.twice(" a ,b".split(",")), se.nested("a b".split, "x y".split)
p se.tail("a,b,c,d", false), se.tail("a,b", true), se.tail_moved("a,b,c")
p se.insert_at(" xyz ", 1), se.insert_at("xyz", -1)
begin
  se.insert_at("xyz", 9)
rescue IndexError => e
  puts e.message
end
require "solve_dedent"
p SolveDedentNode.new(+"  a\n", SolveDedentNode.new(+"    b\n"), +"  c\\\n  d\n").walk(2)

# values_at with a splat of unknown elements, on a Hash and on a list (decision 642).
require "solve_picks"
p SolvePicks.names(:a), SolvePicks.names([:b, :c])
p SolvePicks.of_hash({ 1 => 2 }, [1, 5]), SolvePicks.of_list([7, 8, 9], [0..1, 5])
