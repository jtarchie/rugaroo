# rbs_inline: enabled

require "minitest/autorun"
require "openssl"
require "socket"
require "tempfile"
require "base64"

module OpensslTests
  PEM = <<~KEY
    -----BEGIN PUBLIC KEY-----
    MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAo+sLhF4tO7J5uqLDk7Gx
    5f/G4pPCe5iwXi9ReJxjTIxzKq+wiDslgo6avU6PXdRYB35Rb/x22b6kA9i6YIK6
    8XWM4ZmzkE17P4HCbh+N0V7G3x3bl59lrvwYcGMU8QhKo7ZHixYQpi7FEqxzz47N
    WhNjHgWoOJjRixgwBBnCFVHtmJguTrIMizWTbZc699Z5EzMqcBe4tHgEXSc4jmr/
    zpR5n0ZRwsY3I17aa/A+juSg+YhWYnOHJzO1sos2YlmbWinhnHPka3OoddA++WUF
    BdfmbOris5sPd/9Di+ZUK/4jN/cFSAs3bf0p0I0YbdFxleHO/Ao9N185dEcAbXp+
    NwIDAQAB
    -----END PUBLIC KEY-----
  KEY
  PSS_SIG = Base64.strict_decode64("iTC0G6jFe+ZNXOurh5dW/W15NY55+YttKV4FzEFwiseJgwWEbdzDsWyUlyZTFfIim02w33ObNW2mCoNzvFVK0B/5IRg7GFMQ7aTRQ8ofCdamzpnXNg1jGKCJATT60dTcur9DEZhhg92o8HzLfp6UdQckkk+HFZm6IDi0eiu/NKR/1pqA9W5aAn3XRrxF/6aGWbxJVVHuVtysSmu6LJ9MvJkseJz6iG5ydfdy06orM4GS7hi3vP0seHbJoMN2yKjgAV9xeAl4jIU+aYYbN4yNxy+DsC5Ei7GotbyLUq6gWwXoEQpazHsGuXarYnHea0cbefUmSHjKUDjzeRZhBZYm+g==")
  V15_SIG = Base64.strict_decode64("EdLJfxb6xW7qv2CR0ejWVQvZzEnz9+ANL7fAV0GDSrg5Rs/brbYr0s+UFBYd6nqpVLBB3lH0DRItg81EpLhFyEEMBIE9vvo87xwzZkO0enGwN8djLBZBFbAq+g5p8SKgtRE8ypgYLRk5lPGhse65DVNO1zslf2N+UPD+8NDldwymgn10EHOzGIqzVZg3Podpaql/mnbAPdbO+eVugEjyx5ohRLXW5VybxPD2reCf0WZHmdum2M48RMRQ1Xsm7eatSJT0DBq7+GnTnEDQv3ixZH9G1hr1lxrafG4OWBB70DrgZuLuYu031k7VpbNmyjqzptza+mjTT8hAzafzlcnIIQ==")

  class RSATest < Minitest::Test
    def test_ssl_error_class
      assert_equal OpenSSL::OpenSSLError, OpenSSL::SSL::SSLError.superclass
    end

    def test_public_key
      key = OpenSSL::PKey::RSA.new(PEM)
      assert key.public?
      refute key.private?
    end

    def test_verify_pss
      key = OpenSSL::PKey::RSA.new(PEM)
      assert key.verify_pss("SHA512", PSS_SIG, "hdr.payload", salt_length: :digest, mgf1_hash: "SHA512")
      assert key.verify_pss("SHA512", PSS_SIG, "hdr.payload", salt_length: :auto, mgf1_hash: "SHA512")
      refute key.verify_pss("SHA512", PSS_SIG, "hdr.payloadx", salt_length: :digest, mgf1_hash: "SHA512")
      refute key.verify_pss("SHA512", PSS_SIG, "hdr.payload", salt_length: :digest, mgf1_hash: "SHA256")
    end

    def test_verify_pkcs1
      key = OpenSSL::PKey::RSA.new(PEM)
      assert key.verify("SHA256", V15_SIG, "hdr.payload")
      refute key.verify("SHA256", V15_SIG, "hdr.payloadx")
      refute key.verify("SHA256", "short", "hdr.payload")
    end

    def test_bad_pem
      err = begin
        OpenSSL::PKey::RSA.new("junk")
        nil
      rescue OpenSSL::PKey::RSAError => e
        e
      end
      assert_kind_of OpenSSL::OpenSSLError, err
      assert_equal OpenSSL::PKey::PKeyError, OpenSSL::PKey::RSAError
    end
  end

  class DigestTest < Minitest::Test
    def test_digest_objects
      d = OpenSSL::Digest.new("sha1", "abc")
      assert_equal ["a9993e364706816aba3e25717850c26c9cd0d89d", "SHA1", 20, 64], [d.hexdigest, d.name, d.digest_length, d.block_length]
      assert_equal 128, OpenSSL::Digest::SHA512.new("x").block_length
      assert_equal OpenSSL::Digest::SHA256.new.hexdigest, OpenSSL::Digest.new(OpenSSL::Digest::SHA256.new("q")).hexdigest
      assert_equal OpenSSL::Digest.new("sha384", "z").base64digest, OpenSSL::Digest.base64digest("SHA384", "z")
      d.reset
      d << "a"
      assert_equal OpenSSL::Digest.digest("sha1", "abc").unpack1("H*"), d.update("bc").digest.unpack1("H*")
      err = begin
        OpenSSL::Digest.new("wd40")
        nil
      rescue OpenSSL::Digest::DigestError => e
        e.message.include?("wd40")
      end
      assert_equal true, err
    end

    def test_hmac
      assert_equal "2d93cbc1be167bcb1637a4a23cbff01a7878f0c50ee833954ea5221bb1b8c628", OpenSSL::HMAC.hexdigest("SHA256", "key", "msg")
      assert_equal "102900b72b7bf1031eec76b4804b66052376896b", OpenSSL::HMAC.hexdigest("SHA1", "key", "msg")
      assert_equal 32, OpenSSL::HMAC.digest("SHA256", "k", "m").bytesize
    end

    def test_pbkdf2
      key = OpenSSL::PKCS5.pbkdf2_hmac("secret", "salt", 1000, 32, "SHA256")
      assert_equal "a8df899f3c4f204d967e0ad63c092987c10055ebb017b3d9d28add218d4f7aad", key.unpack1("H*")
    end
  end

  # TLS sockets (decision 603) against a server in the same program; testdata/tls holds its certificate.
  class TLSTest < Minitest::Test
    #: (String) -> String
    def tls_file(name) = File.expand_path("../tls/#{name}", __dir__.to_s)

    #: () -> Integer
    def tls_server
      context = OpenSSL::SSL::SSLContext.new
      context.cert = OpenSSL::X509::Certificate.new(File.read(tls_file("server.crt")))
      context.key = OpenSSL::PKey::RSA.new(File.read(tls_file("server.key")))
      server = TCPServer.new("127.0.0.1", 0)
      Thread.new do
        loop do
          socket = server.accept
          Thread.new { tls_echo(OpenSSL::SSL::SSLSocket.new(socket, context)) }
        end
      end
      Integer(server.addr[1])
    end

    # Echoes lines, but not those that start with "quiet".
    #: (OpenSSL::SSL::SSLSocket) -> void
    def tls_echo(ssl)
      ssl.sync_close = true
      ssl.accept
      while (line = ssl.gets)
        ssl.write("echo #{line}") unless line.start_with?("quiet")
      end
      ssl.close
    rescue OpenSSL::SSL::SSLError, SystemCallError
      ssl.to_io.close # the client refused the certificate
    end

    #: (?Hash[Symbol, untyped]) -> OpenSSL::SSL::SSLContext
    def tls_context(params = {})
      context = OpenSSL::SSL::SSLContext.new
      all = { ca_file: tls_file("ca.crt") } #: Hash[Symbol, untyped]
      context.set_params(all.merge(params))
      context
    end

    #: (String?, OpenSSL::SSL::SSLContext) -> OpenSSL::SSL::SSLSocket
    def tls_connect(host, context)
      ssl = OpenSSL::SSL::SSLSocket.new(TCPSocket.new("127.0.0.1", tls_server), context)
      ssl.sync_close = true
      ssl.hostname = host if host
      ssl.connect
      ssl
    end

    # The reason in parentheses; the rest of the message holds a port.
    #: (String?, OpenSSL::SSL::SSLContext) -> String?
    def tls_refusal(host, context)
      tls_connect(host, context)
      "connected"
    rescue OpenSSL::SSL::SSLError => e
      e.message[/certificate verify failed \(.*\)/]
    end

    def test_round_trip
      ssl = tls_connect("localhost", tls_context)
      ssl.write("a\r\n")
      assert_equal "echo a\r\n", ssl.gets("\r\n")
      ssl.puts "bcd"
      assert_equal "echo", ssl.read(4)
      assert_equal " bcd\n", ssl.readpartial(100)
      assert_equal "TLSv1.3", ssl.ssl_version
      refute ssl.closed?
      ssl.close
      assert ssl.closed?
      assert ssl.to_io.closed?
    end

    # More than one TLS record each way.
    def test_large
      ssl = tls_connect("localhost", tls_context)
      ssl.write("#{"x" * 100_000}\n")
      assert_equal 100_006, ssl.gets.to_s.bytesize
      ssl.close
    end

    def test_certificate_checks
      assert_equal "connected", tls_refusal("localhost", tls_context)
      assert_equal "connected", tls_refusal("127.0.0.1", tls_context)
      assert_equal "certificate verify failed (hostname mismatch)", tls_refusal("example.com", tls_context)
      assert_equal "connected", tls_refusal("example.com", tls_context({ verify_hostname: false }))
      assert_equal "connected", tls_refusal("example.com", tls_context({ verify_mode: OpenSSL::SSL::VERIFY_NONE }))
    end

    # MRI checks no name when the program gave none.
    def test_no_hostname
      assert_equal "connected", tls_refusal(nil, tls_context)
    end

    def test_untrusted_issuer
      context = OpenSSL::SSL::SSLContext.new
      context.verify_mode = OpenSSL::SSL::VERIFY_PEER
      assert_equal "certificate verify failed (unable to get local issuer certificate)", tls_refusal("localhost", context)
    end

    def test_bare_context_checks_nothing
      context = OpenSSL::SSL::SSLContext.new
      assert_equal OpenSSL::SSL::VERIFY_NONE, context.verify_mode
      refute context.verify_hostname
      assert_equal "connected", tls_refusal("example.com", context)
    end

    def test_max_version
      assert_equal "TLSv1.2", tls_connect("localhost", tls_context({ max_version: :TLS1_2 })).ssl_version
    end

    def test_timeout
      ssl = tls_connect("localhost", tls_context)
      ssl.timeout = 0.05
      ssl.write("quiet\n")
      e = assert_raises(IO::TimeoutError) { ssl.gets }
      assert_equal "Timed out while waiting to become readable!", e.message
      ssl.timeout = nil
      ssl.write("again\n") # the session outlives a timeout
      assert_equal "echo again\n", ssl.gets
      ssl.close
    end

    def test_handshake_timeout
      silent = TCPServer.new("127.0.0.1", 0)
      socket = TCPSocket.new("127.0.0.1", Integer(silent.addr[1]))
      socket.timeout = 0.05
      assert_raises(IO::TimeoutError) { OpenSSL::SSL::SSLSocket.new(socket, tls_context).connect }
    end

    def test_not_tls
      plain = TCPServer.new("127.0.0.1", 0)
      Thread.new { plain.accept.write("hello there\n") }
      ssl = OpenSSL::SSL::SSLSocket.new(TCPSocket.new("127.0.0.1", Integer(plain.addr[1])), tls_context)
      message = begin
        ssl.connect
        ""
      rescue OpenSSL::SSL::SSLError => e
        e.message
      end
      assert message.end_with?("wrong version number")
    end

    def test_bad_input
      assert_raises(OpenSSL::X509::CertificateError) { OpenSSL::X509::Certificate.new("junk") }
      assert_raises(NoMethodError) { OpenSSL::SSL::SSLContext.new.set_params({ nope: 1 }) }
      assert_raises(OpenSSL::SSL::SSLError) { OpenSSL::SSL::SSLSocket.new(TCPSocket.new("127.0.0.1", tls_server), tls_context({ ca_file: "nope.crt" })) }
    end
  end
end
