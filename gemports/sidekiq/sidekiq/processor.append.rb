
# rugaroo appends this to the gem's file (decision 608). Sidekiq sets a worker's stop flag from another thread without a lock.
# Under MRI only one thread runs Ruby at a time, so that is safe; compiled threads run at the same time.
module Sidekiq
  STOP_LOCK = Mutex.new

  # One worker thread: it runs jobs until the main thread sets @done.
  class Processor
    #: (?bool) -> void
    def terminate(wait = false)
      STOP_LOCK.synchronize { @done = true }
      @thread.value if @thread && wait
    end

    #: () -> bool
    def stopping? = STOP_LOCK.synchronize { @done }

    private

    #: () -> void
    def run
      Thread.current[:sidekiq_capsule] = @capsule
      process_one until stopping?
      @callback.call(self)
    rescue Sidekiq::Shutdown
      @callback.call(self)
    rescue Exception => e # rubocop:disable Lint/RescueException
      @callback.call(self, e)
    end

    #: () -> untyped
    def fetch
      job = get_one
      return job unless job && stopping?

      job.requeue
      nil
    end
  end
end
