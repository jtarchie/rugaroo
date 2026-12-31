# gem: gem_lenient
# load_path: gem_lenient
# Gem code compiled leniently (decision 410): constants a constant's value assigns, a container ivar reset to nil,
# and a nil in a multiple assignment; matrix's shapes (decision 414); attr_accessor(*CONST) (decision 427).
require "foo"
require "rescueleak"
require "jobish"
require "lazydrv"
require "ng"
require "mx"
require "ftpish"
require "primeish"
require "ctx"
require "seqish"
require "blkconst"
require "autoish_user"
require "autoish/lazy_width"
require "autoish/lazy_name"
require "outish"
require "nilish"
require "unitish"
require "pipeish"
require "ovr"
require "metaish"
require "rexish"
require "registryish_sub"
require "registryish_sub2"
require "arityish"
require "strapish"
require "prepish"
require "shapish"
require "walkish"
require "treeish"
require "casish"
require "seqviewish"
require "fwdblk"
require "redish"
require "nodish"
require "srcish"
require "slotish"
require "rngish"
require "dynish"
require "fwdish"
require "findish"
require "bufish"
require "ragelish"
require "cfgish"
require "methish"
require "cmpish"
require "sexpish"
require "capish"
require "hookish"
require "scanish"
require "iterretish"
require "readyish"
require "matchish"
require "sockish"
require "buildish"
require "prismish"
require "prism2ish"
require "lazyish"
require "captureish"
require "sharedivarish"
require "ancestorwalkish"
require "eqlnodish"
require "fetchish"
require "kwdefish"
require "hashsubsetish"
require "wrapcfg"
require "ewish"
require "consish"
require "kwposish"
require "dnewish"
require "narrowish"
require "restish"
require "splatish"
require "ivarownish"
require "lineish"
require "yieldvalish"
require "badgeish"
require "viewish"
require "lookish"
require "eachlineish"
require "hashslotish"
require "branchlocal"
require "webbish"
require "lasttokish"
p Foo::ORDERINGS
p Foo::FLAGS
p Foo::RETURN_IN_ORDER
p Foo.ordered?
g = Ng.new
p g.multi
p g.names, g.args
g.reset
p g.names, g.args
p g.multi
p g.sieve(10)
p g.upto_inf(3)
x = Mx.new([[1, 2], [3, 4]])
p x.solve(5..6)
p x.fill
p x.each_with_index.to_a
p x.columns([0, 1])
p Mx.build(2) { |i, j| i * 10 + j }
p x.map.to_a, x.collect(:diagonal).to_a
p x.find_index(4), x.index { |e| e > 2 }, x.find_index(:all, 9)
p x.strict_upper_even?
p Mx.diagonal(1, 2)
p Mx.ramp(4)
p x.twin_solve
p x.dyn_col
f = Ftpish.new
p f.parse("t", "2024.5"), f.parse("t", "2024"), f.parse("z", "q")
p Ftpish::KIND, f.connect, f.get, f.get("x"), f.drain("ab")
w = Ftpish::Wire.new
p f.push(w, "STAT"), w.sent, f.by_name("abc", "upcase")
p f.soft_require, f.forward(1, 2), f.pump, Ftpish::Proto.open("u", {}, false)
pr = Primeish.new
p pr.witness?(3, 2, 16), pr.witness?(3, 2, 5), pr.witness?(0, 2, 16)
p pr.scan([1, 2, 3], 2), pr.scan([1, 2, 3], 9)
gen = PrimeishFront.new.each
p gen.class, gen.next, gen.next
gen.rewind
p gen.next
seen = []
PrimeishFront.new.each { |v| seen << v }
p seen
g2 = PrimeishGen.new
e2 = g2.each
p e2.class, e2.next, g2.next
p PrimeishFront.new.each(PrimeishOddGen.new(9)).to_a
pw = PrimeishFront.new.each(PrimeishGen.new)
p pw.next, pw.next
pw.rewind
p pw.next
ua = PrimeishFront.new.each_any(PrimeishGen.new)
p ua.next, ua.next
ua.rewind
p ua.next
ub = []
PrimeishFront.new.each_any(PrimeishGen.new) { |v| ub << v }
p ub, PrimeishFront.new.each_any([4, 5]).next
p ua.method(:succ) == ua.method(:next), ua.method(:succ) == ua.method(:rewind), g2.method(:succ) == g2.method(:next)
p PrimeishBound.new.each(3) { |v| v * 10 }, PrimeishBound.new.each(0) { :value }
p PrimeishFront.new.each_any(PrimeishLast.new(3)) { |v| v * 10 }, PrimeishFront.new.each_any(PrimeishLast.new(0)) { :value }
p MxEigen.new(2, false).scale(0.25), MxEigen.new(1, true).scale(0.5)
c = Ctx.new
c.in_def = true
p c.in_def, c.in_class
sq = SubSeqish.new([3, 1, 2])
p sq.map { |e| e * 2 }, sq.sort, sq.to_h, sq.first_two, sq.each_with_index.to_a, sq.select(&:odd?)
p BlkConstWidth::INDEX > 0, BlkConstWidth::FIRST == BlkConstWidth::INDEX + 1, BlkConstWidth.idx == BlkConstWidth::INDEX
p AutoishUser.show
p Outish.new.build(%w[a bc]), Outish.new.build(%w[a bc]).bytesize, Outish.new.hex("x41")
p Unitish::NAMES.frozen?, Unitish::COUNT, Unitish::ARG.size
p Metaish::TYPE_COUNT, Metaish::TYPE_SET.include?(:sym)
p Rexish.new(":abc (12) word").tokens
rc = RegistryishSub.new
p rc.compile([:int, 1]), rc.compile([:str, "x"]), rc.compile([:sym, :y]), RegistryishSub.registry.keys.sort, Registryish.registry, RegistryishSub2.registry.keys, RegistryishSub2.new.compile([:float, 15])
p [Arityish.new, Arityish::Rest.new, Arityish::Pair.new].map { |n| n.arity_range.minmax }
st = Strapish.new
buf = +"s"
st.into(buf, "x")
p buf, st.build(%w[a b])
# an append through an element block reaches the element, as in MRI, or raises: never a silent copy
rows = [+"a", +"b"]
p(begin
  st.newlines(rows) == ["a\n", "b\n"] && rows == ["a\n", "b\n"]
rescue NotImplementedError
  true
end)
mixed = [["x"], +"b"] #: Array[untyped]
p(begin
  st.tails(mixed) == [["x", "!"], "b!"] && mixed[1] == "b!"
rescue NotImplementedError
  true
end)
p st.tails([["y"]])
# a module only ever prepended, with its own include (decision 444): its methods and its module's are the class's
p Prepish::Calc.calculate([1, 2])
p Prepish::Calc.calculate([1, 2], discount: true)
p Prepish::Calc.ancestors.first(3)
# nested destructuring over pairs of pairs; `&order`, a Symbol or a lambda when it runs; reduce(&:join) with a forwarded block (decision 444)
sh_parts = [Shapish::Rng.new(5), Shapish::Nd.new("x", 1), Shapish::Nd.new("y", 9), Shapish::Rng.new(12), Shapish::Nd.new("z", 14), Shapish::Rng.new(20)]
p Shapish::Safe.new.on_and(sh_parts)
sh_f = Shapish::Fmt.new
p sh_f.offense?(1), sh_f.offense?(2), sh_f.offense?(3)
p Shapish::Finder.new(true).targets(%w[bbb a cc dddd]), Shapish::Finder.new(false).targets(%w[bbb a cc])
sh_a = Shapish::Al.new
p sh_a.for_args(Shapish::Nd.new("n", 0)), sh_a.for_args(Shapish::Nd.new("n", 0)) { |r| "!#{r.pos}" }
sh_st = { files: %w[bbb a cc dddd], n: 1 } #: Hash[Symbol, untyped]
p Shapish::Finder.new(true).targets_any(sh_st), Shapish::Finder.new(false).targets_any(sh_st)
# reduce(&:join) over untyped elements: the Hash arm, where a String is no pair, raises instead of failing in Go
rd_a = Redish::Al.new
rd_nodes = [Redish::Nd.new([Redish::Leaf.new("a"), Redish::Nd.new([])]), Redish::Nd.new([Redish::Leaf.new("q"), Redish::Leaf.new("r")])]
rd_nodes.each { |n| p rd_a.for_args(n), rd_a.for_args(n) { |r| "!#{r.src}" } }
# rubocop-ast's shapes (decision 444): a module's override of a method of the module it includes, match(re, pos) with
# \G, \R, an Enumerator's to_enum, yield(*node), flat_map of a value or an Array, a Set splatted into arguments
Nodish.demo.each { |v| p v }
# a Range through `lines[*args]`, Set.new of an untyped list, to_enum(:scan, re).map { Regexp.last_match }, Module#<=>
Srcish.demo.each { |v| p v }
# a class's own method of another arity under one of a module its module includes (decision 444)
p Slotish::Line.new.run("abc"), Slotish::Other.new.run
# a Range subclass whose initialize calls super(first, last), with infinite bounds (decision 444)
Rngish.demo.each { |v| p v }
# untyped receivers (decision 444): Set.new of an untyped list, a sentinel keyword default with its own ==, an each
# shared by classes through one dispatcher arm, blockless none?/any? beside block forms, find with next, and an each
# whose block edits its String elements in place
Dynish.demo.each { |v| p v }
Fwdish.demo.each { |v| p v }
Findish.demo.each { |v| p v }
Bufish.demo.each { |v| p v }
# enum_for(__method__, named: named), a Range through an untyped `[]`, Array#<=> answering nil for classes that do not
# compare, a break in a block whose call is assigned (decision 444)
Cmpish.demo.each { |v| p v }
# a to_s (an alias) and an inspect that take an optional argument are the object's string forms (decision 444)
Sexpish.demo.each { |v| p v }
# enum_for(__method__, named: named) in a mixin's method whose keyword default is a sentinel constant (decision 444)
Capish.demo.each { |v| p v }
# super from a class into a module it includes, before the superclass; scan with a block reading Regexp.last_match,
# fill(v, start, len) on an untyped Array, Dir.glob of several patterns (decision 444)
Hookish.demo.each { |v| p v }
Scanish.demo(__dir__).each { |v| p v }
# self.class.new over subclasses whose initialize takes another count; scan's last match on an untyped String (decision 444)
Readyish.demo.each { |v| p v }
# rubocop-ast's generated matcher for a nested any-order pattern, as the condition of `return unless` (decision 444)
p Matchish.demo
# an untyped parameter written over a placeholder ivar widens it, as a typed one of another class does (decision 458)
s = Sockish.new
p s.connect("h"), s.reuse
# a call with a block takes Matrix.build's value, not its Enumerator (decision 460)
bl = Buildish.build(2) { |i, j| i >= j ? 1 : 0 }
p bl.lower?, bl.to_s
# a parameter reassigned from a call that takes it, unpack("U*"), an Integer case as a switch, `stack[-n, n]` (decisions 465-467)
Ragelish.demo.each { |v| p v }
# a forwarded each_key called without a block answers the target's Enumerator (decision 444)
p Cfgish.demo
# a Method object called with a block yields to it (decision 444)
p Methish.demo
# a gem's own iterator as a value: the break's value, nil when it runs to its end (decision 475)
wu = WalkishUser.new(Walkish.new([1, 3, 4, 6]))
p wu.first_even(2), wu.first_even(7)
# `map! { ... }.flatten!` in one step keeps a typed Array's elements (decision 482)
tree_root = Treeish.new(:root)
tree_group = Treeish.new(:group)
tree_group.children << Treeish.new(:a) << Treeish.new(:b)
tree_root.children << Treeish.new(:x) << tree_group << Treeish.new(:drop)
p tree_root.flatten_groups, tree_root.flatten_groups
# a forwarded block converts what the callee yields (decision 484)
fwd_root = Fwdblk::Cn.new(nil, :z)
fwd_mid = Fwdblk::Cn.new(fwd_root, :a)
fwd_leaf = Fwdblk::Cn.new(fwd_mid, :b)
p Fwdblk.of(fwd_leaf).excl(Fwdblk.of(fwd_mid)), Fwdblk.of(fwd_leaf).excl(Fwdblk.of(fwd_leaf))
# prism's translation in miniature (decision 496)
prismish = Prismish.new("héllo ; world\n  two\n three", [true, false, true])
p prismish.semicolon(6, 9), prismish.semicolon(0, 3), prismish.semicolon(6, nil)
p prismish.semicolon_typed(6, 9), prismish.semicolon_typed(6, nil)
p prismish.kept_lines
p prismish.percent?("%i["), prismish.percent?("["), prismish.percent?(nil)
p prismish.least_indent(["  a", " b"]), prismish.least_indent([])
# prism 2's load_nodes in miniature (decision 513)
prism2ish = Prism2ish::Loader.new.load([0, 1, 0, 2, 3, 2])
puts prism2ish
p prism2ish.names if prism2ish.is_a?(Prism2ish::Many)
lazy_src = LazyishSrc.new(3, [LazyishLazy.new, 1].first)
p lazy_src.ast, lazy_src.toks
plain_src = LazyishSrc.new(2, [LazyishBase.new, 1].first)
p plain_src.ast, plain_src.toks
# yield(*captures) into |*args| (decision 497)
captureish = Captureish.new
p captureish.on_and([[:v, :lo, :v, :hi], 1].first), captureish.matcher([[:v, :lo, :v, :hi], 1].first)
# two included modules setting one ivar share it (decision 497)
shared_cop = SharedIvarHashCop.new
shared_cop.on_hash(4, 2)
shared_cop.on_hash(1, 5)
p shared_cop.out, shared_cop.column_delta, SharedIvarArrayCop.new.run([0, 3])
# a blockless reverse_each on a dynamic Enumerator (decision 497)
walk_node = AncestorWalkish.new(:casgn, AncestorWalkish.new(:class, AncestorWalkish.new(:begin, AncestorWalkish.new(:module, nil))))
walk_any = [walk_node, 1, "s"].first
p AncestorWalkishCop.new.public_send(:run, walk_any), AncestorWalkishCop.new.others(walk_any)
# a gem class's own eql? and hash key Array#& and uniq (decision 497)
eql_a = [EqlNodish.new(:lvar, [:date]), EqlNodish.new(:send, [:start])]
eql_b = [EqlNodish.new(:lvar, [:date]), EqlNodish.new(:send, [:finish])]
eql_r = EqlNodishInter.new.first_common([eql_a, 1].first, [eql_b, 1].first)
p eql_r&.type, (eql_a & eql_b).size, eql_a.uniq.size, [eql_a[0], eql_b[0]].uniq.size, { eql_a[0] => 1 }[eql_b[0]]
# Hash#> on an untyped Hash (rubocop's `@options > { cache: 'false' }`)
p HashSubsetish.new([{ cache: "false", parallel: true }, 1].first).invalid, HashSubsetish.new([{ parallel: true }, 1].first).invalid
# fetch with a default of another class than the values (rubocop's YodaCondition#reverse_comparison)
p Fetchish.reverse(:<), Fetchish.reverse(:==), Fetchish.sized("a"), Fetchish.sized("b")
p Fetchish.reverse([:>=, 1].first), Fetchish.reverse([:!=, 1].first), Fetchish.reverse(["<", :x].first)
# a keyword defaulting to another parameter, of another class than its explicit values (rubocop's SafeNavigation#report_offense)
kw_node = { node: Kwdefish::Node.new("if"), size: 1 }[:node] # untyped, as rubocop's AST node is
kw_extra = [7, 8]
p Kwdefish.report(kw_node, *kw_extra) { |n| n + 1 }, Kwdefish.report(kw_node, 1, span: Kwdefish::Span.new(1, 2)), Kwdefish.report(kw_node, span: Kwdefish::Span.new(3, 4))
# a parameter holding a wrapper or a Hash of anything: each member of what it holds is reached (type graph)
cfg_check = Wrapcheck.new(Wrapcfg.new({ "Style" => { "Enabled" => "pending", "Max" => 3 }, "Top" => "x" }))
cfg_check.validate
p cfg_check.seen
# end_with?(*list) on an untyped receiver, the list empty at run time: false, as MRI's (rubocop's ResultCache.digest)
p Ewish.pick({ a: "main.rb", b: 3 }[:a])
# each_cons(2) { |a, b| }: the yielded Array spreads over the block's parameters (rubocop's BlockAlignment)
p Consish.new.target("ab", ["a", "abc"]), Consish.new.target("z", [])
# keywords to a method that takes none are a trailing Hash in its *args (kramdown's new_block_el)
kw_box = Kwposish.make(:header, nil, nil, level: 1, raw_text: "t")
p kw_box.type, kw_box.options
# a constructor reached only through an untyped class value takes what that call passes (kramdown's StringScanner)
p Dnewish.make([Dnewish::Scan, 1].first, "a", nil).line, Dnewish.make([Dnewish::Scan, 1].first, "b", 7).line
# a write inside a branch ends an is_a? narrowing for what follows the branch (rubocop's ConfigLoaderResolver#merge_with_default)
narrow_extra = { b: { y: 2 }, c: "wide" }
p Narrowish.new.fold({ a: { x: 1 }, b: { x: 1 }, c: { x: 1 }, d: 4 }, narrow_extra)
# `a, b = nil`, a rest, the targets after it and a nested target each take what the value gives them (decision 244)
p Restish.new(true).pick, Restish.new(false).pick, Restish.new(true).split(%w[a b c d]), Restish.new(true).nested([:k, [2, 9]])
# a dynamic call's arguments before its splat land by position (liquid's context.invoke(filter_name, output, *filter_args))
p Splatish.new.direct, Splatcall.new.run([Splatish.new, 1].first, ["y"]), Splatcall.new.run([Splatish.new, 1].first, ["y", "!"])
# sibling subclasses of a base that never names @builder own one field each (Racc::Parser's parsers)
p Ivarown.new.run("a"), Ivarother.new.run(:b), Ivarown.new.label
# a line table built from a typed literal and untyped pushes reaches a private method by value, not a copy (Parser::Source::Buffer#bsearch)
p Lineish.demo([+"ab\ncd\nef", 1].first)
# a typed Array behind an untyped value, read by find/select/any?/map in place: a find stops at its hit, a push in the block is seen
p Viewish.run(Viewish::Src.new([[+"a", "b", "c"], 1].first))
p Viewish.prefix([{ a: 1, b: 2, c: 3 }, 1].first), Viewish.prefix([[[:a, 1], [:c, 2]], 1].first)
# a typed Hash behind an untyped value: fetch finds a key in place, and runs its block only on a miss
p Lookish.run(Lookish::Cfg.new([{ "a" => ["x"], "b" => nil }, 1].first), [[4, 5], 1].first)
# an inspection loop: the source its block answers the yield, and the pair it returns destructured (Runner#do_inspection_loop)
p Yieldvalish.demo(["a", 1].first)
# a registry: a Hash iterated before it is filled, sorted by its pairs, and an is_a? splitting its values (Cop::Registry)
p Badgeish.demo(["a", 1].first)
# an iterator with keywords on an untyped value, with and without a block (Layout/EndOfLine)
p Eachlineish.new({ s: "a\nb\nc\n", n: 1 }).run
# a fused `h[k] += 1` on a Hash of untyped keys with a String key (CommentConfig#handle_switch)
p Hashslotish.new({ up: true, k: :z }).run
p Hashslotish.new({ up: false, k: "a" }).run
# a local assigned in one branch only, passed on from a block (Style/GuardClause#register_offense)
p Branchlocal.new({ long: false }).reg(1), Branchlocal.new({ long: true }).reg(1)
# a web framework's `class << self`: load-time guards, a class variable, new kept as new! (Sinatra::Base)
p Webbish.demo
# a method generated twice because a rescue clause's raise did not compile at first (redis-client, decision 598)
p Rescueleak.new(1).run { |c| [c, 1] }, Rescueleak.new(0).run(again: false) { |c| [c, 2] }
begin
  Rescueleak.new(2).run
rescue Rescueleak::Down => e
  p e.message
end
# a file required inside a block, and 2**64 as a part of a constant that fits (redis-client, decision 599)
puts Lazydrv.driver(:plain).new("here")
p Lazydrv::RANGE.begin, Lazydrv::RANGE.end, Lazydrv::FLOOR
# the shapes sidekiq is written in (decision 608)
class Jobishbase
  include Jobish
  options("queue" => "low")
end
class Jobishsub < Jobishbase
end
p Jobishbase.options_hash, Jobishbase.retry_block, Jobishsub.options_hash
jobish = Jobish::Runner.new
p jobish.options_of([Jobishsub, 1].first), jobish.options_of([String, 1].first), jobish.options_of([2, "x"].first)
p jobish.multi { |box| box.add("mine") }
p jobish.reload([21, "x"].first), jobish.tagged, jobish.starts
p jobish.bucket([25, "x"].first), jobish.missing([%w[a b c], 1].first, [[1, nil, 3], 1].first)
p jobish.batches([[1, 2, 3], 1].first), jobish.nonce
# blocks sent to an untyped Range or Enumerator, of the program's element types and of what each_slice makes (decision 302)
viewed = [1..3, "a".."c", [3, 1].each, [3, 1, 2].each.each_slice(2), [3, 1, 2].each_with_index.each_cons(2)] #: Array[untyped]
viewed.each { |x| Seqviewish.seen(x).each { |row| p row } }
p Seqviewish.grown([1, 2, 3]), viewed.map { |x| Seqviewish.returned(x) }
# a local rebound by &&= is no longer the Array's String (decision 331)
lasttok = Lasttokish.new("a ,b ")
p lasttok.trim("zz,yy ".split(",").last), lasttok.list
# a case's arms by what an untyped receiver holds (decision 428)
CasNode = Struct.new(:whens, :cond) do
  def lit? = !cond.nil?
end
cas = Casish.new
lits = CasNode.new([CasNode.new([], true), CasNode.new([], :b)], nil)
cas.on_case(CasNode.new([lits, CasNode.new([CasNode.new([], nil)], nil)], nil))
cas.on_case(CasNode.new([], true))
cas.on_case(CasNode.new([], false))
p cas.seen
p cas.merged({ "a" => { 1 => 2 }, "b" => [1], "c" => 3 }, { "a" => { 3 => 4 }, "b" => [2], "c" => 4 })
cas_a = CasNode.new([], "a")
p cas.static([cas_a, CasNode.new([cas_a, cas_a], :begin)]), cas.static([CasNode.new([CasNode.new([], 1)], :begin), cas_a])
causes = Causes.new
causes.guard(:a) { raise "one" }
causes.guard(:b) { Integer("x") }
causes.each { |e, cop| p e&.message, cop }
p causes.elements([Causes::Tree.new([1, nil, 2]), 1].first), causes.elements([nil, 1].first), causes.elements([{ a: 1 }, 1].first)
p causes.stars("a*b**".match(/.*/)), causes.largest(["%s", "%d"]), causes.largest(["%1$s %3$s"])
p Extish::Corrector.remove("abc", 2), Extish::Cop.new.go(3)
evalish = Evalish::Branch.made([Evalish::Leaf.new([1]), Evalish::Branch.made([])])
Evalish.walk(evalish) { |n| p n.end?, n.class.end?, n.kids.size }
p Evalish::Leaf.respond_to?(:made), Evalish::Branch.respond_to?(:made)
Iterretish::Walk.new([1, 2, 4]).on(1)
Iterretish::Walk.new([1, 3, 4]).on(1)
Iterretish::Walk.new([1, 3, 4]).on(7)
Iterretish::Walk.new([1, 3, 4]).nested(7)
begin
  Iterretish::Walk.new([1, 3]).each_plain(1) { raise ArgumentError, "x" }
rescue ArgumentError => e
  puts e.message
end

# a gem's def that yields and then answers a literal or a call's value keeps that value (decision 649)
pipe_client = Pipeish::Client.new
pipe_client.pipelined { |c| c << "alone" }
pipe_ran = pipe_client.pipelined { |c| c << "get" }
p pipe_ran, pipe_client.pipelined { |_c| nil }

# a gem's override answering another class than the method it overrides, called through the parent (decision 650)
p Ovr.make(:rx).params("bc"), Ovr.make(:eq).params("a"), Ovr.make(:eq).params("z")
ovr_m = Ovr.make(:rx).match("bd")
p ovr_m && ovr_m[0], Ovr.make(:fwd).params("cd")

# a gem's `if x.nil?` on an object of its own class that holds an untyped nil
nil_pools = [Nilish::Pool.new(4), nil, 1]
[0, 1].each do |i|
  v = nil_pools[i] #: untyped
  p Nilish.kind(v), (Nilish.via(v) rescue $!.message)
end
p Nilish.via(Nilish::Pool.new(5)), Nilish.kind(Nilish::Pool.new(6))
