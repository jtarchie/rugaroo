# rbs_inline: enabled

# compare_by_identity, loaded when a file calls it (decision 444). Ruby tells two equal Strings apart by object. A Go
# String is a value and cannot, so a key whose object rugaroo does not hold is refused, never matched by its content:
# rbKeyIndex#find asks rbIdentKey, by a line the compiler adds to it (readsIdentity).
class Hash < Object
  #: () -> self
  def compare_by_identity = %x{
    if self.idx.ident { // nothing to change: a frozen Hash may ask, as in MRI
      return self
    }
    self.rbCheckFrozen()
    if self.iter > 0 {
      panic(NewRuntimeError(Ref[String]("compare_by_identity during iteration")))
    }
    rbIdentKeyType[K]()
    for i := range self.ents {
      if !rbGone(self.gone, i) {
        rbIdentKey(self.ents[i].k)
      }
    }
    self.idx = rbKeyIndex[K]{ident: true}
    return self
  }

  # An empty Hash that compares keys as this one does.
  #: () -> Hash[K, V]
  def __like = %x{
    out := NewHash[K, V]()
    if self.idx.ident {
      out.idx = self.idx
    }
    return out
  }

  #: () -> Hash[K, V]
  def dup
    out = __like
    each { |k, v| out[k] = v }
    out.__copy_default(self)
    out
  end

  #: () -> Hash[K, V]
  def __dup_copy = dup

  #: () { (K, V) -> bool } -> Hash[K, V]
  def select
    out = __like
    __each_kept { |k, v| out[k] = v if yield(k, v) }
    out
  end

  alias filter select

  #: () { (K, V) -> bool } -> Hash[K, V]
  def reject
    out = __like
    __each_kept { |k, v| out[k] = v unless yield(k, v) }
    out
  end

  #: () -> Hash[K, V]
  def compact
    out = __like
    each { |k, v| out[k] = v unless v.nil? }
    out.__copy_default(self)
    out
  end

  #: (*K) -> Hash[K, V]
  def slice(*ks)
    out = __like
    ks.each { |k| out[k] = fetch(k) if key?(k) }
    out
  end

  #: (*K) -> Hash[K, V]
  def except(*ks)
    out = __like
    each { |k, v| out[k] = v }
    ks.each { |k| out.delete(k) }
    out
  end

  #: [U] () { (V) -> U } -> Hash[K, U]
  def transform_values
    out = {} #: Hash[K, U]
    out.compare_by_identity if compare_by_identity?
    __each_kept { |k, v| out[k] = yield(v) }
    out
  end
end

class Set < Object
  #: () -> Set[E]
  def dup
    out = Set.new #: Set[E]
    out.compare_by_identity if compare_by_identity?
    each { |x| out << x }
    out
  end

  #: (Set[E] | Array[E]) -> Set[E]
  def -(o)
    out = dup
    o.each { |x| out.delete(x) }
    out
  end

  #: [U] () { (E) -> U } -> Hash[U, Set[E]]
  def classify
    h = {} #: Hash[U, Set[E]]
    each do |x|
      s = (h[yield(x)] ||= Set.new)
      s.compare_by_identity if compare_by_identity?
      s << x
    end
    h
  end

  # The smaller side's order wins, as in set.rb.
  #: (Set[E] | Array[E]) -> Set[E]
  def &(o)
    out = Set.new #: Set[E]
    out.compare_by_identity if compare_by_identity?
    if o.is_a?(Set) && o.size > size
      each { |x| out << x if o.include?(x) }
    else
      o.each { |x| out << x if include?(x) }
    end
    out
  end
end
