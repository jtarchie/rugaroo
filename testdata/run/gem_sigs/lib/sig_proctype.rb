# Signatures that say Proc of a reader and a parameter.
module SigProctype
  class G
    attr_reader :handler
    def initialize(handler = nil, &block)
      @handler = handler || block
    end
    def run(x) = @handler.call(x)
  end
end
