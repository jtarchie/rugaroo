# gem: gem_web/lib
# load_path: gem_web/lib
# The shapes a web framework's gems compile by (decision 603), taken from Sinatra, Mustermann, Rack and Tilt: blocks that
# become methods, class macros, settings set at run time, Hash subclasses that keep their class.
require "uri"
require "setish"
require "macroish"
require "oddish"
require "webish"
require "hkish"
require "payish"
require "indiffish"
require "headerish"
require "smallish"
require "countish"
require "rodish"
require "evalish"

# routes and filters: a block's self is the app instance; helpers' defs are the class's own
class Shop < Webish::App
  def greet(who) = "hi #{who} from #{self.class}"

  before { @count = (@count || 0) + 1 }

  get("/") { greet("home") }
  get("/two") { |a, b| "#{a}-#{b} #{@count}" }
end

class Other < Webish::App
  get("/") { "other #{path}" }
end

puts Shop.new.call("/")
puts Shop.new.call("/two", "x", "y")
puts Other.new.call("/")
p Shop.new.respond_to?(:"GET /")
m = Shop.unbound("/two")
p m.name, m.owner
begin
  m.bind(Other.new)
rescue TypeError => e
  puts e.message
end

# settings
class SetApp < Setish::Base
  set :greeting, "hi"
  set :port, 80
  set(:lazy) { greeting.upcase }
  enable :shiny
  set types: { json: "application/json" }, list: [1, 2]
  def show = [settings.greeting, settings.port, settings.lazy, settings.shiny?, settings.list, settings.types]
end
p Setish::Base.environment, Setish::Base.environment?, Setish::Base.dump
SetApp.environment = :test
p SetApp.environment, Setish::Base.environment, SetApp.dump, Setish::Base.dump
puts Setish::Base.name_of, SetApp.name_of
p Setish::Base.port, SetApp.new.show, Setish::Base.types
p SetApp.respond_to?(:greeting), Setish::Base.respond_to?(:greeting)
SetApp.set :greeting, nil
p SetApp.greeting, SetApp.greeting?

p Setish::Base.hosts
class HostApp < Setish::Base
  set :port, 1
end
p HostApp.hosts

# class macros
tree = Macroish::Pair.new([Macroish::Leaf.new(1), Macroish::Pair.new([Macroish::Leaf.new(2), Macroish::Leaf.new(3)])])
p Macroish::Sum.new.walk(tree)
p Macroish::Sum.new.walk([Macroish::Leaf.new(4), tree])
puts Macroish::Show.new.walk(tree)
puts Macroish::Show.new.walk(7, 1)
p Macroish::Count.walk(tree), Macroish::Count.walk(tree, deep: false)
p Macroish::Sum.table.keys, Macroish::Show.table.size
begin
  Macroish::Count.walk(Macroish::Pair.new([Macroish::Node.new(1)]))
rescue ArgumentError => e
  puts e.message
end
puts Macroish::Plain.new("hi").render, Macroish::Upper.new("hi").render, Macroish::Plain.mime
p Macroish::Plain.superclass
p Macroish::Half.factor, Macroish::Half.new.scale(4), Macroish::Whole::Part.weight

# Mustermann's and Tilt's odds and ends
p Oddish::Node.count, Oddish::Node::KINDS[:root].name
p Oddish.kinds([Oddish::Leaf.new(:splat), Oddish::Node.new(:char)])
ent = Oddish::Entry.new("text/html")
p ent.respond_to?(:upcase), ent.respond_to?(:nope), ent.upcase
begin
  Oddish.first_error(["a", "b"])
rescue LoadError => x
  p x.message, x.path
end
p Oddish.up(Oddish::Node.new(:a, Oddish::Node.new(:b, Oddish::Node.new(:stop))))
p Oddish.scan("a"), Oddish.scan("z"), Oddish.opts, Oddish.opts({ quotes: ["q"] })
p Oddish.wrap("(ab)"), Oddish.where, Oddish.files.length, Oddish.key("secret")
p URI::RFC2396_Parser.new.escape("a b/é"), URI::RFC2396_Parser.new.escape("/a", /./), URI::RFC2396_Parser.new.regexp[:UNSAFE].match?("a b")

# Rack::Headers
hk = Hkish["B" => 1, "a" => 2]
p hk.fetch_values("A", "B")
p hk.key("2")
hk.update({ "C" => 3 })
p hk
p hk.transform_keys!(&:to_s)

# a payload read back through self
xs = ["a", "b"]
p Payish::Capture.parse { xs.shift }.name
ys = [1, "b"]
p Payish::Node.parse { ys.shift }.payload

# Sinatra::IndifferentHash
box = Indiffuse::Box.new
box.add({ id: "42" })
box.add({ "id" => nil, "x" => { y: 1 } })
box.add_all({ z: 1 }, { w: [{ q: 2 }] })
p box.params, box.params[:id], box.params[:x][:y], box.params[:w].first[:q], box.params.class
c = Indiffish[{ id: nil, k: 3 }]
p box.params.merge(c) { |k, a, z| "#{k}#{a}#{z}" }
box.params.delete(:id)
p box.params.key?(:id)
l = Indiffuse::Loose.new(Indiffish.new)
l.add({ id: "42" })
l.add({ "id" => nil, "x" => { y: 1 } })
p l.params, l.params[:id], l.params.class, l.plain({ q: 1 }), l.params.key?(:id)
l.upd({ w: 2 })
p l.params
m = Indiffuse::Loose.new({ a: 1 })
m.add({ a: 2 })
p m.params, m.plain({ q: 1 })
p Indiffuse::Loose.new([1]).params

# a Hash subclass behind an untyped attribute; a String an Array holds; groups that share a name
f = Helperish.new(Headerish["Content-Type" => "x", "A-B" => 1])
_, hd = f.pair
p hd["CONTENT-type"], hd["a-b"], hd[:none], hd.key?("A-b"), hd.fetch("A-B"), hd.fetch("zz", 3), hd.size
hd["New-One"] = 5
p hd, hd.delete("NEW-ONE"), hd.keys
puts f.uri(80, "/new"), f.uri(81, "/a")
p f.caps(/(?<splat>.*?)\.(?<splat>.*)/, "a/b.txt"), f.caps(/(?<a>.)(?<b>.)/, "xy")
puts f.opts({ params: { "a" => "b" } }), f.opts({ params: "q" })
p f.add({ "Zed" => 1 }), hd["ZED"], f.pair.last.class

# block parameters over nilable rows, encodings, literals merged
lines = ["ax:1:b", "c:2"]
p Blk.a(lines), Blk.b(lines), Blk.c(lines)
p Enc.force("é"), Enc.force({ "a" => "b", "c" => ["d"] }), Enc.force(3)
p Mrg.opts(true), Mrg.opts({ img: 3, session: true })
p Red.total(["ab", "c"]), Red.join(["ab", "c"]), Red.join([1, 2]), Red.join([]), Red.total([])
p Meth.a(1, [2, 3], nil), Meth.b([1, 2]), Meth.c(["1", 2.5]), Meth.g(1, [2]), Meth.g
p Meth.new.e([1, 2]), Meth.new.f([1], Meth.new)

# methods that share a local of the class body, one of them changing it; a loop's local is each pass's own
p Countish::Base::BOOT, Countish::Base.next_name("run"), Countish::Base.next_name("run"), Countish::Base.names_made
p Countish::Base.lock_free?, Countish::Base.first_seen(:a), Countish::Base.first_seen(:b)
p Countish::Base.swap, Countish::Base.scale(true), Countish::Base.scale(false), Countish::Base.swap
p Countish::Base.hit_left, Countish::Base.hit_right, Countish::Base.left_hits, Countish::Base.right_hits

# plugins: a file behind a computed require, a private method the plugin's module overrides in one app only
class Dumped < Rodish::App
  plugin :dump, "a 'b c'"
end

class Undumped < Rodish::App; end
p Rodish::ALLOW, Rodish::CACHE_CONTROL, Dumped.opts[:words], Dumped.opts[:up].call("x"), Undumped.opts
p Dumped.new.run([1]), Dumped.new.run("s"), Dumped.new.run(nil)
begin
  Dumped.new.run(3)
rescue ArgumentError => e
  puts e.message
end
begin
  Undumped.new.run([1])
rescue ArgumentError => e
  puts e.message
end
p Rodish::App.pick(1), Rodish::App.pick(1, { a: 2 })

# strings evaluated at load that name what surrounds the call
puts Evalish::Name.new("a") > 1, Evalish::Name.new("b") <= "c", Evalish::Name.new("d").shout, Evalish::Name.made
puts Evalish::Name.new("e").yell, Evalish::Name.new("f").scream
