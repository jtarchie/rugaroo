# gem: gem_evalself
# load_path: gem_evalself
# A gem without signatures that runs a block on itself: the block's self is inferred (decision 653).
require "evalself"
p Evalself::Plain.new.build { run 3 }
p Evalself::Builder.new { |b| b.run 2 }.ran
p Evalself::Builder.new { run 1 }.ran
x = 7
p Evalself::Builder.new { run x; run ran.size }.ran
p Evalself::Builder.new.ran
class Sub < Evalself::Plain
  def go(y) = run(y * 2)
end
p Sub.new.build { go 4 }
app = Evalself::App.define do
  on "a"
  on("b") { |n| on n + "!" }
end
p app.call
p Evalself::Kept.new { |x| x }.plain
p Evalself::D.build { go }, Evalself::D.build { |d| d.go + 1 }
