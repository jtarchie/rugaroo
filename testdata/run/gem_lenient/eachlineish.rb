# frozen_string_literal: true

# An iterator that takes keywords, called on a value known only when it runs (rubocop's Layout/EndOfLine:
# `processed_source.raw_source.each_line.with_index do ... end`).
class Eachlineish
  def initialize(src) = @src = src

  def raw = @src[:s]

  def run
    out = []
    raw.each_line.with_index do |line, index|
      break if index >= 2

      out << [line, index]
    end
    raw.each_line { |l| out << l.size }
    raw.each_line(chomp: true) { |l| out << l }
    out
  end
end
