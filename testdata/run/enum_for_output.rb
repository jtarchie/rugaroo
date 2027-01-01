# `return enum_for(:m) unless block_given?` where every call passes a block and none reads the value, which is then the
# each's receiver in Ruby and nothing here (decision 668). Each def is called only so: a read of its value types it.

def each_seen
  return enum_for(:each_seen) unless block_given?

  [1, 2].each { |x| yield x }
end
each_seen { |x| p x }

def each_entry_of(&blk)
  return enum_for(:each_entry_of) unless blk

  { a: 1 }.each(&blk)
end
each_entry_of { |k, v| p k, v }

def each_sized
  return to_enum(__method__) { 3 } unless block_given?

  (1..3).each { |i| yield i }
end
each_sized { |i| p i }

def each_at(xs)
  return enum_for(:each_at, xs) unless block_given?
  return if xs.empty?

  xs.each_with_index { |x, i| yield x, i }
end
each_at([4, 5]) { |x, i| p [x, i] }
each_at([]) { |x, i| p [x, i] }

def each_by_for(xs)
  return enum_for(:each_by_for, xs) unless block_given?

  for x in xs
    yield x
  end
end
each_by_for(%w[f g]) { |x| puts x }

def each_maybe(xs)
  return enum_for(:each_maybe, xs) unless block_given?

  xs&.each { |x| yield x }
end
each_maybe(nil) { |x| p x }
each_maybe([7]) { |x| p x }

def each_side(left)
  return enum_for(:each_side, left) unless block_given?

  if left
    [:l].each { |x| yield x }
  else
    [:r, :s].each { |x| yield x }
  end
end
each_side(true) { |x| p x }
each_side(false) { |x| p x }

# No Enumerator: an early value, then an each.
def show_all(xs)
  return xs.first if xs.size == 1

  xs.each { |x| p x }
end
show_all([1])
show_all([1, 2])

module Paired
  def each_paired
    return enum_for(:each_paired) unless block_given?

    items.each_with_index { |x, i| yield x, i }
  end
end

class Bag
  include Paired

  def items = %w[a b]

  def self.each_made
    return enum_for(:each_made) unless block_given?

    [new, new].each { |b| yield b }
  end

  def each_item
    return enum_for(:each_item) unless block_given?

    items.each { |x| yield x }
  ensure
    puts "items done"
  end
end
Bag.new.each_paired { |x, i| puts "#{x}#{i}" }
Bag.each_made { |b| p b.items }
Bag.new.each_item { |x| puts x }

# One whose value is read keeps both: the Enumerator and the receiver.
def each_read
  return enum_for(:each_read) unless block_given?

  [8, 9].each { |x| yield x }
end
p(each_read { |x| p x })
p each_read.to_a
