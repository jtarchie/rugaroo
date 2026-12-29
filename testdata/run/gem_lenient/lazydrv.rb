# redis-client's driver registry: a block requires the file that defines what it returns, and a Range's ends whose parts
# overflow though the ends do not (decision 598).
module Lazydrv
  @drivers = {}

  class << self
    def register(name, &block) = @drivers[name] = block

    def driver(name) = @drivers.fetch(name).call
  end

  register :plain do
    require "lazydrv/plain"
    Plain
  end

  RANGE = ((((2**64) / 2) * -1)..(((2**64) / 2) - 1)).freeze
  FLOOR = -7 / 2

  driver(:plain) # loaded at start, as redis-client's default_driver is
end
