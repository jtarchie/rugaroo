# rack's `set_header: [V] (String, V) -> V`, called on a value only the run knows; and Rack::Builder's block, given self twice.
module SigGendyn
  module Env
    attr_reader :env

    def initialize(env) = @env = env
    def set_header(name, v) = @env[name] = v
    def get_header(name) = @env[name]
  end

  class Request
    include Env
  end

  class Box
    def put(v) = v
    def self.wrap(v) = [v]
  end

  class Builder
    attr_reader :ran

    def initialize(&block)
      @ran = []
      instance_eval(&block) if block_given?
    end

    def run(x) = @ran << x
  end

  def self.touch(r) = r.set_header("a", 1)
  def self.put(b, v) = b.put(v)
end
