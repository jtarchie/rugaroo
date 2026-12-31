# rbs_inline: enabled

require "erb"

# What only a template does counts as what the program does (decision 111). Its own program: no code outside the templates
# may name freeze, initialize or $erb_n's writes, or the compiler finds them there.
class ErbPoint
  attr_accessor :a #: Integer
  attr_accessor :b #: Integer

  #: (Integer) -> void
  def initialize(a)
    @a = a
    @b = 0
  end
end

# freeze: a later write raises
x = ErbPoint.new(1)
puts ERB.new("<% x.freeze %>v=<%= x.a %>").result(binding)
begin
  x.a = 2
  puts "wrote #{x.a}"
rescue => e
  puts e.class
end

# initialize run again on a frozen object raises
begin
  puts ERB.new("<% x.send(:initialize, 4) %>ran").result(binding)
rescue => e
  puts e.class
end
p x.a

# an operand read before the template that writes it keeps its value
y = ErbPoint.new(1)
p([y.a, ERB.new("<% y.a = 7 %><%= y.a %>").result(binding), y.a])
p y.a + ERB.new("<% y.a = 70 %><%= y.a %>").result(binding).to_i
$erb_n = 1
def erb_bump = ERB.new("<% $erb_n += 1 %>x").result(binding)
p([$erb_n, erb_bump, $erb_n])
s = 1
p s + ERB.new("<% s = 5 %>4").result(binding).to_i

# a method whose value only a template uses
def erb_twice
  yield 1
  yield 2
end
puts ERB.new("<%= erb_twice { |i| i * 10 } %>").result(binding)

# main's own ivars, and a class body's
@erb_top = "main"
puts ERB.new("<%= @erb_top %> <% @erb_new = 3 %><%= @erb_new %> <%= @erb_never.inspect %>").result(binding)
class ErbBody
  @klass = "K"
  puts ERB.new("<%= @klass %>").result(binding)
end
