# method_missing forwarding its &block through public_send (decision NNN)
class FwdPicky
  def none?(*) = :picky
  def each_twice
    yield 1
    yield 2
  end
end

class FwdSlot
  def initialize(i) = @i = i
  def method_missing(symbol, *args, &block) = @i.public_send(symbol, *args, &block)
  def respond_to_missing?(*) = true
end

s = FwdSlot.new([{ a: 1 }, FwdPicky.new][ARGV.size])
p s.none?(Array)
p s.none? { |k, v| v == 1 }
t = FwdSlot.new([FwdPicky.new, {}][ARGV.size])
p t.none?(Array)
t.each_twice { |x| p x }

# a mixed literal indexed by a variable, negative or out of range answers on the Array of its fields
pair = [1, "a"]
i = 0
p pair[i], pair[-1], pair[2]
idx = ARGV.size
p [{ a: 1 }, Object.new][idx].class
{ "a" => 1 }.each { |kv| p kv[2] }
