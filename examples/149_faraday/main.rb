# rbs_inline: enabled

# trace: Faraday registers its middleware and adapters by name and loads them when they are first asked for, so rugaroo compiles what an MRI run loads (decision 296)

# The unmodified Faraday gem: a client with JSON middleware talking to a small server in the same program.
require "json"
require "socket"
require "faraday"

server = TCPServer.new("127.0.0.1", 0)
port = server.addr[1]

Thread.new do
  loop do
    client = server.accept
    request = client.gets.to_s
    size = 0
    while (line = client.gets) && line != "\r\n"
      size = line.split(" ")[1].to_i if line.downcase.start_with?("content-length")
    end
    verb, path = request.split(" ")
    status = path.to_s.start_with?("/missing") ? "404 Not Found" : "200 OK"
    answer = JSON.generate({ "verb" => verb, "path" => path, "body" => client.read(size) })
    client.write "HTTP/1.1 #{status}\r\nContent-Type: application/json\r\nContent-Length: #{answer.bytesize}\r\nConnection: close\r\n\r\n#{answer}"
    client.close
  end
end

conn = Faraday.new("http://127.0.0.1:#{port}", headers: { "Authorization" => "token" }) do |f|
  f.request :json
  f.response :json
end

created = conn.post("/books", { title: "Ruby" })
puts created.status
p created.body

found = conn.get("/books", { q: "go ruby", page: 2 })
p found.success?, found.body["path"]

missing = conn.get("/missing")
p missing.success?, missing.status

begin
  Faraday.new("http://127.0.0.1:1").get("/")
rescue Faraday::ConnectionFailed => e
  puts e.class
end
