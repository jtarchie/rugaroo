# frozen_string_literal: true

# Sequel subclasses a dataset class held in a variable and includes modules into the subclass.
module Runclassish
  module Loud
    def sql = "#{super}!"
    def loud? = true
  end

  class Ds
    attr_reader :db, :opts

    def initialize(db, opts = {})
      @db = db
      @opts = opts
    end

    def sql = "sql#{opts.size}"
    def loud? = false

    def with_extend(*mods)
      c = Class.new(self.class)
      c.include(*mods) unless mods.empty?
      o = c.freeze.allocate
      o.instance_variable_set(:@db, @db)
      o.instance_variable_set(:@opts, @opts)
      o.freeze
    end
  end

  class MockDs < Ds
    def sql = "mock#{super}"
  end

  class Db
    attr_reader :dataset_class

    def initialize
      @dataset_class = MockDs
      @mods = []
    end

    def extend_datasets(mod)
      if @mods.empty?
        @mods = [mod]
        @dataset_class = Class.new(@dataset_class)
      else
        @mods << mod
      end
      @dataset_class.send(:include, mod)
    end

    def dataset = @dataset_class.new(self)
  end
end
