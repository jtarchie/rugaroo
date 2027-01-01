class SolveEnv
  class Node
    attr_accessor :kids, :name

    def initialize(name) = (@name = name; @kids = [])
  end
  attr_reader :tree

  def initialize = reset_env

  def reset_env(opts = {})
    opts = { mode: :raw, stack: [] }.merge(opts)
    @tree = opts[:tree]
    @stack = opts[:stack]
    @mode = opts[:mode]
  end

  def save_env = [@tree, @stack, @mode]

  def restore_env(env)
    @tree, @stack, @mode = *env
  end

  def push(node)
    @stack.push([@tree, @mode])
    @tree = node
    yield
    @tree, @mode = *@stack.pop
  end

  def nested(name)
    env = save_env
    node = Node.new(name)
    reset_env(tree: node, mode: :text)
    @tree.kids << Node.new(name + "x")
    restore_env(env)
    node
  end

  def run
    root = Node.new("root")
    push(root) { @tree.kids << nested("a"); @tree.kids << Node.new("b") }
    root.kids.map { |k| k.name + k.kids.size.to_s }
  end
end
