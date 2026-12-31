# frozen_string_literal: true

# A gem module's instance variables, typed from every write to them (decision 640).
module ModIvarGem
  class Headers < Hash
    def []=(key, value)
      super(key.downcase, value)
    end
  end

  module Response
    attr_reader :headers, :body, :tag, :named, :kids

    def initialize
      @headers = Headers.new
      @body = []
      @length = 0
      @tag = "t"
      @named = "n"
      @kids = {}
    end

    def write(text)
      @body << text
      @length += text.size
      @headers["Content-Length"] = @length.to_s
      @kids[text] = @length
      self
    end

    def length = @length

    def header(key) = @headers[key]
  end

  class Plain
    include Response
  end

  # its initialize does not reach the module's, so every ivar is nil
  class Bare
    include Response

    def initialize(name)
      @name = name
    end
  end

  # writes one of the module's ivars with another type, so @tag stays untyped
  class Other
    include Response

    def retag(value)
      @tag = value
      self
    end
  end

  def self.rename(response, value)
    response.instance_variable_set(:@named, value)
    response
  end
end
