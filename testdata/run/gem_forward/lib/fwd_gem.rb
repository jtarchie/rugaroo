# frozen_string_literal: true

# Proxies that hand what they lack to the object they hold, as connection_pool's Wrapper and rack's BodyProxy do.
class FwdGem
  class Proxy < BasicObject
    def initialize(obj)
      @obj = obj
    end

    def own = 1

    def with
      yield @obj
    end

    def respond_to_missing?(name, all = false)
      @obj.respond_to?(name, all)
    end

    def method_missing(name, *args, **kwargs, &block)
      with do |o|
        o.send(name, *args, **kwargs, &block)
      end
    end
  end

  # its super passes the name on, to Proxy's
  class Loud < Proxy
    def method_missing(name, *args, **kwargs, &block)
      ::Kernel.puts "asked #{name}"
      super
    end
  end

  def self.wrap(obj) = Proxy.new(obj)
  def self.loud(obj) = Loud.new(obj)
  def self.sizes(obj) = [obj.size, obj.first]
  def self.joined(obj) = [1, obj].join("/")
  def self.total(list) = list.map(&:size).sum
  def self.ask(obj, name) = obj.respond_to?(name) ? obj.__send__(name) : :none
end
