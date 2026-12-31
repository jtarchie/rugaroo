# `if x.nil?` on a leaf object that holds an untyped nil (sidekiq's Client.via: `raise ... if pool.nil?`)
module Nilish
  class Pool
    def initialize(n) = @n = n
    attr_reader :n
  end

  def self.via(pool)
    raise ArgumentError, "No pool given" if pool.nil?

    pool.n
  end

  def self.kind(pool)
    if !pool.nil?
      "pool"
    else
      "none"
    end
  end

  POOLS = { a: Pool.new(3) }
  def self.pick(key)
    v = POOLS.values.find { |x| key == :a && x.n == 3 }
    v
  end
end
