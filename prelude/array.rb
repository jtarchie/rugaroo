# prelude/array.rb
# rbs_inline: enabled

#
# Array as a Go struct holding its slice and its frozen flag (decision 96), always handled as a pointer.

# Array is mutable and aliased in Ruby, so it is always handled as a pointer.
# @rbs generic E
# @go_type struct { s []E; frozen atomic.Bool }
class Array < Object
  include Enumerable #[E]

  # An Array's elements, or those of what the object's to_ary returns, as an untyped Array; else nil (decision 244).
  # Untyped, not Array[untyped]?: an optional Array type would add arms to every program's unbox switches.
  # @dynamic
  #: (untyped) -> untyped
  def self.try_convert(obj)
    a = __try_array(obj)
    return a unless a.nil?
    return nil unless obj.respond_to?(:to_ary)

    r = obj.to_ary
    return nil if r.nil?

    a = __try_array(r)
    raise TypeError, "can't convert #{obj.class} to Array (#{obj.class}#to_ary gives #{r.class})" if a.nil?

    a
  end

  # An Array (or a subclass's object) itself, else nil.
  #: (untyped) -> untyped
  def self.__try_array(obj) = %x{
    if _, ok := rbUnbox(obj).(Array_Any); ok {
      return obj // itself: a subclass's object, or one the caller changes
    }
    return nil
  }

  # Reached only by an Array subclass's `super(items)` (decision 202): the subclass starts with items' elements.
  #: (?Array[E]?) -> void
  def initialize(items = nil) = %x{
    self.rbCheckFrozen()
    if items != nil {
      self.s = append(self.s[:0:0], (*items).s...)
    } else {
      self.s = self.s[:0:0]
    }
  }

  # Every slot holds the same v, as MRI's (mutating a shared Array element shows in all).
  #: [X] (Integer, X) -> Array[X]
  def self.new(n, v) = %x{
    if n < 0 {
      panic(NewArgumentError(Ref(String("negative array size"))))
    }
    if rbAllocTooBig(int(n), 8) {
      panic(NewArgumentError(Ref(String("array size too big"))))
    }
    out := &Array[X]{s: make([]X, n)}
    for i := range out.s {
      out.s[i] = v
    }
    return out
  }

  # `Array.new(n) { }` grows one element at a time, so the size is checked up front as `Array.new(n, v)` does.
  #: (Integer) -> void
  def self.__check_size(n) = %x{
    if rbAllocTooBig(int(n), 8) {
      panic(NewArgumentError(Ref(String("array size too big"))))
    }
  }

  # Array[a, b, ...]: a new Array of the arguments.
  #: [X] (*X) -> Array[X]
  def self.[](*xs) = xs

  # Without a block, n nils (elftools' LazyArray): X is what the caller holds them as.
  #: [X] (Integer) ?{ (Integer) -> X } -> Array[X]
  def self.__new_1(n)
    raise ArgumentError, "negative array size" if n < 0

    __check_size(n)
    out = [] #: Array[X]
    if block_given?
      n.times { |i| out << yield(i) }
    else
      __zeros(out, n)
    end
    out
  end

  #: [X] (Array[X], Integer) -> void
  def self.__zeros(out, n) = %x{ out.s = make([]X, n) }

  #: () { (E) -> void } -> void
  def each = %x{
    return func(yield func(E) bool) {
      // An index loop re-reading the length, as MRI's: the block may
      // append, delete or clear. (Not `range len`: that reads it once.)
      for i := 0; ; i++ {
        if i >= len(self.s) || !yield(self.s[i]) {
          return
        }
      }
    }
  }

  # MRI reads self at each step but other once, before the first (its take_items), so a store into other is not seen (decision 389).
  #: [U] (Array[U]) { ([E, U?]) -> void } -> void
  def __zip_block(other) = %x{
    return func(yield func(Tuple2[E, *U]) bool) {
      ys := rbZipTake(self.s, other.s)
      for i := 0; i < len(self.s); i++ {
        if !yield(rbZipPair(self.s, ys, i)) {
          return
        }
      }
    }
  }

  # A statement `xs.zip(ys).each { }`: MRI's pairs are built before each runs, so both are copies taken now (decision 389).
  #: [U] (Array[U]) { ([E, U?]) -> void } -> void
  def __zip_each(other) = %x{
    return func(yield func(Tuple2[E, *U]) bool) {
      xs := slices.Clone(self.s)
      ys := rbZipTake(xs, other.s)
      for i := range xs {
        if !yield(rbZipPair(xs, ys, i)) {
          return
        }
      }
    }
  }

  # Copies taken now, as MRI's zip reads both Arrays before the consumer runs; no Array of pairs (decision 389).
  #: [U] (Array[U]) -> Enumerator[[E, U?]]
  def __zip_view_enum(other) = %x{
    xs, ys := slices.Clone(self.s), slices.Clone(other.s)
    return rbEnumOf(func(yield func(Tuple2[E, *U]) bool) {
      for i, x := range xs {
        var u *U
        if i < len(ys) {
          u = &ys[i]
        }
        if !yield(Tuple2[E, *U]{x, u}) {
          return
        }
      }
    }, any(self), "each", nil, nil)
  }

  #: (E) -> Integer?
  def index(v)
    each_with_index { |x, i| return i if x == v }
    nil
  end

  #: () { (E) -> bool } -> Integer?
  def __index_block
    each_with_index { |x, i| return i if yield(x) }
    nil
  end

  # An untyped value is compared as it is, of whatever class (decision 642).
  #: (untyped) -> Integer?
  def __index_dyn(v)
    each_with_index { |x, i| return i if x == v }
    nil
  end

  #: (untyped) -> Integer?
  def __find_index_dyn(v) = __index_dyn(v)

  #: (untyped) -> E?
  def __delete_dyn(v)
    i = __index_dyn(v)
    i && delete(self[i])
  end

  #: (E) -> Integer?
  def find_index(v) = index(v)

  alias __find_index_block __index_block

  #: (E) -> Integer?
  def rindex(v)
    i = size - 1
    while i >= 0
      return i if self[i] == v

      i -= 1
    end
    nil
  end

  #: () { (E) -> bool } -> Integer?
  def __rindex_block
    i = size - 1
    while i >= 0
      i = size - 1 if i >= size # the block may have shrunk the array: MRI clamps
      break if i < 0
      return i if yield(fetch(i))

      i -= 1
    end
    nil
  end

  #: () -> Enumerator[E]
  def __rindex_0 = %x{ return rbEnumOf(Array_ReverseEach(self), any(self), "rindex", nil, nil) }

  #: () -> Enumerator[E]
  def __index_0 = %x{ return rbEnumOf(Array_Each(self), any(self), "index", nil, nil) }

  #: () -> Enumerator[E]
  def __find_index_0 = %x{ return rbEnumOf(Array_Each(self), any(self), "find_index", nil, nil) }

  #: () { (E, Integer) -> void } -> void
  def each_with_index = %x{
    return func(yield func(E, Integer) bool) {
      for i := 0; ; i++ {
        if i >= len(self.s) || !yield(self.s[i], Integer(i)) {
          return
        }
      }
    }
  }

  #: () { (E) -> void } -> void
  def reverse_each = %x{
    return func(yield func(E) bool) {
      for i := len(self.s) - 1; i >= 0; i-- {
        if !yield(self.s[i]) {
          return
        }
        i = min(i, len(self.s)) // the block may have shrunk the array: MRI clamps, it does not index past the end
      }
    }
  }

  #: (Integer) -> E?
  def [](i) = %x{
    if i < 0 {
      i += Integer(len(self.s))
    }
    if i < 0 || int(i) >= len(self.s) {
      return nil
    }
    x := self.s[i] // a copy: the slot's later writes must not show through (decision 397)
    return &x
  }

  #: (Range[Integer]) -> Array[E]?
  def __idx_range(r)
    s = r.__slice(size)
    return nil unless s

    __idx_2(s[0], s[1])
  end

  # `xs[i]` and `xs.slice!(i)` of an i only the run knows the class of, where the answer may be untyped: an element, or
  # an Array of them for a Range (decision 642).
  #: (untyped) -> untyped
  def __index_any(i)
    return self[i] if i.is_a?(Integer)

    __index_range?(i) ? __idx_range(__index_range(i)) : self[__index_int(i)]
  end

  #: (untyped) -> untyped
  def __slice_any!(i)
    __check_frozen
    __index_range?(i) ? __slice_bang_range(__index_range(i)) : slice!(__index_int(i))
  end

  #: (Integer, Integer) -> Array[E]?
  def __idx_2(start, count) = %x{
    n := Integer(len(self.s))
    if start < 0 {
      start += n
    }
    if start < 0 || start > n || count < 0 {
      return nil
    }
    end := min(start+count, n)
    out := &Array[E]{s: make([]E, end-start)}
    copy(out.s, self.s[start:end])
    return Ref(out)
  }

  # The Enumerator of s.each_line whose lines self is.
  #: (String) -> Enumerator[E]
  def __linewise(s) = %x{ return rbEnumOf(Array_Each(self), any(s), "each_line", nil, nil) }

  #: (Integer) -> E?
  def slice(i) = self[i]

  #: (Range[Integer]) -> Array[E]?
  def __slice_range(r) = __idx_range(r)

  #: (Integer, Integer) -> Array[E]?
  def __slice_2(start, count) = __idx_2(start, count)

  # Removes what it answers.
  #: (Integer) -> E?
  def slice!(i)
    __check_frozen
    delete_at(i)
  end

  # kramdown's `@warnings.slice!(0...n)`.
  #: (Range[Integer]) -> Array[E]?
  def __slice_bang_range(r)
    __check_frozen
    s = r.__slice(size)
    return nil unless s

    out = __idx_2(s[0], s[1])
    __cut(s[0], s[1])
    out
  end

  #: (Integer, Integer) -> Array[E]?
  def __slice_bang_2(start, count) # prism 2's serialize.rb pops each node's child list with `stack.slice!(-n, n)`
    __check_frozen
    out = __idx_2(start, count)
    return nil unless out

    __cut(start < 0 ? start + size : start, count)
    out
  end

  #: () -> void
  def __check_frozen = %x{ self.rbCheckFrozen() }

  #: (Integer, Integer) -> void
  def __cut(start, count) = %x{
    self.rbCheckFrozen()
    end := min(int(start+count), len(self.s))
    if start < 0 || int(start) >= end {
      return
    }
    self.s = append(self.s[:start], self.s[end:]...)
  }

  #: (Integer, E) -> E
  def []=(i, v)
    %x{
    if uint64(i) < uint64(len(self.s)) && !self.frozen.Load() { // in bounds: small enough for Go to inline (decision 387)
      self.s[i] = v
      return v
    }
    return rbArrayIdxSet(self, i, v)}
  end

  #: (Integer, ?E?) -> E
  def fetch(i, default = nil)
    v = self[i]
    return v if v
    return default if default

    raise IndexError, "index #{i} outside of array bounds: #{-size}...#{size}"
  end

  # fetch whose default may be nil: that nil is the answer, not an IndexError (decision 665). Not named as a twin of fetch (`__fetch_x`), which one argument never picks.
  #: (Integer, E?) -> E?
  def __nilable_fetch(i, fallback) = i < size && i >= -size ? self[i] : fallback

  # fetch with a block: the block's value for an index outside the array.
  #: (Integer) { (Integer) -> E } -> E
  def __fetch_block(i) = i < size && i >= -size ? fetch(i) : yield(i)

  # fetch where the default is an Integer and the elements are Floats: the answer is either (decision 652).
  #: (Integer, untyped) -> untyped
  def __or_fetch(i, d) = i < size && i >= -size ? fetch(i) : d

  #: (Integer) { (Integer) -> untyped } -> untyped
  def __or_fetch_block(i) = i < size && i >= -size ? fetch(i) : yield(i)

  # Past 256 elements Go's append grows by about 1.25x, so an Array built by pushes would copy about 4x its size; it doubles instead (decision 488).
  #: (E) -> self
  def <<(x) = %x{
    self.rbCheckFrozen()
    if len(self.s) == cap(self.s) && len(self.s) >= 256 {
      self.s = append(self.s, make([]E, len(self.s))...)[:len(self.s)] // not slices.Grow: one instantiation fewer per element type
    }
    self.s = append(self.s, x)
    return self
  }

  #: (*E) -> self
  def push(*xs) = %x{
    self.rbCheckFrozen()
    if len(self.s)+len(rest_) > cap(self.s) && len(self.s) >= 256 {
      self.s = append(self.s[:cap(self.s)], make([]E, max(len(self.s), len(rest_)))...)[:len(self.s)]
    }
    self.s = append(self.s, rest_...)
    return self
  }

  #: (*E) -> self
  def append(*xs) = push(*xs)

  #: () -> E?
  def pop = %x{
    self.rbCheckFrozen()
    if len(self.s) == 0 {
      return nil
    }
    x := self.s[len(self.s)-1]
    self.s = self.s[:len(self.s)-1]
    return &x
  }

  #: () -> E?
  def shift = %x{
    self.rbCheckFrozen()
    if len(self.s) == 0 {
      return nil
    }
    x := self.s[0]
    self.s = self.s[1:]
    return &x
  }

  #: (Integer) -> Array[E]
  def __pop_1(n) = %x{
    self.rbCheckFrozen()
    if n < 0 {
      panic(NewArgumentError(Ref(String("negative array size"))))
    }
    k := len(self.s) - min(int(n), len(self.s))
    out := &Array[E]{s: slices.Clone(self.s[k:])}
    self.s = self.s[:k]
    return out
  }

  #: (Integer) -> Array[E]
  def __shift_1(n) = %x{
    self.rbCheckFrozen()
    if n < 0 {
      panic(NewArgumentError(Ref(String("negative array size"))))
    }
    k := min(int(n), len(self.s))
    out := &Array[E]{s: slices.Clone(self.s[:k])}
    self.s = self.s[k:]
    return out
  }

  #: (*E) -> self
  def unshift(*xs) = %x{
    self.rbCheckFrozen()
    self.s = append(slices.Clone(rest_), self.s...)
    return self
  }

  alias prepend unshift

  #: (Array[E]) -> self
  def concat(other) = %x{
    self.rbCheckFrozen()
    self.s = append(self.s, other.s...)
    return self
  }

  #: () -> self
  def __concat_0 = %x{
    self.rbCheckFrozen()
    return self
  }

  # Every argument is read before the first is appended, so self among them is taken once as it was, as MRI's.
  #: (*Array[E]) -> self
  def __concat_many(*others) = %x{
    self.rbCheckFrozen()
    var add []E
    for _, o := range rest_ {
      add = append(add, o.s...)
    }
    self.s = append(self.s, add...)
    return self
  }

  #: (Array[E]) -> Array[E]
  def +(other) = %x{
    out := &Array[E]{s: make([]E, 0, len(self.s)+len(other.s))}
    out.s = append(append(out.s, self.s...), other.s...)
    return out
  }

  # Set operations match elements by eql?/hash, as MRI's.
  #: (Array[E]) -> Array[E]
  def -(other) = %x{
    drop := rbNewKeySet(other.s)
    out := &Array[E]{}
    for _, x := range self.s {
      if !drop.has(x) {
        out.s = append(out.s, x)
      }
    }
    return out
  }

  #: (Array[E]) -> Array[E]
  def difference(other) = self - other

  # An untyped Array may hold other classes, which equal no E (decision 646).
  #: (untyped) -> Array[E]
  def __minus_dyn(other) = self - __eql_elems(other)

  #: (untyped) -> Array[E]
  def __difference_dyn(other) = self - __eql_elems(other)

  #: (untyped) -> Array[E]
  def __bitand_dyn(other) = self & __eql_elems(other)

  #: (untyped) -> Array[E]
  def __intersection_dyn(other) = self & __eql_elems(other)

  #: (untyped) -> bool
  def __intersect_q_dyn(other) = intersect?(__eql_elems(other))

  #: (untyped) -> Array[E]
  def __eql_elems(other) = %x{
    v := rbUnbox(other)
    a, ok := v.(Array_Any)
    if _, same := v.(*Array[E]); same || !ok {
      return rbAs[*Array[E]](v, "Array")
    }
    return rbEqlElems(a._ToAny().s, slices.Values(self.s))
  }

  # pack with a literal format and no U directive: MRI's BINARY String (decision 365).
  # @binary
  #: (String) -> String
  def __pack_binary(format) = pack(format)

  # Every directive but the C pointers P and p (decision 138).
  #: (String) -> String
  def pack(format) = %x{
    items := make([]any, len(self.s))
    for i, x := range self.s {
      items[i] = x
    }
    return String(rbPack(items, string(format)))
  }

  #: (Array[E]) -> Array[E]
  def &(other) = %x{
    keep := rbNewKeySet(other.s)
    seen := rbNewKeySet[E](nil)
    out := &Array[E]{}
    for _, x := range self.s {
      if keep.has(x) && !seen.has(x) {
        seen.put(x)
        out.s = append(out.s, x)
      }
    }
    return out
  }

  #: (Array[E]) -> Array[E]
  def intersection(other) = self & other

  #: (Array[E]) -> bool
  def intersect?(other) = !(self & other).empty?

  #: (Array[E]) -> Array[E]
  def |(other) = (self + other).uniq

  #: (*Array[E]) -> Array[E]
  def union(*others) = others.reduce(uniq) { |acc, o| acc | o }

  #: (?Integer) -> Array[E]
  def rotate(n = 1)
    return [] if empty?

    k = n % size
    (self[k..] || []) + (self[0, k] || [])
  end

  #: (?Integer) -> self
  def rotate!(n = 1)
    __check_frozen
    replace(rotate(n))
  end

  #: [U] (Array[U]) -> Array[[E, U]]
  def product(other)
    out = [] #: Array[[E, U]]
    each { |x| other.each { |y| out << [x, y] } }
    out
  end

  #: () -> Array[Array[E]]
  def __product_0 = map { |x| [x] }

  #: [U, V] (Array[U], Array[V]) -> Array[[E, U, V]]
  def __product_2(b, c)
    out = [] #: Array[[E, U, V]]
    each { |x| b.each { |y| c.each { |z| out << [x, y, z] } } }
    out
  end

  #: [U, V, W] (Array[U], Array[V], Array[W]) -> Array[[E, U, V, W]]
  def __product_3(b, c, d)
    out = [] #: Array[[E, U, V, W]]
    each { |w| b.each { |x| c.each { |y| d.each { |z| out << [w, x, y, z] } } } }
    out
  end

  # Any number of lists of any classes: untyped rows (decision 389).
  #: (*Array[untyped]) -> Array[Array[untyped]]
  def __product_many(*lists)
    out = [] #: Array[Array[untyped]]
    __untyped_copy.__product_rows(lists) { |row| out << row }
    out
  end

  #: () -> Array[untyped]
  def __untyped_copy = %x{
    out := make([]any, len(self.s))
    for i, x := range self.s {
      out[i] = any(x)
    }
    return &Array[any]{s: out}
  }

  # Each row a fresh Array, the last list's elements turning fastest; the lists are copies.
  #: (Array[Array[E]]) { (Array[E]) -> void } -> void
  def __product_rows(lists) = %x{
    return func(yield func(*Array[E]) bool) {
      all := [][]E{self.s}
      for _, l := range lists.s {
        all = append(all, l.s)
      }
      rbEachProduct(all, yield)
    }
  }

  # Without a block, an Enumerator that builds each Array as it is asked for, its size counted (decision 637).
  #: (Integer) -> Enumerator[Array[E]]
  def combination(k) = %x{
    return rbArrayEnum(self, "combination", &k, func() *Integer { return rbChoose(len(self.s), int(k)) }, func(yield func(*Array[E]) bool) {
      rbEachCombination(slices.Clone(self.s), int(k), yield)
    })
  }

  #: () -> Enumerator[Array[E]]
  def permutation = %x{
    return rbArrayEnum(self, "permutation", nil, func() *Integer { return rbArrange(len(self.s), len(self.s)) }, func(yield func(*Array[E]) bool) {
      rbEachPermutation(slices.Clone(self.s), len(self.s), yield)
    })
  }

  #: (Integer) -> Enumerator[Array[E]]
  def __permutation_1(k) = %x{
    return rbArrayEnum(self, "permutation", &k, func() *Integer { return rbArrange(len(self.s), int(k)) }, func(yield func(*Array[E]) bool) {
      rbEachPermutation(slices.Clone(self.s), int(k), yield)
    })
  }

  #: (Integer) -> Enumerator[Array[E]]
  def repeated_combination(k) = %x{
    return rbArrayEnum(self, "repeated_combination", &k, func() *Integer { return rbRepeatedSize(len(self.s), int(k), true) }, func(yield func(*Array[E]) bool) {
      rbEachRepeated(slices.Clone(self.s), int(k), true, yield)
    })
  }

  #: (Integer) -> Enumerator[Array[E]]
  def repeated_permutation(k) = %x{
    return rbArrayEnum(self, "repeated_permutation", &k, func() *Integer { return rbRepeatedSize(len(self.s), int(k), false) }, func(yield func(*Array[E]) bool) {
      rbEachRepeated(slices.Clone(self.s), int(k), false, yield)
    })
  }

  # combination, permutation, repeated_combination and repeated_permutation with a block (decision 581): each one a
  # fresh Array, streamed from a copy of self as MRI's (so a break stops it and memory is the one being built); self.
  #: (Integer) { (Array[E]) -> void } -> self
  def __combination_block(k) = %x{
    rbEachCombination(slices.Clone(self.s), int(k), func(c *Array[E]) bool { blk(c); return true })
    return self
  }

  #: () { (Array[E]) -> void } -> self
  def __permutation_block = %x{
    rbEachPermutation(slices.Clone(self.s), len(self.s), func(c *Array[E]) bool { blk(c); return true })
    return self
  }

  #: (Integer) { (Array[E]) -> void } -> self
  def __permutation_1_block(k) = %x{
    rbEachPermutation(slices.Clone(self.s), int(k), func(c *Array[E]) bool { blk(c); return true })
    return self
  }

  #: (Integer) { (Array[E]) -> void } -> self
  def __repeated_combination_block(k) = %x{
    rbEachRepeated(slices.Clone(self.s), int(k), true, func(c *Array[E]) bool { blk(c); return true })
    return self
  }

  #: (Integer) { (Array[E]) -> void } -> self
  def __repeated_permutation_block(k) = %x{
    rbEachRepeated(slices.Clone(self.s), int(k), false, func(c *Array[E]) bool { blk(c); return true })
    return self
  }

  # product with a block: MRI copies self and other before the first yield, yields each pair, returns self (decision 570).
  #: [U] (Array[U]) { ([E, U]) -> void } -> self
  def __product_block(other)
    xs = dup
    ys = other.dup
    xs.each { |x| ys.each { |y| yield [x, y] } }
    self
  end

  #: () { (Array[E]) -> void } -> self
  def __product_0_block
    dup.each { |x| yield [x] }
    self
  end

  #: [U, V] (Array[U], Array[V]) { ([E, U, V]) -> void } -> self
  def __product_2_block(b, c)
    xs = dup
    ys = b.dup
    zs = c.dup
    xs.each { |x| ys.each { |y| zs.each { |z| yield [x, y, z] } } }
    self
  end

  #: (*Array[untyped]) { (Array[untyped]) -> void } -> self
  def __product_many_block(*lists)
    __untyped_copy.__product_rows(lists.map(&:dup)) { |row| yield row }
    self
  end

  # Find-minimum (the first element the block is true for) or find-any (one it answers 0 for), as MRI's ary_bsearch.
  #: () { (E) -> untyped } -> E?
  def bsearch = %x{
    i := rbArrayBsearch(len(self.s), func(i int) any { return blk(self.s[i]) })
    if i < 0 {
      return nil
    }
    x := self.s[i] // a copy: the slot's later writes must not show through (decision 397)
    return &x
  }

  #: () -> self
  def sort! = %x{
    self.rbCheckFrozen()
    rbSortStable(self.s, func(a, b E) int { return -int(rbCmp(b, a)) }) // (earlier, later), as MRI's failure names them
    return self
  }

  # sort! { |a, b| ... } (Homebrew's LinkageChecker#sort_by_formula_full_name!).
  #: () { (E, E) -> Integer } -> self
  def __sort_bang_block = %x{
    self.rbCheckFrozen()
    s := slices.Clone(self.s) // a block that raises or breaks leaves self as it was
    rbSortStable(s, func(a, b E) int {
      n := int(blk(a, b))
      self.rbFrozenGuard(NewFrozenError(Ref(String("array frozen during sort"))))
      return n
    })
    self.s = s
    return self
  }

  #: [K] () { (E) -> K } -> self
  def sort_by! = %x{
    self.rbCheckFrozen()
    keys := make([]K, len(self.s))
    idx := make([]int, len(self.s))
    for i, x := range self.s {
      idx[i], keys[i] = i, blk(x)
    }
    cmp := rbCmpFunc[K]()
    rbSortStable(idx, func(a, b int) int { return -int(cmp(keys[b], keys[a])) })
    self.rbFrozenGuard()
    out := &Array[E]{s: make([]E, len(self.s))}
    for i, j := range idx {
      out.s[i] = self.s[j]
    }
    self.s = out.s
    return self
  }

  # Enumerable's, with the result sized up front (decision 342).
  #: [U] () { (E) -> U } -> Array[U]
  def map = %x{
    out := &Array[U]{s: make([]U, 0, len(self.s))}
    for i := 0; ; i++ { // re-reading the length, as each does: the block may change the receiver
      if i >= len(self.s) {
        break
      }
      out.s = append(out.s, blk(self.s[i]))
    }
    return out
  }

  #: () { (E) -> E } -> self
  def map! = %x{
    self.rbCheckFrozen()
    for i := 0; ; i++ { // the length read again: the block may change the receiver
      if i >= len(self.s) {
        break
      }
      y := blk(self.s[i])
      self.rbFrozenGuard()
      rbArrayStore(self, i, y)
    }
    return self
  }

  #: () { (E) -> E } -> self
  def collect!(&block) = map!(&block)

  #: () { (E) -> bool } -> self
  def keep_if = %x{
    self.rbCheckFrozen()
    rbArrayKeep(self, func(x E) bool {
      ok := bool(blk(x))
      self.rbFrozenGuard()
      return ok
    })
    return self
  }

  #: () { (E) -> bool } -> self
  def delete_if = %x{
    self.rbCheckFrozen()
    rbArrayKeep(self, func(x E) bool {
      ok := !bool(blk(x))
      self.rbFrozenGuard()
      return ok
    })
    return self
  }

  # nil when nothing was removed, as MRI's.
  #: () { (E) -> bool } -> Array[E]?
  def select!(&block)
    n = size
    keep_if(&block)
    size == n ? nil : self
  end

  alias filter! select!

  #: () { (E) -> bool } -> Array[E]?
  def reject!(&block)
    n = size
    delete_if(&block)
    size == n ? nil : self
  end

  #: () -> Array[E]?
  def uniq! = %x{
    self.rbCheckFrozen()
    u := Array_Uniq(self)
    if len(u.s) == len(self.s) {
      return nil
    }
    self.s = u.s
    return &self
  }

  #: () -> self
  def reverse! = %x{
    self.rbCheckFrozen()
    slices.Reverse(self.s)
    return self
  }

  #: (Integer, *E) -> self
  def insert(i, *objs) = %x{
    self.rbCheckFrozen()
    if len(rest_) == 0 {
      return self
    }
    n := int(i)
    if n < 0 {
      n += len(self.s) + 1
    }
    if n < 0 {
      panic(NewIndexError(Ref(String(fmt.Sprintf("index %d too small for array; minimum: -%d", int(i), len(self.s)+1)))))
    }
    if n > len(self.s) {
      rbCheckPad(n)
    }
    for len(self.s) < n {
      var zero E
      self.s = append(self.s, zero)
    }
    self.s = slices.Insert(self.s, n, rest_...)
    return self
  }

  #: (E) -> self
  def fill(v) = %x{
    self.rbCheckFrozen()
    for i := range self.s {
      self.s[i] = v
    }
    return self
  }

  # `a[start, len] = v`: v's elements replace the span when v is an Array, else v alone; past the end pads with nil (decision 7's zero)
  #: (Integer, Integer, untyped) -> untyped
  def __idxset_3(start, count, v) = %x{
    self.rbCheckFrozen()
    n := Integer(len(self.s))
    if start < 0 {
      if -start > n {
        panic(NewIndexError(Ref(String(fmt.Sprintf("index %d too small for array; minimum: -%d", start, n)))))
      }
      start += n
    }
    if count < 0 {
      panic(NewIndexError(Ref(String(fmt.Sprintf("negative length (%d)", count)))))
    }
    var items []E
    if a, ok := v.(Array_Any); ok {
      for _, x := range a._ToAny().s {
        items = append(items, rbAs[E](x, "the array's element type"))
      }
    } else {
      items = []E{rbAs[E](v, "the array's element type")}
    }
    if Integer(len(self.s)) < start {
      rbCheckPad(int(start))
    }
    for Integer(len(self.s)) < start {
      var zero E
      self.s = append(self.s, zero)
    }
    end := start + min(count, Integer(len(self.s))-start)
    self.s = slices.Concat(self.s[:start:start], items, self.s[end:])
    return v
  }

  #: (Range[Integer], untyped) -> untyped
  def __idxset_range(r, v)
    span = r.__span(size)
    raise RangeError, "#{r.inspect} out of range" unless span

    __idxset_3(span[0], span[1], v)
  end

  #: (E, Integer | Range[Integer] | nil) -> self
  def __fill_2(v, at) = __fill_by(at, nil) { |_i| v }

  #: (E, Integer?, Integer?) -> self
  def __fill_3(v, start, len) = __fill_by(start, len) { |_i| v }

  #: () { (Integer) -> E } -> self
  def __fill_0(&blk) = __fill_by(nil, nil, &blk)

  #: (Integer | Range[Integer] | nil) { (Integer) -> E } -> self
  def __fill_1_block(at, &blk) = __fill_by(at, nil, &blk)

  #: (Integer?, Integer?) { (Integer) -> E } -> self
  def __fill_2_block(start, len, &blk) = __fill_by(start, len, &blk)

  # Grows to n elements, as a write past the end does: with nil, or decision 7's zero.
  #: (Integer) -> void
  def __pad(n) = %x{
    if int(n) > len(self.s) {
      rbCheckPad(int(n))
      self.s = append(self.s, make([]E, int(n)-len(self.s))...)
    }
  }

  # fill's span, as MRI clamps it: a start counted from the end, nil for 0 (or to the end), a range's ends; past the end grows the array
  #: (Integer | Range[Integer] | nil, Integer?) { (Integer) -> E } -> self
  def __fill_by(at, len)
    n = size
    if at.is_a?(Range)
      span = at.__span(n)
      raise RangeError, "#{at.inspect} out of range" unless span

      start, count = span
    else
      start = at || 0
      start += n if start < 0
      start = 0 if start < 0
      count = len || n - start
    end
    __check_frozen
    __pad(start) if count == 0
    i = start
    while i < start + count
      self[i] = yield(i)
      i += 1
    end
    self
  end

  #: () { (Integer) -> void } -> void
  def each_index = %x{
    return func(yield func(Integer) bool) {
      for i := 0; ; i++ { // not range len: the block may grow the array
        if i >= len(self.s) || !yield(Integer(i)) {
          return
        }
      }
    }
  }

  #: () -> Enumerator[Integer]
  def __each_index_enum = %x{ return rbEnumOf(Array_EachIndex(self), any(self), "each_index", func() *Integer { n := Integer(len(self.s)); return &n }, nil) }

  #: () -> Enumerator[E]
  def __each_enum = %x{ return rbEnumOf(Array_Each(self), any(self), "each", func() *Integer { n := Integer(len(self.s)); return &n }, nil) }

  #: () -> Enumerator::Map[E]
  def __map_enum = Enumerator::Map.new(self)

  #: () -> Enumerator::Select[E]
  def __select_enum = Enumerator::Select.new(self, false, "select")

  #: () -> Enumerator::FilterMap[E]
  def __filter_map_enum = Enumerator::FilterMap.new(self)

  #: () -> Enumerator::Select[E]
  def __filter_enum = Enumerator::Select.new(self, false, "filter")

  #: () -> Enumerator::Select[E]
  def __reject_enum = Enumerator::Select.new(self, true, "reject")

  # `xs.map!.with_index(off) { |x, i| }` and its siblings, rewritten to these (withIndexChain).
  #: (Integer) { (E, Integer) -> E } -> self
  def __indexed_map_bang(off)
    i = off - 1
    map! do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (E, Integer) -> E } -> self
  def __indexed_collect_bang(off)
    i = off - 1
    collect! do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (E, Integer) -> boolish } -> Array[E]?
  def __indexed_select_bang(off)
    i = off - 1
    select! do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (E, Integer) -> boolish } -> Array[E]?
  def __indexed_filter_bang(off)
    i = off - 1
    filter! do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (E, Integer) -> boolish } -> Array[E]?
  def __indexed_reject_bang(off)
    i = off - 1
    reject! do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (E, Integer) -> boolish } -> self
  def __indexed_keep_if(off)
    i = off - 1
    keep_if do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (E, Integer) -> boolish } -> self
  def __indexed_delete_if(off)
    i = off - 1
    delete_if do |x|
      i += 1
      yield(x, i)
    end
  end

  # Blockless forms whose block changes self or shapes the result (decision 12's `__<name>_enum`): an Enumerator that
  # answers size, to_a and inspect (Enumerator::Pending).

  #: () -> Enumerator::Pending[E]
  def __keep_if_enum = Enumerator::Pending.new(self, "keep_if", self, true)

  #: () -> Enumerator::Pending[E]
  def __delete_if_enum = Enumerator::Pending.new(self, "delete_if", self, true)

  #: () -> Enumerator::Pending[E]
  def __select_bang_enum = Enumerator::Pending.new(self, "select!", self, true)

  #: () -> Enumerator::Pending[E]
  def __filter_bang_enum = Enumerator::Pending.new(self, "filter!", self, true)

  #: () -> Enumerator::Pending[E]
  def __reject_bang_enum = Enumerator::Pending.new(self, "reject!", self, true)

  #: () -> Enumerator::Pending[E]
  def __map_bang_enum = Enumerator::Pending.new(self, "map!", self, true)

  #: () -> Enumerator::Pending[E]
  def __collect_bang_enum = Enumerator::Pending.new(self, "collect!", self, true)

  #: () -> Enumerator::Pending[E]
  def __sort_by_bang_enum = Enumerator::Pending.new(self, "sort_by!", self, true)

  #: () -> Enumerator::Pending[E]
  def __flat_map_enum = Enumerator::Pending.new(self, "flat_map", self, true)

  #: () -> Enumerator::Pending[E]
  def __collect_concat_enum = Enumerator::Pending.new(self, "collect_concat", self, true)

  #: () -> Enumerator::Pending[E]
  def __minmax_by_enum = Enumerator::Pending.new(self, "minmax_by", self, true)

  #: () -> Enumerator::Pending[E]
  def __find_enum = Enumerator::Pending.new(self, "find", self, false)

  #: () -> Enumerator::Pending[E]
  def __detect_enum = Enumerator::Pending.new(self, "detect", self, false)

  #: () -> Enumerator::Pending[E]
  def __bsearch_enum = Enumerator::Pending.new(self, "bsearch", self, false)

  # first(1) by a name no program reopens.
  #: () -> Array[E]
  def __head = %x{ return &Array[E]{s: slices.Clone(self.s[:min(1, len(self.s))])} }

  #: () -> Enumerator::Pending[E]
  def __take_while_enum = Enumerator::Pending.new(self, "take_while", __head, false) # to_a's block answers nil, which ends it

  #: () -> Enumerator::Pending[E]
  def __drop_while_enum = Enumerator::Pending.new(self, "drop_while", __head, false)

  # MRI's Array#first(-1) message; Enumerable#first raises it.
  #: () -> String
  def __negative_first = "negative array size"

  #: () -> Integer
  def size = %x{ Integer(len(self.s)) }

  #: () -> Integer
  def length = size

  #: () -> bool
  def empty? = %x{ len(self.s) == 0 }

  #: () -> E?
  def last = self[-1]

  # A lambda's own check of how many arguments it was given; most is -1 with a rest (decision 637).
  #: (Integer, Integer) -> void
  def __check_count(least, most)
    return if size >= least && (most.negative? || size <= most)

    want = most.negative? ? "#{least}+" : least == most ? least.to_s : "#{least}..#{most}"
    raise ArgumentError, "wrong number of arguments (given #{size}, expected #{want})"
  end

  # MRI's split of a proc's arguments (decision 367): how many optionals take a value once the leading and trailing
  # names have theirs, the rest, and trailing name i.
  #: (Integer, Integer, Integer) -> Integer
  def __bopts(pre, opt, post)
    n = size - pre - post
    return 0 if n < 0

    n < opt ? n : opt
  end

  #: (Integer, Integer, Integer) -> Array[E]
  def __brest(pre, opt, post)
    from = pre + __bopts(pre, opt, post)
    n = size - post - from
    n > 0 ? self[from, n] || [] : []
  end

  #: (Integer, Integer, Integer, Integer) -> E?
  def __bpost(i, pre, opt, post)
    from = pre + __bopts(pre, opt, post)
    self[(size - post > from ? size - post : from) + i]
  end

  # Trailing name i with no splat before it (`|a, b = 0, c|`): the value after the optionals'.
  #: (Integer, Integer, Integer, Integer) -> E?
  def __bnext(i, pre, opt, post) = self[pre + __bopts(pre, opt, post) + i]

  #: (Integer) -> Array[E]
  def __last_1(n)
    raise ArgumentError, "negative array size" if n < 0

    self[[size - n, 0].max.to_i, n] || []
  end

  #: () -> Array[E]
  def reverse = %x{
    out := &Array[E]{s: make([]E, 0, len(self.s))}
    for i := len(self.s) - 1; i >= 0; i-- {
      out.s = append(out.s, self.s[i])
    }
    return out
  }

  #: () -> Array[E]
  def to_a = self

  # An array pattern's view of the Array: itself, as MRI's (decision 143).
  #: () -> Array[E]
  def deconstruct = self

  #: () -> Array[E]
  def dup = %x{
    out := &Array[E]{}
    out.s = append(out.s, self.s...)
    return out
  }

  # What Kernel#clone copies with.
  #: () -> untyped
  def _dup = dup

  # uniq with a block: the first element for each block value, by eql?/hash.
  #: [K] () { (E) -> K } -> Array[E]
  def __uniq_block
    seen = {} #: Hash[K, bool]
    out = [] #: Array[E]
    each do |x|
      k = yield(x)
      next if seen.key?(k)

      seen[k] = true
      out << x
    end
    out
  end

  # By eql?/hash, as Hash keys.
  #: () -> Array[E]
  def uniq = %x{
    seen := map[E]bool{}
    idx := rbKeyIndex[E]{plain: rbPlainKey[E]()}
    out := &Array[E]{}
    for _, x := range self.s {
      k, h, byValue := idx.find(x)
      if !seen[k] {
        seen[k] = true
        if byValue {
          idx.add(k, h)
        }
        out.s = append(out.s, x)
      }
    }
    return out
  }

  #: () -> Array[E]
  def compact = %x{
    out := &Array[E]{}
    for _, x := range self.s {
      if rbUnbox(any(x)) != nil {
        out.s = append(out.s, x)
      }
    }
    return out
  }

  # MRI's compact!: the nils removed in place; nil when there were none (prime's EratosthenesSieve).
  #: () -> Array[E]?
  def compact! = %x{
    self.rbCheckFrozen()
    out := self.s[:0]
    for _, x := range self.s {
      if rbUnbox(any(x)) != nil {
        out = append(out, x)
      }
    }
    if len(out) == len(self.s) {
      return nil
    }
    clear(self.s[len(out):]) // the tail no longer holds elements: let them be collected
    self.s = out
    return &self
  }

  #: () -> self
  def clear = %x{
    self.rbCheckFrozen()
    self.s = self.s[:0]
    return self
  }

  #: (E) { (E) -> E? } -> E?
  def __delete_block(v) = include?(v) ? delete(v) : yield(v)

  #: (E) -> E?
  def delete(v) = %x{
    if !slices.ContainsFunc(self.s, func(x E) bool { return bool(rbEq(x, v)) }) {
      return nil // MRI: no FrozenError when nothing is removed
    }
    self.rbCheckFrozen()
    var found *E
    out := self.s[:0]
    for _, x := range self.s {
      if rbEq(x, v) {
        x := x
        found = &x
        continue
      }
      out = append(out, x)
    }
    self.s = out
    return found
  }

  #: (Integer) -> E?
  def delete_at(i) = %x{
    if i < 0 {
      i += Integer(len(self.s))
    }
    if i < 0 || int(i) >= len(self.s) {
      return nil // MRI: no FrozenError when nothing is removed
    }
    self.rbCheckFrozen()
    x := self.s[i]
    self.s = append(self.s[:i], self.s[i+1:]...)
    return &x
  }

  # `xs * n` repeats; `xs * ","` is join (decision 12's twin by argument class).
  #: (Integer) -> Array[E]
  def *(n) = %x{
    if n < 0 {
      panic(NewArgumentError(Ref(String("negative argument"))))
    }
    if len(self.s) > 0 && rbAllocTooBig(int(n), len(self.s)*8) {
      panic(NewArgumentError(Ref(String("argument too big"))))
    }
    out := &Array[E]{s: make([]E, 0, len(self.s)*int(n))}
    for i := 0; i < int(n) && len(self.s) > 0; i++ {
      out.s = append(out.s, self.s...)
    }
    return out
  }

  #: (String) -> String
  def __mul_string(sep) = join(sep)

  # The default is $, (nil unless the program set it, decision 414).
  #: (?String) -> String
  def join(sep = $, || "") = %x{
    parts := make([]string, len(self.s))
    for i, x := range self.s {
      if s, ok := any(x).(String); ok { // MRI takes a String as is, without to_s; rbToS(x) would box it
        parts[i] = string(s)
        continue
      }
      parts[i] = rbJoinPart(any(x), string(sep), self, nil)
    }
    if len(parts) == 1 { // Join would return the element itself
      return rbStrClone(String(parts[0]))
    }
    return String(strings.Join(parts, string(sep)))
  }

  #: () -> String
  def inspect = _inspect_rec(nil)

  # inspect inside another container's: seen (an rbSeen) is passed down,
  # never shared between threads.
  #: (untyped) -> String
  def _inspect_rec(seen) = %x{
    s := rbSeenOf(seen)
    if !s.enter(self, nil) {
      return "[...]"
    }
    defer s.leave(self, nil)
    parts := make([]string, len(self.s))
    for i, x := range self.s {
      parts[i] = string(rbInspectIn(x, s))
    }
    return String("[" + strings.Join(parts, ", ") + "]")
  }

  #: () -> String
  def to_s = inspect

  #: (untyped) -> bool
  def ==(other) = _eq_rec(other, nil)

  # == with the pairs already being compared (seen, an rbSeen), made only
  # once a nested container is reached: a flat Array allocates nothing.
  #: (untyped, untyped) -> bool
  def _eq_rec(other, seen) = %x{
    o, ok := other.(*Array[E])
    if !ok {
      // Another instantiation ([1] == [1.0], typed vs untyped): compare
      // the untyped views, whose == takes the branch below.
      if a, ok := other.(Array_Any); ok {
        return self._ToAny().Op_eq(a._ToAny())
      }
      return false
    }
    if len(o.s) != len(self.s) {
      return false
    }
    if a, ok := any(self.s).([]Integer); ok && rbIntEqGo { // Integer#== is Go's: no boxing per element (decision 387)
      return Boolean(slices.Equal(a, any(o.s).([]Integer)))
    }
    s, _ := seen.(*rbSeen)
    if s != nil {
      if !s.enter(self, o) {
        return true // a pair already being compared: equal, as MRI's recursive ==
      }
      defer s.leave(self, o)
    }
    for i, x := range self.s {
      if r, ok := any(x).(rbEqRec); ok {
        if s == nil {
          s = rbSeenOf(nil)
          s.enter(self, o)
        }
        if !r._EqRec(o.s[i], s) {
          return false
        }
      } else if !rbEq(x, o.s[i]) {
        return false
      }
    }
    return true
  }

  #: (untyped) -> bool
  def eql?(other) = _eql_rec(other, nil)

  #: (untyped, untyped) -> bool
  def _eql_rec(other, seen) = %x{
    o, ok := other.(*Array[E])
    if !ok {
      if a, ok := other.(Array_Any); ok {
        return self._ToAny().EqlQ(a._ToAny())
      }
      return false
    }
    if len(o.s) != len(self.s) {
      return false
    }
    s, _ := seen.(*rbSeen)
    if s != nil {
      if !s.enter(self, o) {
        return true
      }
      defer s.leave(self, o)
    }
    for i, x := range self.s {
      if r, ok := any(x).(rbEqlRec); ok {
        if s == nil {
          s = rbSeenOf(nil)
          s.enter(self, o)
        }
        if !r._EqlRec(o.s[i], s) {
          return false
        }
      } else if !rbKeyEql(x, o.s[i]) {
        return false
      }
    }
    return true
  }

  #: () -> Integer
  def hash = _hash_rec(nil)

  #: (untyped) -> Integer
  def _hash_rec(seen) = %x{
    s, _ := seen.(*rbSeen)
    if s != nil {
      if !s.enter(self, nil) {
        return 0 // inside itself: a constant, so the hash is finite and stable
      }
      defer s.leave(self, nil)
    }
    h := uint64(len(self.s))
    for _, x := range self.s {
      if r, ok := any(x).(rbHashRec); ok {
        if s == nil {
          s = rbSeenOf(nil)
          s.enter(self, nil)
        }
        h = h*31 + uint64(r._HashRec(s)) //nolint:gosec // a hash, not arithmetic
        continue
      }
      h = h*31 + rbKeyHash(x)
    }
    return Integer(h)
  }

  #: (Array[E]) -> Integer
  def <=>(other) = %x{
    n := min(len(self.s), len(other.s))
    for i := range n {
      if c := rbCmp(self.s[i], other.s[i]); c != 0 {
        return c
      }
    }
    return Integer(cmp.Compare(len(self.s), len(other.s)))
  }

  # nil where two elements do not compare, as MRI answers; gem code's `<=>` (decision 444).
  #: (untyped) -> Integer?
  def __cmp_try(other) = %x{ return rbArrayCmpTry(self._ToAny(), other) }

  # The untyped view (rbView, prelude/go/view.go): a few one-line accessors per element type, so a dynamic call of a
  # whole-array method runs one body compiled once instead of one per element type (decision 236).
  #: () -> Integer
  def _len = %x{ return Integer(len(self.s)) }

  #: (Integer) -> untyped
  def _at(i) = %x{ return self.s[i] }

  #: (Integer, untyped) -> void
  def _set(i, v) = %x{ self.s[i] = rbAs[E](v, "element") }

  #: () -> untyped
  def _make = %x{ return &Array[E]{} }

  # A new Array of elements i...j, copied as E: through _at and _set each element was boxed and unboxed (decision 528).
  #: (Integer, Integer) -> untyped
  def _sub(i, j) = %x{ return &Array[E]{s: append([]E(nil), self.s[i:j]...)} }

  #: (untyped) -> void
  def _append(v) = %x{ self.s = append(self.s, rbAs[E](v, "element")) }

  # n elements: the first n, or padded with E's zero value as []= pads (decision 7).
  #: (Integer) -> void
  def _resize(n) = %x{
    if int(n) <= len(self.s) {
      self.s = self.s[:n]
      return
    }
    self.s = append(self.s, make([]E, int(n)-len(self.s))...)
  }

  # Drops the first n elements without copying, as shift does (decision 304).
  #: (Integer) -> void
  def _drop(n) = %x{ self.s = self.s[n:] }

  #: () -> Array[untyped]
  def _to_any = %x{
    if same, ok := any(self).(*Array[any]); ok {
      return same // already untyped: share it, so writes are seen
    }
    out := &Array[any]{s: make([]any, 0, len(self.s))}
    for _, x := range self.s {
      out.s = append(out.s, rbElem(x))
    }
    return out
  }

  # flatten on elements that are not Arrays: a copy, or, for untyped
  # elements, MRI's dynamic splice. Typed nesting goes to the @self forms
  # below (decision 92).
  #: (?Integer) -> Array[E]
  def flatten(depth = -1) = %x{
    if a, ok := any(self).(*Array[any]); ok {
      out := &Array[any]{}
      rbFlattenInto(out, a.s, int(depth))
      return any(out).(*Array[E])
    }
    return &Array[E]{s: slices.Clone(self.s)}
  }

  # `xs.map! { ... }.flatten!` on typed elements, in one step (kramdown's update_tree, decision 482): each element is
  # what the block answers, an Array's elements spliced in, so the Array never holds the Arrays in between; self when
  # one was spliced, else nil, as flatten! answers.
  #: () { (E) -> untyped } -> Array[E]?
  def __map_flatten! = %x{
    self.rbCheckFrozen()
    flat := &Array[any]{}
    spliced := false
    for _, x := range self.s {
      v := blk(x)
      if _, isArr := v.(Array_Any); isArr {
        spliced = true
      }
      rbFlattenInto(flat, []any{v}, -1)
    }
    out := make([]E, len(flat.s))
    for i, y := range flat.s {
      out[i] = rbAs[E](y, "Array element")
    }
    self.s = out
    if !spliced {
      return nil
    }
    p := self
    return &p
  }

  # flatten in place: self when anything was spliced, else nil. Elements typed as Arrays cannot become what is in them:
  # the compiler gives such a receiver untyped elements (flattenRecv), and where it could not only empty ones go.
  #: (?Integer) -> Array[E]?
  def flatten!(depth = -1) = %x{
    self.rbCheckFrozen()
    if depth == 0 {
      return nil
    }
    a, ok := any(self).(*Array[any])
    if !ok {
      return rbFlattenTyped(self)
    }
    if !slices.ContainsFunc(a.s, rbFlattens) {
      return nil
    }
    out := &Array[any]{}
    rbFlattenInto(out, a.s, int(depth))
    a.s = out.s
    p := self
    return &p
  }

  # compact on optional elements drops the nils from the type too.
  # @self Array[U?]
  # @rbs [U] () -> Array[U]
  def __compact_opt = %x{
    out := &Array[U]{}
    for _, x := range self.s {
      if x != nil {
        out.s = append(out.s, *x)
      }
    }
    return out
  }

  # Pairs are Arrays to Ruby: [[:a, 1]].flatten splices them.
  # @self Array[[A, B]]
  # @rbs [A, B] (?Integer) -> Array[untyped]
  def __flatten_pairs(depth = -1) = %x{
    xs := make([]any, len(self.s))
    for i, t := range self.s {
      xs[i] = t
    }
    out := &Array[any]{}
    rbFlattenInto(out, xs, int(depth))
    return out
  }

  # Arrays the forms here do not take (the compiler's flattensMixed): `xs.zip(ys, zs).flatten`.
  #: (?Integer) -> Array[untyped]
  def __flatten_mixed(depth = -1) = %x{
    out := &Array[any]{}
    rbFlattenInto(out, self._ToAny().s, int(depth))
    return out
  }

  # @self Array[Array[Array[U]]]
  # @rbs [U] () -> Array[U]
  def __flatten_nested3 = %x{
    rows := make([]*Array[U], 0, len(self.s))
    for _, r := range self.s {
      rows = append(rows, r.s...)
    }
    return rbFlattenRows(rows, -1)
  }

  # @self Array[Array[U]]
  # @rbs [U] (?Integer) -> Array[U]
  def __flatten_nested(depth = -1) = %x{
    if depth == 0 { // the result would be Array[Array[U]], not this signature's Array[U]
      panic(NewNotImplementedError(Ref(String("rugaroo: flatten(0) of nested Arrays; use dup"))))
    }
    return rbFlattenRows(self.s, int(depth))
  }

  # Rows that may be nil (`map { |l| l.split(":")[0, 2] }`): nil stays an element, as MRI's (decision 603).
  # @self Array[Array[U]?]
  # @rbs [U] (?Integer) -> Array[untyped]
  def __flatten_opt(depth = -1) = %x{
    out := &Array[any]{}
    rbFlattenInto(out, self._ToAny().s, int(depth))
    return out
  }

  # @self Array[[K, V]]
  # @rbs [K, V] () -> Hash[K, V]
  def to_h
    out = {} #: Hash[K, V]
    each { |pair| out[pair[0]] = pair[1] }
    out
  end

  # Pairs as two-element Arrays: the length is checked as MRI does.
  # @self Array[Array[U]]
  # @rbs [U] () -> Hash[U, U]
  def __to_h_arrays
    out = {} #: Hash[U, U]
    each_with_index do |r, i|
      raise ArgumentError, "wrong array length at #{i} (expected 2, was #{r.size})" unless r.size == 2

      out[r.fetch(0)] = r.fetch(1)
    end
    out
  end

  # Untyped elements (a list built from mixed pieces): each must be a pair when it runs, as MRI checks (decision 444).
  # @dynamic
  # @self Array[U]
  # @rbs [U] () -> Hash[untyped, untyped]
  def __to_h_untyped
    out = {} #: Hash[untyped, untyped]
    each_with_index do |r, i|
      pair = Array.try_convert(r)
      raise TypeError, "wrong element type #{r.class} at #{i} (expected array)" if pair.nil?
      raise ArgumentError, "wrong array length at #{i} (expected 2, was #{pair.size})" unless pair.size == 2

      out[pair[0]] = pair[1]
    end
    out
  end

  # @rbs [K, V] () { (E) -> [K, V] } -> Hash[K, V]
  def __to_h_block
    out = {} #: Hash[K, V]
    each do |x|
      pair = yield(x)
      out[pair[0]] = pair[1]
    end
    out
  end

  # Rows of different lengths raise IndexError, as in MRI.
  # @self Array[Array[U]]
  # @rbs [U] () -> Array[Array[U]]
  def transpose = %x{
    out := &Array[*Array[U]]{}
    if len(self.s) == 0 {
      return out
    }
    n := len(self.s[0].s)
    for _, r := range self.s {
      if len(r.s) != n {
        panic(NewIndexError(Ref(String(fmt.Sprintf("element size differs (%d should be %d)", len(r.s), n)))))
      }
    }
    for j := range n {
      col := &Array[U]{s: make([]U, len(self.s))}
      for i, r := range self.s {
        col.s[i] = r.s[j]
      }
      out.s = append(out.s, col)
    }
    return out
  }

  # @self Array[X]
  # @rbs [X] () -> Array[Array[untyped]]
  def __transpose_any = %x{
    xs := make([]any, len(self.s))
    for i, x := range self.s {
      xs[i] = x
    }
    return rbTransposeAny(xs)
  }

  # The flag is on the object; every mutator above checks it first (decision 96).
  #: () -> self
  def freeze = %x{
    self.frozen.Store(true)
    return self
  }

  #: () -> bool
  def frozen? = %x{ Boolean(self.frozen.Load()) }

  #: (Integer) -> E?
  def at(i) = self[i]

  #: (Integer, *untyped) -> untyped
  def dig(i, *rest) = %x{ return rbDig(self, append([]any{i}, rest_...)) }

  # The first element that is an Array (or tuple) whose first item == key.
  #: (untyped) -> E?
  def assoc(key) = %x{ return rbAssoc(self, key, 0) }

  # The first element that is an Array (or tuple) whose second item == value.
  #: (untyped) -> E?
  def rassoc(value) = %x{ return rbAssoc(self, value, 1) }

  #: (*Integer) -> Array[E]
  def fetch_values(*idx) = idx.map { |i| fetch(i) }

  #: () { (E) -> untyped } -> Integer?
  def bsearch_index = %x{
    i := rbArrayBsearch(len(self.s), func(i int) any { return blk(self.s[i]) })
    if i < 0 {
      return rbOpt[Integer]{}
    }
    return rbSome(Integer(i))
  }

  #: () { (E) -> bool } -> E?
  def rfind = %x{
    for i := len(self.s) - 1; i >= 0; i-- {
      if bool(blk(self.s[i])) {
        x := self.s[i] // a copy (decision 397)
        return &x
      }
    }
    return nil
  }

  #: (Array[E]) -> self
  def replace(other) = %x{
    self.rbCheckFrozen()
    self.s = append([]E{}, other.s...)
    return self
  }
end
