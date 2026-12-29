# rbs_inline: enabled

require "openssl"
require "socket"

# Enough of a Redis server for one client at a time, so the example runs without one.
class FakeRedis
  # With the paths of a certificate and its key, the server speaks TLS.
  #: (?cert: String?, ?key: String?) -> void
  def initialize(cert: nil, key: nil)
    if cert && key
      @context = OpenSSL::SSL::SSLContext.new #: OpenSSL::SSL::SSLContext?
      @context.cert = OpenSSL::X509::Certificate.new(File.read(cert))
      @context.key = OpenSSL::PKey::RSA.new(File.read(key))
    end
    @server = TCPServer.new("127.0.0.1", 0)
    @strings = {} #: Hash[String, String]
    @lists = {} #: Hash[String, Array[String]]
    Thread.new { serve }
  end

  #: () -> Integer
  def port = Integer(@server.addr[1])

  private

  #: () -> void
  def serve
    loop do
      socket = @server.accept
      context = @context
      if context
        secure = OpenSSL::SSL::SSLSocket.new(socket, context)
        secure.sync_close = true
        begin
          secure.accept
          converse(secure)
        rescue OpenSSL::SSL::SSLError, SystemCallError
          socket.close # the client refused the certificate
        end
      else
        converse(socket)
      end
    end
  end

  #: (TCPSocket | OpenSSL::SSL::SSLSocket) -> void
  def converse(client)
    while (command = read_command(client))
      client.write(reply(command))
    end
    client.close
  end

  #: (TCPSocket | OpenSSL::SSL::SSLSocket) -> Array[String]?
  def read_command(client)
    head = client.gets
    return nil if head.nil?

    Array.new(head.delete_prefix("*").to_i) do
      size = client.gets.to_s.delete_prefix("$").to_i
      client.read(size + 2).to_s.byteslice(0, size).to_s
    end
  end

  #: (Array[String]) -> String
  def reply(command)
    name, key, *args = command
    key = key.to_s
    case name
    when "HELLO" then "%2\r\n+server\r\n+fake\r\n+proto\r\n:3\r\n"
    when "PING" then "+PONG\r\n"
    when "SET"
      @strings[key] = args.fetch(0)
      "+OK\r\n"
    when "GET" then bulk(@strings[key])
    when "INCR" then (@strings[key] = (@strings[key].to_i + 1).to_s).then { |n| ":#{n}\r\n" }
    when "RPUSH" then push(key, args)
    when "LRANGE" then list(@lists.fetch(key, []))
    when "BLPOP" then "" # nothing to pop: no answer
    when "CONFIG" then "%2\r\n+ratio\r\n,0.5\r\n+on\r\n#t\r\n"
    else "-ERR unknown command '#{name}'\r\n"
    end
  end

  #: (String?) -> String
  def bulk(value) = value.nil? ? "_\r\n" : "$#{value.bytesize}\r\n#{value}\r\n"

  #: (Array[String]) -> String
  def list(values) = "*#{values.size}\r\n#{values.map { |v| bulk(v) }.join}"

  #: (String, Array[String]) -> String
  def push(key, values)
    return "-WRONGTYPE Operation against a key holding the wrong kind of value\r\n" if @strings.key?(key)

    all = @lists.fetch(key, []) + values
    @lists[key] = all
    ":#{all.size}\r\n"
  end
end
