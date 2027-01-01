# parser's lexer: a method that only hands its arguments on, one nothing calls, and a slice at an untyped position.
class SolveForward
  class Literal
    attr_reader :type, :start, :stop

    def initialize(lexer, type, start, stop = nil, indent = false)
      @lexer = lexer
      @type = type
      @start = start
      @stop = stop
      @indent = indent
    end

    def width = @stop ? @stop - @start : 0
    def indent? = @indent
  end

  class Buffer
    def initialize(source) = @source = source

    def slice(start, length = nil)
      length = 1 if length.nil?
      @source[start, length]
    end

    def at(key) = @source[key]
  end

  def initialize(buffer)
    @buffer = buffer
    @stack = []
  end

  def push(*args)
    literal = Literal.new(self, *args)
    @stack.push(literal)
    literal.width
  end

  def scan
    [push("<<", 2, 9, true), push("%w", 4), push(:sym, 1, 3), @stack.map(&:indent?), @stack.map(&:type)]
  end

  def parse(buffer)
    @buffer = buffer
    @buffer.slice(1, 3)
  end

  # A callback: its name is known only at run time, so nothing seems to call it.
  def on_word(word)
    return :other unless own?(word)

    :own
  end

  def notify(callback, word) = public_send(callback, word)

  # The same through a module's method that the class overrides with a default.
  module Matching
    def on_mark(mark)
      return :other unless mine?(mark)

      :mine
    end

    def mine?(_mark)
      raise NotImplementedError
    end
  end

  class Matcher
    include Matching

    def mine?(mark = self) = mark.is_a?(Matcher)
    def notify(callback, mark) = public_send(callback, mark)
  end

  def own?(obj = self) = obj.is_a?(SolveForward)

  # Nothing calls it.
  def tokenize(buffer)
    [parse(buffer), @stack]
  end
end
