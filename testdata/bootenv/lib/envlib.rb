require "digest"
require "etc"
require "socket"

# Settings read from the environment as a gem loads, in every place boot's record of the load phase reaches (decision 628).
module EnvState
  CONST = ENV.fetch("FAKE_KEY", "unset")
  DERIVED = "k-#{ENV.fetch("FAKE_KEY", "unset")}"
  const_set(:TOKEN, ENV.fetch("FAKE_KEY", "unset"))
  const_set(:SWITCH, ENV["FAKE_SWITCH"] == "on")
  BLOCK = ENV.fetch("FAKE_KEY") { "none" }
  BLOCK_KEY = ENV.fetch("FAKE_KEY") { |name| "no #{name}" }
  case ENV["FAKE_MODE"]
  when "production" then LEVEL = 1
  when nil then LEVEL = 0
  else LEVEL = 2
  end
  case ENV["FAKE_COUNT"]
  when "9"
    LOW = "nine"
    HIGH = ENV["FAKE_KEY"]
  else
    LOW = 1
    ONLY_ELSE = true
  end
  @ivar = ENV.fetch("FAKE_KEY", nil)
  def self.ivar = @ivar
end

class EnvBase
  def self.setting(name, value)
    define_method(name) { value }
  end

  def self.class_setting(name, value)
    singleton_class.define_method(name) { value }
  end

  def self.passed(name, value)
    getter = proc { value }
    define_method(name, &getter)
  end

  setting :key, ENV.fetch("FAKE_KEY", "unset")
  setting :derived, "k-" + ENV.fetch("FAKE_KEY", "unset")
  setting :digest, Digest::SHA256.hexdigest(ENV.fetch("FAKE_KEY", "unset"))
  setting :table, { key: ENV.fetch("FAKE_KEY", nil), fixed: 1 }
  setting :list, ["a", ENV.fetch("FAKE_KEY", nil)]
  setting :all, ENV.values_at("FAKE_KEY", "FAKE_COUNT")
  setting :prefixed, ENV.select { |k, _| k.start_with?("FAKE_K") }
  setting :maybe, ENV.fetch("FAKE_KEY", nil)
  setting :count, Integer(ENV.fetch("FAKE_COUNT", 5))
  setting :switch, ENV["FAKE_SWITCH"] == "on"
  setting :given, ENV.key?("FAKE_SWITCH")
  setting :mode, ENV["FAKE_MODE"] == "production" ? :strict : :loose
  setting :fixed, "fixed"
  setting :host, Socket.gethostname
  setting :login, Etc.getlogin
  class_setting :class_key, ENV.fetch("FAKE_KEY", "unset")
  passed :passed_key, ENV.fetch("FAKE_KEY", "unset")
  passed :passed_mode, ENV["FAKE_MODE"] == "production"
  class_eval "def evaluated = #{ENV.fetch("FAKE_KEY", "unset").inspect}"

  local = ENV.fetch("FAKE_KEY", "unset")
  setting :local, local
  setting :from_const, EnvState::DERIVED

  # neither arm declares anything, so the program takes the one its own environment says
  if ENV["FAKE_MODE"] == "production"
    @branch = "production"
  else
    @branch = "other"
  end
  verbose = ENV.fetch("FAKE_SWITCH", nil)
  @through_local = "quiet"
  @through_local = "verbose" if verbose
  def self.branch = @branch
  def self.through_local = @through_local

  # one that declares is the build machine's: the closed world has one answer
  if ENV["FAKE_MODE"] == "production"
    def declared = "production"
  else
    def declared = "other"
  end
end

# Sinatra's `set`: the program's own call sets it again
class EnvSettings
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

  set :api_key, ENV.fetch("FAKE_KEY", "unset")
  set :environment, (ENV["FAKE_MODE"] || :development).to_sym
  set :port, Integer(ENV["FAKE_COUNT"] || 4567)
end
