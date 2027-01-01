# frozen_string_literal: true

# Lists that go through a setter, a lambda's result, concat and a deep copy on the way (decision 658).
module SolveSetter
  class Node
    attr_accessor :kids, :name

    def initialize(name)
      @name = name
      @kids = []
    end

    def names = kids.map { |k| k.kids.empty? ? k.name : [k.name, k.names] }
  end

  class Work
    def initialize(names)
      @root = Node.new("root")
      names.each { |n| @root.kids << Node.new(n) }
    end

    # a list built in a local, then assigned
    def wrap
      tmp = []
      @root.kids.each do |c|
        if c.name == "b"
          tmp << c
        else
          tmp << Node.new("p")
          tmp.last.kids << c
        end
      end
      @root.kids = tmp
      tmp << Node.new("late") # the same list
      @root.names
    end

    # one swapped for a new one, in a lambda
    def rows
      rows = []
      add = lambda do |n|
        k = Node.new(n)
        k.kids, rows = rows, []
        @root.kids << k
      end
      rows << Node.new("x")
      add.call("head")
      rows << Node.new("y")
      rows << Node.new("z")
      add.call("foot")
      @root.names
    end

    # a lambda that answers this list or another kind: no copy of it
    def either
      pick = lambda do |n|
        if n.name == "root"
          n.kids
        else
          n.kids.map { |k| k.name.to_sym }
        end
      end
      pick.call(@root) << Node.new("more")
      [@root.names, pick.call(@root.kids.first)]
    end

    def copy(other)
      other.kids = Marshal.load(Marshal.dump(@root.kids))
      other.kids.first.name = "copied"
      other.kids << Node.new("own")
      @root.kids.concat(Marshal.load(Marshal.dump(other.kids)))
      @root.kids.last.name = "last"
      [@root.names, other.names]
    end

    def split
      @root.kids.map! do |c|
        if c.name == "a"
          parts(c)
        else
          c
        end
      end.flatten!
      @root.names
    end

    def parts(node)
      out = []
      out << Node.new("#{node.name}1")
      out << Node.new("#{node.name}2")
      out
    end
  end

  # names made by a Hash's default block
  class Show
    def initialize
      @names = Hash.new { |h, k| h[k] = :"show_#{k}" }
      @odd = Hash.new { |_, k| k == :plain ? "other" : :"show_#{k}" }
    end

    def call(kind, node) = [send(@names[kind], node), send(@odd[kind], node)]
    def show_plain(node) = "plain #{node.name}"
    def show_loud(node) = "#{node.name}!"
    def other(node) = "other #{node.name}"
  end
end
