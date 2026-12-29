# rbs_inline: enabled

# Enqueues COUNT jobs of one kind, runs them on Sidekiq's threads and prints the seconds from the server's start to the
# last job's end: `main.rb URL KIND COUNT CONCURRENCY`. scripts/benchmark-sidekiq runs it under MRI and rugaroo.
require "digest"
require "json"
require "logger"
require "sidekiq"
require "sidekiq/embedded"

# Counts finished jobs; the last one hands the main thread the time (Sidekiq's embedded server sleeps 0.2 s as it starts,
# so the main thread may look later than that).
class Finished
  #: (Integer) -> void
  def initialize(left)
    @left = left
    @lock = Mutex.new
    @done = Thread::Queue.new #: Thread::Queue[Float]
  end

  #: () -> void
  def one
    @lock.synchronize do
      @left -= 1
      @done << Process.clock_gettime(Process::CLOCK_MONOTONIC) if @left.zero?
    end
  end

  #: () -> Float
  def wait = @done.pop || 0.0
end

FINISHED = Finished.new(ARGV.fetch(2, "0").to_i)

# Nothing but Sidekiq's own work: fetch, parse, middleware, acknowledge.
class NoopJob
  include Sidekiq::Job

  #: (Integer) -> void
  def perform(_number) = FINISHED.one
end

# JSON, which MRI does in C: build a document, then serialize and parse it five times.
class JsonJob
  include Sidekiq::Job

  #: (Integer) -> void
  def perform(number)
    rows = Array.new(400) { |i| { "id" => i, "name" => "item #{i * number}", "price" => i * 1.5 } }
    total = 0
    5.times { total += JSON.parse(JSON.generate(rows)).size }
    Digest::SHA256.hexdigest("#{number}:#{total}")
    FINISHED.one
  end
end

# Plain Ruby: total an order book by customer, rank the customers and write a report.
class RubyJob
  include Sidekiq::Job

  #: (Integer) -> void
  def perform(number)
    totals = Hash.new(0) #: Hash[String, Integer]
    seed = number + 1
    2000.times do |i|
      seed = ((seed * 1_103_515_245) + 12_345) % 2_147_483_648
      cents = (seed % 9_000) + 100
      fee = (cents * 5 / 100) + (cents * 3 / 100) + 20
      totals["customer #{seed % 97}"] += cents - fee if i % 7 != 3
    end
    lines = totals.sort_by { |name, cents| [-cents, name] }.first(20).map { |name, cents| "#{name}: $#{cents / 100}.#{(cents % 100).to_s.rjust(2, "0")}" }
    raise "empty report" if lines.join("\n").empty?

    FINISHED.one
  end
end

# Waits, as a job calling another service does.
class IoJob
  include Sidekiq::Job

  #: (Integer) -> void
  def perform(_number)
    sleep 0.01
    FINISHED.one
  end
end

#: (String, String, Integer, Integer) -> void
def run(url, kind, count, concurrency)
  server = Sidekiq.configure_embed do |config|
    config.redis = { url: url }
    config.logger.level = Logger::FATAL
    config.concurrency = concurrency
  end

  count.times do |i|
    case kind
    when "noop" then NoopJob.perform_async(i)
    when "json" then JsonJob.perform_async(i)
    when "ruby" then RubyJob.perform_async(i)
    else IoJob.perform_async(i)
    end
  end

  start = Process.clock_gettime(Process::CLOCK_MONOTONIC)
  server.run
  puts FINISHED.wait - start
  server.stop
end

# Compiling runs the program's top level under MRI, without arguments.
run(ARGV.fetch(0), ARGV.fetch(1), ARGV.fetch(2).to_i, ARGV.fetch(3).to_i) if ARGV.size == 4
