class SolveReduce
  class Node
    attr_reader :name

    def initialize(name) = @name = name
  end
  TABLE = [[1, :_reduce_1], [2, :_reduce_2], [1, :_reduce_3]].freeze
  def run(toks)
    stack = []
    toks.each { |t| stack.push(t) }
    TABLE.each do |len, meth|
      vals = stack[-len, len]
      stack[-len, len] = []
      stack.push __send__(meth, vals, stack, vals[0])
    end
    stack
  end

  def _reduce_1(val, _values, result)
    result = Node.new(val[0].to_s)
    result
  end

  def _reduce_2(val, _values, result)
    result = [val[0], val[1].name]
    result
  end

  def _reduce_3(val, _values, result)
    result = val[0].length if val.size == 1
    result
  end
end
