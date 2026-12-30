# prelude/net_http.rb
# rbs_inline: enabled

require_relative "zlib"
require_relative "securerandom"
require_relative "timeout"
require_relative "uri"
require_relative "socket"
require_relative "openssl_ssl"
#
# Net::HTTP's client on Go's net/http: no redirects, every status returned; open_timeout dials, read_timeout bounds the rest of the round trip.

module Net
  class OpenTimeout < Timeout::Error; end
  class ReadTimeout < Timeout::Error; end

  # A request built by hand (Net::HTTP::Get.new(path or URI), req["H"] = "v", req.body = ..., http.request(req)) instead of
  # the get/post/etc. convenience methods.
  class HTTPGenericRequest < Object
    # @dynamic
    #: (String, bool, bool, (String | URI::Generic), ?untyped) -> void
    def initialize(m, reqbody, resbody, uri_or_path, initheader = nil)
      @method = m
      @request_has_body = reqbody
      @response_has_body = resbody
      @path = uri_or_path.is_a?(URI::Generic) ? uri_or_path.request_uri : uri_or_path
      raise ArgumentError, "HTTP request path is empty" if @path.empty?

      @header = {} #: Hash[String, String]
      if initheader.is_a?(Hash)
        given = initheader #: Hash[untyped, untyped]
        given.each { |k, v| self[k.to_s] = v.to_s unless v.nil? }
      end
      @body = nil #: String?
      @body_stream = nil #: untyped
    end

    attr_reader :method #: String
    attr_reader :path #: String
    attr_reader :header #: Hash[String, String]
    attr_reader :body #: String?
    attr_reader :body_stream #: untyped

    #: () -> bool
    def request_body_permitted? = @request_has_body

    #: () -> bool
    def response_body_permitted? = @response_has_body

    #: (String) -> String?
    def [](name) = @header[name.downcase]

    #: (String, String) -> void
    def []=(name, value)
      @header[name.downcase] = value
    end

    #: (String?) -> String?
    def body=(data)
      @body_stream = nil
      @body = data
    end

    # An IO to send as the body, read whole when the request is sent.
    #: (untyped) -> untyped
    def body_stream=(io)
      @body = nil
      @body_stream = io
    end

    # @dynamic
    #: () -> String?
    def __body
      io = @body_stream
      return @body if io.nil?
      unless self["Content-Length"] || self["Transfer-Encoding"]
        raise ArgumentError, "Content-Length not given and Transfer-Encoding is not `chunked'"
      end

      io.read.to_s
    end

    #: (String, String) -> void
    def basic_auth(user, pass)
      self["Authorization"] = "Basic #{["#{user}:#{pass}"].pack("m0")}" # MRI's net/http does not load base64
    end

    #: (Hash[String, String]) -> void
    def set_form_data(params)
      self["Content-Type"] = "application/x-www-form-urlencoded"
      self.body = URI.encode_www_form(params)
    end

    #: () -> String
    def inspect = "#<#{__class_name} #{method}>"
  end

  class HTTPRequest < HTTPGenericRequest
    #: ((String | URI::Generic), ?untyped) -> void
    def initialize(path, initheader = nil)
      super("", true, true, path, initheader)
    end
  end

  # @go_type struct { address String; port Integer; useSSL Boolean; openTimeout Float; readTimeout Float; verifyMode *Integer; writeTimeout Float; maxRetries Integer; proxy string; caFiles []string; caOnly bool; started bool }
  class HTTP < Object
    # Without a proxy argument the environment's http_proxy is not looked at, where MRI's is.
    #: (String, ?Integer?, ?(String | Symbol)?, ?Integer?, ?String?, ?String?, ?String?, ?bool?) -> HTTP
    def self.new(address, port = nil, p_addr = nil, p_port = nil, p_user = nil, p_pass = nil, p_no_proxy = nil, p_use_ssl = nil)
      http = __new(address, port || 80)
      if p_addr.is_a?(String) && (p_no_proxy.nil? || URI::Generic.use_proxy?(address, address, port, p_no_proxy))
        auth = p_user && "#{URI.encode_www_form_component(p_user)}:#{URI.encode_www_form_component(p_pass || "")}@"
        http.__proxy("#{p_use_ssl ? "https" : "http"}://#{auth}#{p_addr}:#{p_port || 80}")
      end
      http
    end

    #: (String, Integer) -> HTTP
    def self.__new(address, port) = %x{ return &Net_HTTP{address: address, port: port, openTimeout: 60, readTimeout: 60, writeTimeout: 60, maxRetries: 1} }

    #: [T] (String, ?Integer?, ?use_ssl: bool, ?open_timeout: Float?, ?read_timeout: Float?, ?verify_mode: Integer?) { (HTTP) -> T } -> T
    def self.start(address, port = nil, use_ssl: false, open_timeout: nil, read_timeout: nil, verify_mode: nil)
      http = new(address, port || (use_ssl ? 443 : 80))
      http.use_ssl = use_ssl
      http.open_timeout = open_timeout if open_timeout
      http.read_timeout = read_timeout if read_timeout
      http.verify_mode = verify_mode if verify_mode
      http.start { |h| yield h }
    end

    # Each request opens a connection of its own, so the session only marks itself started.
    #: [T] () { (HTTP) -> T } -> T
    def start
      raise IOError, "HTTP session already opened" if started?

      begin
        __started(true)
        yield self
      ensure
        __started(false)
      end
    end

    #: () -> bool
    def started? = %x{ Boolean(self.started) }

    #: (bool) -> void
    def __started(on)
      %x{ self.started = bool(on) }
    end

    #: (String) -> void
    def __proxy(url)
      %x{ self.proxy = string(url) }
    end

    #: () -> bool
    def proxy? = %x{ Boolean(self.proxy != "") }

    # The connection takes no time limit of its own for a write: the whole round trip has read_timeout's.
    #: () -> Float
    def write_timeout = %x{ self.writeTimeout }

    #: (Float) -> void
    def write_timeout=(v)
      %x{ self.writeTimeout = v }
    end

    #: () -> Integer
    def max_retries = %x{ self.maxRetries }

    # A request is sent once whatever this says, as MRI does for the ones it may not repeat.
    #: (Integer) -> void
    def max_retries=(n)
      raise ArgumentError, "max_retries should be non-negative integer number" if n.negative?

      __max_retries(n)
    end

    #: (Integer) -> void
    def __max_retries(n)
      %x{ self.maxRetries = n }
    end

    #: (String) -> void
    def ca_file=(path)
      %x{ self.caFiles, self.caOnly = []string{string(path)}, true }
    end

    #: (OpenSSL::X509::Store) -> void
    def cert_store=(store)
      __ca(store.__files, !store.__defaults)
    end

    #: (Array[String], bool) -> void
    def __ca(files, only)
      %x{
        self.caFiles, self.caOnly = nil, bool(only)
        for _, f := range files.s {
          self.caFiles = append(self.caFiles, string(f))
        }
      }
    end

    #: (URI::Generic) -> String
    def self.get(uri) = get_response(uri).body

    #: (URI::Generic) -> HTTPResponse
    def self.get_response(uri) = __for(uri).get(uri.request_uri)

    #: (URI::Generic, Hash[String, String]) -> HTTPResponse
    def self.post_form(uri, params)
      form = { "Content-Type" => "application/x-www-form-urlencoded" }
      __for(uri).post(uri.request_uri, URI.encode_www_form(params), form)
    end

    #: (URI::Generic) -> HTTP
    def self.__for(uri)
      http = new(uri.host || "", uri.port || 80)
      http.use_ssl = uri.scheme == "https"
      http
    end

    #: () -> String
    def address = %x{ self.address }

    #: () -> Integer
    def port = %x{ self.port }

    #: () -> bool
    def use_ssl? = %x{ self.useSSL }

    #: (bool) -> void
    def use_ssl=(v)
      %x{ self.useSSL = v }
    end

    #: () -> Float
    def open_timeout = %x{ self.openTimeout }

    #: (Float) -> void
    def open_timeout=(v)
      %x{ self.openTimeout = v }
    end

    #: () -> Float
    def read_timeout = %x{ self.readTimeout }

    #: () -> Integer?
    def verify_mode = %x{ rbOptFromPtr(self.verifyMode) }

    #: (Integer?) -> void
    def verify_mode=(v)
      %x{ self.verifyMode = rbOptToPtr(v) }
    end

    #: (Float) -> void
    def read_timeout=(v)
      %x{ self.readTimeout = v }
    end

    #: (String, ?Hash[String, String]) -> HTTPResponse
    def get(path, headers = {}) = __request("GET", path, nil, headers)

    #: (String, ?Hash[String, String]) -> HTTPResponse
    def head(path, headers = {}) = __request("HEAD", path, nil, headers)

    #: (String, String, ?Hash[String, String]) -> HTTPResponse
    def post(path, data, headers = {}) = __request("POST", path, data, headers)

    #: (String, String, ?Hash[String, String]) -> HTTPResponse
    def put(path, data, headers = {}) = __request("PUT", path, data, headers)

    #: (String, String, ?Hash[String, String]) -> HTTPResponse
    def patch(path, data, headers = {}) = __request("PATCH", path, data, headers)

    #: (String, ?Hash[String, String]) -> HTTPResponse
    def delete(path, headers = {}) = __request("DELETE", path, nil, headers)

    # Sends a pre-built request object (Net::HTTP::Get.new(path) and friends).
    #: (HTTPGenericRequest) ?{ (HTTPResponse) -> void } -> HTTPResponse
    def request(req)
      res = __request(req.method, req.path, req.__body, req.header)
      yield res if block_given?
      res
    end

    #: () -> String
    def inspect = "#<Net::HTTP #{address}:#{port} open=false>"

    private

    #: (String, String, String?, Hash[String, String]) -> HTTPResponse
    def __request(method, path, body, headers) = %x{ rbHTTPRequest(self, string(method), string(path), body, headers) }

    class Get < HTTPRequest
      #: () -> String
      def method = "GET"
    end

    class Head < HTTPRequest
      #: () -> String
      def method = "HEAD"
    end

    class Post < HTTPRequest
      #: () -> String
      def method = "POST"
    end

    class Put < HTTPRequest
      #: () -> String
      def method = "PUT"
    end

    class Patch < HTTPRequest
      #: () -> String
      def method = "PATCH"
    end

    class Delete < HTTPRequest
      #: () -> String
      def method = "DELETE"
    end

    class Options < HTTPRequest
      #: () -> String
      def method = "OPTIONS"
    end
  end

  # By status: MRI's Net::HTTPResponse::CODE_TO_OBJ, checked against
  # `ruby -rnet/http -e 'p Net::HTTPResponse::CODE_TO_OBJ'`. `case res when
  # Net::HTTPSuccess` etc. works because these are real subclasses.
  class HTTPResponse < Object
    #: (String, String, String, Hash[String, String], Hash[String, Array[String]]) -> void
    def initialize(code, message, body, header, fields)
      @code = code
      @message = message
      @body = body
      @header = header
      @fields = fields
    end

    attr_reader :code #: String
    attr_reader :message #: String
    attr_reader :body #: String
    attr_reader :header #: Hash[String, String]

    #: (String?) -> String?
    def body=(v)
      @body = v || ""
      v
    end

    # The body is read whole with the response, so a block gets it in one piece.
    #: () ?{ (String) -> void } -> String
    def read_body
      yield @body if block_given? && !@body.empty?
      @body
    end

    #: () { (String, String) -> void } -> void
    def each_header
      @header.each { |k, v| yield k, v }
    end

    # Case-insensitive; repeated headers are joined with ", " as Ruby does.
    #: (String) -> String?
    def [](name) = %x{
      if v, ok := self.Header().rbGet(String(rbHTTPCanonKey(string(name)))); ok {
        return Ref(v)
      }
      return nil
    }

    #: (String) -> bool
    def key?(name) = %x{
      _, ok := self.Header().rbGet(String(rbHTTPCanonKey(string(name))))
      return Boolean(ok)
    }

    #: () -> Hash[String, Array[String]]
    # a copy, as MRI's @header.dup; mutating it must not reach get_fields or open-uri's metas
    def to_hash = @fields.merge({})

    #: (String) -> Array[String]?
    def get_fields(name) = @fields[name.downcase]

    #: () -> String
    def inspect = "#<#{__class_name} #{code} #{message} readbody=true>"

    # MRI's error!: raises the exception of the response's status class (its EXCEPTION_TYPE), HTTPError for one that
    # has none of its own.
    #: () -> void
    def error! = raise(HTTPError.new("#{code} #{message.dump}", self))

    # MRI's value: nil for a 2xx response, error! for any other.
    #: () -> nil
    def value
      error!
      nil
    end
  end

  # MRI's net/protocol and net/http/exceptions: what error! raises, each holding its response.
  class ProtocolError < StandardError; end
  class HTTPBadResponse < StandardError; end
  class HTTPHeaderSyntaxError < StandardError; end
  class ProtoFatalError < ProtocolError; end
  class ProtoRetriableError < ProtocolError; end
  class ProtoServerError < ProtocolError; end
  module HTTPExceptions; end

  class HTTPError < ProtocolError
    include HTTPExceptions
    attr_reader :response #: Net::HTTPResponse

    #: (String, Net::HTTPResponse) -> void
    def initialize(msg, res)
      super(msg)
      @response = res
    end
  end

  class HTTPRetriableError < ProtoRetriableError
    include HTTPExceptions
    attr_reader :response #: Net::HTTPResponse

    #: (String, Net::HTTPResponse) -> void
    def initialize(msg, res)
      super(msg)
      @response = res
    end
  end

  class HTTPClientException < ProtoServerError
    include HTTPExceptions
    attr_reader :response #: Net::HTTPResponse

    #: (String, Net::HTTPResponse) -> void
    def initialize(msg, res)
      super(msg)
      @response = res
    end
  end

  class HTTPFatalError < ProtoFatalError
    include HTTPExceptions
    attr_reader :response #: Net::HTTPResponse

    #: (String, Net::HTTPResponse) -> void
    def initialize(msg, res)
      super(msg)
      @response = res
    end
  end

  class HTTPUnknownResponse < HTTPResponse; end
  class HTTPInformation < HTTPResponse; end

  class HTTPSuccess < HTTPResponse
    #: () -> nil
    def value = nil
  end

  class HTTPRedirection < HTTPResponse
    #: () -> void
    def error! = raise(HTTPRetriableError.new("#{code} #{message.dump}", self))
  end

  class HTTPClientError < HTTPResponse
    #: () -> void
    def error! = raise(HTTPClientException.new("#{code} #{message.dump}", self))
  end

  class HTTPServerError < HTTPResponse
    #: () -> void
    def error! = raise(HTTPFatalError.new("#{code} #{message.dump}", self))
  end

  class HTTPContinue < HTTPInformation; end
  class HTTPSwitchProtocol < HTTPInformation; end
  class HTTPProcessing < HTTPInformation; end
  class HTTPEarlyHints < HTTPInformation; end

  class HTTPOK < HTTPSuccess; end
  class HTTPCreated < HTTPSuccess; end
  class HTTPAccepted < HTTPSuccess; end
  class HTTPNonAuthoritativeInformation < HTTPSuccess; end
  class HTTPNoContent < HTTPSuccess; end
  class HTTPResetContent < HTTPSuccess; end
  class HTTPPartialContent < HTTPSuccess; end
  class HTTPMultiStatus < HTTPSuccess; end
  class HTTPAlreadyReported < HTTPSuccess; end
  class HTTPIMUsed < HTTPSuccess; end

  class HTTPMultipleChoices < HTTPRedirection; end
  class HTTPMovedPermanently < HTTPRedirection; end
  class HTTPFound < HTTPRedirection; end
  class HTTPSeeOther < HTTPRedirection; end
  class HTTPNotModified < HTTPRedirection; end
  class HTTPUseProxy < HTTPRedirection; end
  class HTTPTemporaryRedirect < HTTPRedirection; end
  class HTTPPermanentRedirect < HTTPRedirection; end

  class HTTPBadRequest < HTTPClientError; end
  class HTTPUnauthorized < HTTPClientError; end
  class HTTPPaymentRequired < HTTPClientError; end
  class HTTPForbidden < HTTPClientError; end
  class HTTPNotFound < HTTPClientError; end
  class HTTPMethodNotAllowed < HTTPClientError; end
  class HTTPNotAcceptable < HTTPClientError; end
  class HTTPProxyAuthenticationRequired < HTTPClientError; end
  class HTTPRequestTimeout < HTTPClientError; end
  class HTTPConflict < HTTPClientError; end
  class HTTPGone < HTTPClientError; end
  class HTTPLengthRequired < HTTPClientError; end
  class HTTPPreconditionFailed < HTTPClientError; end
  class HTTPPayloadTooLarge < HTTPClientError; end
  class HTTPURITooLong < HTTPClientError; end
  class HTTPUnsupportedMediaType < HTTPClientError; end
  class HTTPRangeNotSatisfiable < HTTPClientError; end
  class HTTPExpectationFailed < HTTPClientError; end
  class HTTPMisdirectedRequest < HTTPClientError; end
  class HTTPUnprocessableEntity < HTTPClientError; end
  class HTTPLocked < HTTPClientError; end
  class HTTPFailedDependency < HTTPClientError; end
  class HTTPUpgradeRequired < HTTPClientError; end
  class HTTPPreconditionRequired < HTTPClientError; end
  class HTTPTooManyRequests < HTTPClientError; end
  class HTTPRequestHeaderFieldsTooLarge < HTTPClientError; end
  class HTTPUnavailableForLegalReasons < HTTPClientError; end

  class HTTPInternalServerError < HTTPServerError; end
  class HTTPNotImplemented < HTTPServerError; end
  class HTTPBadGateway < HTTPServerError; end
  class HTTPServiceUnavailable < HTTPServerError; end
  class HTTPGatewayTimeout < HTTPServerError; end
  class HTTPVersionNotSupported < HTTPServerError; end
  class HTTPVariantAlsoNegotiates < HTTPServerError; end
  class HTTPInsufficientStorage < HTTPServerError; end
  class HTTPLoopDetected < HTTPServerError; end
  class HTTPNotExtended < HTTPServerError; end
  class HTTPNetworkAuthenticationRequired < HTTPServerError; end
end
