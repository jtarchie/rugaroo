# rubocop's Lint/LiteralAsCondition#on_case and ConfigObsoletion#load_rules: a bare `next` after a block an untyped
# receiver takes, and an append in a `when Array` arm (2026-12-30).
class Casish
  attr_reader :seen

  def initialize
    @seen = []
  end

  def add(found, message: nil)
    @seen << [found, message]
    yield found if block_given?
  end

  def on_case(node)
    if (cond = node.cond)
      return if !cond.frozen? && !cond.nil?

      check(node)
    else
      node.whens.each do |w|
        next unless w.whens.all?(&:lit?)

        first = w.whens.first
        add(first.cond, message: first.cond)
      end
    end
  end

  def check(node) = add(node.cond)

  def merged(rules, more)
    rules.merge(more) do |_key, first, second|
      case first
      when Hash
        first.merge(second)
      when Array
        first.concat(second)
      end
    end
  end

  # rubocop-ast's static_string: a return as a value inside a block's case arm
  def static(parts)
    parts.map do |part|
      case part.cond
      when String then part.cond
      when :begin then static(part.whens) || (return nil)
      else return nil
      end
    end.join
  end
end

# An exception with its own cause reader, kept before it is raised (rubocop's ErrorWithAnalyzedFileLocation).
class Causish < StandardError
  attr_reader :cause, :cop

  def initialize(cause:, cop:)
    super()
    @cause = cause
    @cop = cop
  end
end

class Causes
  # rubocop-ast's Node: to_a is another name of the children reader
  class Tree
    attr_reader :children
    alias to_a children

    def initialize(children) = @children = children
  end

  def initialize = @errors = []

  def guard(cop)
    yield
  rescue StandardError => e
    @errors << Causish.new(cause: e, cop: cop)
  end

  def each = @errors.each { |e| yield e.cause, e.cop }
  def elements(node) = Array(node).compact
  def stars(match) = match[0].scan("*").count
  def largest(list) = list.map { |s| s.scan(/(\d+)\$/).map { |(d)| d.to_i }.max }.max
end

# rubocop's SpaceCorrector extends SurroundingSpace, whose methods call what only an includer or extender defines.
module Extish
  module Space
    private

    def side(range:, side:, newlines: false)
      return range + 1 if side == :right || newlines

      range * source.size
    end
  end

  class Corrector
    extend Space

    class << self
      attr_reader :source

      def remove(source, at)
        @source = source
        [side(range: at, side: :right), side(range: at, side: :left)]
      end
    end
  end

  class Cop
    include Space

    def source = "x"
    def go(at) = side(range: at, side: :left)
  end
end

# regexp_parser's `Subexpression.instance_eval { def terminal?; false end }`: the defs are the class's own methods.
module Evalish
  module ClassMethods; end

  module Shared
    def self.included(base) = base.extend(ClassMethods)
  end

  class Leaf
    include Shared
    attr_reader :kids

    def initialize(kids = []) = @kids = kids
  end

  class Branch < Leaf; end

  Shared.class_eval       { def end?; self.class.end? end }
  ClassMethods.class_eval { def end?; true end }
  Branch.instance_eval    { def end?; false end }
  Branch.instance_eval do
    def made(kids) = new(kids)
  end

  def self.walk(node, &blk)
    blk.call(node)
    node.kids.each { |k| walk(k, &blk) } unless node.end?
  end
end
