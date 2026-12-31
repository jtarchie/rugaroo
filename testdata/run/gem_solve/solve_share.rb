# Lists whose stores do not fit one element type: each stays what Ruby has, whatever the solve typed first.
module SolveShare
  class Share
    class Node
      attr_accessor :kids
      attr_reader :name

      def initialize(name)
        @name = name
        @kids = []
      end
    end

    def self.fill(list, v) = list << v
    def self.names(list) = list.map { |x| x.is_a?(Node) ? x.name : x }

    def self.by_param
      n = Node.new("p")
      n.kids << Node.new("a")
      fill(n.kids, :sym)
      fill(n.kids, "s")
      names(n.kids)
    end
  end

  class Keep
    class Node
      attr_accessor :kids
      attr_reader :name

      def initialize(name)
        @name = name
        @kids = []
      end
    end

    def by_swap
      n = Node.new("s")
      n.kids << Node.new("a")
      m = Node.new("t")
      list = [1, Node.new("b")]
      m.kids = list
      list << :late
      [m.kids.size, m.kids.last]
    end
  end

  class Mapped
    class Node
      attr_accessor :kids
      attr_reader :name

      def initialize(name)
        @name = name
        @kids = []
      end
    end

    def run
      n = Node.new("m")
      n.kids << Node.new("a")
      n.kids.push(Node.new("b"), Node.new("c"))
      n.kids.map! { |k| k.name == "b" ? [Node.new("x"), Node.new("y")] : k }.flatten!
      n.kids.map(&:name)
    end

    def swap
      n = Node.new("m")
      n.kids << Node.new("a")
      n.kids.map! { |k| k.name }
      n.kids
    end
  end
end
