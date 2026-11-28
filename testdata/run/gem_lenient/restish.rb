# `a, b = nil` makes each target nil; a rest and the targets after it take the value's elements.
class Restish
  def initialize(on)
    @on = on
  end

  def pick
    left, right = nil
    left = "l" if @on
    right = "r" unless @on
    [label(left), label(right)]
  end

  def label(text)
    text.nil? ? "-" : text.upcase
  end

  def split(words)
    first, *middle, last = words
    [first, count(middle), last]
  end

  def count(list)
    list.size
  end

  def nested(pairs)
    key, (low, high) = pairs
    [key, span(low, high)]
  end

  def span(low, high)
    high - low
  end
end
