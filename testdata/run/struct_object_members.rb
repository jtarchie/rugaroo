class Object
  def members = :obj
end
S = Struct.new(:x)
p S.members
p S.new(1).members
class P; end
class Q; end
[P, Q].each { |k| p k.members }
class Mid; end
class Leaf < Mid
  #: () -> Array[Symbol]
  def members = [:leaf]
end
p Leaf.new.members
p Mid.new.members
class WithClassMembers
  #: () -> Array[Symbol]
  def self.members = [:c]
end
p WithClassMembers.members
