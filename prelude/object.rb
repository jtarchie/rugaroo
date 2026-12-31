# prelude/object.rb
# rbs_inline: enabled

#
# The root of the hierarchy: BasicObject, Kernel, Object, Comparable.

class BasicObject
  #: (untyped) -> bool
  def equal?(other) = %x{ Boolean(rbIdentical(self, other)) }

  #: (untyped) -> bool
  def ==(other) = %x{ Boolean(rbIdentical(self, other)) }

  #: (untyped) -> bool
  def !=(other) = %x{ !rbEq[any](self, other) }

  #: () -> bool
  def ! = false

  # BasicObject#__id__ is object_id (#199).
  #: () -> Integer
  def __id__ = %x{ return rbObjectID(self) }
end

module Kernel
  # @rbs [X] () { (self) -> X } -> X
  def then = yield(self)

  # @rbs [X] () { (self) -> X } -> X
  def yield_self = yield(self)

  #: () -> self
  def itself = self

  #: () -> nil
  def display = %x{ rbWriteOut(string(rbToS(self))) }

  #: () -> Array[Symbol]
  def instance_variables = %x{ return rbIvarNames(self) }

  #: (untyped) -> untyped
  def instance_variable_get(name) = %x{ return rbIvarGet(self, name) }

  #: (untyped, untyped) -> untyped
  def instance_variable_set(name, value) = %x{ return rbIvarSet(self, name, value) }

  #: (untyped) -> untyped
  def remove_instance_variable(name) = %x{ return rbIvarRemove(self, name) }

  #: (untyped) -> bool
  def instance_variable_defined?(name) = %x{ Boolean(rbIvarDefined(self, name)) }

  #: () { () -> void } -> void
  def loop
    while true
      yield
    end
  end

  #: () -> Enumerator[untyped]
  def __loop_enum = %x{
    return rbEnumOf(func(yield func(any) bool) {
      for yield(nil) {
      }
    }, any(self), "loop", nil, nil)
  }

  # @rbs [X] () { (self) -> X } -> self
  def tap
    yield(self)
    self
  end

  # A shallow copy (Object, struct classes; Array, String, Hash and Set have their own); immediates are themselves.
  #: () -> self
  def dup = %x{ return rbDup(self) }

  # clone's copy: the class's initialize_clone (decision 554).
  #: (bool?) -> self
  def __clone_copy(freeze) = %x{ return rbClone(self, freeze) }

  # dup keeping the frozen flag (freeze: false drops it). ponytail: no singleton methods to copy (none are made at run time).
  #: (?freeze: bool?) -> self
  def clone(freeze: nil)
    c = __clone_copy(freeze)
    c.freeze if (freeze || (freeze.nil? && frozen?)) && !c.equal?(self) # a class rugaroo cannot copy answers itself
    c
  end

  #: () -> String
  def to_s = %x{ rbObjToS(self) }

  # MRI's default inspect lists the ivars and never calls to_s.
  #: () -> String
  def inspect = %x{ rbObjInspect(self) }

  #: () -> bool
  def nil? = false

  # Heap objects by address, other values by hash: unique while alive, but not MRI's numbers.
  #: () -> Integer
  def object_id = %x{ return rbObjectID(self) }

  # Exact class, unlike is_a?: the generated class IDs are equal (decision 82).
  #: (Module) -> bool
  def instance_of?(klass) = %x{
    d := rbDescOf(klass)
    if sd := rbDescOf(self); sd != nil && d != nil { // a class object's class is Class (a module's Module), not the metaclass its ID names
      if sd.descKind == "module" {
        return Boolean(d.descID == (*Module)(nil)._ClassID())
      }
      return Boolean(d.descID == (*Class)(nil)._ClassID())
    }
    return Boolean(d != nil && d.descID >= 0 && rbRubyClassID(rbClassID(self)) == d.descID)
  }

  # Objects, Array, Hash and Struct values are mutable; frozen classes override. nil reaches here held untyped (NilClass has no Go type).
  # A struct object's flag is on its root struct (decision 221).
  #: () -> bool
  def frozen? = %x{
    if any(self) == nil {
      return true
    }
    if p := rbObjFrozenFlag(any(self)); p != nil {
      return Boolean(*p)
    }
    return Boolean(rbIsFrozen(any(self)))
  }

  # Each write of an instance variable of a class this may reach checks the flag (decision 221).
  #: () -> self
  def freeze = %x{
    if p := rbObjFrozenFlag(any(self)); p != nil {
      *p = true
    } else if f, ok := any(self).(rbFreezable); ok {
      f.rbSetFrozen()
    } else if rbIsProc(any(self)) {
      rbProcFreeze(any(self))
    }
    return self
  }

  # Seconds slept, rounded, as MRI returns them. The argument's class picks the overload (decision 12).
  #: (Float) -> Integer
  def sleep(secs) = %x{ return rbSleep(float64(secs)) }

  #: (Integer) -> Integer
  def __sleep_integer(secs) = %x{ return rbSleep(float64(secs)) }

  # No argument: forever, as MRI (nothing wakes it; Go reports a deadlock if no other goroutine runs).
  #: () -> Integer
  def __sleep_0 = %x{ rbSleepForever() }

  # A labelled break that carries a value (decision 91): throw unwinds to
  # the innermost catch with an identical tag, running ensures, passing
  # rescues. The thrown value's type is only known at the throw, so the
  # result is untyped.
  #: (?untyped) { (untyped) -> untyped } -> untyped
  def catch(tag = __fresh_object) = %x{ return rbCatch(tag, blk) }

  #: () -> untyped
  def __fresh_object = %x{ return &Object{} }

  #: (untyped, ?untyped) -> bot
  def throw(tag, value = nil) = %x{ rbThrowTag(tag, value) }

  # A Go program cannot fork (decision 233): reaching fork raises, where MRI forks. Homebrew's SystemCommand forks
  # only when Process.spawn failed. MRI's parent gets the child's pid.
  #: () { () -> untyped } -> Integer?
  def fork = raise(NotImplementedError, "fork() function is unimplemented on this machine")

  private

  # Kernel#raise as a method, for method(:raise) and send(:raise) (decision 141); a receiverless raise stays the
  # compiler's intrinsic.
  #: (?untyped, ?untyped) -> bot
  def raise(exc = nil, msg = nil)
    if exc.nil?
      raise
    elsif msg.nil?
      raise exc
    else
      raise exc, msg
    end
  end
  alias fail raise

  #: (?Integer) -> void
  def exit(status = 0) = raise(SystemExit.new(status))

  # Kernel#exit! skips at_exit handlers and doesn't flush stdout.
  #: (?Integer) -> void
  def __exit_bang(status = 0) = %x{ os.Exit(int(status)) }

  # For at_exit handlers, in place of `$!`: true unless an uncaught exception or a failing exit is pending.
  #: () -> bool
  def __exit_status_ok? = %x{ return Boolean(rbExitStatusNow.Load() == 0) }

  # Handlers run LIFO after main, exit or an uncaught exception (rbTopRecover).
  #: () { () -> void } -> ^() -> void
  def at_exit = %x{
    rbAtExitPush(blk)
    return Ref(blk)
  }

  #: (*untyped) -> nil
  def puts(*args)
    return __write("\n") if args.empty?

    args.each do |a|
      case a
      when nil then __write("\n")
      when Array then a.each { |e| puts(e) }
      else
        s = a.to_s
        __write(s.end_with?("\n") ? s : s + "\n")
      end
    end
    nil
  end

  # `p x` as a statement. Where its value is read the compiler answers the argument(s), as MRI does (decision 38).
  #: (*untyped) -> nil
  def p(*args)
    args.each { |a| __write(a.inspect + "\n") }
    nil
  end

  # p(*xs) and p(k: v) whose value is read: only the run knows how many it prints.
  #: (*untyped) -> untyped
  def __printed(*args)
    args.each { |a| __write(a.inspect + "\n") }
    args.size > 1 ? args : args[0]
  end

  # `p bin`: a binary String's inspect (decision 352).
  #: (String?) -> nil
  def __bin_p(s)
    __write((s ? s.__bin_inspect : "nil") + "\n")
    nil
  end

  #: (String, *untyped) -> String
  def format(fmt, *args) = %x{ String(rbFormat(string(fmt), rest_)) }

  #: (String, *untyped) -> String
  def sprintf(fmt, *args) = %x{ String(rbFormat(string(fmt), rest_)) }

  # printf(io, fmt, *args) writes to io, as MRI's does when the first
  # argument is not a String.
  # @dynamic
  #: (untyped, *untyped) -> nil
  def printf(fmt, *args)
    if fmt.is_a?(String)
      __write(format(fmt, *args))
    else
      fmt.write(format(args.shift.to_s, *args))
    end
    nil
  end

  #: (*untyped) -> nil
  def print(*args)
    ofs = $, # joins the arguments, and $\ follows them, when the program set them (decision 414)
    first = true
    args.each do |a|
      __write(ofs) if ofs && !first
      first = false
      __write(a.to_s)
    end
    ors = $\
    __write(ors) if ors
    nil
  end

  #: (String) -> nil
  def __write(s) = %x{ rbWriteOut(string(s)) }

  # One byte of an Integer (its low 8 bits), or a String's first character.
  #: (Integer) -> Integer
  def putc(c)
    __write((c & 0xff).chr)
    c
  end

  #: (String) -> String
  def __putc_string(s)
    __write(s[0] || "")
    s
  end

  #: () -> String
  def __class_name = %x{ String(rbClassName(self)) }
end

class Object < BasicObject
  include Kernel
end

module Comparable
  # Object#<=> under a comparison: the object itself is equal, and nothing else compares.
  #: (self) -> Integer
  def <=>(other) = %x{
    if rbIdentical(self, other) {
      return 0
    }
    panic(rbCmpErr(self, other))
  }

  # MRI's Comparable#==: the same object, or `<=>` answering 0 (nil is not equal). An includer's own == wins, as in
  # MRI; without this, a gem class with only <=> (parser's Source::Range) compared by identity, and rubocop's
  # `modifier_locations.include?(node.loc.keyword)` never matched.
  #: (untyped) -> bool
  def ==(other) = %x{
    if rbIdentical(self, other) {
      return true
    }
    o, ok := any(other).(Self)
    if !ok {
      if c, ok := any(self).(interface{ _CmpAny(any) Boolean }); ok { // its <=> given another class's object
        return c._CmpAny(other)
      }
      return false
    }
    if c, ok := any(self).(interface{ cmpNil(Self) rbOpt[Integer] }); ok { // a <=> that may answer nil: not equal
      r := c.cmpNil(o)
      return Boolean(r.ok && r.v == 0)
    }
    return self.Op_cmp(o) == 0
  }

  #: (self) -> bool
  def <(other) = (self <=> other) < 0

  #: (self) -> bool
  def <=(other) = (self <=> other) <= 0

  #: (self) -> bool
  def >(other) = (self <=> other) > 0

  #: (self) -> bool
  def >=(other) = (self <=> other) >= 0

  #: (self, self) -> bool
  def between?(lo, hi) = (self <=> lo) >= 0 && (self <=> hi) <= 0

  #: (self, self) -> self
  def clamp(lo, hi)
    raise ArgumentError, "min argument must be less than or equal to max argument" if (lo <=> hi) > 0
    return lo if (self <=> lo) < 0
    return hi if (self <=> hi) > 0

    self
  end

  # clamp(range), MRI's cmp_clamp: a beginless or endless range bounds one side; an exclusive end cannot clamp.
  #: (Range[self]) -> self
  def __clamp_1(r)
    lo_less = r.__beginless?
    hi_less = r.__endless?
    raise ArgumentError, "cannot clamp with an exclusive range" if r.exclude_end? && !hi_less

    raise ArgumentError, "min argument must be less than or equal to max argument" if !lo_less && !hi_less && (r.begin <=> r.end) > 0

    unless lo_less
      c = self <=> r.begin
      return self if c.zero?
      return r.begin if c.negative?
    end
    return r.end if !hi_less && (self <=> r.end) > 0

    self
  end
end
