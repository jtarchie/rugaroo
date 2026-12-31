# Programs cmd/difftest found that once differed (decision 642), as it wrote them. go test runs them both ways.

# case: a local that takes another's value (#342)
a = b = c = nil
1.upto(3) do |i|
  a = i * 1.5
  c = a
end
p a, b, c

# case: two locals from one value (#342)
a = b = c = nil
[1, 2, 3].each do |i|
  b = [i]
  b = a = b
end
p a, b, c

# case: the last match after partition (#324)
r = "az"
x = r.partition(/(?<w>[b-z])/)
p x
p $~

# case: the last match after gsub! (#324)
r = " x y "
x = r.gsub!(/\s/, "")
p x
p $~

# case: a String subclass under `when String` (#326)
r = Str.new("ab")
p r
puts kind(r)

# case: a clone of an Array is a copy (#327)
o = [1.5]
r = o.clone
r[0] = 2.5
p r
p o

# case: a clone of a frozen Set is frozen (#327)
o = Set[1]
o.freeze
r = o.clone
p r.frozen?

# case: a clone of a Set is a copy (#327)
o = Set[0]
r = o.clone
r.select! { |x| nil }
p r
p o
