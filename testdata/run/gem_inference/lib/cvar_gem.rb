# frozen_string_literal: true

# registries kept in class variables that a class body leaves empty and methods fill (decision 641)
module CvarGem
  Entry = Struct.new(:name, :size)

  class Registry
    @@entries = {}
    @@log = []

    def self.define(name, size)
      raise ArgumentError, "#{name} is taken" if @@entries.key?(name)

      @@log << name
      @@entries[name] = Entry.new(name, size)
    end

    def self.entry(name) = @@entries[name]
    def self.names = @@entries.keys
    def self.logged = @@log.map { |n| n.to_s }.join(",")

    def self.reset
      @@log = []
      nil
    end
  end

  class Special < Registry
    def self.grow(name) = @@entries[name].size + 1
  end

  # two types of value
  class Mixed
    @@values = {}
    def self.put(key, value) = @@values[key] = value
    def self.get(key) = @@values[key]
  end

  # the container leaves the class variable: a store the type graph would not see
  class Leaky
    @@items = []
    def self.add(item)
      @@items << item
      @@items.size
    end

    def self.items = @@items
  end

  # what it holds is the program's
  class Plugins
    @@plugins = {}
    def self.register(name, plugin) = @@plugins[name] = plugin
    def self.run(name) = @@plugins[name].call_it
  end

  # nothing is ever stored
  class Never
    @@none = {}
    def self.none?(key) = !@@none.key?(key)
    def self.at(key) = @@none[key]
  end
end
