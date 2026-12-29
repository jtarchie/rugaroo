# rbs_inline: enabled

# A computed send's names come from a list. A name appended to the list through another expression that is the same
# object (what a method, an attr_reader, a branch or a block returns) is one of them (decision 509).

class SendProbe
  def x = 1
  def y = 2
end

class SendLists
  attr_reader :by_attr

  def initialize
    @by_def = [:x]
    @by_attr = [:x]
    @by_or = [:x]
    @by_if = [:x]
    @by_map = [:x]
    @by_then = [:x]
    @other = [:x]
  end

  def by_def = @by_def
  def by_or(other) = other || @by_or
  def by_if(flag) = flag ? @by_if : @other
  def by_map = @by_map
  def by_then = @by_then

  #: (untyped) -> untyped
  def send_def(obj) = @by_def.map { |n| obj.send(n) }

  #: (untyped) -> untyped
  def send_attr(obj) = @by_attr.map { |n| obj.send(n) }

  #: (untyped) -> untyped
  def send_or(obj) = @by_or.map { |n| obj.send(n) }

  #: (untyped) -> untyped
  def send_if(obj) = @by_if.map { |n| obj.send(n) }

  #: (untyped) -> untyped
  def send_map(obj) = @by_map.map { |n| obj.send(n) }

  #: (untyped) -> untyped
  def send_then(obj) = @by_then.map { |n| obj.send(n) }

  #: (untyped) { () -> Array[Symbol] } -> untyped
  def send_yield(obj)
    yield.map { |n| obj.send(n) }
  end
end

#: (String) { () -> untyped } -> void
def show(name)
  puts "#{name} #{yield.inspect}"
rescue NoMethodError => e
  puts "#{name} #{e.message}"
end

lists = SendLists.new
probe = SendProbe.new
lists.by_def << :y
lists.by_attr << :y
lists.by_or(nil) << :y
lists.by_if(true) << :y
[1].map { lists.by_map }.each { |l| l << :y }
1.then { lists.by_then } << :y

show("def") { lists.send_def(probe) }
show("attr") { lists.send_attr(probe) }
show("or") { lists.send_or(probe) }
show("if") { lists.send_if(probe) }
show("map") { lists.send_map(probe) }
show("then") { lists.send_then(probe) }
show("yield") { lists.send_yield(probe) { %i[x y] } }
