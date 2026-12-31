# rbs_inline: enabled

# Loaded when a file names Enumerator::Chain, calls chain or adds to an Enumerator (chainMention, decision 637).
class Enumerator
  # `e + xs` and `xs.chain(ys)`: one sequence after another.
  # @rbs generic E
  # @go_type struct { parts []rbChainPart[E] }
  class Chain < Object
    include Enumerable #[E]

    #: () { (E) -> void } -> void
    def each = %x{ return func(yield func(E) bool) { rbChainSeq(self.parts)(yield) } }

    #: () -> self
    def rewind = self

    # The sum of the sizes, nil when one is not known.
    #: () -> Integer?
    def size = %x{ return rbOptFromPtr(self.rbSize()) }

    #: (Enumerator[E]) -> Chain[E]
    def +(other) = %x{ return rbChainOf(self.Each(), any(self), other.seq, any(other)) }

    #: (Array[E]) -> Chain[E]
    def __plus_array(other) = %x{ return rbChainOf(self.Each(), any(self), Array_Each(other), any(other)) }

    #: (Range[E]) -> Chain[E]
    def __plus_range(other) = %x{ return rbChainOf(self.Each(), any(self), other.Each(), any(other)) }

    #: () -> String
    def inspect = %x{
      shown := make([]string, len(self.parts))
      for i, p := range self.parts {
        shown[i] = string(rbInspect(p.shown))
      }
      return String("#<Enumerator::Chain: [" + strings.Join(shown, ", ") + "]>")
    }

    #: () -> Chain[untyped]
    def _to_any = %x{
      parts := make([]rbChainPart[any], len(self.parts))
      for i, p := range self.parts {
        parts[i] = rbChainPart[any]{rbSeqAny(p.seq), p.size, p.shown}
      }
      return &Enumerator_Chain[any]{parts: parts}
    }
  end

  #: (Enumerator[E]) -> Enumerator::Chain[E]
  def +(other) = %x{ return rbChainOf(self.seq, any(self), other.seq, any(other)) }

  #: (Array[E]) -> Enumerator::Chain[E]
  def __plus_array(other) = %x{ return rbChainOf(self.seq, any(self), Array_Each(other), any(other)) }

  #: (Range[E]) -> Enumerator::Chain[E]
  def __plus_range(other) = %x{ return rbChainOf(self.seq, any(self), other.Each(), any(other)) }
end

module Enumerable
  # chain: self's elements, then each other's, read as they are asked for. Several arguments are Arrays; one may also be
  # a Range or an Enumerator.
  #: (*Array[E]) -> Enumerator::Chain[E]
  def chain(*others) = %x{
    parts := []rbChainPart[E]{{self.Each(), rbCountSize(any(self)), any(self)}}
    for _, o := range rest_ {
      parts = append(parts, rbChainPart[E]{Array_Each(o), rbCountSize(o), o})
    }
    return &Enumerator_Chain[E]{parts: parts}
  }

  #: (Range[E]) -> Enumerator::Chain[E]
  def __chain_range(other) = %x{ return rbChainOf(self.Each(), any(self), other.Each(), any(other)) }

  #: (Enumerator[E]) -> Enumerator::Chain[E]
  def __chain_enumerator(other) = %x{ return rbChainOf(self.Each(), any(self), other.seq, any(other)) }
end
