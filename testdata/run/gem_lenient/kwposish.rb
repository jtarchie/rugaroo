# kramdown's new_block_el(*args): keywords passed to a method that takes none arrive as a trailing Hash in its rest.
class Kwposish
  class Box
    def initialize(type, value = nil, attr = nil, options = nil)
      @type = type
      @value = value
      @attr = attr
      @options = options
    end

    attr_reader :type, :options
  end

  def self.make(*args)
    Box.new(*args)
  end
end
