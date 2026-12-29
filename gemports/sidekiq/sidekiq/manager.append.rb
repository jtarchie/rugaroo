
# rugaroo appends this to the gem's file (decision 603). Sidekiq reads its list of workers without the lock a finishing one takes.
# Under MRI only one thread runs Ruby at a time, so that is safe; compiled threads run at the same time.
module Sidekiq
  # The list of workers: a finishing one removes itself under @plock, so everything else that reads the list takes it too.
  class Manager
    #: () -> void
    def start
      @plock.synchronize { @workers.each(&:start) }
    end

    #: () -> void
    def quiet
      @plock.synchronize do
        unless @done
          @done = true
          @workers.each(&:terminate)
        end
      end
    end

    #: (Float) -> void
    def stop(deadline)
      quiet
      wait_for(deadline) { @workers.empty? }
      hard_shutdown unless @plock.synchronize { @workers.empty? }
    ensure
      capsule.stop
    end

    private

    #: (Float) { () -> bool } -> void
    def wait_for(deadline)
      until @plock.synchronize { yield }
        break if ::Process.clock_gettime(::Process::CLOCK_MONOTONIC) > deadline

        sleep 0.05
      end
    end
  end
end
