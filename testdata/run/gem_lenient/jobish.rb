# frozen_string_literal: true

# The shapes sidekiq 8.1 is written in (decision 603).
module Jobish
  # Class attributes a subclass inherits, from a string class_eval.
  module Options
    ATTRIBUTES = %i[options_hash retry_block].freeze

    def self.included(base)
      base.extend(ClassMethods)
      ATTRIBUTES.each { |name| base.instance_variable_set(:"@#{name}", nil) }
    end

    def self.define_class_attribute(mod, name)
      mod.class_eval <<~RUBY, __FILE__, __LINE__ + 1
        def #{name}
          if instance_variable_defined?(:@#{name})
            @#{name}
          elsif (parent = superclass).respond_to?(:#{name})
            parent.#{name}
          end
        end

        def #{name}=(val)
          @#{name} = val
        end
      RUBY
    end

    module ClassMethods
      def options(opts = {})
        self.options_hash = get_options.merge(opts)
      end

      def get_options
        self.options_hash ||= { "retry" => true }
      end
    end

    ATTRIBUTES.each { |name| define_class_attribute(ClassMethods, name) }
  end

  def self.included(base)
    base.include(Options)
  end

  class Box
    attr_reader :list

    def initialize
      @list = []
    end

    def add(item)
      @list << item
      nil
    end
  end

  class Runner
    HANDLER = proc { |&block| block.call }
    TAGGED = ->(tag, &block) { block ? "#{tag}:#{block.call(tag, 2)}" : "#{tag}:none" }
    LIMITS = [20, 30, 1e20].freeze

    def initialize(handlers = nil)
      @handlers = handlers || { run: HANDLER, tag: TAGGED }
    end

    # nil unless the class takes options
    def options_of(item)
      item.is_a?(Class) ? (item.respond_to?(:get_options) ? item.get_options : :none) : :no_class
    end

    # a yield, and then the value the caller wants
    def build
      box = Box.new
      box.add("first")
      yield box
      box.add("last")
      box
    end

    def multi(&block)
      box = build(&block)
      box.list
    end

    # a Proc held untyped called with a block
    def reload(value)
      @handlers[:run].call { value * 2 }
    end

    def tagged
      [@handlers[:tag].call("a") { |tag, n| tag * n }, @handlers[:tag].call("b")]
    end

    # a Method as the block of a method that passes its own &block on
    def guard(name, &block)
      yield
    rescue ArgumentError => e
      "#{name}: #{e.message}"
    end

    def start(name, &block)
      [name].map { guard(name, &block) }
    end

    def go
      :went
    end

    def starts
      start("runner", &method(:go))
    end

    def bucket(ms)
      LIMITS.each_index do |i|
        break i if ms < LIMITS[i]
      end
    end

    def missing(names, values)
      names.select.with_index { |_name, i| values[i].nil? }
    end

    def batches(args, size: 2)
      args.each_slice(size).to_a
    end

    def nonce
      @@nonce ||= [1, 2].sum
    end
  end
end
