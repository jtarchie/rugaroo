# frozen_string_literal: true

# An exception whose initialize takes the object it is about or a message (Sequel's NoMatchingRow).
module Missish
  class NoRow < StandardError
    attr_reader :ds

    def initialize(msg = nil)
      if msg.is_a?(Ds)
        @ds = msg
        msg = nil
      end
      super
    end
  end

  class Ds
    def initialize(v) = @v = v
    def first(*a, &b) = @v

    def first!(*a, &b)
      first(*a, &b) || raise(NoRow.new(self))
    end
  end
end
