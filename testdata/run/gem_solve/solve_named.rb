class SolveNamed
  class Node
    attr_reader :kind, :text
    attr_accessor :kids

    def initialize(kind, text = nil)
      @kind = kind
      @text = text
      @kids = []
    end
  end

  module Out
    class Plain
      def self.convert(node, opts) = new(opts).show(node)

      def initialize(opts)
        @opts = opts
        @names = Hash.new { |h, k| h[k] = :"show_#{k}" }
      end

      def show(node) = send(@names[node.kind], node, 1)
      def show_list(node, depth) = node.kids.map { |k| show(k) }.join(@opts[:sep]) + "/#{depth}"
      def show_text(node, _depth) = node.text.to_s.upcase
    end
  end

  class Fixer
    def self.convert(node, top = node) = new(top).fix(node)

    def initialize(top) = @top = top

    def fix(node)
      name = "fix_#{node.kind}"
      send(name, node) if respond_to?(name)
      node
    end

    def fix_list(node)
      node.kids = node.kids.reject { |k| k.text == "" }
      node.kids.each { |k| fix(k) }
    end

    def fix_text(node) = @top.kids.size
  end

  def self.render(root, name)
    Fixer.convert(root)
    copy = Node.new(:list)
    copy.kids = Marshal.load(Marshal.dump(root.kids))
    split = lambda do |list|
      last = list.kids.last
      [block_given? ? yield : nil, last, list.kids.size]
    end
    extra, last, size = split.call(copy)
    copy.kids << last if last
    [Out.const_get(name).convert(copy, { sep: "+" }), extra, size, root.kids.size]
  end

  def self.build
    root = Node.new(:list)
    root.kids << Node.new(:text, "a")
    root.kids << Node.new(:text, "")
    root.kids << Node.new(:text, "b")
    root
  end
end
