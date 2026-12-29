# frozen_string_literal: true

# yield of a value a branch narrowed: evaluated once (Sequel's mock adapter).
module Fetchish
  def self.dups = (@dups ||= [])

  class Cnt
    def dup
      Fetchish.dups << 1
      super
    end
  end

  class F
    def go(f, &block)
      case f
      when Cnt
        yield f.dup
      when Array
        if f.all? { |h| h.is_a?(Hash) }
          f.each { |h| yield h.dup }
        else
          go(f.shift, &block)
        end
      when Proc
        h = f.call(1)
        if h.is_a?(Hash)
          yield h.dup
        elsif h
          h.each { |h1| yield h1.dup }
        end
      when nil
      else
        raise "x"
      end
    end
  end
end
