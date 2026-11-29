# Rubocop's `cop_config.fetch('AllowedIdentifiers') { [] }` on an untyped typed Hash: found in place, the block only on a miss (decision 518).
module Lookish
  class Cfg
    def initialize(h) = @h = h

    def config = @h
  end

  def self.run(cfg, list)
    c = cfg.config
    calls = []
    found = c.fetch("a") { |k| calls << k; [] }
    missing = c.fetch("zz") { |k| calls << k; [k] }
    nokey = c.fetch(1) { |k| calls << k; :int }
    from_list = list.fetch(1) { |i| i * 10 }
    out_list = list.fetch(9) { |i| i * 10 }
    [found, missing, nokey, from_list, out_list, calls, c.fetch("b") { 0 }]
  end
end
