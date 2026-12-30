# frozen_string_literal: true

require "forwardable"

# An HTTP client's shape (Faraday's): the module's own `new` answers a Connection, class methods delegated to an object,
# and `(...)` passed on more than once.
module ConnGem
  class Connection
    def initialize(url)
      @url = url
    end

    def post(path, body = nil)
      "#{@url}#{path} #{body.class} #{body.inspect}"
    end
  end

  class Registry
    def initialize
      @made = {}
    end

    def register(name, value)
      @made[name] = value
      name
    end

    def lookup(name)
      @made[name]
    end
  end

  class Stack
    class Handler
      attr_reader :args

      def initialize(klass, *args)
        @klass = klass
        @args = args
      end

      def to_s
        "#{@klass}/#{@args.size}"
      end
    end

    def initialize
      @handlers = []
    end

    def use(klass, ...)
      check(klass, ...)
      @handlers << self.class::Handler.new(klass, ...)
      self
    end

    def check(klass, *args)
      raise ArgumentError, "no class for #{args.size}" unless klass.is_a?(Class)
    end

    def names
      @handlers.map(&:to_s)
    end
  end

  class << self
    extend Forwardable
    def_delegators :registry, :register, :lookup

    def new(url)
      Connection.new(url)
    end

    def registry
      @registry ||= Registry.new
    end
  end
end
