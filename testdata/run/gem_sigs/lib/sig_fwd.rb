# A block passed on to either of two classes gives its value back.
module SigFwd
  class A
    def redis = yield(1)
  end
  class B
    def redis = yield(2)
  end
  class C
    attr_reader :config
    def initialize(c)
      @config = c
    end
    def redis(&block)
      config.redis(&block)
    end
  end
end
