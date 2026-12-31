# An iterator whose block, a closure for a method that uses its value, returns from it (decision 637).
module Iterretish
class Walk
  def initialize(xs) = @xs = xs

  def expand(node)
    r = @xs.map { |x| yield x }
    r.size
  end

  def each_plain(node)
    expand(node) do |x|
      return if x == 3
      next if x == 2

      yield
    end
    puts "end"
  end

  def on(node)
    each_plain(node) do
      return if node == 7

      puts "off #{node}"
    end
    puts "after"
  end

  def nested(node)
    each_plain(node) { each_plain(node) { puts "n"; break } }
  ensure
    puts "ensure"
  end
end
end
