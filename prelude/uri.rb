# prelude/uri.rb
# rbs_inline: enabled

require_relative "ipaddr"
#
# URI.parse/join and the www-form corner (URI.encode_www_form and friends).

module URI
  class Error < StandardError; end
  class InvalidURIError < Error; end
  class InvalidComponentError < Error; end
  class BadURIError < Error; end

  # @frozen_writes
  class Generic < Object
    include URI

    #: (String?, String?, String?, Integer?, String, String?, String?) -> void
    def initialize(scheme, userinfo, host, port, path, query, fragment)
      @scheme = scheme
      @userinfo = userinfo
      @host = host
      @port = port
      @path = path
      @query = query
      @fragment = fragment
    end

    attr_reader :scheme #: String?
    attr_reader :host #: String?
    attr_reader :port #: Integer?
    attr_reader :path #: String
    attr_reader :query #: String?
    attr_reader :fragment #: String?
    attr_reader :userinfo #: String?

    #: () -> String?
    def user
      ui = @userinfo
      return nil unless ui

      ui.split(":", 2)[0]
    end

    #: () -> String?
    def password
      ui = @userinfo
      return nil unless ui

      parts = ui.split(":", 2)
      return nil if parts.length < 2

      parts[1]
    end

    #: (String?) -> String?
    def scheme=(v)
      __check(v, /\A[A-Za-z][A-Za-z0-9+\-.]*\z/, "bad component(expected scheme component): #{v}")
      @scheme = v&.downcase
    end

    # nil leaves the userinfo as it is, as MRI's does; `user = nil` removes it.
    #: (String?) -> String?
    def userinfo=(v)
      return nil if v.nil?

      __check(v, /\A(?:%\h\h|[!$&-.0-9:;=A-Z_a-z~])*\z/, "bad component(expected userinfo component or user component): #{v}")
      @userinfo = v
    end

    #: (String?) -> String?
    def user=(v)
      @userinfo = nil if v.nil?
      self.userinfo = v
    end

    #: (String?) -> String?
    def password=(v)
      u = user
      raise InvalidURIError, "password component depends user component" if v && u.nil?

      __check(v, /\A(?:%\h\h|[!$&-.0-9:;=A-Z_a-z~])*\z/, "bad password component")
      @userinfo = v ? "#{u}:#{v}" : u
    end

    # A new host or port drops the userinfo, so that a password never goes to another server.
    #: (String?) -> String?
    def host=(v)
      __check(v, /\A(?:\[[0-9A-Fa-f:.]+\]|(?:%\h\h|[!$&-.0-9;=A-Z_a-z~])*)\z/, "bad component(expected host component): #{v}")
      @host = v
      @userinfo = nil
      v
    end

    # The host without an IPv6 address's brackets.
    #: () -> String?
    def hostname
      h = @host
      return h if h.nil? || !h.start_with?("[") || !h.end_with?("]")

      h[1..-2]
    end

    #: (String?) -> String?
    def hostname=(v)
      self.host = v && !v.start_with?("[") && v.include?(":") ? "[#{v}]" : v
    end

    #: ((Integer | String)?) -> (Integer | String)?
    def port=(v)
      if v.is_a?(String)
        __check(v, /\A[0-9]*\z/, "bad component(expected port component): #{v.inspect}")
        @port = v.empty? ? nil : v.to_i
      else
        @port = v
      end
      @userinfo = nil
      v
    end

    #: (String) -> String
    def path=(v)
      if @scheme && @scheme != "ftp"
        __check(v, %r{\A(?:/(?:%\h\h|[!$&-.0-9:;=@A-Z_a-z~/])*)?\z}, "bad component(expected absolute path component): #{v}")
      else
        __check(v, %r{\A(?:/(?:%\h\h|[!$&-.0-9:;=@A-Z_a-z~/])*|(?:%\h\h|[!$&-.0-9;=@A-Z_a-z~])*(?:/(?:%\h\h|[!$&-.0-9:;=@A-Z_a-z~/])*)?)\z}, "bad component(expected relative path component): #{v}")
      end
      @path = v
    end

    #: (String?) -> String?
    def query=(v)
      if v && (m = v.match(/(%\H\H)/))
        raise InvalidURIError, "invalid percent escape: #{m[1]}"
      end
      @query = v && __component(v, false)
    end

    #: (String?) -> String?
    def fragment=(v)
      @fragment = v && __component(v, true)
    end

    #: (String?, Regexp, String) -> void
    def __check(v, re, msg)
      raise InvalidComponentError, msg if v && !v.match?(re)
    end

    # MRI's escaping of a query or fragment: tab and newlines dropped, a byte the component cannot hold as %XX.
    #: (String, bool) -> String
    def __component(v, fragment) = %x{ String(rbURIComponent(string(v), bool(fragment))) }

    #: () -> bool
    def absolute? = !@scheme.nil?

    #: () -> bool
    def relative? = @scheme.nil?

    # The proxy the environment names for this URI (`http_proxy`, `https_proxy`, `no_proxy`), or nil.
    # @dynamic
    #: (?untyped env) -> Generic?
    def find_proxy(env = nil)
      sch = @scheme
      raise BadURIError, "relative URI: #{self}" if sch.nil?

      vars = env.nil? ? ENV.to_h : env.to_h #: Hash[String, String]
      proxy = __proxy_var("#{sch.downcase}_proxy", vars)
      return nil if proxy.nil? || proxy.empty?

      h = hostname
      addr = h && __address(h)
      return nil if addr && (addr.start_with?("127.") || addr == "::1")

      skip = vars["no_proxy"] || vars["NO_PROXY"]
      return nil if h && skip && !Generic.use_proxy?(h, addr, @port, skip)

      URI.parse(proxy)
    end

    # HTTP_PROXY is what a CGI server makes of a request's Proxy header, so under one (REQUEST_METHOD is set) only the
    # lower-case name counts.
    #: (String, Hash[String, String]) -> String?
    def __proxy_var(name, vars)
      return vars[name] || vars[name.upcase] unless name == "http_proxy"
      return vars[name] || vars["CGI_HTTP_PROXY"] if vars.key?("REQUEST_METHOD")

      proxy = vars[name]
      return proxy if proxy

      proxy = vars["HTTP_PROXY"]
      warn "The environment variable HTTP_PROXY is discouraged.  Please use http_proxy instead." if proxy
      proxy
    end

    #: (String) -> String?
    def __address(host) = %x{
      addrs, err := net.DefaultResolver.LookupHost(context.Background(), string(host))
      if err != nil || len(addrs) == 0 {
        return nil
      }
      return Ref(String(addrs[0]))
    }

    # Whether hostname (at addr) is not one of no_proxy's hosts, domains or networks.
    #: (String, String?, Integer?, String) -> bool
    def self.use_proxy?(hostname, addr, port, no_proxy)
      dotted = ".#{hostname.downcase}"
      no_proxy.split(/[,\s]+/).each do |entry|
        host, only = entry.downcase.split(":", 2)
        next if host.nil? || host.empty? || (only && only.to_i != port)
        return false if host.start_with?(".") ? hostname.downcase.end_with?(host) : dotted.end_with?(".#{host}")
        return false if addr && __covers?(host, addr)
      end
      true
    end

    #: (String, String) -> bool
    def self.__covers?(network, addr)
      IPAddr.new(network).include?(IPAddr.new(addr))
    rescue IPAddr::Error
      false
    end

    #: () -> String
    def request_uri
      p = @path.empty? ? "/" : @path
      q = @query
      q ? "#{p}?#{q}" : p
    end

    #: () -> String
    def to_s = %x{
      scheme, hasScheme := rbOptStr(self.Scheme())
      userinfo, hasUserinfo := rbOptStr(self.Userinfo())
      host, hasHost := rbOptStr(self.Host())
      port, hasPort := rbOptInt(rbOptToPtr(self.Port()))
      query, hasQuery := rbOptStr(self.Query())
      fragment, hasFragment := rbOptStr(self.Fragment())
      return String(rbURIString(hasScheme, scheme, hasUserinfo, userinfo, hasHost, host, hasPort, port, string(self.Path()), hasQuery, query, hasFragment, fragment))
    }

    #: (String) -> Generic
    def merge(rel) = %x{
      scheme, hasScheme := rbOptStr(self.Scheme())
      userinfo, hasUserinfo := rbOptStr(self.Userinfo())
      host, hasHost := rbOptStr(self.Host())
      port, hasPort := rbOptInt(rbOptToPtr(self.Port()))
      query, hasQuery := rbOptStr(self.Query())
      fragment, hasFragment := rbOptStr(self.Fragment())
      base := rbURIString(hasScheme, scheme, hasUserinfo, userinfo, hasHost, host, hasPort, port, string(self.Path()), hasQuery, query, hasFragment, fragment)
      raw, err := rbURIMerge(base, string(rel))
      if err != nil {
        panic(NewURI_InvalidURIError(Ref(String(err.Error()))))
      }
      return rbURIFromRaw(raw)
    }

    #: (String) -> Generic
    def +(rel) = merge(rel)

    # Two URIs of one class whose parts are the same, a scheme and host in any case and an empty path being "/".
    #: (untyped) -> bool
    def ==(other)
      return true if equal?(other)
      return false unless other.is_a?(Generic) && other.class == self.class

      path = @path.empty? ? "/" : @path
      other_path = other.path.empty? ? "/" : other.path
      path == other_path && @scheme&.downcase == other.scheme&.downcase && @host&.downcase == other.host&.downcase && __same_rest?(other)
    end

    # The parts as they are written, for a Hash key and uniq.
    #: (untyped) -> bool
    def eql?(other)
      return true if equal?(other)
      return false unless other.is_a?(Generic) && other.class == self.class

      @path == other.path && @scheme == other.scheme && @host == other.host && __same_rest?(other)
    end

    #: (Generic) -> bool
    def __same_rest?(other) = @userinfo == other.userinfo && @port == other.port && @query == other.query && @fragment == other.fragment

    #: () -> Integer
    def hash = to_s.hash

    #: () -> String
    def inspect = "#<#{__class_name} #{to_s}>"
  end

  class HTTP < Generic; end
  class HTTPS < HTTP; end

  # The escape/unescape half of MRI's URI parsers, which Rack::Utils reaches through URI::RFC2396_PARSER.
  class RFC2396_Parser
    #: (String) -> Generic
    def parse(str) = URI.parse(str)

    # With schemes, only a URI of one of them, whatever its case (MRI's lookahead in front of the same pattern).
    #: (?Array[String]? schemes) -> Regexp
    def make_regexp(schemes = nil)
      return __make_regexp("") if schemes.nil?

      __make_regexp("(?=(?i:#{schemes.map { |s| Regexp.escape(s) }.join("|")}):)")
    end

    #: (String) -> Regexp
    def __make_regexp(lead) = %x{
      _ = rxAltReady // the pattern's (?!//) needs the regexp2 engine (decision 242)
      return rbRegexpLenient("(?m)", string(lead)+rbURIAbsRefSrc, "x")
    }

    # The patterns this parser itself escapes by; MRI's hash also has the URI's parts (`:HOST`, `:QUERY`).
    #: () -> Hash[Symbol, Regexp]
    def regexp = { ESCAPED: /%[a-fA-F\d]{2}/, UNSAFE: /[^\-_.!~*'()a-zA-Z\d;\/?:@&=+$,\[\]]/ }

    #: (String, ?(Regexp | String)? unsafe) -> String
    def escape(str, unsafe = nil)
      return __escape(str) if unsafe.nil?

      re = unsafe.is_a?(Regexp) ? unsafe : Regexp.new("[#{Regexp.escape(unsafe)}]")
      str.gsub(re) { |s| s.bytes.map { |b| format("%%%02X", b) }.join }
    end

    #: (String) -> String
    def __escape(str) = %x{ String(rbURIEscape(string(str))) }

    #: (String) -> String
    def unescape(str) = %x{ String(rbURIUnescape(string(str))) }
  end

  class RFC3986_Parser
    #: (String) -> Generic
    def parse(str) = URI.parse(str)

    # With schemes, only a URI of one of them, whatever its case (MRI's lookahead in front of the same pattern).
    #: (?Array[String]? schemes) -> Regexp
    def make_regexp(schemes = nil)
      return __make_regexp("") if schemes.nil?

      __make_regexp("(?=(?i:#{schemes.map { |s| Regexp.escape(s) }.join("|")}):)")
    end

    #: (String) -> Regexp
    def __make_regexp(lead) = %x{
      _ = rxAltReady // the pattern's (?!//) needs the regexp2 engine (decision 242)
      return rbRegexpLenient("(?m)", string(lead)+rbURIAbsRefSrc, "x")
    }

    #: (String) -> String
    def escape(str) = %x{ String(rbURIEscape(string(str))) }

    #: (String) -> String
    def unescape(str) = %x{ String(rbURIUnescape(string(str))) }
  end

  Parser = RFC3986_Parser
  RFC2396_PARSER = RFC2396_Parser.new
  RFC3986_PARSER = RFC3986_Parser.new
  DEFAULT_PARSER = RFC3986_PARSER

  #: (String) -> Generic
  def self.parse(str) = %x{
    raw, err := rbURIParse(string(str))
    if err != nil {
      panic(NewURI_InvalidURIError(Ref(String(err.Error()))))
    }
    return rbURIFromRaw(raw)
  }

  #: (String, *String) -> Generic
  def self.join(base, *rest)
    result = parse(base)
    rest.each { |s| result = result.merge(s) }
    result
  end

  #: (Hash[String, String]) -> String
  def self.encode_www_form(form) = %x{
    parts := make([]string, 0, int(form.live))
    for k, hv := range rbHashPairs(form) {
      parts = append(parts, rbFormEscape(string(k))+"="+rbFormEscape(string(hv)))
    }
    return String(strings.Join(parts, "&"))
  }

  #: (String) -> String
  def self.encode_www_form_component(s) = %x{ String(rbFormEscape(string(s))) }

  # Strings are UTF-8 (decision 136), so the encoding rack passes is the only one there is.
  #: (String, ?Encoding) -> String
  def self.decode_www_form_component(s, _enc = Encoding::UTF_8) = %x{
    out, err := url.QueryUnescape(string(s))
    if err != nil {
      panic(NewArgumentError(Ref(String("invalid %-encoding (" + string(s) + ")"))))
    }
    return String(out)
  }

  #: (String) -> Array[[String, String]]
  def self.decode_www_form(s) = %x{
    out := NewArray[Tuple2[String, String]]()
    if len(s) == 0 {
      return out
    }
    for _, part := range strings.Split(string(s), "&") {
      k, v, _ := strings.Cut(part, "=")
      dk, err := url.QueryUnescape(k)
      if err != nil {
        panic(NewArgumentError(Ref(String("invalid %-encoding (" + string(s) + ")"))))
      }
      dv, err := url.QueryUnescape(v)
      if err != nil {
        panic(NewArgumentError(Ref(String("invalid %-encoding (" + string(s) + ")"))))
      }
      Array_Push(out, Tuple2[String, String]{String(dk), String(dv)})
    }
    return out
  }
end

module Kernel
  private

  #: (untyped) -> URI::Generic
  def URI(uri)
    return uri if uri.is_a?(URI::Generic)
    raise ArgumentError, "bad argument (expected URI object or URI string)" unless uri.is_a?(String)

    URI.parse(uri)
  end
end
