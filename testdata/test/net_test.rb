# rbs_inline: enabled

require "minitest/autorun"
require "net/http"
require "open-uri"
require "openssl"
require "rackup"
require "socket"
require "stringio"
require "tmpdir"
require "webrick"

module NetTests
  # Ports differ between MRI and rugaroo runs, so messages holding one go through net_unport.
  class OpenURITest < Minitest::Test
    #: (String, Integer) -> String
    def net_unport(s, port) = s.sub(":#{port}", ":PORT")

    def net_server
      server = WEBrick::HTTPServer.new(Port: 0, BindAddress: "127.0.0.1")
      server.mount_proc("/") do |req, res|
        case req.path
        when "/hello"
          res["Content-Type"] = "text/plain"
          res.body = "hello\nworld\n"
        when "/echo"
          res["Content-Type"] = "text/plain; charset=UTF-8"
          res.body = "#{req["User-Agent"]}|#{req["X-Token"]}"
        when "/meta"
          res["Content-Type"] = "Text/HTML; Charset=\"ISO-8859-1\""
          res["Last-Modified"] = "Sat, 01 Jan 2022 10:20:30 GMT"
          res["Content-Encoding"] = "X-Custom"
          res["X-Thing"] = "a"
          res.cookies << WEBrick::Cookie.new("a", "1")
          res.cookies << WEBrick::Cookie.new("b", "2")
          res.body = "meta"
        when "/bin"
          res.body = "\x00\x01"
        when "/bare"
          res["Content-Type"] = "text"
          res.body = "bare"
        when "/auth"
          if req["Authorization"] == "Basic YWxpY2U6c2VjcmV0"
            res.body = "welcome"
          else
            res.status = 401
            res.body = "nope"
          end
        when "/redirect"
          res.set_redirect(WEBrick::HTTPStatus::Found, "/hello")
        when "/moved"
          res.set_redirect(WEBrick::HTTPStatus::MovedPermanently, "/redirect")
        when "/auth-redirect"
          res.set_redirect(WEBrick::HTTPStatus::Found, "/auth")
        when "/loop/a"
          res.set_redirect(WEBrick::HTTPStatus::Found, "/loop/b")
        when "/loop/b"
          res.set_redirect(WEBrick::HTTPStatus::Found, "/loop/a")
        when "/forbidden"
          res.set_redirect(WEBrick::HTTPStatus::Found, "file:///etc/hosts")
        when "/boom"
          res.status = 500
          res.body = "boom"
        else
          res.status = 404
          res.body = "no such page"
        end
      end
      server
    end

    def test_block_and_blockless
      server = net_server
      thread = Thread.new { server.start }
      port = server.config[:Port]
      base = "http://127.0.0.1:#{port}"

      lines = [] #: Array[String]
      got = URI.open("#{base}/hello") do |f|
        assert_equal ["200", "OK"], f.status
        assert_equal "text/plain", f.content_type
        assert_equal "utf-8", f.charset
        assert_equal "/hello", f.base_uri&.path
        assert_equal "hello\n", f.gets
        f.each_line { |l| lines << l }
        assert_equal true, f.eof?
        f.rewind
        assert_equal ["hello\n", "world\n"], f.readlines
        "done"
      end
      assert_equal "done", got
      assert_equal ["world\n"], lines

      io = URI.open("#{base}/hello")
      assert_equal "hello\nworld\n", io.read
      assert_equal StringIO, io.class
      assert_equal true, io.is_a?(StringIO)
      io.close

      assert_equal "hello\nworld\n", URI.open("#{base}/hello", "r", &:read)
      assert_equal "hello\nworld\n", URI.open("#{base}/hello", "rb").read
      server.shutdown
      thread.join
    end

    def test_headers_and_options
      server = net_server
      thread = Thread.new { server.start }
      port = server.config[:Port]
      base = "http://127.0.0.1:#{port}"

      assert_equal "Ruby|", URI.open("#{base}/echo").read
      assert_equal "rugaroo|t1", URI.open("#{base}/echo", "User-Agent" => "rugaroo", "X-Token" => "t1").read
      assert_equal "rugaroo|", URI.open("#{base}/echo", "r", "User-Agent" => "rugaroo", read_timeout: 5, open_timeout: 5).read
      headers = { "X-Token" => "t2" }
      assert_equal "Ruby|t2", URI.open("#{base}/echo", headers).read
      assert_equal "Ruby|t4", URI.open("#{base}/echo", { "X-Token" => "t4", redirect: true }).read
      assert_equal "Ruby|", URI.open("#{base}/echo", ssl_verify_mode: OpenSSL::SSL::VERIFY_NONE).read

      assert_equal "welcome", URI.open("#{base}/auth", http_basic_authentication: ["alice", "secret"]).read
      # dropped on redirect, as MRI does
      begin
        URI.open("#{base}/auth-redirect", http_basic_authentication: ["alice", "secret"])
        flunk "no error"
      rescue OpenURI::HTTPError => e
        assert_equal "401 Unauthorized", e.message
      end

      lengths = [] #: Array[Integer?]
      sizes = [] #: Array[Integer]
      URI.open("#{base}/hello",
               content_length_proc: ->(n) { lengths << n },
               progress_proc: ->(n) { sizes << n }) { |f| f.read }
      assert_equal [12], lengths
      assert_equal [12], sizes
      server.shutdown
      thread.join
    end

    def test_meta
      server = net_server
      thread = Thread.new { server.start }
      port = server.config[:Port]
      base = "http://127.0.0.1:#{port}"

      URI.open("#{base}/meta") do |f|
        assert_equal "text/html", f.content_type
        assert_equal "iso-8859-1", f.charset
        assert_equal ["x-custom"], f.content_encoding
        assert_equal "2022-01-01 10:20:30 UTC", f.last_modified.to_s
        assert_equal "a", f.meta["x-thing"]
        assert_equal "a=1, b=2", f.meta["set-cookie"]
        assert_equal ["a=1", "b=2"], f.metas["set-cookie"]
        assert_equal ["a"], f.metas["x-thing"]
        assert_equal "Text/HTML; Charset=\"ISO-8859-1\"", f.meta["content-type"]
      end
      URI.open("#{base}/bin") do |f|
        assert_equal "application/octet-stream", f.content_type
        assert_nil f.charset
        assert_equal "fallback", f.charset { "fallback" }
        assert_equal [], f.content_encoding
        assert_nil f.last_modified
        assert_equal "\x00\x01", f.read
      end
      URI.open("#{base}/bare") do |f|
        assert_equal "application/octet-stream", f.content_type
        assert_nil f.charset
      end
      server.shutdown
      thread.join
    end

    def test_errors_and_redirects
      server = net_server
      thread = Thread.new { server.start }
      port = server.config[:Port]
      base = "http://127.0.0.1:#{port}"

      begin
        URI.open("#{base}/missing")
        flunk "no error"
      rescue OpenURI::HTTPError => e
        assert_equal "404 Not Found", e.message
        assert_equal ["404", "Not Found"], e.io.status
        assert_equal "no such page", e.io.read
        assert_nil e.io.base_uri
      end

      begin
        URI.open("#{base}/boom")
        flunk "no error"
      rescue OpenURI::HTTPError => boom
        assert_equal "500 Internal Server Error", boom.message
        assert_equal true, boom.is_a?(StandardError)
      end

      URI.open("#{base}/moved") do |f|
        assert_equal "/hello", f.base_uri&.path
        assert_equal ["200", "OK"], f.status
        assert_equal "hello\nworld\n", f.read
      end

      begin
        URI.open("#{base}/redirect", redirect: false)
        flunk "no error"
      rescue OpenURI::HTTPRedirect => redir
        assert_equal "302 Found", redir.message
        assert_equal "/hello", redir.uri.path
        assert_equal ["302", "Found"], redir.io.status
        assert_equal true, redir.is_a?(OpenURI::HTTPError)
      end

      begin
        URI.open("#{base}/moved", max_redirects: 1)
        flunk "no error"
      rescue OpenURI::TooManyRedirects => many
        assert_equal "Too many redirects", many.message
        assert_equal ["302", "Found"], many.io.status
      end

      begin
        URI.open("#{base}/loop/a")
        flunk "no error"
      rescue RuntimeError => loop_err
        assert_equal "HTTP redirection loop: http://127.0.0.1:PORT/loop/b", net_unport(loop_err.message, port)
      end

      begin
        URI.open("#{base}/forbidden")
        flunk "no error"
      rescue RuntimeError => forbidden
        assert_equal "redirection forbidden: http://127.0.0.1:PORT/forbidden -> file:///etc/hosts", net_unport(forbidden.message, port)
      end
      server.shutdown
      thread.join
    end

    def test_uri_open_and_read
      server = net_server
      thread = Thread.new { server.start }
      port = server.config[:Port]

      uri = URI("http://127.0.0.1:#{port}/echo")
      assert_equal "Ruby|", uri.read
      assert_equal "x|", uri.read("User-Agent" => "x")
      assert_equal "Ruby|", uri.open(&:read)
      io = uri.open("X-Token" => "t3")
      assert_equal "Ruby|t3", io.read
      assert_equal "/echo", io.base_uri&.path
      assert_equal "Ruby|", URI.open(uri).read
      server.shutdown
      thread.join
    end

    def test_local_file_and_mode
      Dir.mktmpdir do |dir|
        path = File.join(dir, "local.txt")
        File.write(path, "one\ntwo\n")
        assert_equal "one\ntwo\n", URI.open(path, &:read)
        f = URI.open(path)
        assert_equal "one\n", f.gets
        f.close
      end

      begin
        StringIO.new("x").last_modified
        flunk "no error"
      rescue NoMethodError => nm
        assert_equal "undefined method 'last_modified' for an instance of StringIO", nm.message
      end

      # the redirect check prints the target, so an empty authority must survive to_s
      assert_equal "", URI("file:///etc/hosts").host
      assert_equal "file:///etc/hosts", URI("file:///etc/hosts").to_s

      mode = "w"
      begin
        URI.open("http://127.0.0.1:1/x", mode)
        flunk "no error"
      rescue ArgumentError => e
        assert_equal "invalid access mode w (URI::HTTP resource is read only.)", e.message
      end
    end
  end

  # Rackup::Handler::WEBrick (decision 174): what a Rack app sees in env, and how its response goes out.
  class RackTest < Minitest::Test
    #: (untyped) { (Net::HTTP, Integer) -> void } -> void
    def net_rack(app)
      ready = Queue.new #: Queue[WEBrick::HTTPServer]
      thread = Thread.new { Rackup::Handler::WEBrick.run(app, Host: "127.0.0.1", Port: 0) { |s| ready << s } }
      server = ready.pop || raise("the server did not start")
      port = server.config[:Port] #: Integer
      yield Net::HTTP.new("127.0.0.1", port), port
      Rackup::Handler::WEBrick.shutdown
      thread.join
    end

    def test_env
      keys = %w[REQUEST_METHOD SCRIPT_NAME PATH_INFO QUERY_STRING SERVER_NAME SERVER_PROTOCOL CONTENT_TYPE CONTENT_LENGTH HTTP_X_TOKEN rack.url_scheme]
      app = ->(env) { [200, { "content-type" => "text/plain" }, [keys.map { |k| env[k].inspect }.join(" "), " #{env["SERVER_PORT"]} #{env["HTTP_HOST"]} #{env.fetch("rack.input").read.inspect} #{env["rack.errors"] == $stderr}"]] } #: ^(Hash[String, untyped]) -> untyped
      net_rack(app) do |http, port|
        body = http.get("/a%20b/c").body.to_s.gsub(port.to_s, "PORT")
        assert_equal "\"GET\" \"\" \"/a%20b/c\" \"\" \"127.0.0.1\" \"HTTP/1.1\" nil nil nil \"http\" PORT 127.0.0.1:PORT \"\" true", body
        res = http.post("/f?x=1&y", "k=v w", { "Content-Type" => "application/x-www-form-urlencoded", "X-Token" => "t" })
        body = res.body.to_s.gsub(port.to_s, "PORT")
        assert_equal "\"POST\" \"\" \"/f\" \"x=1&y\" \"127.0.0.1\" \"HTTP/1.1\" \"application/x-www-form-urlencoded\" \"5\" \"t\" \"http\" PORT 127.0.0.1:PORT \"k=v w\" true", body
      end
    end

    def test_response
      app = lambda do |env|
        case env["PATH_INFO"]
        when "/boom" then raise "boom"
        when "/rack" then [204, { "rack.hidden" => "x", "x-multi" => ["a", "b"] }, []]
        else [418, { "set-cookie" => ["a=1", "b=2"], "content-length" => "2" }, ["hi"]]
        end
      end #: ^(Hash[String, untyped]) -> untyped
      net_rack(app) do |http, _|
        res = http.get("/")
        assert_equal ["418", "hi", ["a=1", "b=2"], "2", nil], [res.code, res.body, res.get_fields("set-cookie"), res["content-length"], res["content-type"]]
        res = http.head("/")
        assert_equal ["418", "", "2"], [res.code, res.body.to_s, res["content-length"]] # MRI's body is nil, rugaroo's Net::HTTP ""
        res = http.get("/rack")
        assert_equal ["204", "", nil, "a, b"], [res.code, res.body.to_s, res["rack.hidden"], res["x-multi"]]
        assert_equal "500", http.get("/boom").code
      end
    end

    # error! raises by status class, value answers nil for a 2xx and raises otherwise (rubocop's RemoteConfig)
    def test_error_bang_and_value
      app = lambda do |env|
        case env["PATH_INFO"]
        when "/ok" then [200, {}, ["ok"]]
        when "/moved" then [301, { "location" => "/ok" }, []]
        when "/boom" then raise "boom"
        else [404, {}, ["no"]]
        end
      end #: ^(Hash[String, untyped]) -> untyped
      net_rack(app) do |http, _|
        res = http.get("/missing")
        err = assert_raises(Net::HTTPClientException) { res.error! }
        assert_equal ["404 \"Not Found\"", true, true], [err.message, err.response.equal?(res), err.is_a?(Net::HTTPExceptions)]
        assert_raises(Net::HTTPClientException) { res.value }
        assert_nil http.get("/ok").value
        assert_raises(Net::HTTPError) { http.get("/ok").error! }
        assert_raises(Net::HTTPRetriableError) { http.get("/moved").value }
        assert_raises(Net::HTTPFatalError) { http.get("/boom").error! }
        assert_kind_of Net::ProtocolError, err
      end
    end
  end

  # WEBrick refuses a request line past MAX_URI_LENGTH (2083) with 414 and request line plus headers past MAX_HEADER_LENGTH (112 KiB) with 413.
  class LimitsTest < Minitest::Test
    #: (Integer, String) -> String?
    def net_status(port, request)
      sock = TCPSocket.new("127.0.0.1", port)
      sock.write request
      line = sock.gets
      sock.close
      line&.split(" ")&.at(1)
    end

    def test_request_line_and_header_limits
      server = WEBrick::HTTPServer.new(Port: 0, BindAddress: "127.0.0.1")
      server.mount_proc("/") { |_req, res| res.body = "ok" }
      thread = Thread.new { server.start }
      port = server.config[:Port]
      tail = " HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"
      assert_equal "200", net_status(port, "GET /#{"a" * 1000}#{tail}")
      assert_equal "414", net_status(port, "GET /#{"a" * 2100}#{tail}")
      assert_equal "200", net_status(port, "GET / HTTP/1.1\r\nHost: x\r\nX-Pad: #{"a" * 50_000}\r\nConnection: close\r\n\r\n")
      assert_equal "413", net_status(port, "GET / HTTP/1.1\r\nHost: x\r\nX-Pad: #{"a" * 130_000}\r\nConnection: close\r\n\r\n")
      server.shutdown
      thread.join
    end

    # A repeated header keeps its values apart in `header`; `each` and `[]` join them, as MRI's WEBrick does.
    def test_repeated_header_fields
      got = Queue.new #: Queue[String]
      server = WEBrick::HTTPServer.new(Port: 0, BindAddress: "127.0.0.1")
      server.mount_proc("/") do |req, res|
        pairs = [] #: Array[String]
        req.each { |k, v| pairs << "#{k}=#{v}" if k == "x-a" }
        got << "#{req.header["x-a"].inspect} #{pairs.join} #{req["x-a"]}"
        res.body = "ok"
      end
      thread = Thread.new { server.start }
      assert_equal "200", net_status(server.config[:Port], "GET / HTTP/1.1\r\nHost: x\r\nX-A: 1\r\nX-A: 2\r\nConnection: close\r\n\r\n")
      assert_equal '["1", "2"] x-a=1, 2 1, 2', got.pop
      server.shutdown
      thread.join
    end

    # Concurrent requests each run in a Thread of their own: one request's thread-locals are not another's (Snails keeps its DB lease there).
    def test_handler_thread_locals_are_per_request
      bad = Queue.new #: Queue[String]
      server = WEBrick::HTTPServer.new(Port: 0, BindAddress: "127.0.0.1")
      server.mount_proc("/") do |req, res|
        Thread.current[:net_test_path] = req.path
        sleep 0.002
        bad << req.path unless Thread.current[:net_test_path] == req.path && Thread.current != Thread.main
        res.body = "ok"
      end
      thread = Thread.new { server.start }
      port = server.config[:Port]
      clients = (1..8).map do |t|
        Thread.new do
          http = Net::HTTP.new("127.0.0.1", port)
          10.times { |i| http.get("/#{t}-#{i}") }
        end
      end
      clients.each(&:join)
      assert_equal 0, bad.size
      server.shutdown
      thread.join
    end
  end

  # Net::HTTP against a raw TCPServer: the bytes on the wire, which WEBrick hides.
  class RawTest < Minitest::Test
    #: (^(TCPSocket) -> void) { (Integer) -> void } -> void
    def net_raw(handler)
      server = TCPServer.new("127.0.0.1", 0)
      Thread.new do
        loop do
          conn = server.accept
          Thread.new { handler.call(conn) }
        end
      rescue IOError, SystemCallError
        nil
      end
      begin
        yield server.addr[1]
      ensure
        server.close
      end
    end

    #: (TCPSocket) -> String?
    def net_request_line(conn)
      line = conn.gets
      return nil unless line

      h = conn.gets
      h = conn.gets while h && h != "\r\n"
      line.chomp
    end

    # decision 27: the request path is MRI's request-target verbatim; it never reaches the host.
    def test_path_cannot_change_host
      lines = Queue.new #: Queue[String]
      handler = lambda do |conn|
        line = net_request_line(conn)
        lines << line if line
        conn.write "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"
        conn.close
      end #: ^(TCPSocket) -> void
      net_raw(handler) do |port|
        http = Net::HTTP.new("127.0.0.1", port)
        ["@evil.invalid/x", "x", "//evil.invalid/x", "/ok?q=1"].each do |path|
          assert_equal "200", http.get(path).code
          assert_equal "GET #{path} HTTP/1.1", lines.pop
        end
        begin
          http.get("")
          flunk "no error"
        rescue ArgumentError => e
          assert_equal "HTTP request path is empty", e.message
        end
      end
    end

    # A refused connection is MRI's Errno::ECONNREFUSED with its message, not Net::OpenTimeout.
    def test_refused_is_errno
      server = TCPServer.new("127.0.0.1", 0)
      port = server.addr[1]
      server.close
      got = begin
        Net::HTTP.new("127.0.0.1", port).get("/")
        "no error"
      rescue SystemCallError, Timeout::Error => e
        "#{e.class}: #{e.message.gsub(port.to_s, "PORT")}"
      end
      assert_equal "Errno::ECONNREFUSED: Failed to open TCP connection to 127.0.0.1:PORT (Connection refused - connect(2) for \"127.0.0.1\" port PORT)", got
    end

    # A request must not leave its keep-alive connection idle (an fd and two goroutines each): the server sees every one close.
    def test_connection_closed_after_request
      closed = Queue.new #: Queue[Integer]
      handler = lambda do |conn|
        conn.write "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok" while net_request_line(conn)
        closed << 1
        conn.close
      end #: ^(TCPSocket) -> void
      net_raw(handler) do |port|
        http = Net::HTTP.new("127.0.0.1", port)
        3.times { assert_equal "200", http.get("/").code }
        waiter = Thread.new do
          3.times { closed.pop }
          nil
        end
        assert waiter.join(10), "connections left open"
      end
    end

    # The read timeout also covers the body: a stall mid-body is Net::ReadTimeout, not IOError.
    def test_body_stall_is_read_timeout
      release = Queue.new #: Queue[Integer]
      handler = lambda do |conn|
        net_request_line(conn)
        conn.write "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nab"
        release.pop
        conn.close
      end #: ^(TCPSocket) -> void
      net_raw(handler) do |port|
        http = Net::HTTP.new("127.0.0.1", port)
        http.open_timeout = 0.2
        http.read_timeout = 0.2
        got = begin
          http.get("/")
          "none"
        rescue Net::ReadTimeout
          "Net::ReadTimeout"
        rescue => e
          e.class.name.to_s
        ensure
          release << 1
        end
        assert_equal "Net::ReadTimeout", got
      end
    end
  end

  # What an HTTP library builds on: a request made by hand, a session block, a proxy (Faraday's net_http adapter).
  class ClientTest < Minitest::Test
    #: () { (Integer, Queue[String]) -> void } -> void
    def net_echo
      server = TCPServer.new("127.0.0.1", 0)
      port = server.addr[1]
      seen = Queue.new #: Queue[String]
      Thread.new do
        loop do
          conn = server.accept
          line = conn.gets.to_s.chomp
          size = 0
          kept = [] #: Array[String]
          while (header = conn.gets) && header != "\r\n"
            name, value = header.chomp.split(": ", 2)
            size = value.to_i if name.to_s.downcase == "content-length"
            kept << "#{name.to_s.downcase}=#{value}" if %w[x-a proxy-authorization accept].include?(name.to_s.downcase)
          end
          seen << "#{line} #{kept.sort.join(",")} #{conn.read(size)}"
          conn.write "HTTP/1.1 200 OK\r\nX-B: 1\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello"
          conn.close
        end
      rescue IOError, SystemCallError
        nil
      end
      begin
        yield port, seen
      ensure
        server.close
      end
    end

    def test_session_block_and_generic_request
      net_echo do |port, seen|
        http = Net::HTTP.new("127.0.0.1", port, nil)
        http.write_timeout = 5
        http.max_retries = 0
        assert_equal [5, 0, false], [http.write_timeout.to_i, http.max_retries, http.started?]
        req = Net::HTTPGenericRequest.new("POST", true, true, "/p?x=1", { "X-A" => "b" })
        req.body = "data"
        got = [] #: Array[String]
        answer = http.start do |h|
          got << h.started?.to_s
          h.request(req) do |res|
            got << res.code
            res.read_body { |chunk| got << chunk }
            res.each_header { |k, v| got << "#{k}: #{v}" if k == "x-b" }
          end
          42
        end
        assert_equal [42, false, ["true", "200", "hello", "x-b: 1"]], [answer, http.started?, got]
        assert_equal "POST /p?x=1 HTTP/1.1 accept=*/*,x-a=b data", seen.pop
      end
    end

    def test_body_stream_and_class_start
      net_echo do |port, seen|
        req = Net::HTTP::Post.new(URI.parse("http://127.0.0.1:#{port}/q?y=2"))
        req["x-A"] = "c"
        req["Content-Length"] = "3"
        req.body_stream = StringIO.new("abc")
        assert_equal ["c", "/q?y=2", "POST", true], [req["X-a"], req.path, req.method, req.request_body_permitted?]
        body = Net::HTTP.start("127.0.0.1", port, use_ssl: false, read_timeout: 5) { |h| h.request(req).body }
        assert_equal "hello", body
        assert_equal "POST /q?y=2 HTTP/1.1 accept=*/*,x-a=c abc", seen.pop
        put = Net::HTTP::Put.new("/")
        put.body_stream = StringIO.new("a")
        assert_raises(ArgumentError) { Net::HTTP.new("127.0.0.1", port).request(put) }
      end
    end

    def test_proxy
      net_echo do |port, seen|
        http = Net::HTTP.new("example.test", 80, "127.0.0.1", port, "us", "p@")
        assert_equal [true, "hello"], [http.proxy?, http.get("/z").body]
        assert_equal "GET http://example.test/z HTTP/1.1 accept=*/*,proxy-authorization=Basic dXM6cEA= ", seen.pop
      end
    end

    # https to a port that answers in plain text is OpenSSL's error, not an IOError.
    def test_failed_tls_handshake
      server = TCPServer.new("127.0.0.1", 0)
      Thread.new do
        conn = server.accept
        conn.write "HTTP/1.1 400 Bad Request\r\n\r\n"
        conn.readpartial(1024)
        conn.close
      end
      http = Net::HTTP.new("127.0.0.1", server.addr[1])
      http.use_ssl = true
      got = begin
        http.get("/")
        "none"
      rescue OpenSSL::SSL::SSLError => e
        e.message[/wrong version number/].to_s # MRI's names the peer too
      end
      assert_equal "wrong version number", got
      server.close
    end
  end

  # URI's writers check what they are given, as MRI's.
  class URIWriterTest < Minitest::Test
    #: () { (URI::Generic) -> void } -> String
    def net_uri
      u = URI.parse("http://me:pw@h.com:8080/p?q=1#f")
      yield u
      u.to_s
    rescue URI::Error => e
      "#{e.class}: #{e.message}"
    end

    def test_path
      assert_equal "http://me:pw@h.com:8080/a?q=1#f", net_uri { |u| u.path = "/a" }
      assert_equal "http://me:pw@h.com:8080?q=1#f", net_uri { |u| u.path = "" }
      assert_equal "URI::InvalidComponentError: bad component(expected absolute path component): a", net_uri { |u| u.path = "a" }
      assert_equal "URI::InvalidComponentError: bad component(expected absolute path component): /a b", net_uri { |u| u.path = "/a b" }
    end

    def test_query_and_fragment
      assert_equal "http://me:pw@h.com:8080/p?a=1%202#f", net_uri { |u| u.query = "a=1 2" }
      assert_equal "http://me:pw@h.com:8080/p#f", net_uri { |u| u.query = nil }
      assert_equal "URI::InvalidURIError: invalid percent escape: %zz", net_uri { |u| u.query = "a%zz" }
      assert_equal "http://me:pw@h.com:8080/p?q=1#x%20y", net_uri { |u| u.fragment = "x y" }
      assert_equal "http://me:pw@h.com:8080/p?q=1", net_uri { |u| u.fragment = nil }
    end

    def test_authority
      assert_equal "http://e.com:8080/p?q=1#f", net_uri { |u| u.host = "e.com" }
      assert_equal "http://[::1]:8080/p?q=1#f", net_uri { |u| u.hostname = "::1" }
      assert_equal "http://h.com:82/p?q=1#f", net_uri { |u| u.port = "82" }
      assert_equal 'URI::InvalidComponentError: bad component(expected port component): "x"', net_uri { |u| u.port = "x" }
      assert_equal "https://me:pw@h.com:8080/p?q=1#f", net_uri { |u| u.scheme = "HTTPS" }
      assert_equal "http://bob@h.com:8080/p?q=1#f", net_uri { |u| u.user = "bob" }
      assert_equal "URI::InvalidComponentError: bad password component", net_uri { |u| u.password = "p@w" }
      assert_equal "http://a:b@h.com:8080/p?q=1#f", net_uri { |u| u.userinfo = "a:b" }
    end

    #: (untyped) -> String
    def net_kind(v)
      case v
      when String then "string"
      when URI then "uri"
      else "other"
      end
    end

    def test_kind_and_conversion
      u = URI.parse("http://[::1]/")
      assert_equal ["::1", true, false, "b"], [u.hostname, u.absolute?, u.relative?, Kernel.URI("http://b/").host]
      assert_equal %w[uri string other], [net_kind(u), net_kind("a"), net_kind(1)]
      assert_same u, URI(u)
    end

    def test_find_proxy
      env = { "http_proxy" => "http://proxy:3128", "no_proxy" => "internal.test,10.0.0.0/8,.corp.test,h:81" }
      found = %w[http://93.184.216.34/ http://10.1.2.3/ http://127.0.0.1/ https://93.184.216.34/].map do |s|
        URI.parse(s).find_proxy(env)&.to_s
      end
      assert_equal ["http://proxy:3128", nil, nil, nil], found
      used = [["a.corp.test", 80], ["corp.test", 80], ["x.internal.test", 80], ["myinternal.test", 1], ["h", 80], ["h", 81]].map do |host, port|
        URI::Generic.use_proxy?(host, nil, port, env["no_proxy"].to_s)
      end
      assert_equal [false, true, false, true, true, false], used
      assert_raises(URI::BadURIError) { URI.parse("a").find_proxy(env) }
    end
  end
end
