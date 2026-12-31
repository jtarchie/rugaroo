# rbs_inline: enabled

# Delegation (decision 118). A method a Delegator subclass doesn't define is
# compiled to the same call on __getobj__: dynamic for SimpleDelegator,
# whose object is untyped, typed for DelegateClass(Foo), a class the
# compiler generates per Foo.
# @frozen_writes
class Delegator < Object
  # MRI's: a subclass keeps the object through its own __setobj__.
  #: (untyped) -> void
  def initialize(obj)
    __setobj__(obj)
  end

  #: () -> untyped
  def __getobj__ = raise(NotImplementedError, "need to define `__getobj__'")

  #: (untyped) -> untyped
  def __setobj__(_obj) = raise(NotImplementedError, "need to define `__setobj__'")

  # The object it stands for is frozen too, as MRI's.
  #: () -> self
  def freeze
    __freeze_obj(__getobj__)
    super
  end

  # Not a dynamic call: every program that loads Tempfile keeps Delegator.
  #: (untyped) -> void
  def __freeze_obj(obj) = %x{
    if s, ok := obj.(String); ok {
      rbStrFrozen(string(s), true)
      return
    }
    Kernel_Freeze[any](obj)
  }

  # @dynamic
  #: (untyped) -> bool
  def ==(other) = other.equal?(self) || __getobj__ == other

  # @dynamic
  #: (untyped) -> bool
  def !=(other) = !(self == other)

  # rbEql, not a dynamic eql? call: every program that loads Tempfile keeps Delegator, and a dispatcher with it
  #: (untyped) -> bool
  def eql?(other) = other.equal?(self) || __eql(other, __getobj__)

  #: (untyped, untyped) -> bool
  def __eql(a, b) = %x{ rbEql(a, b) }
end

# @frozen_writes
class SimpleDelegator < Delegator
  #: (untyped) -> void
  def initialize(obj)
    @delegate_sd_obj = obj
  end

  # MRI's copy stands for a copy of the object.
  #: (SimpleDelegator) -> void
  def initialize_dup(other)
    @delegate_sd_obj = __dup_obj(other.__getobj__)
  end

  #: (SimpleDelegator, ?freeze: bool?) -> void
  def initialize_clone(other, freeze: nil)
    @delegate_sd_obj = __clone_obj(other.__getobj__, freeze)
  end

  #: (untyped) -> untyped
  def __dup_obj(obj) = %x{ rbDup(obj) }

  #: (untyped, bool?) -> untyped
  def __clone_obj(obj, freeze) = %x{ Kernel_Clone[any](obj, freeze) }

  #: () -> untyped
  def __getobj__ = @delegate_sd_obj

  #: (untyped) -> untyped
  def __setobj__(obj)
    @delegate_sd_obj = obj
  end

  # @dynamic
  #: () -> String
  def to_s = __getobj__.to_s

  # @dynamic
  #: () -> String
  def inspect = __getobj__.inspect


  # @dynamic
  #: () -> Integer
  def hash = __getobj__.hash

  # @dynamic
  #: (Symbol, ?bool) -> bool
  def respond_to_missing?(name, include_private = false) = __getobj__.respond_to?(name)
end
