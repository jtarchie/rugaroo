# gem: gem_forward/lib
# load_path: gem_forward/lib
# A gem's method_missing that sends its own name on reaches every method the program calls through it (decision 509):
# by a call, a block call, an operator, a setter, an index, a conversion, a Symbol's block and a bounded send.
require "fwd_gem"

class FwdBag
  def initialize = @a = [3, 4]
  def size = @a.size
  def first = @a.first
  def each2 = @a.each { |x| yield x }
  def opt(a, k: 1) = a + k
  def late = "late"
  def never_called = "never"

  def <<(x)
    @a << x
    self
  end

  def [](i) = @a[i]
  def to_ary = @a
  def to_str = "bag"
  def to_i = 42

  def val=(x)
    @a = [x]
  end

  private

  def hidden = "hidden"
end

b = FwdGem.wrap(FwdBag.new)
p FwdGem.sizes(b)
b.each2 { |x| p x }
p b.opt(1, k: 5), b.opt(2)
b << 9
p b[2]
p [[0], b].flatten(1).size
p FwdGem.total([b, [1]])
b.val = 7
p b.first, b.hidden
%i[late size].each { |m| p b.__send__(m) }
p FwdGem.ask([5, 6], :size)
p b.own
begin
  b.zip_zap(1)
rescue NoMethodError => e
  p e.name
end

l = FwdGem.loud(FwdBag.new)
p l.size
p FwdGem.sizes(l)
p FwdGem.joined(l)
