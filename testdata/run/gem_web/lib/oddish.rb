module Oddish
  class Node
    @@count ||= 41
    Kind ||= Struct.new(:name)
    KINDS ||= { root: Kind.new("r") }
    def self.count = @@count += 1
    attr_reader :type, :payload

    def initialize(type, payload = nil)
      @type = type
      @payload = payload
    end

    def is_a?(type)
      return @type == type if type.is_a? Symbol

      super(type)
    end
  end

  class Leaf < Node; end

  class Entry
    def initialize(s) = @s = s
    def to_str = @s
    def respond_to?(*args) = super || to_str.respond_to?(*args)
    def method_missing(*args, &block) = to_str.send(*args, &block)
  end

  def self.kinds(list) = list.map { |n| [n.is_a?(:splat), n.is_a?(Leaf), n.is_a?(Node)] }

  def self.first_error(names)
    failure = nil
    names.each do |n|
      raise LoadError, "no #{n}"
    rescue LoadError => e
      failure ||= e
    end
    raise failure
  end

  def self.up(node)
    seen = []
    while node.respond_to?(:payload)
      seen << node.type
      next node = node.payload unless node.type == :stop

      seen << :end
      node = nil
    end
    seen
  end

  def self.scan(ch, quotes: ["a", "b"], **options)
    case ch
    when *quotes then :quoted
    else :plain
    end
  end

  def self.opts(options = nil) = scan("a", **options)
  def self.wrap(s) = s.to_s =~ /\A\((.*)\)\z/ && "/#$1/"

  def self.where
    file, line = caller_locations.first
    [file.nil?, line.to_i]
  end

  def self.files = caller(1).map! { |l| l.split(/:(?=\d|in )/, 3)[0, 2] }
  def self.key(secret) = secret.dup.force_encoding(Encoding::BINARY).slice!(0, 4)
end
