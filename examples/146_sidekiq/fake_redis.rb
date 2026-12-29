# rbs_inline: enabled

require "socket"

# Enough of a Redis server for Sidekiq, so the example runs without one: strings, lists, sorted sets and sets, blocking
# pops and transactions. Anything it does not know (hashes, metrics) answers OK. Its clock runs far ahead, so a retry
# or a job scheduled for later is due at once.
class FakeRedis
  #: () -> void
  def initialize
    @server = TCPServer.new("127.0.0.1", 0)
    @lock = Mutex.new
    @pushed = ConditionVariable.new
    @counts = Hash.new(0) #: Hash[String, Integer]
    @lists = Hash.new { |hash, key| hash[key] = [] } #: Hash[String, Array[String]]
    @sorted = Hash.new { |hash, key| hash[key] = [] } #: Hash[String, Array[String]]
    Thread.new { loop { accept(@server.accept) } }
  end

  #: () -> Integer
  def port = Integer(@server.addr[1])

  private

  #: (TCPSocket) -> void
  def accept(client)
    Thread.new do
      queued = nil #: Array[Array[String]]?
      while (command = read_command(client))
        waiting = queued
        if command.first == "MULTI"
          queued = []
          client.write("+OK\r\n")
        elsif command.first == "EXEC" && waiting
          queued = nil
          client.write("*#{waiting.size}\r\n#{waiting.map { |each| reply(each) }.join}")
        elsif waiting
          waiting << command
          client.write("+QUEUED\r\n")
        else
          client.write(reply(command))
        end
      end
      client.close
    rescue SystemCallError, IOError
      client.close # the client hung up
    end
  end

  #: (TCPSocket) -> Array[String]?
  def read_command(client)
    head = client.gets
    return nil if head.nil?

    Array.new(head.delete_prefix("*").to_i) do
      size = client.gets.to_s.delete_prefix("$").to_i
      client.read(size + 2).to_s.byteslice(0, size).to_s.force_encoding("UTF-8")
    end
  end

  #: (Array[String]) -> String
  def reply(command)
    name = command.fetch(0).upcase
    return pop(command[1..-2] || [], command.fetch(-1).to_f) if name == "BRPOP"

    @lock.synchronize { answer(name, command[1].to_s, command.drop(2)) }
  end

  #: (String, String, Array[String]) -> String
  def answer(name, key, args)
    case name
    when "HELLO" then "%2\r\n+server\r\n+fake\r\n+proto\r\n:3\r\n"
    when "INFO" then bulk("redis_version:7.4.0\r\nmaxmemory_policy:noeviction\r\n")
    when "PING" then "+PONG\r\n"
    when "GET" then bulk(@counts.key?(key) ? @counts[key].to_s : nil)
    when "INCRBY" then integer(@counts[key] += args.fetch(0).to_i)
    when "LPUSH"
      args.each { |job| @lists[key].unshift(job) }
      @pushed.broadcast
      integer(@lists[key].size)
    when "ZADD"
      @sorted[key] << args.fetch(1)
      integer(1)
    when "ZCARD" then integer(@sorted[key].size)
    when "SCRIPT" then bulk("sha-of-zpopbyscore")
    when "EVALSHA" then bulk(@sorted[args.fetch(1)].shift) # the one script Sidekiq loads: pop what is due
    when "SSCAN" then "*2\r\n$1\r\n0\r\n*0\r\n"
    when "SADD", "SREM", "EXISTS", "EXPIRE", "UNLINK", "HSET", "SCARD" then integer(1)
    when "RPOP" then bulk(nil)
    else "+OK\r\n"
    end
  end

  # Waits up to seconds for a job on any of the queues.
  #: (Array[String], Float) -> String
  def pop(queues, seconds)
    deadline = now + seconds
    @lock.synchronize do
      queue = nil #: String?
      while (queue = queues.find { |name| !@lists[name].empty? }).nil? && now < deadline
        @pushed.wait(@lock, deadline - now)
      end
      queue ? "*2\r\n#{bulk(queue)}#{bulk(@lists[queue].pop)}" : bulk(nil)
    end
  end

  #: () -> Float
  def now = Process.clock_gettime(Process::CLOCK_MONOTONIC)

  #: (Integer) -> String
  def integer(value) = ":#{value}\r\n"

  #: (String?) -> String
  def bulk(value) = value.nil? ? "_\r\n" : "$#{value.bytesize}\r\n#{value}\r\n"
end
