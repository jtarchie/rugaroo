# frozen_string_literal: true

# Sequel's Model has one mixed-in module answer another's freeze, each and first with a different signature.
module Eachish
  class Row
    module InstanceMethods
      attr_reader :values

      def initialize(v = {}) = @values = v

      def freeze
        values.freeze
        super
      end

      def delete
        _delete
        self
      end

      def save(o = {})
        return freeze if o[:f]

        delete
      end

      def _delete = @d = true
    end

    module Assoc
      def freeze
        assocs.freeze
        super
      end

      def assocs = @assocs ||= {}
    end
    include InstanceMethods
    include Assoc
  end

  class Album < Row
    def name = values[:name]
  end

  class Ds
    include Enumerable
    def initialize(*r) = @r = r

    def each(*args)
      @r.each { |x| yield x }
      self
    end
  end

  class Mdl
    module ClassMethods
      def dataset = @dataset ||= Ds.new(3, 1, 2)
      %w[each map sort_by first to_a].each do |m|
        class_eval("def #{m}(*args, &block); dataset.#{m}(*args, &block) end", __FILE__, __LINE__)
      end
    end
    extend Enumerable
    extend ClassMethods
  end

  class Titles < Mdl; end
end
