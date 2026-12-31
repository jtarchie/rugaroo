# redis-client's pipelined: yields, then answers one of two values.
module Pipeish
  class Client
    def pipelined
      commands = []
      yield commands
      if commands.size.zero?
        []
      else
        run(commands)
      end
    end

    def run(commands) = commands.map { |c| "ran #{c}" }
  end
end
