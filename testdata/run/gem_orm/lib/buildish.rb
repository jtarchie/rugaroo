# frozen_string_literal: true

# Sequel builds methods as it loads: from computed Strings, a constant's proc, and modules held in locals.
module Buildish
  class Ds
    def self.build(mod, name, body)
      lines = ["def #{name}"]
      lines << body.to_s
      lines << "end"
      mod.class_eval(lines.join("\n"), __FILE__, __LINE__)
    end
    build(self, :one, 1)
    build(self, :two, 2)
  end

  class Other
    Ds.build(self, :three, 3)
  end

  class Late; end

  module Lib
    NAME = "lib"
    RULES = proc do
      rule(/a/, "b")
      rule(/c/, NAME)
      words(%w[x y])
    end
  end

  module Lib
    module Inf
      NAME = "inf"
      @rules = []
      @words = []
      def self.rule(a, b) = @rules.insert(0, [a, b])
      def self.words(*w) = (@words << w).flatten!
      def self.all = [@rules, @words]
      instance_exec(&RULES)
    end

    module Inf2
      @rules = []
      @words = []
      class << self
        def rule(a, b) = @rules.push([a, b])
        def words(w) = @words = w
        def all = [@rules, @words]
      end
      instance_exec(&RULES)
    end
  end

  class Model
    module ClassMethods
      def plugin(m)
        if m.const_defined?(:ClassMethods, false)
          cm = m::ClassMethods
          extend(cm)
        end
        include(m::InstanceMethods) if m.const_defined?(:InstanceMethods, false)
      end

      def base = "base"
    end

    module InstanceMethods
      def hi = "hi"
    end
    extend ClassMethods
    plugin self
  end

  module Stamp
    module ClassMethods
      def stamped = "stamped #{base}"
    end

    module InstanceMethods
      def hi = "stamp #{super}"
    end
  end
  Model.plugin(Stamp)
end
