# prelude/hash.rb
# rbs_inline: enabled

#
# Hash: insertion-ordered, an entry array plus an open-addressed index of it (decisions 350, 388).

# iter is MRI's iter_lev: while non-zero, []= of a new key raises and nothing compacts (iterators skip tombstones; head is the first maybe-live entry, for shift).

# @rbs generic K
# @rbs generic V
# @go_type struct { ents []rbHashEnt[K, V]; slots []int32; gone []uint64; live int32; head int32; iter int; idx rbKeyIndex[K]; frozen atomic.Bool; defVal V; hasDef bool; defProc func(*Hash[K, V], K) V }
class Hash < Object
  include Enumerable #[[K, V]]

  # Hash.new(default) / Hash.new { |hash, key| ... } set a default for a
  # missing key (decision 5). A bare Hash.new is the zero value (genNew).
  # The default is returned by #[] and values_at/dig; fetch still reports the
  # miss.
  #: [K, V] (?V?) -> Hash[K, V]
  def self.new(d = nil) = %x{
    h := NewHash[K, V]()
    h.hasDef = true
    if d != nil {
      h.defVal = *d
    }
    return h
  }

  #: [K, V] () { (Hash[K, V], K) -> V } -> Hash[K, V]
  def self.__new_block = %x{
    h := NewHash[K, V]()
    h.defProc = func(owner *Hash[K, V], k K) V {
      return blk(owner, k)
    }
    return h
  }

  # Hash[hash], Hash[[[k, v], ...]] and Hash[k, v, ...], as one untyped form (RBS's three overloads).
  #: (*untyped) -> Hash[untyped, untyped]
  def self.[](*xs)
    h = {} #: Hash[untyped, untyped]
    if xs.size == 1
      x = xs[0]
      if x.is_a?(Hash)
        x.each { |k, v| h[k] = v }
        return h
      end
      if x.is_a?(Array)
        x.each_with_index do |pair, i|
          raise ArgumentError, "wrong element type #{pair.class} at #{i} (expected array)" unless pair.is_a?(Array)
          raise ArgumentError, "invalid number of elements (#{pair.size} for 1..2)" unless pair.size == 1 || pair.size == 2

          h[pair[0]] = pair[1]
        end
        return h
      end
    end
    raise ArgumentError, "odd number of arguments for Hash" if xs.size.odd?

    i = 0
    while i < xs.size
      h[xs[i]] = xs[i + 1]
      i += 2
    end
    h
  end

  #: () { ([K, V]) -> void } -> void
  def each = %x{
    return func(yield func(Tuple2[K, V]) bool) {
      self.iter++
      defer func() { self.iter-- }()
      for i := int(self.head); i < len(self.ents); i++ {
        if !rbGone(self.gone, i) && !yield(Tuple2[K, V]{self.ents[i].k, self.ents[i].v}) {
          return
        }
      }
    }
  }

  # select, reject and transform_values, which MRI runs over a copy: the block may add keys, and sees none of them.
  # ponytail: it sees a value it changed or a pair it deleted further on, which MRI's copy keeps.
  #: () { (K, V) -> void } -> void
  def __each_kept = %x{
    return func(yield func(K, V) bool) {
      self.iter += rbHashEach + 1
      defer func() { self.iter -= rbHashEach + 1 }()
      for i, n := int(self.head), len(self.ents); i < n; i++ {
        if !rbGone(self.gone, i) && !yield(self.ents[i].k, self.ents[i].v) {
          return
        }
      }
    }
  }

  # MRI's each_pair is each: an arity-1 block gets the [k, v] pair.
  alias each_pair each

  #: () { (K) -> void } -> void
  def each_key = %x{
    return func(yield func(K) bool) {
      self.iter++
      defer func() { self.iter-- }()
      for i := int(self.head); i < len(self.ents); i++ {
        if !rbGone(self.gone, i) && !yield(self.ents[i].k) {
          return
        }
      }
    }
  }

  #: () { (V) -> void } -> void
  def each_value = %x{
    return func(yield func(V) bool) {
      self.iter++
      defer func() { self.iter-- }()
      for i := int(self.head); i < len(self.ents); i++ {
        if !rbGone(self.gone, i) && !yield(self.ents[i].v) {
          return
        }
      }
    }
  }

  # RBS core says `(K) -> V`; with a default that holds. Without one a miss
  # is nil, so V? (decision 5). A default proc is called (self, key), as MRI's.
  #: (K) -> V?
  # One out-of-line call, so this inlines and the V? it returns stays on the caller's stack.
  def [](k) = %x{
    if v, ok := rbHashLookup(self, k); ok {
      return &v
    }
    return nil
  }

  #: () -> V?
  def default = %x{
    if self.hasDef {
      v := self.defVal // a copy: a later `default=` must not show through (decision 397)
      return &v
    }
    return nil
  }

  #: (V?) -> V?
  def default=(d)
    %x{
    self.rbCheckFrozen()
    self.defProc = nil
    self.hasDef = true
    if d != nil {
      self.defVal = *d
    } else {
      var zero V
      self.defVal = zero
    }
    return d}
  end

  #: () -> untyped
  def default_proc = %x{
    if self.defProc == nil {
      return nil
    }
    return self.defProc
  }

  # A Proc held untyped (a gem's lambda) or another Hash's default_proc; clears the default value, as MRI does.
  #: (untyped) -> untyped
  def default_proc=(pr)
    %x{
    self.rbCheckFrozen()
    var zero V
    self.hasDef, self.defVal = false, zero
    if pr == nil {
      self.defProc = nil
      return nil
    }
    if fn, ok := pr.(func(*Hash[K, V], K) V); ok {
      self.defProc = fn
      return pr
    }
    if !rbIsProc(pr) {
      panic(NewTypeError(Ref(String("wrong default_proc type " + rbClassName(pr) + " (expected Proc)"))))
    }
    self.defProc = func(owner *Hash[K, V], k K) V {
      r, _ := rbDyn_procCall(pr, []any{owner, k})
      return rbAs[V](r, "value")
    }
    return pr}
  end

  #: (K, V) -> V
  def []=(k, v)
    %x{
    self.rbCheckFrozen()
    var h uint64
    byValue, str := false, false
    if !self.idx.plain {
      if str = self.idx.str; str {
        if i := rbHashFindStr(self, k); i >= 0 {
          self.ents[i].v = v
          return v
        }
      } else {
        k, h, byValue = self.idx.find(k)
      }
    }
    var hv uint64
    switch {
    case str:
      hv = rbHashOf(k) // rbHashFindStr found none: a new key
    case self.slots != nil:
      var i int
      if i, hv = rbHashFind(self, k); i >= 0 {
        self.ents[i].v = v
        return v
      }
    default:
      for i := range self.ents {
        if self.ents[i].k == k && (int(self.live) == len(self.ents) || !rbGone(self.gone, i)) {
          self.ents[i].v = v
          return v
        }
      }
    }
    if self.iter&rbHashEach != 0 {
      panic(NewRuntimeError(Ref[String]("can't add a new key into hash during iteration")))
    }
    // a new key; tombstones are left to delete, so []= never compacts and the ninth entry builds slots
    self.ents = append(self.ents, rbHashEnt[K, V]{k, v})
    if self.slots != nil || len(self.ents) > rbSmallHash {
      rbHashIndex(self, hv)
    }
    self.live++
    if byValue {
      self.idx.add(k, h)
    }
    return v}
  end

  #: (K, V) -> self
  def __set(k, v)
    self[k] = v
    self
  end

  # tally(hash)'s count of one element, whatever the Hash's own types are (decision 629).
  #: (untyped) -> void
  def __tally_add(x) = %x{
    k := rbAs[K](x, "K")
    n := Integer(0)
    if v, ok := self.rbGet(k); ok { // not `[]`: a default is no count
      n = rbAs[Integer](any(v), "Integer")
    }
    Hash_Op_idxSet(self, k, rbAs[V](any(n.Op_plus(1)), "V"))
  }

  #: (K, ?V?) -> V
  def fetch(k, default = nil)
    v = __fetch_opt(k, nil)
    return v if v
    return default if default

    raise KeyError.__for("key not found: #{k.inspect}", self, k)
  end

  # fetch with a block: the block's value for a missing key.
  #: (K) { (K) -> V } -> V
  def __fetch_block(k) = key?(k) ? fetch(k) : yield(k)

  # fetch where the default is an Integer and the values are Floats: the answer is either (decision 650).
  #: (K, untyped) -> untyped
  def __or_fetch(k, d) = key?(k) ? fetch(k) : d

  #: (K) { (K) -> untyped } -> untyped
  def __or_fetch_block(k) = key?(k) ? fetch(k) : yield(k)

  # delete with a block: the block's value for a missing key.
  #: (K) { (K) -> V? } -> V?
  def __delete_block(k)
    __check_frozen
    return yield(k) unless key?(k)

    v = fetch(k)
    delete(k)
    v
  end

  #: (K, V?) -> V?
  def __fetch_opt(k, fallback) = %x{
    if v, ok := self.rbGet(k); ok {
      return &v
    }
    return fallback
  }

  # Starts from dup so default/default_proc survive, as MRI's.
  #: (Hash[K, V]) -> Hash[K, V]
  def merge(other)
    out = __dup_copy
    other.each { |k, v| out[k] = v }
    out
  end

  #: () -> Hash[K, V]
  def __merge_0 = __dup_copy

  #: (Hash[K, V], Hash[K, V]) -> Hash[K, V]
  def __merge_2(a, b) = merge(a).update(b)

  #: (Hash[K, V], Hash[K, V], Hash[K, V]) -> Hash[K, V]
  def __merge_3(a, b, c) = merge(a).update(b).update(c)

  #: (Hash[K, V], Hash[K, V]) { (K, V, V) -> V } -> Hash[K, V]
  def __merge_2_block(a, b, &blk) = __merge_block(a, &blk).__update_block(b, &blk)

  # A new, unfrozen Hash with the same entries and default.
  #: () -> Hash[K, V]
  def dup = __dup_copy

  #: () -> Hash[K, V]
  def __dup_copy = %x{
    out := NewHash[K, V]()
    out.defVal, out.hasDef, out.defProc = self.defVal, self.hasDef, self.defProc
    if int(self.live) == len(self.ents) && len(self.ents) > 0 { // a straight copy: no rehash
      out.ents = append([]rbHashEnt[K, V](nil), self.ents...)
      out.live = self.live
      out.slots = slices.Clone(self.slots)
      for h, b := range self.idx.byHash {
        if out.idx.byHash == nil {
          out.idx.byHash = make(map[uint64][]K, len(self.idx.byHash))
        }
        out.idx.byHash[h] = append([]K(nil), b...)
      }
      return out
    }
    for i := int(self.head); i < len(self.ents); i++ {
      if rbGone(self.gone, i) {
        continue
      }
      k, v := self.ents[i].k, self.ents[i].v
      Hash_Op_idxSet[K, V](out, k, v)
    }
    return out
  }

  #: () -> self
  def clear = %x{
    self.rbCheckFrozen()
    rbHashClear(self)
    return self
  }

  # A program that calls it gets prelude/hash_identity.rb's (decision 444); this one is what a computed send finds.
  #: () -> self
  def compare_by_identity = %x{
    self.rbCheckFrozen()
    if self.iter > 0 {
      panic(NewRuntimeError(Ref[String]("compare_by_identity during iteration")))
    }
    self.idx.plain, self.idx.ident, self.idx.str = true, true, false
    clear(self.idx.byHash)
    return self
  }

  #: () -> bool
  def compare_by_identity? = %x{ Boolean(self.idx.ident) }

  #: (K) -> bool
  def key?(k) = %x{
    _, ok := self.rbGet(k)
    return Boolean(ok)
  }

  #: (K) -> bool
  def include?(k) = key?(k)

  # The lookups of an untyped key where K is a type (decision 642): a value that is no K is no key.
  #: (untyped) -> bool
  def __key_q_dyn(k) = %x{
    x, ok := rbKeyOf(k, Hash_EachKey(self))
    return Boolean(ok) && Hash_KeyQ(self, x)
  }

  #: (untyped) -> bool
  def __has_key_q_dyn(k) = __key_q_dyn(k)

  #: (untyped) -> bool
  def __include_q_dyn(k) = __key_q_dyn(k)

  #: (untyped) -> bool
  def __member_q_dyn(k) = __key_q_dyn(k)

  # A default proc would be called with, and may store, a key that is no K: rbAs raises there.
  #: (untyped) -> V?
  def __idx_dyn(k) = %x{
    x, ok := rbKeyOf(k, Hash_EachKey(self))
    if !ok {
      if self.defProc == nil {
        return Hash_Default(self)
      }
      x = rbAs[K](k, "the Hash's key")
    }
    if v, ok := rbHashLookup(self, x); ok {
      return &v
    }
    return nil
  }

  #: (untyped) -> V?
  def __delete_dyn(k) = %x{
    x, ok := rbKeyOf(k, Hash_EachKey(self))
    if !ok {
      self.rbCheckFrozen()
      return nil
    }
    return Hash_Delete(self, x)
  }

  #: (untyped) -> bool
  def __value_q_dyn(v) = %x{
    for i := int(self.head); i < len(self.ents); i++ {
      if !rbGone(self.gone, i) && bool(rbEq(any(self.ents[i].v), v)) {
        return true
      }
    }
    return false
  }

  #: (untyped) -> bool
  def __has_value_q_dyn(v) = __value_q_dyn(v)

  # Subset: every pair of self is in other, values by == (MRI's Hash#<=; rubocop's `@options > { cache: 'false' }`).
  #: (Hash[untyped, untyped]) -> bool
  def <=(other)
    return false if size > other.size

    all? { |k, v| other.key?(k) && other.fetch(k) == v }
  end

  # A proper subset.
  #: (Hash[untyped, untyped]) -> bool
  def <(other) = size < other.size && self <= other

  # Superset.
  #: (Hash[untyped, untyped]) -> bool
  def >=(other) = other <= self

  # A proper superset.
  #: (Hash[untyped, untyped]) -> bool
  def >(other) = other < self

  #: (K) -> bool
  def has_key?(k) = key?(k)

  #: (K) -> V?
  def delete(k) = %x{
    self.rbCheckFrozen()
    i, str := -1, false
    if !self.idx.plain {
      if str = self.idx.str; str {
        i = rbHashFindStr(self, k)
      } else {
        k, _, _ = self.idx.find(k)
      }
    }
    switch {
    case str: // found by its bytes above
    case self.slots != nil:
      i, _ = rbHashFind(self, k)
    default:
      for j := range self.ents {
        if self.ents[j].k == k && (int(self.live) == len(self.ents) || !rbGone(self.gone, j)) {
          i = j
          break
        }
      }
    }
    if i < 0 {
      return nil
    }
    v := self.ents[i].v
    rbHashDropAt(self, i)
    return &v
  }

  # Unlike Enumerable#select, Ruby's Hash#select returns a Hash. MRI
  # yields (k, v), not the pair, so an arity-1 block gets the key.
  #: () { (K, V) -> bool } -> Hash[K, V]
  def select
    out = {} #: Hash[K, V]
    __each_kept { |k, v| out[k] = v if yield(k, v) }
    out
  end

  alias filter select

  # `h.select.with_index(off) { |(k, v), i| }` (withIndexChain, #155): a Hash, as MRI's.
  #: (Integer) { ([K, V], Integer) -> boolish } -> Hash[K, V]
  def __indexed_select(off)
    i = off - 1
    select do |k, v|
      i += 1
      yield([k, v], i)
    end
  end

  #: (Integer) { ([K, V], Integer) -> boolish } -> Hash[K, V]
  def __indexed_filter(off) = __indexed_select(off) { |kv, i| yield(kv, i) }

  #: (Integer) { ([K, V], Integer) -> boolish } -> Hash[K, V]
  def __indexed_reject(off)
    i = off - 1
    reject do |k, v|
      i += 1
      yield([k, v], i)
    end
  end

  #: (Integer) { ([K, V], Integer) -> boolish } -> Hash[K, V]?
  def __indexed_select_bang(off)
    i = off - 1
    select! do |k, v|
      i += 1
      yield([k, v], i)
    end
  end

  #: (Integer) { ([K, V], Integer) -> boolish } -> Hash[K, V]?
  def __indexed_filter_bang(off)
    i = off - 1
    filter! do |k, v|
      i += 1
      yield([k, v], i)
    end
  end

  #: (Integer) { ([K, V], Integer) -> boolish } -> Hash[K, V]?
  def __indexed_reject_bang(off)
    i = off - 1
    reject! do |k, v|
      i += 1
      yield([k, v], i)
    end
  end

  #: (Integer) { ([K, V], Integer) -> boolish } -> self
  def __indexed_keep_if(off)
    i = off - 1
    keep_if do |k, v|
      i += 1
      yield([k, v], i)
    end
  end

  #: (Integer) { ([K, V], Integer) -> boolish } -> self
  def __indexed_delete_if(off)
    i = off - 1
    delete_if do |k, v|
      i += 1
      yield([k, v], i)
    end
  end

  #: [U] (Integer) { (V, Integer) -> U } -> Hash[K, U]
  def __indexed_transform_values(off)
    i = off - 1
    transform_values do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (V, Integer) -> V } -> self
  def __indexed_transform_values_bang(off)
    i = off - 1
    transform_values! do |x|
      i += 1
      yield(x, i)
    end
  end

  #: [U] (Integer) { (K, Integer) -> U } -> Hash[U, V]
  def __indexed_transform_keys(off)
    i = off - 1
    transform_keys do |x|
      i += 1
      yield(x, i)
    end
  end

  #: (Integer) { (K, Integer) -> K } -> self
  def __indexed_transform_keys_bang(off)
    i = off - 1
    transform_keys! do |x|
      i += 1
      yield(x, i)
    end
  end

  #: () { (K, V) -> bool } -> Hash[K, V]
  def reject
    out = {} #: Hash[K, V]
    __each_kept { |k, v| out[k] = v unless yield(k, v) }
    out
  end

  #: [U] () { (V) -> U } -> Hash[K, U]
  def transform_values
    out = {} #: Hash[K, U]
    __each_kept { |k, v| out[k] = yield(v) }
    out
  end

  # In place: the block keeps the value type, as a Hash's V is fixed.
  #: () { (V) -> V } -> self
  def transform_values!
    __check_frozen
    each { |k, v| self[k] = yield(v) }
    self
  end

  #: [U] () { (K) -> U } -> Hash[U, V]
  def transform_keys
    out = {} #: Hash[U, V]
    each { |k, v| out[yield(k)] = v }
    out
  end

  #: (Hash[K, K]) -> Hash[K, V]
  def __transform_keys_1(map)
    out = {} #: Hash[K, V]
    each { |k, v| out[map.key?(k) ? map.fetch(k) : k] = v }
    out
  end

  # In place, as MRI's rb_hash_transform_keys_bang: new keys keep K (decision 569).
  #: () { (K) -> K } -> self
  def transform_keys!
    __check_frozen
    pairs = to_a
    seen = {} #: Hash[K, bool]
    pairs.each do |pair|
      k = pair[0]
      nk = yield(k)
      delete(k) unless seen.key?(k)
      self[nk] = pair[1]
      seen[nk] = true
    end
    self
  end

  #: (Hash[K, K]) -> self
  def __transform_keys_bang_1(map)
    __check_frozen
    pairs = to_a
    seen = {} #: Hash[K, bool]
    pairs.each do |pair|
      k = pair[0]
      delete(k) unless seen.key?(k)
      nk = map.key?(k) ? map.fetch(k) : k
      self[nk] = pair[1]
      seen[nk] = true
    end
    self
  end

  #: [A, B] () { (K, V) -> [A, B] } -> Hash[A, B]
  def __to_h_block
    out = {} #: Hash[A, B]
    each do |k, v|
      pair = yield(k, v)
      out[pair[0]] = pair[1]
    end
    out
  end

  # Self as MRI's; a subclass answers its embedded Hash (decision 165).
  #: () -> Hash[K, V]
  def to_h = self

  # A hash pattern's view of the Hash: itself, whatever keys it asks for, as MRI's (decision 143).
  #: (Array[Symbol]?) -> Hash[K, V]
  def deconstruct_keys(_keys) = self

  #: () -> Hash[V, K]
  def invert
    out = {} #: Hash[V, K]
    each { |k, v| out[v] = k }
    out
  end

  #: (V) -> K?
  def key(value)
    each { |k, v| return k if v == value }
    nil
  end

  #: (V) -> bool
  def value?(value)
    each { |_k, v| return true if v == value }
    false
  end

  #: (V) -> bool
  def has_value?(value) = value?(value)

  #: (K) -> bool
  def member?(k) = key?(k)

  #: (*K) -> Array[V?]
  def values_at(*ks) = ks.map { |k| self[k] }

  #: (*K) -> Array[V]
  def fetch_values(*ks) = ks.map { |k| fetch(k) }

  # fetch_values with a block: its value for each missing key.
  #: (*K) { (K) -> V } -> Array[V]
  def __fetch_values_block(*ks) = ks.map { |k| key?(k) ? fetch(k) : yield(k) }

  #: (*K) -> Hash[K, V]
  def slice(*ks) = %x{
    out := NewHash[K, V]()
    for _, k := range rest_ {
      if v, ok := self.rbGet(k); ok {
        Hash_Op_idxSet(out, k, v)
      }
    }
    return out
  }

  #: (*K) -> Hash[K, V]
  def except(*ks)
    out = {} #: Hash[K, V]
    each { |k, v| out[k] = v unless ks.include?(k) }
    out
  end

  #: (K, V) -> V
  def store(k, v) = self[k] = v

  #: (Hash[K, V]) -> self
  def update(other)
    __check_frozen
    other.each { |k, v| self[k] = v }
    self
  end

  #: (Hash[K, V]) -> self
  def merge!(other) = update(other)

  #: () -> self
  def __update_0
    __check_frozen
    self
  end

  #: () -> self
  def __merge_bang_0 = __update_0

  #: (Hash[K, V], Hash[K, V]) -> self
  def __update_2(a, b) = update(a).update(b)

  #: (Hash[K, V], Hash[K, V], Hash[K, V]) -> self
  def __update_3(a, b, c) = update(a).update(b).update(c)

  #: (Hash[K, V], Hash[K, V]) -> self
  def __merge_bang_2(a, b) = update(a).update(b)

  #: (Hash[K, V], Hash[K, V], Hash[K, V]) -> self
  def __merge_bang_3(a, b, c) = update(a).update(b).update(c)

  #: (Hash[K, V], Hash[K, V]) { (K, V, V) -> V } -> self
  def __update_2_block(a, b, &blk) = __update_block(a, &blk).__update_block(b, &blk)

  #: (Hash[K, V], Hash[K, V]) { (K, V, V) -> V } -> self
  def __merge_bang_2_block(a, b, &blk) = __update_block(a, &blk).__update_block(b, &blk)

  # Finds each pair again under the hash its key has now; of two keys that became equal, the first and the last value.
  #: () -> self
  def rehash = %x{
    self.rbCheckFrozen()
    if self.iter&rbHashEach != 0 {
      panic(NewRuntimeError(Ref[String]("rehash during iteration")))
    }
    was := make([]rbHashEnt[K, V], 0, self.live)
    for k, v := range rbHashPairs(self) {
      was = append(was, rbHashEnt[K, V]{k, v})
    }
    rbHashClear(self)
    for _, e := range was {
      Hash_Op_idxSet(self, e.k, e.v)
    }
    return self
  }

  # merge!/update with a block, which resolves a key both hashes hold.
  #: (Hash[K, V]) { (K, V, V) -> V } -> self
  def __update_block(other)
    __check_frozen
    other.each do |k, v|
      self[k] = key?(k) ? yield(k, fetch(k), v) : v
    end
    self
  end

  #: (Hash[K, V]) { (K, V, V) -> V } -> self
  def __merge_bang_block(other, &blk) = __update_block(other, &blk)

  # The block resolves a key both hashes hold: (key, old, new) -> value.
  #: (Hash[K, V]) { (K, V, V) -> V } -> Hash[K, V]
  def __merge_block(other) = %x{
    out := Hash___DupCopy[K, V](self)
    other.iter++
    defer func() { other.iter-- }()
    for i := int(other.head); i < len(other.ents); i++ {
      if rbGone(other.gone, i) {
        continue
      }
      k, v := other.ents[i].k, other.ents[i].v
      if old, ok := out.rbGet(k); ok {
        v = blk(k, old, v)
      }
      Hash_Op_idxSet(out, k, v)
    }
    return out
  }

  #: () { (K, V) -> bool } -> self
  def delete_if = %x{
    self.rbCheckFrozen()
    rbHashDropWhere(self, func(k K, v V) bool { return bool(blk(k, v)) })
    return self
  }

  #: () { (K, V) -> bool } -> self
  def keep_if = %x{
    self.rbCheckFrozen()
    rbHashDropWhere(self, func(k K, v V) bool { return !bool(blk(k, v)) })
    return self
  }

  # nil when nothing was removed, as MRI's.
  #: () { (K, V) -> bool } -> Hash[K, V]?
  def reject!(&block)
    n = size
    delete_if(&block)
    size == n ? nil : self
  end

  #: () { (K, V) -> bool } -> Hash[K, V]?
  def select!(&block)
    n = size
    keep_if(&block)
    size == n ? nil : self
  end

  alias filter! select!

  # any?, all?, none? and count are Enumerable's: MRI yields them the pair, so `|x|` is `[k, v]` (decision 58); select,
  # reject and to_h yield (k, v).

  #: () -> [K, V]?
  def __first_pair
    each { |k, v| return [k, v] }
    nil
  end

  #: () -> Integer
  def size = %x{ Integer(int(self.live)) }

  #: () -> Integer
  def length = size

  #: () -> bool
  def empty? = %x{ int(self.live) == 0 }

  #: () -> Array[K]
  def keys = %x{
    out := &Array[K]{s: make([]K, 0, self.live)}
    for i := int(self.head); i < len(self.ents); i++ {
      if !rbGone(self.gone, i) {
        out.s = append(out.s, self.ents[i].k)
      }
    }
    return out
  }

  #: () -> Array[V]
  def values = %x{
    out := &Array[V]{s: make([]V, 0, int(self.live))}
    for i := int(self.head); i < len(self.ents); i++ {
      if rbGone(self.gone, i) {
        continue
      }
      v := self.ents[i].v
      out.s = append(out.s, v)
    }
    return out
  }

  #: () -> String
  def inspect = _inspect_rec(nil)

  # inspect inside another container's: seen (an rbSeen) is passed down,
  # never shared between threads.
  #: (untyped) -> String
  def _inspect_rec(seen) = %x{
    s := rbSeenOf(seen)
    if !s.enter(self, nil) {
      return "{...}"
    }
    defer s.leave(self, nil)
    parts := make([]string, 0, int(self.live))
    for i := int(self.head); i < len(self.ents); i++ {
      if rbGone(self.gone, i) {
        continue
      }
      k, v := self.ents[i].k, self.ents[i].v
      parts = append(parts, rbInspectPair(k, v, s))
    }
    return String("{" + strings.Join(parts, ", ") + "}")
  }

  #: () -> String
  def to_s = inspect

  #: (untyped) -> bool
  def ==(other) = _eq_rec(other, nil)

  # == with the pairs already being compared (seen, an rbSeen), made only
  # once a nested container is reached.
  #: (untyped, untyped) -> bool
  def _eq_rec(other, seen) = %x{
    o, ok := other.(*Hash[K, V])
    if !ok {
      // Another instantiation ({1 => 1} == {1 => 1.0}, typed vs untyped):
      // compare the untyped views, whose == takes the branch below.
      if h, ok := other.(Hash_Any); ok {
        return self._ToAny().Op_eq(h._ToAny())
      }
      return false
    }
    if int(o.live) != int(self.live) {
      return false
    }
    s, _ := seen.(*rbSeen)
    if s != nil {
      if !s.enter(self, o) {
        return true // a pair already being compared: equal, as MRI's recursive ==
      }
      defer s.leave(self, o)
    }
    for i := int(self.head); i < len(self.ents); i++ {
      if rbGone(self.gone, i) {
        continue
      }
      k, v := self.ents[i].k, self.ents[i].v
      ov, ok := o.rbGet(k)
      if !ok {
        return false
      }
      if r, rec := any(v).(rbEqRec); rec {
        if s == nil {
          s = rbSeenOf(nil)
          s.enter(self, o)
        }
        if !r._EqRec(ov, s) {
          return false
        }
      } else if !bool(rbEq(v, ov)) {
        return false
      }
    }
    return true
  }

  # Like ==, but values compare by eql? too ({1 => 1} is not eql? to
  # {1 => 1.0}).
  #: (untyped) -> bool
  def eql?(other) = _eql_rec(other, nil)

  #: (untyped, untyped) -> bool
  def _eql_rec(other, seen) = %x{
    o, ok := other.(*Hash[K, V])
    if !ok {
      if h, ok := other.(Hash_Any); ok {
        return self._ToAny().EqlQ(h._ToAny())
      }
      return false
    }
    if int(o.live) != int(self.live) {
      return false
    }
    s, _ := seen.(*rbSeen)
    if s != nil {
      if !s.enter(self, o) {
        return true
      }
      defer s.leave(self, o)
    }
    for i := int(self.head); i < len(self.ents); i++ {
      if rbGone(self.gone, i) {
        continue
      }
      k, v := self.ents[i].k, self.ents[i].v
      ov, ok := o.rbGet(k)
      if !ok {
        return false
      }
      if r, rec := any(v).(rbEqlRec); rec {
        if s == nil {
          s = rbSeenOf(nil)
          s.enter(self, o)
        }
        if !r._EqlRec(ov, s) {
          return false
        }
      } else if !rbKeyEql(v, ov) {
        return false
      }
    }
    return true
  }

  # Order-independent, as eql? is.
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
    h := uint64(int(self.live)) //nolint:gosec // a length
    for i := int(self.head); i < len(self.ents); i++ {
      if rbGone(self.gone, i) {
        continue
      }
      k, v := self.ents[i].k, self.ents[i].v
      var vh uint64
      if r, ok := any(v).(rbHashRec); ok {
        if s == nil {
          s = rbSeenOf(nil)
          s.enter(self, nil)
        }
        vh = uint64(r._HashRec(s)) //nolint:gosec // a hash, not arithmetic
      } else {
        vh = rbKeyHash(v)
      }
      h += rbMixHash(rbMixHash(rbKeyHash(k)) ^ vh) // mixed: Symbol and Integer hashes are small, and `hk*31 ^ vh` let pairs cancel (decision 460)
    }
    return Integer(h)
  }

  # The untyped view (rbHashView, prelude/go/view.go): per-instantiation accessors behind one compiled body (decision 236).
  #: () -> Integer
  def _len = %x{ return Integer(int(self.live)) }

  # The keys, in order, each as the untyped value it is ([]any).
  #: () -> untyped
  def _keys_any = %x{
    out := make([]any, 0, int(self.live))
    for i := int(self.head); i < len(self.ents); i++ {
      if rbGone(self.gone, i) {
        continue
      }
      k := self.ents[i].k
      out = append(out, k)
    }
    return out
  }

  # The pairs, in order, as each yields them (decision 302): []any of Tuple2[K, V].
  #: () -> untyped
  def _pairs_any = %x{
    out := make([]any, 0, int(self.live))
    for i := int(self.head); i < len(self.ents); i++ {
      if rbGone(self.gone, i) {
        continue
      }
      k, v := self.ents[i].k, self.ents[i].v
      out = append(out, Tuple2[K, V]{k, v})
    }
    return out
  }

  #: (untyped) -> untyped
  def _lookup(k) = %x{
    var kk K
    u := rbUnbox(k)
    if x, ok := u.(K); ok {
      kk = x
    } else if x, ok := rbOptFrom[K](kk, u); ok {
      kk = x
    } else if _, untyped := any(&kk).(*any); !untyped || u != nil {
      return rbNoKey
    }
    v, found := self.rbGet(kk)
    if !found {
      return rbNoKey
    }
    return rbElem(v)
  }

  # Hash#[] by a key held untyped, its default included: what dig, gsub with a Hash and format's %{name} read through
  # (rbHashDefAt). A key that cannot be one of its keys has the default value; the default proc takes a K.
  #: (untyped) -> untyped
  def _value_at(k) = %x{
    var kk K
    u := rbUnbox(k)
    if x, ok := u.(K); ok {
      kk = x
    } else if x, ok := rbOptFrom[K](kk, u); ok {
      kk = x
    } else if _, untyped := any(&kk).(*any); !untyped || u != nil {
      if self.hasDef {
        return rbElem(self.defVal)
      }
      return nil
    }
    if v, ok := rbHashLookup(self, kk); ok {
      return rbElem(v)
    }
    return nil
  }

  #: (untyped) -> bool
  def _has(k) = %x{
    if rbNoKeyFor[K](k) {
      return false
    }
    _, ok := self.rbGet(rbAs[K](k, "key"))
    return Boolean(ok)
  }

  #: (untyped) -> untyped
  def _get(k) = %x{
    if rbNoKeyFor[K](k) {
      return nil
    }
    v, _ := self.rbGet(rbAs[K](k, "key"))
    return rbElem(v)
  }

  #: (untyped, untyped) -> void
  def _store(k, v) = %x{ Hash_Op_idxSet(self, rbAs[K](k, "key"), rbAs[V](v, "value")) }

  #: (untyped) -> void
  def _delete(k) = %x{
    if !rbNoKeyFor[K](k) {
      Hash_Delete(self, rbAs[K](k, "key"))
    }
  }

  #: () -> untyped
  def _make = %x{ return NewHash[K, V]() }

  # dup with the default and default_proc, for a dynamic merge.
  #: () -> untyped
  def _dup = __dup_copy

  # This Hash as an untyped one when it cannot hold k => v, for a dynamic merge, whose result is a new Hash of anything; else nil. One with a
  # default proc keeps its types: the proc takes the typed Hash.
  #: (untyped, untyped) -> untyped
  def _widened(k, v) = %x{
    if self.defProc != nil || rbFits[K](k) && rbFits[V](v) {
      return nil
    }
    out := self._ToAny()
    if self.hasDef {
      out.defVal, out.hasDef = rbElem(self.defVal), true
    }
    return out
  }

  # Blockless forms (decision 12's `__<name>_enum`): an Enumerator that answers size, to_a and inspect (Enumerator::Pending).
  #: () -> Enumerator::Pending[[K, V]]
  def __select_enum = Enumerator::Pending.new(self, "select", to_a, true)

  #: () -> Enumerator::Pending[[K, V]]
  def __filter_enum = Enumerator::Pending.new(self, "filter", to_a, true)

  #: () -> Enumerator::Pending[[K, V]]
  def __reject_enum = Enumerator::Pending.new(self, "reject", to_a, true)

  #: () -> Enumerator::Pending[[K, V]]
  def __select_bang_enum = Enumerator::Pending.new(self, "select!", to_a, true)

  #: () -> Enumerator::Pending[[K, V]]
  def __filter_bang_enum = Enumerator::Pending.new(self, "filter!", to_a, true)

  #: () -> Enumerator::Pending[[K, V]]
  def __reject_bang_enum = Enumerator::Pending.new(self, "reject!", to_a, true)

  #: () -> Enumerator::Pending[[K, V]]
  def __keep_if_enum = Enumerator::Pending.new(self, "keep_if", to_a, true)

  #: () -> Enumerator::Pending[[K, V]]
  def __delete_if_enum = Enumerator::Pending.new(self, "delete_if", to_a, true)

  #: () -> Enumerator::Pending[V]
  def __transform_values_enum = Enumerator::Pending.new(self, "transform_values", values, true)

  #: () -> Enumerator::Pending[V]
  def __transform_values_bang_enum = Enumerator::Pending.new(self, "transform_values!", values, true)

  #: () -> Enumerator::Pending[K]
  def __transform_keys_enum = Enumerator::Pending.new(self, "transform_keys", keys, true)

  #: () -> Enumerator::Pending[K]
  def __transform_keys_bang_enum = Enumerator::Pending.new(self, "transform_keys!", keys, true)

  #: () -> Hash[untyped, untyped]
  def _to_any = %x{
    if same, ok := any(self).(*Hash[any, any]); ok {
      return same
    }
    out := NewHash[any, any]()
    for i := int(self.head); i < len(self.ents); i++ {
      if rbGone(self.gone, i) {
        continue
      }
      k, v := self.ents[i].k, self.ents[i].v
      Hash_Op_idxSet(out, rbAnyKey(k), rbElem(v))
    }
    return out
  }

  # The flag is on the object; every mutator above checks it first (decision 96).
  #: () -> self
  def freeze = %x{
    self.frozen.Store(true)
    return self
  }

  #: () -> bool
  def frozen? = %x{ Boolean(self.frozen.Load()) }

  #: () -> [K, V]?
  def shift = %x{
    self.rbCheckFrozen()
    i := rbHashFirst(self)
    if i < 0 {
      return nil
    }
    pair := Tuple2[K, V]{self.ents[i].k, self.ents[i].v}
    rbHashDropAt(self, i)
    return &pair
  }

  #: (K) -> [K, V]?
  def assoc(k) = key?(k) ? [k, fetch(k)] : nil

  #: (untyped) -> [K, V]?
  def rassoc(value)
    each { |k, v| return [k, v] if v == value }
    nil
  end

  #: (Hash[K, V]) -> self
  def replace(other)
    __check_frozen
    raise "can't replace hash during iteration" if __iterating?

    pairs = other.to_a
    clear
    pairs.each { |k, v| self[k] = v }
    __copy_default(other)
    self
  end

  # MRI's replace and compact carry the default value or proc over.
  #: (Hash[K, V]) -> void
  def __copy_default(other) = %x{
    self.defProc, self.hasDef, self.defVal = other.defProc, other.hasDef, other.defVal
  }

  # MRI's ArgumentError for the keywords a Proc literal was called with (this Hash): one of required is missing, or, unless optional is nil
  # (the literal takes `**rest`), one is not known.
  #: (Array[Symbol], Array[Symbol]?) -> void
  def __check_keywords(required, optional)
    missing = required.reject { |k| __key_any?(k) }
    raise ArgumentError, "missing keyword#{"s" if missing.size > 1}: #{missing.map(&:inspect).join(", ")}" unless missing.empty?
    return if optional.nil?

    known = required + optional
    unknown = keys.reject { |k| known.any? { |s| s == k } }
    raise ArgumentError, "unknown keyword#{"s" if unknown.size > 1}: #{unknown.map(&:inspect).join(", ")}" unless unknown.empty?
  end

  #: (untyped) -> bool
  def __key_any?(k) = _has(k)

  #: () -> void
  def __check_frozen = %x{ self.rbCheckFrozen() }

  #: () -> bool
  def __iterating? = %x{ Boolean(self.iter > 0) }

  #: () -> self
  def to_hash = self

  # A Hash (or a subclass's object) itself, else nil; an object's to_hash is called (untyped return as Array.try_convert).
  # @dynamic
  #: (untyped) -> untyped
  def self.try_convert(obj)
    h = __try_hash(obj)
    return h unless h.nil?
    return nil unless obj.respond_to?(:to_hash)

    r = obj.to_hash
    return nil if r.nil?

    h = __try_hash(r)
    raise TypeError, "can't convert #{obj.class} to Hash (#{obj.class}#to_hash gives #{r.class})" if h.nil?

    h
  end

  #: (untyped) -> untyped
  def self.__try_hash(obj) = %x{
    if _, ok := rbUnbox(obj).(Hash_Any); ok {
      return obj // itself: a subclass's object, or one the caller changes
    }
    return nil
  }

  #: (K, *untyped) -> untyped
  def dig(k, *rest) = %x{ return rbDig(self, append([]any{k}, rest_...)) }

  #: (?Integer) -> Array[untyped]
  def flatten(depth = 1)
    out = [] #: Array[untyped]
    each do |k, v|
      if depth == 0
        out << [k, v]
      else
        out << k
        out << v
      end
    end
    return out if depth == 0 || depth == 1

    out.flatten(depth < 0 ? -1 : depth - 1)
  end

  # Without the nil values. V keeps its type: a Hash[K, V?] result is still V?, though it holds no nil.
  #: () -> Hash[K, V]
  def compact
    out = {} #: Hash[K, V]
    each { |k, v| out[k] = v unless v.nil? }
    out.__copy_default(self)
    out
  end

  #: () -> Hash[K, V]?
  def compact!
    n = size
    delete_if { |_k, v| v.nil? }
    size == n ? nil : self
  end
end
