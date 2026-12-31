module Evalself
  class Builder
    attr_reader :ran

    def initialize(&block)
      @ran = []
      instance_eval(&block) if block_given?
    end

    def run(x) = @ran << x
  end

  class Plain
    def initialize = @ran = []
    def build(&block)
      instance_eval(&block)
      @ran
    end

    def run(x) = @ran << x
  end
end

module Evalself
  # cuba's: the block goes through `new` and an instance variable
  class App
    attr_reader :log

    def self.define(&block) = new(&block)

    def initialize(&blk)
      @blk = blk
      @log = []
    end

    def on(name)
      @log << name
      yield name if block_given?
    end

    def call
      instance_eval(&@blk)
      @log
    end
  end

  # keeps its block and calls it too: the block's self stays its own
  class Kept
    def initialize(&blk) = @blk = blk
    def plain = @blk.call(1)
    def evaled = instance_eval(&@blk)
  end
end

module Evalself
  # a class method running its block on the class
  class D
    def self.build(&b) = instance_eval(&b)
    def self.go = 5
  end
end
