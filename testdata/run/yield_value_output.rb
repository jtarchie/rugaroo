# The value of a method that ends in a loop that yields is the loop's, where a call reads it (decision 669). Each is called
# by one name only: a name whose value nothing reads stays a Go iterator.

def each_num(n) = [1, n].each { |x| yield x }
p(each_num(3) { |v| p v })

def count_to(n) = n.times { |i| yield i }
got = count_to(2) { |v| p v }
p got

def up_while(n)
  i = 0
  while i < n
    yield i
    i += 1
  end
end
p(up_while(2) { |v| p v })

def each_opt = { a: 1, b: 2 }.each { |k, v| yield k, v }
p(each_opt { |k, v| p [k, v] })

def indexed(xs)
  xs.each_with_index { |x, i| yield x, i }
ensure
  puts "indexed"
end
puts "#{indexed(%w[x y]) { |x, i| puts "#{x}#{i}" }.size} items"

# Through a subclass: `def go(...) = super` compiled to Go that did not build.
class Base
  def walk(n = 2) = [5, n].each_with_index { |v, i| yield v + i }
  def steps(n) = n.times { |i| yield i }
  def tens(n) = n.times { |i| yield i * 10 }
end

class Box < Base
  def walk(...) = super
  def steps(n, &) = super(n, &)

  def tens(n)
    super { |x| yield x + 1 }
  end
end
p Box.new.walk(&:to_s)
p(Box.new.steps(2) { |v| p v })
p(Box.new.tens(2) { |v| p v })

class Bag
  include Enumerable

  def initialize(*xs) = @xs = xs
  def each = @xs.each { |x| yield x }
end
bag = Bag.new(3, 1)
p(bag.each { |x| p x })
p bag.sort, bag.map { |x| x + 1 }, bag.include?(3)

# Nothing reads this one.
def quiet = 2.times { |i| yield i }
quiet { |i| p i }
