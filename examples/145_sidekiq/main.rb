# rbs_inline: enabled

# The sidekiq gem, client and server in one program: jobs are enqueued, run on Sidekiq's threads, retried and given up on.
# FakeRedis stands in for the server; against a real one, give its URL, and a job another Ruby process enqueued runs here too.
require "logger"
require "sidekiq"
require "sidekiq/embedded"
require "socket"
require_relative "fake_redis"

DONE = Thread::Queue.new #: Thread::Queue[String]

require_relative "jobs"

#: (String) -> void
def work(url)
  server = Sidekiq.configure_embed do |config|
    config.redis = { url: url }
    config.logger.level = Logger::FATAL
    config.queues = %w[critical default]
    config.concurrency = 1
  end

  puts GreetJob.perform_async("Ruby", 3).to_s.size # a job's id
  server.run
  DONE.pop

  ReportJob.perform_async({ "days" => [1, 2.5, nil], "to" => "héllo" })
  2.times { DONE.pop }

  # What Sidekiq's poller does every few seconds: move the jobs that are due from their set to their queue.
  scheduler = Sidekiq::Scheduled::Enq.new(Sidekiq.default_configuration)
  GreetJob.perform_in(3600, "later", 2)
  Sidekiq.redis { |redis| puts "scheduled: #{redis.zcard("schedule")}" }
  scheduler.enqueue_jobs
  DONE.pop

  FlakyJob.perform_async("luck")
  DONE.pop
  sleep 0.1 until Sidekiq.redis { |redis| redis.zcard("retry") } == 1
  scheduler.enqueue_jobs
  DONE.pop

  server.stop
  Sidekiq.redis do |redis|
    puts "processed #{redis.get("stat:processed")}, failed #{redis.get("stat:failed")}, dead #{redis.zcard("dead")}"
  end
end

work("redis://127.0.0.1:#{FakeRedis.new.port}/0")
