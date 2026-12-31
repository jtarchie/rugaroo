# rack-protection's class macros, which answer the Symbol define_method and alias_method do; redis-client's Common#nodes.
module SigDefname
  class Base
    def self.default_options(options)
      define_method(:default_options) { super().merge(options) }
    end

    def self.default_reaction(reaction)
      alias_method(:default_reaction, reaction)
    end

    def default_options = { a: 1 }
    def deny = "denied"
  end

  class Token < Base
    default_options b: 2
    default_reaction :deny
  end

  module Common
    attr_reader :nodes

    def initialize = @nodes = [self].freeze
  end

  class Client
    include Common

    def id = 7
  end
end
