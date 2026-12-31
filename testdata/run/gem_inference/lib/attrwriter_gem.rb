# frozen_string_literal: true

# attr writers nothing calls, and ones only a dynamic call, a send or the program reaches (decision 644)
module AttrWriterGem
  class Req
    attr_reader :path

    def initialize(path)
      @path = path
    end
  end

  class App
    attr_accessor :request, :dynamic, :sent, :called, :never
    attr_writer :lazy

    def call(path)
      @request = Req.new(path)
      @dynamic = 1
      @sent = "s"
      @called = :c
      self
    end

    def path = request.path
    def lazy = @lazy ||= Req.new("lazy")
  end

  def self.poke(obj, value) = obj.dynamic = value
  def self.set(obj, name, value) = obj.send("#{name}=", value)
end

# `&block` of a value that may be nil: no block then
module MaybeBlockGem
  class Builder
    attr_reader :got

    def initialize(&block)
      @got = block ? "block" : "none"
      run(&block)
    end

    def run = @got += block_given? ? yield(1).to_s : "!"
  end

  def self.make(block) = Builder.new(&block)
  def self.run(builder, block) = builder.run(&block)
end

# a hand-written writer and the gem's own write disagree on the type (decision 645)
class HandWriter
  attr_reader :state

  def state=(value)
    @state = value
  end

  def call
    @state = :called
    self
  end
end
