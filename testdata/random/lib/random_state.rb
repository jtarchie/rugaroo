require "date"
require "securerandom"

# Values Ruby makes anew each run, in every place boot's record of the load phase reaches (decision 626).
module RandomState
  CONST = SecureRandom.hex
  DERIVED = "k-" + SecureRandom.hex
  const_set(:TOKEN, SecureRandom.hex)
  @ivar = SecureRandom.hex
  @@cvar = SecureRandom.hex

  def self.ivar = @ivar
  def self.cvar = @@cvar
  def self.memo = @memo ||= SecureRandom.hex
  memo

  def self.setting(name, value)
    define_singleton_method(name) { value }
  end
  setting :secret, SecureRandom.hex
  setting :derived, "k-" + SecureRandom.hex
  setting :fixed, "fixed"
end

class RandomBase
  def self.setting(name, value)
    define_method(name) { value }
  end

  def self.class_setting(name, value)
    singleton_class.define_method(name) { value }
  end

  def self.sent(name, value)
    send(:define_method, name) { |suffix = "!"| "#{value}#{suffix}" }
  end

  def self.passed(name, value)
    getter = proc { value }
    define_method(name, &getter)
  end

  def self.counter(value)
    define_method(:current) { value }
    define_method(:roll) { value += "x" }
  end

  setting :key, SecureRandom.hex
end

class RandomKid < RandomBase
  setting :key, SecureRandom.hex
  setting :list, [1, SecureRandom.hex]
  setting :table, { key: SecureRandom.hex }
  setting :number, rand(1 << 60)
  setting :order, (1..50).to_a.shuffle
  setting :pid, Process.pid
  setting :now, Time.now.to_f
  setting :year, Time.now.year
  setting :today, Date.today.to_s
  setting :fixed, "fixed"
  class_setting :class_key, SecureRandom.hex
  sent :sent_key, SecureRandom.hex
  passed :passed_key, SecureRandom.hex
  passed :passed_fixed, "fixed"
  counter SecureRandom.hex
  class_eval "def evaluated = #{SecureRandom.hex.inspect}"

  # the second boot has this set, so it stands for a condition the clock or a random number decides, but not by chance
  if ENV["RUGAROO_BOOT_CHECK"]
    @branch = "one arm"
  else
    @branch = "the other"
  end
  def self.branch = @branch

  body = SecureRandom.hex
  define_method(:body) { body }
  %w[one two].each do |name|
    each = SecureRandom.hex
    define_method("each_#{name}") { each }
  end
end

# Sinatra's `set`: the setting's method is a Proc a class method was given, and the program's own call sets it again
class RandomSettings
  class << self
    def set(option, value)
      setter = proc { |val| set option, val }
      getter = proc { value }
      getter = value.inspect if Integer === value
      define_singleton("#{option}=", setter)
      define_singleton(option, getter)
      self
    end

    private

    def define_singleton(name, content = Proc.new)
      singleton_class.class_eval do
        undef_method(name) if method_defined? name
        String === content ? class_eval("def #{name}() #{content}; end") : define_method(name, &content)
      end
    end
  end

  set :session_secret, SecureRandom.hex(64)
  set :number, rand(1 << 30)
end
