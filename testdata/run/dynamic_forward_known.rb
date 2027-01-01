class Proxy
  def initialize(t)
    @t = t
  end
  def method_missing(name, *args)
    puts "fwd #{name}"
    @t.send(name, *args)
  end
  def respond_to_missing?(n, p = false) = @t.respond_to?(n, p)
end
require "json"
x = JSON.parse("[3,1,2]")
pr = Proxy.new(x)
p pr.size, pr.first, pr.push(4)
p pr.respond_to?(:size), pr.respond_to?(:nope)
p pr.public_send(:last)
p [pr].map(&:size)
begin
  pr.zork(1)
rescue NoMethodError => e
  puts e.message
end
h = Proxy.new(JSON.parse('{"a":1,"b":[1,2]}'))
p h.keys, h.fetch("a"), h["b"], h.key?("z"), h.size
t = Proxy.new(JSON.parse('["text"]')[0])
p t.upcase, t.sub("t", "T"), t + "!", "#{t}".size, t.to_sym
puts t == "text", t.length
