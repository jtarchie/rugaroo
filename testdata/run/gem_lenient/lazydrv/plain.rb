module Lazydrv
  class Plain
    NAME = "plain".freeze

    def initialize(host) = @host = host

    def to_s = "#{NAME} #{@host}"
  end
end
