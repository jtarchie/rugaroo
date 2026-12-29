class Indiffish < Hash
  def self.[](*args) = new.merge!(Hash[*args])

  def [](key) = super(convert_key(key))

  def []=(key, value)
    super(convert_key(key), convert_value(value))
  end

  def key?(key) = super(convert_key(key))
  def delete(key) = super(convert_key(key))

  def merge!(*other_hashes)
    other_hashes.each do |other_hash|
      if other_hash.is_a?(self.class)
        super(other_hash)
      else
        other_hash.each_pair do |key, value|
          key = convert_key(key)
          value = yield(key, self[key], value) if block_given? && key?(key)
          self[key] = convert_value(value)
        end
      end
    end
    self
  end
  alias update merge!

  def merge(*other_hashes, &block) = dup.merge!(*other_hashes, &block)

  private

  def convert_key(key) = key.is_a?(Symbol) ? key.to_s : key

  def convert_value(value)
    case value
    when Indiffish then value
    when Hash then Indiffish[value]
    when Array then value.map { |v| convert_value(v) }
    else value
    end
  end
end

module Indiffuse
  class Box
    attr_accessor :params

    def initialize = @params = Indiffish.new

    def add(other)
      @params = @params.merge(other) { |_k, v1, v2| v2 || v1 } if other.any?
    end

    def add_all(a, b)
      @params = @params.merge(a, b)
    end
  end
end

module Indiffuse
  class Loose
    attr_accessor :params

    def initialize(x) = @params = x

    def add(other)
      @params = @params.merge(other) { |_k, v1, v2| v2 || v1 } if other.any?
    end

    def plain(other) = @params.merge(other)
    def upd(other) = @params.update(other)
  end
end
