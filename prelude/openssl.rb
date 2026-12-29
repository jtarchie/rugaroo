# rbs_inline: enabled

require_relative "openssl_ssl"

# Only RSA public-key verify (Homebrew's JWS check), Digest, HMAC, PBKDF2 and SSL verify modes: no signing, keygen or TLS (decisions 281, 404).
module OpenSSL
  class OpenSSLError < StandardError; end

  module SSL
    class SSLError < OpenSSLError; end # for a client's `rescue`; nothing raises it while there is no TLS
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

  module PKey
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
