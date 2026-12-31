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
