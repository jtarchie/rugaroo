class Point
  def to_ary = [1, 2]
  def to_hash = {x: 1}
  def dig(*keys) = keys
end

o = Object.new
def o.to_ary = [3, 4]
a, b = o
p [a, b]

p Array.try_convert(Point.new)
p Hash.try_convert(Point.new)
p({pt: Point.new}.dig(:pt, :x))
