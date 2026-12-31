# A constant's signature that contradicts its literal value: the value wins.
module SigConst
  module G
    SEP = /[&] */n
    LIST = %w[a b].freeze
    def self.split(s) = s.split(SEP)
  end
end
