# gem: gem_survey4/lib
# load_path: gem_survey4/lib
require "survey4"

class App < Tm::T
end

class Pm
  def a = 1
  protected def b = 2
  private def c = 3
  def self.k = 4
end

class Pn < Pm
  def d = 5
end

# instance variables of blocks stored in the class body and run by instance_eval
def survey4_41
  h = Lx::Html.new
  h.run
  h.at(:root)
  p h.count, h.instance_variables
end

# to_s of an exception that holds its object
def survey4_42
  s = Cl::St.new("root")
  p s.rule(1)
  s.close
  begin
    s.rule(2)
  rescue Cl::Closed => e
    puts e.message, e.state.name
  end
end

# a Hash subclass's own each and keys
def survey4_43
  a = Ih::IHash.new
  a[:x] = 1
  b = Ih::IHash.new(a)
  b[:y] = 2
  b.each { |k, v| p [k, v] }
  p b[:x], b.keys
  p b.map { |k, v| [k, v] }
  p b.to_a
end

# enum_for of a method that yields, with arguments
def survey4_44
  s = Th::Style.new(Th::Theme.new, fg: "abc", bold: true, rules: ["x: y"])
  puts s.render(".a")
  s.render(".b") { |l| puts l }
  puts Th::Style.new(nil).render(".c").inspect
end

# a container subclass's own each answers Enumerable's methods
def survey4_45
  h = Ow::H.new
  h[:a] = 1
  a = Ow::A.new
  a << 1 << 2
  [h, a, { z: 1 }, [[1, 2]]].each do |x|
    p Ow.keys(x), Ow.some(x)
    p Ow.sums(x) unless x.is_a?(Ow::A)
    Ow.all(x)
  end
end

# a module's initialize calls super through to the next module's
def survey4_46
  p App.new.init, App.new([1], { a: 2 }).args, Tm::G.new([3]).init, Tm::T.new([4], {}, { z: 1 }).init
end

# an abstract each that takes an argument
def survey4_47
  [Jq::HashS.make, Jq::Moz.new, Jq::HashS.new({ a: 1 })].each do |s|
    s.each { |x| p x }
    p s.each("a") { |x| p x }.class
  end
  p Jq::Moz.new.each.to_a
end

# public_methods
def survey4_48
  x = Pn.new
  p x.public_methods.include?(:a), x.public_methods.include?(:b), x.public_methods.include?(:c), x.public_methods.include?(:d)
  p x.public_methods & ["d", :d]
  p Pn.public_methods.include?(:k)
  p Pm.new.public_methods(false).include?(:a)
end

# method(name) with a computed name
def survey4_49
  k = Nm::Kid.new
  %w[run over again size size= help hidden].each { |n| p Nm.arity(k, n), Nm.about(k, n.to_sym) }
  p Nm.arity(Nm::Base.new, :over), Nm.pub(k, :hidden), Nm.pub(k, "run")
end

# elements that are Arrays, in sort! and each of a nilable list
def survey4_50
  Sc.go
end

# an override answers a Hash subclass
def survey4_51
  p Hs::Opts.new("z" => 1).parse(["q"]).class
  p Hs::Opts.new.parse(["q"])[:q]
  p Hs::Args.new.parse(["q"])[:q]
end

# to_hash of a Hash subclass answers a plain Hash
def survey4_52
  i = Tw::Ind.new(a: 1)
  p i.to_hash, i.to_hash.class, i.to_h2.class, i.merge!(b: 2).class
  p Tw::Grp.new.go
end

# a nil Hash key
def survey4_53
  s = []
  Gh::Grp.help(s)
  p s
end

# delete(nil), then a String key
def survey4_54
  p Nk.a
end

# instance_eval of another object's variables
def survey4_55
  a = Ie::Jar.new
  b = a.dup.add(2)
  p a.store, b.store, Ie.peek(b)
end

# each with an optional argument, and Enumerable
def survey4_56
  [Jr::HashS.make, Jr::Moz.new, Jr::HashS.new({ a: 1 }), Jr.get(:hash, nil)].each do |s|
    s.each { |x| p x }
    p s.each("a") { |x| p x }.class, s.empty?, s.to_a
  end
end

# a = b = nil gives each its own nil
def survey4_57
  p Sd.parse("10:20-5-jan-99"), Sd.parse("5-feb-2020-1:2"), Sd.parse("x")
end

# a Set subclass's own each
def survey4_58
  p Oe.f(Oe::E.new([1])), Oe.f(Oe::F.new([2])), Oe.f(Oe::A.new([1, 2])), Oe.f(Oe::B.new([1])), Oe.f(Oe::C.new([3])), Oe.f(Oe::D.new([4])), Oe.f([5]), Oe.f({ 1 => 2 })
end

# an Array literal picked by a condition takes other classes' objects
def survey4_59
  puts Tt::T.new(true).add(1).add(:s).to_s, Tt::T.new(false).add(2).to_s
end

# wrappers of core methods, Kernel's module functions, a missing superclass, prepend(self), to_json without json
def survey4_60
  p Ms.ok
  begin
    Ms.sub
  rescue NameError => e
    puts e.message
  end
  kap 3
  "s".send(:kap, 4)
  Kernel.kap(5)
  puts Tgt.new.hi
  p Js.r(3)
  begin
    Js.j(3)
  rescue NoMethodError => e
    puts e.message
  end
end

# map! gives an untyped Hash's keys another type
def survey4_61
  puts Mb::F.new({ b: 1, a: [2, "x"] }, { sort: true }).out
  p Mb.ks({ a: 1 }), Mb.ks({ "q" => :z }), Mb::Held.new.keys
end

# @@a = @@b = nil
def survey4_62
  p Cv::I.new.go
end

# a macro that renames the def it is given
def survey4_63
  puts L.new.__loaded("a"), L.new.__other
  p L.private_method_defined?(:other)
  p A3.new(4).mod
end

# a String appended in tap
def survey4_65
  p Tp.all([1, "b"]), Tp.arr(2)
  Tp.ls("z", c: false) { |s| puts s }
end

# each(&:upcase!)
def survey4_66
  go66
end

survey4_41
survey4_42
survey4_43
survey4_44
survey4_45
survey4_46
survey4_47
survey4_48
survey4_49
survey4_50
survey4_51
survey4_52
survey4_53
survey4_54
survey4_55
survey4_56
survey4_57
survey4_58
survey4_59
survey4_60
survey4_61
survey4_62
survey4_63
survey4_65
survey4_66
