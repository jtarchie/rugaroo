class SolveTree
  class Node
    attr_accessor :kind, :children
    attr_reader :text

    def initialize(kind, text = nil)
      @kind = kind
      @text = text
      @children = []
    end
  end

  class Builder
    def initialize = @stack = [Node.new(:root)]

    def add(kind, text)
      node = Node.new(kind, text)
      @stack.last.children << node
      node
    end

    def open(kind)
      node = add(kind, nil)
      @stack.push(node)
      yield self
      @stack.pop
    end

    def root = @stack.first
  end

  class Printer
    def show(node) = "#{node.kind}#{node.text}(#{node.children.map { |c| show(c) }.join(",")})"
    def kinds(node) = node.children.map { |c| c.kind.to_s.upcase }
    def last_text(node) = node.children.last.children.last.text
  end
end
