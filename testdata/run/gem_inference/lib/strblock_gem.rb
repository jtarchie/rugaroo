# frozen_string_literal: true

# A String iterator's block on an untyped receiver (rubocop-ast's offset cache): a String walks itself typed, anything else dispatches (decision 534).
class StrBlockGem
  #: (untyped) -> untyped
  def build_offset_cache(source)
    return ->(offset) { offset } if source.bytesize == source.length

    offset_cache = []
    offset = 0
    last = nil
    source.each_char do |char|
      char.bytesize.times { offset_cache << offset }
      last = char
      offset += 1
    end
    offset_cache << offset
    [offset_cache, last]
  end

  #: (untyped) -> untyped
  def lines(text)
    n = 0
    text.each_line { |l| n += l.size }
    n
  end
end

class StrBlockChars
  def bytesize = 3
  def length = 2

  def each_char
    yield "x"
    yield "yz"
    self
  end
end
