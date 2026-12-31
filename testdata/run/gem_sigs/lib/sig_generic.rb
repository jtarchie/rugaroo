# A generic block, `[T] () { (untyped) -> T } -> T`, that gives back what the block does.
module SigGeneric
  class Pool
    def with
      yield 41
    end
  end
  class G
    def initialize = @pool = Pool.new
    def redis
      @pool.with do |c|
        yield c
      end
    end
  end
end
