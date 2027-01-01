# Exception#== asks for the backtrace, so a rescue that lets its exception out records it and one that only reads it does not
# (decision 343). Its own file: a Thread or $! anywhere records it in every rescue.
class PE < StandardError
  attr_reader :pos

  def initialize(m, pos) = (super(m); @pos = pos)
end

class Odd < StandardError
  def message = "odd #{backtrace ? 1 : 0}"
end

def a(x) = raise(PE.new("m", x))

def quiet(x)
  a(x)
rescue PE => e
  "#{e} #{e.message} #{e.pos} #{e.class}"
end

def leak
  a(1)
rescue PE => e
  e
end

def leak2
  a(1)
rescue PE => e
  [e.message]
  e
end

def after
  begin
    a(3)
  rescue PE => e
    e.message
  end
  e
end

def odd
  raise Odd
rescue Odd => e
  e.message
end
p quiet(1), quiet(2)
x = leak
y = leak2
z = leak
p x == y, x == z, x == x.dup, after == x
p odd
l = [leak, leak]
p l[0] == l[1], [leak] == [leak2]
