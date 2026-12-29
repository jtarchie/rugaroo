# frozen-string-literal: true

# Roda's shapes (decision 612): plugins behind a computed require, a class made per subclass that plugins include modules
# in, a private method another module overrides, a class method's defaults that note they ran.
module Rodish
  OPTS = {}.freeze

  %w[Allow Cache-Control].each do |value|
    value = value.downcase
    const_set(value.tr("-", "_").upcase!.to_sym, value.freeze)
  end

  module Plugins
    @plugins = {}

    def self.register(name, mod)
      @plugins[name] = mod
    end

    def self.load(name)
      require "rodish/plugins/#{name}" unless @plugins[name]
      @plugins[name]
    end

    module Base
      module Req
        def initialize(scope) = @scope = scope
        attr_reader :scope

        def result(value)
          case value
          when String then value
          when nil, false then nil
          else unsupported(value)
          end
        end

        private

        def unsupported(value)
          raise ArgumentError, "unsupported #{value.inspect}"
        end
      end
    end
  end

  class App
    class Req; end

    def self.plugin(name, *args, &block)
      mod = name.is_a?(Module) ? name : Plugins.load(name)
      self::Req.send(:include, mod::Req) if defined?(mod::Req)
      mod.configure(self, *args, &block) if mod.respond_to?(:configure)
      nil
    end

    def self.inherited(sub)
      super
      sub.const_set(:Req, Class.new(self::Req))
    end

    plugin(Plugins::Base)

    def self.opts = @opts ||= {}
    def self.pick(value, opts = (missing = true; OPTS)) = [value, missing, opts.size]

    def run(value) = self.class::Req.new("sc").result(value)
  end
end
