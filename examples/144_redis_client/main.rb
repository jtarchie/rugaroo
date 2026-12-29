# rbs_inline: enabled

# The unmodified redis-client gem (what Sidekiq talks to Redis with) through a driver of our own, simple_connection.rb.
# FakeRedis stands in for the server; against a real one, pass its host and port.
require "redis-client"
require "socket"
require_relative "simple_connection"
require_relative "fake_redis"

#: (Integer) -> void
def demo(port)
  redis = RedisClient.config(host: "127.0.0.1", port: port, driver: SimpleConnection, timeout: 2).new_client
  puts redis.call("PING")
  puts redis.call("SET", "greeting", "héllo\r\nworld")
  p redis.call("GET", "greeting"), redis.call("GET", "missing")
  p redis.call("INCR", "jobs"), redis.call("INCR", "jobs")
  p redis.call("RPUSH", "queue", "a", :b, 3), redis.call("LRANGE", "queue", 0, -1)
  p redis.call("CONFIG", "GET", "*")

  begin
    redis.call("RPUSH", "greeting", "x")
  rescue RedisClient::CommandError => e
    puts "#{e.class}: #{e.code}"
  end
  begin
    redis.call("NOPE")
  rescue RedisClient::CommandError => e
    puts "#{e.class}: #{e.code}"
  end

  # A server that does not answer in time.
  begin
    RedisClient.config(host: "127.0.0.1", port: FakeRedis.new.port, driver: SimpleConnection, timeout: 0.1).new_client.call("BLPOP", "empty", 0)
  rescue RedisClient::ReadTimeoutError => e
    puts e.class
  end
  puts redis.call("PING")
  redis.close

  begin
    RedisClient.config(host: "127.0.0.1", port: 1, driver: SimpleConnection).new_client.call("PING")
  rescue RedisClient::CannotConnectError => e
    puts e.class
  end
end

demo(FakeRedis.new.port)
