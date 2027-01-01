# prelude/enumerable.rb
# rbs_inline: enabled

#
# Enumerable, written once against `each`.

# @rbs generic E
module Enumerable
  #: () { (E) -> void } -> void
  def each = raise(NotImplementedError)

  # Each element read as a [key, value] pair (decision 194); untyped, as the pairs' types are each element's.
  #: () -> Hash[untyped, untyped]
  def to_h
    out = {} #: Hash[untyped, untyped]
    each do |pair|
      kv = __pair(pair)
      out[kv.fetch(0)] = kv.fetch(1)
    end
    out
  end

  # An element as a two-element Array (a tuple, an Array, or MRI's TypeError).
  #: (untyped) -> Array[untyped]
  def __pair(x) = %x{
    a := rbAs[*Array[any]](x, "Array")
    if len(a.s) != 2 {
      panic(NewArgumentError(Ref(String(fmt.Sprintf("element has wrong array length (expected 2, was %d)", len(a.s))))))
    }
    return a
  }

  #: [U] () { (E) -> U } -> Array[U]
  def map
    out = [] #: Array[U]
    each { |x| out << yield(x) }
    out
  end

  alias collect map

  # The elements where pattern === x: a Regexp, a class, a Range, a value.
  # @dynamic
  #: (untyped) -> Array[E]
  def grep(pattern)
    out = [] #: Array[E]
    each { |x| out << x if pattern === x }
    out
  end

  # @dynamic
  #: (untyped) -> Array[E]
  def grep_v(pattern)
    out = [] #: Array[E]
    each { |x| out << x unless pattern === x }
    out
  end

  # grep with a block maps each match (decision 12's block-overload).
  # @dynamic
  #: [U] (untyped) { (E) -> U } -> Array[U]
  def __grep_block(pattern)
    out = [] #: Array[U]
    each { |x| out << yield(x) if pattern === x }
    out
  end

  # @dynamic
  #: [U] (untyped) { (E) -> U } -> Array[U]
  def __grep_v_block(pattern)
    out = [] #: Array[U]
    each { |x| out << yield(x) unless pattern === x }
    out
  end

  #: () { (E) -> bool } -> Array[E]
  def select
    out = [] #: Array[E]
    each { |x| out << x if yield(x) }
    out
  end

  #: () { (E) -> bool } -> Array[E]
  def reject
    out = [] #: Array[E]
    each { |x| out << x unless yield(x) }
    out
  end

  #: () { (E) -> bool } -> E?
  def find
    each { |x| return x if yield(x) }
    nil
  end

  alias detect find

  #: () { (E) -> bool } -> bool
  def any?
    each { |x| return true if yield(x) }
    false
  end

  #: () { (E) -> bool } -> bool
  def all?
    each { |x| return false unless yield(x) }
    true
  end

  #: () { (E) -> bool } -> bool
  def none?
    each { |x| return false if yield(x) }
    true
  end

  # Without a block the element itself is the test; with an argument, `pattern === element` (decision 219).
  #: () -> bool
  def __any_q_0 = %x{
    for x := range self.Each() {
      if rbTruthy(rbUnbox(any(x))) {
        return true
      }
    }
    return false
  }

  # @dynamic
  #: (untyped) -> bool
  def __any_q_1(pattern)
    each { |x| return true if pattern === x }
    false
  end

  #: () -> bool
  def __all_q_0 = %x{
    for x := range self.Each() {
      if !rbTruthy(rbUnbox(any(x))) {
        return false
      }
    }
    return true
  }

  # @dynamic
  #: (untyped) -> bool
  def __all_q_1(pattern)
    each { |x| return false unless pattern === x }
    true
  end

  #: () -> bool
  def __none_q_0 = !__any_q_0

  # @dynamic
  #: (untyped) -> bool
  def __none_q_1(pattern)
    each { |x| return false if pattern === x }
    true
  end

  #: () -> bool
  def __one_q_0 = %x{
    n := 0
    for x := range self.Each() {
      if rbTruthy(rbUnbox(any(x))) {
        n++
      }
    }
    return n == 1
  }

  # @dynamic
  #: (untyped) -> bool
  def __one_q_1(pattern)
    n = 0
    each { |x| n += 1 if pattern === x }
    n == 1
  end

  #: () -> Integer
  def count
    n = 0
    each { |_x| n += 1 }
    n
  end

  #: [A] (A) { (A, E) -> A } -> A
  def reduce(init)
    acc = init
    each { |x| acc = yield(acc, x) }
    acc
  end

  alias inject reduce

  #: () { (E) -> void } -> void
  def each_entry = each { |x| yield x }

  # The elements last to first (liquid's InputIterator#reverse: `reverse_each.to_a`, decision 331).
  #: () { (E) -> void } -> void
  def reverse_each
    to_a.reverse.each { |x| yield x }
  end

  # The elements are read when it runs, as MRI's.
  #: () -> Enumerator[E]
  def __reverse_each_enum = %x{ return rbEnumOf(rbReverseSeq(self.Each()), any(self), "reverse_each", rbCountSize(any(self)), nil) }

  #: () { (E, Integer) -> void } -> void
  def each_with_index = %x{
    return func(yield func(E, Integer) bool) {
      i := Integer(0)
      for x := range self.Each() {
        if !yield(x, i) {
          return
        }
        i++
      }
    }
  }

  #: (untyped) -> bool
  def include?(v)
    each { |x| return true if x == v }
    false
  end

  alias member? include?

  #: () -> Array[E]
  def uniq = to_a.uniq

  #: () -> Array[E]
  def entries = to_a

  #: () -> Enumerator::Lazy[E]
  def lazy = %x{ return rbLazy(self.Each(), any(self), "") }

  #: () -> Array[E]
  def to_a
    out = [] #: Array[E]
    each { |x| out << x }
    out
  end

  # A free func, never a forwarder on Array[E], so Go sees no Array → Set → Hash → Array instantiation cycle (decision 139).
  #: () -> Set[E]
  def to_set = Set.new(to_a)

  #: [U] () { (E) -> U } -> Set[U]
  def __to_set_block
    out = [] #: Array[U]
    each { |x| out << yield(x) }
    Set.new(out)
  end

  #: () -> Hash[E, Integer]
  def tally
    out = {} #: Hash[E, Integer]
    each { |x| out[x] = (out[x] || 0) + 1 }
    out
  end

  # tally(hash): the counts go into hash, past its default; frozen raises even when there is nothing to count.
  # Its types are the argument's own, not E and Integer: `h = {}` or an untyped E would count into a converted copy (decision 629).
  #: [K, V] (Hash[K, V]) -> Hash[K, V]
  def __tally_1(out)
    out.__check_frozen
    each { |x| out.__tally_add(x) }
    out
  end

  #: (Integer) -> Array[E]
  def first(n)
    raise ArgumentError, __negative_first if n < 0

    out = [] #: Array[E]
    return out if n == 0

    each do |x|
      out << x
      break if out.size >= n # before the next element: a generator stops where MRI's does
    end
    out
  end

  # MRI's sum: Integers and Rationals exactly, Floats with Kahan-Babuska compensation.
  # An Integer or Float element type sums unboxed (any(x).(Integer) does not
  # allocate once instantiated); anything else goes through rbSummer's tower.
  #: () -> E
  def sum = %x{
    var z E
    switch any(z).(type) {
    case Integer:
      var t Integer
      for x := range self.Each() {
        t = t.Op_plus(any(x).(Integer))
      }
      return any(t).(E)
    case Float:
      s := rbSummer{floating: true}
      for x := range self.Each() {
        s.addFloat(float64(any(x).(Float)))
      }
      return any(Float(s.f + s.c)).(E)
    case Bignum:
      var t Bignum
      for x := range self.Each() {
        t = rbBigAdd(t, any(x).(Bignum))
      }
      return any(t).(E)
    }
    s := rbSummer{}
    for x := range self.Each() {
      s.add(any(x))
    }
    return rbAs[E](s.result(), "numeric")
  }

  #: [N] () { (E) -> N } -> N
  def __sum_block = %x{
    var z N
    switch any(z).(type) {
    case Integer:
      var t Integer
      for x := range self.Each() {
        t = t.Op_plus(any(blk(x)).(Integer))
      }
      return any(t).(N)
    case Float:
      s := rbSummer{floating: true}
      for x := range self.Each() {
        s.addFloat(float64(any(blk(x)).(Float)))
      }
      return any(Float(s.f + s.c)).(N)
    }
    s := rbSummer{}
    for x := range self.Each() {
      s.add(any(blk(x)))
    }
    return rbAs[N](s.result(), "numeric")
  }

  # sum(init) (#145): init starts the sum, so the result is init's class or a wider one; an Integer init sums to the
  # element type, a Float init to Float (classOverload picks these by init's class), anything else to init's type.
  #: (Integer) -> E
  def __sum_integer(start) = %x{
    var z E
    if _, ok := any(z).(Integer); ok {
      t := start
      for x := range self.Each() {
        t = t.Op_plus(any(x).(Integer))
      }
      return any(t).(E)
    }
    s := rbSummer{}
    s.add(start)
    for x := range self.Each() {
      s.add(any(x))
    }
    return rbAs[E](s.result(), "numeric")
  }

  #: (Float) -> Float
  def __sum_float(start) = %x{
    s := rbSummer{floating: true, f: float64(start)}
    for x := range self.Each() {
      s.add(any(x))
    }
    return Float(s.f + s.c)
  }

  #: [N] (N) -> N
  def __sum_1(start) = %x{
    if rbUnbox(any(start)) == nil { // nil has no `+`, so only an empty list has a sum
      for range self.Each() {
        panic(rbNoMethod("+", nil, false))
      }
      return start
    }
    s := rbSummer{}
    s.add(any(start))
    for x := range self.Each() {
      s.add(any(x))
    }
    return rbAs[N](s.result(), "numeric")
  }

  #: [M] (Integer) { (E) -> M } -> M
  def __sum_integer_block(start) = %x{
    var z M
    if _, ok := any(z).(Integer); ok {
      t := start
      for x := range self.Each() {
        t = t.Op_plus(any(blk(x)).(Integer))
      }
      return any(t).(M)
    }
    s := rbSummer{}
    s.add(start)
    for x := range self.Each() {
      s.add(any(blk(x)))
    }
    return rbAs[M](s.result(), "numeric")
  }

  #: [M] (Float) { (E) -> M } -> Float
  def __sum_float_block(start) = %x{
    s := rbSummer{floating: true, f: float64(start)}
    for x := range self.Each() {
      s.add(any(blk(x)))
    }
    return Float(s.f + s.c)
  }

  #: [N] (N) { (E) -> N } -> N
  def __sum_1_block(start) = %x{
    if rbUnbox(any(start)) == nil {
      for x := range self.Each() {
        blk(x)
        panic(rbNoMethod("+", nil, false))
      }
      return start
    }
    s := rbSummer{}
    s.add(any(start))
    for x := range self.Each() {
      s.add(any(blk(x)))
    }
    return rbAs[N](s.result(), "numeric")
  }

  # @rbs [K, V] () { (E) -> [K, V] } -> Hash[K, V]
  def __to_h_block
    out = {} #: Hash[K, V]
    each do |x|
      pair = yield(x)
      out[pair[0]] = pair[1]
    end
    out
  end

  # uniq with a block: the first element for each block value, by eql?/hash (#145).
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

  #: () -> Array[E]
  def compact = to_a.compact

  # find(ifnone): ifnone's value when no element matches (#145); it answers an element, as find's own type.
  #: (^() -> E) { (E) -> boolish } -> E?
  def __find_1(ifnone)
    each { |x| return x if yield(x) }
    ifnone.call
  end
  alias __detect_1 __find_1

  # find(*splat) whose elements are untyped: the lambda may answer any class, as MRI's (decision 566).
  # @dynamic
  #: (untyped) { (E) -> boolish } -> untyped
  def __find_dyn(ifnone)
    each { |x| return x if yield(x) }
    ifnone.call
  end

  # Blockless: an Enumerator over the elements, as MRI's (#155); a chained `.with_index { }` is withIndexChain's.
  #: () -> Enumerator[E]
  def __each_entry_enum = %x{ return rbEnumOf(self.Each(), any(self), "each_entry", rbCountSize(any(self)), nil) }

  #: () -> Enumerator[E]
  def __sort_by_enum = %x{ return rbEnumOf(self.Each(), any(self), "sort_by", rbCountSize(any(self)), nil) }

  #: () -> Enumerator[E]
  def __min_by_enum = %x{ return rbEnumOf(self.Each(), any(self), "min_by", rbCountSize(any(self)), nil) }

  #: () -> Enumerator[E]
  def __max_by_enum = %x{ return rbEnumOf(self.Each(), any(self), "max_by", rbCountSize(any(self)), nil) }

  #: () -> Enumerator[E]
  def __group_by_enum = %x{ return rbEnumOf(self.Each(), any(self), "group_by", rbCountSize(any(self)), nil) }

  #: () -> Enumerator[E]
  def __partition_enum = %x{ return rbEnumOf(self.Each(), any(self), "partition", rbCountSize(any(self)), nil) }

  # `xs.sort_by.with_index(off) { |x, i| }` and its siblings, rewritten to these (withIndexChain, #145): the block
  # runs once per element in order, as MRI's enumerator feeds it, with the element's index.
  #: [K] (Integer) { (E, Integer) -> K } -> Array[E]
  def __indexed_sort_by(off)
    i = off - 1
    sort_by do |x|
      i += 1
      yield(x, i)
    end
  end

  #: [K] (Integer) { (E, Integer) -> K } -> E?
  def __indexed_min_by(off)
    i = off - 1
    min_by do |x|
      i += 1
      yield(x, i)
    end
  end

  #: [K] (Integer) { (E, Integer) -> K } -> E?
  def __indexed_max_by(off)
    i = off - 1
    max_by do |x|
      i += 1
      yield(x, i)
    end
  end

  #: [K] (Integer) { (E, Integer) -> K } -> Hash[K, Array[E]]
  def __indexed_group_by(off)
    i = off - 1
    group_by do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (E, Integer) -> boolish } -> E?
  def __indexed_find(off)
    i = off - 1
    find do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (E, Integer) -> boolish } -> E?
  def __indexed_detect(off)
    i = off - 1
    detect do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (E, Integer) -> boolish } -> Array[E]
  def __indexed_take_while(off)
    i = off - 1
    out = [] #: Array[E]
    each do |x| # not take_while: Lazy's own answers a Lazy
      i += 1
      break unless yield(x, i)

      out << x
    end
    out
  end

  #: (Integer) { (E, Integer) -> boolish } -> Array[E]
  def __indexed_drop_while(off)
    i = off - 1
    out = [] #: Array[E]
    dropping = true
    each do |x|
      i += 1
      dropping = false if dropping && !yield(x, i)
      out << x unless dropping
    end
    out
  end

  #: (Integer) { (E, Integer) -> boolish } -> [Array[E], Array[E]]
  def __indexed_partition(off)
    i = off - 1
    partition do |x|
      i += 1
      yield(x, i)
    end
  end

  #: () -> Enumerator::Map[E]
  def __map_enum = Enumerator::Map.__of(to_a, inspect)

  #: () -> Enumerator::Select[E]
  def __select_enum = Enumerator::Select.__of(to_a, false, "select", inspect)

  #: () -> Enumerator::Select[E]
  def __filter_enum = Enumerator::Select.__of(to_a, false, "filter", inspect)

  #: () -> Enumerator::Select[E]
  def __reject_enum = Enumerator::Select.__of(to_a, true, "reject", inspect)

  # Blockless forms that answer size, to_a and inspect only (Enumerator::Pending), as Array's own.
  #: () -> Enumerator::Pending[E]
  def __collect_enum = __pending("collect", true)

  #: () -> Enumerator::Pending[E]
  def __flat_map_enum = __pending("flat_map", true)

  #: () -> Enumerator::Pending[E]
  def __collect_concat_enum = __pending("collect_concat", true)

  #: (String, bool) -> Enumerator::Pending[E]
  def __pending(name, sized) = %x{
    size := rbCountSize(any(self))
    return &Enumerator_Pending[E]{recv: any(self), name: string(name), items: func() *Array[E] { return self.ToA() }, sized: bool(sized) && size != nil && size() != nil}
  }

  # zip with a block: each pair yielded, nil returned (#145); other is read once, before the first.
  #: [U] (Array[U]) { ([E, U?]) -> void } -> void
  def __zip_block(other)
    i = 0
    each do |x|
      yield [x, other[i]]
      i += 1
    end
  end

  # chain: self's elements, then each other's. A program that calls chain by name loads the lazy Enumerator::Chain
  # instead (prelude/enumerator_chain.rb, decision 637); this one serves a call by a computed name.
  #: (*Array[E]) -> Enumerator[E]
  def chain(*others) = (to_a + others.flatten(1)).each

  #: () -> E?
  def __first_0
    each { |x| return x }
    nil
  end

  #: (Integer) -> Array[E]
  def take(n)
    raise ArgumentError, "attempt to take negative size" if n < 0

    first(n)
  end

  # first's message varies by class (Array overrides it), take's does not.
  #: () -> String
  def __negative_first = "attempt to take negative size"

  # Keys are computed once, then sorted by <=>. Stable, unlike MRI.
  #: [K] () { (E) -> K } -> Array[E]
  def sort_by = %x{
    type kv struct {
      k K
      v E
    }
    tmp := []kv{}
    if a, ok := any(self).(*Array[E]); ok { // its size is known: one allocation
      tmp = make([]kv, 0, len(a.s))
    }
    for x := range self.Each() {
      tmp = append(tmp, kv{blk(x), x})
    }
    cmp := rbCmpFunc[K]()
    rbSortStable(tmp, func(a, b kv) int { return -int(cmp(b.k, a.k)) })
    out := &Array[E]{s: make([]E, 0, len(tmp))}
    for _, p := range tmp {
      out.s = append(out.s, p.v)
    }
    return out
  }

  #: () -> Array[E]
  def sort = %x{
    out := &Array[E]{}
    if a, ok := any(self).(*Array[E]); ok { // its size is known: one allocation
      out.s = make([]E, 0, len(a.s))
    }
    for x := range self.Each() {
      out.s = append(out.s, x)
    }
    rbSortStable(out.s, func(a, b E) int { return -int(rbCmp(b, a)) }) // (earlier, later), as MRI's failure names them
    return out
  }

  #: () -> E?
  def min = %x{
    var best *E
    for x := range self.Each() {
      if best == nil || rbCmp(*best, x) > 0 { // (best, candidate), as MRI's failure names them
        x := x
        best = &x
      }
    }
    return best
  }

  #: () -> E?
  def max = %x{
    var best *E
    for x := range self.Each() {
      if best == nil || rbCmp(*best, x) < 0 {
        x := x
        best = &x
      }
    }
    return best
  }

  #: [K] () { (E) -> K } -> Hash[K, Array[E]]
  def group_by
    out = {} #: Hash[K, Array[E]]
    each do |x|
      k = yield(x)
      bucket = out[k]
      if bucket
        bucket << x
      else
        out[k] = [x]
      end
    end
    out
  end

  #: [K] () { (E) -> K } -> E?
  def min_by = %x{
    var best *E
    var bestK K
    cmp := rbCmpFunc[K]()
    for x := range self.Each() {
      k := blk(x)
      if best == nil || cmp(bestK, k) > 0 {
        x := x
        best, bestK = &x, k
      }
    }
    return best
  }

  #: [K] () { (E) -> K } -> E?
  def max_by = %x{
    var best *E
    var bestK K
    cmp := rbCmpFunc[K]()
    for x := range self.Each() {
      k := blk(x)
      if best == nil || cmp(bestK, k) < 0 {
        x := x
        best, bestK = &x, k
      }
    }
    return best
  }

  #: [U] () { (E) -> Array[U] } -> Array[U]
  def flat_map
    out = [] #: Array[U]
    each { |x| yield(x).each { |y| out << y } }
    out
  end

  # A block that answers an Array or one value, known when it runs (gem code, decision 444).
  # @dynamic
  #: () { (E) -> untyped } -> Array[untyped]
  def __flat_map_untyped
    out = [] #: Array[untyped]
    each do |x|
      v = yield(x)
      a = Array.try_convert(v)
      if a.nil?
        out << v
      else
        out.concat(a)
      end
    end
    out
  end

  #: () { (E) -> bool } -> Integer
  def __count_block
    n = 0
    each { |x| n += 1 if yield(x) }
    n
  end

  #: (E) -> Integer
  def __count_1(v)
    n = 0
    each { |x| n += 1 if x == v }
    n
  end

  # No initial value: the first element starts the fold; nil when empty.
  #: () { (E, E) -> E } -> E?
  def __inject_0 = %x{
    var acc *E
    for x := range self.Each() {
      if acc == nil {
        x := x
        acc = &x
        continue
      }
      v := blk(*acc, x)
      acc = &v
    }
    return acc
  }

  alias __reduce_0 __inject_0

  # inject over pairs whose block answers something else than a pair (pairFold): __fold_same asks what the block
  # answers for typed pairs, and is never called.
  #: [A] () { (E, E) -> A } -> A
  def __fold_same = raise

  #: () { (untyped, E) -> untyped } -> untyped
  def __fold_pairs = %x{
    var acc any
    first := true
    for x := range self.Each() {
      if first {
        acc, first = any(x), false
        continue
      }
      acc = blk(acc, x)
    }
    return acc
  }

  #: [A] (A) { (E, A) -> void } -> A
  def each_with_object(memo)
    each { |x| yield(x, memo) }
    memo
  end

  # Its iteration answers the memo, as the block form does.
  #: [A] (A) -> Enumerator[[E, A]]
  def __each_with_object_enum(memo) = %x{
    return rbEnumOf(rbWithObject(self.Each(), memo), any(self), "each_with_object("+string(rbInspect(memo))+")", rbCountSize(any(self)), memo)
  }

  #: () -> Enumerator::FilterMap[E]
  def __filter_map_enum = Enumerator::FilterMap.__of(to_a, inspect)

  # Keeps the block's truthy results.
  #: [U] () { (E) -> U? } -> Array[U]
  def filter_map = %x{
    out := &Array[U]{}
    for x := range self.Each() {
      if v := blk(x); rbTruthyRef(v) {
        out.s = append(out.s, *v)
      }
    }
    return out
  }

  #: () { (E) -> bool } -> [Array[E], Array[E]]
  def partition
    yes = [] #: Array[E]
    no = [] #: Array[E]
    each { |x| yield(x) ? yes << x : no << x }
    [yes, no]
  end

  # One pass over each, with MRI's pairing (enum.c minmax_i): a pair is ordered first, so ties keep the earlier element and the block of a side-effecting each runs once.
  #: () -> [E?, E?]
  def minmax = %x{
    lo, hi := rbMinmax(self.Each(), func(a, b E) int { return int(rbCmp(a, b)) })
    return Tuple2[*E, *E]{lo, hi}
  }

  #: () { (E, E) -> Integer } -> [E?, E?]
  def __minmax_block = %x{
    lo, hi := rbMinmax(self.Each(), func(a, b E) int { return int(blk(a, b)) })
    return Tuple2[*E, *E]{lo, hi}
  }

  # min/max with a block (enum.c min_ii, max_ii): the block compares (candidate, best).
  #: () { (E, E) -> Integer } -> E?
  def __min_block = %x{
    var best *E
    for x := range self.Each() {
      if best == nil || blk(x, *best) < 0 {
        x := x
        best = &x
      }
    }
    return best
  }

  #: () { (E, E) -> Integer } -> E?
  def __max_block = %x{
    var best *E
    for x := range self.Each() {
      if best == nil || blk(x, *best) > 0 {
        x := x
        best = &x
      }
    }
    return best
  }

  #: (Integer) { (E, E) -> Integer } -> Array[E]
  def __min_1_block(n) = sort { |a, b| yield a, b }.take(n)

  #: (Integer) { (E, E) -> Integer } -> Array[E]
  def __max_1_block(n) = sort { |a, b| yield b, a }.take(n)

  #: (Integer) -> Array[E]
  def __min_1(n)
    none = [] #: Array[E]
    n.zero? ? none : sort.take(n)
  end

  # Descending and stable, not sort.reverse: equal elements keep their order, as in every sort here (decision 594).
  #: (Integer) -> Array[E]
  def __max_1(n)
    none = [] #: Array[E]
    n.zero? ? none : __sort_desc.take(n)
  end

  #: [K] (Integer) { (E) -> K } -> Array[E]
  def __min_by_1(n) = sort_by { |x| yield x }.take(n)

  #: [K] (Integer) { (E) -> K } -> Array[E]
  def __max_by_1(n) = __sort_by_desc { |x| yield x }.take(n)

  #: () -> Array[E]
  def __sort_desc = %x{
    out := &Array[E]{}
    for x := range self.Each() {
      out.s = append(out.s, x)
    }
    rbSortStable(out.s, func(a, b E) int { return int(rbCmp(b, a)) })
    return out
  }

  #: [K] () { (E) -> K } -> Array[E]
  def __sort_by_desc = %x{
    type kv struct {
      k K
      v E
    }
    tmp := []kv{}
    for x := range self.Each() {
      tmp = append(tmp, kv{blk(x), x})
    }
    cmp := rbCmpFunc[K]()
    rbSortStable(tmp, func(a, b kv) int { return int(cmp(b.k, a.k)) })
    out := &Array[E]{s: make([]E, 0, len(tmp))}
    for _, p := range tmp {
      out.s = append(out.s, p.v)
    }
    return out
  }

  #: () { (E, E) -> Integer } -> Array[E]
  def __sort_block = %x{
    out := &Array[E]{}
    for x := range self.Each() {
      out.s = append(out.s, x)
    }
    rbSortStable(out.s, func(a, b E) int { return int(blk(a, b)) })
    return out
  }

  #: () { (E) -> bool } -> Array[E]
  def take_while
    out = [] #: Array[E]
    each do |x|
      break unless yield(x)

      out << x
    end
    out
  end

  #: () { (E) -> bool } -> Array[E]
  def drop_while
    out = [] #: Array[E]
    dropping = true
    each do |x|
      dropping = false if dropping && !yield(x)
      out << x unless dropping
    end
    out
  end

  #: (Integer) -> Array[E]
  def drop(n)
    raise ArgumentError, "attempt to drop negative size" if n < 0

    out = [] #: Array[E]
    i = 0
    each do |x|
      out << x if i >= n
      i += 1
    end
    out
  end

  #: (Integer) { (Array[E]) -> void } -> void
  def each_slice(n) = %x{
    if n <= 0 {
      panic(NewArgumentError(Ref(String("invalid slice size"))))
    }
    return func(yield func(*Array[E]) bool) { rbSlices(self.Each(), int(n))(yield) }
  }

  #: (Integer) -> Enumerator[Array[E]]
  def __each_slice_enum(n) = %x{
    if n <= 0 {
      panic(NewArgumentError(Ref(String("invalid slice size"))))
    }
    size := rbCountSize(any(self))
    return rbEnumOf(rbSlices(self.Each(), int(n)), any(self), "each_slice("+string(rbInspect(n))+")", func() *Integer {
      c := size()
      if c == nil {
        return nil
      }
      return Ref((*c + n - 1) / n)
    }, nil)
  }

  #: (Integer) { (Array[E]) -> void } -> void
  def each_cons(n) = %x{
    if n <= 0 {
      panic(NewArgumentError(Ref(String("invalid size"))))
    }
    return func(yield func(*Array[E]) bool) { rbCons(self.Each(), int(n))(yield) }
  }

  #: (Integer) -> Enumerator[Array[E]]
  def __each_cons_enum(n) = %x{
    if n <= 0 {
      panic(NewArgumentError(Ref(String("invalid size"))))
    }
    size := rbCountSize(any(self))
    return rbEnumOf(rbCons(self.Each(), int(n)), any(self), "each_cons("+string(rbInspect(n))+")", func() *Integer {
      c := size()
      if c == nil {
        return nil
      }
      return Ref(max(*c-n+1, 0))
    }, nil)
  }

  # each_slice and each_cons for a block that cannot keep the window: one Array refilled per window (decision 386).
  #: (Integer) { (Array[E]) -> void } -> void
  def __each_slice_view(n) = %x{
    if n <= 0 {
      panic(NewArgumentError(Ref(String("invalid slice size"))))
    }
    return func(yield func(*Array[E]) bool) { rbSlicesView(self.Each(), int(n))(yield) }
  }

  #: (Integer) -> Enumerator[Array[E]]
  def __each_slice_view_enum(n) = %x{
    if n <= 0 {
      panic(NewArgumentError(Ref(String("invalid slice size"))))
    }
    return rbEnumOf(rbSlicesView(self.Each(), int(n)), any(self), "each_slice("+string(rbInspect(n))+")", nil, nil)
  }

  #: (Integer) { (Array[E]) -> void } -> void
  def __each_cons_view(n) = %x{
    if n <= 0 {
      panic(NewArgumentError(Ref(String("invalid size"))))
    }
    return func(yield func(*Array[E]) bool) { rbConsView(self.Each(), int(n))(yield) }
  }

  #: (Integer) -> Enumerator[Array[E]]
  def __each_cons_view_enum(n) = %x{
    if n <= 0 {
      panic(NewArgumentError(Ref(String("invalid size"))))
    }
    return rbEnumOf(rbConsView(self.Each(), int(n)), any(self), "each_cons("+string(rbInspect(n))+")", nil, nil)
  }

  #: () -> Enumerator[[E, Integer]]
  def __each_with_index_enum = %x{ return rbEnumOf(rbWithIndex(self.Each(), 0), any(self), "each_with_index", rbCountSize(any(self)), nil) }

  # Each pair's U? points into a shared slab of other's values: one allocation per 1,024 pairs, not one per pair (decision 348).
  #: [U] (Array[U]) -> Array[[E, U?]]
  def zip(other) = %x{
    out := &Array[Tuple2[E, *U]]{s: make([]Tuple2[E, *U], 0, len(other.s))} // zip of equal lengths is the common case
    var slab []U
    i := 0
    for x := range self.Each() {
      var u *U
      if i < len(other.s) {
        if len(slab) == 0 {
          slab = make([]U, min(len(other.s)-i, 1024))
        }
        slab[0] = other.s[i]
        u, slab = &slab[0], slab[1:]
      }
      out.s = append(out.s, Tuple2[E, *U]{x, u})
      i++
    }
    return out
  }

  #: [U, V] (Array[U], Array[V]) -> Array[[E, U?, V?]]
  def __zip_2(b, c) = %x{
    out := &Array[Tuple3[E, *U, *V]]{s: make([]Tuple3[E, *U, *V], 0, len(b.s))}
    us, vs := slices.Clone(b.s), slices.Clone(c.s)
    i := 0
    for x := range self.Each() {
      t := Tuple3[E, *U, *V]{F0: x}
      if i < len(us) {
        t.F1 = &us[i]
      }
      if i < len(vs) {
        t.F2 = &vs[i]
      }
      out.s = append(out.s, t)
      i++
    }
    return out
  }

  #: () -> Array[Array[E]]
  def __zip_0 = map { |x| [x] }

  # Any number of lists of any classes: untyped rows, nil where a list has ended (decision 389).
  #: (*Array[untyped]) -> Array[Array[untyped]]
  def __zip_many(*lists)
    out = [] #: Array[Array[untyped]]
    __zip_rows(lists) { |row| out << row }
    out
  end

  #: (Array[Array[untyped]]) { (Array[untyped]) -> void } -> void
  def __zip_rows(lists) = %x{
    return func(yield func(*Array[any]) bool) {
      i := 0
      for x := range self.Each() {
        row := make([]any, 1+len(lists.s))
        row[0] = any(x)
        for j, l := range lists.s {
          if i < len(l.s) {
            row[j+1] = l.s[i]
          }
        }
        i++
        if !yield(&Array[any]{s: row}) {
          return
        }
      }
    }
  }

  # With a block: each row as self is read, nil at the end. The lists are copies, as MRI reads them first.
  #: () { (Array[E]) -> void } -> void
  def __zip_0_block
    each { |x| yield [x] }
  end

  #: [U, V] (Array[U], Array[V]) { ([E, U?, V?]) -> void } -> void
  def __zip_2_block(b, c)
    us = b.dup
    vs = c.dup
    i = 0
    each do |x|
      yield [x, us[i], vs[i]]
      i += 1
    end
  end

  #: (*Array[untyped]) { (Array[untyped]) -> void } -> void
  def __zip_many_block(*lists)
    __zip_rows(lists.map(&:dup)) { |row| yield row }
  end

  # chunk_while, slice_when, slice_before, slice_after and chunk answer an Enumerator that asks the block as it goes, as MRI's.
  #: () { (E, E) -> bool } -> Enumerator[Array[E]]
  def chunk_while = %x{ return rbEnumMade(rbSliceSeq(self.Each(), func(a, b E) bool { return !bool(blk(a, b)) })) }

  #: () { (E, E) -> bool } -> Enumerator[Array[E]]
  def slice_when = %x{ return rbEnumMade(rbSliceSeq(self.Each(), func(a, b E) bool { return bool(blk(a, b)) })) }

  alias find_all select

  alias filter select

  # Array's values_at (Hash has its own): a Go instantiation cycle forbids
  # an Array[E] method building an Array[E?], so it lives here.
  #: (*Integer) -> Array[E?]
  def values_at(*idx)
    all = to_a
    idx.map { |i| all[i] }
  end

  # values_at given a Range, or a value that may be one: its indexes past the end are nils.
  #: (*untyped) -> Array[E?]
  def __values_at_any(*idx)
    all = to_a
    out = [] #: Array[E?]
    idx.each do |i|
      unless __index_range?(i)
        out << all[__index_int(i)]
        next
      end
      span = __index_range(i).__span(all.size)
      if span
        span[1].times { |k| out << all[span[0] + k] }
      else
        __index_out(i)
      end
    end
    out
  end

  #: (untyped) -> bool
  def __index_range?(i) = %x{
    _, ok := rbIndexRangeOf(i)
    return Boolean(ok)
  }

  #: (untyped) -> Range[Integer]
  def __index_range(i) = %x{
    r, _ := rbIndexRangeOf(i)
    return r
  }

  # An interpolated message would ask every Enumerable for its to_s.
  #: (untyped) -> bot
  def __index_out(i) = %x{ panic(NewRangeError(Ref(rbInspect(i) + " out of range"))) }

  #: (untyped) -> Integer
  def __index_int(i) = %x{ return rbAs[Integer](i, rbCount) }

  #: () { (E) -> bool } -> bool
  def one?
    n = 0
    each do |x|
      n += 1 if yield(x)
      return false if n > 1
    end
    n == 1
  end

  #: (E) -> Integer?
  def find_index(v)
    i = 0
    each do |x|
      return i if x == v

      i += 1
    end
    nil
  end

  #: () { (E) -> bool } -> Integer?
  def __find_index_block
    i = 0
    each do |x|
      return i if yield(x)

      i += 1
    end
    nil
  end

  # One pass, so the block runs once per element as in MRI.
  #: [K] () { (E) -> K } -> [E?, E?]
  def minmax_by = %x{
    var lo, hi *E
    var loK, hiK K
    for x := range self.Each() {
      k := blk(x)
      if lo == nil || rbCmp(loK, k) > 0 {
        lo, loK = &x, k
      }
      if hi == nil || rbCmp(hiK, k) < 0 {
        hi, hiK = &x, k
      }
    }
    return Tuple2[*E, *E]{lo, hi}
  }

  #: [U] () { (E) -> Array[U] } -> Array[U]
  def collect_concat(&block) = flat_map(&block)

  #: (?Integer?) { (E) -> void } -> void
  def cycle(n = nil)
    all = to_a
    return if all.empty?

    if n
      n.times { all.each { |x| yield x } }
      return
    end
    all.each { |x| yield x } while true
  end

  # Blockless: its size is MRI's (the count times n, 0 when empty or n <= 0); endless (n nil) is nil, which
  # Enumerator#__size_endless shows as Infinity.
  #: (?Integer?) -> Enumerator[E]
  def __cycle_enum(n = nil)
    count = to_a.size
    size = nil #: Integer?
    if count.zero?
      size = 0
    elsif n
      size = n.positive? ? count * n : 0
    end
    __cycle_of(n, size)
  end

  #: (Integer?, Integer?) -> Enumerator[E]
  def __cycle_of(n, size) = %x{
    times, meth := rbOptToPtr(n), "cycle"
    if times != nil {
      meth += "(" + string(rbInspect(*times)) + ")"
    }
    var done any // cycle answers nil
    e := rbEnumOf(rbCycleSeq(self.Each(), times), any(self), meth, nil, nil)
    e.res = &done
    if n := rbOptToPtr(size); n != nil {
      e.size = func() *Integer { return n }
    }
    return e
  }

  #: () { (E) -> bool } -> Enumerator[Array[E]]
  def slice_before = %x{
    return rbEnumMade(func(yield func(*Array[E]) bool) {
      var cur *Array[E]
      for x := range self.Each() {
        if bool(blk(x)) && cur != nil {
          if !yield(cur) {
            return
          }
          cur = nil
        }
        if cur == nil {
          cur = &Array[E]{}
        }
        cur.s = append(cur.s, x)
      }
      if cur != nil {
        yield(cur)
      }
    })
  }

  #: () { (E) -> bool } -> Enumerator[Array[E]]
  def slice_after = %x{
    return rbEnumMade(func(yield func(*Array[E]) bool) {
      var cur *Array[E]
      for x := range self.Each() {
        if cur == nil {
          cur = &Array[E]{}
        }
        cur.s = append(cur.s, x)
        if bool(blk(x)) {
          if !yield(cur) {
            return
          }
          cur = nil
        }
      }
      if cur != nil {
        yield(cur)
      }
    })
  }

  # Consecutive runs by key; a nil key drops the element, as in MRI.
  #: [K] () { (E) -> K? } -> Enumerator[[K, Array[E]]]
  def chunk = %x{
    return rbEnumMade(func(yield func(Tuple2[K, *Array[E]]) bool) {
      var cur *Array[E]
      var last K
      flush := func() bool {
        out := cur
        cur = nil
        return out == nil || yield(Tuple2[K, *Array[E]]{last, out})
      }
      for x := range self.Each() {
        k := blk(x)
        alone := false
        if k != nil {
          if s, ok := any(*k).(Symbol); ok && strings.HasPrefix(string(s), "_") {
            switch s {
            case "_separator":
              k = nil
            case "_alone":
              alone = true
            default:
              panic(NewRuntimeError(Ref(String("symbols beginning with an underscore are reserved"))))
            }
          }
        }
        if k != nil && !alone && cur != nil && bool(rbEq(last, *k)) {
          cur.s = append(cur.s, x)
          continue
        }
        if !flush() {
          return
        }
        if k != nil {
          cur, last = &Array[E]{s: []E{x}}, *k
          if alone && !flush() {
            return
          }
        }
      }
      flush()
    })
  }
end
