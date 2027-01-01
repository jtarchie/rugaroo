# A list's Strings edited in the block of an each, each_with_index or later loop: the list has the edits (decision 661).
class SolveEdits
  def initialize(src)
    @src = src
    @parts = src.split(",")
  end

  def ivar
    @parts.each { |l| l.strip! }
    @parts.join("|")
  end

  def with_index
    xs = @src.split(",")
    xs.each_with_index { |x, i| x.insert(0, i.to_s) }
    xs
  end

  def early(list)
    list.each do |x|
      next if x == "keep"

      x.each_char { |c| break if c == "b" }
      x.upcase!
      break if x == "STOP"
    end
    list
  end

  def typed_early
    xs = @src.split(",")
    xs.each do |x|
      next if x.include?("b")

      x.upcase!
      return xs if x == "C"
    end
    nil
  end

  def twice(list)
    list.each do |x|
      x.strip!
      x << "1"
      x.prepend("<", "-")
    end
    list.each { |x| x << "2" }
    other = ["q"].map { |x| "#{x}r" }.each { |x| x.size }
    [list, other]
  end

  def nested(list, others)
    list.each { |x| others.each { |y| y << x } }
    others
  end

  def rebound
    xs = @src.split(",")
    xs.each do |x|
      x = x.strip
      x.upcase!
    end
    xs
  end

  def tail(text, all)
    lines = text.split(",")
    if all
      rest = lines
    else
      _a, _b, *rest = lines
    end
    rest.each do |l|
      l.upcase!
      l << "!"
    end
    [lines, rest]
  end

  def tail_moved(text)
    lines = text.split(",")
    _a, *rest = lines
    lines.shift
    rest.each { |l| l.upcase! }
    rest
  end

  def insert_at(text, index)
    copy = text.strip
    copy.insert(index, "é")
    copy.prepend("a", "b")
    copy
  end
end
