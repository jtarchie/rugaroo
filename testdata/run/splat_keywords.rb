class SplatKwChat
  def initialize(first, token:) = @answer = [first, token, block_given? ? yield : :none]
  def answer = @answer
end

def splat_kw(a, b = :d, token:, opt: 1, **rest) = [a, b, token, opt, rest]

h = { token: 3, opt: 4 }
p SplatKwChat.new(*[:first], **{ token: :kept }).answer
p splat_kw(*[:x], token: 1)
p splat_kw(*[:x, :y], token: 1, z: 2)
p splat_kw(*[:x], **h)
begin
  splat_kw(*[], token: 1)
rescue ArgumentError => e
  puts e.message
end

def splat_kw2(a, b:, c:, d: 0) = [a, b, c, d]

p splat_kw2(*[1], c: 3, b: 2)
begin
  splat_kw2(*[1, 2], b: 1, c: 2)
rescue ArgumentError => e
  puts e.message
end
