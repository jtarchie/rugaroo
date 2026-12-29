# rbs_inline: enabled

# Ordinary Sidekiq jobs: a class, `include Sidekiq::Job`, options and perform.

class GreetJob
  include Sidekiq::Job
  sidekiq_options queue: "critical"

  #: (String, Integer) -> void
  def perform(name, times)
    puts "Hello #{name}" + "!" * times
    DONE << "greet"
  end
end

# Fails every time: one retry, then Sidekiq gives it up as dead.
class FlakyJob
  include Sidekiq::Job
  sidekiq_options retry: 1
  sidekiq_retries_exhausted { |job, error| puts "gave up on #{job["class"]}: #{error.message}" }

  #: (String) -> void
  def perform(what)
    puts "trying #{what}"
    raise ArgumentError, "no #{what}"
  ensure
    DONE << "flaky"
  end
end

# Enqueues another job from inside a job.
class ReportJob
  include Sidekiq::Job

  #: (Hash[String, untyped]) -> void
  def perform(options)
    puts "report: #{options}"
    GreetJob.perform_async("from a job", 1)
    DONE << "report"
  end
end
