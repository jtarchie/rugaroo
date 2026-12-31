# A block the method keeps, not declared optional.
module SigStore
  module G
    HOOKS = []
    def self.on_boot(&block)
      HOOKS << block if block
    end
    def self.configure
      yield self
    end
    def self.boot = HOOKS.each(&:call)
  end
end
