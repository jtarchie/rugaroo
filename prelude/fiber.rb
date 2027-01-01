# rbs_inline: enabled

class FiberError < StandardError; end

# A coroutine (iter.Pull): resume is next(), Fiber.yield is yield() (decisions 140, 403); values are untyped, as Ractor messages are.

# @go_type struct { thread *Thread; errinfo *any; blk func(any) any; next func() (any, bool); stop func(); yield func(any) bool; arg any; val any; err any; state rbFiberState; catches []any; blocking bool; storage *Hash[Symbol, any] }
class Fiber < Object
  # storage: true (the default) copies the current fiber's storage, nil starts empty, a Hash is copied (Symbol keys)
  #: (?blocking: bool, ?storage: untyped) { (untyped) -> untyped } -> Fiber
  def self.new(blocking: false, storage: true) = %x{
    f := &Fiber{blk: blk}
    if blocking {
      f.blocking = true
    }
    if b, ok := storage.(Boolean); ok && bool(b) {
      if cur := rbCurrentFiber().storage; cur != nil {
        f.storage, _ = (*Hash[Symbol, any])(nil).rbFrom(cur)
      }
    } else {
      f.storage = rbFiberStorageArg(storage)
    }
    return f
  }

  #: () -> bool
  def blocking? = %x{ Boolean(self.blocking) }

  # 1 when the current fiber is blocking, else false
  #: () -> untyped
  def self.blocking? = %x{
    if rbCurrentFiber().blocking {
      return Integer(1)
    }
    return Boolean(false)
  }

  #: () -> Hash[Symbol, untyped]
  def storage = %x{
    rbFiberOwnStorage(self)
    if self.storage == nil {
      return NewHash[Symbol, any]()
    }
    out, _ := (*Hash[Symbol, any])(nil).rbFrom(self.storage)
    return out
  }

  #: (untyped) -> untyped
  def storage=(h)
    %x{
    rbFiberOwnStorage(self)
    self.storage = rbFiberStorageArg(h)
    return h}
  end

  #: (untyped) -> untyped
  def self.[](key) = %x{
    st := rbCurrentFiber().storage
    k := rbFiberKey(key)
    if st == nil {
      return nil
    }
    if v, ok := st.rbGet(k); ok {
      return v
    }
    return nil
  }

  #: (untyped, untyped) -> untyped
  def self.[]=(key, value)
    %x{
    f := rbCurrentFiber()
    k := rbFiberKey(key)
    if f.storage == nil {
      f.storage = NewHash[Symbol, any]()
    }
    Hash_Op_idxSet(f.storage, k, value)
    return value}
  end

  #: (*untyped) -> untyped
  def resume(*args) = %x{ return self.resume(rest_) }

  #: (*untyped) -> untyped
  def self.yield(*vals) = %x{ return rbFiberYield(rest_) }

  #: () -> bool
  def alive? = %x{ Boolean(self.state != rbFiberDead) }

  #: () -> Fiber
  def self.current = %x{ return rbCurrentFiber() }

  #: () -> String
  def inspect = %x{ return String(fmt.Sprintf("#<Fiber:%p (%s)>", self, self.state)) }

  #: () -> String
  def to_s = inspect
end
