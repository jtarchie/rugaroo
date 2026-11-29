# rubocop's Runner: the source an inspection loop's block answers its yield, and the pair the loop returns destructured.
module Yieldvalish
  class Src
    attr_reader :text

    def initialize(text) = @text = text
  end

  class Loop
    def run(text)
      src, seen = inspect_loop(text)
      [describe(src), seen]
    end

    def inspect_loop(text)
      src = make(text)
      seen = []
      iterate(src) do
        seen << src.text
        next nil if seen.size > 2

        src = Src.new("#{src.text}b")
      end
      [src, seen.flatten]
    end

    def iterate(src)
      loop do
        check(src)
        src = yield
        break unless src
      end
    end

    def check(src) = src.text.size

    def describe(src) = src.text.upcase

    def make(text) = Src.new(text)
  end

  def self.demo(text) = Loop.new.run(text)
end
