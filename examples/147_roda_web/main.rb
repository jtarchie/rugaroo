# rbs_inline: enabled

# The unmodified roda gem on rack, served by rackup's WEBrick handler and driven by Net::HTTP in the same process. Each route block's parameter has the type its matcher captures: Integer for `Integer`, String for `String`.
require "roda"
require "net/http"
require "rackup"
require "webrick"

class App < Roda
  plugin :json
  plugin :halt
  plugin :all_verbs

  route do |r|
    r.root { "home" }

    r.on "users", Integer do |id|
      r.get { { id: id * 2 } }
      r.delete { "deleted #{id + 1}" }
    end

    r.on "names", String do |name|
      name.upcase
    end

    r.is "add", Integer, Integer do |a, b|
      (a + b).to_s
    end

    r.get("old") { r.redirect "/names/new" }
    r.get("secret") { r.halt 403, "no entry" }
    r.post("items") do
      response.status = 201
      "created #{r.params["name"]}"
    end
  end
end

ready = Queue.new #: Queue[WEBrick::HTTPServer]
thread = Thread.new do
  Rackup::Handler::WEBrick.run(App, Host: "127.0.0.1", Port: 0) { |server| ready << server }
end
server = ready.pop || raise("the server did not start")

http = Net::HTTP.new("127.0.0.1", server.config[:Port])
form = { "Content-Type" => "application/x-www-form-urlencoded" }
[
  http.get("/"),
  http.get("/users/21"),
  http.delete("/users/7"),
  http.get("/users/bob"),
  http.get("/names/bob"),
  http.get("/add/2/40"),
  http.get("/old"),
  http.get("/secret"),
  http.post("/items", URI.encode_www_form("name" => "a b"), form),
  http.get("/missing")
].each do |res|
  puts "#{res.code} #{res["content-type"].inspect} #{res["location"]&.sub(/:\d+/, ":PORT").inspect} #{res.body.to_s.inspect}"
end

server.shutdown
thread.join
puts "stopped"
