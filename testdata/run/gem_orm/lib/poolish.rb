# frozen_string_literal: true

# A class picked by option, its file required by a computed relative name (Sequel's connection pools).
module Poolish
  NAMES = { single: :Single, double: :Double }.freeze

  def self.pick(kind)
    name = NAMES.fetch(kind)
    require_relative "poolish/#{kind}"
    Poolish.const_get(name)
  end
end
