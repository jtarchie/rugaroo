# rbs_inline: enabled

# Core in Ruby 4; insertion-ordered like the Hash it wraps, and keyed by eql?/hash the same way.
# @rbs generic E
# @go_type struct { h *Hash[E, Boolean] }
class Set < Object
  include Enumerable #[E]

  #: [X] (untyped) -> Set[X]
  def self.new(xs = nil) = %x{
    s := NewSet[X]()
    if xs == nil {
      return s
    }
    elems, ok := rbEnumElems(any(xs))
    if !ok {
      panic(NewTypeError(Ref(String("no implicit conversion into Set"))))
    }
    for _, e := range elems.s {
      Set_Add(s, rbAs[X](e, "element"))
    }
    return s
  }

  #: [X] (Array[X]) -> Set[X]
  def self.__new_array(xs) = %x{
    s := NewSet[X]()
    for _, x := range xs.s {
      Set_Add(s, x)
    }
    return s
  }

  #: [X] (Range[X]) -> Set[X]
  def self.__new_range(xs) = %x{
    s := NewSet[X]()
    for x := range xs.Each() {
      Set_Add(s, x)
    }
    return s
  }

  #: [X] (Set[X]) -> Set[X]
  def self.__new_set(xs) = %x{
    s := NewSet[X]()
    for x := range xs.Each() {
      Set_Add(s, x)
    }
    return s
  }

  #: [K, V] (Hash[K, V]) -> Set[[K, V]]
  def self.__new_hash(xs) = %x{
    s := NewSet[Tuple2[K, V]]()
    for t := range xs.Each() {
      Set_Add(s, t)
    }
    return s
  }

  # ponytail: block param is untyped (dynamic dispatch, see decision 32) instead of the source's real element type; add per-class block overloads (__new_array_block etc.) if this shows up hot.
  #: [X] (untyped) { (untyped) -> X } -> Set[X]
  def self.__new_block(xs) = %x{
    s := NewSet[X]()
    elems, ok := rbEnumElems(any(xs))
    if !ok {
      panic(NewTypeError(Ref(String("no implicit conversion into Set"))))
    }
    for _, e := range elems.s {
      Set_Add(s, blk(e))
    }
    return s
  }

  #: [X] (*X) -> Set[X]
  def self.[](*xs) = Set.new(xs)

  #: () { (E) -> void } -> void
  def each = %x{
    return func(yield func(E) bool) {
      for k := range Hash_EachKey(self.h) {
        if !yield(k) {
          return
        }
      }
    }
  }

  #: (E) -> self
  def add(x) = %x{
    self.rbFrozenGuard()
    Hash_Op_idxSet(self.h, x, true)
    return self
  }

  #: (E) -> self
  def <<(x) = add(x)

  #: () -> self
  def compare_by_identity = %x{
    if self.h.idx.ident {
      return self
    }
    self.rbFrozenGuard()
    Set___Settled(self, "compare_by_identity during iteration")
    Hash_CompareByIdentity(self.h)
    return self
  }

  #: () -> bool
  def compare_by_identity? = %x{ Hash_CompareByIdentityQ(self.h) }

  #: (E) -> Set[E]?
  def add?(x)
    __frozen_guard
    return nil if include?(x)

    add(x)
  end

  #: (E) -> self
  def delete(x) = %x{
    self.rbFrozenGuard()
    Hash_Delete(self.h, x)
    return self
  }

  #: (E) -> Set[E]?
  def delete?(x)
    __frozen_guard
    return nil unless include?(x)

    delete(x)
  end

  #: (E) -> bool
  def include?(x) = %x{ Hash_KeyQ(self.h, x) }

  #: (E) -> bool
  def member?(x) = include?(x)

  #: (E) -> bool
  def ===(x) = include?(x)

  #: (untyped) -> bool
  def __include_q_dyn(x) = %x{ Hash___KeyQDyn(self.h, x) }

  #: (untyped) -> Set[E]
  def __delete_dyn(x) = %x{
    self.rbFrozenGuard()
    Hash___DeleteDyn(self.h, x)
    return self
  }

  #: (untyped) -> Set[E]?
  def __delete_q_dyn(x)
    return nil unless __include_q_dyn(x)

    __delete_dyn(x)
  end

  #: (untyped) -> bool
  def __member_q_dyn(x) = __include_q_dyn(x)

  #: (untyped) -> bool
  def __eqq_dyn(x) = __include_q_dyn(x)

  #: () -> Integer
  def size = %x{ Hash_Size(self.h) }

  #: () -> Integer
  def length = size

  #: () -> Integer
  def count = size

  #: () -> bool
  def empty? = %x{ Hash_EmptyQ(self.h) }

  #: () -> self
  def clear = %x{
    self.rbFrozenGuard()
    Hash_Clear(self.h)
    return self
  }

  #: () -> Array[E]
  def to_a = %x{ Hash_Keys(self.h) }

  #: () -> Set[E]
  def dup = Set.new(to_a)

  # What Kernel#clone copies with.
  #: () -> untyped
  def _dup = dup

  # MRI refuses a change of the whole Set while something iterates it.
  #: (String) -> void
  def __settled(msg) = %x{
    if self.h.iter > 0 {
      panic(NewRuntimeError(Ref(msg)))
    }
  }

  #: () -> Set[E]
  def to_set = self

  #: () { (E) -> E } -> self
  def map!
    __frozen_guard
    out = [] #: Array[E]
    each { |x| out << yield(x) }
    __settled("cannot replace set during iteration")
    clear
    out.each { |x| add(x) }
    self
  end

  #: () { (E) -> E } -> self
  def collect!(&block) = map!(&block)

  #: () { (E) -> bool } -> Set[E]?
  def select!
    __frozen_guard
    n = size
    each { |x| delete(x) unless yield(x) }
    size == n ? nil : self
  end

  #: () { (E) -> bool } -> Set[E]?
  def filter!(&block) = select!(&block)

  #: () { (E) -> bool } -> Set[E]?
  def reject!
    __frozen_guard
    n = size
    each { |x| delete(x) if yield(x) }
    size == n ? nil : self
  end

  #: () { (E) -> bool } -> self
  def delete_if
    __frozen_guard
    each { |x| delete(x) if yield(x) }
    self
  end

  #: () { (E) -> bool } -> self
  def keep_if
    __frozen_guard
    each { |x| delete(x) unless yield(x) }
    self
  end

  #: (Set[E]) -> self
  def subtract(xs)
    __frozen_guard
    xs.each { |x| delete(x) }
    self
  end

  #: (Array[E]) -> self
  def __subtract_array(xs)
    __frozen_guard
    xs.each { |x| delete(x) }
    self
  end

  #: (Set[E]) -> self
  def replace(xs)
    __frozen_guard
    __settled("cannot replace set during iteration")
    items = xs.to_a
    clear
    items.each { |x| add(x) }
    self
  end

  #: (Array[E]) -> self
  def __replace_array(xs)
    __frozen_guard
    __settled("cannot replace set during iteration")
    clear
    xs.each { |x| add(x) }
    self
  end

  #: (?String) -> String
  def join(sep = "") = to_a.join(sep)

  # A Set of plain elements is already flat; a Set of Sets goes to the @self form (decision 92).
  #: () -> Set[E]
  def flatten = Set.new(to_a)

  # A Set of plain elements has nothing to flatten; one that holds a Set does, whatever else it holds.
  #: () -> Set[E]?
  def flatten!
    return nil unless any? { |x| x.is_a?(Set) }

    __frozen_guard
    flat = __flat
    clear
    __merge_any(flat)
  end

  #: () -> Array[untyped]
  def __flat
    out = [] #: Array[untyped]
    each do |x|
      if x.is_a?(Set)
        out.concat(x.__flat)
      else
        out << x
      end
    end
    out
  end

  # Finds each element again under the hash it has now.
  #: () -> self
  def reset
    __frozen_guard
    __settled("reset during iteration")
    __rehash
    self
  end

  #: () -> void
  def __rehash = %x{ Hash_Rehash(self.h) }

  # @self Set[Set[U]]
  # @rbs [U] () -> Set[U]
  def __flatten_nested
    out = Set.new #: Set[U]
    each { |inner| inner.each { |x| out << x } }
    out
  end

  #: [U] () { (E) -> U } -> Hash[U, Set[E]]
  def classify
    h = {} #: Hash[U, Set[E]]
    each { |x| (h[yield(x)] ||= Set.new) << x }
    h
  end

  #: [U] () { (E) -> U } -> Set[Set[E]]
  def divide(&block) = Set.new(classify(&block).values)

  # A block of two parameters: elements it answers for in both orders are in one group, as is what they link (MRI's
  # set_divide_arity2).
  #: () { (E, E) -> untyped } -> Set[Set[E]]
  def __divide_pairs
    xs = to_a
    group = Array.new(xs.size) { |i| i }
    xs.each_with_index do |a, i|
      ((i + 1)...xs.size).each do |j|
        b = xs.fetch(j)
        next unless yield(a, b) && yield(b, a)

        from = group.fetch(j)
        to = group.fetch(i)
        group.map! { |g| g == from ? to : g }
      end
    end
    out = {} #: Hash[Integer, Set[E]]
    xs.each_with_index { |x, i| (out[group.fetch(i)] ||= Set.new) << x }
    Set.new(out.values)
  end

  # one Set stays typed (decision 12: a union naming E blocks dynamic dispatch, growsTypeParams; liquid merges into an untyped Set, decision 331); other counts and classes are twins by count/class, and only __merge_any reaches rbEnumElems (it pulls Range#to_a), so programs that never merge many stay small
  #: (Set[E]) -> self
  def merge(xs)
    __frozen_guard
    __settled("cannot add to set during iteration")
    xs.each { |x| add(x) }
    self
  end

  #: (Array[E]) -> self
  def __merge_array(xs)
    __frozen_guard
    __settled("cannot add to set during iteration")
    xs.each { |x| add(x) }
    self
  end

  #: (Range[E]) -> self
  def __merge_range(xs)
    __frozen_guard
    __settled("cannot add to set during iteration")
    xs.each { |x| add(x) }
    self
  end

  #: () -> self
  def __merge_0
    __frozen_guard
    self
  end

  #: (untyped) -> self
  def __merge_any(en) = %x{
    self.rbFrozenGuard()
    Set___Settled(self, "cannot add to set during iteration")
    elems, ok := rbEnumElems(any(en))
    if !ok {
      panic(NewArgumentError(Ref(String("value must be enumerable"))))
    }
    for _, e := range elems.s {
      Set_Add(self, rbAs[E](e, "element"))
    }
    return self
  }

  #: (untyped) -> self
  def __merge_dyn(en) = __merge_any(en)

  # Storing another class into a typed Set stays an error (decision 642).
  #: (untyped) -> Set[E]
  def __bitor_dyn(o) = dup.__merge_any(o)

  #: (untyped) -> Set[E]
  def __union_dyn(o) = dup.__merge_any(o)

  #: (untyped) -> Set[E]
  def __plus_dyn(o) = dup.__merge_any(o)

  #: (untyped, untyped) -> self
  def __merge_2(a, b) = __merge_any(a).__merge_any(b)

  #: (untyped, untyped, untyped) -> self
  def __merge_3(a, b, c) = __merge_any(a).__merge_any(b).__merge_any(c)

  #: (untyped, untyped, untyped, untyped) -> self
  def __merge_4(a, b, c, d) = __merge_any(a).__merge_any(b).__merge_any(c).__merge_any(d)

  #: (Set[E] | Array[E]) -> Set[E]
  def |(o) = o.is_a?(Array) ? dup.__merge_array(o) : dup.merge(o)

  #: (Set[E] | Array[E]) -> Set[E]
  def union(o) = self | o

  #: (Set[E] | Array[E]) -> Set[E]
  def +(o) = self | o

  # MRI walks the argument unless it is a bigger Set: the smaller side's order wins.
  #: (Set[E] | Array[E]) -> Set[E]
  def &(o)
    out = Set.new #: Set[E]
    if o.is_a?(Array)
      o.each { |x| out << x if include?(x) }
    elsif o.size > size
      each { |x| out << x if o.include?(x) }
    else
      o.each { |x| out << x if include?(x) }
    end
    out
  end

  #: (Set[E] | Array[E]) -> Set[E]
  def intersection(o) = self & o

  #: (Set[E] | Array[E]) -> Set[E]
  def -(o)
    drop = o.is_a?(Array) ? Set.new(o) : o # an Array's include? asks ==, and a Set eql? and hash
    Set.new(to_a.reject { |x| drop.include?(x) })
  end

  #: (Set[E] | Array[E]) -> Set[E]
  def difference(o) = self - o

  # Self-only elements in self's order, then the argument's own.
  #: (Set[E] | Array[E]) -> Set[E]
  def ^(o) = (self | o) - (self & o)

  # A subclass's, which MRI's set/subclass_compatible starts from the argument.
  #: (Set[E] | Array[E]) -> Set[E]
  def __xor_sub(o)
    out = Set.new #: Set[E]
    given = o.is_a?(Array) ? Set.new(o) : o
    given.each { |x| out << x unless include?(x) }
    each { |x| out << x unless given.include?(x) }
    out
  end

  # The same for an untyped argument, which may hold other classes, equal to no E, or be another Enumerable (decision 646).
  #: (untyped) -> Set[E]
  def __minus_dyn(o) = self - __eql_elems(o)

  #: (untyped) -> Set[E]
  def __difference_dyn(o) = self - __eql_elems(o)

  #: (untyped) -> Set[E]
  def __bitand_dyn(o)
    out = Set.new #: Set[E]
    given = Set.new(__eql_elems(o))
    walk = __narrower?(o) ? to_a : given.to_a
    walk.each { |x| out << x if include?(x) && given.include?(x) }
    out
  end

  # o is a Set with more elements than self.
  #: (untyped) -> bool
  def __narrower?(o) = %x{
    s, ok := rbUnbox(o).(Set_Any)
    return Boolean(ok && Set_Size(s._ToAny()) > Set_Size(self))
  }

  #: (untyped) -> Set[E]
  def __intersection_dyn(o) = __bitand_dyn(o)

  #: (untyped) -> bool
  def __disjoint_q_dyn(o) = __eql_elems(o).none? { |x| include?(x) }

  #: (untyped) -> bool
  def __intersect_q_dyn(o) = !__disjoint_q_dyn(o)

  #: (untyped) -> self
  def __subtract_dyn(o)
    __frozen_guard
    __eql_elems(o).each { |x| delete(x) }
    self
  end

  #: (untyped) -> Array[E]
  def __eql_elems(o) = %x{
    xs, _, _ := rbSetElems(self, o)
    return xs
  }

  # How the untyped Set o stands to self: bit 1 self is in it, 2 it is in self, 4 the sizes differ.
  #: (untyped) -> Integer
  def __subset_of(o) = %x{
    if _, ok := rbUnbox(o).(Set_Any); !ok {
      panic(NewArgumentError(Ref(String("value must be a set"))))
    }
    xs, n, _ := rbSetElems(self, o)
    both := Integer(0)
    for _, x := range xs.s {
      if Set_IncludeQ(self, x) {
        both++
      }
    }
    r := Integer(0)
    if both == Set_Size(self) {
      r |= 1
    }
    if both == n {
      r |= 2
    }
    if n != Set_Size(self) {
      r |= 4
    }
    return r
  }

  #: (untyped) -> bool
  def __subset_q_dyn(o) = __subset_of(o) & 1 != 0

  #: (untyped) -> bool
  def __le_dyn(o) = __subset_of(o) & 1 != 0

  #: (untyped) -> bool
  def __superset_q_dyn(o) = __subset_of(o) & 2 != 0

  #: (untyped) -> bool
  def __ge_dyn(o) = __subset_of(o) & 2 != 0

  #: (untyped) -> bool
  def __proper_subset_q_dyn(o) = __subset_of(o) & 5 == 5

  #: (untyped) -> bool
  def __lt_dyn(o) = __subset_of(o) & 5 == 5

  #: (untyped) -> bool
  def __proper_superset_q_dyn(o) = __subset_of(o) & 6 == 6

  #: (untyped) -> bool
  def __gt_dyn(o) = __subset_of(o) & 6 == 6

  #: (Set[E]) -> bool
  def subset?(o) = size <= o.size && all? { |x| o.include?(x) }

  #: (Set[E]) -> bool
  def <=(o) = subset?(o)

  #: (Set[E]) -> bool
  def superset?(o) = o.subset?(self)

  #: (Set[E]) -> bool
  def >=(o) = superset?(o)

  #: (Set[E]) -> bool
  def proper_subset?(o) = size < o.size && subset?(o)

  #: (Set[E]) -> bool
  def <(o) = proper_subset?(o)

  #: (untyped) -> Integer?
  def <=>(other) = %x{
    a, ok := other.(Set_Any)
    if !ok {
      return rbOpt[Integer]{}
    }
    s, o := self._ToAny(), a._ToAny()
    ns, no := Set_Size(s), Set_Size(o)
    switch {
    case ns == no && bool(Set_SubsetQ(s, o)):
      return rbSome[Integer](0)
    case ns < no && bool(Set_SubsetQ(s, o)):
      return rbSome[Integer](-1)
    case ns > no && bool(Set_SubsetQ(o, s)):
      return rbSome[Integer](1)
    }
    return rbOpt[Integer]{}
  }

  #: (Set[E]) -> bool
  def proper_superset?(o) = o.proper_subset?(self)

  #: (Set[E]) -> bool
  def >(o) = proper_superset?(o)

  #: (Set[E] | Array[E]) -> bool
  def disjoint?(o) = o.is_a?(Array) ? o.none? { |x| include?(x) } : none? { |x| o.include?(x) } # an Array's include? asks ==

  #: (Set[E] | Array[E]) -> bool
  def intersect?(o) = !disjoint?(o)

  #: (untyped) -> bool
  def ==(other) = %x{
    o, ok := other.(*Set[E])
    if !ok {
      if a, isSet := other.(Set_Any); isSet {
        return self._ToAny().Op_eq(a._ToAny())
      }
      return false
    }
    return Boolean(Set_Size(o) == Set_Size(self) && bool(Set_SubsetQ(self, o)))
  }

  #: (untyped) -> bool
  def eql?(other) = self == other

  #: () -> Integer
  def hash = %x{
    var h Integer
    for k := range Hash_EachKey(self.h) {
      h += rbHash(k) // order-independent, as == is
    }
    return h
  }

  # A subclass's inspect names it.
  #: (String) -> String
  def __inspect_as(name) = "#<#{name}: {#{to_a.map(&:inspect).join(", ")}}>"

  #: () -> String
  def inspect = "Set[#{to_a.map(&:inspect).join(", ")}]"

  #: () -> String
  def to_s = inspect

  #: () -> Set[untyped]
  def _to_any = %x{
    if same, ok := any(self).(*Set[any]); ok {
      return same
    }
    out := NewSet[any]()
    for k := range Hash_EachKey(self.h) {
      Set_Add(out, rbAnyKey(k))
    }
    return out
  }
end
