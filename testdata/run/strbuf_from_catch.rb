# A String that comes out of a block is the one the block made or held, so an edit of it works and is seen (decision 619).
# Out of a catch: its block's value or what is thrown to it.

t = 5
s = catch(:x) { throw :x, "a" if t > 1; "b" }
s << "c"
p s

s = catch(:x) { "b" }
s << "c"
p s

# thrown, and still held by its maker
b = +"a"
s = catch(:x) { throw :x, b }
s << "c"
p s, b

# from a method
def get(x) = catch(:x) { throw :x, "a#{x}" if x > 1; "b" }
s = get(2)
s << "c"
s.concat("d")
p s, get(1).upcase!

# a tag held in a value
s = catch { |t| throw t, "a" }
s << "c"
p s

# next, and a throw in a callee
t = 3
s = catch(:x) { next "n" if t > 2; "b" }
s << "c"
p s
def d8_deep(b) = throw(:k, b)
b = +"q"
r = catch(:k) { d8_deep(b) }
r << "1"
b << "2"
p r, b, r.equal?(b)
