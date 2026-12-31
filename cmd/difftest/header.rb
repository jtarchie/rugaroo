# needs: Str
class Str < String; end
# needs: Ary
class Ary < Array; end
# needs: Hsh
class Hsh < Hash; end
# needs: St
class St < Set; end
# needs: Pt
Pt = Struct.new(:x, :y)
# needs: Card
class Card
  include Comparable
  attr_reader :n #: Integer

  #: (Integer) -> void
  def initialize(n)
    @n = n
  end

  def <=>(other) = other.is_a?(Card) ? n <=> other.n : nil
  def inspect = "Card(#{n})"
end
# needs: Bag
class Bag
  include Enumerable #[Integer]

  #: (*Integer) -> void
  def initialize(*xs)
    @xs = xs
  end

  #: () { (Integer) -> void } -> void
  def each(&block) = @xs.each(&block)
  def inspect = "Bag(#{@xs.join(",")})"
end
# needs: u
#: (untyped) -> untyped
def u(x) = x
# needs: show
#: (untyped) -> void
def show(x)
  puts x.inspect
end
# needs: kind
#: (untyped) -> String
def kind(x)
  case x
  when String then "String"
  when Array then "Array"
  when Hash, Set then "Hash or Set"
  when Comparable then "Comparable"
  when Enumerable then "Enumerable"
  else "other"
  end
end
# needs: e
#: [T] (Integer, T) -> T
def e(n, x)
  puts "e#{n}"
  x
end
