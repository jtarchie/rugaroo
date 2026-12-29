# frozen_string_literal: true

# Sequel's Function#* answers another class than its parent's; its POOL_CLASS_MAP gets String keys beside Symbols.
module Opish
  module Num
    def *(o) = NumE.new(:*, self, o)
    def twice(o) = NumE.new(:t, self, o)
  end

  class Gen
  end

  class NumE < Gen
    def initialize(op, *a)
      @op = op
      @a = a
    end

    def to_s = "num#{@op}#{@a.size}"
  end

  class Fn < Gen
    include Num
    attr_reader :opts

    def initialize(n, o = {})
      @n = n
      @opts = o
    end

    def *(ce = (arg = false; nil))
      if arg == false
        with_opts(star: true)
      else
        super(ce)
      end
    end

    def twice(ce)
      if ce == 1
        with_opts(one: true)
      else
        super
      end
    end

    def with_opts(o) = self.class.new(@n, @opts.merge(o))
    def to_s = "fn#{@n}#{@opts}"
  end

  class Pool
    MAP = { threaded: "a", single: "b" }
    MAP.to_a.each { |k, v| MAP[k.to_s] = v }
    MAP.freeze
    LIST = [1, 2]
    LIST << "x"
    def self.get(k) = MAP[k]
  end
end
