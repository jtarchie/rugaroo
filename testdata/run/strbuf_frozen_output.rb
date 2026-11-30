# frozen_string_literal: true

# A frozen literal that reaches a String appended to through an alias raises FrozenError, as MRI does (decision NNN).

# frozen_lit
def sbf0_case
  s = "a"
  t = s
  begin
    t << "b"
  rescue FrozenError => e
    puts e.class
  end
  p s, t
  u = +"m"
  v = u
  u << "n"
  p v
end
sbf0_case

# frozen_lit_mixed
def sbf1_pick(c)
  c ? "lit" : +"buf"
end

def sbf1_case
  a = sbf1_pick(false)
  b = a
  a << "1"
  p b
  x = sbf1_pick(true)
  begin
    x << "1"
  rescue FrozenError
    puts "frozen"
  end
  p x
end
sbf1_case
