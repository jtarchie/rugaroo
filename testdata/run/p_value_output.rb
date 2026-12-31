require "pp"

# What p, pp and the other printing methods answer (decision 38): p its argument, an Array of several, nil for none.
def twice(n) = p(n * 2)
p twice(4)
y = p(5)
puts y + 1
puts p.inspect
z = p(1, "b")
puts z.inspect
puts z.length
def show(x)
  p x
end
show(3)
puts p("abc").upcase
puts "yes" if p(true)
puts "no" unless p(nil)
q = p(1, 2, 3)
puts q.sum
args = [1, 2]
puts p(*args).inspect
puts p(*[]).inspect
puts p(*[7]).inspect
puts p(0, *args).inspect
r = [1, 2].map { |x| p x }
puts r.inspect
puts [3, 4].map(&method(:p)).inspect
puts send(:p, 9).inspect
puts Kernel.p(8).inspect
m = method(:p)
puts m.call(6).inspect
puts m.call(6, 7).inspect
puts (p(a: 1)).inspect
puts [1, 2].each { |x| p x }.inspect
x = if p(1) then p(2) else p(3) end
puts x
puts [p(1), p(2)].inspect
h = { a: p(1) }
puts h.inspect
puts 5.then { |v| p v }.inspect
def opt(x) = x > 1 ? p(x) : nil
puts opt(2).inspect, opt(1).inspect
def ret(x)
  return p(x) if x > 1
  p("s", x)
end
puts ret(2).inspect, ret(1).inspect
c = case 1 when Integer then p(:sym) end
puts c.inspect
i = 0
i += p(1)
puts i
b = begin p(1) ensure p(2) end
puts b
s = "a#{p(1)}b"
puts s
f = ->(v) { p v }
puts f.call(1).inspect
puts f.(nil).inspect
@iv = p([1])
puts @iv.inspect
k = [1, 2, 3].select { |e| p(e > 1) }
puts k.inspect
puts [1,2].each_with_object([]) { |e, acc| acc << p(e) }.inspect
puts (p 1.5).inspect
puts pp(5).inspect, pp.inspect, pp(1, 2).inspect
puts puts.inspect, printf("a\n").inspect, putc("a").inspect, putc(66).inspect
puts $stdout.write("a\n", "b").inspect, ($stdout << "x").class, $stdout.puts.inspect, $stdout.print("a").inspect, $stdout.printf("q").inspect, $stdout.putc("z").inspect
puts warn("w").inspect, system("true").inspect, system("false").inspect, $stderr.write("e\n").inspect, system("nonexistentq").inspect
puts display.inspect, 5.display.inspect

# Method objects and send.
pm = method(:p)
puts pm.call(6).inspect
puts pm.call(6, 7).inspect
puts pm.call.inspect
puts pm.arity, m.name.inspect, m.inspect
puts pm.unbind.name.inspect
puts [3, 4].map(&method(:p)).inspect
puts [3, 4].each(&method(:p)).inspect
puts send(:p, 9).inspect
send(:p, 10)
puts __send__(:p, 1, 2).inspect
puts Kernel.send(:p, "k")

#: (untyped) -> untyped
def dyn(o) = o.send(:p, 3)
puts dyn(Object.new).inspect
puts dyn("x").inspect

# Bodies, blocks and a p of one's own.
class A
  def p(x) = "mine#{x}"
  def go = p(1)
end
puts A.new.go, A.new.p(2)
class B
  def show(x) = p(x)
  def last(x)
    if x
      p x
    else
      p x, 1
    end
  end
  def self.k = p(:k)
end
b = B.new
b.show(1)
v = b.last(true)
puts v.inspect, b.last(false).inspect, B.k.inspect
bin = p("\xFF".b)
puts bin.encoding
s = +"abc"
t = p(s)
s << "d"
puts t
module M
  def mm(x) = p(x)
end
class C; include M; end
puts C.new.mm([1]).inspect
puts 5.instance_eval { p(self) }.inspect
def y2 = yield(3)
puts y2 { |x| p(x) }.inspect
puts y2 { |x| next p(x) }.inspect
def big(x)
  return p(x), 1
end
puts big(2).inspect
Thread.new { p 7 }.value.then { |x| puts x.inspect }
a, bb = p(1, 2)
puts a, bb
puts p(p(1)).inspect
z = begin; Integer("x"); rescue; p "bad"; end
puts z
def e1(x) = x.empty? ? nil : p(x.first)
puts e1([4]).inspect, e1([]).inspect
x = nil
x ||= p(3)
puts x
puts p(nil).inspect, p(nil, nil).inspect
puts PP.pp([1]).equal?($stdout)
