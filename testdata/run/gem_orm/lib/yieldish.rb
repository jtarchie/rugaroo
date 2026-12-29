# frozen_string_literal: true

# Sequel asks for its block with defined?(yield), and its pools use the value of sync { ... }.
module Yieldish
  def self.infl
    yield 5 if defined?(yield)
    5
  end

  class Db
    def self.hook = @hook

    def self.after
      raise ArgumentError, "need block" unless defined?(yield)

      lk = Mutex.new
      lk.synchronize do
        prev = @hook
        @hook = proc do |db|
          prev&.call(db)
          yield(db)
        end
      end
    end

    def self.connect(n)
      begin
        db = new(n)
        return yield(db) if defined?(yield)
      ensure
        puts "closed" if defined?(yield)
      end
      db
    end
    attr_reader :n

    def initialize(n)
      @n = n
      @mutex = Mutex.new
      @size = [1, 2]
      yield self if defined?(yield)
    end

    def sync
      @mutex.synchronize { yield }
    end

    def size = sync { @size[0] }
    def bump = (sync { @size[0] += 1 })

    def fill
      if times = sync { @size[1] > @size[0] ? @size[1] - @size[0] : false }
        times
      else
        :none
      end
    end

    def quiet
      sync { @size[1] = 9 }
      nil
    end
  end
end
