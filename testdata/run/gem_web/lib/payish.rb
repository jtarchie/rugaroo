module Payish
  class Node
    attr_accessor :payload

    def self.parse(payload = nil, **options, &block) = new(payload, **options).tap { |n| n.parse(&block) }

    def initialize(payload = nil, **options)
      options.each { |key, value| public_send("#{key}=", value) }
      self.payload = payload
    end

    def parse
      self.payload ||= []
      while element = yield
        payload << element
      end
    end
  end

  class Capture < Node
    def parse
      self.payload ||= String.new
      super
    end
    alias_method :name, :payload
  end
end
