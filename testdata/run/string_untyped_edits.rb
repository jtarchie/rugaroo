# In-place String edits through an untyped receiver change the String itself, for every name that holds it (decision 642).

#: (untyped) -> untyped
def u(x) = x

#: (untyped, untyped) -> untyped
def add(xs, x)
  xs << x
end

a = u("abc")
a << "d"
p a, a.concat("e", "f"), a.prepend("<"), a.insert(1, "-"), a.size

b = u("abc abc")
p b.gsub!(/b/, "z")
p b.slice!(1), b
p b.tr!("c", "k"), b.squeeze!, b.upcase!, b
b[0] = "Q"
p b, b.replace("new"), b.clear, b.empty?

shared = +"shared"
t = u(shared)
t.capitalize!
p shared, t

h = u({k: "v"})
h[:k] << "w"
h[:z] = 1
p h, add([1], 2), add(+"a", "b"), add("c", "d")

begin
  u("lit".freeze) << "x"
rescue => e
  p e.class
end

# a number's method given an untyped argument keeps no String, so the edits above still run (decision 646)
5.downto(u(4)) { |v| p v }
p 7.clamp(u(1), u(3))
