# A catch typed by its block and the throws of its tag (decision 666). Its own file: one throw of a tag held in a value, as
# control_test.rb has, leaves every catch untyped.
class Node
  attr_reader :n

  def initialize(n) = @n = n
end

def deep(i)
  throw(:hit, i) if i > 3
  i < 9 ? i : 0
end
t = 0
5.times { |i| t += catch(:hit) { deep(i + 1); 0 } }
p t
x = catch(:f) { throw :f, 1.5 if t > 1; 2 }
p x, x + 1
n = catch(:node) { throw :node, Node.new(3) if t > 1; Node.new(1) }
p n.n
q = catch(:nil) { throw :nil if t > 1; 4 }
p q
r = catch(:only) { throw :only, :sym }
p r
a = catch(:arr) { throw :arr, [1, 2] if t > 1; [3] }
p a.sum
w = catch(:nx) { next 7.5 if t > 1; 2 }
p w
catch(:stmt) { throw :stmt, 3 }
p catch(:outer) { catch(:inner) { throw :outer, 9 }; 1 } + 1
