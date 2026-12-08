# frozen_string_literal: true

# A local assigned in one branch only is nil on the other (rubocop's Style/GuardClause#register_offense).
class Branchlocal
  def initialize(src) = @src = src

  def reg(node)
    example = "ex"
    if @src[:long]
      return if node.nil?

      example = "long"
      replacement = "rep"
    end
    out = []
    [1].each do |c|
      out << auto(c, example, replacement)
    end
    out
  end

  def auto(_c, example, multiline) = multiline || example
end
