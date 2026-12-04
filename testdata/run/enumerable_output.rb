class Pair
  include Enumerable
  def each
    yield 1
    yield 2
  end
end
p Pair.new.reject { |x| puts "block #{x}" }
n = 0
r = Pair.new.reject { |x| n += x; nil }
p r, n
p Pair.new.reject { |x| print "b#{x} " }
m = 0
p Pair.new.reject { |x| m += x if x > 5 }, m
p [1, 2].reject { |x| puts "a#{x}" }
