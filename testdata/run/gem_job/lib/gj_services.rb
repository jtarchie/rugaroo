module GjSvc
  module Util
    def self.snake(s) = s.gsub(/([a-z])([A-Z])/, '\1_\2').downcase
  end

  class Address
    def initialize(client) = @client = client
    def hi = "address #{@client.key}"
  end

  class ApiKey
    def initialize(client) = @client = client
    def hi = "key #{@client.key}"
  end

  class Client
    attr_reader :key

    def initialize(key) = @key = key

    ALL = [GjSvc::Address, GjSvc::ApiKey].freeze

    ALL.each do |cls|
      define_method(GjSvc::Util.snake(cls.name.split("::").last)) do
        instance_variable_set("@#{GjSvc::Util.snake(cls.name.split("::").last)}", cls.new(self))
      end
    end
  end
end
