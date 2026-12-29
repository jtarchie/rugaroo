# rbs_inline: enabled

require_relative "openssl_ssl"
require_relative "socket"

# RSA public-key verify (Homebrew's JWS check), Digest, HMAC, PBKDF2 and TLS sockets over Go's crypto/tls: no signing or
# keygen (decisions 281, 404, 602).
module OpenSSL
  class OpenSSLError < StandardError; end

  module SSL
    class SSLError < OpenSSLError; end

    TLS1_VERSION = 0x301 #: Integer
    TLS1_1_VERSION = 0x302 #: Integer
    TLS1_2_VERSION = 0x303 #: Integer
    TLS1_3_VERSION = 0x304 #: Integer

    # As in MRI, a bare context checks nothing; set_params turns on the certificate and host name checks.
    class SSLContext < Object
      attr_accessor :ca_file #: String?
      attr_accessor :ca_path #: String?
      attr_accessor :cert #: OpenSSL::X509::Certificate?
      attr_accessor :key #: OpenSSL::PKey::RSA?
      attr_accessor :verify_mode #: Integer?
      attr_accessor :verify_hostname #: bool

      #: () -> void
      def initialize
        @ca_file = nil #: String?
        @ca_path = nil #: String?
        @cert = nil #: OpenSSL::X509::Certificate?
        @key = nil #: OpenSSL::PKey::RSA?
        @verify_mode = VERIFY_NONE #: Integer?
        @verify_hostname = false #: bool
        @min = 0 #: Integer
        @max = 0 #: Integer
        @system_roots = false #: bool
      end

      # A version is TLS1_2_VERSION, :TLS1_2 or "TLSv1.2"; nil lifts the bound.
      #: (untyped) -> void
      def min_version=(version)
        @min = __version(version)
      end

      #: (untyped) -> void
      def max_version=(version)
        @max = __version(version)
      end

      #: (?Hash[Symbol, untyped]) -> Hash[Symbol, untyped]
      def set_params(params = {})
        all = { verify_mode: VERIFY_PEER, verify_hostname: true }.merge(params) #: Hash[Symbol, untyped]
        all.each { |name, value| __set(name, value) }
        @system_roots = true if verify_mode != VERIFY_NONE && ca_file.nil? && ca_path.nil?
        all
      end

      #: (Symbol, untyped) -> void
      def __set(name, value)
        case name
        when :ca_file then self.ca_file = value
        when :ca_path then self.ca_path = value
        when :cert then self.cert = value
        when :key then self.key = value
        when :verify_mode then self.verify_mode = value
        when :verify_hostname then self.verify_hostname = value ? true : false
        when :min_version then self.min_version = value
        when :max_version then self.max_version = value
        when :alpn_protocols, :cert_store, :ciphers, :ciphersuites, :client_ca, :client_cert_cb, :ecdh_curves,
             :extra_chain_cert, :groups, :options, :security_level, :sigalgs, :ssl_version, :verify_callback, :verify_depth
          raise ArgumentError, "OpenSSL::SSL::SSLContext##{name}= is not supported" # never ignored: it may be a check
        else raise NoMethodError, "undefined method '#{name}=' for an instance of OpenSSL::SSL::SSLContext"
        end
      end

      #: (untyped) -> Integer
      def __version(version)
        case version
        when nil then 0
        when Integer then version
        else
          case version.to_s.delete_prefix("TLS").delete_prefix("v").tr(".", "_")
          when "1" then TLS1_VERSION
          when "1_1" then TLS1_1_VERSION
          when "1_2" then TLS1_2_VERSION
          when "1_3" then TLS1_3_VERSION
          else raise ArgumentError, "unrecognized version #{version.inspect}"
          end
        end
      end

      #: () -> untyped
      def __config
        cert = @cert
        key = @key
        peer = !(@verify_mode || 0).nobits?(VERIFY_PEER)
        SSLContext.__load(@ca_file || "", @ca_path || "", @min, @max, peer, @verify_hostname, @system_roots, cert, key)
      end

      #: (String, String, Integer, Integer, bool, bool, bool, OpenSSL::X509::Certificate?, OpenSSL::PKey::RSA?) -> untyped
      def self.__load(ca_file, ca_path, min, max, peer, check_host, system, cert, key) = %x{
        t := rbTLSSettings{caFile: string(ca_file), caPath: string(ca_path), min: uint16(min), max: uint16(max),
          verify: bool(peer), checkHost: bool(check_host), system: bool(system)}
        if cert != nil && key != nil {
          t.certs = []tls.Certificate{{Certificate: [][]byte{(*cert).c.Raw}, PrivateKey: (*key).priv, Leaf: (*cert).c}}
        }
        return t.load()
      }
    end

    # TLS over a connected socket. connect_nonblock and read_nonblock wait, as BasicSocket's do (decision 416).
    class SSLSocket < Object
      include IOWritable
      include IOReadable

      attr_reader :io #: BasicSocket
      attr_reader :context #: OpenSSL::SSL::SSLContext
      attr_reader :hostname #: String?
      attr_accessor :sync_close #: bool

      #: (BasicSocket, ?OpenSSL::SSL::SSLContext) -> void
      def initialize(io, context = SSLContext.new)
        @io = io
        @context = context
        @config = context.__config #: untyped
        @hostname = nil #: String?
        @sync_close = false #: bool
        @tls = nil #: BasicSocket::Handle__?
      end

      #: (String?) -> void
      def hostname=(name)
        @hostname = name
      end

      #: () -> self
      def connect
        @tls = SSLSocket.__start(@io, @config, @hostname || "", false)
        self
      end

      #: () -> self
      def accept
        @tls = SSLSocket.__start(@io, @config, "", true)
        self
      end

      #: (?exception: bool) -> self
      def connect_nonblock(exception: true) = connect

      #: (?exception: bool) -> self
      def accept_nonblock(exception: true) = accept

      #: (BasicSocket, untyped, String, bool) -> BasicSocket::Handle__
      def self.__start(io, config, host, server) = %x{ rbTLSStart(io._BasicSocket().h, config.(*rbTLSContext), string(host), bool(server)) }

      #: () -> BasicSocket::Handle__
      def __tls = @tls || raise(SSLError, "SSL session is not started yet")

      #: () -> BasicSocket
      def to_io = @io

      #: () -> String?
      def ssl_version
        tls = @tls
        tls && SSLSocket.__version_name(tls)
      end

      #: (BasicSocket::Handle__) -> String
      def self.__version_name(tls) = %x{ String(rbTLSVersion(tls)) }

      #: () -> Float?
      def timeout = @io.timeout

      #: (Float?) -> void
      def timeout=(seconds)
        @io.timeout = seconds
      end

      #: () -> bool
      def sync = true

      #: (bool) -> bool
      def sync=(on)
        on
      end

      #: (untyped) -> Integer
      def write(x) = __tls.write(x)

      #: (untyped) -> Integer
      def syswrite(x) = __tls.write(x)

      #: (String, ?exception: bool) -> Integer
      def write_nonblock(str, exception: true) = __tls.write(str)

      #: (untyped) -> self
      def <<(x)
        __tls.write(x)
        self
      end

      #: () -> self
      def flush = self

      #: () -> String?
      def gets = __tls.gets

      #: (String?) -> String?
      def __gets_1(sep) = sep.nil? ? __tls.read_all : (sep == "
" ? __tls.gets : __tls.gets_sep(sep))

      #: () -> String
      def read = __tls.read_all

      #: (Integer) -> String?
      def __read_1(n) = __tls.read(n)

      #: () -> String
      def readline
        line = gets
        raise EOFError, "end of file reached" unless line

        line
      end

      #: (Integer) -> String
      def readpartial(n)
        s = __tls.readpartial(n)
        raise EOFError, "end of file reached" unless s

        s
      end

      #: (Integer) -> String
      def sysread(n) = readpartial(n)

      #: (Integer, ?String?, ?exception: bool) -> String?
      def read_nonblock(maxlen, buf = nil, exception: true)
        s = __tls.readpartial(maxlen)
        raise EOFError, "end of file reached" if s.nil? && exception

        s
      end

      #: () -> bool
      def eof? = __tls.eof?

      #: () -> bool
      def eof = __tls.eof?

      #: (Integer, Integer, untyped) -> Integer
      def setsockopt(level, optname, optval) = @io.setsockopt(level, optname, optval)

      # Ends the TLS session; the socket under it closes too only with sync_close.
      #: () -> nil
      def close
        @tls&.close
        @io.close if sync_close
        nil
      end

      #: () -> bool
      def closed? = @io.closed?
    end
  end

  module HMAC
    # A digest is named by a String ("SHA256"); OpenSSL::Digest objects are not modelled.
    #: (String, String, String) -> String
    def self.digest(digest, key, data) = %x{ String(rbHMAC(string(digest), string(key), string(data))) }

    #: (String, String, String) -> String
    def self.hexdigest(digest, key, data) = %x{ String(hex.EncodeToString([]byte(rbHMAC(string(digest), string(key), string(data))))) }
  end

  # OpenSSL::Digest over the same Go hashes as Digest::*: a name ("sha256", any case) or another Digest picks the
  # algorithm; the bytes fed in are kept and summed when asked for.
  class Digest < Object
    class DigestError < OpenSSLError; end

    #: (String | Digest, ?String?) -> void
    def initialize(name, data = nil)
      @algo = name.is_a?(Digest) ? name.name : Digest.__canon(name.to_s) #: String
      @data = "" #: String
      update(data) if data
    end

    #: (String) -> String
    def self.__canon(name)
      algo = name.upcase.delete("-")
      raise DigestError, "unsupported digest algorithm: #{name}: unsupported (Global default library context, Algorithm (#{name} : 0), Properties (<null>))" unless %w[MD5 SHA1 SHA256 SHA384 SHA512].include?(algo)
      algo
    end

    # @binary
    #: (String, String) -> String
    def self.__sum(algo, data) = %x{ String(rbDigestSum(string(algo), []byte(data))) }

    # @binary
    #: (String, String) -> String
    def self.digest(name, data) = Digest.__sum(Digest.__canon(name), data)

    #: (String, String) -> String
    def self.hexdigest(name, data) = Digest.digest(name, data).unpack1("H*").to_s

    #: (String, String) -> String
    def self.base64digest(name, data) = [Digest.digest(name, data)].pack("m0")

    #: (String) -> self
    def update(s)
      @data += s
      self
    end

    #: (String) -> self
    def <<(s) = update(s)

    #: () -> self
    def reset
      @data = ""
      self
    end

    #: () -> String
    def name = @algo

    # @binary
    #: () -> String
    def digest = Digest.__sum(@algo, @data)

    #: () -> String
    def hexdigest = digest.unpack1("H*").to_s

    #: () -> String
    def base64digest = [digest].pack("m0")

    #: () -> String
    def to_s = hexdigest

    #: () -> Integer
    def digest_length = digest.bytesize

    #: () -> Integer
    def block_length = @algo == "SHA384" || @algo == "SHA512" ? 128 : 64

    class MD5 < Digest
      #: (?String?) -> void
      def initialize(data = nil) = super("MD5", data)
    end

    class SHA1 < Digest
      #: (?String?) -> void
      def initialize(data = nil) = super("SHA1", data)
    end

    class SHA256 < Digest
      #: (?String?) -> void
      def initialize(data = nil) = super("SHA256", data)
    end

    class SHA384 < Digest
      #: (?String?) -> void
      def initialize(data = nil) = super("SHA384", data)
    end

    class SHA512 < Digest
      #: (?String?) -> void
      def initialize(data = nil) = super("SHA512", data)
    end
  end

  module PKCS5
    #: (String, String, Integer, Integer, String) -> String
    def self.pbkdf2_hmac(pass, salt, iter, keylen, digest) = %x{ String(rbPBKDF2(string(pass), string(salt), int(iter), int(keylen), string(digest))) }
  end

  module X509
    class CertificateError < OpenSSLError; end

    # @go_type struct { c *x509.Certificate }
    class Certificate < Object
      # The first certificate of a PEM text, or a DER one.
      #: (String) -> Certificate
      def self.new(data) = %x{ return &OpenSSL_X509_Certificate{c: rbX509Parse(string(data))} }

      #: () -> String
      def to_pem = %x{ String(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: self.c.Raw})) }

      #: () -> String
      def to_der = %x{ String(self.c.Raw) }
    end
  end

  module PKey
    # ponytail: RSA keys only, as RSA.new; an EC key raises PKeyError.
    #: (String) -> OpenSSL::PKey::RSA
    def self.read(pem) = RSA.new(pem)

    class PKeyError < OpenSSLError; end
    RSAError = PKeyError

    # @go_type struct { pub *rsa.PublicKey; priv *rsa.PrivateKey }
    class RSA < Object
      #: (String) -> RSA
      def self.new(pem) = %x{ return rbRSAParse(string(pem)) }

      #: () -> bool
      def public? = true

      #: () -> bool
      def private? = %x{ Boolean(self.priv != nil) }

      #: (String, String, String) -> bool
      def verify(digest, signature, data) = %x{
        h, sum := rbRSAHash(string(digest), string(data))
        return Boolean(rsa.VerifyPKCS1v15(self.pub, h, sum, []byte(signature)) == nil)
      }

      # ponytail: Go's MGF1 always uses the message digest, so another mgf1_hash returns false; upgrade is a hand-rolled EMSA-PSS decode.
      #: (String, String, String, ?salt_length: untyped, ?mgf1_hash: String?) -> bool
      def verify_pss(digest, signature, data, salt_length: :auto, mgf1_hash: nil) = %x{
        h, sum := rbRSAHash(string(digest), string(data))
        if mgf1_hash != nil && rbRSAHashName(string(*mgf1_hash)) != rbRSAHashName(string(digest)) {
          return false
        }
        return Boolean(rsa.VerifyPSS(self.pub, h, sum, []byte(signature), &rsa.PSSOptions{SaltLength: rbRSASaltLength(salt_length, h)}) == nil)
      }
    end
  end
end
