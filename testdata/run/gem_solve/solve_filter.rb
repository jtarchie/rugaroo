class SolveFilter
  def initialize(src) = @src = src

  def run
    xs = @src.split(",")
    xs.select { |x| x.include?("b") }.each { |x| x.upcase! }
    xs
  end
end
