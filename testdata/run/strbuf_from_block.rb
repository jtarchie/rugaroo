# A String that comes out of a block is the one the block made or held, so an edit of it works and is seen (decision 619).
# Out of a yield, a proc, a thread or fiber, and the core methods that answer their block's value.

require "timeout"
s = Timeout.timeout(5) { "a" }
s << "c"
p s

s = Thread.new { "a" }.value
s << "c"
p s
q = Fiber.new { "f" }.resume
q << "g"
p q

pr = proc { |x| x ? "a" : "b" }
s = pr.call(1)
s << "c"
p s
def b4_y = yield
z = b4_y { "k" }
z << "c"
p z

m = Mutex.new
s = m.synchronize { "a" }
s << "c"
p s

def d2_y = yield
z = d2_y { "k" }
z << "c"
p z

def d3_y(n)
  r = yield(n)
  r << "!"
  r
end
p d3_y(1) { |n| "k#{n}" }, d3_y(2) { "lit" }

s = Dir.chdir(".") { "a" }
s << "c"
p s
s = loop { break "z" }
s << "c"
p s

q = Fiber.new { Fiber.yield "y"; "f" }
a = q.resume
a << "g"
b = q.resume
b << "h"
p a, b

def e1_y(&b) = e1_z(&b)
def e1_z = yield
s = e1_y { "a" }
s << "1"
p s
def e1_w(&b) = b.call
t = e1_w { "b" }
t << "2"
p t

buf = +"x"
get = -> { buf }
a = get.call
a << "1"
buf << "2"
p a, buf, a.equal?(buf)
m = Mutex.new
b = m.synchronize { buf }
b << "3"
p buf

def e4_each_part
  yield("h") << "!"
end

class BoxE4
  def initialize(&b) = @b = b
  def get = @b.call
end
x = e4_each_part { |q| "#{q}i" }
p x
g = BoxE4.new { "box" }.get
g << "ed"
p g

list = []
r = catch(:done) do
  %w[a b c].each { |w| list << w; throw :done, list.last if w == "b" }
  "none"
end
r << "!"
p r, list
x = [1, 2].map { |i| next "two" if i == 2; "one" }
x.each { |e| e << "." }
p x
k = { a: "1" }.then { |h| h[:a] }
k << "2"
p k

def e7_outer = catch(:o) { e7_inner { |v| throw :o, v } }
def e7_inner = yield("in")
o = e7_outer
o << "ner"
p o, e7_outer
def e7_mk = [yield, yield]
q = e7_mk { "z" }
q[0] << "1"
p q
