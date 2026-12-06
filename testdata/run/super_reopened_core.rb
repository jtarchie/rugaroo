class Array
  def first
    r = super
    r.nil? ? :none : r
  end
  def to_s
    "A" + super
  end
end
p [].first
p [3].first
p [1].to_s.start_with?("A#<Array:")
