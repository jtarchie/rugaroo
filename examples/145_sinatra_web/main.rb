# rbs_inline: enabled

# The unmodified sinatra gem (with rack, mustermann, tilt and rack-protection), served by rackup's WEBrick handler and driven by Net::HTTP in the same process.
require "sinatra/base"
require "json"
require "net/http"
require "rackup"
require "webrick"

module Money
  #: (Float) -> String
  def price(amount) = format("$%.2f", amount)
end

class Shop < Sinatra::Base
  set :show_exceptions, false
  set :raise_errors, false
  set :greeting, "hello"

  helpers Money
  helpers do
    def shout(text) = "#{text.to_s.upcase}!"
  end

  before do
    @seen = (@seen || 0) + 1
    headers "X-Seen" => @seen.to_s
  end
  before("/admin/*") { halt 401, "no entry" }
  after { headers "X-After" => "yes" }

  get("/") { "#{settings.greeting} #{shout("shop")} #{price(2.5)}" }
  get("/users/:id") { "user #{params["id"]} #{params[:id]}" }
  get("/files/*.*") { params["splat"].join(" | ") }
  get(%r{/num/(\d+)}) { |n| "num #{n.to_i + 1}" }
  get("/old") { redirect "/new", 301 }
  get("/admin/panel") { "never" }
  get("/json") do
    content_type :json
    JSON.generate({ ok: true, q: params["q"] })
  end

  post("/items") do
    status 201
    "created #{params[:name]} x#{params["qty"]}"
  end
  delete("/items/:id") { status 204 }

  get("/boom") { raise ArgumentError, "bad input" }
  error(ArgumentError) { "oops: #{env["sinatra.error"].message}" }
  not_found { "nothing at #{request.path_info}" }
end

ready = Queue.new #: Queue[WEBrick::HTTPServer]
thread = Thread.new do
  Rackup::Handler::WEBrick.run(Shop, Host: "127.0.0.1", Port: 0) { |server| ready << server }
end
server = ready.pop || raise("the server did not start")

http = Net::HTTP.new("127.0.0.1", server.config[:Port])
form = { "Content-Type" => "application/x-www-form-urlencoded" }
[
  http.get("/"),
  http.get("/users/42"),
  http.get("/files/docs/readme.txt"),
  http.get("/num/41"),
  http.get("/old"),
  http.get("/admin/panel"),
  http.get("/json?q=a%20b"),
  http.post("/items", URI.encode_www_form("name" => "a b", "qty" => "3"), form),
  http.delete("/items/7"),
  http.get("/boom"),
  http.get("/missing")
].each do |res|
  puts "#{res.code} #{res["content-type"].inspect} #{res["location"]&.sub(/:\d+/, ":PORT").inspect} #{res["x-seen"].inspect} #{res["x-after"].inspect}"
  puts "  #{res.body.to_s.inspect}"
end

server.shutdown
thread.join
puts "stopped"
