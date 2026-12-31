# frozen_string_literal: true

require "minitest/autorun"

# Methods named like the Go helpers rugaroo generates, and self held in a module's containers (decision 615)
module HelperNamesTests
  class Named
    def initialize = @x = 1
    def _dup = "my dup"
    def _copy(arg) = "my copy #{arg}"
    def _clone = "my clone"
    def _class_id = "id"
    def _ivars = "iv"
    def _to_any = "any"
    def _lookup(key) = "look #{key}"
    def _tuple = "tup"
    def _inspect_rec = "rec"
  end

  class Aliased
    alias _clone clone
    private :_clone
    def copy = _clone
    def clone = :mine
  end

  class Under
    attr_accessor :_value

    def run(&) = _each2(&)
    def _key = 1
    def _date = "d"
    alias _copy _date

    private

    def _each2
      yield 1
      yield 2
    end
  end

  module Tag
    def _tag = "t#{_key}"
  end

  class Over < Under
    include Tag

    def _key = super + 1
  end

  module Holder
    #: (Hash[Symbol, untyped]) -> Hash[Symbol, untyped]
    def tag(hash) = hash.merge(model: self)
    def opts = { model: self }
    def pair(name) = [self, name].hash
    def alone = [self].size
    def kinds = [self, :a].map(&:class).size
  end

  class Held
    include Holder
  end

  class HelperNamesTest < Minitest::Test
    def test_names_of_generated_helpers
      named = Named.new
      assert_equal ["my dup", "my copy 1", "my clone", "id", "iv"], [named._dup, named._copy(1), named._clone, named._class_id, named._ivars]
      assert_equal ["any", "look 2", "tup", "rec"], [named._to_any, named._lookup(2), named._tuple, named._inspect_rec]
      assert_equal [Named, Named, 1], [named.dup.class, named.clone.class, [named].dup.size]
    end

    def test_alias_of_clone
      assert_equal [Aliased, :mine], [Aliased.new.copy.class, Aliased.new.clone]
    end

    def test_underscored_methods_dispatch
      over = Over.new
      over._value = 3
      seen = []
      over.run { |x| seen << x }
      assert_equal [[1, 2], 3, 2, "d", "d", "t2"], [seen, over._value, over._key, over._date, over._copy, over._tag]
      assert_equal [2, true], [over.send(:_key), over.respond_to?(:_tag)]
    end

    def test_self_in_a_modules_containers
      held = Held.new
      assert_equal %i[a model], held.tag({ a: 1 }).keys
      assert_same held, held.opts[:model]
      assert_equal [true, 1, 2], [held.pair(:x) == held.pair(:x), held.alone, held.kinds]
    end
  end

  class TemporaryNameTest < Minitest::Test
    def test_set_temporary_name
      mod = Module.new do
        def hi = "hi"
      end
      assert_same mod, mod.set_temporary_name("fake<x>")
      assert_equal ["fake<x>", "fake<x>", "fake<x>"], [mod.name, mod.to_s, mod.inspect]
    end

    def test_refused_names
      mod = Module.new do
        def hi = "hi"
      end
      assert_equal "can't change permanent name", assert_raises(RuntimeError) { Held.set_temporary_name("fake<y>") }.message
      assert_equal "no implicit conversion of Integer into String", assert_raises(TypeError) { mod.set_temporary_name([5, "a"][0]) }.message
      assert_equal "empty class/module name", assert_raises(ArgumentError) { mod.set_temporary_name("") }.message
      assert_raises(ArgumentError) { mod.set_temporary_name("Foo::Bar") }
    end
  end
end
