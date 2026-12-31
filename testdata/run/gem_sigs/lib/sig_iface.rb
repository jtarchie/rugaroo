# An interface-typed parameter, given an object and a lambda.
module SigIface
  class G
    def initialize(app) = @app = app
    def call(env) = @app.call(env)
  end
end
