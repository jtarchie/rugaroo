# redis-client's ensure_connected: `raise preferred` in a rescue clause does not compile until the local's type settles, so
# the method is generated twice; the second time the other branch's yield must not name the first one's rescued exception
# (decision 598).
class Rescueleak
  class Down < StandardError; end
  class Garbled < StandardError; end
  class Broken < Down; end

  def initialize(fails) = @fails = fails

  def connect
    if @fails > 0
      @fails -= 1
      raise Down, "down #{@fails}"
    end
    :up
  end

  def run(again: true)
    if again
      tries = 0
      preferred = nil
      begin
        conn = connect
        if block_given?
          yield conn
        else
          conn
        end
      rescue Down, Garbled => error
        preferred ||= error
        if error.is_a?(Broken)
          raise preferred
        else
          preferred = error
        end

        if tries < 1
          tries += 1
          retry
        else
          raise preferred
        end
      end
    else
      conn = connect
      begin
        yield conn
      rescue Down, Garbled
        raise
      ensure
        @fails = 0
      end
    end
  end
end
