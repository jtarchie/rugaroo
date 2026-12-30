# int_overflow: promote
# Integer#fdiv past 64 bits is MRI's rb_int_fdiv_double (decision 581): gcd-reduced, so 10**400 / 10**399 is 10.0
# where both to_f are Infinity.
p (10**400).fdiv(10**399)
p (10**400 + 1).fdiv(-(10**399))
p (2**70).fdiv(3**50)
p (10**400).fdiv(3)
p (3**200).fdiv(7**90)
p 3575536790282775320.fdiv(1035697519660)
p (10**400).fdiv(1e300)
p (2**70).fdiv(3.0)
p (2**70).fdiv(0)
begin
  (10**400).fdiv(0)
rescue ZeroDivisionError => e
  puts e.message
end

# Floored division of a Bignum: the quotient rounds down and the remainder has the divisor's sign.
bn_x = 2**100
bn_y = 3**41
def bn_floored(a, b)
  puts "#{a / b} #{a % b} #{a.divmod(b).inspect}"
end
bn_floored(bn_x, bn_y)
bn_floored(-bn_x, bn_y)
bn_floored(bn_x, -bn_y)
bn_floored(-bn_x, -bn_y)
bn_floored(-bn_x, bn_x)
bn_floored(bn_y, -bn_x)
begin
  puts bn_x % (bn_y - bn_y)
rescue ZeroDivisionError => e
  puts e.message
end
