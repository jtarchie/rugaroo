# rbs_inline: enabled

require_relative "socket"

# IPAddr: IPv4/IPv6 + CIDR arithmetic over net/netip.Addr, masked to the network on construction like MRI (decision 69).

# @go_type struct { addr netip.Addr; bits int }
class IPAddr < Object
  include Comparable

  class Error < ArgumentError; end
  class AddressFamilyError < Error; end
  class InvalidAddressError < Error; end
  class InvalidPrefixError < InvalidAddressError; end

  #: (?String) -> IPAddr
  def self.new(addr = "::") = %x{
    a, bits, exc := rbIPAddrParse(string(addr))
    if exc != nil {
      panic(exc)
    }
    return &IPAddr{addr: a, bits: bits}
  }

  #: (untyped) -> IPAddr
  def mask(prefixlen) = %x{
    self.rbFrozenGuard() // MRI changes a clone, frozen too
    bits, exc := rbIPAddrMaskSpec(self.addr, prefixlen)
    if exc != nil {
      panic(exc)
    }
    return &IPAddr{addr: netip.PrefixFrom(self.addr, bits).Masked().Addr(), bits: bits}
  }

  #: (untyped) -> bool
  def include?(other) = %x{
    if other == nil { // MRI's nil.to_i: Rack::Protection asks about a request without a Host
      other = Integer(0)
    }
    o, bits, ok, exc := rbIPAddrCoerce(self.addr, other)
    if exc != nil {
      panic(exc)
    }
    if !ok || self.addr.Is4() != o.Is4() {
      return Boolean(false)
    }
    return Boolean(bits >= self.bits && netip.PrefixFrom(o, self.bits).Masked().Addr() == self.addr)
  }

  #: () -> IPAddr
  def succ = %x{
    self.rbFrozenGuard()
    next, overflow, ok := rbIPAddrSucc(self.addr)
    if !ok {
      panic(NewIPAddr_InvalidAddressError(Ref(String("invalid address: " + overflow))))
    }
    return &IPAddr{addr: next, bits: self.bits}
  }

  #: () -> IPAddr
  def network = %x{ return &IPAddr{addr: self.addr, bits: self.addr.BitLen()} }

  #: () -> IPAddr
  def broadcast = %x{ return &IPAddr{addr: rbIPAddrBroadcast(self.addr, self.bits), bits: self.addr.BitLen()} }

  #: () -> Range[IPAddr]
  def to_range = network..broadcast

  #: (IPAddr) -> Integer?
  def <=>(other) = %x{
    if self.addr.Is4() != other.addr.Is4() {
      return rbOpt[Integer]{}
    }
    return rbSome(Integer(self.addr.Compare(other.addr)))
  }

  #: (untyped) -> bool
  def ==(other) = %x{
    o, _, ok, _ := rbIPAddrCoerce(self.addr, other)
    return Boolean(ok && self.addr.Is4() == o.Is4() && self.addr.Compare(o) == 0)
  }

  #: (untyped) -> bool
  def eql?(other) = %x{
    o, ok := other.(*IPAddr)
    return Boolean(ok && o.addr == self.addr && o.bits == self.bits)
  }

  #: () -> Integer
  def hash = %x{ Integer(rbKeyHash(self.addr.String() + "/" + strconv.Itoa(self.bits))) }

  #: () -> String
  def to_s = %x{ String(self.addr.String()) }

  # to_s with every IPv6 group written out, four hex digits each.
  #: () -> String
  def to_string = %x{
    if self.addr.Is6() {
      return String(self.addr.StringExpanded())
    }
    return String(self.addr.String())
  }

  #: () -> String
  def inspect = %x{
    family := "IPv4"
    if self.addr.Is6() {
      family = "IPv6"
    }
    return String("#<IPAddr: " + family + ":" + rbIPAddrInspectAddr(self.addr) + "/" + rbIPAddrNetmask(self.addr, self.bits) + ">")
  }

  #: () -> bool
  def ipv4? = %x{ Boolean(self.addr.Is4()) }

  #: () -> bool
  def ipv6? = %x{ Boolean(self.addr.Is6()) }
end
