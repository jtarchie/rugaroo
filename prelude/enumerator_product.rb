# rbs_inline: enabled

class Enumerator
  # The Cartesian product of its arguments, each walked through a fresh blockless `each_entry` on every pass (so a
  # consuming enumerator is read once, and an endless one stays lazy), as MRI's; elements are untyped Arrays.
  class Product < Object
    include Enumerable #[Array[untyped]]

    # @rbs @enums: Array[untyped]?

    #: (*untyped) -> void
    def initialize(*enums)
      raise FrozenError.new("can't modify frozen Enumerator::Product: #{inspect}", receiver: self) if frozen?
      @enums = enums
    end

    #: () { (Array[untyped]) -> void } -> self
    def each(&)
      __walk(0, [], &)
      self
    end

    #: () -> Enumerator[Array[untyped]]
    def __each_enum = Enumerator.new { |y| __walk(0, []) { |t| y << t } } #: Enumerator[Array[untyped]]

    # @dynamic
    #: (Integer, Array[untyped]) { (Array[untyped]) -> void } -> void
    def __walk(i, acc, &blk)
      enums = __enums
      if i == enums.size
        yield acc
        return
      end
      en = enums.fetch(i).each_entry
      loop { __walk(i + 1, acc + [en.next], &blk) }
    end

    #: () -> Array[untyped]
    def __enums
      e = @enums
      raise ArgumentError, "uninitialized product" unless e

      e
    end

    # The product of the sizes; nil when one has none or answers something other than an Integer or Float::INFINITY.
    # @dynamic
    #: () -> (Integer | Float)?
    def size
      total = 1 #: Integer | Float
      __enums.each do |e|
        return nil unless e.respond_to?(:size)

        n = begin
          e.size
        rescue RangeError # ponytail: an endless Range's size, Infinity in MRI, which Range#size cannot answer as an Integer
          Float::INFINITY
        end
        if n.is_a?(Integer)
          total *= n
        elsif n.is_a?(Float) && n.infinite?
          total = Float::INFINITY
        else
          return nil
        end
      end
      total
    end

    # @dynamic
    #: () -> self
    def rewind
      __enums.each { |e| e.rewind if e.respond_to?(:rewind) }
      self
    end

    #: () -> String
    def inspect
      e = @enums
      e ? "#<Enumerator::Product: #{e.inspect}>" : "#<Enumerator::Product: uninitialized>"
    end

    alias to_s inspect

    #: (Enumerator::Product) -> self
    def initialize_copy(other)
      return self if equal?(other)
      raise FrozenError.new("can't modify frozen Enumerator::Product: #{inspect}", receiver: self) if frozen?
      raise TypeError, "initialize_copy should take same class object" unless other.class == self.class

      @enums = other.__enums.dup
      self
    end
  end

  # ponytail: the block form (yields each tuple, answers nil) is not taken; add a block-taking twin when needed.
  #: (*untyped) -> Enumerator::Product
  def self.product(*enums) = Enumerator::Product.new(*enums)
end
