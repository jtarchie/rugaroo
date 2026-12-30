# rbs_inline: enabled

# What net/http needs of OpenSSL, shared with openssl so net/http stays small: verify_mode's constants, the error a failed
# TLS connection raises, and the certificate store cert_store= takes.
module OpenSSL
  class OpenSSLError < StandardError; end

  module SSL
    class SSLError < OpenSSLError; end

    VERIFY_NONE = 0
    VERIFY_PEER = 1
  end

  module X509
    class StoreError < OpenSSLError; end

    # The certificates to trust: files, and the system's once set_default_paths is called.
    class Store < Object
      #: () -> void
      def initialize
        @files = [] #: Array[String]
        @defaults = false
      end

      #: () -> void
      def set_default_paths
        @defaults = true
      end

      #: (String) -> self
      def add_file(path)
        raise StoreError, "X509_LOOKUP_load_file: No such file or directory" unless File.file?(path)

        @files << path
        self
      end

      #: () -> Array[String]
      def __files = @files

      #: () -> bool
      def __defaults = @defaults
    end
  end
end
