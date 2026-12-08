# frozen_string_literal: true

# A fused `h[k] += 1` whose Hash has untyped keys and whose key is a String (rubocop's CommentConfig#handle_switch).
class Hashslotish
  def initialize(src) = @src = src

  def keys = %w[a b a]

  def bump(names)
    keys.each do |name|
      if @src[:up]
        names[name] += 1
      elsif names[name].positive?
        names[name] -= 1
      end
    end
    names
  end

  def run
    names = Hash.new(0)
    names[@src[:k]] = 0
    bump(names)
  end
end
