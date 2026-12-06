a = [-> { :none }]
p [1, 2].find(*a) { |v| v > 5 }
p [1, 2].detect(*a) { |v| v > 5 }
e = []
p [1, 2].find(*e) { |v| v > 5 }
b = [[]]
p [1, 2].each_with_object(*b) { |v, o| o << v }
c = [2]
p [1, 2].cycle(*c) { |v| print v }
d = [3]
1.upto(*d) { |v| print v }
puts
f = [1]
3.downto(*f) { |v| print v }
puts
g = [5, 2]
1.step(*g) { |v| print v }
puts
