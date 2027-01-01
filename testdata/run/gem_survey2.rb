# gem: gem_survey2/lib
# load_path: gem_survey2/lib
require "survey2"

# a Hash subclass's [] alias, new on self and on a held class
def survey2_13
  p Ms[{ a: 1 }]["a"], Ms.new({ b: 2 }).size, Ms.mk({ c: 3 }), Ms.mk2({ d: 1 }, 7)["q"], Ms.mk2.size, Ms.new.again({ z: 1 }), Ms::X
  p Mu.mk({ a: 1 }).class, Mt.mk({ b: 1 }), Mt.mk.class
end
survey2_13

# a Hash subclass's own merge over dup, and a module's super into Time#strftime
def survey2_15
  d = Dh.new
  d[:a] = 1
  e = d.merge({ b: 2 })
  p d, e, e.class
  p d.merge({ a: 5 }) { |_, o, n| o + n }
  p Tw.at(0).strftime("%Y %Z")
end
survey2_15

# inspect(*a) and to_s(*a) over a Set, a Hash and an object
def survey2_16
  s = Cs.new
  s << 1
  puts s, s.inspect
  h = Ch.new
  h[1] = 2
  puts h.to_s, h.inspect
  [Ob.new, h].each { |x| puts x.to_s }
  puts Ob.new
end
survey2_16

# one module's super into a core method and a class's own
def survey2_17
  p Tz.at(0).strftime("%Y %Z"), Tx.new.strftime("a%Z"), Ts.new.strftime(:q)
  [Tz.at(0), Tx.new].each { |t| p t.strftime("%Z") }
end
survey2_17

# alias_method sent in self.included, and Dir.foreach
def survey2_18
  h = Hh.new
  h[1] = 2
  p h, h.hash_inspect, Pl.new
  p files("#{__dir__}/gem_survey2/lib/survey2")
  each_file("#{__dir__}/gem_survey2/lib/survey2") { |f| p f if f == "pure.rb" }
  p Dir.each_child("#{__dir__}/gem_survey2/lib/survey2").to_a
  p H2.new, H3.new, H3.new.hash_inspect, H3.new.extra
end
survey2_18

# a file that opens with a missing gem under rescue LoadError; Gem::Deprecate
def survey2_20
  p Im.go, Im::W
end
survey2_20

# map.with_index on an untyped receiver
def survey2_21
  u = Ue.new
  [["a", "b"], [1, 2]].each { |x| p u.a(x), u.b(x), u.c(x), u.e(x) }
  p u.a("a b".split(" ")), u.a(1..3)
  p u.g({ a: 1, b: 2 }), u.g([[1, 2], [3, 4]])
end
survey2_21

# !~ on a Regexp
def survey2_22
  n = Nm.new
  p n.a("::1"), n.a("[::1]"), n.a(nil), n.b(/x/, "axb"), n.b("axb", /x/), n.b(/x/, nil), n.b(:axb, /q/), n.c("a"), n.c(:b), n.c(nil)
  n.c("za"); p $~
  p(/(b)/ !~ "abc", $1)
end
survey2_22

# a Module.new marker in an ivar, then a String?
def survey2_23
  q = Qq.new("b=1&a=2")
  p q.nq, q.nq, q.nq(:sorted)
  p Qq.new(nil).nq, Qq.new("").nq
end
survey2_23

# super in an iterator, and through an alias of one
def survey2_24
  f = Front.new
  f[:a] = 1; f["b"] = :two
  f.each_pair { |k, v| p [k, v] }
  f.each { |k, v| p [k, v] }
  f.each_key { |k| p k }
  f.each_value { |v| p v }
  p f.key(:two), f.key(9)
  f.each_pair { |k, v| break }
  p f.key(1)
end
survey2_24

# a signed block passed on with &
def survey2_27
  m = Mem.new
  p Bk.new(m).go
  p m.transaction { m.add(:b, 2); 5 }, m.get(:b)
end
survey2_27

# a signed -> Money from new in an extended module
class MonSub < Mon; end

def survey2_28
  puts Mon.empty.show, Mon.zero("X").show, Mon.us(5).show, Mon.us(5).dup_with(f: 7).show
  p MonSub.us(3).class, MonSub.us(3).show
end
survey2_28

# an untyped <=> signature under Comparable
def survey2_29
  a, b = Cur.new(1), Cur.new(2)
  p a < b, a == b, a.clamp(b, b).n, [b, a].sort.map(&:n), [a, b].max.n, a <=> b, a.between?(a, b)
end
survey2_29
