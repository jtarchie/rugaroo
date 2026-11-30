# decision 538: Array[A | B] from the literals breaks `x.f`, so the union is demoted and the pass rerun (own file: program-wide)
class A
  def f = 1
end

class B
  def g = 2
end

class H
  attr_reader :xs

  def initialize(xs) = @xs = xs
end

H.new([A.new])
h = H.new([B.new])
p(h.xs.map { |x| x.respond_to?(:f) ? x.f : x.g })
p(H.new([A.new]).xs.map { |x| x.respond_to?(:f) ? x.f : x.g })
