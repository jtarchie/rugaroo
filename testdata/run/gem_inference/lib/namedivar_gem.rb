# frozen_string_literal: true

# ivars read where no class of the reader's own assigns them: an includer's or a subclass's (decision 643)
module NamedIvarGem
  class Node
    attr_reader :kids, :name

    def initialize(name)
      @name = name
      @kids = []
    end
  end

  class Special < Node
    def name = "special #{super}"
  end

  # reads and writes what its includers' classes assign
  module Walking
    def add(name)
      @tree.kids << Node.new(name)
      self
    end

    def names = @tree.kids.map { |k| k.name }
    def swap(node) = @tree = node
    def share = @seen
    def mark = @mark
  end

  class Base
    # only subclasses have @tree
    def label(tree = @tree) = tree ? tree.name : "none"
  end

  class Eager < Base
    include Walking

    def initialize
      super
      @tree = Node.new("eager")
      @seen = ["a"]
      @mark = 1
    end

    def seen = @seen
  end

  class Late < Base
    include Walking

    def start
      @tree = Special.new("late")
      @seen = ["b"]
      @mark = "one"
      self
    end
  end

  class Bare < Base
  end
end
