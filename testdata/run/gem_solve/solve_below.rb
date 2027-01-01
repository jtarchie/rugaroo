class SolveBelow
  class Engine
    def initialize(version) = @version = version
    def new? = @version >= 30
  end
  attr_reader :engine

  def initialize
    @engine = Engine.new(version)
  end

  def label = "#{name_of}!".upcase
  def enc = default_enc || "none"
end

class SolveBelow33 < SolveBelow
  def version = 33
  def name_of = "a33"
  def default_enc = nil
end

class SolveBelow20 < SolveBelow
  def version = 20
  def name_of = "a20"
  def default_enc = "utf"
end
