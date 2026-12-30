# faraday-retry's exception matcher, and the other ways to write one.
class GjMatcher
  def initialize(list, how) = @match = send(how, list)

  def eval_block(list)
    m = Module.new
    (
      class << m
        self
      end).class_eval do
      define_method(:===) do |error|
        next false if error.message == "never"

        list.any? { |x| x.is_a?(Module) ? error.is_a?(x) : error.is_a?(Object.const_get(x.to_s)) }
      end
    end
    m
  end

  def one_method(list)
    m = Module.new
    m.define_singleton_method(:===) { |error| list.include?(error.class) }
    m
  end

  def not_a_module(_list) = "text"

  def run
    yield
  rescue @match => e
    [:matched, e.class, e.message]
  end
end
