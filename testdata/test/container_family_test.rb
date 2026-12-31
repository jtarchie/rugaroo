# frozen_string_literal: true

require "minitest/autorun"
require "set"

# A Hash, Array or Set subclass that is subclassed again: the parent's methods reach the child's overrides (decision 614)
module ContainerFamilyTests
  class Ref < Hash
    attr_reader :log

    def initialize(first)
      super()
      @log = [first]
      self[:x] = first
    end

    def kind = "ref"
    def show = "#{kind} #{size} #{self[:x]}"
    def cached(key) = fetch(key) { self[key] = yield }
    def limit = fetch(:limit, self[:missing])
    def ==(other) = super && kind == other.kind
    def tell = secret

    private

    def secret = "s-#{kind}"
  end

  class Many < Ref
    attr_accessor :note

    def initialize(first, note)
      super(first)
      @log << note
      @note = note
    end

    def kind = "many"
  end

  module Single
    def kind = "single #{super}"
  end

  class One < Many
    include Single

    def [](key) = super || "none"
    def key?(_key) = true
    def inspect = "#<One>"

    private

    def secret = "one #{super}"
  end

  class HashFamilyTest < Minitest::Test
    def refs = [Ref.new(1), Many.new(2, 3), One.new(4, 5)]

    def test_parent_methods_reach_overrides
      assert_equal ["ref 1 1", "many 1 2", "single many 1 4"], refs.map(&:show)
      assert_equal ["s-ref", "s-many", "one s-single many"], refs.map(&:tell)
    end

    def test_container_method_overridden_below_the_top
      assert_equal [nil, nil, "none"], refs.map { |r| r[:q] }
      assert_equal [false, false, true], refs.map { |r| r.key?(:q) }
      assert_equal [nil, nil, "none"], refs.map(&:limit)
    end

    def test_ivars_and_container
      one = One.new(4, 5)
      assert_equal 9, one.cached(:y) { 9 }
      assert_equal %i[x y], one.keys
      assert_equal [4, 5], one.log
      assert_equal "x=4,y=9", one.map { |k, v| "#{k}=#{v}" }.join(",")
    end

    def test_dup_is_its_own_object
      one = One.new(4, 5)
      copy = one.dup
      copy[:z] = 1
      copy.note = 6
      assert_equal [One, 2, 1, 5, 6], [copy.class, copy.size, one.size, one.note, copy.note]
      assert_equal one.dup, one
      refute_equal copy, one
    end

    def test_classes
      one = One.new(4, 5)
      assert_equal [One, Single, Many, Ref, Hash], One.ancestors.take(5)
      assert_equal [true, true, true, false], [one.is_a?(Hash), one.is_a?(Many), Hash === one, Ref.new(1).is_a?(Many)]
      kinds = [Ref.new(1), Many.new(2, 3), one, { a: 1 }].map do |o|
        case o
        when One then "one"
        when Ref then "ref"
        when Hash then "hash"
        end
      end
      assert_equal %w[ref ref one hash], kinds
    end

    def test_inspected_inside_a_container
      assert_equal "[{x: 1}, #<One>]", [Ref.new(1), One.new(4, 5)].inspect
    end
  end

  class Stack < Array
    def name = "stack"
    def show = "#{name}: #{join(",")} #{first}"

    def add(item)
      self << item
      self
    end
  end

  class Named < Stack
    def initialize(label)
      super()
      @label = label
    end

    def name = "named #{@label}"
    def first = "f#{super}"
    def <<(item) = super(item.to_s)
  end

  class Tags < Set
    def kind = "tags"
    def show = "#{kind} #{to_a}"
  end

  class MoreTags < Tags
    def kind = "more"
  end

  class ArrayAndSetFamilyTest < Minitest::Test
    def test_array
      assert_equal "stack: 1,2 1", Stack.new.add(1).add(2).show
      named = Named.new("bob").add(3).add(4)
      assert_equal "named bob: 3,4 f3", named.show
      assert_equal [Named, 2, "4"], [named.class, named.length, named.last]
    end

    def test_set
      tags = MoreTags.new
      tags << 1 << 2 << 1
      assert_equal "more [1, 2]", tags.show
      assert_equal [2, true], [tags.size, tags.include?(2)]
    end
  end

  module Label
    def label = "#{self} #{to_s.size} #{inspect}"
    def pick(key) = self[key]
    def many? = size > 1
    def same?(other) = self == other
  end

  class Labelled < Hash
    include Label

    def show = label
  end

  class Defaulted < Labelled
    def [](key) = super || :none
  end

  class ModuleOnFamilyTest < Minitest::Test
    def test_a_modules_calls_on_self
      hash = Defaulted.new
      hash[:a] = 1
      hash[:b] = 2
      assert_equal "#{{ a: 1, b: 2 }} 12 #{{ a: 1, b: 2 }}", hash.show
      assert_equal [1, :none, true, true], [hash.pick(:a), hash.pick(:z), hash.many?, hash.same?(hash.dup)]
    end
  end

  # An ordinary class whose override answers its parent's self
  class Base
    attr_reader :items

    def initialize = @items = []

    def add(item)
      @items << item
      self
    end
  end

  class Middle < Base
    def add(item) = super
  end

  class Leaf < Middle
    def add(item) = super(item.to_s)
  end

  class SelfReturnTest < Minitest::Test
    def test_override_returning_the_parents_self
      assert_equal [[1, 2], %w[1 2]], [Middle.new, Leaf.new].map { |b| b.add(1).add(2).items }
    end
  end

  # `new` in a class method builds the class it was called on, however far down (#293).
  class Made < Hash
    attr_reader :n

    def initialize(n = 0)
      super()
      @n = n
    end

    def self.make = new
    def self.sized(n) = new(n + 1)
    def self.twice = self.new(2)
  end

  class MadeMore < Made
    def initialize(n = 0)
      super(n * 2)
    end
  end

  class MadeMost < MadeMore
  end

  class MadeList < Array
    def self.make = new
  end

  class MadeListMore < MadeList
  end

  class MadeSet < Set
    def self.make = new

    def self.of(x)
      s = new
      s << x
      s
    end
  end

  class MadeSetMore < MadeSet
  end

  class InheritedNewTest < Minitest::Test
    def test_hash_family
      assert_equal %w[Made MadeMore MadeMost], [Made, MadeMore, MadeMost].map { |k| k.make.class.name.split("::").last }
      assert_equal MadeMost, MadeMost.make.class
      assert_equal [2, 4, 4], [Made.sized(1).n, MadeMore.sized(1).n, MadeMost.twice.n]
      h = MadeMore.make
      h[:a] = 1
      assert_equal 1, h[:a]
    end

    def test_array_and_set_families
      assert_equal [MadeList, MadeListMore], [MadeList.make.class, MadeListMore.make.class]
      assert_equal [MadeSet, MadeSetMore], [MadeSet.make.class, MadeSetMore.of(3).class]
      assert_equal [3], MadeSetMore.of(3).to_a
    end
  end
end
