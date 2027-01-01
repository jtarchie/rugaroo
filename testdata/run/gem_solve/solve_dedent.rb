class SolveDedent
  def initialize(level)
    @level = level
  end

  def dedent(string)
    original = string.encoding
    lines = string.force_encoding(Encoding::BINARY).split("\\\n")
    if lines.length == 1
      lines = [string.force_encoding(original)]
    else
      lines.map! { |s| s.force_encoding(original) }
    end
    lines.each do |line|
      left = @level
      remove = 0
      line.each_char do |char|
        break if left <= 0

        case char
        when ?\s
          remove += 1
          left -= 1
        else
          break
        end
      end
      line.slice!(0, remove)
    end
    string.replace(lines.join)
    @at = string.end_with?("\n")
  end
end

class SolveDedentNode
  attr_reader :children

  def initialize(*children) = @children = children

  def walk(level)
    d = SolveDedent.new(level)
    @children.map do |c|
      if c.is_a?(SolveDedentNode)
        c.walk(level)
      else
        s = c.dup
        d.dedent(s)
        s
      end
    end
  end
end
