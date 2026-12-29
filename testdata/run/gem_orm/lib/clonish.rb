# frozen_string_literal: true

# Sequel's Dataset#clone returns from its parameter's default; its _clone alias meets a generated helper's Go name.
module Clonish
  class Ds
    attr_reader :opts

    def initialize(o = {})
      @opts = o
      @cache = {}
    end

    def clone(opts = nil || (return self))
      c = super(:freeze => false)
      c.opts.merge!(opts)
      c
    end
    alias _clone clone
    private :_clone
    def copy = _clone
    def ==(o) = o.is_a?(self.class) && opts == o.opts

    def freeze
      @opts.freeze
      self
    end

    private

    def initialize_clone(orig, _ = nil)
      @opts = Hash[orig.opts]
      @cache = {}
    end
  end

  class MockDs < Ds
    def tag = "mock"
  end

  module Inst
    def freeze
      @f = true
      self
    end

    def delete
      _delete
      self
    end

    def f? = @f
    private def _delete = @deleted = true
  end

  class Mdl
    include Inst
  end

  class Album < Mdl
    def freeze
      @g = 1
      super
    end
  end
end
