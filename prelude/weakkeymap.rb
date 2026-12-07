# rbs_inline: enabled

module ObjectSpace
  # MRI's WeakKeyMap: keys compare by eql?/hash, and a key that is never collected (an Integer, Float, Symbol, true,
  # false or nil) is refused on store and missed on lookup. ponytail: entries are held strongly, as WeakMap's are.
  class WeakKeyMap
    #: () -> void
    def initialize
      @h = {} #: Hash[untyped, Array[untyped]]
    end

    #: (untyped) -> untyped
    def [](key) = __immortal?(key) ? nil : @h[key]&.last

    #: (untyped, untyped) -> untyped
    def []=(key, value)
      raise ArgumentError, "WeakKeyMap keys must be garbage collectable" if __immortal?(key)

      @h[key] = [key, value]
      value
    end

    #: (untyped) -> bool
    def key?(key) = !__immortal?(key) && @h.key?(key)

    # The stored key equal to key (the one the map holds, not key itself).
    #: (untyped) -> untyped
    def getkey(key) = __immortal?(key) ? nil : @h[key]&.first

    #: (untyped) ?{ (untyped) -> untyped } -> untyped
    def delete(key)
      pair = __immortal?(key) ? nil : @h.delete(key)
      return pair.last if pair

      block_given? ? yield(key) : nil
    end

    #: () -> self
    def clear
      @h.clear
      self
    end

    #: () -> String
    def inspect = format("#<ObjectSpace::WeakKeyMap:0x%016x size=%d>", object_id, @h.size)

    #: (untyped) -> bool
    def __immortal?(key) = key.nil? || key == true || key == false || key.is_a?(Integer) || key.is_a?(Float) || key.is_a?(Symbol)
  end
end
