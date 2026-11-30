module SbGem
  class Box
    def initialize
      @kept = nil
      @log = []
    end

    def kept = @kept

    def log = @log

    def width(s)
      s.size + 1
    end

    def shout(s)
      "#{s.upcase}!"
    end

    def same?(s, t)
      s == t
    end

    def keep(s)
      @kept = s
      nil
    end

    def record(s)
      @log << s
      nil
    end

    def add_tail(s)
      s << "-tail"
      nil
    end

    def echo(s)
      s
    end

    def via(s)
      width(s)
    end
  end
end
