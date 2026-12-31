# sidekiq's Sidekiq.redis: a generic method passing its block to a receiver only the run knows.
module SigDynfwd
  class Conn
    def ping = "pong"
  end
  class Config
    def redis = yield(Conn.new)
  end
  def self.default_configuration = @config ||= Config.new
  def self.redis(&block)
    (Thread.current[:sig_capsule] || default_configuration).redis(&block)
  end
end
