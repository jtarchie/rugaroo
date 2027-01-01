# A String argument that changes the receiver: the method reads both after the change, as MRI's does (decision 619).
s = catch(:x) { "ax" }
t = s
r = "#{s}bc" + (s << "y")
p r
q = [s, s << "d"].join
p q
x = s + (s << "e")
p x
y = s * 2 + (t << "f") + s
p y
w = "#{s}-#{s << "g"}-#{t}"
p w
v = s.to_s + "1" + (s << "h").to_s + t
p v
def f2_app(s) = s << "!"
s = catch(:x) { +"a" }
p s + f2_app(s)
p s * (s << "b").size
p s % [s << "%%"]
p s == (s << "c")
p s <=> (s << "d")
p s =~ Regexp.new((s << "e")[0])
p s.index("e", (s << "f").size - 3)
p s.center((s << "g").size + 2, "*")
p s.sub("a", (s << "h"))
p s.start_with?("a", (s << "i"))
p s[0, (s << "j").size]
p s.slice((s << "k").size - 1)
p s.count((s << "l")[-1])
p s.delete((s << "m")[-1])
p s.tr((s << "n")[-1], "N")
p s.ljust((s << "o").size, ".")
p s.split((s << "p")[-2])
p s.eql?(s << "q"), s.include?(s << "r"), s.casecmp?(s << "s")
p s.concat(s, s << "t").size
xs = catch(:y) { [1] }
p xs + [xs << 2]
