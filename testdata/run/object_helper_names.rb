# Top-level classes named like rugaroo's generated `_X` helpers (spinel's bm_tree_walker_frames has `class Call`).
class Call
  def initialize(n) = @n = n
  def n = @n
end

class Copy
  attr_reader :n

  def initialize(n) = @n = n
end

class Ivars
  attr_accessor :n

  def initialize(n) = @n = n
end

class Other
  def n = 0
end

def helper_names_show(x) = x.n

[Call.new(1), Copy.new(2), Ivars.new(3), Other.new].each { |o| puts helper_names_show(o) }
c = Copy.new(4).dup
puts c.n
v = Ivars.new(5)
v.n += 1
p v.instance_variables, v.n
