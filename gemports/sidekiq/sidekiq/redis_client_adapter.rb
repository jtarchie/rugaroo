# frozen_string_literal: true
# rbs_inline: enabled

require "redis_client"

# rugaroo compiles this in place of sidekiq's own file (decision 608), which builds its client class while it runs
# (RedisClient::Decorator.create, method_missing). This one says the same in classes a compiler can read.
module Sidekiq
  class RedisClientAdapter
    BaseError = RedisClient::Error
    CommandError = RedisClient::CommandError

    # The Redis commands Sidekiq calls by name, on a connection, a pipeline or a transaction.
    class Commands
      #: (untyped) -> void
      def initialize(client)
        @client = client #: untyped
      end

      #: (*untyped) ?{ (untyped) -> untyped } -> untyped
      def call(*args)
        reply = @client.call(*args)
        block_given? ? yield(reply) : reply
      end

      #: (*untyped) -> untyped
      def bitfield(*args) = @client.call("bitfield", *args)
      #: (*untyped) -> untyped
      def bitfield_ro(*args) = @client.call("bitfield_ro", *args)
      #: (*untyped) -> untyped
      def del(*args) = @client.call("del", *args)
      #: (*untyped) -> untyped
      def exists(*args) = @client.call("exists", *args)
      #: (*untyped) -> untyped
      def expire(*args) = @client.call("expire", *args)
      #: (*untyped) -> untyped
      def flushdb(*args) = @client.call("flushdb", *args)
      #: (*untyped) -> untyped
      def get(*args) = @client.call("get", *args)
      #: (*untyped) -> untyped
      def hdel(*args) = @client.call("hdel", *args)
      #: (*untyped) -> untyped
      def hget(*args) = @client.call("hget", *args)
      #: (*untyped) -> untyped
      def hgetall(*args) = @client.call("hgetall", *args)
      #: (*untyped) -> untyped
      def hincrby(*args) = @client.call("hincrby", *args)
      #: (*untyped) -> untyped
      def hlen(*args) = @client.call("hlen", *args)
      #: (*untyped) -> untyped
      def hmget(*args) = @client.call("hmget", *args)
      #: (*untyped) -> untyped
      def hset(*args) = @client.call("hset", *args)
      #: (*untyped) -> untyped
      def hsetnx(*args) = @client.call("hsetnx", *args)
      #: (*untyped) -> untyped
      def incr(*args) = @client.call("incr", *args)
      #: (*untyped) -> untyped
      def incrby(*args) = @client.call("incrby", *args)
      #: (*untyped) -> untyped
      def lindex(*args) = @client.call("lindex", *args)
      #: (*untyped) -> untyped
      def llen(*args) = @client.call("llen", *args)
      #: (*untyped) -> untyped
      def lmove(*args) = @client.call("lmove", *args)
      #: (*untyped) -> untyped
      def lpop(*args) = @client.call("lpop", *args)
      #: (*untyped) -> untyped
      def lpush(*args) = @client.call("lpush", *args)
      #: (*untyped) -> untyped
      def lrange(*args) = @client.call("lrange", *args)
      #: (*untyped) -> untyped
      def lrem(*args) = @client.call("lrem", *args)
      #: (*untyped) -> untyped
      def mget(*args) = @client.call("mget", *args)
      #: (*untyped) -> untyped
      def mset(*args) = @client.call("mset", *args)
      #: (*untyped) -> untyped
      def ping(*args) = @client.call("ping", *args)
      #: (*untyped) -> untyped
      def pttl(*args) = @client.call("pttl", *args)
      #: (*untyped) -> untyped
      def publish(*args) = @client.call("publish", *args)
      #: (*untyped) -> untyped
      def rpop(*args) = @client.call("rpop", *args)
      #: (*untyped) -> untyped
      def rpush(*args) = @client.call("rpush", *args)
      #: (*untyped) -> untyped
      def sadd(*args) = @client.call("sadd", *args)
      #: (*untyped) -> untyped
      def scard(*args) = @client.call("scard", *args)
      #: (*untyped) -> untyped
      def script(*args) = @client.call("script", *args)
      #: (*untyped) -> untyped
      def set(*args) = @client.call("set", *args)
      #: (*untyped) -> untyped
      def sismember(*args) = @client.call("sismember", *args)
      #: (*untyped) -> untyped
      def smembers(*args) = @client.call("smembers", *args)
      #: (*untyped) -> untyped
      def srem(*args) = @client.call("srem", *args)
      #: (*untyped) -> untyped
      def ttl(*args) = @client.call("ttl", *args)
      #: (*untyped) -> untyped
      def type(*args) = @client.call("type", *args)
      #: (*untyped) -> untyped
      def unlink(*args) = @client.call("unlink", *args)
      #: (*untyped) -> untyped
      def zadd(*args) = @client.call("zadd", *args)
      #: (*untyped) -> untyped
      def zcard(*args) = @client.call("zcard", *args)
      #: (*untyped) -> untyped
      def zincrby(*args) = @client.call("zincrby", *args)
      #: (*untyped) -> untyped
      def zrange(*args) = @client.call("zrange", *args)
      #: (*untyped) -> untyped
      def zrem(*args) = @client.call("zrem", *args)
      #: (*untyped) -> untyped
      def zremrangebyrank(*args) = @client.call("zremrangebyrank", *args)
      #: (*untyped) -> untyped
      def zremrangebyscore(*args) = @client.call("zremrangebyscore", *args)
    end

    # What Sidekiq's connection pool holds.
    class CompatClient < Commands
      #: (RedisClient) -> void
      def initialize(redis)
        super
        @redis = redis #: RedisClient
      end

      #: () -> untyped
      def config = @redis.config

      #: () -> void
      def close
        @redis.close
      end

      #: (untyped, *untyped) -> untyped
      def blocking_call(timeout, *args) = @redis.blocking_call(timeout, *args)

      #: () -> untyped
      def info
        call("INFO") { |text| text.to_s.lines(chomp: true).map { |line| line.split(":", 2) }.select { |pair| pair.size == 2 }.to_h }
      end

      #: (String) -> Array[untyped]
      def sscan(key)
        members = [] #: Array[untyped]
        @redis.sscan(key) { |member| members << member }
        members
      end

      #: () { (Commands) -> void } -> untyped
      def pipelined = @redis.pipelined { |pipeline| yield Commands.new(pipeline) }

      #: () { (Commands) -> void } -> untyped
      def multi = @redis.multi { |transaction| yield Commands.new(transaction) }
    end

    #: (Hash[Symbol, untyped]) -> void
    def initialize(options)
      opts = options.dup #: Hash[Symbol, untyped]
      opts.delete(:size)
      opts.delete(:pool_timeout)
      opts[:reconnect_attempts] ||= 1
      @config = RedisClient.config(**opts) #: untyped
    end

    #: () -> CompatClient
    def new_client = CompatClient.new(@config.new_client)
  end
end
