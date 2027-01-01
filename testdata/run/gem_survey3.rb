# gem: gem_survey3/lib
# load_path: gem_survey3/lib
require "survey3"

# method(:x).arity on an untyped object
def survey3_30
  [Ta.new, Tb.new, Tc.new, { z: 1 }, Te.new].each { |o| p Conv.go(o), Conv.ar(o) }
  p Conv.ar(Td.new)
  begin
    Conv.ar(5)
  rescue NameError => e
    puts e.message
  end
end
survey3_30

# a shift of 32 on an untyped Integer
def survey3_31
  p Sg.s64(4294967295, 4294967295), Sg.s64(0, 7), Sg.go("\xFF\xFF\xFF\xFF\xFF\xFF\xFF\xF0"), Sg.go("\x00\x00\x00\x00\x00\x00\x01\x00"), Sg.s64(2147483648, 0)
end
survey3_31

# a singleton class's define_method cache in method_missing
def survey3_32
  b = Mk::Base.new
  b.person(1) { b.name("Jim") }
  b.name("Bo")
  p b.out
end
survey3_32

# a subclass's method before the superclass's method_missing
def survey3_33
  p Sb::Kid.new.tag(1), Sb::Kid2.new.tag(2), Sb::Base.new.tag(3)
end
survey3_33

# constants assigned together from one value
def survey3_34
  p Xc::In::ONE, Xc::In::TWO, Xc::In::FROM, Xc::In::TO, Xc::In.go("a\u0080")
end
survey3_34

# a global nothing assigns, and a private constant
def survey3_35
  p Rc::B, Rc::C, Rc::D, Rc::A, Rc.constants.sort
end
survey3_35

# a class held in a parameter makes the Time subclass
def survey3_36
  p Tz.go.tag, Tz.make.class, Tz.go.class, Tz.go.to_i
end
survey3_36

# a block stored in a parameter callers pass objects to
def survey3_37
  s = Ob::Set.new
  Ob.go(s)
  s.add { |v| puts "block #{v}" }
  s.fire(3)
end
survey3_37

# a block stored in a parameter callers pass a lambda to
def survey3_37c
  p Cb.run { |x| x + 1 }, Cb.run(->(x) { x * 5 })
end
survey3_37c

# `self` or nil from an overridden method
def survey3_38
  p Fu::Future.execute { puts "hi" }.class
  f = Fu::Future.new { 1 }
  p f.execute.class, f.execute
  p Fu::Future.new { 2 }.set(4).class, Fu::Later.new { 1 }.set(3).class, f.set(1)
  p Fu::Later.new { 1 }.hid2.class
end
survey3_38

# an annotation names a subclass of what the gem's method answers
def survey3_39
  f = Ev::Future.new(1)
  g = f.wider(Ev::Event.new(2)) #: Ev::Future
  p g.value
  e = Ev::Event.new(5)
  begin
    h = Ev::Future.new(-1).wider(e) #: Ev::Future
    p h.value
  rescue TypeError, NoMethodError
    puts "no"
  end
end
survey3_39

# a class body's lambda run on the object that stores it
def survey3_bind
  q = Rec::Packet.new
  q.text = "hello"
  p q.len, q.kind, q.respond_to?(:len)
  begin
    q.nope
  rescue NoMethodError => e
    puts e.class
  end
end
survey3_bind

# a block given one value or two, a held object extended, a nil writer, allocate by a subclass
def survey3_rest
  Lines.both([:x, :y])
  l = Holder::Loader.new
  l.load
  p l.container.names, l.container.size
  s = Slots.new
  s[:a] = 1
  s[:b] = nil
  p s.show
  puts Stamp.make(1).show, StampAt.make(2).show
end
survey3_rest
