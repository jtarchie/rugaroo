# frozen_string_literal: true

# rbs_inline: enabled

# Prism 2's serialize.rb load_nodes in miniature (decision 513): per-arm `#:` locals, a pop into a subclass, slice!(i, n).
module Prism2ish
  class Node
    def initialize(name) = (@name = name)
    def name = @name
  end

  class Leaf < Node
    def to_s = "leaf #{name}"
  end

  class Pair < Node
    #: (String name, Leaf left, Integer right) -> void
    def initialize(name, left, right)
      super(name)
      @left = left
      @right = right
    end

    def to_s = "pair #{name}(#{@left}, #{@right})"
  end

  class Many < Node
    #: (String name, Array[Node] items) -> void
    def initialize(name, items)
      super(name)
      @items = items
    end

    def to_s = "many #{name}[#{@items.join(", ")}]"

    #: () -> Enumerator[Node, void]
    #: () { (Node) -> void } -> void
    def each_item(&blk)
      return to_enum(:each_item) unless block_given?

      @items.each { |item| yield item }
    end

    def names = each_item.map(&:name)
  end

  class Loader
    #: (Array[Integer] codes) -> Node
    def load(codes)
      stack = [] #: Array[Node?]
      i = 0
      while i < codes.length
        case codes[i]
        when 0
          field_value = Leaf.new("l#{i}") #: Leaf
          stack << field_value
        when 1
          field_value = stack.pop #: Leaf
          stack << Pair.new("p#{i}", field_value, i)
        when 2
          field_value = i * 10
          field_left = stack.pop #: Leaf
          stack << Pair.new("q#{i}", field_left, field_value)
        when 3
          size = codes[i + 1] || 0
          i += 1
          field_items = stack.slice!(-size, size) #: Array[Node]
          stack << Many.new("m#{i}", field_items)
        end
        i += 1
      end
      stack.first or raise
    end
  end
end
