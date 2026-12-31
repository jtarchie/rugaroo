# `class Headers < Hash[K, V]` and `-> instance` from its class method.
module SigHdr
  class Headers < Hash
    KNOWN = { "a" => "b" }.freeze
    def self.[](*items)
      h = new
      items.each { |x| h.merge!(x) }
      h
    end
    def [](k) = super(k.downcase)
    def []=(k, v)
      super(k.downcase, v)
    end
  end
  class Resp
    DEFAULT = Headers[{ "x" => "y" }].freeze
    def initialize = @headers = default.dup
    def default = DEFAULT
    def headers = @headers
  end
end
