# int_overflow: promote
# Integer#fdiv past 64 bits is MRI's rb_int_fdiv_double (decision 581): gcd-reduced, so 10**400 / 10**399 is 10.0
# where both to_f are Infinity.
p (10**400).fdiv(10**399)
p (10**400 + 1).fdiv(-(10**399))
p (2**70).fdiv(3**50)
p (10**400).fdiv(3)
p (3**200).fdiv(7**90)
p 3575536790282775320.fdiv(1035697519660)
