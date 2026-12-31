# Features that change the Go rugaroo writes for the whole program (decision 642). Each is a case like any other: the
# cases beside it must still answer the same. What comes before `# run` is at the top level.

# case: compare_by_identity on a hash
h = {}.compare_by_identity
k = [1]
h[k] = 1
p h[k], h[[1]], h.size

# case: compare_by_identity on a set
s = Set.new.compare_by_identity
s << [1] << [1]
p s.size

# case: frozen object
class Frozen_ID
  attr_accessor :n #: Integer

  #: (Integer) -> void
  def initialize(n)
    @n = n
  end
end
# run
o = Frozen_ID.new(1).freeze
begin
  o.n = 2
rescue FrozenError
  puts "frozen"
end
p o.n, o.frozen?

# case: frozen containers
a = [1, 2].freeze
h = { a: 1 }.freeze
s = Set[1].freeze
p a.frozen?, h.frozen?, s.frozen?, "x".dup.frozen?

# case: Hash subclass
class Upper_ID < Hash
  def [](key) = super(key.to_s.upcase)
end
# run
h = Upper_ID.new
h["A"] = 1
p h["a"], h["b"], h.size

# case: Array subclass
class Stack_ID < Array
  def top = last
end
# run
s = Stack_ID.new
s << 1 << 2
p s.top, s.size, s.is_a?(Array)

# case: String subclass
class Name_ID < String
  def shout = upcase + "!"
end
# run
p Name_ID.new("a").shout, Name_ID.new("b") == "b"

# case: Set subclass
class Seen_ID < Set
  def seen?(x) = include?(x)
end
# run
s = Seen_ID.new
s << 1
p s.seen?(1), s.seen?(2)

# case: reopened Array
class Array
  def second_ID = self[1]
end
# run
p [1, 2].second_ID

# case: reopened String
class String
  def shout_ID = upcase + "!"
end
# run
p "a".shout_ID

# case: reopened Integer
class Integer
  def double_ID = self * 2
end
# run
p 4.double_ID

# case: reopened Hash
class Hash
  def pairs_ID = to_a.size
end
# run
p({ a: 1 }.pairs_ID)

# case: method_missing
class Ghost_ID
  def method_missing(name, *args) = "#{name} #{args.size}"
  def respond_to_missing?(name, all = false) = true
end
# run
p Ghost_ID.new.boo(1, 2), Ghost_ID.new.respond_to?(:zzz)

# case: $_
$_ = "line"
p $_

# case: $~
"abc" =~ /b(c)/
p $~, $1

# case: each of its own
class List_ID
  include Enumerable #[Integer]

  #: () { (Integer) -> void } -> void
  def each
    yield 3
    yield 1
  end
end
# run
p List_ID.new.sort, List_ID.new.include?(3), List_ID.new.first

# case: == and hash of its own
class Point_ID
  attr_reader :x #: Integer

  #: (Integer) -> void
  def initialize(x)
    @x = x
  end

  def ==(other) = other.is_a?(Point_ID) && x == other.x
  alias eql? ==
  def hash = x.hash
end
# run
p({ Point_ID.new(1) => :a }[Point_ID.new(1)], [Point_ID.new(1)].include?(Point_ID.new(1)))

# case: to_str and to_ary
class Path_ID
  def to_str = "path"
  def to_s = "path"
end
# run
p "a/" + Path_ID.new, ["a", Path_ID.new].join("-")

# case: a hash with a default block
h = Hash.new { |hash, k| hash[k] = k.to_s } #: Hash[Integer, String]
p h[1], h
