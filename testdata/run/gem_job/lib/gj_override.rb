class GjStack
  def initialize
    @que = []
  end

  def push(obj, **kw)
    store(obj, **kw)
    self
  end

  def total = @que.size

  private

  def store(obj, **_kw)
    @que.push [obj, 1]
  end
end

class GjMulti < GjStack
  def initialize
    super
    @n = 0
    @ques = Hash.new { |h, k| h[k] = [] }
  end

  def total = @n

  private

  def store obj, options = {}
    @ques[options[:key]].push obj
    @n += 1
  end
end
