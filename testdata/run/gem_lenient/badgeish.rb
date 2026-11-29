# rubocop's Cop::Registry: a Hash iterated before the method that fills it, and an is_a? splitting String from Item.
module Badgeish
  class Item
    attr_reader :name

    def initialize(name) = @name = name
  end

  module Mark; end

  class Foo
    def tag = "foo"
  end

  class FooSub < Foo
    include Mark
  end

  class Bar
    include Mark

    def tag = "bar"
  end

  class Reg
    def initialize = @by_name = {}

    def copy_into(other)
      @by_name.each { |name, item| other.add(name, item) }
      other
    end

    def sorted!
      @by_name = @by_name.sort_by { |name, _item| name }.to_h
      self
    end

    def add(name, item) = @by_name[name] = item

    def names = @by_name.map { |name, item| "#{label(name)}=#{item.name}" }

    def label(name) = name.upcase

    def pick(flag)
      v = flag ? Item.new("i") : "s"
      v.is_a?(String) ? shout(v) : tag(v)
    end

    def shout(text) = "#{text.upcase}!"

    def tag(item) = "<#{item.name}>"

    def set_foo = @v = Foo.new
    def set_sub = @v = FooSub.new
    def set_bar = @v = Bar.new
    def which = @v.is_a?(Mark) ? marked(@v) : plain(@v)
    def marked(x) = "m:#{x.tag}"
    def plain(x) = "p:#{x.tag}"
  end

  def self.demo(text)
    reg = Reg.new
    reg.add("k#{text}", Item.new("i"))
    reg.add("b#{text}", Item.new("x"))
    reg.set_sub
    sub = reg.which
    reg.set_foo
    foo = reg.which
    reg.set_bar
    [reg.sorted!.copy_into(Reg.new).names, reg.pick(true), reg.pick(false), sub, foo, reg.which]
  end
end
