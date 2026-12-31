# gem: gem_evalself
# load_path: gem_evalself
# A gem without signatures that runs a block on itself: the block's self is inferred (decision 654).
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

# a class method's block that becomes an instance method (decision 655)
require "routes"
class Shop < Routes
  def shout(text) = "#{text.upcase}!"
  before { log "seen" }
  get("/") { shout("home") }
  get("/num") { |n| log "n"; n + 1 }
end
p Shop.new.call("GET /"), Shop.new.call("GET /num", 4)
