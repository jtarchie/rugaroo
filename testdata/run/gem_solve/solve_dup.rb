class SolveDup
  attr_reader :type

  def initialize(type)
    @type = type
    freeze
  end
  alias :original_dup :dup
  private :original_dup
  def dup
    self
  end
  alias :clone :dup
  def updated(type)
    copy = original_dup
    copy.send :initialize, type
    copy
  end
end

class SolveDupLoud < SolveDup
  def loud = "#{type}!"
end
