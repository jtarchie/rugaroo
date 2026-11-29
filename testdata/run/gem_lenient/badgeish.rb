# rubocop's Cop::Registry: a Hash iterated before the method that fills it.
module Badgeish
  class Item
    attr_reader :name

    def initialize(name) = @name = name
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
  end

  def self.demo(text)
    reg = Reg.new
    reg.add("k#{text}", Item.new("i"))
    reg.add("b#{text}", Item.new("x"))
    reg.sorted!.copy_into(Reg.new).names
  end
end
