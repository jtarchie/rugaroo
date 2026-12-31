# The program's only dynamic call is a Proc's: its dispatcher's arity check spells a literal (`..`) nothing else does.
#: (untyped) -> untyped
def same(x) = x
p same(->(r) { r }).call(5)
