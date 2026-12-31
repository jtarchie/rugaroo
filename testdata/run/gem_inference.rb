# frozen_string_literal: true

# gem: gem_inference/lib
# load_path: gem_inference/lib
# Gem code whose types only settle across inference rounds (docs/research/inference-2026-11.md, gate 1): a scan
# position that flows through helper methods and through lambdas held in ivars (cyc_gem), a parameter reassigned from
# a method that takes it (buf_gem), a Ragel-shaped scanner's class-level tables read through `send` (ragel_gem), its
# state constants read as `self.class.lex_en_x` by two classes (lexen_gem), and arguments that reach a constructor
# through a `*args` forwarder (fwd_gem), a parser environment kept in an options Hash and a stack of tuples (env_gem),
# a block passed on to the method that yields to it (blockfwd_gem), and a token literal with an element typed a round
# late (littok_gem).
require "cyc_gem"
require "buf_gem"
require "ragel_gem"
require "splat_gem"
require "lexen_gem"
require "fwd_gem"
require "env_gem"
require "ver_gem"
require "blockfwd_gem"
require "littok_gem"
require "hagish_gem"
require "strblock_gem"
require "fastop_gem"
require "conn_gem"
require "modivar_gem"

puts CycLexer.new.advance(30_000)

buffer = BufGem.new("x.rb", source: "puts 1\r\nputs 2\n")
puts buffer.source.size
puts [0, 5, 7, 12, 7].map { |pos| buffer.line_for_position(pos) }.join(",")

text = "hello world 12345 Ruby to Go\n" * 200
total = 0
5.times do
  scanner = RagelScanner.new
  scanner.source = text
  total += scanner.advance
end
puts total

puts LexEn.new.step(3)

stack = FwdStack.new
stack.push("<<", 3)
stack.push("<<~", 5, 40, true)
puts stack.jump(7)
puts stack.top.kind

puts EnvParser.new("hello world").run

puts VerRuby33.new.lexer.new_syntax?

puts SplatHost.run

puts BfParser.new.run
bf_list = BfList.new([1, 2, 4, 7, 8])
p bf_list.pick { |x| x > 3 }, bf_list.pick { |x| x if x > 9 }, bf_list.spread { |x| [x, x] }.size, bf_list.split(&:even?), bf_list.runs { |a, b| b == a + 1 }

lit = LitVisitor.new
puts lit.visit(LitNode.new([5, :int, "five"]))
puts lit.visit_hash(LitNode.new([7, :int, "seven"]))

ha_cop = Hagish::Cop.new
ha_cop.reset!
ha_cop.check(:a, Hagish::KeyAlign.new)
ha_cop.check(:b, Hagish::TableAlign.new)
ha_cop.check(:skip, Hagish::KeyAlign.new)
p ha_cop.report

sb = StrBlockGem.new
p sb.build_offset_cache("h\u00e9llo w\u00f6rld")
p sb.build_offset_cache(StrBlockChars.new)
p sb.build_offset_cache("plain").call(3)
p sb.lines("a\nbb\nccc")

fo = FastOpGem.new
p [fo.search(5, [0, 3, 7, 12]), fo.search(FastOpPos.new(8), [0, 3, 7, 12]), fo.search(2.5, [0, 3, 7, 12])]
p fo.both(3, 400), fo.both(2.5, 1), fo.both(400, 2.5)
begin
  fo.both("ab", "c")
rescue NoMethodError => e
  p e.class
end
p fo.shift(7), fo.shift(1.5), fo.shift(FastOpPos.new(1))

# a gem parameter one call gives a String and another, on an untyped receiver in this file, a Hash
conn = ConnGem.new("h:")
puts conn.post("/a", "text")
ConnGem.register(:n, 1)
ConnGem.register(:conn, conn)
puts ConnGem.lookup(:conn).post("/b", { q: "x" })
p ConnGem::Stack.new.use(String, 1, 2).use(Array).names

# a gem module's ivars: typed where every write agrees, nil in a class whose initialize skips the module's
res = ModIvarGem::Plain.new.write("ab").write("cde")
p res.length, res.header("content-length"), res.headers.class, res.body
shared = res.body
shared << "x"
p res.body.size, res.kids
bare = ModIvarGem::Bare.new("b")
p bare.length, bare.headers, bare.body
begin
  bare.write("z")
rescue NoMethodError => e
  p e.class
end
p ModIvarGem::Other.new.retag(5).tag, ModIvarGem::Other.new.retag([1]).tag, ModIvarGem::Plain.new.tag
p ModIvarGem.rename(ModIvarGem::Plain.new, 7).named

require "cvar_gem"

# a gem's registry in a class variable has the type its methods store (decision 641)
CvarGem::Registry.define(:one, 1)
CvarGem::Registry.define(:two, 2)
begin
  CvarGem::Registry.define(:two, 3)
rescue ArgumentError => e
  puts e.message
end
two = CvarGem::Registry.entry(:two)
p two.name, two.size, CvarGem::Registry.entry(:three), CvarGem::Special.grow(:one)
p CvarGem::Registry.names, CvarGem::Registry.logged
CvarGem::Registry.reset
CvarGem::Registry.define(:four, 4)
p CvarGem::Registry.logged
CvarGem::Mixed.put(:a, 1)
CvarGem::Mixed.put("b", "two")
p CvarGem::Mixed.get(:a), CvarGem::Mixed.get("b"), CvarGem::Mixed.get("a")
CvarGem::Leaky.add(1)
CvarGem::Leaky.items << "text"
p CvarGem::Leaky.items, CvarGem::Leaky.add(:sym)
class CvarPlugin
  def call_it = "ran"
end
CvarGem::Plugins.register(:mine, CvarPlugin.new)
p CvarGem::Plugins.run(:mine), CvarGem::Never.none?(:x), CvarGem::Never.at(:x)

require "namedivar_gem"

# an ivar only an includer or a subclass assigns has the type they store (decision 643)
eager = NamedIvarGem::Eager.new.add("x").add("y")
p eager.names, eager.label, eager.mark
eager.share << "shared"
p eager.seen
eager.swap(NamedIvarGem::Special.new("swapped"))
p eager.names, eager.label
late = NamedIvarGem::Late.new
p late.label, late.share, late.mark
begin
  late.names
rescue NoMethodError => e
  p e.class
end
p late.start.add("z").names, late.label, late.mark, NamedIvarGem::Bare.new.label

require "attrwriter_gem"

# an attr writer nothing reaches leaves its ivar the type of its other writes (decision 644)
app = AttrWriterGem::App.new
p app.request, app.never, app.lazy.path
p app.call("/a").path, app.request.path, app.dynamic, app.sent, app.called
app.called = 3.5
objs = [app, nil] #: Array[untyped]
AttrWriterGem.poke(objs.first, "poked")
AttrWriterGem.set(objs.first, ARGV.first || "sent", [1])
p app.dynamic, app.sent, app.called

# `&block` with a nil passes no block
blocks = [nil, proc { |x| x + 1 }, :to_s] #: Array[untyped]
blocks.each { |b| p MaybeBlockGem.make(b).got }
builder = MaybeBlockGem::Builder.new
blocks.each { |b| p MaybeBlockGem.run(builder, b) }

# writes that share no type (decision 645)
hand = HandWriter.new
p hand.call.state
hand.state = 3.5
p hand.state
hand.state = "s"
p hand.state, hand.call.state
