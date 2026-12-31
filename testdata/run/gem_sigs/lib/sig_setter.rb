# A writer declared narrower than what the variable holds.
module SigSetter
  class G
    attr_accessor :size
    def initialize = @size = nil
    def grow = @size = (@size || 0) + 1
  end
end
