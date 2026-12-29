# rbs_inline: enabled

require "openssl"
require "socket"
require "redis_client/connection_mixin"

# rugaroo compiles this in place of redis-client's own driver (decision 603), which appends to one String from several
# methods, something rugaroo does not follow inside a gem (decision 543). Here each method returns its piece of the
# command, and the pieces are joined. TLS (`ssl: true`, `rediss://`) checks the server's certificate and name unless
# ssl_params say otherwise.
class RedisClient
  class RubyConnection
    include ConnectionMixin

    EOL = "\r\n"

    # config.ssl_params as a context; cert and key may be PEM text or a file's path, as with the gem's driver.
    #: (Hash[Symbol, untyped]) -> OpenSSL::SSL::SSLContext
    def self.ssl_context(ssl_params)
      params = ssl_params.dup
      cert = params[:cert]
      params[:cert] = OpenSSL::X509::Certificate.new(pem(cert)) if cert.is_a?(String)
      key = params[:key]
      params[:key] = OpenSSL::PKey::RSA.new(pem(key)) if key.is_a?(String)
      context = OpenSSL::SSL::SSLContext.new
      context.set_params(params)
      context
    end

    #: (String) -> String
    def self.pem(text) = File.exist?(text) ? File.read(text) : text

    #: (untyped, connect_timeout: untyped, read_timeout: untyped, write_timeout: untyped) -> void
    def initialize(config, connect_timeout:, read_timeout:, write_timeout:)
      super(config)
      @connect_timeout = seconds(connect_timeout) #: Float?
      @read_timeout = seconds(read_timeout) #: Float?
      @write_timeout = seconds(write_timeout) #: Float?
      @socket = nil #: (BasicSocket | OpenSSL::SSL::SSLSocket)?
      connect
    end

    #: () -> bool
    def connected?
      socket = @socket
      !socket.nil? && !socket.closed?
    end

    #: () -> void
    def close
      @socket&.close
      super
    end

    #: (untyped) -> void
    def read_timeout=(timeout)
      @read_timeout = seconds(timeout)
    end

    #: (untyped) -> void
    def write_timeout=(timeout)
      @write_timeout = seconds(timeout)
    end

    #: (Array[untyped]) -> void
    def write(command)
      send_bytes(encode(command))
    end

    #: (Array[Array[untyped]]) -> void
    def write_multi(commands)
      send_bytes(commands.map { |command| encode(command) }.join)
    end

    # timeout: nil is the configured one, 0 or false waits for ever (BLPOP).
    #: (?untyped) -> untyped
    def read(timeout = nil)
      socket = open_socket
      socket.timeout = timeout.nil? ? @read_timeout : seconds(timeout)
      parse(socket)
    rescue IO::TimeoutError
      raise error(RedisClient::ReadTimeoutError.with_config("Waited #{timeout || @read_timeout} seconds", config))
    rescue SystemCallError, IOError, OpenSSL::SSL::SSLError => e
      raise error(connection_error(e.message))
    end

    #: () -> Float
    def measure_round_trip_delay
      start = RedisClient.now_ms
      call(["PING"], @read_timeout)
      RedisClient.now_ms - start
    end

    private

    #: () -> void
    def connect
      @server_key = config.server_key
      path = config.path
      if path
        @socket = UNIXSocket.new(path.to_s)
      else
        socket = Socket.tcp(config.host.to_s, Integer(config.port), connect_timeout: @connect_timeout, resolv_timeout: @connect_timeout)
        socket.setsockopt(Socket::IPPROTO_TCP, Socket::TCP_NODELAY, 1)
        socket.setsockopt(Socket::SOL_SOCKET, Socket::SO_KEEPALIVE, true)
        @socket = config.ssl ? secure(socket) : socket
      end
    rescue SystemCallError, IOError, SocketError, OpenSSL::SSL::SSLError => e
      raise RedisClient::CannotConnectError, e.message
    end

    # The handshake may take as long as connecting did.
    #: (BasicSocket) -> OpenSSL::SSL::SSLSocket
    def secure(socket)
      socket.timeout = @connect_timeout
      ssl = OpenSSL::SSL::SSLSocket.new(socket, config.ssl_context)
      ssl.sync_close = true
      ssl.hostname = config.host.to_s
      ssl.connect
      ssl
    rescue StandardError
      socket.close
      raise
    end

    # The gem's error factories are untyped to rugaroo, and raise needs an exception.
    #: (untyped) -> RedisClient::Error
    def error(exception) = exception

    # redis-client's timeouts are numbers, and 0, false or nil for none.
    #: (untyped) -> Float?
    def seconds(timeout)
      return nil if !timeout || timeout == 0

      Float(timeout)
    end

    #: () -> (BasicSocket | OpenSSL::SSL::SSLSocket)
    def open_socket
      @socket || raise(IOError, "closed stream")
    end

    #: (String) -> void
    def send_bytes(bytes)
      socket = open_socket
      socket.timeout = @write_timeout
      socket.write(bytes)
    rescue IO::TimeoutError
      raise error(RedisClient::WriteTimeoutError.with_config("Waited #{@write_timeout} seconds", config))
    rescue SystemCallError, IOError, OpenSSL::SSL::SSLError => e
      raise error(connection_error(e.message))
    end

    # A command as RESP: its size, then each argument's byte size and bytes.
    #: (Array[untyped]) -> String
    def encode(command)
      parts = command.map do |arg|
        bytes = arg.to_s.b
        "$#{bytes.bytesize}\r\n".b + bytes + EOL
      end
      "*#{parts.size}\r\n".b + parts.join
    end

    #: (BasicSocket | OpenSSL::SSL::SSLSocket) -> String
    def line(socket)
      text = socket.gets(EOL)
      raise EOFError, "end of file reached" if text.nil? || !text.end_with?(EOL)

      text.delete_suffix(EOL)
    end

    # One reply; the first byte names its type (RESP3, https://redis.io/docs/latest/develop/reference/protocol-spec/).
    #: (BasicSocket | OpenSSL::SSL::SSLSocket) -> untyped
    def parse(socket)
      head = line(socket)
      rest = head.byteslice(1..).to_s
      case head[0]
      when "+" then rest
      when "-" then RedisClient::CommandError.parse(rest)
      when ":", "(" then Integer(rest)
      when "$" then blob(socket, Integer(rest))
      when "=" then blob(socket, Integer(rest))&.byteslice(4..)
      when "*", "~", ">" then sequence(socket, Integer(rest))
      when "%" then map(socket, Integer(rest))
      when "#" then rest == "t"
      when "," then double(rest)
      when "_" then nil
      else raise error(protocol_error("Unknown reply type: #{head.inspect}"))
      end
    end

    #: (BasicSocket | OpenSSL::SSL::SSLSocket, Integer) -> String?
    def blob(socket, size)
      return nil if size < 0

      bytes = socket.read(size + EOL.bytesize)
      raise EOFError, "end of file reached" if bytes.nil? || bytes.bytesize < size + EOL.bytesize

      text = bytes.byteslice(0, size).to_s.force_encoding(Encoding::UTF_8)
      text.valid_encoding? ? text : text.b
    end

    #: (BasicSocket | OpenSSL::SSL::SSLSocket, Integer) -> Array[untyped]?
    def sequence(socket, size)
      return nil if size < 0

      Array.new(size) { parse(socket) }
    end

    #: (BasicSocket | OpenSSL::SSL::SSLSocket, Integer) -> Hash[untyped, untyped]
    def map(socket, size)
      pairs = {} #: Hash[untyped, untyped]
      size.times do
        key = parse(socket)
        pairs[key] = parse(socket)
      end
      pairs
    end

    #: (String) -> Float
    def double(text)
      case text
      when "nan" then Float::NAN
      when "inf" then Float::INFINITY
      when "-inf" then -Float::INFINITY
      else Float(text)
      end
    end
  end
end
