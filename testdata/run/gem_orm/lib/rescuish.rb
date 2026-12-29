# frozen_string_literal: true

# Sequel's pools rescue a list of classes an ivar holds.
module Rescuish
  class Pool
    def initialize(db) = @errs = db.send(:errs).dup.freeze

    def hold(x)
      yield x
    rescue KeyError, *@errs => e
      "got #{e.class}"
    end
  end

  class Db
    def go(x, &b) = Pool.new(self).hold(x, &b)

    private

    def errs = [ArgumentError, IOError]
  end

  class Db2 < Db
    private def errs = []
  end
end
