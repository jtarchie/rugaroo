# sinatra's: a class method's block becomes an instance method, through other class methods and an ordinary argument
class Routes
  @routes = {}
  @filters = []

  class << self
    attr_reader :routes, :filters

    def get(path, opts = {}, &block) = route("GET", path, opts, &block)
    def before(&block) = filters << compile!("before", block)

    def inherited(sub)
      super
      sub.instance_variable_set(:@routes, {})
      sub.instance_variable_set(:@filters, [])
    end

    private

    def route(verb, path, _opts = {}, &block)
      routes["#{verb} #{path}"] = compile!("#{verb} #{path}", block)
    end

    def compile!(name, block)
      made = generate_method(name, &block)
      block.arity.zero? ? proc { |a, _v| made.bind(a).call } : proc { |a, v| made.bind(a).call(*v) }
    end

    def generate_method(name, &block)
      define_method(name, &block)
      method = instance_method name
      remove_method name
      method
    end
  end

  def initialize = @log = []
  def log(text) = @log << text

  def call(name, *values)
    self.class.filters.each { |f| f.call(self, []) }
    [self.class.routes[name].call(self, values), @log]
  end
end
