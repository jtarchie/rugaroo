module Hookclassish
  class Err < StandardError; end

  class Base
    def self.inherited(sub)
      super
      level = 10
      err = Class.new(Err)
      err.define_singleton_method(:level) { level ||= 3 }
      sub.const_set(:Failure, err)
    end
  end
end
