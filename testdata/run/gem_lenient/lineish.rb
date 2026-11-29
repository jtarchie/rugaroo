# Parser::Source::Buffer's line table: a typed literal grown by untyped pushes, passed to a private method a dynamic splat call also names.
module Lineish
  class Buf
    def initialize(source) = @source = source

    def line_for(position) = bsearch(line_begins, position)

    private

    def line_begins
      @line_begins ||= begin
        begins = [0]
        index = 0
        while (index = @source.index("\n", index))
          index += 1
          begins << index
        end
        begins << (@source.size + 1)
        begins
      end
    end

    def bsearch(line_begins, position) = line_begins.bsearch_index { |b| b > position } || line_begins.size
  end

  class Coll
    def initialize(items) = @items = items

    def bsearch(*args, &) = @items.to_a.bsearch(*args, &)
  end

  def self.demo(src)
    b = Buf.new(src)
    [b.line_for(0), b.line_for(3), b.line_for(9), Coll.new([[1, 2, 5], 1].first).bsearch { |x| x >= 2 }]
  end
end
