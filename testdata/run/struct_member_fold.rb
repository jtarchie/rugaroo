P = Struct.new([:x, 1][0], :y)
p P.new(3, 4).to_a
S = Struct.new(:x, [:y, 1][0], keyword_init: true)
p S.new(y: 5).to_h
NAME = :z
D = Data.define(NAME, [:a, :w][-1])
p D.members
