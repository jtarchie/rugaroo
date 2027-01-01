class IvarLate
  def setup
    @x = "abc"
  end
  def go = puts(@x.size)
  def stop
    puts "stop" if @x
  end
end
t = IvarLate.new
t.stop
t.setup
t.go
t.stop
class IvarBare
  def initialize(n)
    @x = "abc" if n > 1
  end
  def go = puts(@x.size)
  def add = @x + "d"
end
IvarBare.new(2).go
puts IvarBare.new(2).add
begin
  IvarBare.new(0).go
rescue NoMethodError => e
  puts e.message
end
class Ctx
  attr_accessor :cert
end
class Srv
  def initialize(cert: nil, key: nil)
    if cert && key
      @context = Ctx.new
      @context.cert = cert
    end
    @n = 1
  end

  def go
    context = @context
    if context
      puts "tls #{context.cert}"
    else
      puts "plain"
    end
  end
end
Srv.new.go
Srv.new(cert: "a", key: "b").go
class A
  def initialize(n)
    @a = "x" if n > 1
  end
  def show = @a ? "set #{@a}" : "unset"
end
class B
  def initialize(n)
    return if n < 2
    @b = [n]
  end
  def show = @b.nil? ? "unset" : "set #{@b.size}"
end
class C
  def fill = @c = "late"
  def show = @c.nil? ? "unset" : "set #{@c}"
end
puts A.new(1).show, A.new(2).show, B.new(1).show, B.new(2).show
c = C.new
puts c.show
c.fill
puts c.show
