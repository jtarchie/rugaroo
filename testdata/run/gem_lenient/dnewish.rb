# kramdown's StringScanner: a gem class built through a class value no static type names (`klass.new(s, nil)`), whose
# parameter's only other type is its default. The dynamic call's nil reaches it.
class Dnewish
  class Scan
    def initialize(source, line = 1)
      @source = source
      @line = line || 1
    end

    attr_reader :line
  end

  def self.make(klass, source, line)
    klass.new(source, line)
  end
end
