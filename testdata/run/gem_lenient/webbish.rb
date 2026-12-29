# Sinatra::Base's `class << self`: guards only the load can answer, a class variable, Class#new kept under another name
# before the class's own new, and a module's own `delegate` that defines methods (decision 598).
module Webbish
  class Wrapper
    attr_reader :app
    def initialize(app) = @app = app
  end

  class Base
    attr_reader :name
    def initialize(name) = @name = name

    class << self
      @@mutex = Mutex.new
      alias new! new unless method_defined? :new!
      def new(*args, &block)
        Wrapper.new(new!(*args, &block))
      end
      ruby2_keywords :new if respond_to?(:ruby2_keywords, true)

      def locked = @@mutex.synchronize { "locked" }
    end
  end

  module Delegator
    def self.delegate(*methods)
      methods.each do |m|
        define_method(m) { |x| "#{m} #{x}" }
      end
    end
    delegate :get, :post
  end

  class Client
    include Delegator
  end

  def self.demo
    [Base.new("app").app.name, Base.locked, Client.new.get("/"), Client.new.post("/x")]
  end
end
