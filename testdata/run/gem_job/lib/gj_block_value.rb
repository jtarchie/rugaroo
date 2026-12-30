class GjPool
  def with = yield("conn")
end

# Each method answers what its block does, through the one it calls (sidekiq-status's redis_adapter).
module GjStore
  POOL = GjPool.new

  class << self
    def redis
      POOL.with { |c| yield c }
    end

    def adapter
      redis { |c| yield c + "!" }
    end

    def read(key)
      adapter { |c| "#{c}#{key}" }
    end

    def tried
      begin
        redis { |c| yield c }
      rescue IOError
        "io"
      end
    end

    def each_twice
      [1, 2].each { |x| yield x }
    end
  end
end
