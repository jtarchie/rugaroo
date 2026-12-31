require "delegate"

module Macroish
  class Node
    attr_accessor :payload

    def initialize(payload) = @payload = payload
    def type = self.class.name.split("::").last.downcase.to_sym
  end

  class Leaf < Node; end
  class Pair < Node; end

  class Walker
    class NodeWalker < DelegateClass(Node)
      def self.register(*types)
        types.each { |type| walker.table[type.to_s] = self }
      end

      def initialize(node, walker)
        @walker = walker
        super(node)
      end

      attr_reader :walker

      def t(*args, **options)
        return walker unless args.any?

        walker.walk(*args, **options)
      end

      alias_method :node, :__getobj__
    end

    def self.table = @table ||= {}

    def self.inherited(subclass)
      node_walker = Class.new(NodeWalker)
      node_walker.define_singleton_method(:walker) { subclass }
      subclass.const_set(:NodeWalker, node_walker)
      super
    end

    def self.walks(*types, &block)
      Class.new(const_get(:NodeWalker)) do
        register(*types)
        define_method(:walk, &block)
      end
    end

    def self.create(&block)
      Class.new(self, &block).new
    end

    def walk(node, *args, **options)
      name = node.class.ancestors.map(&:name).find { |n| self.class.table.key?(n) }
      raise ArgumentError, "cannot walk #{node.class}" unless name

      self.class.table[name].new(node, self).walk(*args, **options)
    end
  end

  class Sum < Walker
    walks("Macroish::Leaf") { payload }
    walks("Macroish::Pair") { payload.sum { |n| t(n) } + t.bonus }
    walks("Array") { map { |n| t(n) }.sum }

    def bonus = 100
  end

  class Show < Walker
    walks("Macroish::Leaf", "Integer") { |indent = 0| "#{' ' * indent}#{self.class.superclass.walker} #{node.is_a?(Integer) ? node : payload}" }

    class PairShow < NodeWalker
      register "Macroish::Pair"

      def walk(indent = 0)
        next_indent = indent + 2
        payload.map { |n| t(n, next_indent) }.join("\n")
      end
    end
  end

  Count = Walker.create do
    walks("Macroish::Leaf") { 1 }
    walks("Macroish::Pair") do |deep: true|
      next 1 unless deep

      payload.sum { |n| t(n) }
    end
  end
end

module Macroish
  class Template
    class << self
      attr_accessor :mime
    end
    def self.subclass(mime_type: 'text/html', &block)
      Class.new(self) do
        self.mime = mime_type

        private

        define_method(:_out, &block)
      end
    end

    def initialize(data) = @data = data
    def render = "#{self.class.mime} #{_out}"
  end
end
Macroish::Plain = Macroish::Template.subclass { @data }
Macroish::Upper = Macroish::Template.subclass(mime_type: 'text/x') { @data.upcase }

module Macroish
  # A Float argument of a class macro, and one an inherited hook gives the class it makes.
  class Scaled
    class Part
      class << self
        attr_accessor :weight
      end
    end

    def self.factor(by = nil)
      @factor = by if by
      @factor
    end

    def self.by(factor, &block)
      Class.new(self) do
        factor(factor)
        define_method(:scale, &block)
      end
    end

    def self.inherited(subclass)
      super
      part = Class.new(self::Part)
      part.weight = 1.5
      subclass.const_set(:Part, part)
    end
  end

  Half = Scaled.by(0.5) { |n| n * 2 }
  class Whole < Scaled; end
end
