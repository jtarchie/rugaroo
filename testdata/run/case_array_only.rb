# Nothing here but the case reaches the interface an Array or a Range answers a type test with (decisions 49, 637):
# standalone, as any other generic call in the program would keep it.
def pick(i) = [[1], 1..2, 1.5, :z, nil][i]
x = pick(0)
case x when Symbol then p 1 when Array then p 2 else p 3 end
y = pick(1)
case y when Range then p 2 else p 3 end
