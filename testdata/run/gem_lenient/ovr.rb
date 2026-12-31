require "forwardable"

# mustermann's patterns: Pattern#match makes a Simple, and two of its subclasses answer a MatchData.
module Ovr
  class Simple
    def initialize(s) = @s = s
    def [](_i) = @s
    def to_s = @s
  end
  class Pattern
    def match(string)
      Simple.new(string) if string == "a"
    end
    def params(string)
      return unless (m = match(string))
      m.to_s
    end
  end
  class Rx < Pattern
    def initialize = @regexp = /b(.)/
    def match(string) = @regexp.match(string)
  end
  class Fwd < Pattern
    extend Forwardable
    attr_reader :regexp
    def_delegators :regexp, :match
    def initialize = @regexp = /c(.)/
  end
  class Eq < Pattern
  end
  def self.make(k)
    case k
    when :rx then Rx.new
    when :fwd then Fwd.new
    else Eq.new
    end
  end
end
