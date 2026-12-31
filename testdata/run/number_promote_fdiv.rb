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

# An untyped Integer past 64 bits stays itself after is_a?, in and when (decisions 372, 632).
# @rbs v: untyped
def promoted_kinds(v)
  p v + 1 if v.is_a?(Integer)
  return unless v.is_a?(Integer)

  p v * 2
  case v
  in Integer | Float => n then p n + 1
  end
  case { k: v }
  in { k: Integer => m } then p m - 1
  end
  p v if Integer === v && v.even?
  case v
  when Integer then p v + 3
  end
end
promoted_kinds(2**70)
promoted_kinds(6)
promoted_kinds("s")

# Bignum | String, typed from use.
def promoted_union(v)
  if v.is_a?(Integer)
    p v + 1
  elsif v.is_a?(String)
    p v.upcase
  end
  case v
  in Integer => n then p n * 2
  in String => s then p s
  end
end
promoted_union(2**70)
promoted_union("a")
promoted_union(3)
