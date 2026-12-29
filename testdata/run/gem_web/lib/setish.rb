module Setish
  class Base
    class << self
      def set(option, value = (not_set = true), ignore_setter = false, &block)
        raise ArgumentError if block && !not_set

        if block
          value = block
          not_set = false
        end

        if not_set
          raise ArgumentError unless option.respond_to?(:each)

          option.each { |k, v| set(k, v) }
          return self
        end

        return __send__("#{option}=", value) if respond_to?("#{option}=") && !ignore_setter

        setter = proc { |val| set option, val, true }
        getter = proc { value }

        case value
        when Proc
          getter = value
        when Symbol, Integer, FalseClass, TrueClass, NilClass
          getter = value.inspect
        when Hash
          setter = proc do |val|
            val = value.merge val if Hash === val
            set option, val, true
          end
        end

        define_singleton("#{option}=", setter)
        define_singleton(option, getter)
        define_singleton("#{option}?", "!!#{option}") unless method_defined? "#{option}?"
        self
      end

      def enable(*opts)
        opts.each { |key| set(key, true) }
      end

      private

      def define_singleton(name, content = Proc.new)
        singleton_class.class_eval do
          undef_method(name) if method_defined? name
          String === content ? class_eval("def #{name}() #{content}; end") : define_method(name, &content)
        end
      end
    end

    set :environment, (ENV["SETISH_ENV"] || :development).to_sym
    set :dump, proc { !test? }
    set :hosts, ->() do
      return { all: true } if test?

      if port == 4567
        { permitted: ["localhost", 1] }
      else
        {}
      end
    end
    set :types, { html: "text/html" }
    set :port, 4567
    set :name_of, proc { "#{self} on #{port}" }

    def self.test? = environment == :test
    def settings = self.class
  end
end
