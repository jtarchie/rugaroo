# Code a gem writes and evaluates as it loads, which a variable switches (rubocop-ast's traversal.rb) or holds the value of.
class SwitchBase
  def self.check
    return "" unless ENV.fetch("FAKE_DEBUG", false)

    "raise ArgumentError, 'checked' if n > 5\n"
  end

  def self.callback(name)
    module_eval(<<~RUBY, __FILE__, __LINE__ + 1)
      def on_#{name}(n)   # a comment
        #{check}
        n + 1
      end
    RUBY
  end

  callback :send
  callback :str

  # asked about, and read: a value
  module_eval "def key = #{ENV["FAKE_KEY"].inspect}" if ENV["FAKE_KEY"] || !ENV.key?("FAKE_NONE")
  # its value in a condition is a value too
  module_eval "def mode = #{ENV["FAKE_MODE"] == "production" ? 1 : 2}"
end
