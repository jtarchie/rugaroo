# A program's own Hash#dup: super is Kernel#dup (a plain copy, not this method again), a literal key and
# value go into the generic copy, and the prelude's merge does not route through it.
class Hash
  def dup
    r = super
    r["d"] = 1
    r
  end
end

h = {}
p h.dup
p({}.dup)
q = {}.dup
p q

s = { "a" => 2 }
p s.dup
p s

dflt = Hash.new(5) #: Hash[String, Integer]
c = dflt.dup
p c["missing"]

p({ a: 1 }.merge({ b: 2 }))
p({ a: 1 }.merge({ a: 3 }) { |_k, x, y| x + y })

n = { "x" => nil }
p n.dup

class Array
  def push_one
    self << 1
    self
  end
end
p [2].push_one
