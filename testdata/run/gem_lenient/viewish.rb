# Rubocop's `processed_source.lines[i..].find { }`: block calls on an untyped value read its typed Array in place (decision 517).
module Viewish
  class Src
    def initialize(lines) = @lines = lines

    def lines = @lines
  end

  def self.run(src)
    lines = src.lines
    seen = []
    hit = lines.find { |l| seen << l; l.start_with?("b") }
    grown = lines.select { |l| lines << "z" if lines.size < 5; l != "a" }
    doubled = lines.each_with_object(written = []) { |l, acc| acc << l * 2 }
    [hit, seen, grown, doubled.equal?(written), lines.any? { |l| l == "z" }, lines.map { |l| l.upcase }, lines.count { |l| l.size == 1 },
     lines.each_with_object([]) { |l, acc| acc << l * 2 }, lines.partition { |l| l < "c" }, lines.inject(0) { |s, l| s + l.size }]
  end
end
