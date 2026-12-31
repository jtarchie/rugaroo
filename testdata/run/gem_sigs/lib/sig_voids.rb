# prime's: `void` where the code answers a value, straight, through a forwarded block and through a delegator
require "forwardable"
class SigVoids
  @the = new
  class << self
    extend Forwardable
    attr_reader :the
    def instance = @the
    def method_added(m)
      (class << self; self; end).def_delegator :instance, m
    end
  end

  def each(ubound = nil, generator = Gen.new, &block)
    generator.upper = ubound
    generator.each(&block)
  end

  def save(n) = n * 2
  def total(n) = [save(n), "#{save(n + 1)}", save(n) ? "yes" : "no"]
  def run(n) = save(n + 1)

  def twice
    yield 1
    yield 2
  end

  class Gen
    def initialize = @n = 0
    def upper=(n)
      @ubound = n
    end

    def each
      return dup unless block_given?
      last = nil
      loop do
        @n += 1
        break last if @n > @ubound
        last = yield @n
      end
    end
  end
end
