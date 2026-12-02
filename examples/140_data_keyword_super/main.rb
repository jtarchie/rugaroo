Point = Data.define(:x, :y) #: [Integer, Integer]

# A Data subclass whose initialize takes keywords, with a default, and passes them on.
class Point3 < Point
  def initialize(x:, y: 1, **rest)
    super(x:, y:, **rest)
  end
end

p Point3.new(x: 5)
p Point3.new(x: 5, y: 6).to_h

begin
  Point3.new(x: 1, z: 3)
rescue ArgumentError => e
  puts e.message
end
