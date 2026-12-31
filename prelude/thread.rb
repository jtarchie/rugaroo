# rbs_inline: enabled

# @go_type struct { done chan struct{}; err any; val any; aborting atomic.Bool; quiet atomic.Bool; name atomic.Pointer[String]; loc rbCallerFrames; locals sync.Map; fiddleErrno atomic.Int64; tvars sync.Map; group atomic.Pointer[ThreadGroup]; catches []any; pid int; errinfo atomic.Pointer[any]; prio atomic.Int64 }
class Thread < Object
  #: () -> self
  def dup = raise(TypeError, "allocator undefined for Thread")

  #: (?freeze: bool?) -> self
  def clone(freeze: nil) = dup

  # The block's value is kept for #value, untyped: Thread is not generic.
  #: () { () -> untyped } -> Thread
  def self.new = %x{ return rbThreadRun(func() any { return blk() }) }

  # A subclass's new, or its initialize's `super { ... }`, starts the thread on the subclass's own embedded Thread
  # (decision 239); Thread.new itself does not come here.
  # ponytail: a zsuper's arguments are accepted, not passed to the block; a block taking them is a compile error
  #: (*untyped) ?{ () -> untyped } -> void
  def initialize(*_args) = %x{
    if blk == nil {
      panic(NewThreadError(Ref(String("must be called with a block"))))
    }
    rbThreadStart(self, func() any { return blk() })
  }

  # Runs the block: rugaroo raises no asynchronous interrupt for the mask to defer (decision 233).
  # @rbs [T] (untyped) { () -> T } -> T
  def self.handle_interrupt(_mask) = yield

  # @rbs [A] (A) { (A) -> untyped } -> Thread
  def self.__new_1(a) = %x{ return rbThreadRun(func() any { return blk(a) }) }

  # @rbs [A, B] (A, B) { (A, B) -> untyped } -> Thread
  def self.__new_2(a, b) = %x{ return rbThreadRun(func() any { return blk(a, b) }) }

  # @rbs [A, B, C] (A, B, C) { (A, B, C) -> untyped } -> Thread
  def self.__new_3(a, b, c) = %x{ return rbThreadRun(func() any { return blk(a, b, c) }) }

  #: () { () -> untyped } -> Thread
  def self.start = %x{ return rbThreadRun(func() any { return blk() }) }

  # @rbs [A] (A) { (A) -> untyped } -> Thread
  def self.__start_1(a) = %x{ return rbThreadRun(func() any { return blk(a) }) }

  # Process.detach's thread answers pid (MRI's is a Process::Waiter); any other thread has no such method (decision 241).
  #: () -> Integer
  def pid = %x{
    if self.pid == 0 {
      panic(rbNoMethod("pid", self, false))
    }
    return Integer(self.pid)
  }

  #: (Integer) -> void
  def __set_pid(pid) = %x{ self.pid = int(pid) }

  # The Thread this goroutine runs (decision 104); main for the main goroutine and a ractor's own, as MRI's per-ractor main thread.
  #: () -> Thread
  def self.current = %x{ return rbCurrentThread() }

  #: () -> Array[Thread]
  def self.list = %x{ return rbThreadList() }

  #: () -> nil
  def self.pass
    __gosched
    nil
  end

  #: () -> void
  def self.__gosched = %x{ runtime.Gosched() }

  #: () -> Thread
  def self.main = %x{ return rbMainThread }

  # Joining yourself is MRI's ThreadError, where a bare channel read would wait forever.
  #: () -> self
  def join = %x{
    self.notSelf()
    select {
    case <-self.done:
    case <-rbInterruptC(): // Ctrl-C (decision 60)
      rbTakeInterrupt()
      <-self.done
    }
    if self.err != nil {
      panic(self.err)
    }
    return self
  }

  # nil on timeout, self once the thread finishes within it; a nil timeout waits as join does (Homebrew's
  # `wait_thr.join(Utils::Timer.remaining(end_time))`).
  #: (Float?) -> Thread?
  def __join_1(timeout) = %x{
    if !timeout.ok {
      r := self.Join()
      return &r
    }
    self.notSelf()
    timer := time.After(time.Duration(math.Round(float64(timeout.v) * 1e9)))
    select {
    case <-self.done:
    default: // a finished thread wins even if the timer has fired by now: select picks among ready cases at random
      select {
      case <-self.done:
      case <-timer:
        return nil
      }
    }
    if self.err != nil {
      panic(self.err)
    }
    return &self
  }

  # Blocks and re-raises like join, then answers the block's value.
  #: () -> untyped
  def value = %x{
    self.notSelf()
    select {
    case <-self.done:
    case <-rbInterruptC(): // Ctrl-C (decision 60)
      rbTakeInterrupt()
      <-self.done
    }
    if self.err != nil {
      panic(self.err)
    }
    return self.val
  }

  # Fiber-local variables (decision 108): a Symbol or String key, any value; a missing key is nil.
  #: (untyped) -> untyped
  def [](key) = %x{
    v, _ := self.locals.Load(rbThreadKey(key))
    return v
  }

  #: (untyped, untyped) -> untyped
  def []=(key, val)
    %x{
    self.rbFrozenGuard(NewFrozenError(Ref(String("can't modify frozen thread locals"))))
    if val == nil {
      self.locals.Delete(rbThreadKey(key))
    } else {
      self.locals.Store(rbThreadKey(key), val)
    }
    self.fiddleErrno.Store(0)
    return val
    }
  end

  #: (untyped) -> bool
  def key?(key) = %x{
    _, ok := self.locals.Load(rbThreadKey(key))
    return Boolean(ok)
  }

  #: () -> Array[Symbol]
  def keys = %x{ return rbThreadKeys(&self.locals) }

  #: (untyped) -> untyped
  def thread_variable_get(key) = %x{
    v, _ := self.tvars.Load(rbThreadKey(key))
    return v
  }

  #: (untyped, untyped) -> untyped
  def thread_variable_set(key, val) = %x{
    self.rbFrozenGuard(NewFrozenError(Ref(String("can't modify frozen thread locals"))))
    if val == nil {
      self.tvars.Delete(rbThreadKey(key))
    } else {
      self.tvars.Store(rbThreadKey(key), val)
    }
    return val
  }

  #: (untyped) -> bool
  def thread_variable?(key) = %x{
    _, ok := self.tvars.Load(rbThreadKey(key))
    return Boolean(ok)
  }

  #: () -> Array[Symbol]
  def thread_variables = %x{ return rbThreadKeys(&self.tvars) }

  # Whether a raise that ends this thread is printed to stderr; join and value re-raise it either way.
  #: () -> bool
  def report_on_exception = %x{ Boolean(!self.quiet.Load()) }

  #: (bool) -> bool
  def report_on_exception=(on)
    %x{
    self.quiet.Store(!bool(on))
    return on}
  end

  #: () -> String?
  def name = %x{
    p := self.name.Load()
    if p == nil {
      return nil
    }
    return p
  }

  #: (String) -> String
  def name=(n)
    %x{
    if strings.IndexByte(string(n), 0) >= 0 {
      panic(NewArgumentError(Ref(String("string contains null byte"))))
    }
    self.name.Store(&n)
    return n}
  end

  #: () -> Integer
  def priority = %x{ return Integer(self.prio.Load()) }

  # Kept within -3..3 as MRI does; Go's scheduler has no priorities, so it is only remembered.
  #: (Integer) -> Integer
  def priority=(n)
    %x{
    self.prio.Store(min(max(int64(n), -3), 3))
    return n}
  end

  # MRI's `#<Thread:0x... file:line status>`: the call site that made it (main has none), and run/aborting/dead; no "sleep" (decision 45).
  #: () -> String
  def inspect = %x{
    status := "run"
    select {
    case <-self.done:
      status = "dead"
    default:
      if self.aborting.Load() {
        status = "aborting"
      }
    }
    loc := self.loc.loc(0)
    if loc == "" {
      return String(fmt.Sprintf("#<Thread:%p %s>", self, status))
    }
    return String(fmt.Sprintf("#<Thread:%p %s %s>", self, loc, status))
  }

  # "run", "aborting", false (finished) or nil (unhandled exception); MRI's "sleep" is not reported (decision 45).
  #: () -> untyped
  def status = %x{
    select {
    case <-self.done:
      if self.err != nil {
        return nil
      }
      return Boolean(false)
    default:
    }
    if self.aborting.Load() {
      return String("aborting")
    }
    return String("run")
  }

  #: () -> ThreadGroup
  def group = %x{ return self.threadGroup() }

  # Raises exc in this thread: at once in the current one, as MRI. ponytail: another thread is not interrupted (a
  # goroutine cannot be), so it runs on, as Homebrew's line thread does until its pipe closes (decision 257); deliver
  # at its next blocking call to fix.
  #: (untyped, ?String?) -> nil
  def raise(exc, msg = nil)
    return unless __current?

    msg ? Kernel.raise(exc, msg) : Kernel.raise(exc)
  end

  #: () -> bool
  def __current? = %x{ return Boolean(any(self) == any(rbCurrentThread())) }

  #: () -> bool
  def alive? = %x{
    select {
    case <-self.done:
      return false
    default:
      return true
    }
  }
end

# A group is a mark on each Thread; list filters Thread.list by it (decision 132).
# @go_type struct { enclosed atomic.Bool }
class ThreadGroup < Object
  #: () -> ThreadGroup
  def self.new = %x{ return &ThreadGroup{} }

  #: () -> ThreadGroup
  def dup = ThreadGroup.new

  # What Kernel#clone copies with.
  #: () -> untyped
  def _dup = dup

  #: () -> ThreadGroup
  def self.__default = %x{ return rbThreadGroupDefault }

  #: (Thread) -> self
  def add(thread) = %x{
    self.rbFrozenGuard(NewThreadError(Ref(String("can't move to the frozen thread group"))))
    rbThreadGroupAdd(self, thread)
    return self
  }

  #: () -> Array[Thread]
  def list = %x{ return rbThreadGroupList(self) }

  #: () -> self
  def enclose = %x{
    self.enclosed.Store(true)
    return self
  }

  #: () -> bool
  def enclosed? = %x{ return Boolean(self.enclosed.Load()) }

  #: () -> String
  def inspect = %x{ return String(fmt.Sprintf("#<ThreadGroup:%p>", self)) }

  Default = __default #: ThreadGroup
end

# MRI's names for the thread primitives, which rugaroo keeps top-level (decision 203's class aliases).
class Thread
  Mutex = ::Mutex
  Queue = ::Queue
  SizedQueue = ::SizedQueue
  ConditionVariable = ::ConditionVariable
end
