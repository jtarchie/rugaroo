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
n = ["min", "max"][ARGV.size]
p pr.public_send(n)
p [pr].map(&:size)
begin
  pr.zork(1)
rescue NoMethodError => e
  puts e.message
end
