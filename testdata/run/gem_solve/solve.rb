module Solve
  module Common
    attr_reader :nodes

    def initialize = @nodes = [self].freeze
  end

  class Client
    include Common

    def id = 7
  end
end
